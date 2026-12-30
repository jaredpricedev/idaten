package work

// Whose token to use, and the shared issue cache. One rule protects restricted projects: a cached issue is shown to a
// person only after their own token has fetched it (jira_access). People without a linked account see cards through
// the service token only when the operator configured one, which is a deliberate choice to let them.

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"idaten/internal/core"

	"github.com/jackc/pgx/v5"
)

const (
	jiraFresh  = 30 * time.Second // serve from cache without asking Jira
	jiraSWR    = 10 * time.Minute // serve from cache and refresh in the background
	jiraGrant  = 15 * time.Minute // how long one successful fetch proves a person may see an issue
	jiraOutage = 24 * time.Hour   // how long that proof still serves cached cards while Jira is down
	jiraSealed = "jira"
	jiraShared = "service"
)

var (
	errJiraNotLinked = &core.Error{Status: 403, Code: "jira_not_linked", Msg: "Link your Jira account under settings to do this."}
	errJiraUnlinked  = &core.Error{Status: 409, Code: "jira_unlinked", Msg: "Jira no longer accepts your token, so it was unlinked. Create a new personal access token in Jira and link it again under settings."}
	errJiraOff       = &core.Error{Status: 404, Code: "not_found", Msg: "Jira is not set up on this server. Ask your admin to set IDATEN_JIRA_URL."}
)

type jiraSvc struct {
	app *core.App
	c   *jiraClient

	mu         sync.Mutex
	posting    sync.Mutex // one subscription post at a time per pod, so a burst cannot drain the pool
	epicField  string
	epicName   string
	fieldsAt   time.Time
	refreshing map[string]bool
}

// jiraActor is one token and the name its proofs of access are stored under.
type jiraActor struct {
	viewer string
	token  string
	userID core.ID // zero for the service token
	sealed []byte
	name   string
}

func (s *jiraSvc) own(ctx context.Context, user core.ID) (*jiraActor, error) {
	a := &jiraActor{viewer: user.String(), userID: user}
	err := s.app.DB.QueryRow(ctx, `SELECT token_enc, jira_username FROM jira_accounts WHERE user_id=$1`, user).Scan(&a.sealed, &a.name)
	if core.IsNoRows(err) {
		return nil, errJiraNotLinked
	}
	if err != nil {
		return nil, err
	}
	a.token, err = s.app.Open(jiraSealed, a.sealed)
	return a, err
}

func (s *jiraSvc) service() *jiraActor {
	if s.app.Cfg.Jira.ServiceToken == "" {
		return nil
	}
	return &jiraActor{viewer: jiraShared, token: s.app.Cfg.Jira.ServiceToken}
}

// reader is the person's own token, or the service token for cards when they have none.
func (s *jiraSvc) reader(ctx context.Context, u *core.User) (*jiraActor, error) {
	a, err := s.own(ctx, u.ID)
	if errors.Is(err, errJiraNotLinked) && !u.IsGuest {
		if sv := s.service(); sv != nil {
			return sv, nil
		}
	}
	return a, err
}

// do calls Jira as a. A personal token that Jira refuses is unlinked at once.
func (s *jiraSvc) do(ctx context.Context, a *jiraActor, method, path string, body, out any) error {
	err := s.c.call(ctx, a.token, method, path, body, out)
	if jiraStatusOf(err) != 401 {
		return err
	}
	if a.userID.IsZero() {
		s.app.Log.Error("jira refused the service token; check IDATEN_JIRA_SERVICE_TOKEN")
		return errJiraDown
	}
	bg := context.WithoutCancel(ctx)
	tag, derr := s.app.DB.Exec(bg, `DELETE FROM jira_accounts WHERE user_id=$1 AND token_enc=$2`, a.userID, a.sealed)
	if derr != nil {
		return derr
	}
	if tag.RowsAffected() > 0 {
		s.forget(bg, a.viewer)
		s.app.Audit(nil, "jira.unlink", "user", a.userID.String(), map[string]any{"reason": "jira refused the token"}, "failure")
	}
	return errJiraUnlinked
}

func (s *jiraSvc) forget(ctx context.Context, viewer string) {
	for _, q := range []string{`DELETE FROM jira_access WHERE viewer=$1`, `DELETE FROM jira_board_cache WHERE viewer=$1`} {
		if _, err := s.app.DB.Exec(ctx, q, viewer); err != nil {
			s.app.Log.Error("jira: could not drop cached access", "err", err)
		}
	}
}

