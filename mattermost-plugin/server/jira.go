package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Tickets are read and changed with each person's own Jira token, so Jira's permissions and history stay right.

type jiraAccount struct {
	Token   []byte `json:"token"` // sealed with the encryption key from the settings
	Name    string `json:"name"`  // what Jira calls them
	Display string `json:"display"`
}

func jiraUserKey(user string) string { return "jira:" + user }

func (c *configuration) sealer() (cipher.AEAD, error) {
	if len(c.EncryptionKey) < 16 {
		return nil, &apiError{Status: 503, Code: "jira_not_set_up", Msg: "A system admin has to generate the encryption key in the plugin's settings first."}
	}
	k := sha256.Sum256([]byte(c.EncryptionKey))
	b, err := aes.NewCipher(k[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(b)
}

var errNotLinked = &apiError{Status: 409, Code: "jira_not_linked", Msg: "Link your Jira account first."}

type jiraUser struct {
	Name      string `json:"name"`
	AccountID string `json:"accountId"`
	Display   string `json:"displayName"`
}

func (u *jiraUser) id() string {
	if u == nil {
		return ""
	}
	if u.AccountID != "" {
		return u.AccountID
	}
	return u.Name
}

func (p *Plugin) jiraToken(user string) (*jiraAccount, string, error) {
	if p.config().jiraBase() == "" {
		return nil, "", &apiError{Status: 503, Code: "jira_not_set_up", Msg: "Jira is not set up. A system admin adds its address in the plugin's settings."}
	}
	seal, err := p.config().sealer()
	if err != nil {
		return nil, "", err
	}
	a, _, err := load[jiraAccount](p, jiraUserKey(user))
	if err != nil {
		return nil, "", err
	}
	if a == nil {
		return nil, "", errNotLinked
	}
	t, err := seal.Open(nil, nil, a.Token, []byte(user))
	if err != nil { // the key was changed since
		return nil, "", errNotLinked
	}
	return a, string(t), nil
}

// jira sends one request as a person.
func (p *Plugin) jira(ctx context.Context, user, method, path string, body, out any) error {
	_, token, err := p.jiraToken(user)
	if err != nil {
		return err
	}
	return jiraHuman(p.client().call(ctx, token, method, path, body, out))
}

func jiraHuman(err error) error {
	var e *jiraErr
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errJiraDown):
		return &apiError{Status: 503, Code: "jira_down", Msg: "Jira does not answer. Try again in a moment."}
	case errors.As(err, &e):
		switch e.Status {
		case 401:
			return &apiError{Status: 409, Code: "jira_not_linked", Msg: "Jira refused your token. It may have expired. Link your account again."}
		case 403:
			return forbidden("Your Jira account may not do that.")
		case 404:
			return notFound("That ticket")
		}
		return badRequest("Jira refused: %s", e.text())
	}
	return err
}

func (p *Plugin) linkJira(r *http.Request, user string) (any, error) {
	var in struct {
		Token string `json:"token"`
	}
	if err := bind(r, &in); err != nil {
		return nil, err
	}
	if in.Token = strings.TrimSpace(in.Token); in.Token == "" || len(in.Token) > 2000 || strings.ContainsAny(in.Token, "\r\n") {
		return nil, invalid("token", "Paste a personal access token from Jira.")
	}
	if p.config().jiraBase() == "" {
		return nil, &apiError{Status: 503, Code: "jira_not_set_up", Msg: "Jira is not set up. A system admin adds its address in the plugin's settings."}
	}
	seal, err := p.config().sealer()
	if err != nil {
		return nil, err
	}
	var me jiraUser
	if err := p.client().call(r.Context(), in.Token, "GET", "/myself", nil, &me); err != nil {
		var e *jiraErr
		if errors.As(err, &e) && (e.Status == 401 || e.Status == 403) {
			return nil, invalid("token", "Jira did not accept that token.")
		}
		return nil, jiraHuman(err)
	}
	raw, err := json.Marshal(jiraAccount{Token: seal.Seal(nil, nil, []byte(in.Token), []byte(user)), Name: me.id(), Display: me.Display})
	if err != nil {
		return nil, err
	}
	if appErr := p.API.KVSet(jiraUserKey(user), raw); appErr != nil {
		return nil, appErr
	}
	return p.me(r, user)
}

