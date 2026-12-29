// Package integrations holds incoming and outgoing webhooks, slash commands, bots and the optional AI features.
// Routes are listed in docs/API.md and behaviour in docs/INTEGRATIONS.md.
package integrations

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"muster/internal/core"
)

type service struct {
	app  *core.App
	hook chan struct{} // bounds concurrent webhook posts, each of which holds two database connections
}

func Register(app *core.App) { register(app) }

func register(app *core.App) *service {
	s := &service{app: app, hook: make(chan struct{}, 4)}
	s.incomingRoutes()
	s.alertRoutes()
	s.rotaRoutes()
	s.outgoingRoutes()
	s.commandRoutes()
	s.botRoutes()
	s.aiRoutes()
	app.Job("webhook-scan", 2*time.Second, s.scanOutgoing)
	app.Job("webhook-send", 2*time.Second, s.sendDeliveries)
	app.Job("reminders", 5*time.Second, s.sendReminders)
	app.Job("integrations-cleanup", time.Hour, s.cleanup)
	return s
}

func (s *service) cleanup(ctx context.Context) error {
	if _, err := s.app.DB.Exec(ctx, `DELETE FROM webhook_deliveries WHERE done_at < now() - interval '14 days'`); err != nil {
		return err
	}
	_, err := s.app.DB.Exec(ctx, `DELETE FROM webhook_alerts WHERE updated_at < now() - interval '30 days'`)
	return err
}

// systemBots are the accounts Muster itself posts as. They have no owner and cannot be given tokens.
var systemBots = map[string]string{"webhooks": "Webhooks", "muster": "Muster"}

// systemBot returns the named system account, creating it on first use.
func (s *service) systemBot(ctx context.Context, name string) (*core.User, error) {
	username := name
	for i := 0; ; i++ {
		var id core.ID
		err := s.app.DB.QueryRow(ctx, `SELECT id FROM users WHERE username=$1 AND kind='bot' AND owner_id IS NULL AND auth_source='bot'`, username).Scan(&id)
		if err == nil {
			return s.app.UserByID(ctx, id)
		}
		if !core.IsNoRows(err) || i > 5 {
			return nil, err
		}
		tag, err := s.app.DB.Exec(ctx, `INSERT INTO users(id,username,email,display_name,kind,auth_source) VALUES($1,$2,$3,$4,'bot','bot') ON CONFLICT DO NOTHING`,
			core.NewID(), username, username+"@bots.invalid", systemBots[name])
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 {
			var bot bool
			// Lost a race to another pod (look again), or a person has the name (try the next one).
			if err := s.app.DB.QueryRow(ctx, `SELECT kind='bot' AND owner_id IS NULL FROM users WHERE username=$1`, username).Scan(&bot); err == nil && !bot {
				username = name + "-bot" + strconv.Itoa(i)
			}
		}
	}
}

// signature is "v0=" + HMAC-SHA256(secret, "v0:" + timestamp + ":" + body).
func signature(secret, ts string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	io.WriteString(m, "v0:"+ts+":")
	m.Write(body)
	return "v0=" + hex.EncodeToString(m.Sum(nil))
}

// callOut sends a signed request to a URL a person supplied and returns at most 1 MB of the reply.
func (s *service) callOut(ctx context.Context, timeout time.Duration, target, secret, contentType string, body []byte) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, "POST", target, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("User-Agent", "Muster")
	req.Header.Set("X-Muster-Timestamp", ts)
	req.Header.Set("X-Muster-Signature", signature(secret, ts, body))
	cl := s.app.SafeClient(timeout)
	defer cl.CloseIdleConnections()
	res, err := cl.Do(req)
	if err != nil {
		return 0, nil, plainly(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	return res.StatusCode, b, err
}

// plainly says why a call failed without the URL, which may carry a token, and without the addresses and name servers
// in Go's own messages, which would let the caller map the network from here.
func plainly(err error) error {
	var dns *net.DNSError
	var op *net.OpError
	var ue *url.Error
	switch {
	case errors.Is(err, core.ErrInternalAddress):
		return core.ErrInternalAddress
	case errors.As(err, &dns):
		return errors.New("the host name was not found")
	case errors.As(err, &ue) && ue.Timeout():
		return errors.New("no answer in time")
	case errors.As(err, &op):
		return errors.New("the connection failed")
	case ue != nil:
		return ue.Err
	}
	return err
}

func checkURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(raw) > 2000 {
		return "", core.Invalid("url", "Enter a full http or https address.")
	}
	return u.String(), nil
}

// hostOf is the part of a target that is safe to audit; the rest of the address may carry a token.
func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}

// manages reports whether u may administer integrations of a team.
func (s *service) manages(ctx context.Context, u *core.User, team core.ID) bool {
	return u.Can("integrations.manage") || s.app.RequireTeamAdmin(ctx, u, team) == nil
}

// teamMember lets team members and integration managers in; everyone else is told the team does not exist.
func (s *service) teamMember(ctx context.Context, u *core.User, team core.ID) error {
	if u.Can("integrations.manage") {
		return nil
	}
	_, err := s.app.TeamRole(ctx, u, team)
	return err
}

// ───────── calling our own routes

type recorder struct {
	h      http.Header
	body   bytes.Buffer
	status int
}

func (r *recorder) Header() http.Header         { return r.h }
func (r *recorder) WriteHeader(n int)           { r.status = n }
func (r *recorder) Write(b []byte) (int, error) { return r.body.Write(b) }

var errNoRoute = core.Unavailable("This server cannot do that yet.")

// self runs one of our own API routes as the caller, so slash commands obey exactly the same access rules,
// events and audit as the buttons in the interface.
func (s *service) self(c *core.Ctx, method, path string, body, out any) error {
	var rd []byte
	if body != nil {
		rd, _ = json.Marshal(body)
	}
	req := c.R.Clone(c.Context())
	u, err := url.Parse(path)
	if err != nil {
		return err
	}
	u.Host, u.Scheme = req.URL.Host, req.URL.Scheme
	req.Method, req.URL, req.RequestURI, req.Pattern = method, u, path, ""
	req.Body, req.ContentLength = io.NopCloser(bytes.NewReader(rd)), int64(len(rd))
	req.Header.Set("Content-Type", "application/json")
	rec := &recorder{h: http.Header{}, status: 200}
	s.app.Mux.ServeHTTP(rec, req)
	if rec.status >= 400 {
		var e struct{ Error *core.Error }
		if json.Unmarshal(rec.body.Bytes(), &e) != nil || e.Error == nil {
			return errNoRoute
		}
		e.Error.Status = rec.status
		return e.Error
	}
	if out != nil && rec.body.Len() > 0 {
		return json.Unmarshal(rec.body.Bytes(), out)
	}
	return nil
}

func asError(err error, e **core.Error) bool { return errors.As(err, e) }
func itoa(n int) string                      { return strconv.Itoa(n) }
