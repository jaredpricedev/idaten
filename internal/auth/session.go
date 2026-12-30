package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"idaten/internal/core"

	"github.com/jackc/pgx/v5"
)

const sessionLabel = "sessions.refresh"

func errEnded() error {
	return &core.Error{Status: 401, Code: "unauthenticated", Msg: "Your session has ended. Sign in again."}
}

// authenticate resolves the caller from a bearer token or the session cookie.
func (s *service) authenticate(r *http.Request) (*core.User, *core.Session, error) {
	if h := r.Header.Get("Authorization"); len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		u, err := s.tokenUser(r.Context(), strings.TrimSpace(h[7:]))
		return u, nil, err
	}
	raw := s.cookie(r, "idaten_session")
	if raw == "" {
		return nil, nil, core.ErrUnauthenticated
	}
	ctx := r.Context()
	hash := core.HashToken(raw)
	u, sess, checked, seen, refreshable, err := s.loadSession(ctx, hash)
	if err != nil {
		return nil, nil, err
	}
	if every := s.app.Cfg.OIDC.RevalidateEvery; s.idp != nil && every > 0 && refreshable && time.Since(checked) > every {
		s.revalidate(context.WithoutCancel(ctx), sess.ID)
		if u, sess, _, seen, _, err = s.loadSession(ctx, hash); err != nil {
			return nil, nil, err
		}
	}
	touch := time.Minute
	if idle := s.app.Cfg.SessionIdle; idle > 0 {
		touch = min(touch, idle/4)
	}
	if time.Since(seen) > touch {
		if _, err := s.app.DB.Exec(ctx, `UPDATE sessions SET last_seen_at=now() WHERE id=$1 AND last_seen_at < now() - make_interval(secs=>$2::float8)`, sess.ID, touch.Seconds()); err != nil {
			return nil, nil, err
		}
	}
	return u, sess, nil
}

// loadSession runs for every request, so the session and its person come in one trip. The person is looked up by a
// subquery and not a join: with a join the planner may walk the table of people.
func (s *service) loadSession(ctx context.Context, hash []byte) (u *core.User, sess *core.Session, checked, seen time.Time, refreshable bool, err error) {
	sess = &core.Session{}
	b := &pgx.Batch{}
	b.Queue(`SELECT s.id,s.user_id,s.expires_at,s.checked_at,s.last_seen_at,s.refresh_enc IS NOT NULL FROM sessions s
		WHERE s.token_hash=$1 AND s.expires_at>now() AND (SELECT u.deactivated_at IS NULL FROM users u WHERE u.id=s.user_id) AND ($2::float8<=0 OR s.last_seen_at>now()-make_interval(secs=>$2::float8))`,
		hash, s.app.Cfg.SessionIdle.Seconds()).QueryRow(func(r pgx.Row) error {
		return r.Scan(&sess.ID, &sess.UserID, &sess.ExpiresAt, &checked, &seen, &refreshable)
	})
	b.Queue(core.UserSelect+`WHERE u.id=(SELECT user_id FROM sessions WHERE token_hash=$1)`, hash).QueryRow(func(r pgx.Row) error {
		u, err = core.ScanUser(r)
		return err
	})
	err = s.app.DB.SendBatch(ctx, b).Close()
	if core.IsNoRows(err) {
		err = errEnded()
	}
	return
}

