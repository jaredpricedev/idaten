package auth

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"idaten/internal/core"
)

func TestTokensNeedARecentSignIn(t *testing.T) {
	e, p := setup(t)
	e.App.Cfg.TokenRequiresLogin = 720 * time.Hour
	p.claims["s1"] = map[string]any{"preferred_username": "ann", "email": "ann@example.test"}
	b := newBrowser(e)
	b.signIn(p, "s1")
	_, m := b.me()
	_, _, out := b.do("POST", "/api/v1/me/tokens", `{"name":"ci"}`)
	var tok accessToken
	json.Unmarshal([]byte(out), &tok)
	try := func(token string) (int, string) {
		code, _, body := newBrowser(e).do("GET", "/api/v1/me", "", "Authorization", "Bearer "+token)
		return code, body
	}
	want := func(what, token string, code int) {
		t.Helper()
		if got, body := try(token); got != code {
			t.Fatalf("%s: %d %s", what, got, body)
		}
	}
	want("fresh sign-in", tok.Token, 200)

	bot, secret := core.NewID(), ""
	e.Exec(`INSERT INTO users(id,username,email,kind,auth_source,owner_id) VALUES($1,'ci-bot','b@bots.invalid','bot','bot',$2)`, bot, m.ID)
	secret, hash := core.Token("mst_")
	e.Exec(`INSERT INTO access_tokens(id,user_id,token_hash,name) VALUES($1,$2,$3,'x')`, core.NewID(), bot, hash)

	e.Exec(`UPDATE users SET idp_checked_at=now()-interval '31 days' WHERE id=$1`, m.ID)
	code, body := try(tok.Token)
	if code != 401 || !strings.Contains(body, "sign_in_required") || !strings.Contains(body, "Sign in to Idaten") {
		t.Fatalf("stale sign-in: %d %s", code, body)
	}
	want("the bot is exempt", secret, 200)
	s := newService(e.App)
	if live, err := s.liveCredentials(t.Context(), nil, []core.ID{tok.ID}); err != nil || live[tok.ID] {
		t.Fatalf("a socket opened with the paused token stays open: %v %v", live, err)
	}

	e.App.Cfg.TokenRequiresLogin = 0
	want("rule off", tok.Token, 200)
	e.App.Cfg.TokenRequiresLogin = 720 * time.Hour
	// A successful session check counts as well as a new sign-in.
	e.Exec(`UPDATE sessions SET checked_at=now()-interval '2 hours'`)
	b.me()
	want("after revalidation", tok.Token, 200)

	e.Exec(`UPDATE users SET deactivated_at=now() WHERE id=$1`, m.ID)
	want("owner deactivated: person", tok.Token, 401)
	want("owner deactivated: bot", secret, 401)
}

func TestImportedAccountNeedsTheExactName(t *testing.T) {
	e, p := setup(t)
	alice := e.User("alice")
	e.Exec(`UPDATE users SET auth_source='import' WHERE id=$1`, alice.ID)
	p.claims["s1"] = map[string]any{"preferred_username": "alice@other.example", "email": "someone@other.example", "email_verified": true}
	p.claims["s2"] = map[string]any{"preferred_username": "Alice", "email": "new@example.test", "email_verified": true}
	sign := func(sub string) core.ID {
		b := newBrowser(e)
		b.signIn(p, sub)
		_, m := b.me()
		return m.ID
	}
	if sign("s1") == alice.ID {
		t.Fatal("alice@other.example took over alice's imported account")
	}
	if sign("s2") != alice.ID {
		t.Fatal("the exact name no longer links")
	}
}
