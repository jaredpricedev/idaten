// Package auth signs people in (OpenID Connect or a local break-glass account), keeps their sessions and tokens,
// and keeps what the identity provider says about them in step with their memberships. See docs/API.md.
//
// Terms of service: GET /me reports outstanding terms in termsRequired and the interface blocks until the person
// accepts them. The server deliberately does not refuse API calls from people who have not accepted.
package auth

import (
	"context"
	"time"
	_ "time/tzdata" // PATCH /me validates time zone names; minimal images have no zone database

	"idaten/internal/core"
)

type service struct {
	app  *core.App
	idp  *provider // nil when no issuer is configured
	hash chan struct{}
}

func newService(app *core.App) *service {
	s := &service{app: app, hash: make(chan struct{}, 4)}
	if app.Cfg.OIDC.Issuer != "" {
		s.idp = newProvider(app.Cfg.OIDC)
	}
	return s
}

// Register sets app.Authenticate and adds the session routes. It does not contact the identity provider,
// so the server starts and stays ready while the provider is down.
func Register(app *core.App) {
	s := newService(app)
	app.Authenticate = s.authenticate
	app.LiveCredentials = s.liveCredentials

	app.Handle("GET /api/v1/auth/oidc/start", s.start, core.Public(), core.Rate(120))
	app.Handle("GET /api/v1/auth/oidc/callback", s.callback, core.Public(), core.Rate(120))
	app.Handle("POST /api/v1/auth/oidc/backchannel-logout", s.backchannel, core.Public(), core.CrossOrigin())
	app.Handle("POST /api/v1/auth/local", s.localLogin, core.Public(), core.Rate(10))
	app.Handle("POST /api/v1/auth/logout", s.logout)

	app.Handle("GET /api/v1/me", s.me)
	app.Handle("PATCH /api/v1/me", s.patchMe)
	app.Handle("PUT /api/v1/me/status", s.putStatus)
	app.Handle("POST /api/v1/me/terms", s.acceptTerms)
	app.Handle("GET /api/v1/me/sessions", s.listSessions)
	app.Handle("DELETE /api/v1/me/sessions/{id}", s.deleteSession)
	app.Handle("GET /api/v1/me/tokens", s.listTokens)
	app.Handle("POST /api/v1/me/tokens", s.createToken, core.NoGuests(), core.Rate(20))
	app.Handle("DELETE /api/v1/me/tokens/{id}", s.deleteToken)

	app.Job("auth-expire", time.Minute, s.expire)
	if s.idp != nil && app.Cfg.OIDC.RevalidateEvery > 0 {
		app.Job("auth-revalidate", min(time.Minute, app.Cfg.OIDC.RevalidateEvery), s.revalidateConnected)
	}
}

// expire ends sessions past their lifetime, so that their sockets close too, and clears old sign-in state.
func (s *service) expire(ctx context.Context) error {
	err := s.app.Tx(ctx, func(tx *core.Tx) error {
		rows, err := tx.Query(ctx, `DELETE FROM sessions WHERE expires_at<now() OR ($1::float8>0 AND last_seen_at<now()-make_interval(secs=>$1::float8)) RETURNING id,user_id`, s.app.Cfg.SessionIdle.Seconds())
		if err != nil {
			return err
		}
		return emitRevoked(ctx, tx, rows)
	})
	if err != nil {
		return err
	}
	for _, q := range []string{
		`DELETE FROM oidc_flows WHERE created_at < now() - interval '10 minutes'`,
		`DELETE FROM auth_logout_jti WHERE expires_at < now()`,
		`DELETE FROM auth_login_attempts WHERE last_at < now() - interval '24 hours'`,
	} {
		if _, err := s.app.DB.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}
