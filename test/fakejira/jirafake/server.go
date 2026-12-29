// Package jirafake is an in-memory Jira Data Center (or, with Cloud set, Jira Cloud) for tests and interface work.
package jirafake

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type user struct{ name, display, account, email string }
type project struct {
	key, name string
	members   map[string]bool
	n         int
}
type comment struct {
	id, author, body string
	created          time.Time
}
type history struct {
	id, author string
	at         time.Time
	items      []map[string]any
}
type issue struct {
	seq                                                                  int
	key, project, kind, summary, description, status, priority, assignee string
	reporter, epic, epicName, parent, resolution, due, severity          string
	labels, fixVersions, components                                      []string
	created, updated                                                     time.Time
	comments                                                             []comment
	histories                                                            []history
}
type link struct{ from, to, out, in string }

// Delivery is one webhook as it was posted.
type Delivery struct {
	Body      []byte
	Signature string
	Status    int
}

type Server struct {
	Webhook, Secret string
	Cloud           bool

	// Down makes every API call answer 503. Requests counts calls to the API.
	Down     atomic.Bool
	Requests atomic.Int64

	mu          sync.Mutex
	users       []*user
	tokens      map[string]string
	projects    []*project
	issues      []*issue
	links       []link
	remoteLinks map[string][]string
	ids         int
	clock       time.Time

	mux        *http.ServeMux
	queue      chan []byte
	pending    sync.WaitGroup
	deliveries []Delivery
}

// New returns a seeded server.
func New() *Server {
	s := &Server{ids: 20000, mux: http.NewServeMux(), queue: make(chan []byte, 256), remoteLinks: map[string][]string{}}
	s.seed()
	s.routes()
	go func() {
		for b := range s.queue {
			s.deliver(b)
			s.pending.Done()
		}
	}()
	return s
}

// Revoke makes a token stop working.
func (s *Server) Revoke(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tokens, token)
}

// Flush waits until queued webhooks have been posted.
func (s *Server) Flush() { s.pending.Wait() }

func (s *Server) Deliveries() []Delivery {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.deliveries)
}

// Comments returns the bodies of an issue's comments, each as "author: body".
func (s *Server) Comments(key string) (out []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.find(key); i != nil {
		for _, c := range i.comments {
			out = append(out, c.author+": "+c.body)
		}
	}
	return out
}

// RemoteLinks returns the URLs linked from an issue.
func (s *Server) RemoteLinks(key string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.remoteLinks[key])
}

