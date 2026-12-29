// Upgrade paths and Jira tickets inside Mattermost.
package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/mattermost/mattermost/server/public/pluginapi/cluster"
)

type configuration struct {
	JiraURL       string
	EncryptionKey string
}

func (c *configuration) jiraBase() string {
	return strings.TrimRight(strings.TrimSpace(c.JiraURL), "/")
}
func (c *configuration) cloud() bool { return strings.HasSuffix(c.jiraBase(), ".atlassian.net") }

// Plugin holds no state of its own beyond the settings: everything else is in the store, for all servers of a cluster.
type Plugin struct {
	plugin.MattermostPlugin
	botID string
	mux   *http.ServeMux
	jobs  []*cluster.Job

	mu  sync.RWMutex
	cfg configuration
	jc  *jiraClient
}

func (p *Plugin) config() *configuration {
	p.mu.RLock()
	defer p.mu.RUnlock()
	c := p.cfg
	return &c
}
func (p *Plugin) client() *jiraClient {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.jc
}

func (p *Plugin) OnConfigurationChange() error {
	var c configuration
	if err := p.API.LoadPluginConfiguration(&c); err != nil {
		return err
	}
	if b := c.jiraBase(); b != "" && !strings.HasPrefix(b, "https://") && !strings.HasPrefix(b, "http://") {
		p.API.LogError("The Jira address must start with https://. Jira stays off.")
		c.JiraURL = ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.jc == nil || p.jc.base != c.jiraBase() {
		p.jc = &jiraClient{base: c.jiraBase(), cloud: c.cloud(), http: &http.Client{
			Timeout: 8 * time.Second,
			// A redirect is a login page or a wrong address. Following it could hand the token to somebody else.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}}
	}
	p.cfg = c
	return nil
}

func (p *Plugin) OnActivate() error {
	id, err := p.API.EnsureBotUser(&model.Bot{Username: "upgrades", DisplayName: "Upgrades", Description: "Tells people when an upgrade waits for them."})
	if err != nil {
		return err
	}
	p.botID = id
	p.routes()
	for _, c := range commands() {
		if err := p.API.RegisterCommand(c); err != nil {
			return err
		}
	}
	for _, j := range []struct {
		name  string
		every time.Duration
		run   func()
	}{{"turns", 20 * time.Second, p.tellTurns}, {"tickets", 2 * time.Minute, p.readTickets}} {
		job, err := cluster.Schedule(p.API, j.name, cluster.MakeWaitForInterval(j.every), j.run)
		if err != nil {
			return err
		}
		p.jobs = append(p.jobs, job)
	}
	return nil
}

func (p *Plugin) OnDeactivate() error {
	for _, j := range p.jobs {
		_ = j.Close()
	}
	return nil
}

// UserHasBeenDeactivated forgets the Jira token of somebody who left.
func (p *Plugin) UserHasBeenDeactivated(_ *plugin.Context, u *model.User) {
	_ = p.API.KVDelete(jiraUserKey(u.Id))
}

// ───────── who may do what

// inTeam: members of the team, and no guests.
func (p *Plugin) inTeam(user, team string) error {
	no := notFound("That team")
	if !model.IsValidId(team) || !model.IsValidId(user) {
		return no
	}
	m, err := p.API.GetTeamMember(team, user)
	if err != nil || m.DeleteAt != 0 {
		return no
	}
	u, err := p.API.GetUser(user)
	if err != nil || u.DeleteAt != 0 || u.IsGuest() {
		return no
	}
	return nil
}
func (p *Plugin) isTeamAdmin(user, team string) bool {
	return p.API.HasPermissionToTeam(user, team, model.PermissionManageTeam)
}

// ───────── HTTP

type handler func(r *http.Request, user string) (any, error)

func (p *Plugin) routes() {
	p.mux = http.NewServeMux()
	for pattern, h := range map[string]handler{
		"GET /api/v1/me":                             p.me,
		"PUT /api/v1/me/jira":                        p.linkJira,
		"DELETE /api/v1/me/jira":                     p.unlinkJira,
		"GET /api/v1/teams/{team}/board":             p.getBoard,
		"POST /api/v1/teams/{team}/upgrades":         p.startUpgrade,
		"PUT /api/v1/teams/{team}/flow":              p.saveFlow,
		"PUT /api/v1/teams/{team}/running":           p.report,
		"POST /api/v1/teams/{team}/pauses":           p.addPause,
		"PATCH /api/v1/teams/{team}/pauses/{id}":     p.movePause,
		"POST /api/v1/teams/{team}/pauses/{id}/lift": p.liftPause,
		"GET /api/v1/upgrades/{id}":                  p.getUpgrade,
		"POST /api/v1/upgrades/{id}/events":          p.postEvent,
		"GET /api/v1/tickets":                        p.findIssues,
		"GET /api/v1/tickets/{key}":                  p.getIssue,
		"PATCH /api/v1/tickets/{key}":                p.changeIssue,
		"GET /api/v1/tickets/{key}/people":           p.people,
	} {
		p.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			// Mattermost sets this header for a valid session or token, and strips it from what the caller sent.
			user := r.Header.Get("Mattermost-User-Id")
			if user == "" {
				p.reply(w, nil, &apiError{Status: 401, Code: "unauthenticated", Msg: "Sign in to continue."})
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 512<<10)
			v, err := h(r, user)
			p.reply(w, v, err)
		})
	}
	p.mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { p.reply(w, nil, notFound("That address")) })
}

func (p *Plugin) ServeHTTP(_ *plugin.Context, w http.ResponseWriter, r *http.Request) {
	p.mux.ServeHTTP(w, r)
}

func (p *Plugin) reply(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if err != nil {
		var e *apiError
		if !errors.As(err, &e) {
			p.API.LogError("request failed", "err", err.Error())
			e = &apiError{Status: 500, Code: "internal", Msg: "Something went wrong on the server. A system admin can find it in the log."}
		}
		w.WriteHeader(e.Status)
		v = map[string]any{"error": e}
	}
	_ = json.NewEncoder(w).Encode(v)
}

func bind(r *http.Request, into any) error {
	if err := json.NewDecoder(r.Body).Decode(into); err != nil {
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			return &apiError{Status: 413, Code: "too_large", Msg: "That is too much at once."}
		}
		return badRequest("That is not valid JSON for this request.")
	}
	return nil
}

func main() { plugin.ClientMain(&Plugin{}) }
