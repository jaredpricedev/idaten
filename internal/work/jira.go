package work

// Jira routes: linking an account, reading issues and the lookups the forms need. See docs/API.md, "Work".

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"muster/internal/core"

	"github.com/jackc/pgx/v5"
)

var jiraServices sync.Map // *core.App → *jiraSvc, so the board routes share the client, breaker and cache

func jiraFor(app *core.App) *jiraSvc {
	v, _ := jiraServices.Load(app)
	s, _ := v.(*jiraSvc)
	return s
}

func registerJira(app *core.App) {
	cfg := app.Cfg.Jira
	hc, err := core.TrustedClient(cfg.CAFile, 5*time.Second)
	if err != nil {
		app.Log.Error("jira: cannot use MUSTER_JIRA_CA_FILE; system roots only", "err", err)
		hc, _ = core.TrustedClient("", 5*time.Second)
	}
	s := &jiraSvc{app: app, c: &jiraClient{base: strings.TrimRight(cfg.URL, "/"), cloud: cfg.Flavor == "cloud", http: hc}, refreshing: map[string]bool{}}
	jiraServices.Store(app, s)

	on := func(h func(*core.Ctx) error) func(*core.Ctx) error {
		return func(c *core.Ctx) error {
			if s.c.base == "" {
				return errJiraOff
			}
			return h(c)
		}
	}
	app.Handle("GET /api/v1/jira/status", s.status)
	app.Handle("PUT /api/v1/jira/account", on(s.link), core.Rate(10))
	app.Handle("DELETE /api/v1/jira/account", s.unlink)
	app.Handle("GET /api/v1/jira/issues", on(s.list), core.Rate(120))
	app.Handle("GET /api/v1/jira/issues/{key}", on(s.get), core.Rate(240))
	app.Handle("GET /api/v1/jira/cards", s.cardsRoute, core.Rate(600))
	app.Handle("POST /api/v1/jira/issues", on(s.create), core.Rate(30))
	app.Handle("PATCH /api/v1/jira/issues/{key}", on(s.edit), core.Rate(60))
	app.Handle("POST /api/v1/jira/issues/{key}/transition", on(s.transition), core.Rate(60))
	app.Handle("POST /api/v1/jira/issues/{key}/comments", on(s.comment), core.Rate(60))
	app.Handle("POST /api/v1/jira/issues/{key}/attach-thread", on(s.attachThread), core.Rate(30))
	app.Handle("GET /api/v1/jira/projects", on(s.projects))
	app.Handle("GET /api/v1/jira/projects/{key}/types", on(s.types))
	app.Handle("GET /api/v1/jira/users", on(s.users), core.Rate(240))
	app.Handle("GET /api/v1/jira/filters", on(s.filters))
	app.Handle("GET /api/v1/channels/{id}/jira/subscriptions", s.subscriptions)
	app.Handle("POST /api/v1/channels/{id}/jira/subscriptions", on(s.subscribe), core.Rate(20))
	app.Handle("DELETE /api/v1/jira/subscriptions/{id}", s.unsubscribe)
	app.Handle("POST /hooks/jira", s.webhook, core.Public(), core.CrossOrigin())

	if s.c.base == "" {
		return
	}
	app.Job("jira-comments", 3*time.Second, s.syncComments)
	app.Job("jira-poll", time.Minute, s.poll)
	app.Job("jira-prune", time.Hour, s.prune)
}

