package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"muster/internal/core"
	"muster/internal/core/coretest"
)

// idp is a small OpenID provider: enough to drive every path, with switches for the failures Keycloak cannot be
// made to produce on demand. The real flow is exercised by test/keycloak/e2e.py.
type idp struct {
	t       *testing.T
	srv     *httptest.Server
	mu      sync.Mutex
	key     *rsa.PrivateKey
	kid     string
	claims  map[string]map[string]any // by subject
	codes   map[string][2]string      // code -> subject, nonce
	refresh string                    // "", "invalid_grant" or "down"
	jwks    atomic.Int32
}

func newIDP(t *testing.T) *idp {
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	p := &idp{t: t, key: k, kid: "k1", claims: map[string]map[string]any{}, codes: map[string][2]string{}}
	p.srv = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.srv.Close)
	return p
}

func (p *idp) token(sub, nonce string) string {
	c := map[string]any{"iss": p.srv.URL, "aud": "muster", "azp": "muster", "sub": sub, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix(), "sid": "sid-" + sub}
	maps.Copy(c, p.claims[sub])
	if nonce != "" {
		c["nonce"] = nonce
	}
	return signRS(p.t, p.key, map[string]any{"alg": "RS256", "kid": p.kid}, c)
}

func (p *idp) serve(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := json.NewEncoder(w)
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		out.Encode(metadata{Issuer: p.srv.URL, Authorize: p.srv.URL + "/auth", Token: p.srv.URL + "/token", JWKS: p.srv.URL + "/jwks", EndSession: p.srv.URL + "/logout"})
	case "/jwks":
		p.jwks.Add(1)
		out.Encode(map[string]any{"keys": []jwk{{Kid: p.kid, Kty: "RSA", Use: "sig", N: b64.EncodeToString(p.key.N.Bytes()), E: b64.EncodeToString(big.NewInt(int64(p.key.E)).Bytes())}}})
	case "/token":
		if id, secret, _ := r.BasicAuth(); id != "muster" || secret != "s3cret" {
			w.WriteHeader(401)
			return
		}
		sub, nonce := "", ""
		if r.PostFormValue("grant_type") == "refresh_token" {
			switch p.refresh {
			case "down":
				w.WriteHeader(503)
				return
			case "invalid_grant":
				w.WriteHeader(400)
				io.WriteString(w, `{"error":"invalid_grant"}`)
				return
			}
			sub = strings.TrimPrefix(r.PostFormValue("refresh_token"), "refresh-")
		} else {
			c, ok := p.codes[r.PostFormValue("code")]
			if !ok || r.PostFormValue("code_verifier") == "" {
				w.WriteHeader(400)
				io.WriteString(w, `{"error":"invalid_grant"}`)
				return
			}
			delete(p.codes, r.PostFormValue("code"))
			sub, nonce = c[0], c[1]
		}
		out.Encode(tokens{ID: p.token(sub, nonce), Access: "opaque", Refresh: "refresh-" + sub})
	}
}

func setup(t *testing.T) (*coretest.Env, *idp) {
	p := newIDP(t)
	e := coretest.New(t, func(a *core.App) {
		o := &a.Cfg.OIDC
		o.Issuer, o.ClientID, o.ClientSecret, o.Name = p.srv.URL, "muster", "s3cret", "Test"
		o.UsernameClaim, o.GroupsClaim, o.RolesClaim, o.AdminRole, o.GuestRole = "preferred_username", "groups", "resource_access.muster.roles", "admin", "guest"
		o.AttributeClaims, o.RevalidateEvery = []string{"clearance"}, time.Hour
		a.Cfg.LocalLogin = true
		if os.Getenv("AUTH_TEST_LOG") != "" {
			a.Log = slog.Default()
		}
		Register(a)
	})
	return e, p
}

// browser keeps cookies and does not follow redirects.
type browser struct {
	e       *coretest.Env
	cookies map[string]string
}

func newBrowser(e *coretest.Env) *browser { return &browser{e, map[string]string{}} }

func (b *browser) do(method, path, body string, hdr ...string) (int, string, string) {
	req, _ := http.NewRequest(method, b.e.Srv.URL+path, strings.NewReader(body))
	for k, v := range b.cookies {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	res, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		b.e.T.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	for _, c := range res.Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c.Value
		}
	}
	return res.StatusCode, res.Header.Get("Location"), string(out)
}