func (s *service) tokenUser(ctx context.Context, token string) (*core.User, error) {
	bad := &core.Error{Status: 401, Code: "unauthenticated", Msg: "That access token is not valid. It may have expired or been deleted."}
	if !strings.HasPrefix(token, "mst_") {
		return nil, bad
	}
	var id, uid core.ID
	var used *time.Time
	var vouched bool
	var u *core.User
	b := &pgx.Batch{}
	b.Queue(`SELECT t.id,t.user_id,t.last_used_at,`+vouchedFor+` FROM access_tokens t JOIN users u ON u.id=t.user_id WHERE t.token_hash=$3 AND `+tokenLives,
		s.app.Cfg.TokenRequiresLogin.Seconds(), s.requiredGroups(), core.HashToken(token)).QueryRow(func(r pgx.Row) error { return r.Scan(&id, &uid, &used, &vouched) })
	b.Queue(core.UserSelect+`WHERE u.id=(SELECT user_id FROM access_tokens WHERE token_hash=$1)`, core.HashToken(token)).QueryRow(func(r pgx.Row) (err error) {
		u, err = core.ScanUser(r)
		return err
	})
	err := s.app.DB.SendBatch(ctx, b).Close()
	if core.IsNoRows(err) {
		return nil, bad
	}
	if err != nil {
		return nil, err
	}
	if !vouched {
		return nil, &core.Error{Status: 401, Code: "sign_in_required", Msg: fmt.Sprintf("This access token is paused because its owner has not signed in through %s recently. Sign in to Idaten in a browser and it works again.", s.app.Cfg.OIDC.Name)}
	}
	if used == nil || time.Since(*used) > time.Minute {
		if _, err := s.app.DB.Exec(ctx, `UPDATE access_tokens SET last_used_at=now() WHERE id=$1`, id); err != nil {
			return nil, err
		}
	}
	u.TokenID = id
	return u, nil
}

// The rules for access token t of user u. $1 is IDATEN_TOKEN_REQUIRES_LOGIN_WITHIN in seconds and $2 the required groups.
// A bot stops with its owner. A Keycloak person must have been in a required group, and been vouched for by the
// provider recently; bots and local accounts have no provider to ask.
const (
	tokenLives = `(t.expires_at IS NULL OR t.expires_at>now()) AND u.deactivated_at IS NULL
		AND (u.owner_id IS NULL OR EXISTS(SELECT 1 FROM users o WHERE o.id=u.owner_id AND o.deactivated_at IS NULL))
		AND (cardinality($2::text[])=0 OR u.auth_source<>'oidc' OR EXISTS(SELECT 1 FROM group_members m JOIN groups g ON g.id=m.group_id
			WHERE m.user_id=u.id AND g.source='oidc' AND ltrim(g.external_id,'/')=ANY($2)))`
	vouchedFor = `($1::float8<=0 OR u.auth_source<>'oidc' OR COALESCE(u.idp_checked_at>now()-make_interval(secs=>$1::float8),false))`
)

func (s *service) requiredGroups() []string {
	out := []string{}
	for _, g := range s.app.Cfg.OIDC.RequiredGroups {
		out = append(out, strings.TrimLeft(g, "/"))
	}
	return out
}

// liveCredentials returns which of these sessions and tokens would still be let in.
func (s *service) liveCredentials(ctx context.Context, sessions, tokens []core.ID) (map[core.ID]bool, error) {
	if sessions == nil {
		sessions = []core.ID{}
	}
	if tokens == nil {
		tokens = []core.ID{}
	}
	rows, err := s.app.DB.Query(ctx, `SELECT t.id FROM access_tokens t JOIN users u ON u.id=t.user_id WHERE t.id=ANY($3) AND `+tokenLives+` AND `+vouchedFor+`
		UNION ALL SELECT x.id FROM sessions x JOIN users u ON u.id=x.user_id WHERE x.id=ANY($4) AND x.expires_at>now() AND u.deactivated_at IS NULL`,
		s.app.Cfg.TokenRequiresLogin.Seconds(), s.requiredGroups(), tokens, sessions)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[core.ID])
	live := map[core.ID]bool{}
	for _, id := range ids {
		live[id] = true
	}
	return live, err
}

