// Command idaten runs the server and its maintenance tasks.
package main

import (
	"context"
	"crypto/fips140"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"idaten/internal/admin"
	"idaten/internal/auth"
	"idaten/internal/chat"
	"idaten/internal/collab"
	"idaten/internal/config"
	"idaten/internal/core"
	"idaten/internal/db"
	"idaten/internal/files"
	"idaten/internal/integrations"
	"idaten/internal/notify"
	"idaten/internal/work"
	"idaten/internal/ws"
)

var version = "dev"

const usage = `idaten <command>

  serve        run the server (default)
  migrate      apply database migrations and exit
  healthcheck  exit 0 when the local server is ready
  admin        create or repair a break-glass admin: idaten admin [-first] <username> <email>
               password on stdin or in IDATEN_ADMIN_PASSWORD; with -first, only when nobody is admin yet
  import       load a Mattermost bulk export: idaten import <file.jsonl|file.zip>
  vapid        print a new key pair for browser push
  version      print version and FIPS status`

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	if err := run(cmd); err != nil {
		fmt.Fprintln(os.Stderr, "idaten:", err)
		os.Exit(1)
	}
}

func run(cmd string) error {
	core.Version = version
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	switch cmd {
	case "help", "-h", "--help":
		fmt.Println(usage)
		return nil
	case "version":
		fmt.Printf("idaten %s (%s, FIPS 140-3 mode: %v, module %s)\n", version, runtime.Version(), fips140.Enabled(), fips140.Version())
		return nil
	case "vapid":
		return notify.PrintKeys()
	case "healthcheck":
		addr := os.Getenv("IDATEN_OPS_LISTEN")
		if addr == "" {
			addr = ":9090"
		}
		if addr[0] == ':' {
			addr = "127.0.0.1" + addr
		}
		cl := http.Client{Timeout: 3 * time.Second}
		r, err := cl.Get("http://" + addr + "/readyz")
		if err != nil {
			return err
		}
		if r.StatusCode != 200 {
			return fmt.Errorf("not ready: %s", r.Status)
		}
		return nil
	case "serve", "migrate", "admin", "import":
	default:
		return fmt.Errorf("unknown command %q\n\n%s", cmd, usage)
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	var lvl slog.Level
	lvl.UnmarshalText([]byte(cfg.LogLevel))
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl})).With("pod", cfg.PodName)
	slog.SetDefault(log)
	pool, err := db.Open(ctx, cfg.DatabaseURL, cfg.DBMaxConns)
	if err != nil {
		return err
	}
	defer pool.Close()

	if cmd == "migrate" {
		for i := 0; ; i++ { // the database may still be starting
			pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err = pool.Ping(pctx)
			cancel()
			if err == nil {
				break
			}
			if i == 30 || ctx.Err() != nil {
				return fmt.Errorf("database unreachable: %w", err)
			}
			log.Warn("waiting for the database", "err", err)
			time.Sleep(2 * time.Second)
		}
		applied, err := db.Migrate(ctx, pool)
		log.Info("migrations done", "applied", applied)
		return err
	}

	app, err := core.New(cfg, pool, log)
	if err != nil {
		return err
	}
	if app.Blobs, err = files.NewBlobs(cfg.Storage); err != nil {
		return err
	}
	hub := ws.Register(app)
	auth.Register(app)
	chat.Register(app)
	files.Register(app)
	work.Register(app)
	collab.Register(app)
	admin.Register(app)
	integrations.Register(app)
	notify.Register(app)

	switch cmd {
	case "admin":
		var password io.Reader = os.Stdin
		if p := os.Getenv("IDATEN_ADMIN_PASSWORD"); p != "" {
			password = strings.NewReader(p)
		}
		return auth.CreateAdmin(ctx, app, os.Args[2:], password)
	case "import":
		return admin.ImportMattermost(ctx, app, os.Args[2:])
	}
	return serve(ctx, app, hub)
}

func serve(ctx context.Context, app *core.App, hub *ws.Hub) error {
	cfg, log := app.Cfg, app.Log
	app.Mux.Handle("/", spa())
	ops := http.NewServeMux()
	ops.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") })
	ops.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		c, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		switch n, err := db.Pending(c, app.DB); {
		case app.Draining.Load():
			http.Error(w, "draining", 503)
		case err != nil:
			http.Error(w, "database unreachable", 503)
		case n > 0:
			http.Error(w, fmt.Sprintf("%d migrations pending; run: idaten migrate", n), 503)
		case !hub.Ready():
			http.Error(w, "event listener not attached", 503)
		default:
			fmt.Fprintln(w, "ready")
		}
	})
	ops.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		st := app.DB.Stat()
		app.Metrics.Set("idaten_db_connections", float64(st.AcquiredConns()), "state", "in_use")
		app.Metrics.Set("idaten_db_connections", float64(st.IdleConns()), "state", "idle")
		app.Metrics.Set("idaten_db_connections_max", float64(st.MaxConns()))
		app.Metrics.Set("idaten_build_info", 1, "version", version, "go", runtime.Version(), "fips", fmt.Sprint(fips140.Enabled()))
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		app.Metrics.Set("go_goroutines", float64(runtime.NumGoroutine()))
		app.Metrics.Set("go_memstats_heap_inuse_bytes", float64(ms.HeapInuse))
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		app.Metrics.Write(w)
	})

	bg, stopBG := context.WithCancel(context.Background())
	defer stopBG()
	go hub.Run(bg)
	app.RunJobs(bg)

	main := &http.Server{Addr: cfg.Listen, Handler: app.SecurityHeaders(app.Mux), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second,
		WriteTimeout: 10 * time.Minute} // the start value; core gives every write its own minute
	opsSrv := &http.Server{Addr: cfg.OpsListen, Handler: ops, ReadHeaderTimeout: 5 * time.Second}
	errc := make(chan error, 2)
	go func() { errc <- main.ListenAndServe() }()
	go func() { errc <- opsSrv.ListenAndServe() }()
	log.Info("idaten is up", "version", version, "listen", cfg.Listen, "ops", cfg.OpsListen, "fips", fips140.Enabled(), "url", cfg.PublicURL.String())

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	// Readiness goes false first and new sockets are refused, then clients move over a staggered window.
	log.Info("draining", "timeout", cfg.DrainTimeout.String())
	app.Draining.Store(true)
	main.SetKeepAlivesEnabled(false) // each reply now closes its connection, so the next request reaches a healthy pod
	sctx, cancel := context.WithTimeout(context.Background(), cfg.DrainTimeout)
	defer cancel()
	// Keep serving while load balancers notice the pod is going; closing the listener sooner would show people errors.
	settle := time.After(min(6*time.Second, cfg.DrainTimeout/3))
	hub.Drain(sctx)
	<-settle
	if err := main.Shutdown(sctx); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		log.Warn("shutdown", "err", err)
	}
	stopBG()
	app.Wait()
	opsSrv.Close()
	log.Info("stopped cleanly")
	return nil
}