// human turns a failure into something a person can act on.
func jiraHuman(err error) error {
	var e *jiraErr
	switch {
	case errors.Is(err, errJiraDown):
		return core.Unavailable("Jira is not reachable right now. Nothing was changed; try again in a minute.")
	case !errors.As(err, &e):
		return err
	case e.Status == 404:
		return &core.Error{Status: 404, Code: "not_found", Msg: "Jira could not find that, or your Jira account may not see it. " + strings.Join(e.Msgs, " ")}
	case e.Status == 403:
		return core.Forbidden("Jira does not allow this: %s", e.text())
	}
	return &core.Error{Status: 422, Code: "jira_rejected", Msg: "Jira did not accept this: " + e.text(), Fields: e.Fields}
}

// epicFields finds Data Center's "Epic Link" and "Epic Name" custom fields, which differ per install.
func (s *jiraSvc) epicFields(ctx context.Context, a *jiraActor) (link, name string) {
	s.mu.Lock()
	link, name, at := s.epicField, s.epicName, s.fieldsAt
	s.mu.Unlock()
	if s.c.cloud || time.Since(at) < time.Hour {
		return link, name
	}
	var fields []struct {
		ID     string `json:"id"`
		Schema struct {
			Custom string `json:"custom"`
		} `json:"schema"`
	}
	if err := s.do(ctx, a, "GET", "/field", nil, &fields); err != nil {
		return link, name
	}
	for _, f := range fields {
		switch {
		case strings.HasSuffix(f.Schema.Custom, ":gh-epic-link"):
			link = f.ID
		case strings.HasSuffix(f.Schema.Custom, ":gh-epic-label"):
			name = f.ID
		}
	}
	s.mu.Lock()
	s.epicField, s.epicName, s.fieldsAt = link, name, time.Now()
	s.mu.Unlock()
	return link, name
}

func (s *jiraSvc) wanted(ctx context.Context, a *jiraActor, extra ...string) []string {
	f := []string{"summary", "description", "status", "issuetype", "priority", "assignee", "reporter", "labels", "fixVersions", "duedate", "updated", "parent"}
	if link, _ := s.epicFields(ctx, a); link != "" {
		f = append(f, link)
	}
	return append(f, extra...)
}

// search runs JQL, following pages up to limit.
func (s *jiraSvc) search(ctx context.Context, a *jiraActor, jql string, limit int, fields []string, changelog bool) ([]jiraRaw, error) {
	var out []jiraRaw
	next := ""
	for len(out) < limit {
		body := map[string]any{"jql": jql, "maxResults": min(limit-len(out), 100), "fields": fields}
		path := "/search"
		if s.c.cloud {
			path = "/search/jql"
			if next != "" {
				body["nextPageToken"] = next
			}
			if changelog {
				body["expand"] = "changelog"
			}
		} else {
			body["startAt"], body["validateQuery"] = len(out), false // unknown keys are skipped, not an error
			if changelog {
				body["expand"] = []string{"changelog"}
			}
		}
		var res struct {
			Issues        []jiraRaw `json:"issues"`
			Total         int       `json:"total"`
			NextPageToken string    `json:"nextPageToken"`
		}
		if err := s.do(ctx, a, "POST", path, body, &res); err != nil {
			return nil, err
		}
		out = append(out, res.Issues...)
		next = res.NextPageToken
		if len(res.Issues) == 0 || (s.c.cloud && next == "") || (!s.c.cloud && len(out) >= res.Total) {
			break
		}
	}
	return out, nil
}

var jiraBadKeyRe = regexp.MustCompile(`[A-Z][A-Z0-9_]+-[0-9]+`)

// byKeys searches for keys. Cloud rejects a whole query that names a key the caller cannot see, so those are dropped and retried.
func (s *jiraSvc) byKeys(ctx context.Context, a *jiraActor, keys []string, fields []string) ([]jiraRaw, error) {
	for range 4 {
		if len(keys) == 0 {
			return nil, nil
		}
		raws, err := s.search(ctx, a, "key in ("+strings.Join(keys, ",")+")", len(keys), fields, false)
		var e *jiraErr
		if !errors.As(err, &e) || e.Status != 400 {
			return raws, err
		}
		bad := jiraBadKeyRe.FindAllString(e.text(), -1)
		n := len(keys)
		keys = slices.DeleteFunc(slices.Clone(keys), func(k string) bool { return slices.Contains(bad, k) })
		if n == len(keys) {
			return nil, err
		}
	}
	return nil, nil
}