type jiraStatus struct {
	Configured  bool   `json:"configured"`
	Flavor      string `json:"flavor"`
	URL         string `json:"url"`
	Linked      bool   `json:"linked"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
}

func (s *jiraSvc) statusOf(ctx context.Context, user core.ID) (jiraStatus, error) {
	st := jiraStatus{Configured: s.c.base != "", Flavor: "datacenter", URL: s.c.base}
	if s.c.cloud {
		st.Flavor = "cloud"
	}
	err := s.app.DB.QueryRow(ctx, `SELECT jira_username,jira_display FROM jira_accounts WHERE user_id=$1`, user).Scan(&st.Username, &st.DisplayName)
	if core.IsNoRows(err) {
		return st, nil
	}
	st.Linked = err == nil
	return st, err
}

func (s *jiraSvc) status(c *core.Ctx) error {
	st, err := s.statusOf(c.Context(), c.User.ID)
	if err != nil {
		return err
	}
	return c.OK(st)
}

func (s *jiraSvc) link(c *core.Ctx) error {
	var in struct {
		Token string `json:"token"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	in.Token = strings.TrimSpace(in.Token)
	if in.Token == "" || len(in.Token) > 2000 || strings.ContainsAny(in.Token, "\r\n ") {
		return core.Invalid("token", "Paste your Jira personal access token.")
	}
	if s.c.cloud && !strings.Contains(in.Token, ":") {
		return core.Invalid("token", "For Jira Cloud, enter your email address and API token as email:token.")
	}
	var me jiraUser
	err := s.c.call(c.Context(), in.Token, "GET", "/myself", nil, &me)
	switch {
	case jiraStatusOf(err) == 401 || jiraStatusOf(err) == 403:
		s.app.Audit(c, "jira.link", "user", c.User.ID.String(), nil, "failure")
		return core.Invalid("token", "Jira did not accept that token. Check that it is complete and has not expired.")
	case err != nil:
		return jiraHuman(err)
	case me.id() == "":
		return core.Invalid("token", "Jira did not say whose token that is. Check MUSTER_JIRA_URL with your admin.")
	}
	s.forget(c.Context(), c.User.ID.String()) // a different Jira account may see different things
	_, err = s.app.DB.Exec(c.Context(), `INSERT INTO jira_accounts(user_id,token_enc,jira_username,jira_display) VALUES($1,$2,$3,$4)
		ON CONFLICT(user_id) DO UPDATE SET token_enc=$2,jira_username=$3,jira_display=$4,verified_at=now()`,
		c.User.ID, s.app.Seal(jiraSealed, in.Token), me.id(), me.DisplayName)
	if err != nil {
		return err
	}
	s.app.Audit(c, "jira.link", "user", c.User.ID.String(), map[string]any{"jiraUser": me.id()}, "success")
	return s.status(c)
}

func (s *jiraSvc) unlink(c *core.Ctx) error {
	tag, err := s.app.DB.Exec(c.Context(), `DELETE FROM jira_accounts WHERE user_id=$1`, c.User.ID)
	if err != nil {
		return err
	}
	s.forget(c.Context(), c.User.ID.String())
	if tag.RowsAffected() > 0 {
		s.app.Audit(c, "jira.unlink", "user", c.User.ID.String(), nil, "success")
	}
	return c.NoContent()
}

func jiraItems(c *core.Ctx, items any) error {
	return c.OK(map[string]any{"items": items, "nextCursor": ""})
}

func jiraKey(s string) (string, error) {
	k := strings.ToUpper(strings.TrimSpace(s))
	if !jiraKeyRe.MatchString(k) {
		return "", core.NotFound("That Jira issue")
	}
	return k, nil
}