func (s *Server) deliver(body []byte) {
	req, err := http.NewRequest("POST", s.Webhook, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	d := Delivery{Body: body}
	if s.Secret != "" {
		m := hmac.New(sha256.New, []byte(s.Secret))
		m.Write(body)
		d.Signature = "sha256=" + hex.EncodeToString(m.Sum(nil))
		req.Header.Set("X-Hub-Signature", d.Signature)
	}
	res, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err == nil {
		d.Status = res.StatusCode
		res.Body.Close()
	}
	s.mu.Lock()
	s.deliveries = append(s.deliveries, d)
	s.mu.Unlock()
}

// now is strictly increasing to the millisecond, so two changes never share a timestamp.
func (s *Server) now() time.Time {
	t := time.Now().UTC().Truncate(time.Millisecond)
	if !t.After(s.clock) {
		t = s.clock.Add(time.Millisecond)
	}
	s.clock = t
	return t
}
func (s *Server) id() string { s.ids++; return strconv.Itoa(s.ids) }

func (s *Server) newIssue(prj string) *issue {
	p := s.project(prj)
	p.n++
	i := &issue{seq: len(s.issues) + 1, key: fmt.Sprintf("%s-%d", prj, p.n), project: prj, status: "To Do", priority: "Medium", kind: "Task"}
	s.issues = append(s.issues, i)
	return i
}
func (i *issue) addComment(s *Server, author, body string, at time.Time) comment {
	c := comment{s.id(), author, body, at}
	i.comments = append(i.comments, c)
	return c
}
func (s *Server) project(key string) *project {
	for _, p := range s.projects {
		if p.key == key {
			return p
		}
	}
	return nil
}
func (s *Server) find(key string) *issue {
	for _, i := range s.issues {
		if i.key == strings.ToUpper(key) {
			return i
		}
	}
	return nil
}
func (s *Server) user(name string) *user {
	for _, u := range s.users {
		if u.name == name || u.account == name {
			return u
		}
	}
	return nil
}
func (s *Server) sees(u *user, prj string) bool {
	p := s.project(prj)
	return p != nil && p.members[u.name]
}

// ───────── JSON shapes

func jt(t time.Time) string { return t.Format("2006-01-02T15:04:05.000-0700") }

func (s *Server) person(name string) any {
	u := s.user(name)
	if u == nil {
		return nil
	}
	if s.Cloud {
		return map[string]any{"accountId": u.account, "displayName": u.display}
	}
	return map[string]any{"name": u.name, "key": u.name, "displayName": u.display, "emailAddress": u.email}
}
func statusJSON(name string) map[string]any {
	st := statuses[name]
	return map[string]any{"id": st.id, "name": st.name, "statusCategory": map[string]any{"key": st.key, "name": st.category}}
}
func kindJSON(name string) map[string]any {
	for _, k := range issueKinds {
		if k.name == name {
			return map[string]any{"id": k.id, "name": k.name, "subtask": name == "Sub-task", "iconUrl": "/images/" + k.id + ".svg"}
		}
	}
	return nil
}
func (s *Server) short(i *issue) map[string]any {
	return map[string]any{"key": i.key, "fields": map[string]any{"summary": i.summary, "status": statusJSON(i.status), "issuetype": kindJSON(i.kind)}}
}
func named(values []string) []any {
	out := []any{}
	for _, v := range values {
		out = append(out, map[string]any{"name": v})
	}
	return out
}
func (s *Server) commentJSON(c comment) map[string]any {
	return map[string]any{"id": c.id, "author": s.person(c.author), "body": c.body, "created": jt(c.created), "updated": jt(c.created)}
}

// issueJSON renders i for u with the requested fields (all when none are named).
func (s *Server) issueJSON(u *user, i *issue, want []string, changelog bool) map[string]any {
	f := map[string]any{
		"summary": i.summary, "description": i.description, "status": statusJSON(i.status), "issuetype": kindJSON(i.kind),
		"priority": map[string]any{"name": i.priority}, "assignee": s.person(i.assignee), "reporter": s.person(i.reporter),
		"labels": append([]string{}, i.labels...), "fixVersions": named(i.fixVersions), "components": named(i.components),
		"created": jt(i.created), "updated": jt(i.updated), "project": map[string]any{"key": i.project, "name": s.project(i.project).name},
		"duedate": nil, "resolution": nil,
	}
	if i.due != "" {
		f["duedate"] = i.due
	}
	if i.resolution != "" {
		f["resolution"] = map[string]any{"name": i.resolution}
	}
	if s.Cloud {
		if e := s.find(i.epic); e != nil {
			f["parent"] = s.short(e)
		}
	} else {
		if i.epic != "" {
			f["customfield_10100"] = i.epic
		} else {
			f["customfield_10100"] = nil
		}
		if i.epicName != "" {
			f["customfield_10101"] = i.epicName
		}
	}
	if p := s.find(i.parent); p != nil {
		f["parent"] = s.short(p)
	}
	com := []any{}
	for _, c := range i.comments {
		com = append(com, s.commentJSON(c))
	}
	f["comment"] = map[string]any{"comments": com, "total": len(com)}
	links, subs := []any{}, []any{}
	for _, l := range s.links {
		other, dir, ty := l.to, "outwardIssue", l.out
		if l.to == i.key {
			other, dir, ty = l.from, "inwardIssue", l.in
		} else if l.from != i.key {
			continue
		}
		if o := s.find(other); o != nil && s.sees(u, o.project) {
			links = append(links, map[string]any{"type": map[string]any{"inward": ty, "outward": ty}, dir: s.short(o)})
		}
	}
	for _, o := range s.issues {
		if o.parent == i.key {
			subs = append(subs, s.short(o))
		}
	}
	f["issuelinks"], f["subtasks"] = links, subs
	if len(want) > 0 {
		for k := range f {
			if !slices.Contains(want, k) {
				delete(f, k)
			}
		}
	}
	out := map[string]any{"id": "1" + strconv.Itoa(1000+i.seq), "key": i.key, "fields": f}
	if changelog {
		hs := []any{}
		for _, h := range i.histories {
			hs = append(hs, map[string]any{"id": h.id, "author": s.person(h.author), "created": jt(h.at), "items": h.items})
		}
		out["changelog"] = map[string]any{"histories": hs}
	}
	return out
}

// hook queues a webhook. extra adds changelog or comment fields. The lock is held.
func (s *Server) hook(event string, by *user, i *issue, extra map[string]any) {
	if s.Webhook == "" {
		return
	}
	body := map[string]any{"timestamp": s.clock.UnixMilli(), "webhookEvent": event, "user": s.person(by.name), "issue": s.issueJSON(by, i, nil, false)}
	if strings.HasPrefix(event, "comment_") {
		// Jira's comment events carry only a few issue fields.
		body["issue"] = s.issueJSON(by, i, []string{"summary", "issuetype", "project", "priority", "status", "assignee"}, false)
	}
	for k, v := range extra {
		body[k] = v
	}
	b, _ := json.Marshal(body)
	s.pending.Add(1)
	select {
	case s.queue <- b:
	default:
		s.pending.Done()
	}
}

// ───────── HTTP

type handler func(w http.ResponseWriter, r *http.Request, u *user) (int, any)

func errs(msg string) map[string]any {
	return map[string]any{"errorMessages": []string{msg}, "errors": map[string]string{}}
}
func fieldErrs(f map[string]string) map[string]any {
	return map[string]any{"errorMessages": []string{}, "errors": f}
}

var noIssue = errs("Issue Does Not Exist")

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

func (s *Server) api(pattern string, h handler) {
	method, path, _ := strings.Cut(pattern, " ")
	s.mux.HandleFunc(method+" /rest/api/2"+path, func(w http.ResponseWriter, r *http.Request) {
		s.Requests.Add(1)
		if s.Down.Load() {
			http.Error(w, "<html>Jira is down for maintenance</html>", 503)
			return
		}
		raw := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if b, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Basic "); ok && s.Cloud {
			d, _ := base64.StdEncoding.DecodeString(b)
			_, raw, _ = strings.Cut(string(d), ":")
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		u := s.user(s.tokens[raw])
		status, out := 401, any(errs("You are not authenticated."))
		if u != nil {
			status, out = h(w, r, u)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if out != nil {
			_ = json.NewEncoder(w).Encode(out)
		}
	})
}

// visible resolves {key} for u.
func (s *Server) visible(r *http.Request, u *user) *issue {
	i := s.find(r.PathValue("key"))
	if i == nil || !s.sees(u, i.project) {
		return nil
	}
	return i
}

func readJSON(r *http.Request, into any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(into)
}

func options(values []string) (out []any) {
	for n, v := range values {
		out = append(out, map[string]any{"id": strconv.Itoa(n + 1), "name": v})
	}
	return out
}
func fieldMeta(id, name string, required bool, schema map[string]any, allowed []any) map[string]any {
	m := map[string]any{"fieldId": id, "name": name, "required": required, "hasDefaultValue": false, "schema": schema}
	if allowed != nil {
		m["allowedValues"] = allowed
	}
	return m
}

func createFields(kind string) []map[string]any {
	str := func(system string) map[string]any { return map[string]any{"type": "string", "system": system} }
	f := []map[string]any{
		fieldMeta("project", "Project", true, map[string]any{"type": "project", "system": "project"}, nil),
		fieldMeta("issuetype", "Issue Type", true, map[string]any{"type": "issuetype", "system": "issuetype"}, nil),
		fieldMeta("summary", "Summary", true, str("summary"), nil),
		fieldMeta("description", "Description", false, str("description"), nil),
		fieldMeta("priority", "Priority", false, map[string]any{"type": "priority", "system": "priority"}, options(priorities)),
		fieldMeta("labels", "Labels", false, map[string]any{"type": "array", "items": "string", "system": "labels"}, nil),
		fieldMeta("assignee", "Assignee", false, map[string]any{"type": "user", "system": "assignee"}, nil),
		fieldMeta("duedate", "Due Date", false, map[string]any{"type": "date", "system": "duedate"}, nil),
		fieldMeta("components", "Components", false, map[string]any{"type": "array", "items": "component", "system": "components"}, options(components)),
		fieldMeta("customfield_10100", "Epic Link", false, map[string]any{"type": "any", "custom": "com.pyxis.greenhopper.jira:gh-epic-link"}, nil),
	}
	if kind == "Bug" {
		f = append(f, fieldMeta("customfield_10200", "Severity", true, map[string]any{"type": "option", "custom": "com.atlassian.jira.plugin.system.customfieldtypes:select"}, options(severities)))
	}
	if kind == "Epic" {
		f = append(f, fieldMeta("customfield_10101", "Epic Name", true, map[string]any{"type": "string", "custom": "com.pyxis.greenhopper.jira:gh-epic-label"}, nil))
	}
	return f
}

type transition struct{ id, name, to string }

func transitionsFrom(status string) []transition {
	done := transition{"41", "Done", "Done"}
	switch status {
	case "To Do":
		return []transition{{"11", "Start progress", "In Progress"}, done}
	case "In Progress":
		return []transition{{"21", "Send to review", "In Review"}, {"31", "Stop progress", "To Do"}, done}
	case "In Review":
		return []transition{{"51", "Back to progress", "In Progress"}, done}
	}
	return []transition{{"61", "Reopen", "To Do"}}
}

// set applies the fields of a create or edit, returning field errors.
func (s *Server) set(i *issue, fields map[string]any) (items []map[string]any, bad map[string]string) {
	bad = map[string]string{}
	ref := func(v any, keys ...string) string {
		m, _ := v.(map[string]any)
		for _, k := range keys {
			if x, ok := m[k].(string); ok {
				return x
			}
		}
		return ""
	}
	pick := func(v any, from []string) string {
		if n := ref(v, "name", "value"); slices.Contains(from, n) {
			return n
		}
		if n, err := strconv.Atoi(ref(v, "id")); err == nil && n >= 1 && n <= len(from) {
			return from[n-1]
		}
		return ""
	}
	change := func(field string, dst *string, v, shown string) {
		if *dst != v {
			items = append(items, map[string]any{"field": field, "fromString": *dst, "toString": shown})
			*dst = v
		}
	}
	for id, v := range fields {
		str, _ := v.(string)
		switch id {
		case "project", "issuetype":
		case "summary":
			if strings.TrimSpace(str) == "" {
				bad[id] = "You must specify a summary of the issue."
			}
			change("summary", &i.summary, str, str)
		case "description":
			change("description", &i.description, str, str)
		case "duedate":
			change("duedate", &i.due, str, str)
		case "priority":
			if p := pick(v, priorities); p != "" {
				change("priority", &i.priority, p, p)
			} else {
				bad[id] = "Invalid priority."
			}
		case "assignee":
			who := ref(v, "name", "accountId")
			shown := ""
			if who != "" {
				u := s.user(who)
				if u == nil || !s.sees(u, i.project) {
					bad[id] = "User '" + who + "' cannot be assigned issues."
					continue
				}
				who, shown = u.name, u.display
			}
			change("assignee", &i.assignee, who, shown)
		case "labels":
			i.labels = nil
			a, _ := v.([]any)
			for _, x := range a {
				l, _ := x.(string)
				if strings.ContainsAny(l, " ") {
					bad[id] = "The label '" + l + "' contains spaces which is invalid."
				}
				i.labels = append(i.labels, l)
			}
			items = append(items, map[string]any{"field": "labels", "fromString": "", "toString": strings.Join(i.labels, " ")})
		case "components":
			i.components = nil
			a, _ := v.([]any)
			for _, x := range a {
				i.components = append(i.components, pick(x, components))
			}
		case "customfield_10100":
			i.epic = str
		case "customfield_10101":
			i.epicName = str
		case "customfield_10200":
			if i.severity = pick(v, severities); i.severity == "" {
				bad[id] = "Severity is required."
			}
		default:
			bad[id] = "Field '" + id + "' cannot be set. It is not on the appropriate screen, or unknown."
		}
	}
	return items, bad
}

func (s *Server) record(u *user, i *issue, items []map[string]any) history {
	h := history{s.id(), u.name, i.updated, items}
	i.histories = append(i.histories, h)
	return h
}

func (s *Server) routes() {
	s.api("GET /myself", func(_ http.ResponseWriter, _ *http.Request, u *user) (int, any) { return 200, s.person(u.name) })
	s.api("GET /field", func(http.ResponseWriter, *http.Request, *user) (int, any) {
		return 200, []any{
			map[string]any{"id": "summary", "name": "Summary", "schema": map[string]any{"type": "string", "system": "summary"}},
			map[string]any{"id": "customfield_10100", "name": "Epic Link", "schema": map[string]any{"type": "any", "custom": "com.pyxis.greenhopper.jira:gh-epic-link"}},
			map[string]any{"id": "customfield_10101", "name": "Epic Name", "schema": map[string]any{"type": "string", "custom": "com.pyxis.greenhopper.jira:gh-epic-label"}},
		}
	})
	projects := func(u *user) []any {
		out := []any{}
		for _, p := range s.projects {
			if p.members[u.name] {
				out = append(out, map[string]any{"key": p.key, "name": p.name})
			}
		}
		return out
	}
	s.api("GET /project", func(_ http.ResponseWriter, _ *http.Request, u *user) (int, any) { return 200, projects(u) })
	s.api("GET /project/search", func(_ http.ResponseWriter, _ *http.Request, u *user) (int, any) {
		return 200, map[string]any{"values": projects(u), "isLast": true}
	})
	s.api("GET /project/{key}", func(_ http.ResponseWriter, r *http.Request, u *user) (int, any) {
		if p := s.project(r.PathValue("key")); p != nil && p.members[u.name] {
			return 200, map[string]any{"key": p.key, "name": p.name}
		}
		return 404, errs("No project could be found with key '" + r.PathValue("key") + "'.")
	})
	s.api("POST /search", s.search)
	s.api("POST /search/jql", s.search)

	s.api("GET /issue/createmeta/{project}/issuetypes", func(_ http.ResponseWriter, r *http.Request, u *user) (int, any) {
		if !s.sees(u, r.PathValue("project")) {
			return 404, errs("No project could be found.")
		}
		var v []any
		for _, k := range issueKinds {
			v = append(v, kindJSON(k.name))
		}
		key := "values"
		if s.Cloud {
			key = "issueTypes"
		}
		return 200, map[string]any{key: v, "startAt": 0, "maxResults": 100, "total": len(v), "isLast": true}
	})
	s.api("GET /issue/createmeta/{project}/issuetypes/{type}", func(_ http.ResponseWriter, r *http.Request, u *user) (int, any) {
		for _, k := range issueKinds {
			if k.id == r.PathValue("type") && s.sees(u, r.PathValue("project")) {
				key := "values"
				if s.Cloud {
					key = "fields"
				}
				f := createFields(k.name)
				return 200, map[string]any{key: f, "startAt": 0, "maxResults": 200, "total": len(f), "isLast": true}
			}
		}
		return 404, errs("No issue type could be found.")
	})

	s.api("POST /issue", func(_ http.ResponseWriter, r *http.Request, u *user) (int, any) {
		var in struct {
			Fields map[string]any `json:"fields"`
		}
		if err := readJSON(r, &in); err != nil {
			return 400, errs("Bad request.")
		}
		prj, _ := in.Fields["project"].(map[string]any)
		key, _ := prj["key"].(string)
		if !s.sees(u, key) {
			return 400, fieldErrs(map[string]string{"project": "project is required"})
		}
		ty, _ := in.Fields["issuetype"].(map[string]any)
		kind := ""
		for _, k := range issueKinds {
			if k.id == ty["id"] || k.name == ty["name"] {
				kind = k.name
			}
		}
		if kind == "" {
			return 400, fieldErrs(map[string]string{"issuetype": "issue type is required"})
		}
		bad := map[string]string{}
		for _, m := range createFields(kind) {
			if m["required"] == true && in.Fields[m["fieldId"].(string)] == nil {
				bad[m["fieldId"].(string)] = m["name"].(string) + " is required."
			}
		}
		draft := &issue{project: key, status: "To Do", priority: "Medium", kind: kind}
		if _, b := s.set(draft, in.Fields); len(b) > 0 || len(bad) > 0 {
			for k, v := range b {
				bad[k] = v
			}
			return 400, fieldErrs(bad)
		}
		i := s.newIssue(key)
		draft.seq, draft.key, draft.reporter = i.seq, i.key, u.name
		draft.created = s.now()
		draft.updated = draft.created
		*i = *draft
		s.hook("jira:issue_created", u, i, map[string]any{"issue_event_type_name": "issue_created"})
		return 201, map[string]any{"id": "1" + strconv.Itoa(1000+i.seq), "key": i.key}
	})
	s.api("GET /issue/{key}", func(_ http.ResponseWriter, r *http.Request, u *user) (int, any) {
		i := s.visible(r, u)
		if i == nil {
			return 404, noIssue
		}
		var want []string
		if f := r.URL.Query().Get("fields"); f != "" {
			want = strings.Split(f, ",")
		}
		return 200, s.issueJSON(u, i, want, false)
	})
	edit := func(r *http.Request, u *user, fields map[string]any) (int, any) {
		i := s.visible(r, u)
		if i == nil {
			return 404, noIssue
		}
		draft := *i
		items, bad := s.set(&draft, fields)
		if len(bad) > 0 {
			return 400, fieldErrs(bad)
		}
		draft.updated = s.now()
		*i = draft
		h := s.record(u, i, items)
		event := "issue_updated"
		if len(items) == 1 && items[0]["field"] == "assignee" {
			event = "issue_assigned"
		}
		s.hook("jira:issue_updated", u, i, map[string]any{"issue_event_type_name": event, "changelog": map[string]any{"id": h.id, "items": items}})
		return 204, nil
	}
	s.api("PUT /issue/{key}", func(_ http.ResponseWriter, r *http.Request, u *user) (int, any) {
		var in struct {
			Fields map[string]any `json:"fields"`
		}
		if err := readJSON(r, &in); err != nil {
			return 400, errs("Bad request.")
		}
		return edit(r, u, in.Fields)
	})
	s.api("PUT /issue/{key}/assignee", func(_ http.ResponseWriter, r *http.Request, u *user) (int, any) {
		var who map[string]any
		if err := readJSON(r, &who); err != nil {
			return 400, errs("Bad request.")
		}
		return edit(r, u, map[string]any{"assignee": who})
	})

	resolution := fieldMeta("resolution", "Resolution", true, map[string]any{"type": "resolution", "system": "resolution"}, options(resolutions))
	s.api("GET /issue/{key}/transitions", func(_ http.ResponseWriter, r *http.Request, u *user) (int, any) {
		i := s.visible(r, u)
		if i == nil {
			return 404, noIssue
		}
		out := []any{}
		for _, t := range transitionsFrom(i.status) {
			f := map[string]any{}
			if t.to == "Done" {
				f["resolution"] = resolution
			}
			out = append(out, map[string]any{"id": t.id, "name": t.name, "to": statusJSON(t.to), "fields": f})
		}
		return 200, map[string]any{"transitions": out}
	})
	s.api("POST /issue/{key}/transitions", func(_ http.ResponseWriter, r *http.Request, u *user) (int, any) {
		i := s.visible(r, u)
		if i == nil {
			return 404, noIssue
		}
		var in struct {
			Transition struct {
				ID string `json:"id"`
			} `json:"transition"`
			Fields map[string]map[string]string `json:"fields"`
		}
		if err := readJSON(r, &in); err != nil {
			return 400, errs("Bad request.")
		}
		ts := transitionsFrom(i.status)
		n := slices.IndexFunc(ts, func(t transition) bool { return t.id == in.Transition.ID })
		if n < 0 {
			return 400, errs("It seems that you have tried to perform a workflow operation that is not valid for the current state of this issue.")
		}
		res := ""
		if ts[n].to == "Done" {
			x, err := strconv.Atoi(in.Fields["resolution"]["id"])
			if err != nil || x < 1 || x > len(resolutions) {
				return 400, fieldErrs(map[string]string{"resolution": "Resolution is required."})
			}
			res = resolutions[x-1]
		}
		items := []map[string]any{{"field": "status", "fromString": i.status, "toString": ts[n].to}}
		i.status, i.resolution, i.updated = ts[n].to, res, s.now()
		h := s.record(u, i, items)
		s.hook("jira:issue_updated", u, i, map[string]any{"issue_event_type_name": "issue_generic", "changelog": map[string]any{"id": h.id, "items": items}})
		return 204, nil
	})

	s.api("GET /issue/{key}/comment", func(_ http.ResponseWriter, r *http.Request, u *user) (int, any) {
		i := s.visible(r, u)
		if i == nil {
			return 404, noIssue
		}
		out := []any{}
		for _, c := range i.comments {
			out = append(out, s.commentJSON(c))
		}
		return 200, map[string]any{"comments": out, "total": len(out)}
	})
	s.api("POST /issue/{key}/comment", func(_ http.ResponseWriter, r *http.Request, u *user) (int, any) {
		i := s.visible(r, u)
		if i == nil {
			return 404, noIssue
		}
		var in struct {
			Body string `json:"body"`
		}
		if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Body) == "" {
			return 400, fieldErrs(map[string]string{"comment": "Comment body can not be empty!"})
		}
		i.updated = s.now()
		c := i.addComment(s, u.name, in.Body, i.updated)
		cj := s.commentJSON(c)
		s.hook("jira:issue_updated", u, i, map[string]any{"issue_event_type_name": "issue_commented", "comment": cj})
		s.hook("comment_created", u, i, map[string]any{"comment": cj})
		return 201, cj
	})
	s.api("POST /issue/{key}/remotelink", func(_ http.ResponseWriter, r *http.Request, u *user) (int, any) {
		i := s.visible(r, u)
		var in struct {
			Object struct {
				URL string `json:"url"`
			} `json:"object"`
		}
		if i == nil || readJSON(r, &in) != nil {
			return 404, noIssue
		}
		s.remoteLinks[i.key] = append(s.remoteLinks[i.key], in.Object.URL)
		return 201, map[string]any{"id": 1}
	})

	users := func(_ http.ResponseWriter, r *http.Request, _ *user) (int, any) {
		q := r.URL.Query()
		term := strings.ToLower(q.Get("username") + q.Get("query"))
		out := []any{}
		for _, u := range s.users {
			if q.Get("project") != "" && !s.sees(u, q.Get("project")) {
				continue
			}
			if strings.Contains(strings.ToLower(u.name+" "+u.display), term) {
				out = append(out, s.person(u.name))
			}
		}
		return 200, out
	}
	s.api("GET /user/search", users)
	s.api("GET /user/assignable/search", users)
	s.api("GET /filter/favourite", func(_ http.ResponseWriter, _ *http.Request, u *user) (int, any) {
		return 200, []any{
			map[string]any{"id": "10300", "name": "My open work", "jql": "assignee = currentUser() AND resolution = Unresolved ORDER BY updated DESC"},
			map[string]any{"id": "10301", "name": "Upgrade board", "jql": `project = PLAT AND labels = upgrade ORDER BY rank`},
		}
	})

	s.mux.HandleFunc("GET /browse/{key}", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "Fake Jira issue %s\n", r.PathValue("key"))
	})
	s.mux.HandleFunc("POST /_fake/down", func(_ http.ResponseWriter, r *http.Request) { s.Down.Store(r.URL.Query().Get("on") == "true") })
	s.mux.HandleFunc("POST /_fake/revoke", func(_ http.ResponseWriter, r *http.Request) { s.Revoke(r.URL.Query().Get("token")) })
}

