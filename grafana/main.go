// Command gpx_idaten runs Idaten as the server part of a Grafana app plugin. Grafana starts it as a process inside its own
// pod, checks who is asking and hands the requests over. Live updates use Grafana's own connection.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	pathpkg "path"
	"regexp"
	"strconv"
	"strings"
	"sync"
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

	"github.com/coder/websocket"
	"github.com/grafana/grafana-plugin-sdk-go/backend"
	"github.com/grafana/grafana-plugin-sdk-go/backend/app"
	"github.com/grafana/grafana-plugin-sdk-go/backend/instancemgmt"
)

const prefix = "idaten/"

func main() {
	if err := app.Manage("quirk-quirk-app", start, app.ManageOpts{GRPCSettings: backend.GRPCSettings{MaxReceiveMsgSize: 12 << 20}}); err != nil {
		slog.Error("plugin stopped", "err", err)
		os.Exit(1)
	}
}

// signIn is a session kept for a Grafana user. It is renewed now and then, so a new name or role arrives.
type signIn struct {
	cookie http.Cookie
	who    auth.Host
	until  time.Time
}

type live struct {
	login string
	mu    sync.Mutex
	ws    *websocket.Conn
	ready chan struct{}
}

type server struct {
	off    string // why chat is not available; the rest of QUIRK does not depend on it
	app    *core.App
	h      http.Handler
	dial   *http.Client
	stop   func()
	mu     sync.Mutex
	people map[string]*signIn
	lives  map[string]*live
}

var (
	_ backend.CallResourceHandler   = (*server)(nil)
	_ backend.StreamHandler         = (*server)(nil)
	_ backend.CheckHealthHandler    = (*server)(nil)
	_ instancemgmt.InstanceDisposer = (*server)(nil)
)

func start(_ context.Context, set backend.AppInstanceSettings) (instancemgmt.Instance, error) {
	s := &server{people: map[string]*signIn{}, lives: map[string]*live{}, stop: func() {}}
	if err := s.start(set); err != nil {
		s.off = err.Error()
		backend.Logger.Error("Chat is off", "err", err)
	}
	return s, nil
}

func (s *server) start(set backend.AppInstanceSettings) error {
	var js struct {
		Idaten map[string]string `json:"idaten"`
	}
	if err := json.Unmarshal(set.JSONData, &js); err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	if set.DecryptedSecureJSONData["idatenDatabaseUrl"] == "" {
		return errors.New("no database is set up for chat (secureJsonData.idatenDatabaseUrl)")
	}
	for k, v := range js.Idaten {
		os.Setenv("IDATEN_"+k, v)
	}
	// Grafana holds a whole request in memory, more than once. A 95 MB upload ended a Grafana with a 1 GiB limit.
	if n, err := strconv.Atoi(js.Idaten["MAX_UPLOAD_MB"]); err != nil || n > 10 {
		os.Setenv("IDATEN_MAX_UPLOAD_MB", "10")
	}
	os.Setenv("IDATEN_DATABASE_URL", set.DecryptedSecureJSONData["idatenDatabaseUrl"])
	os.Setenv("IDATEN_ENCRYPTION_KEY", set.DecryptedSecureJSONData["idatenEncryptionKey"])
	os.Setenv("IDATEN_LOCAL_LOGIN", "true") // the loader wants one way in; the route itself is closed below
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	pool, err := db.Open(ctx, cfg.DatabaseURL, cfg.DBMaxConns)
	if err != nil {
		cancel()
		return err
	}
	fail := func(err error) error { cancel(); pool.Close(); return err }
	if _, err := db.Migrate(ctx, pool); err != nil {
		return fail(fmt.Errorf("database: %w", err))
	}
	a, err := core.New(cfg, pool, log)
	if err != nil {
		return fail(err)
	}
	if a.Blobs, err = files.NewBlobs(cfg.Storage); err != nil {
		return fail(err)
	}
	hub := ws.Register(a)
	auth.Register(a)
	chat.Register(a)
	files.Register(a)
	work.Register(a)
	collab.Register(a)
	admin.Register(a)
	integrations.Register(a)
	notify.Register(a)
	go hub.Run(ctx)
	a.RunJobs(ctx)
	s.app, s.h = a, a.SecurityHeaders(a.Mux)

	// The live connection is Idaten's own, over a listener that only exists inside this process.
	in := &pipe{conns: make(chan net.Conn), done: make(chan struct{})}
	srv := &http.Server{Handler: s.h, ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(in)
	s.dial = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return in.dial(ctx) }}}
	s.stop = func() {
		a.Draining.Store(true)
		dctx, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		hub.Drain(dctx)
		srv.Close()
		cancel()
		a.Wait()
		pool.Close()
	}
	return nil
}

func (s *server) Dispose() { s.stop() }