func (p *Plugin) unlinkJira(r *http.Request, user string) (any, error) {
	if appErr := p.API.KVDelete(jiraUserKey(user)); appErr != nil {
		return nil, appErr
	}
	return p.me(r, user)
}

func (p *Plugin) me(_ *http.Request, user string) (any, error) {
	c := p.config()
	_, sealErr := c.sealer()
	out := map[string]any{"jiraUrl": c.jiraBase(), "cloud": c.cloud(), "configured": c.jiraBase() != "" && sealErr == nil, "linked": false, "name": ""}
	if a, _, err := p.jiraToken(user); err == nil {
		out["linked"], out["name"] = true, a.Display
	}
	return out, nil
}

// ───────── reading

type named struct {
	Name string `json:"name"`
}
type jiraStatus struct {
	Name     string `json:"name"`
	Category struct {
		Key string `json:"key"`
	} `json:"statusCategory"`
}

func (s jiraStatus) category() string {
	switch s.Category.Key {
	case "done":
		return "done"
	case "indeterminate":
		return "in_progress"
	}
	return "todo"
}

type rawIssue struct {
	Key    string `json:"key"`
	Fields struct {
		Summary     string     `json:"summary"`
		Description string     `json:"description"`
		Status      jiraStatus `json:"status"`
		Type        named      `json:"issuetype"`
		Priority    *named     `json:"priority"`
		Assignee    *jiraUser  `json:"assignee"`
		Reporter    *jiraUser  `json:"reporter"`
		Labels      []string   `json:"labels"`
		DueDate     string     `json:"duedate"`
		Comment     struct {
			Comments []rawComment `json:"comments"`
			Total    int          `json:"total"`
		} `json:"comment"`
	} `json:"fields"`
}
type rawComment struct {
	ID      string    `json:"id"`
	Author  *jiraUser `json:"author"`
	Body    string    `json:"body"`
	Created string    `json:"created"` // 2026-03-01T10:11:12.000+0000
}
type comment struct {
	ID     string    `json:"id"`
	Author string    `json:"author"`
	Body   string    `json:"body"`
	At     time.Time `json:"at"`
}
type transition struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	To       string `json:"to"`
	Category string `json:"category"`
	Fields   bool   `json:"fields"` // Jira wants more than the status, so it has to be done there
}
type issue struct {
	Key         string       `json:"key"`
	URL         string       `json:"url"`
	Summary     string       `json:"summary"`
	Description string       `json:"description"`
	Status      string       `json:"status"`
	Category    string       `json:"category"`
	Type        string       `json:"type"`
	Priority    string       `json:"priority"`
	Assignee    string       `json:"assignee"`
	AssigneeID  string       `json:"assigneeId"`
	Reporter    string       `json:"reporter"`
	Labels      []string     `json:"labels"`
	DueDate     string       `json:"dueDate"`
	Comments    []comment    `json:"comments"`
	MoreBefore  int          `json:"moreBefore"` // older comments that are not shown
	Transitions []transition `json:"transitions"`
}

func (r *rawIssue) view(base string) issue {
	f := r.Fields
	i := issue{Key: r.Key, URL: base + "/browse/" + r.Key, Summary: f.Summary, Description: f.Description, Status: f.Status.Name, Category: f.Status.category(), Type: f.Type.Name, AssigneeID: f.Assignee.id(), Labels: f.Labels, DueDate: f.DueDate, Comments: []comment{}, Transitions: []transition{}}
	if f.Priority != nil {
		i.Priority = f.Priority.Name
	}
	if f.Assignee != nil {
		i.Assignee = f.Assignee.Display
	}
	if f.Reporter != nil {
		i.Reporter = f.Reporter.Display
	}
	if i.Labels == nil {
		i.Labels = []string{}
	}
	all := f.Comment.Comments
	show := all[max(0, len(all)-30):]
	i.MoreBefore = max(f.Comment.Total, len(all)) - len(show)
	for _, c := range show {
		x := comment{ID: c.ID, Author: "Somebody", Body: c.Body}
		if c.Author != nil {
			x.Author = c.Author.Display
		}
		x.At, _ = time.Parse("2006-01-02T15:04:05.999-0700", c.Created)
		i.Comments = append(i.Comments, x)
	}
	return i
}

const listFields = "summary,status,issuetype,priority,assignee,duedate"