// toIssues converts search results, fills epic names with one more query, and records them as seen by a.
func (s *jiraSvc) toIssues(ctx context.Context, a *jiraActor, raws []jiraRaw) ([]JiraIssue, error) {
	link, nameField := s.epicFields(ctx, a)
	out := make([]JiraIssue, 0, len(raws))
	var epics []string
	for i := range raws {
		is := raws[i].issue(s.c.base, link)
		if is.EpicKey != "" && is.EpicName == "" && jiraKeyRe.MatchString(is.EpicKey) && !slices.Contains(epics, is.EpicKey) {
			epics = append(epics, is.EpicKey)
		}
		out = append(out, is)
	}
	if len(epics) > 0 {
		f := []string{"summary"}
		if nameField != "" {
			f = append(f, nameField)
		}
		if er, err := s.byKeys(ctx, a, epics, f); err == nil {
			names := map[string]string{}
			for _, r := range er {
				var n, sum string
				r.get(nameField, &n)
				r.get("summary", &sum)
				if n == "" {
					n = sum
				}
				names[r.Key] = n
			}
			for i := range out {
				if n := names[out[i].EpicKey]; n != "" {
					out[i].EpicName = n
				}
			}
		}
	}
	for _, is := range out {
		if _, err := s.store(ctx, is); err != nil {
			return nil, err
		}
	}
	keys := make([]string, len(out))
	for i, is := range out {
		keys[i] = is.Key
	}
	return out, s.grant(ctx, a.viewer, keys)
}

// store writes an issue to the cache unless the cache already holds a newer one. It reports whether anything changed.
func (s *jiraSvc) store(ctx context.Context, i JiraIssue) (changed bool, err error) {
	i.Stale = false
	data, err := json.Marshal(i)
	if err != nil {
		return false, err
	}
	err = s.app.DB.QueryRow(ctx, `WITH old AS (SELECT data FROM jira_issues WHERE key=$1),
		up AS (INSERT INTO jira_issues AS t(key,project,summary,status,status_category,issue_type,priority,assignee,assignee_display,data,jira_updated)
		 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
		 ON CONFLICT(key) DO UPDATE SET project=$2,summary=$3,status=$4,status_category=$5,issue_type=$6,priority=$7,assignee=$8,assignee_display=$9,
		  data=CASE WHEN $10::jsonb->>'epicName'='' AND t.data->>'epicKey'=$10::jsonb->>'epicKey' THEN jsonb_set($10::jsonb,'{epicName}',COALESCE(t.data->'epicName','""')) ELSE $10::jsonb END,
		  jira_updated=$11,fetched_at=now() WHERE t.jira_updated IS NULL OR t.jira_updated<=$11 RETURNING data)
		SELECT EXISTS(SELECT 1 FROM up WHERE data IS DISTINCT FROM (SELECT data FROM old))`,
		i.Key, i.Project, i.Summary, i.Status, i.StatusCategory, i.Type, i.Priority, i.Assignee, i.AssigneeDisplay, data, i.Updated).Scan(&changed)
	if err == nil && changed {
		ticketChanged(ctx, s.app, i)
	}
	return changed, err
}

func (s *jiraSvc) grant(ctx context.Context, viewer string, keys []string) error {
	_, err := s.app.DB.Exec(ctx, `INSERT INTO jira_access(viewer,issue_key) SELECT $1,k FROM unnest($2::text[]) k
		ON CONFLICT(viewer,issue_key) DO UPDATE SET checked_at=now()`, viewer, keys)
	return err
}

type jiraCached struct {
	issue          JiraIssue
	granted, older time.Duration // age of the proof of access and of the cached row
}

func (s *jiraSvc) cached(ctx context.Context, viewer string, keys []string) (map[string]jiraCached, error) {
	rows, err := s.app.DB.Query(ctx, `SELECT i.key,i.data,extract(epoch FROM now()-a.checked_at)::float8,extract(epoch FROM now()-i.fetched_at)::float8
		FROM jira_issues i JOIN jira_access a ON a.issue_key=i.key AND a.viewer=$1 WHERE i.key=ANY($2)`, viewer, keys)
	if err != nil {
		return nil, err
	}
	out := map[string]jiraCached{}
	var k string
	var data []byte
	var g, f float64
	_, err = pgx.ForEachRow(rows, []any{&k, &data, &g, &f}, func() error {
		var c jiraCached
		if err := json.Unmarshal(data, &c.issue); err != nil {
			return err
		}
		c.granted, c.older = time.Duration(g*float64(time.Second)), time.Duration(f*float64(time.Second))
		out[k] = c
		return nil
	})
	return out, err
}