func (s *server) CheckHealth(ctx context.Context, _ *backend.CheckHealthRequest) (*backend.CheckHealthResult, error) {
	if s.off != "" {
		return &backend.CheckHealthResult{Status: backend.HealthStatusError, Message: "Chat is off: " + s.off}, nil
	}
	if err := s.app.DB.Ping(ctx); err != nil {
		return &backend.CheckHealthResult{Status: backend.HealthStatusError, Message: "Chat cannot reach its database"}, nil
	}
	return &backend.CheckHealthResult{Status: backend.HealthStatusOk, Message: "Chat is running"}, nil
}

// person opens or reuses the session of a Grafana user.
func (s *server) person(ctx context.Context, u *backend.User, agent string) (*signIn, error) {
	if u == nil || u.Login == "" {
		return nil, core.ErrUnauthenticated
	}
	who := auth.Host{Source: "grafana", Login: u.Login, Name: u.Name, Email: u.Email, Admin: u.Role == "Admin"}
	s.mu.Lock()
	p := s.people[u.Login]
	s.mu.Unlock()
	if p != nil && p.who == who && time.Now().Before(p.until) {
		return p, nil
	}
	name, value, err := auth.HostSession(ctx, s.app, who, agent, "")
	if err != nil {
		return nil, err
	}
	p = &signIn{cookie: http.Cookie{Name: name, Value: value}, who: who, until: time.Now().Add(s.app.Cfg.SessionTTL / 2)}
	s.mu.Lock()
	s.people[u.Login] = p
	s.mu.Unlock()
	return p, nil
}

// closed are routes that make no sense here: Grafana decides who is signed in.
var closed = regexp.MustCompile(`^/api/v1/(auth/|ws$)`)

func (s *server) CallResource(ctx context.Context, req *backend.CallResourceRequest, out backend.CallResourceResponseSender) error {
	refuse := func(status int, code, msg string) error {
		b, _ := json.Marshal(map[string]any{"error": map[string]string{"code": code, "message": msg}})
		return out.Send(&backend.CallResourceResponse{Status: status, Headers: map[string][]string{"Content-Type": {"application/json"}}, Body: b})
	}
	path, ok := strings.CutPrefix(req.Path, prefix)
	if !ok {
		return refuse(404, "not_found", "No such endpoint.")
	}
	if s.off != "" {
		return refuse(503, "unavailable", "Chat is not set up on this Grafana.")
	}
	_, query, _ := strings.Cut(req.URL, "?")
	r, err := http.NewRequestWithContext(ctx, req.Method, "/"+path+"?"+query, bytes.NewReader(req.Body))
	if err != nil {
		return refuse(400, "bad_request", "The request could not be read.")
	}
	// Checked after decoding, so that an escaped letter cannot open a closed route.
	if at := r.URL.Path; at != pathpkg.Clean(at) || !strings.HasPrefix(at, "/api/v1/") || closed.MatchString(at) {
		return refuse(404, "not_found", "No such endpoint.")
	}
	for k, v := range req.Headers {
		r.Header[http.CanonicalHeaderKey(k)] = v
	}
	r.Header.Del("Cookie")
	r.Header.Del("Authorization")
	r.Host, r.RequestURI, r.RemoteAddr = s.app.Cfg.PublicURL.Host, "/"+path, "127.0.0.1:0"
	w := &reply{out: out, head: http.Header{}}
	for try := 0; ; try++ {
		p, err := s.person(ctx, req.PluginContext.User, r.UserAgent())
		if err != nil {
			var e *core.Error
			if errors.As(err, &e) {
				return refuse(e.Status, e.Code, e.Msg)
			}
			s.app.Log.Error("sign-in from Grafana failed", "err", err)
			return refuse(500, "internal", "Chat could not sign you in.")
		}
		q := r.Clone(ctx)
		q.Body = http.NoBody
		if len(req.Body) > 0 {
			q.Body, q.ContentLength = readCloser{bytes.NewReader(req.Body)}, int64(len(req.Body))
		}
		q.AddCookie(&p.cookie)
		w.hold401 = try == 0
		s.h.ServeHTTP(w, q)
		if !w.held {
			break
		}
		// The session was ended, for example by an admin. Ask Grafana's word again, once.
		s.mu.Lock()
		delete(s.people, p.who.Login)
		s.mu.Unlock()
		*w = reply{out: out, head: http.Header{}}
	}
	return w.finish()
}

type readCloser struct{ *bytes.Reader }

func (readCloser) Close() error { return nil }

// reply turns what a handler writes into messages to Grafana, in pieces, so a large file is never held whole.
type reply struct {
	out     backend.CallResourceResponseSender
	head    http.Header
	status  int
	buf     []byte
	sent    bool
	hold401 bool
	held    bool
	err     error
}

const piece = 512 << 10

func (w *reply) Header() http.Header { return w.head }
func (w *reply) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
		w.held = status == 401 && w.hold401
	}
}
func (w *reply) Write(b []byte) (int, error) {
	w.WriteHeader(200)
	if w.held {
		return len(b), nil
	}
	w.buf = append(w.buf, b...)
	if len(w.buf) >= piece {
		w.flush()
	}
	return len(b), w.err
}
func (w *reply) Flush() { w.flush() }
func (w *reply) flush() {
	if w.err != nil || w.held {
		return
	}
	m := &backend.CallResourceResponse{Body: w.buf}
	if !w.sent {
		m.Status, m.Headers, w.sent = w.status, w.head, true
	}
	w.err, w.buf = w.out.Send(m), nil
}
func (w *reply) finish() error {
	w.WriteHeader(200)
	if len(w.buf) > 0 || !w.sent {
		w.flush()
	}
	return w.err
}