func (p *Plugin) search(ctx context.Context, user, jql string) ([]issue, error) {
	path := "/search"
	if p.config().cloud() {
		path = "/search/jql"
	}
	var res struct {
		Issues []rawIssue `json:"issues"`
	}
	if err := p.jira(ctx, user, "POST", path, map[string]any{"jql": jql, "maxResults": 30, "fields": strings.Split(listFields, ",")}, &res); err != nil {
		return nil, err
	}
	out := []issue{}
	for _, r := range res.Issues {
		out = append(out, r.view(p.config().jiraBase()))
	}
	return out, nil
}

var jqlText = strings.NewReplacer(`\`, ` `, `"`, ` `, "\n", " ", "\r", " ")

func (p *Plugin) findIssues(r *http.Request, user string) (any, error) {
	q := strings.TrimSpace(cut(r.URL.Query().Get("q"), 200))
	jql := "assignee = currentUser() AND resolution = Unresolved ORDER BY updated DESC"
	if q != "" {
		words := strings.TrimSpace(strings.Map(func(c rune) rune { // Lucene's own signs would be read as commands
			if strings.ContainsRune(`+-&|!(){}[]^~*?:/`, c) {
				return ' '
			}
			return c
		}, jqlText.Replace(q)))
		if words == "" {
			return map[string]any{"items": []issue{}}, nil
		}
		jql = `text ~ "` + words + `" ORDER BY updated DESC`
	}
	l, err := p.search(r.Context(), user, jql)
	return map[string]any{"items": l}, err
}

func issueKey(r *http.Request) (string, error) {
	k := strings.ToUpper(r.PathValue("key"))
	if !jiraKeyRe.MatchString(k) {
		return "", badRequest("Write a Jira key such as OPS-120.")
	}
	return k, nil
}

func (p *Plugin) issue(ctx context.Context, user, key string) (*issue, error) {
	var raw rawIssue
	if err := p.jira(ctx, user, "GET", "/issue/"+key+"?fields="+listFields+",description,reporter,labels,comment", nil, &raw); err != nil {
		return nil, err
	}
	i := raw.view(p.config().jiraBase())
	var res struct {
		Transitions []struct {
			ID     string     `json:"id"`
			Name   string     `json:"name"`
			To     jiraStatus `json:"to"`
			Fields map[string]struct {
				Required bool `json:"required"`
				Default  bool `json:"hasDefaultValue"`
			} `json:"fields"`
		} `json:"transitions"`
	}
	if err := p.jira(ctx, user, "GET", "/issue/"+key+"/transitions?expand=transitions.fields", nil, &res); err != nil {
		return nil, err
	}
	for _, t := range res.Transitions {
		x := transition{ID: t.ID, Name: t.Name, To: t.To.Name, Category: t.To.category()}
		for _, f := range t.Fields {
			x.Fields = x.Fields || (f.Required && !f.Default)
		}
		i.Transitions = append(i.Transitions, x)
	}
	return &i, nil
}

func (p *Plugin) getIssue(r *http.Request, user string) (any, error) {
	k, err := issueKey(r)
	if err != nil {
		return nil, err
	}
	i, err := p.issue(r.Context(), user, k)
	if err != nil {
		return nil, err
	}
	return i, nil
}

// changed reads the ticket again after a change, and lets upgrades that wait for it see its new status at once.
func (p *Plugin) changed(ctx context.Context, user, key string) (any, error) {
	i, err := p.issue(ctx, user, key)
	if err != nil {
		return nil, err
	}
	p.eachTeam(func(team string, t *teamDoc) {
		if p.inTeam(user, team) != nil {
			return
		}
		for _, o := range t.Open {
			if u, err := p.upgrade(o.ID); err == nil && u.Ticket.Key == key {
				p.ticketSeen(u, upgradeTicket{Key: key, Title: i.Summary, Status: i.Status, Category: i.Category})
			}
		}
	})
	return i, nil
}

func (p *Plugin) people(r *http.Request, user string) (any, error) {
	k, err := issueKey(r)
	if err != nil {
		return nil, err
	}
	q := url.Values{"issueKey": {k}, "maxResults": {"15"}}
	if p.config().cloud() {
		q.Set("query", r.URL.Query().Get("q"))
	} else {
		q.Set("username", r.URL.Query().Get("q"))
	}
	var l []jiraUser
	if err := p.jira(r.Context(), user, "GET", "/user/assignable/search?"+q.Encode(), nil, &l); err != nil {
		return nil, err
	}
	out := []map[string]string{}
	for _, u := range l {
		out = append(out, map[string]string{"id": u.id(), "name": u.Display})
	}
	return map[string]any{"items": out}, nil
}

// changeIssue does one of the three things people do most: move it, hand it over, comment on it.
func (p *Plugin) changeIssue(r *http.Request, user string) (any, error) {
	k, err := issueKey(r)
	if err != nil {
		return nil, err
	}
	var in struct {
		Transition string  `json:"transition"`
		Assignee   *string `json:"assignee"` // "" is nobody, "me" is the person asking
		Comment    string  `json:"comment"`
	}
	if err := bind(r, &in); err != nil {
		return nil, err
	}
	in.Comment = strings.TrimSpace(in.Comment)
	n := 0
	for _, x := range []bool{in.Transition != "", in.Assignee != nil, in.Comment != ""} {
		if x {
			n++
		}
	}
	if n != 1 {
		return nil, badRequest("Send one change at a time.")
	}
	ctx := r.Context()
	switch {
	case in.Transition != "":
		err = p.jira(ctx, user, "POST", "/issue/"+k+"/transitions", map[string]any{"transition": map[string]string{"id": in.Transition}}, nil)
	case in.Assignee != nil:
		who := any(*in.Assignee)
		if *in.Assignee == "" {
			who = nil
		} else if *in.Assignee == "me" {
			a, _, err := p.jiraToken(user)
			if err != nil {
				return nil, err
			}
			who = a.Name
		}
		field := "name"
		if p.config().cloud() {
			field = "accountId"
		}
		err = p.jira(ctx, user, "PUT", "/issue/"+k+"/assignee", map[string]any{field: who}, nil)
	default:
		if len([]rune(in.Comment)) > 32000 {
			return nil, invalid("comment", "Jira takes up to 32,000 characters.")
		}
		err = p.jira(ctx, user, "POST", "/issue/"+k+"/comment", map[string]string{"body": in.Comment}, nil)
	}
	if err != nil {
		return nil, err
	}
	return p.changed(context.WithoutCancel(ctx), user, k)
}

// ───────── tickets of upgrades

// lookUp reads a ticket as the person linking it, so nobody can put a ticket's title in front of the team that they could
// not read themselves. A ticket that cannot be read is linked by its name alone.
func (p *Plugin) lookUp(user, name string) upgradeTicket {
	t := upgradeTicket{Key: name}
	if !jiraKeyRe.MatchString(name) {
		return t
	}
	ctx, stop := context.WithTimeout(context.Background(), 6*time.Second)
	defer stop()
	var raw rawIssue
	if err := p.jira(ctx, user, "GET", "/issue/"+name+"?fields=summary,status", nil, &raw); err == nil && raw.Key == name {
		t.Title, t.Status, t.Category = raw.Fields.Summary, raw.Fields.Status.Name, raw.Fields.Status.category()
	}
	return t
}

func (p *Plugin) ticketSeen(u *upgradeDoc, now upgradeTicket) {
	if now.Status == "" || u.Ticket == now {
		return
	}
	if _, err := p.update(u.ID, "", func(d *upgradeDoc, _ *teamDoc) error {
		if d.Ticket.Key == now.Key { // nobody linked another one meanwhile
			d.Ticket = now
		}
		return nil
	}); err != nil {
		p.API.LogWarn("ticket not recorded", "upgrade", u.ID, "err", err.Error())
	}
}

// readTickets looks at the tickets of open upgrades, each with the account of whoever linked it.
func (p *Plugin) readTickets() {
	if p.config().jiraBase() == "" {
		return
	}
	seen := map[string]upgradeTicket{}
	p.eachTeam(func(_ string, t *teamDoc) {
		for _, o := range t.Open {
			u, err := p.upgrade(o.ID)
			if err != nil || !jiraKeyRe.MatchString(u.Ticket.Key) {
				continue
			}
			k := u.TicketBy + " " + u.Ticket.Key
			if _, ok := seen[k]; !ok {
				seen[k] = p.lookUp(u.TicketBy, u.Ticket.Key)
			}
			p.ticketSeen(u, seen[k])
		}
	})
}
