package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Error is safe to show to a person: say what went wrong and what to do about it.
type Error struct {
	Status int               `json:"-"`
	Code   string            `json:"code"`
	Msg    string            `json:"message"`
	Fields map[string]string `json:"fields,omitempty"`
}

func (e *Error) Error() string { return e.Msg }
func BadRequest(f string, a ...any) *Error {
	return &Error{Status: 400, Code: "bad_request", Msg: fmt.Sprintf(f, a...)}
}
func Invalid(field, msg string) *Error {
	return &Error{Status: 422, Code: "invalid", Msg: msg, Fields: map[string]string{field: msg}}
}
func Forbidden(f string, a ...any) *Error {
	return &Error{Status: 403, Code: "forbidden", Msg: fmt.Sprintf(f, a...)}
}
func NotFound(what string) *Error {
	return &Error{Status: 404, Code: "not_found", Msg: what + " was not found, or you do not have access to it."}
}
func Conflict(f string, a ...any) *Error {
	return &Error{Status: 409, Code: "conflict", Msg: fmt.Sprintf(f, a...)}
}
func Unavailable(f string, a ...any) *Error {
	return &Error{Status: 503, Code: "unavailable", Msg: fmt.Sprintf(f, a...)}
}

var ErrUnauthenticated = &Error{Status: 401, Code: "unauthenticated", Msg: "Sign in to continue."}

type Ctx struct {
	App     *App
	W       http.ResponseWriter
	R       *http.Request
	User    *User    // nil on public routes when nobody is signed in
	Session *Session // nil for token callers
}

func (c *Ctx) Context() context.Context { return c.R.Context() }
func (c *Ctx) JSON(status int, v any) error {
	c.W.Header().Set("Content-Type", "application/json; charset=utf-8")
	c.W.Header().Set("Cache-Control", "no-store")
	c.W.WriteHeader(status)
	return json.NewEncoder(c.W).Encode(v)
}
func (c *Ctx) OK(v any) error   { return c.JSON(200, v) }
func (c *Ctx) NoContent() error { c.W.WriteHeader(204); return nil }
func (c *Ctx) Bind(v any) error {
	// A body must arrive in a minute. The deadline is lifted again so that it cannot cancel a slow handler.
	rc := http.NewResponseController(c.W)
	rc.SetReadDeadline(time.Now().Add(time.Minute))
	defer rc.SetReadDeadline(time.Time{})
	d := json.NewDecoder(http.MaxBytesReader(c.W, c.R.Body, 4<<20))
	if err := d.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return BadRequest("The request body is empty.")
		}
		return BadRequest("The request body is not valid: %v", err)
	}
	return nil
}
func (c *Ctx) Param(k string) string { return c.R.PathValue(k) }
func (c *Ctx) ParamID(k string) (ID, error) {
	id, err := ParseID(c.R.PathValue(k))
	if err != nil {
		return id, NotFound("That item")
	}
	return id, nil
}
func (c *Ctx) Query(k string) string { return c.R.URL.Query().Get(k) }
func (c *Ctx) QueryInt(k string, def, max int) int {
	n, err := strconv.Atoi(c.Query(k))
	if err != nil || n < 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}
func (c *Ctx) QueryID(k string) ID { id, _ := ParseID(c.Query(k)); return id }

// IP is the caller's address; X-Forwarded-For is honoured only from trusted proxies.
func (c *Ctx) IP() string { return c.App.ClientIP(c.R) }
func (a *App) ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	trusted := func(s string) bool {
		ip, err := netip.ParseAddr(s)
		if err != nil {
			return false
		}
		for _, p := range a.Cfg.TrustedProxies {
			if pre, err := netip.ParsePrefix(p); err == nil && pre.Contains(ip.Unmap()) {
				return true
			}
		}
		return false
	}
	if !trusted(host) {
		return host
	}
	parts := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(parts) - 1; i >= 0; i-- {
		p := strings.TrimSpace(parts[i])
		if p == "" {
			continue
		}
		if _, err := netip.ParseAddr(p); err != nil {
			break
		}
		host = p
		if !trusted(p) {
			break
		}
	}
	return host
}

type route struct {
	public, noOrigin bool
	perm             string
	rate             int
	noGuest          bool
}
type Opt func(*route)

func Public() Opt            { return func(r *route) { r.public = true } }   // no sign-in required
func CrossOrigin() Opt       { return func(r *route) { r.noOrigin = true } } // machine callers with their own secret
func Perm(p string) Opt      { return func(r *route) { r.perm = p } }        // system permission, e.g. "users.manage"
func NoGuests() Opt          { return func(r *route) { r.noGuest = true } }
func Rate(perMinute int) Opt { return func(r *route) { r.rate = perMinute } } // per user (or address when public), per pod

// Handle registers a route such as "POST /api/v1/channels/{id}/messages". Every route is authenticated unless Public().
func (a *App) Handle(pattern string, h func(*Ctx) error, opts ...Opt) {
	rt := route{}
	for _, o := range opts {
		o(&rt)
	}
	a.Routes = append(a.Routes, pattern)
	a.Mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		c := &Ctx{App: a, W: w, R: r}
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		c.W = sw
		defer func() {
			p := recover()
			if p == http.ErrAbortHandler {
				panic(p) // a handler cuts the connection so that a partial file does not look complete
			}
			if p != nil {
				a.Log.Error("handler panicked", "route", pattern, "panic", p, "stack", string(debug.Stack()))
				if sw.status == 0 {
					a.fail(c, pattern, errors.New("panic"))
				}
			}
			a.Metrics.Observe("idaten_http_request_duration_seconds", time.Since(start).Seconds(), "route", pattern, "code", strconv.Itoa(max(sw.status, 200)/100)+"xx")
		}()
		if err := a.guard(c, &rt, pattern); err != nil {
			a.fail(c, pattern, err)
			return
		}
		if err := h(c); err != nil {
			a.fail(c, pattern, err)
		}
	})
}

