package db

import (
	"context"
	"io"
	"net"
	"net/url"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

// silent stands between Idaten and the database. Once hushed it takes what it is sent and never answers, as a machine
// without power does.
func silent(t *testing.T, target string) (addr string, hush *atomic.Bool) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	hush = new(atomic.Bool)
	pass := func(to io.Writer, from io.Reader) {
		b := make([]byte, 32<<10)
		for {
			n, err := from.Read(b)
			if err != nil {
				return
			}
			if !hush.Load() {
				to.Write(b[:n])
			}
		}
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			d, err := net.Dial("tcp", target)
			if err != nil {
				c.Close()
				continue
			}
			go pass(d, c)
			go pass(c, d)
		}
	}()
	return l.Addr().String(), hush
}

// During a failover the first attempts reach nobody. Each has to end soon, or the retry that would succeed never comes.
func TestASilentDatabaseIsGivenUpOn(t *testing.T) {
	t.Parallel()
	base := os.Getenv("IDATEN_TEST_DATABASE_URL")
	if base == "" {
		base = "postgres://idaten@127.0.0.1:5433/postgres?sslmode=disable"
	}
	u, _ := url.Parse(base)
	if u.Port() == "" {
		u.Host += ":5432"
	}
	addr, hush := silent(t, u.Host)
	u.Host = addr
	pool, err := Open(t.Context(), u.String(), 4)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := pool.Ping(t.Context()); err != nil {
		t.Skipf("no Postgres: %v", err)
	}
	took := func(what string, atMost time.Duration, f func(context.Context) error) {
		t.Helper()
		from := time.Now()
		if err := f(t.Context()); err == nil || time.Since(from) > atMost {
			t.Errorf("%s: %v after %v", what, err, time.Since(from))
		}
	}
	time.Sleep(1100 * time.Millisecond) // a connection idle for a second is checked before it is used
	hush.Store(true)
	took("a query", 9*time.Second, func(ctx context.Context) error { _, err := pool.Exec(ctx, `SELECT 1`); return err })
	took("a new connection", 7*time.Second, func(ctx context.Context) error { _, err := Connect(ctx, u.String()); return err })
	hush.Store(false)
	if _, err := pool.Exec(t.Context(), `SELECT 1`); err != nil {
		t.Errorf("after the database came back: %v", err)
	}
}
