package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"muster/internal/core"

	"github.com/jackc/pgx/v5"
)

const (
	flowTTL      = 10 * time.Minute
	callbackPath = "/api/v1/auth/oidc/callback"
	recheckAfter = 2 * time.Second
)

func (s *service) cookieName(base string) string {
	if s.app.Cfg.PublicURL.Scheme == "https" {
		return "__Host-" + base
	}
	return base
}

func (s *service) setCookie(c *core.Ctx, base, value string, ttl time.Duration) {
	ck := &http.Cookie{Name: s.cookieName(base), Value: value, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: s.app.Cfg.PublicURL.Scheme == "https", MaxAge: int(ttl.Seconds())}
	if value == "" {
		ck.MaxAge = -1
	}
	http.SetCookie(c.W, ck)
}

func (s *service) cookie(r *http.Request, base string) string {
	if ck, err := r.Cookie(s.cookieName(base)); err == nil {
		return ck.Value
	}
	return ""
}

var errorPage = template.Must(template.New("e").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Sign-in problem</title>
<style>body{font:16px/1.5 system-ui,sans-serif;max-width:34rem;margin:15vh auto;padding:0 1.5rem;color-scheme:light dark}a{margin-right:1.5rem}</style></head>
<body><h1>You are not signed in</h1><p>{{.Message}}</p><p><a href="{{.Retry}}">Try again</a><a href="{{.Home}}">Back to the start page</a></p></body></html>`))

// fail shows a browser what went wrong; these routes are reached by navigation, not by the interface's code.
func (s *service) fail(c *core.Ctx, status int, format string, a ...any) error {
	c.W.Header().Set("Content-Type", "text/html; charset=utf-8")
	c.W.Header().Set("Cache-Control", "no-store")
	c.W.WriteHeader(status)
	base := s.app.Cfg.PublicURL.String()
	return errorPage.Execute(c.W, map[string]string{"Message": fmt.Sprintf(format, a...), "Retry": base + "/api/v1/auth/oidc/start", "Home": base + "/"})
}

// localPath accepts only a path on this server as the place to land after signing in.
func localPath(to string) string {
	if !strings.HasPrefix(to, "/") || strings.HasPrefix(to, "//") || len(to) > 2048 ||
		strings.ContainsFunc(to, func(r rune) bool { return r == '\\' || unicode.IsControl(r) }) {
		return "/"
	}
	u, err := url.Parse(to)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return "/"
	}
	return to
}

func (s *service) redirectURI() string { return s.app.Cfg.PublicURL.String() + callbackPath }

func (s *service) start(c *core.Ctx) error {
	if s.idp == nil {
		return s.fail(c, 404, "Single sign-on is not set up on this server.")
	}
	m, err := s.idp.metadata(c.Context())
	if err != nil {
		s.app.Log.Error("oidc discovery failed", "err", err)
		return s.fail(c, 503, "%s is not answering, so you cannot sign in right now. Wait a minute and try again. If it keeps happening, tell your admin.", s.app.Cfg.OIDC.Name)
	}
	authURL, err := url.Parse(s.idp.browser(m.Authorize))
	if err != nil {
		return err
	}
	state, _ := core.Token("")
	nonce, _ := core.Token("")
	verifier, _ := core.Token("")
	// One binding secret per browser, so sign-ins started in two tabs both finish.
	binding := s.cookie(c.R, "muster_login")
	if len(binding) != 43 {
		binding, _ = core.Token("")
	}
	if _, err := s.app.DB.Exec(c.Context(), `INSERT INTO oidc_flows(state,nonce,verifier,redirect_to,binding_hash) VALUES($1,$2,$3,$4,$5)`,
		state, nonce, verifier, localPath(c.Query("to")), core.HashToken(binding)); err != nil {
		return err
	}
	s.setCookie(c, "muster_login", binding, flowTTL)
	challenge := sha256.Sum256([]byte(verifier))
	q := authURL.Query()
	for k, v := range map[string]string{
		"response_type": "code", "client_id": s.app.Cfg.OIDC.ClientID, "redirect_uri": s.redirectURI(),
		"scope": strings.Join(s.scopes(), " "), "state": state, "nonce": nonce,
		"code_challenge": b64.EncodeToString(challenge[:]), "code_challenge_method": "S256",
	} {
		q.Set(k, v)
	}
	authURL.RawQuery = q.Encode()
	c.W.Header().Set("Cache-Control", "no-store")
	http.Redirect(c.W, c.R, authURL.String(), http.StatusFound)
	return nil
}

func (s *service) scopes() []string {
	sc := s.app.Cfg.OIDC.Scopes
	if !slices.Contains(sc, "openid") {
		sc = append([]string{"openid"}, sc...)
	}
	return sc
}

const expiredMsg = "This sign-in link was already used, has expired, or was started in a different browser."

func (s *service) callback(c *core.Ctx) error {
	if s.idp == nil {
		return s.fail(c, 404, "Single sign-on is not set up on this server.")
	}
	refuse := func(status int, reason, format string, a ...any) error {
		s.app.Audit(c, "login", "user", "", map[string]any{"method": "oidc", "reason": reason}, "failure")
		s.app.Metrics.Inc("muster_auth_logins_total", "method", "oidc", "outcome", "failure")
		return s.fail(c, status, format, a...)
	}
	state, code, binding := c.Query("state"), c.Query("code"), s.cookie(c.R, "muster_login")
	if state == "" || binding == "" {
		return refuse(400, "no state or binding cookie", expiredMsg)
	}
	// Deleting is what makes a flow one-time. The binding hash is part of the match, so another browser cannot use it up.
	var nonce, verifier, to string
	err := s.app.DB.QueryRow(c.Context(), `DELETE FROM oidc_flows WHERE state=$1 AND binding_hash=$2 AND created_at > now() - make_interval(secs=>$3::float8) RETURNING nonce,verifier,redirect_to`,
		state, core.HashToken(binding), flowTTL.Seconds()).Scan(&nonce, &verifier, &to)
	if core.IsNoRows(err) {
		return refuse(400, "unknown, used or expired state", expiredMsg)
	}
	if err != nil {
		return err
	}
	if iss := c.Query("iss"); iss != "" && subtle.ConstantTimeCompare([]byte(iss), []byte(s.app.Cfg.OIDC.Issuer)) != 1 {
		return refuse(400, "wrong issuer in response", "The reply came from an unexpected sign-in service.")
	}
	if e := c.Query("error"); e != "" || code == "" {
		return refuse(400, "provider error: "+core.Truncate(e, 100), "%s did not complete the sign-in: %s", s.app.Cfg.OIDC.Name, core.Truncate(c.Query("error_description")+" "+e, 200))
	}
	tok, err := s.idp.token(c.Context(), url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {s.redirectURI()}, "code_verifier": {verifier}})
	if err != nil {
		s.app.Log.Error("oidc code exchange failed", "err", err)
		return refuse(502, "code exchange failed", "%s would not finish the sign-in. Try again; if it keeps happening, ask your admin to check the client secret.", s.app.Cfg.OIDC.Name)
	}
	idt, err := s.idp.verify(c.Context(), tok.ID)
	if err == nil {
		err = idt.checkID(s.app.Cfg.OIDC.Issuer, s.app.Cfg.OIDC.ClientID, nonce, tok.Access, time.Now())
	}
	if err != nil {
		s.app.Log.Error("oidc id token rejected", "err", err)
		return refuse(400, "id token rejected", "The sign-in reply could not be verified. Ask your admin to check the server logs.")
	}
	who := s.identity(c.Context(), idt, tok.Access)
	if !s.allowedIn(who.groups) {
		return refuse(403, "not in a required group: "+who.username, "Your account is not in a group that may use this system. Ask your admin for access.")
	}
	uid, err := s.provision(c.Context(), who)
	var refused *core.Error
	if errors.As(err, &refused) {
		return refuse(refused.Status, refused.Msg, "%s", refused.Msg)
	}
	if err != nil {
		return err
	}
	if err := s.newSession(c, uid, idt.claims.str("sid"), tok.ID, tok.Refresh); err != nil {
		return err
	}
	s.setCookie(c, "muster_login", "", 0)
	c.W.Header().Set("Cache-Control", "no-store")
	http.Redirect(c.W, c.R, s.app.Cfg.PublicURL.String()+localPath(to), http.StatusFound)
	return nil
}

// identity reads who the token describes. Groups and roles are taken from the ID token; if the provider's mappers
// only put them in the access token (Keycloak's default), they are read from there once it has been verified.
func (s *service) identity(ctx context.Context, idt *jws, access string) *identity {
	o := s.app.Cfg.OIDC
	c := idt.claims
	var at claims
	loaded := false
	list := func(path string) []string {
		if _, ok := c.lookup(path); ok {
			return c.list(path)
		}
		if !loaded {
			loaded = true
			if t, err := s.idp.verify(ctx, access); err == nil && t.claims.str("iss") == o.Issuer && t.claims.str("sub") == c.str("sub") && t.claims.str("azp") == o.ClientID {
				at = t.claims
			}
		}
		return at.list(path)
	}
	name := c.str("name")
	if name == "" {
		name = strings.TrimSpace(c.str("given_name") + " " + c.str("family_name"))
	}
	verified, _ := c["email_verified"].(bool)
	id := &identity{issuer: o.Issuer, subject: c.str("sub"), username: c.str(o.UsernameClaim), email: strings.ToLower(strings.TrimSpace(c.str("email"))),
		emailVerified: verified, name: name, groups: list(o.GroupsClaim), roles: list(o.RolesClaim), attrs: map[string][]string{}}
	for _, path := range o.AttributeClaims {
		key := path[strings.LastIndex(path, ".")+1:]
		id.managed = append(id.managed, key)
		if v := list(path); len(v) > 0 {
			id.attrs[key] = v
		}
	}
	return id
}

// allowedIn applies MUSTER_OIDC_REQUIRED_GROUPS: the person must be in at least one.
func (s *service) allowedIn(groups []string) bool {
	req := s.app.Cfg.OIDC.RequiredGroups
	return len(req) == 0 || slices.ContainsFunc(groups, func(g string) bool {
		return slices.ContainsFunc(req, func(r string) bool { return strings.TrimPrefix(r, "/") == strings.TrimPrefix(g, "/") })
	})
}

// backchannel ends sessions when the provider says a person signed out there (or an admin signed them out).
func (s *service) backchannel(c *core.Ctx) error {
	c.W.Header().Set("Cache-Control", "no-store")
	// Keycloak pools connections and does not notice one that a restarted pod has closed; the next logout would be lost.
	c.W.Header().Set("Connection", "close")
	if s.idp == nil {
		return core.NotFound("Single sign-on")
	}
	c.R.Body = http.MaxBytesReader(c.W, c.R.Body, 64<<10)
	t, err := s.idp.verify(c.Context(), c.R.PostFormValue("logout_token"))
	if err == nil {
		err = t.checkLogout(s.app.Cfg.OIDC.Issuer, s.app.Cfg.OIDC.ClientID, time.Now())
	}
	if errors.Is(err, errUnreachable) {
		return core.Unavailable("The logout token cannot be checked right now.")
	}
	if err != nil {
		s.app.Audit(c, "session.backchannel_logout", "session", "", map[string]any{"reason": err.Error()}, "failure")
		return core.BadRequest("The logout token is not valid: %v", err)
	}
	sid, sub, jti := t.claims.str("sid"), t.claims.str("sub"), t.claims.str("jti")
	ended := 0
	ctx := c.Context()
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO auth_logout_jti(jti,expires_at) VALUES($1, now() + interval '15 minutes') ON CONFLICT DO NOTHING`, jti)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return core.BadRequest("This logout token was already used.")
		}
		rows, err := tx.Query(ctx, `DELETE FROM sessions s USING users u WHERE u.id=s.user_id AND u.oidc_issuer=$1
			AND ($2='' OR s.oidc_sid=$2) AND ($3='' OR u.oidc_subject=$3) RETURNING s.id,s.user_id`, s.app.Cfg.OIDC.Issuer, sid, sub)
		if err != nil {
			return err
		}
		ended, err = countRevoked(ctx, tx, rows)
		return err
	})
	if err != nil {
		return err
	}
	s.app.Audit(c, "session.backchannel_logout", "session", sid, map[string]any{"subject": sub, "sessionsEnded": ended}, "success")
	if sub != "" {
		s.app.Go(func() { s.recheck(sub) })
	}
	c.W.WriteHeader(http.StatusOK)
	return nil
}