// newSession signs the browser in. The cookie is always new, and any session it replaces is ended.
func (s *service) newSession(c *core.Ctx, uid core.ID, sid, idToken, refresh string) error {
	ctx := c.Context()
	secret, hash := core.Token("")
	id := core.NewID()
	var sealed []byte
	if refresh != "" {
		sealed = s.app.Seal(sessionLabel, refresh)
	}
	var sidArg, idtArg any
	if sid != "" {
		sidArg = sid
	}
	if idToken != "" {
		idtArg = idToken
	}
	err := s.app.Tx(ctx, func(tx *core.Tx) error {
		if old := s.cookie(c.R, "idaten_session"); old != "" {
			rows, err := tx.Query(ctx, `DELETE FROM sessions WHERE token_hash=$1 RETURNING id,user_id`, core.HashToken(old))
			if err != nil {
				return err
			}
			if err := emitRevoked(ctx, tx, rows); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `INSERT INTO sessions(id,token_hash,user_id,oidc_sid,id_token,refresh_enc,user_agent,ip,expires_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,now()+make_interval(secs=>$9::float8))`,
			id, hash, uid, sidArg, idtArg, sealed, core.Truncate(c.R.UserAgent(), 300), c.IP(), s.app.Cfg.SessionTTL.Seconds())
		return err
	})
	if err != nil {
		return err
	}
	s.setCookie(c, "idaten_session", secret, s.app.Cfg.SessionTTL)
	if c.User, err = s.app.UserByID(ctx, uid); err != nil {
		return err
	}
	c.Session = &core.Session{ID: id, UserID: uid}
	method := "local"
	if refresh != "" || idToken != "" {
		method = "oidc"
	}
	s.app.Audit(c, "login", "user", uid.String(), map[string]any{"method": method}, "success")
	s.app.Metrics.Inc("idaten_auth_logins_total", "method", method, "outcome", "success")
	return nil
}

