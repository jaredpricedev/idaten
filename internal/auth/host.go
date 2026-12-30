package auth

import (
	"context"
	"strings"
	"time"

	"idaten/internal/core"
)

// Host is a person whom the program around this server has signed in already, such as Grafana for a plugin.
type Host struct {
	Source, Login, Name, Email string
	Admin                      bool
}

// HostSession brings the account in step with what the host says and opens a session for it. Only a host that checked
// the person itself may call this: nothing here asks for proof.
func HostSession(ctx context.Context, app *core.App, h Host, userAgent, ip string) (cookie, value string, err error) {
	s := &service{app: app}
	who := &identity{issuer: "host:" + h.Source, subject: h.Login, username: h.Login, email: strings.ToLower(h.Email), name: h.Name}
	if h.Admin {
		who.roles = []string{app.Cfg.OIDC.AdminRole}
	}
	uid, err := s.provision(ctx, who)
	if err != nil {
		return "", "", err
	}
	secret, hash := core.Token("")
	id := core.NewID()
	if _, err = app.DB.Exec(ctx, `INSERT INTO sessions(id,token_hash,user_id,user_agent,ip,expires_at) VALUES($1,$2,$3,$4,$5,now()+make_interval(secs=>$6::float8))`,
		id, hash, uid, core.Truncate(userAgent, 300), ip, app.Cfg.SessionTTL.Seconds()); err != nil {
		return "", "", err
	}
	app.Log.Info("audit", "action", "login", "actor", uid.String(), "outcome", "success", "detail", map[string]any{"method": h.Source}, "at", time.Now().UTC())
	return s.cookieName("idaten_session"), secret, nil
}