// A live channel is idaten/live/<random>/<last event>. The browser makes up the random part, so each tab has its own.
var livePath = regexp.MustCompile(`^idaten/live/([0-9a-f]{32})/(\d+)$`)

func (s *server) lane(path string, u *backend.User, open bool) (*live, bool) {
	if u == nil || u.Login == "" || s.off != "" || !livePath.MatchString(path) {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.lives[path]
	if l == nil && open {
		l = &live{login: u.Login, ready: make(chan struct{})}
		s.lives[path] = l
	}
	return l, l != nil && l.login == u.Login
}

func (s *server) SubscribeStream(ctx context.Context, req *backend.SubscribeStreamRequest) (*backend.SubscribeStreamResponse, error) {
	no := &backend.SubscribeStreamResponse{Status: backend.SubscribeStreamStatusPermissionDenied}
	if _, ok := s.lane(req.Path, req.PluginContext.User, true); !ok {
		return no, nil
	}
	if _, err := s.person(ctx, req.PluginContext.User, "Grafana"); err != nil {
		return no, nil
	}
	return &backend.SubscribeStreamResponse{Status: backend.SubscribeStreamStatusOK}, nil
}

func (s *server) PublishStream(ctx context.Context, req *backend.PublishStreamRequest) (*backend.PublishStreamResponse, error) {
	no := &backend.PublishStreamResponse{Status: backend.PublishStreamStatusPermissionDenied}
	l, ok := s.lane(req.Path, req.PluginContext.User, false)
	if !ok {
		return no, nil
	}
	var m struct {
		Up  json.RawMessage `json:"up"`
		Bye bool            `json:"bye"`
	}
	if json.Unmarshal(req.Data, &m) != nil || len(m.Up) == 0 && !m.Bye {
		return no, nil
	}
	select {
	case <-l.ready:
	case <-time.After(5 * time.Second):
		return no, nil
	case <-ctx.Done():
		return no, nil
	}
	l.mu.Lock()
	c := l.ws
	l.mu.Unlock()
	if c != nil && m.Bye {
		c.CloseNow()
		return &backend.PublishStreamResponse{Status: backend.PublishStreamStatusOK, Data: json.RawMessage(`{"ok":1}`)}, nil
	}
	if c == nil || c.Write(ctx, websocket.MessageText, m.Up) != nil {
		return no, nil
	}
	return &backend.PublishStreamResponse{Status: backend.PublishStreamStatusOK, Data: json.RawMessage(`{"ok":1}`)}, nil
}

func (s *server) RunStream(ctx context.Context, req *backend.RunStreamRequest, out *backend.StreamSender) error {
	s.mu.Lock()
	l := s.lives[req.Path]
	s.mu.Unlock()
	if l == nil {
		<-ctx.Done()
		return nil
	}
	defer func() { s.mu.Lock(); delete(s.lives, req.Path); s.mu.Unlock() }()
	over := func(code int) error {
		b, _ := json.Marshal(map[string]int{"closed": code})
		out.SendJSON(b)
		<-ctx.Done() // Grafana would start this again at once; the browser opens a new channel instead
		return nil
	}
	s.mu.Lock()
	p := s.people[l.login]
	s.mu.Unlock()
	if p == nil {
		return over(4401)
	}
	since := livePath.FindStringSubmatch(req.Path)[2]
	if _, err := strconv.ParseInt(since, 10, 64); err != nil {
		return over(1008)
	}
	c, _, err := websocket.Dial(ctx, "ws://idaten/api/v1/ws?since="+since, &websocket.DialOptions{HTTPClient: s.dial, HTTPHeader: http.Header{"Cookie": {p.cookie.String()}}, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		s.app.Log.Warn("live connection refused", "err", err)
		return over(1013)
	}
	defer c.CloseNow()
	c.SetReadLimit(-1)
	l.mu.Lock()
	l.ws = c
	l.mu.Unlock()
	close(l.ready)
	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			code := int(websocket.CloseStatus(err))
			return over(max(code, 1006))
		}
		if err := out.SendJSON(b); err != nil {
			return err
		}
	}
}

// pipe is a listener without an address.
type pipe struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (p *pipe) dial(ctx context.Context) (net.Conn, error) {
	a, b := net.Pipe()
	select {
	case p.conns <- b:
		return a, nil
	case <-p.done:
		return nil, net.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (p *pipe) Accept() (net.Conn, error) {
	select {
	case c := <-p.conns:
		return c, nil
	case <-p.done:
		return nil, net.ErrClosed
	}
}
func (p *pipe) Close() error   { p.once.Do(func() { close(p.done) }); return nil }
func (p *pipe) Addr() net.Addr { return &net.UnixAddr{Name: "idaten", Net: "pipe"} }