// begin starts a sign-in and returns the callback path the provider would send the browser to.
func (b *browser) begin(p *idp, sub string) string {
	code, loc, body := b.do("GET", "/api/v1/auth/oidc/start?to=/t/x", "")
	if code != 302 {
		b.e.T.Fatalf("start: %d %s", code, body)
	}
	u, _ := url.Parse(loc)
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("nonce") == "" {
		b.e.T.Fatalf("authorization request is missing PKCE or nonce: %s", loc)
	}
	p.mu.Lock()
	grant := core.NewID().String()
	p.codes[grant] = [2]string{sub, q.Get("nonce")}
	p.mu.Unlock()
	return "/api/v1/auth/oidc/callback?" + url.Values{"state": {q.Get("state")}, "code": {grant}}.Encode()
}

func (b *browser) signIn(p *idp, sub string) {
	cb := b.begin(p, sub)
	if code, loc, body := b.do("GET", cb, ""); code != 302 || loc != "http://muster.test/t/x" {
		b.e.T.Fatalf("callback: %d %s %s", code, loc, body)
	}
}

func (b *browser) me() (int, me) {
	var m me
	code, _, body := b.do("GET", "/api/v1/me", "")
	json.Unmarshal([]byte(body), &m)
	return code, m
}

func count(e *coretest.Env, sql string, a ...any) (n int) {
	e.T.Helper()
	if err := e.App.DB.QueryRow(context.Background(), sql, a...).Scan(&n); err != nil {
		e.T.Fatal(err)
	}
	return
}

func TestCallbackIsOneTimeAndBoundToTheBrowser(t *testing.T) {
	e, p := setup(t)
	p.claims["s1"] = map[string]any{"preferred_username": "ann", "email": "ann@example.test"}
	b := newBrowser(e)
	cb := b.begin(p, "s1")

	other := newBrowser(e)
	other.begin(p, "s1")
	if code, _, _ := other.do("GET", cb, ""); code != 400 {
		t.Fatalf("another browser finished the flow: %d", code)
	}
	u, _ := url.Parse(cb)
	q := u.Query()
	q.Set("state", q.Get("state")+"x")
	if code, _, _ := b.do("GET", u.Path+"?"+q.Encode(), ""); code != 400 {
		t.Fatalf("tampered state accepted: %d", code)
	}
	kept := maps.Clone(b.cookies)
	if code, _, body := b.do("GET", cb, ""); code != 302 {
		t.Fatalf("the right browser was refused: %d %s", code, body)
	}
	session := b.cookies["muster_session"]
	b.cookies = kept
	if code, _, _ := b.do("GET", cb, ""); code != 400 || b.cookies["muster_session"] != "" {
		t.Fatalf("replayed callback: %d", code)
	}
	if count(e, `SELECT count(*) FROM sessions`) != 1 || session == "" {
		t.Fatal("want exactly one session")
	}

	late := newBrowser(e)
	cb = late.begin(p, "s1")
	e.Exec(`UPDATE oidc_flows SET created_at = now() - interval '11 minutes'`)
	if code, _, _ := late.do("GET", cb, ""); code != 400 {
		t.Fatalf("expired flow accepted: %d", code)
	}
}

func TestProvisioningNeverTakesOverByEmail(t *testing.T) {
	e, p := setup(t)
	local := e.User("ann") // oidc source, no subject, same email and name
	e.Exec(`UPDATE users SET auth_source='local' WHERE id=$1`, local.ID)
	imported, unverified := e.User("imp"), e.User("unv")
	e.Exec(`UPDATE users SET auth_source='import' WHERE id = ANY($1)`, []core.ID{imported.ID, unverified.ID})

	p.claims["s1"] = map[string]any{"preferred_username": "ann", "email": "ann@example.test", "email_verified": true}
	p.claims["s2"] = map[string]any{"preferred_username": "imp2", "email": "imp@example.test", "email_verified": true}
	p.claims["s3"] = map[string]any{"preferred_username": "unv", "email": "unv@example.test", "email_verified": false}
	sign := func(sub string) me {
		b := newBrowser(e)
		b.signIn(p, sub)
		_, m := b.me()
		return m
	}
	if m := sign("s1"); m.ID == local.ID || m.Username != "ann-2" {
		t.Fatalf("an existing account was taken over or not suffixed: %s %s", m.ID, m.Username)
	}
	if m := sign("s2"); m.ID != imported.ID || m.AuthSource != "oidc" {
		t.Fatalf("verified email did not link the imported account")
	}
	if m := sign("s3"); m.ID == unverified.ID || m.Username != "unv-2" {
		t.Fatalf("an unverified email linked an imported account")
	}
	if m := sign("s1"); m.Username != "ann-2" || count(e, `SELECT count(*) FROM users WHERE username LIKE 'ann%'`) != 2 {
		t.Fatalf("second sign-in changed the username or made another account: %s", m.Username)
	}
}