func (s *Server) search(_ http.ResponseWriter, r *http.Request, u *user) (int, any) {
	cloud := strings.HasSuffix(r.URL.Path, "/jql")
	if cloud != s.Cloud {
		return 404, errs("The requested endpoint does not exist on this kind of Jira.")
	}
	var in struct {
		JQL           string   `json:"jql"`
		StartAt       int      `json:"startAt"`
		MaxResults    int      `json:"maxResults"`
		Fields        []string `json:"fields"`
		Expand        any      `json:"expand"`
		ValidateQuery *bool    `json:"validateQuery"`
		NextPageToken string   `json:"nextPageToken"`
	}
	if err := readJSON(r, &in); err != nil {
		return 400, errs("Bad request.")
	}
	m, order, keys, err := compile(in.JQL, u)
	if err != nil {
		return 400, errs(err.Error())
	}
	if cloud || in.ValidateQuery == nil || *in.ValidateQuery {
		for _, k := range keys {
			if i := s.find(k); i == nil || !s.sees(u, i.project) {
				return 400, errs("An issue with key '" + k + "' does not exist for field 'key'.")
			}
		}
	}
	var hits []*issue
	for _, i := range s.issues {
		if s.sees(u, i.project) && m(i) {
			hits = append(hits, i)
		}
	}
	slices.SortStableFunc(hits, order)
	start := in.StartAt
	if cloud {
		start, _ = strconv.Atoi(in.NextPageToken)
	}
	if in.MaxResults <= 0 {
		in.MaxResults = 50
	}
	page := []any{}
	end := min(start+in.MaxResults, len(hits))
	for _, i := range hits[min(start, len(hits)):end] {
		page = append(page, s.issueJSON(u, i, in.Fields, in.Expand != nil))
	}
	if cloud {
		out := map[string]any{"issues": page, "isLast": end >= len(hits)}
		if end < len(hits) {
			out["nextPageToken"] = strconv.Itoa(end)
		}
		return 200, out
	}
	return 200, map[string]any{"issues": page, "startAt": start, "maxResults": in.MaxResults, "total": len(hits)}
}