// refresh asks Jira for keys as a, stores what it gets and withdraws the proof of access for what it does not.
func (s *jiraSvc) refresh(ctx context.Context, a *jiraActor, keys []string) (map[string]JiraIssue, error) {
	raws, err := s.byKeys(ctx, a, keys, s.wanted(ctx, a))
	if err != nil {
		return nil, err
	}
	issues, err := s.toIssues(ctx, a, raws)
	if err != nil {
		return nil, err
	}
	got := map[string]JiraIssue{}
	for _, i := range issues {
		got[i.Key] = i
	}
	var gone []string
	for _, k := range keys {
		if _, ok := got[k]; !ok {
			gone = append(gone, k)
		}
	}
	if len(gone) > 0 {
		_, err = s.app.DB.Exec(ctx, `DELETE FROM jira_access WHERE viewer=$1 AND issue_key=ANY($2)`, a.viewer, gone)
	}
	return got, err
}

// cards returns the issues among keys that a may see, fast: from the cache when recent, stale when Jira is down.
func (s *jiraSvc) cards(ctx context.Context, a *jiraActor, keys []string) ([]JiraIssue, error) {
	have, err := s.cached(ctx, a.viewer, keys)
	if err != nil {
		return nil, err
	}
	got := map[string]JiraIssue{}
	var need, later []string
	for _, k := range keys {
		c, ok := have[k]
		switch {
		case ok && c.granted < jiraGrant && c.older < jiraFresh:
			got[k] = c.issue
		case ok && c.granted < jiraGrant && c.older < jiraSWR:
			c.issue.Stale = s.c.breaker.open()
			got[k] = c.issue
			later = append(later, k)
		default:
			need = append(need, k)
		}
	}
	if len(need) > 0 {
		fetched, err := s.refresh(ctx, a, need)
		switch {
		case errors.Is(err, errJiraDown):
			for _, k := range need {
				if c, ok := have[k]; ok && c.granted < jiraOutage {
					c.issue.Stale = true
					got[k] = c.issue
				}
			}
		case err != nil:
			return nil, jiraHuman(err)
		default:
			for k, i := range fetched {
				got[k] = i
			}
		}
	}
	s.revalidate(a, later)
	out := []JiraIssue{}
	for _, k := range keys {
		if i, ok := got[k]; ok {
			out = append(out, i)
		}
	}
	return out, nil
}

// revalidate refreshes in the background, once at a time per viewer and key on this pod.
func (s *jiraSvc) revalidate(a *jiraActor, keys []string) {
	s.mu.Lock()
	keys = slices.DeleteFunc(keys, func(k string) bool { return s.refreshing[a.viewer+k] })
	for _, k := range keys {
		s.refreshing[a.viewer+k] = true
	}
	s.mu.Unlock()
	if len(keys) == 0 {
		return
	}
	s.app.Go(func() {
		defer func() {
			s.mu.Lock()
			for _, k := range keys {
				delete(s.refreshing, a.viewer+k)
			}
			s.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		before, err := s.cached(ctx, a.viewer, keys)
		if err != nil {
			return
		}
		got, err := s.refresh(ctx, a, keys)
		if err != nil {
			return
		}
		for k, i := range got {
			if !i.Updated.Equal(before[k].issue.Updated) {
				s.announce(ctx, i)
			}
		}
	})
}

// canSee reports whether this person (or the service account when they have no account) may see key.
func (s *jiraSvc) canSee(ctx context.Context, user core.ID, key string) bool {
	var active, guest bool
	if err := s.app.DB.QueryRow(ctx, `SELECT deactivated_at IS NULL, is_guest FROM users WHERE id=$1`, user).Scan(&active, &guest); err != nil || !active {
		return false // a departed person's token vouches for nothing
	}
	a, err := s.own(ctx, user)
	if errors.Is(err, errJiraNotLinked) && !guest {
		a, err = s.service(), nil
	}
	if err != nil || a == nil {
		return false
	}
	var ok bool
	if s.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM jira_access WHERE viewer=$1 AND issue_key=$2 AND checked_at>now()-make_interval(secs=>$3))`,
		a.viewer, key, jiraGrant.Seconds()).Scan(&ok) == nil && ok {
		return true
	}
	got, err := s.refresh(ctx, a, []string{key})
	_, ok = got[key]
	return err == nil && ok
}