func TestSyncAddsAndRemovesOnlyItsOwn(t *testing.T) {
	e, p := setup(t)
	owner := e.User("owner")
	team, manualTeam := e.Team("linked", owner), e.Team("manual", owner)
	secret := e.Channel(team, "private", "secret", owner)
	e.Exec(`UPDATE channels SET access_policy='{"all":[{"attr":"clearance","op":"in","values":["secret"]}]}' WHERE id=$1`, secret)

	p.claims["s1"] = map[string]any{"preferred_username": "ann", "email": "a@x.test", "clearance": []string{"secret"}, "groups": []string{"/platform"},
		"resource_access": map[string]any{"muster": map[string]any{"roles": []string{"admin", "compliance_officer", "nonsense"}}}}
	b := newBrowser(e)
	b.signIn(p, "s1")
	_, m := b.me()
	if strings.Join(m.Roles, ",") != "compliance_officer,system_admin" {
		t.Fatalf("roles = %v", m.Roles)
	}
	ctx := context.Background()
	uid := m.ID
	// An admin grants a role and a membership by hand; sync must leave both.
	e.Exec(`UPDATE users SET roles = roles || '{viewer}' WHERE id=$1`, uid)
	if err := e.App.Tx(ctx, func(tx *core.Tx) error { return tx.AddTeamMember(ctx, manualTeam, uid, "member", "manual") }); err != nil {
		t.Fatal(err)
	}
	var gid core.ID
	if err := e.App.DB.QueryRow(ctx, `SELECT id FROM groups WHERE external_id='/platform'`).Scan(&gid); err != nil {
		t.Fatal(err)
	}
	for _, l := range [][3]string{{"team", team.String(), "false"}, {"channel", secret.String(), "true"}, {"team", manualTeam.String(), "true"}, {"role", "user_manager", "false"}} {
		e.Exec(`INSERT INTO group_links(id,group_id,kind,target,as_admin) VALUES($1,$2,$3,$4,$5::boolean)`, core.NewID(), gid, l[0], l[1], l[2])
	}
	if err := SyncGroups(ctx, e.App, core.ID{}); err != nil {
		t.Fatal(err)
	}
	inTeam := func(tm core.ID, role string) bool {
		return count(e, `SELECT count(*) FROM team_members WHERE team_id=$1 AND user_id=$2 AND role=$3`, tm, uid, role) == 1
	}
	inSecret := func() bool {
		return count(e, `SELECT count(*) FROM channel_members WHERE channel_id=$1 AND user_id=$2`, secret, uid) == 1
	}
	if !inTeam(team, "member") || !inSecret() || !inTeam(manualTeam, "admin") {
		t.Fatal("group links were not applied")
	}

	// Clearance is withdrawn: the access rule removes the channel although the group still links it.
	p.claims["s1"]["clearance"] = nil
	b.signIn(p, "s1")
	if inSecret() {
		t.Fatal("still in a channel after losing the clearance it requires")
	}
	p.claims["s1"]["clearance"] = []string{"secret"}
	b.signIn(p, "s1")
	if !inSecret() {
		t.Fatal("clearance restored but the channel was not")
	}

	// Leaving the group and losing the Keycloak roles.
	delete(p.claims["s1"], "groups")
	delete(p.claims["s1"], "resource_access")
	b.signIn(p, "s1")
	_, m = b.me()
	if strings.Join(m.Roles, ",") != "viewer" {
		t.Fatalf("after losing roles: %v", m.Roles)
	}
	if count(e, `SELECT count(*) FROM team_members WHERE team_id=$1 AND user_id=$2`, team, uid) != 0 || inSecret() {
		t.Fatal("group memberships were not removed")
	}
	if !inTeam(manualTeam, "member") {
		t.Fatal("a manual membership was removed, or admin granted by sync was not taken back")
	}
}