func (s *jiraSvc) cardsRoute(c *core.Ctx) error {
	var keys []string
	for _, k := range strings.Split(c.Query("keys"), ",") {
		if k, err := jiraKey(k); err == nil && !slices.Contains(keys, k) && len(keys) < 100 {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 || s.c.base == "" {
		return jiraItems(c, []JiraIssue{})
	}
	a, err := s.reader(c.Context(), c.User)
	if errors.Is(err, errJiraNotLinked) {
		return jiraItems(c, []JiraIssue{})
	}
	if err != nil {
		return err
	}
	out, err := s.cards(c.Context(), a, keys)
	if err != nil {
		return err
	}
	return jiraItems(c, out)
}

var jiraQuote = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

func (s *jiraSvc) list(c *core.Ctx) error {
	a, err := s.own(c.Context(), c.User.ID)
	if err != nil {
		return err
	}
	limit := max(c.QueryInt("limit", 50, 100), 1)
	q, jql := strings.TrimSpace(c.Query("q")), strings.TrimSpace(c.Query("jql"))
	switch {
	case jql != "":
	case q != "":
		jql = `text ~ "` + jiraQuote.Replace(q) + `"`
		if k, err := jiraKey(q); err == nil {
			// Cloud refuses a query naming a missing key, so a key-shaped search is the key alone there.
			if s.c.cloud {
				jql = "key = " + k
			} else {
				jql = "key = " + k + " OR " + jql
			}
		}
		jql += " ORDER BY updated DESC"
	default:
		jql = "assignee = currentUser() AND resolution = Unresolved ORDER BY updated DESC"
	}
	raws, err := s.search(c.Context(), a, jql, limit, s.wanted(c.Context(), a), false)
	if jiraStatusOf(err) == 400 {
		var e *jiraErr
		errors.As(err, &e)
		return core.Invalid("jql", "Jira cannot run that search: "+e.text())
	}
	if err != nil {
		return jiraHuman(err)
	}
	out, err := s.toIssues(c.Context(), a, raws)
	if err != nil {
		return jiraHuman(err)
	}
	return jiraItems(c, out)
}

func (s *jiraSvc) get(c *core.Ctx) error {
	key, err := jiraKey(c.Param("key"))
	if err != nil {
		return err
	}
	a, err := s.own(c.Context(), c.User.ID)
	if err != nil {
		return err
	}
	d, err := s.detail(c.Context(), c.User, a, key)
	if errors.Is(err, errJiraDown) {
		have, cerr := s.cached(c.Context(), a.viewer, []string{key})
		if h, ok := have[key]; cerr == nil && ok && h.granted < jiraOutage {
			d = jiraEmptyDetail(h.issue)
			d.Stale = true
			d.Messages, err = s.linkedMessages(c.Context(), c.User, key)
		}
	}
	if err != nil {
		return jiraHuman(err)
	}
	return c.OK(d)
}

func jiraEmptyDetail(i JiraIssue) *JiraIssueDetail {
	return &JiraIssueDetail{JiraIssue: i, Comments: []jiraComment{}, Transitions: []jiraTransition{}, Links: []jiraRef{}, Subtasks: []jiraRef{}, Messages: []jiraMessageRef{}}
}

type jiraTransitionJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	To   struct {
		jiraStatusJSON
	} `json:"to"`
	Fields map[string]jiraFieldMeta `json:"fields"`
}

func (t jiraTransitionJSON) fields() []JiraField {
	out := []JiraField{}
	for id, m := range t.Fields {
		out = append(out, m.field(id))
	}
	slices.SortFunc(out, func(a, b JiraField) int { return strings.Compare(a.Name, b.Name) })
	return out
}
func (t jiraTransitionJSON) view() jiraTransition {
	return jiraTransition{ID: t.ID, Name: t.Name, To: t.To.Name, ToCategory: t.To.category(),
		RequiredFields: slices.DeleteFunc(t.fields(), func(f JiraField) bool { return !f.Required })}
}

func (s *jiraSvc) transitions(ctx context.Context, a *jiraActor, key string) ([]jiraTransitionJSON, error) {
	var res struct {
		Transitions []jiraTransitionJSON `json:"transitions"`
	}
	err := s.do(ctx, a, "GET", "/issue/"+key+"/transitions?expand=transitions.fields", nil, &res)
	return res.Transitions, err
}

// detail reads one issue with the caller's own token.
func (s *jiraSvc) detail(ctx context.Context, u *core.User, a *jiraActor, key string) (*JiraIssueDetail, error) {
	var raw jiraRaw
	fields := strings.Join(s.wanted(ctx, a, "comment", "issuelinks", "subtasks"), ",")
	err := s.do(ctx, a, "GET", "/issue/"+key+"?fields="+url.QueryEscape(fields), nil, &raw)
	if st := jiraStatusOf(err); st == 403 || st == 404 {
		if _, derr := s.app.DB.Exec(ctx, `DELETE FROM jira_access WHERE viewer=$1 AND issue_key=$2`, a.viewer, key); derr != nil {
			return nil, derr
		}
		return nil, core.NotFound("That Jira issue")
	}
	if err != nil {
		return nil, err
	}
	issues, err := s.toIssues(ctx, a, []jiraRaw{raw})
	if err != nil {
		return nil, err
	}
	d := jiraEmptyDetail(issues[0])
	var com struct {
		Comments []jiraRawComment `json:"comments"`
	}
	raw.get("comment", &com)
	for _, cm := range com.Comments {
		d.Comments = append(d.Comments, cm.view())
	}
	var links []struct {
		Type struct {
			Inward  string `json:"inward"`
			Outward string `json:"outward"`
		} `json:"type"`
		In  *jiraShort `json:"inwardIssue"`
		Out *jiraShort `json:"outwardIssue"`
	}
	raw.get("issuelinks", &links)
	for _, l := range links {
		other, label := l.Out, l.Type.Outward
		if other == nil {
			other, label = l.In, l.Type.Inward
		}
		if other != nil {
			d.Links = append(d.Links, jiraRef{Type: label, Key: other.Key, Summary: other.Fields.Summary, Status: other.Fields.Status.Name})
		}
	}
	var subs []jiraShort
	raw.get("subtasks", &subs)
	for _, t := range subs {
		d.Subtasks = append(d.Subtasks, jiraRef{Key: t.Key, Summary: t.Fields.Summary, Status: t.Fields.Status.Name})
	}
	ts, err := s.transitions(ctx, a, key)
	if err != nil {
		return nil, err
	}
	for _, t := range ts {
		d.Transitions = append(d.Transitions, t.view())
	}
	d.Messages, err = s.linkedMessages(ctx, u, d.Key)
	return d, err
}

// linkedMessages lists only the messages this person may read.
func (s *jiraSvc) linkedMessages(ctx context.Context, u *core.User, key string) ([]jiraMessageRef, error) {
	rows, err := s.app.DB.Query(ctx, `SELECT l.message_id,l.channel_id,l.relation FROM jira_links l JOIN messages m ON m.id=l.message_id AND m.deleted_at IS NULL
		WHERE l.issue_key=$1 ORDER BY m.seq DESC LIMIT 100`, key)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[jiraMessageRef])
	if err != nil {
		return nil, err
	}
	readable := map[core.ID]bool{}
	out := []jiraMessageRef{}
	for _, m := range all {
		ok, seen := readable[m.ChannelID]
		if !seen {
			_, err := s.app.CanRead(ctx, u, m.ChannelID)
			ok = err == nil
			readable[m.ChannelID] = ok
		}
		if ok {
			out = append(out, m)
		}
	}
	return out, nil
}