// recheck asks about a person's other sessions soon after a logout. Keycloak's "sign out all sessions" sends one
// logout token even when several sessions end, so the rest are found by refreshing them. The wait lets the provider
// finish: it sends the token before the sign-out is committed.
func (s *service) recheck(subject string) {
	time.Sleep(recheckAfter)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	rows, err := s.app.DB.Query(ctx, `UPDATE sessions s SET checked_at='epoch' FROM users u WHERE u.id=s.user_id AND u.oidc_issuer=$1 AND u.oidc_subject=$2 RETURNING s.id`,
		s.app.Cfg.OIDC.Issuer, subject)
	if err != nil {
		s.app.Log.Error("could not recheck sessions after a logout", "err", err)
		return
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[core.ID])
	if err != nil {
		s.app.Log.Error("could not recheck sessions after a logout", "err", err)
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return // still marked due: the next request checks them
		}
		s.revalidate(ctx, id)
	}
}

// logout ends this session and returns where the browser should go to end the provider's session too.
func (s *service) logout(c *core.Ctx) error {
	base := s.app.Cfg.PublicURL.String() + "/"
	if c.Session == nil {
		return core.BadRequest("Access tokens do not sign out. Delete the token instead.")
	}
	ctx := c.Context()
	var idToken string
	err := s.app.Tx(ctx, func(tx *core.Tx) error {
		if err := tx.QueryRow(ctx, `DELETE FROM sessions WHERE id=$1 RETURNING COALESCE(id_token,'')`, c.Session.ID).Scan(&idToken); err != nil && !core.IsNoRows(err) {
			return err
		}
		return revoked(ctx, tx, c.User.ID, c.Session.ID)
	})
	if err != nil {
		return err
	}
	s.setCookie(c, "muster_session", "", 0)
	s.app.Audit(c, "logout", "user", c.User.ID.String(), nil, "success")
	redirect := base
	if s.idp != nil && idToken != "" {
		if m, err := s.idp.metadata(ctx); err == nil && m.EndSession != "" {
			if u, err := url.Parse(s.idp.browser(m.EndSession)); err == nil {
				q := u.Query()
				q.Set("id_token_hint", idToken)
				q.Set("client_id", s.app.Cfg.OIDC.ClientID)
				q.Set("post_logout_redirect_uri", base)
				u.RawQuery = q.Encode()
				redirect = u.String()
			}
		}
	}
	return c.OK(map[string]string{"redirect": redirect})
}
