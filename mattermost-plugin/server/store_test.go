package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
)

// fakeAPI is the part of Mattermost that the plugin uses. Anything else panics on the nil interface.
type fakeAPI struct {
	plugin.API
	mu     sync.Mutex
	kv     map[string][]byte
	users  map[string]*model.User
	left   map[string]bool // no longer in the team
	admins map[string]bool
	inChan map[string]bool
	posts  []*model.Post
	events int
}

func (f *fakeAPI) KVGet(k string) ([]byte, *model.AppError) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return bytes.Clone(f.kv[k]), nil
}
func (f *fakeAPI) KVSet(k string, v []byte) *model.AppError {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kv[k] = bytes.Clone(v)
	return nil
}
func (f *fakeAPI) KVDelete(k string) *model.AppError {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.kv, k)
	return nil
}
func (f *fakeAPI) KVCompareAndSet(k string, old, v []byte) (bool, *model.AppError) {
	f.mu.Lock()
	defer f.mu.Unlock()
	have, ok := f.kv[k]
	if ok != (old != nil) || !bytes.Equal(have, old) {
		return false, nil
	}
	f.kv[k] = bytes.Clone(v)
	return true, nil
}

var gone = model.NewAppError("test", "gone", nil, "", 404)

func (f *fakeAPI) GetUser(id string) (*model.User, *model.AppError) {
	if u := f.users[id]; u != nil {
		return u, nil
	}
	return nil, gone
}
func (f *fakeAPI) GetTeamMember(t, u string) (*model.TeamMember, *model.AppError) {
	if t != team || f.users[u] == nil || f.left[u] || f.users[u].Username == "stranger" {
		return nil, gone
	}
	return &model.TeamMember{TeamId: t, UserId: u}, nil
}
func (f *fakeAPI) HasPermissionToTeam(u, _ string, _ *model.Permission) bool     { return f.admins[u] }
func (f *fakeAPI) HasPermissionToChannel(string, string, *model.Permission) bool { return true }
func (f *fakeAPI) GetChannel(id string) (*model.Channel, *model.AppError) {
	if id != channel {
		return nil, gone
	}
	return &model.Channel{Id: id, TeamId: team}, nil
}
func (f *fakeAPI) GetChannelMember(_, u string) (*model.ChannelMember, *model.AppError) {
	if !f.inChan[u] {
		return nil, gone
	}
	return &model.ChannelMember{}, nil
}
func (f *fakeAPI) GetDirectChannel(a, _ string) (*model.Channel, *model.AppError) {
	return &model.Channel{Id: "dm-" + a}, nil
}
func (f *fakeAPI) CreatePost(p *model.Post) (*model.Post, *model.AppError) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p.Id = model.NewId()
	f.posts = append(f.posts, p)
	return p, nil
}
func (f *fakeAPI) GetPost(id string) (*model.Post, *model.AppError) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.posts {
		if p.Id == id {
			return p, nil
		}
	}
	return nil, gone
}
func (f *fakeAPI) DeletePost(string) *model.AppError { return nil }
func (f *fakeAPI) PublishWebSocketEvent(string, map[string]any, *model.WebsocketBroadcast) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events++
}
func (f *fakeAPI) LogWarn(m string, kv ...any)  { fmt.Println("WARN", m, kv) }
func (f *fakeAPI) LogError(m string, kv ...any) { fmt.Println("ERROR", m, kv) }

var team, channel = model.NewId(), model.NewId()

type env struct {
	*testing.T
	p  *Plugin
	f  *fakeAPI
	id map[string]string
}

func setup(t *testing.T) *env {
	f := &fakeAPI{kv: map[string][]byte{}, users: map[string]*model.User{}, left: map[string]bool{}, admins: map[string]bool{}, inChan: map[string]bool{}}
	e := &env{t, &Plugin{botID: model.NewId()}, f, map[string]string{}}
	for _, n := range []string{"alice", "bob", "carol", "guest", "reporter", "stranger"} {
		u := &model.User{Id: model.NewId(), Username: n, Nickname: strings.ToUpper(n[:1]) + n[1:], Roles: "system_user", IsBot: n == "reporter"}
		if n == "guest" {
			u.Roles = "system_guest"
		}
		f.users[u.Id], e.id[n] = u, u.Id
	}
	f.admins[e.id["alice"]] = true
	e.p.SetAPI(f)
	e.p.jc = &jiraClient{http: http.DefaultClient}
	e.p.routes()
	return e
}

// do calls the plugin as a person and checks the status.
func (e *env) do(who, method, path string, body any, want int, into any) string {
	e.Helper()
	raw, _ := json.Marshal(body)
	r := httptest.NewRequest(method, "/api/v1"+path, bytes.NewReader(raw))
	if who != "" {
		r.Header.Set("Mattermost-User-Id", e.id[who])
	}
	w := httptest.NewRecorder()
	e.p.ServeHTTP(nil, w, r)
	if w.Code != want {
		e.Fatalf("%s %s %s: %d, want %d: %s", who, method, path, w.Code, want, w.Body)
	}
	if into != nil {
		if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
			e.Fatal(err)
		}
	}
	return w.Body.String()
}

type obj = map[string]any

// flow sets dev (reports) and prod (by hand), with bob on pauses and carol on upgrades.
func (e *env) flow(channel string) {
	e.Helper()
	stage := func(n string, envs ...string) obj {
		return obj{"id": n, "name": n, "environments": envs, "pauseName": "PAUSE", "pauseRole": "Lab manager", "upgradeRole": "Kubernetes lead"}
	}
	var b board
	e.do("alice", "GET", "/teams/"+team+"/board", nil, 200, &b)
	e.do("alice", "PUT", "/teams/"+team+"/flow", obj{"approvedStatuses": []string{"Approved", "In Review"}, "ticketRole": "Lead", "approvedRole": "Lead", "channelId": channel, "version": b.Flow.Version,
		"roles":  []obj{{"name": "Lead", "userIds": []string{e.id["alice"]}}, {"name": "Lab manager", "userIds": []string{e.id["bob"]}}, {"name": "Kubernetes lead", "userIds": []string{e.id["carol"]}}},
		"stages": []obj{stage("dev", "dev1", "dev2"), stage("prod")}}, 200, nil)
}

func (e *env) track(app string, versions ...string) string {
	e.Helper()
	var u upgradeView
	e.do("alice", "POST", "/teams/"+team+"/upgrades", obj{"app": app, "versions": versions}, 200, &u)
	return u.ID
}
func (e *env) event(who, id string, want int, body obj) upgradeView {
	e.Helper()
	var u upgradeView
	into := any(&u)
	if want != 200 {
		into = nil
	}
	e.do(who, "POST", "/upgrades/"+id+"/events", body, want, into)
	return u
}
func (e *env) states(u upgradeView) string {
	var out []string
	for _, s := range u.Steps {
		out = append(out, s.State)
	}
	return strings.Join(out, " ")
}