// ───────── lookups for forms

func (s *jiraSvc) projects(c *core.Ctx) error {
	a, err := s.own(c.Context(), c.User.ID)
	if err != nil {
		return err
	}
	type p struct {
		Key  string `json:"key"`
		Name string `json:"name"`
	}
	out := []p{}
	if s.c.cloud {
		for start := 0; start < 1000; start += 100 {
			var res struct {
				Values []p  `json:"values"`
				IsLast bool `json:"isLast"`
			}
			if err := s.do(c.Context(), a, "GET", "/project/search?maxResults=100&startAt="+itoa(start), nil, &res); err != nil {
				return jiraHuman(err)
			}
			out = append(out, res.Values...)
			if res.IsLast || len(res.Values) == 0 {
				break
			}
		}
	} else if err := s.do(c.Context(), a, "GET", "/project", nil, &out); err != nil {
		return jiraHuman(err)
	}
	return jiraItems(c, out)
}

type jiraType struct {
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	Icon   string      `json:"icon"`
	Fields []JiraField `json:"fields"`
}

func (s *jiraSvc) issueTypes(ctx context.Context, a *jiraActor, project string) ([]jiraNamed, error) {
	var res struct {
		Values     []jiraNamed `json:"values"`     // Data Center
		IssueTypes []jiraNamed `json:"issueTypes"` // Cloud
		Projects   []struct {
			IssueTypes []jiraNamed `json:"issuetypes"`
		} `json:"projects"` // before Jira 8.4
	}
	err := s.do(ctx, a, "GET", "/issue/createmeta/"+project+"/issuetypes?maxResults=100", nil, &res)
	if jiraStatusOf(err) == 404 && !s.c.cloud {
		err = s.do(ctx, a, "GET", "/issue/createmeta?projectKeys="+project, nil, &res)
		if len(res.Projects) > 0 {
			res.Values = res.Projects[0].IssueTypes
		} else if err == nil {
			return nil, &jiraErr{Status: 404}
		}
	}
	return append(res.Values, res.IssueTypes...), err
}

// Set by Muster itself, so never asked for on the create form.
var jiraOwnFields = []string{"project", "issuetype", "summary", "description", "reporter", "attachment", "issuelinks"}