func TestRevalidation(t *testing.T) {
	e, p := setup(t)
	p.claims["s1"] = map[string]any{"preferred_username": "ann", "resource_access": map[string]any{"muster": map[string]any{"roles": []string{"admin"}}}}
	b := newBrowser(e)
	b.signIn(p, "s1")
	due := func() { e.Exec(`UPDATE sessions SET checked_at = now() - interval '2 hours', checking_until = NULL`) }

	p.refresh = "down"
	due()
	if code, _ := b.me(); code != 200 {
		t.Fatalf("session ended because the provider was unreachable: %d", code)
	}
	p.refresh = ""
	delete(p.claims["s1"], "resource_access")
	due()
	if code, m := b.me(); code != 200 || len(m.Roles) != 0 {
		t.Fatalf("role not removed on revalidation: %d %v", code, m.Roles)
	}
	p.refresh = "invalid_grant"
	due()
	if code, _ := b.me(); code != 401 {
		t.Fatalf("session survived invalid_grant: %d", code)
	}
	if count(e, `SELECT count(*) FROM sessions`) != 0 || count(e, `SELECT count(*) FROM events WHERE type='session.revoked'`) != 1 {
		t.Fatal("session row or revocation event missing")
	}
}

func TestBackChannelLogout(t *testing.T) {
	e, p := setup(t)
	p.claims["s1"] = map[string]any{"preferred_username": "ann"}
	p.claims["s2"] = map[string]any{"preferred_username": "bob"}
	a, b := newBrowser(e), newBrowser(e)
	a.signIn(p, "s1")
	b.signIn(p, "s2")
	tok := signRS(t, p.key, map[string]any{"alg": "RS256", "kid": p.kid, "typ": "logout+jwt"}, map[string]any{"iss": p.srv.URL, "aud": "muster", "iat": time.Now().Unix(),
		"jti": "j-1", "sub": "s1", "sid": "sid-s1", "events": map[string]any{logoutEvent: map[string]any{}}})
	post := func(tok string) int {
		code, _, _ := newBrowser(e).do("POST", "/api/v1/auth/oidc/backchannel-logout", url.Values{"logout_token": {tok}}.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		return code
	}
	if code := post(tok[:len(tok)-4] + "AAAA"); code != 400 {
		t.Fatalf("forged logout token: %d", code)
	}
	if code := post(tok); code != 200 {
		t.Fatalf("logout token refused: %d", code)
	}
	if code, _ := a.me(); code != 401 {
		t.Fatalf("session survived back-channel logout: %d", code)
	}
	if code, _ := b.me(); code != 200 {
		t.Fatalf("another person's session ended: %d", code)
	}
	if code := post(tok); code != 400 {
		t.Fatalf("replayed logout token: %d", code)
	}
}

func TestSigningKeyRotation(t *testing.T) {
	e, p := setup(t)
	p.claims["s1"] = map[string]any{"preferred_username": "ann"}
	b := newBrowser(e)
	b.signIn(p, "s1")
	rotate := func(kid string) {
		p.mu.Lock()
		p.key, _ = rsa.GenerateKey(rand.Reader, 2048)
		p.kid = kid
		p.mu.Unlock()
	}
	rotate("k2")
	b.signIn(p, "s1")
	if n := p.jwks.Load(); n != 2 {
		t.Fatalf("want one refetch for the new key, fetched %d times", n)
	}
	rotate("k3") // within the limit: refused, and no further fetch
	cb := b.begin(p, "s1")
	if code, _, _ := b.do("GET", cb, ""); code != 400 || p.jwks.Load() != 2 {
		t.Fatalf("unknown key ids must not cause unlimited refetches: %d fetches, status %d", p.jwks.Load(), code)
	}
}

func TestLocalAccountsAndTokens(t *testing.T) {
	e, _ := setup(t)
	ctx := context.Background()
	const pw = "correct horse battery staple"
	if err := CreateAdmin(ctx, e.App, []string{"root", "root@example.test"}, strings.NewReader("short\n")); err == nil {
		t.Fatal("short password accepted")
	}
	if err := CreateAdmin(ctx, e.App, []string{"root", "root@example.test"}, strings.NewReader(pw+"\n")); err != nil {
		t.Fatal(err)
	}
	login := func(user, pass string) (*browser, int, string) {
		b := newBrowser(e)
		body, _ := json.Marshal(map[string]string{"username": user, "password": pass})
		code, _, out := b.do("POST", "/api/v1/auth/local", string(body))
		return b, code, out
	}
	b, code, out := login("Root", pw)
	if code != 204 {
		t.Fatalf("login: %d %s", code, out)
	}
	_, c1, m1 := login("root", "wrong wrong wrong wrong")
	_, c2, m2 := login("nobody", "wrong wrong wrong wrong")
	if c1 != 401 || c2 != 401 || m1 != m2 {
		t.Fatalf("known and unknown names answer differently: %d %s / %d %s", c1, m1, c2, m2)
	}

	code, _, out = b.do("POST", "/api/v1/me/tokens", `{"name":"ci"}`)
	var tok accessToken
	json.Unmarshal([]byte(out), &tok)
	if code != 200 || !strings.HasPrefix(tok.Token, "mst_") {
		t.Fatalf("create token: %d %s", code, out)
	}
	bearer := func(method, path, body string) int {
		code, _, _ := newBrowser(e).do(method, path, body, "Authorization", "Bearer "+tok.Token)
		return code
	}
	if bearer("GET", "/api/v1/me", "") != 200 {
		t.Fatal("token refused")
	}
	if bearer("POST", "/api/v1/me/tokens", `{"name":"again"}`) != 403 {
		t.Fatal("a token created another token")
	}
	if count(e, `SELECT count(*) FROM access_tokens WHERE token_hash=$1`, core.HashToken(tok.Token)) != 1 {
		t.Fatal("token is not stored as its hash")
	}
	e.Exec(`UPDATE users SET deactivated_at=now() WHERE username='root'`)
	if code, _ := b.me(); code != 401 || bearer("GET", "/api/v1/me", "") != 401 {
		t.Fatal("a deactivated account still works")
	}
	if _, code, _ := login("root", pw); code != 401 {
		t.Fatal("a deactivated account signed in")
	}
	// Running the command again repairs the account.
	if err := CreateAdmin(ctx, e.App, []string{"root", "root@example.test"}, strings.NewReader(pw)); err != nil {
		t.Fatal(err)
	}
	for range freeAttempts {
		login("root", "wrong wrong wrong wrong")
	}
	if _, code, _ := login("root", pw); code != 429 {
		t.Fatalf("no lock after %d wrong passwords: %d", freeAttempts, code)
	}
}

// An install runs "admin -first" at every start. It must make the first admin once and never touch an account after that.
func TestFirstAdminIsMadeOnce(t *testing.T) {
	e, _ := setup(t)
	ctx := context.Background()
	hash := func(name string) (h string) {
		e.App.DB.QueryRow(ctx, `SELECT password_hash FROM users WHERE username=$1`, name).Scan(&h)
		return
	}
	first := func(name, pw string) {
		t.Helper()
		if err := CreateAdmin(ctx, e.App, []string{"-first", name, name + "@example.test"}, strings.NewReader(pw)); err != nil {
			t.Fatal(err)
		}
	}
	first("boss", "the first long password")
	before := hash("boss")
	if before == "" {
		t.Fatal("no admin was made")
	}
	first("boss", "a second long password")
	first("other", "a third long password")
	if hash("boss") != before || hash("other") != "" {
		t.Fatal("a later start changed the admin")
	}
}

func TestTermsAndRevokeUser(t *testing.T) {
	e, p := setup(t)
	p.claims["s1"] = map[string]any{"preferred_username": "ann"}
	b := newBrowser(e)
	b.signIn(p, "s1")
	id := core.NewID()
	e.Exec(`INSERT INTO terms_of_service(id,body) VALUES($1,'Be careful.')`, id)
	_, m := b.me()
	if m.TermsRequired == nil || m.TermsRequired.ID != id {
		t.Fatalf("terms not required: %+v", m.TermsRequired)
	}
	if code, _, _ := b.do("POST", "/api/v1/me/terms", `{"id":"`+core.NewID().String()+`"}`); code != 409 {
		t.Fatalf("accepted a different version: %d", code)
	}
	if code, _, out := b.do("POST", "/api/v1/me/terms", `{"id":"`+id.String()+`"}`); code != 204 {
		t.Fatalf("accept: %d %s", code, out)
	}
	if _, m = b.me(); m.TermsRequired != nil {
		t.Fatal("terms still required")
	}
	if err := RevokeUser(context.Background(), e.App, m.ID); err != nil {
		t.Fatal(err)
	}
	if code, _ := b.me(); code != 401 {
		t.Fatalf("session survived RevokeUser: %d", code)
	}
}
