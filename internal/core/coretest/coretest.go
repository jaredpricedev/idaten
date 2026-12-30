// Package coretest runs feature packages against a real, throwaway Postgres database.
package coretest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"idaten/internal/config"
	"idaten/internal/core"
	"idaten/internal/db"

	"github.com/jackc/pgx/v5"
)

type Env struct {
	T   testing.TB
	App *core.App
	Srv *httptest.Server
}

// New builds an app on a fresh database. register is where a test wires the packages it needs, in order.
// Callers are chosen by the X-Test-User header, which Env.Do sets.
func New(t testing.TB, register ...func(*core.App)) *Env {
	t.Helper()
	ctx := context.Background()
	base := os.Getenv("IDATEN_TEST_DATABASE_URL")
	needed := base != "" || os.Getenv("CI") != "" // a pipeline that skips everything would look like one that passed
	if base == "" {
		base = "postgres://idaten@127.0.0.1:5433/postgres?sslmode=disable"
	}
	name := "mt_" + core.NewID().String()[24:]
	adm, err := pgx.Connect(ctx, base)
	if err != nil && needed {
		t.Fatalf("no Postgres: %v", err)
	} else if err != nil {
		t.Skipf("no Postgres: %v", err)
	}
	if _, err := adm.Exec(ctx, `CREATE DATABASE `+name); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(base)
	u.Path = "/" + name
	pool, err := db.Open(ctx, u.String(), 12)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	pub, _ := url.Parse("http://idaten.test")
	cfg := &config.Config{PublicURL: pub, DatabaseURL: u.String(), ListenDSN: u.String(), EncryptionKey: bytes.Repeat([]byte{7}, 32), PodName: "test-" + name, MaxUploadBytes: 32 << 20, DrainTimeout: time.Second, SessionTTL: time.Hour}
	cfg.Calls.Enabled, cfg.Calls.MaxParticipants = true, 8
	app, err := core.New(cfg, pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	app.OnSocket = func(string, core.SocketHandler) {}
	app.Authenticate = func(r *http.Request) (*core.User, *core.Session, error) {
		id, err := core.ParseID(r.Header.Get("X-Test-User"))
		if err != nil {
			return nil, nil, core.ErrUnauthenticated
		}
		usr, err := app.UserByID(r.Context(), id)
		return usr, nil, err
	}
	for _, f := range register {
		f(app)
	}
	e := &Env{T: t, App: app, Srv: httptest.NewServer(app.Mux)}
	t.Cleanup(func() {
		e.Srv.Close()
		pool.Close()
		adm.Exec(ctx, `DROP DATABASE `+name+` WITH (FORCE)`)
		adm.Close(ctx)
	})
	return e
}

func (e *Env) Exec(sql string, a ...any) {
	e.T.Helper()
	if _, err := e.App.DB.Exec(context.Background(), sql, a...); err != nil {
		e.T.Fatal(err)
	}
}
func (e *Env) User(name string, roles ...string) *core.User {
	e.T.Helper()
	id := core.NewID()
	if roles == nil {
		roles = []string{}
	}
	e.Exec(`INSERT INTO users(id,username,email,display_name,roles) VALUES($1,$2,$3,$4,$5)`, id, name, name+"@example.test", name, roles)
	u, err := e.App.UserByID(context.Background(), id)
	if err != nil {
		e.T.Fatal(err)
	}
	return u
}

// Team creates a team with a general channel; the first member is its admin.
func (e *Env) Team(slug string, members ...*core.User) core.ID {
	e.T.Helper()
	id := core.NewID()
	e.Exec(`INSERT INTO teams(id,slug,name) VALUES($1,$2,$2)`, id, slug)
	e.Exec(`INSERT INTO channels(id,team_id,kind,slug,name) VALUES($1,$2,'public','general','General')`, core.NewID(), id)
	for i, m := range members {
		role := "member"
		if i == 0 {
			role = "admin"
		}
		if err := e.App.Tx(context.Background(), func(tx *core.Tx) error { return tx.AddTeamMember(context.Background(), id, m.ID, role, "manual") }); err != nil {
			e.T.Fatal(err)
		}
	}
	return id
}
func (e *Env) Channel(team core.ID, kind, slug string, members ...*core.User) core.ID {
	e.T.Helper()
	id := core.NewID()
	e.Exec(`INSERT INTO channels(id,team_id,kind,slug,name) VALUES($1,$2,$3,$4,$4)`, id, team, kind, slug)
	for i, m := range members {
		role := "member"
		if i == 0 {
			role = "admin"
		}
		if err := e.App.Tx(context.Background(), func(tx *core.Tx) error { return tx.AddChannelMember(context.Background(), id, m.ID, role, "manual") }); err != nil {
			e.T.Fatal(err)
		}
	}
	return id
}

// Do calls the API as u and decodes the reply into out (nil to ignore). It returns the status code.
func (e *Env) Do(u *core.User, method, path string, body, out any) int {
	e.T.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.Srv.URL+"/api/v1"+path, rd)
	if u != nil {
		req.Header.Set("X-Test-User", u.ID.String())
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.T.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if out != nil && len(b) > 0 {
		if err := json.Unmarshal(b, out); err != nil {
			e.T.Fatal(errors.Join(err, fmt.Errorf("%s %s: %d %s", method, path, res.StatusCode, b)))
		}
	}
	return res.StatusCode
}

// Must is Do that fails the test unless the status is want.
func (e *Env) Must(want int, u *core.User, method, path string, body, out any) {
	e.T.Helper()
	var raw json.RawMessage
	got := e.Do(u, method, path, body, &raw)
	if got != want {
		e.T.Fatalf("%s %s: got %d, want %d: %s", method, path, got, want, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			e.T.Fatal(err)
		}
	}
}