// typeFields reads the create screen of one issue type.
func (s *jiraSvc) typeFields(ctx context.Context, a *jiraActor, project, typeID string) ([]JiraField, error) {
	var res struct {
		Values   []jiraFieldMeta `json:"values"` // Data Center
		Fields   []jiraFieldMeta `json:"fields"` // Cloud
		Projects []struct {
			IssueTypes []struct {
				ID     string                   `json:"id"`
				Fields map[string]jiraFieldMeta `json:"fields"`
			} `json:"issuetypes"`
		} `json:"projects"`
	}
	err := s.do(ctx, a, "GET", "/issue/createmeta/"+project+"/issuetypes/"+url.PathEscape(typeID)+"?maxResults=200", nil, &res)
	if jiraStatusOf(err) == 404 && !s.c.cloud {
		err = s.do(ctx, a, "GET", "/issue/createmeta?expand=projects.issuetypes.fields&projectKeys="+project+"&issuetypeIds="+url.QueryEscape(typeID), nil, &res)
		for _, p := range res.Projects {
			for _, t := range p.IssueTypes {
				for id, m := range t.Fields {
					m.FieldID = id
					res.Values = append(res.Values, m)
				}
			}
		}
	}
	if err != nil {
		return nil, err
	}
	_, epicName := s.epicFields(ctx, a)
	out := []JiraField{}
	for _, m := range append(res.Values, res.Fields...) {
		f := m.field(m.FieldID)
		if slices.Contains(jiraOwnFields, f.ID) || (f.Type == "unsupported" && !f.Required) || (f.ID == epicName && !f.Required) {
			continue
		}
		out = append(out, f)
	}
	slices.SortStableFunc(out, func(a, b JiraField) int {
		if a.Required != b.Required {
			if a.Required {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out, nil
}

func jiraProject(s string) (string, error) {
	p := strings.ToUpper(strings.TrimSpace(s))
	if !jiraKeyRe.MatchString(p + "-1") { // a project key is the part of an issue key before the dash
		return "", core.Invalid("project", "Choose a Jira project.")
	}
	return p, nil
}

func (s *jiraSvc) types(c *core.Ctx) error {
	project, err := jiraProject(c.Param("key"))
	if err != nil {
		return err
	}
	a, err := s.own(c.Context(), c.User.ID)
	if err != nil {
		return err
	}
	types, err := s.issueTypes(c.Context(), a, project)
	if err != nil {
		return jiraHuman(err)
	}
	out := []jiraType{}
	for _, t := range types {
		if t.Subtask { // a subtask needs a parent, which this form has no place for
			continue
		}
		f, err := s.typeFields(c.Context(), a, project, t.ID)
		if err != nil {
			return jiraHuman(err)
		}
		out = append(out, jiraType{ID: t.ID, Name: t.Name, Icon: jiraTypeIcon(t.Name, false), Fields: f})
	}
	return jiraItems(c, out)
}

func (s *jiraSvc) users(c *core.Ctx) error {
	a, err := s.own(c.Context(), c.User.ID)
	if err != nil {
		return err
	}
	q, project := strings.TrimSpace(c.Query("q")), strings.ToUpper(c.Query("project"))
	v := url.Values{"maxResults": {"20"}}
	param := "username"
	if s.c.cloud {
		param = "query"
	}
	v.Set(param, q)
	path := "/user/search?"
	if project != "" {
		if project, err = jiraProject(project); err != nil {
			return err
		}
		v.Set("project", project)
		path = "/user/assignable/search?"
	} else if q == "" {
		return jiraItems(c, []any{})
	}
	var res []jiraUser
	if err := s.do(c.Context(), a, "GET", path+v.Encode(), nil, &res); err != nil {
		return jiraHuman(err)
	}
	type u struct {
		Username    string `json:"username"`
		DisplayName string `json:"displayName"`
	}
	out := []u{}
	for _, r := range res {
		out = append(out, u{r.id(), r.DisplayName})
	}
	return jiraItems(c, out)
}

func (s *jiraSvc) filters(c *core.Ctx) error {
	a, err := s.own(c.Context(), c.User.ID)
	if err != nil {
		return err
	}
	var res []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		JQL  string `json:"jql"`
	}
	if err := s.do(c.Context(), a, "GET", "/filter/favourite", nil, &res); err != nil {
		return jiraHuman(err)
	}
	if res == nil {
		return jiraItems(c, []any{})
	}
	return jiraItems(c, res)
}