// revalidate asks the provider whether a session is still good and applies what it now says about the person.
// The claim on the row makes this single-flight across pods without holding a transaction over the network call.
func (s *service) revalidate(ctx context.Context, sessionID core.ID) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var uid core.ID
	var sealed []byte
	err := s.app.DB.QueryRow(ctx, `UPDATE sessions SET checking_until=now()+interval '30 seconds' WHERE id=$1 AND refresh_enc IS NOT NULL
		AND checked_at < now()-make_interval(secs=>$2::float8) AND (checking_until IS NULL OR checking_until<now()) RETURNING user_id,refresh_enc`,
		sessionID, s.app.Cfg.OIDC.RevalidateEvery.Seconds()).Scan(&uid, &sealed)
	if err != nil {
		if !core.IsNoRows(err) {
			s.app.Log.Error("revalidation claim failed", "err", err)
		}
		return
	}
	end := func(reason string) {
		err := s.app.Tx(ctx, func(tx *core.Tx) error {
			if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE id=$1`, sessionID); err != nil {
				return err
			}
			return revoked(ctx, tx, uid, sessionID)
		})
		if err != nil {
			s.app.Log.Error("could not end session", "err", err)
			return
		}
		s.app.Audit(nil, "session.ended", "user", uid.String(), map[string]any{"reason": reason}, "success")
	}
	refresh, err := s.app.Open(sessionLabel, sealed)
	if err != nil {
		end("stored refresh token cannot be read; the encryption key may have changed")
		return
	}
	// Anything short of a clear refusal keeps the session until its lifetime ends; try again in 30 seconds.
	later := func(err error) { s.app.Log.Warn("session revalidation postponed", "err", err) }
	tok, err := s.idp.token(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}})
	var oe *oauthError
	if errors.As(err, &oe) && oe.Code == "invalid_grant" {
		end("the sign-in service says this session is over")
		return
	}
	if err != nil {
		later(err)
		return
	}
	if tok.Refresh != "" { // save the rotated token before anything else can fail
		if _, err := s.app.DB.Exec(ctx, `UPDATE sessions SET refresh_enc=$2 WHERE id=$1`, sessionID, s.app.Seal(sessionLabel, tok.Refresh)); err != nil {
			later(err)
			return
		}
	}
	idt, err := s.idp.verify(ctx, tok.ID)
	if err == nil {
		err = idt.checkID(s.app.Cfg.OIDC.Issuer, s.app.Cfg.OIDC.ClientID, "", tok.Access, time.Now())
	}
	if err != nil {
		later(err)
		return
	}
	var subject string
	if err := s.app.DB.QueryRow(ctx, `SELECT COALESCE(oidc_subject,'') FROM users WHERE id=$1`, uid).Scan(&subject); err != nil {
		later(err)
		return
	}
	if subject != idt.claims.str("sub") {
		end("the refreshed token names a different person")
		return
	}
	who := s.identity(ctx, idt, tok.Access)
	if !s.allowedIn(who.groups) {
		// Record the loss too, so that access tokens stop working.
		if err := s.app.Tx(ctx, func(tx *core.Tx) error { return syncGroupClaim(ctx, tx, uid, who.groups) }); err != nil {
			later(err)
			return
		}
		end("no longer in a required group")
		return
	}
	if _, err := s.provision(ctx, who); err != nil {
		var ce *core.Error
		if errors.As(err, &ce) {
			end(ce.Msg)
			return
		}
		later(err)
		return
	}
	if _, err := s.app.DB.Exec(ctx, `UPDATE sessions SET checked_at=now(), checking_until=NULL, id_token=$2 WHERE id=$1`, sessionID, tok.ID); err != nil {
		later(err)
	}
}

// revalidateConnected covers people who have the app open but are sending no requests, so that disabling an account
// in the provider also stops their live updates.
func (s *service) revalidateConnected(ctx context.Context) error {
	rows, err := s.app.DB.Query(ctx, `SELECT id FROM sessions s WHERE refresh_enc IS NOT NULL AND expires_at>now() AND checked_at < now()-make_interval(secs=>$1::float8)
		AND EXISTS(SELECT 1 FROM connections c WHERE c.user_id=s.user_id AND c.updated_at>now()-interval '75 seconds') ORDER BY checked_at LIMIT 500`, s.app.Cfg.OIDC.RevalidateEvery.Seconds())
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[core.ID])
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	deadline := time.Now().Add(45 * time.Second) // a slow provider must not hold the job; the rest go next time
	for _, id := range ids {
		if ctx.Err() != nil || time.Now().After(deadline) {
			break
		}
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			s.revalidate(ctx, id)
		}()
	}
	wg.Wait()
	return nil
}

// revoked tells every pod to close the sockets of one session, or of all of a person's sessions when session is zero.
func revoked(ctx context.Context, tx *core.Tx, user, session core.ID) error {
	return tx.Emit(ctx, core.ToUser(user), "session.revoked", map[string]any{"sessionId": session})
}

func countRevoked(ctx context.Context, tx *core.Tx, rows pgx.Rows) (int, error) {
	type pair struct{ s, u core.ID }
	gone, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (p pair, err error) { err = r.Scan(&p.s, &p.u); return })
	if err != nil {
		return 0, err
	}
	for _, p := range gone {
		if err := revoked(ctx, tx, p.u, p.s); err != nil {
			return 0, err
		}
	}
	return len(gone), nil
}

func emitRevoked(ctx context.Context, tx *core.Tx, rows pgx.Rows) error {
	_, err := countRevoked(ctx, tx, rows)
	return err
}

// RevokeUser signs a person out everywhere: their sessions end, their sockets close on every pod and their personal
// access tokens are deleted. Bot tokens are kept (a deactivated bot's tokens are refused anyway).
func RevokeUser(ctx context.Context, app *core.App, userID core.ID) error {
	return app.Tx(ctx, func(tx *core.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, userID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM access_tokens t USING users u WHERE u.id=t.user_id AND u.kind='person' AND t.user_id=$1`, userID); err != nil {
			return err
		}
		return revoked(ctx, tx, userID, core.ID{})
	})
}