func (a *App) guard(c *Ctx, rt *route, pattern string) error {
	if !rt.noOrigin {
		if err := a.xop.Check(c.R); err != nil {
			return Forbidden("This request came from another site and was blocked.")
		}
	}
	u, s, err := a.Authenticate(c.R)
	if err != nil {
		if !rt.public {
			return err
		}
	} else {
		c.User, c.Session = u, s
	}
	if !rt.public && c.User == nil {
		return ErrUnauthenticated
	}
	if n := a.Cfg.RequestsPerMinute; n > 0 && c.User != nil && !a.limits.allow("*|"+c.User.ID.String(), n) {
		return tooMany(c)
	}
	if rt.rate > 0 {
		k := pattern + "|" + c.IP()
		if c.User != nil {
			k = pattern + "|" + c.User.ID.String()
		}
		if !a.limits.allow(k, rt.rate) {
			return tooMany(c)
		}
	}
	if rt.noGuest && c.User.IsGuest {
		return Forbidden("Guests cannot do this.")
	}
	if rt.perm != "" && !c.User.Can(rt.perm) {
		a.Audit(c, "permission.denied", "route", pattern, map[string]any{"permission": rt.perm}, "denied")
		return Forbidden("You need the %q permission to do this.", rt.perm)
	}
	return nil
}

func tooMany(c *Ctx) error {
	c.W.Header().Set("Retry-After", "10")
	return &Error{Status: 429, Code: "rate_limited", Msg: "Too many requests. Wait a few seconds and try again."}
}

func (a *App) fail(c *Ctx, pattern string, err error) {
	var e *Error
	if !errors.As(err, &e) {
		var pe *pgconn.PgError
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			e = NotFound("That item")
		case errors.Is(err, context.Canceled):
			e = &Error{Status: 499, Code: "canceled", Msg: "Canceled."}
		case errors.As(err, &pe) && pe.Code == "23505":
			e = Conflict("That name is already taken.")
		case errors.As(err, &pe) && (pe.Code == "22021" || pe.Code == "22P05"):
			e = BadRequest("The request contains characters that are not text.")
		case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &pe) && (pe.Code == "55P03" || pe.Code == "57014"): // a lock or statement timeout
			a.Log.Warn("request timed out in the database", "route", pattern, "err", err)
			e = Unavailable("The server is busy. Try again in a moment.")
		case databaseDown(err):
			a.Log.Warn("database unavailable", "route", pattern, "err", err)
			c.W.Header().Set("Retry-After", "2")
			e = Unavailable("The database is briefly unavailable. Nothing was lost; try again in a moment.")
		default:
			a.Log.Error("request failed", "route", pattern, "err", err)
			e = &Error{Status: 500, Code: "internal", Msg: "The server hit an unexpected problem. Try again; if it keeps happening, tell your admin."}
		}
	}
	if sw, ok := c.W.(*statusWriter); ok && sw.status != 0 {
		return
	}
	c.JSON(e.Status, map[string]any{"error": e})
}

// databaseDown tells an outage or failover from a fault in the request.
func databaseDown(err error) bool {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return strings.HasPrefix(pe.Code, "08") || strings.HasPrefix(pe.Code, "57P") || pe.Code == "53300" || pe.Code == "25006" // connection, shutdown, too many clients, demoted to standby
	}
	var ce *pgconn.ConnectError
	var ne net.Error
	return errors.As(err, &ce) || errors.As(err, &ne) || pgconn.SafeToRetry(err) || errors.Is(err, io.ErrUnexpectedEOF)
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(n int) {
	if s.status == 0 {
		s.status = n
	}
	s.ResponseWriter.WriteHeader(n)
}
func (s *statusWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = 200
	}
	// Each write has a minute. A reader that stalls must not hold a database connection or a stored file open.
	http.NewResponseController(s.ResponseWriter).SetWriteDeadline(time.Now().Add(time.Minute))
	return s.ResponseWriter.Write(b)
}
func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

type limiter struct {
	mu    sync.Mutex
	m     map[string]*bucket
	swept time.Time
}
type bucket struct {
	tokens float64
	at     time.Time
}

func (l *limiter) allow(k string, perMin int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if l.m == nil {
		l.m = map[string]*bucket{}
	}
	if now.Sub(l.swept) > time.Minute {
		for k, b := range l.m {
			if now.Sub(b.at) > 2*time.Minute {
				delete(l.m, k)
			}
		}
		l.swept = now
	}
	b := l.m[k]
	if b == nil {
		b = &bucket{tokens: float64(perMin), at: now}
		l.m[k] = b
	}
	b.tokens = min(float64(perMin), b.tokens+now.Sub(b.at).Seconds()*float64(perMin)/60)
	b.at = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// SecurityHeaders wraps the whole server.
func (a *App) SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Permissions-Policy", "camera=(self), microphone=(self), display-capture=(self), geolocation=()")
		ws := "wss://" + a.Cfg.PublicURL.Host
		if a.Cfg.PublicURL.Scheme == "http" {
			ws = "ws://" + a.Cfg.PublicURL.Host
		}
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; media-src 'self' blob:; style-src 'self' 'unsafe-inline'; connect-src 'self' "+ws+"; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'; worker-src 'self'")
		if a.Cfg.PublicURL.Scheme == "https" {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}
