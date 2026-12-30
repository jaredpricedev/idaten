package work

// Changes to Jira. Every one is made with the person's own token, so Jira's permissions and history stay right.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"idaten/internal/core"

	"github.com/jackc/pgx/v5"
)

func itoa(n int) string { return strconv.Itoa(n) }

func (s *jiraSvc) permalink(message core.ID) string {
	return strings.TrimRight(s.app.Cfg.PublicURL.String(), "/") + "/m/" + message.String()
}

// marker ends every comment Idaten copies from a message. The webhook uses it to tell an echo from a new comment.
func (s *jiraSvc) marker() string {
	return "via Idaten " + strings.TrimRight(s.app.Cfg.PublicURL.String(), "/") + "/m/"
}

var jiraNoQuote = strings.NewReplacer("{quote}", "(quote)")

// threadText renders a message, or its whole thread, as Jira wiki text with authors and a permalink.
func (s *jiraSvc) threadText(ctx context.Context, m *core.Message, whole bool) (string, error) {
	id := m.ID
	if whole && !m.RootID.IsZero() {
		id = m.RootID
	}
	rows, err := s.app.DB.Query(ctx, `SELECT COALESCE(NULLIF(x.props->>'overrideName',''),NULLIF(u.display_name,''),u.username),
		to_char(x.created_at AT TIME ZONE 'UTC','YYYY-MM-DD HH24:MI "UTC"'), x.body FROM messages x JOIN users u ON u.id=x.user_id
		WHERE (x.id=$1 OR ($2 AND x.root_id=$1)) AND x.deleted_at IS NULL AND x.burn_seconds IS NULL AND x.kind IN ('user','bot') ORDER BY x.seq LIMIT 500`, id, whole)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	var name, at, body string
	cut := false
	_, err = pgx.ForEachRow(rows, []any{&name, &at, &body}, func() error {
		if b.Len()+len(body) > 28000 { // Jira's text fields stop at 32,767 characters
			cut = true
			return nil
		}
		b.WriteString("*" + name + "* (" + at + "):\n{quote}\n" + jiraNoQuote.Replace(body) + "\n{quote}\n")
		return nil
	})
	if err != nil {
		return "", err
	}
	if cut {
		b.WriteString("(Some messages were too long to copy. Open the link below to read them all.)\n")
	}
	var marking string
	if err := s.app.DB.QueryRow(ctx, `SELECT classification FROM channels WHERE id=$1`, m.ChannelID).Scan(&marking); err != nil {
		return "", err
	}
	if marking != "" {
		return "Classification: " + strings.ToUpper(marking) + "\n\n" + b.String() + "\n" + s.marker() + id.String(), nil
	}
	return b.String() + "\n" + s.marker() + id.String(), nil
}

// attachKeys adds key to the message's live cards.
func (s *jiraSvc) attachKeys(ctx context.Context, m *core.Message, key string) error {
	var p struct {
		Keys []string `json:"jiraKeys"`
	}
	_ = json.Unmarshal(m.Props, &p)
	if slices.Contains(p.Keys, key) {
		return nil
	}
	return s.app.Messages.UpdateProps(ctx, m.ID, map[string]any{"jiraKeys": append(p.Keys, key)})
}

func (s *jiraSvc) addLink(ctx context.Context, key string, message, channel core.ID, relation string, sync bool) error {
	_, err := s.app.DB.Exec(ctx, `INSERT INTO jira_links(issue_key,message_id,channel_id,relation,sync_comments) VALUES($1,$2,$3,$4,$5)
		ON CONFLICT(issue_key,message_id) DO UPDATE SET relation=CASE WHEN EXCLUDED.relation='created' THEN 'created' ELSE jira_links.relation END,
		sync_comments=jira_links.sync_comments OR EXCLUDED.sync_comments`, key, message, channel, relation, sync)
	return err
}

type jiraNewIssue struct {
	Project     string         `json:"project"`
	Type        string         `json:"type"`
	Summary     string         `json:"summary"`
	Description string         `json:"description"`
	Fields      map[string]any `json:"fields"`
	MessageID   core.ID        `json:"messageId"`
	LinkThread  bool           `json:"linkThread"`
}

// createIssue validates against the create screen and creates the issue as a. It returns the new key.
func (s *jiraSvc) createIssue(ctx context.Context, a *jiraActor, in jiraNewIssue) (string, error) {
	project, err := jiraProject(in.Project)
	if err != nil {
		return "", err
	}
	summary := strings.Join(strings.Fields(in.Summary), " ")
	if summary == "" || len([]rune(summary)) > 255 {
		return "", core.Invalid("summary", "Give the issue a summary of 255 characters or fewer.")
	}
	types, err := s.issueTypes(ctx, a, project)
	if err != nil {
		return "", jiraHuman(err)
	}
	i := slices.IndexFunc(types, func(t jiraNamed) bool { return t.ID == in.Type || strings.EqualFold(t.Name, in.Type) })
	if i < 0 {
		return "", core.Invalid("type", "Choose an issue type that project "+project+" has.")
	}
	meta, err := s.typeFields(ctx, a, project, types[i].ID)
	if err != nil {
		return "", jiraHuman(err)
	}
	fields, err := jiraFieldValues(meta, in.Fields, s.c.cloud)
	if err != nil {
		return "", err
	}
	fields["project"] = map[string]any{"key": project}
	fields["issuetype"] = map[string]any{"id": types[i].ID}
	fields["summary"] = summary
	if in.Description != "" {
		fields["description"] = core.Truncate(in.Description, 32000)
	}
	var res struct {
		Key string `json:"key"`
	}
	if err := s.do(ctx, a, "POST", "/issue", map[string]any{"fields": fields}, &res); err != nil {
		return "", jiraHuman(err)
	}
	return res.Key, nil
}

func (s *jiraSvc) create(c *core.Ctx) error {
	var in jiraNewIssue
	if err := c.Bind(&in); err != nil {
		return err
	}
	ctx := c.Context()
	a, err := s.own(ctx, c.User.ID)
	if err != nil {
		return err
	}
	var msg *core.Message
	if !in.MessageID.IsZero() {
		if msg, err = s.app.Messages.Get(ctx, c.User, in.MessageID); err != nil {
			return err
		}
		if msg.BurnSeconds != nil {
			return core.BadRequest("Messages that disappear after reading cannot be copied into Jira.")
		}
		// A thread root with replies, or a request to keep syncing, brings the whole thread.
		text, err := s.threadText(ctx, msg, in.LinkThread || msg.ReplyCount > 0)
		if err != nil {
			return err
		}
		if in.Description != "" {
			in.Description += "\n\n"
		}
		in.Description += text
	}
	key, err := s.createIssue(ctx, a, in)
	if err != nil {
		if msg != nil && jiraStatusOf(err) == 0 {
			s.app.Log.Info("jira: create from a message failed", "err", err)
		}
		return err
	}
	detail := map[string]any{"key": key}
	if msg != nil {
		detail["messageId"] = msg.ID.String()
	}
	s.app.Audit(c, "jira.issue.create", "jira_issue", key, detail, "success")
	// The issue exists now; nothing below may turn this into an error that invites a second create.
	ctx = context.WithoutCancel(ctx)
	if msg != nil {
		s.linkCreated(ctx, c.User, a, key, msg, strings.Join(strings.Fields(in.Summary), " "), in.LinkThread)
	}
	d, err := s.detail(ctx, c.User, a, key)
	if err != nil {
		s.app.Log.Warn("jira: created but could not read back", "key", key, "err", err)
		d = jiraEmptyDetail(JiraIssue{Key: key, URL: s.c.base + "/browse/" + key, Project: strings.ToUpper(in.Project), Summary: in.Summary, StatusCategory: "todo", Labels: []string{}, FixVersions: []string{}, Stale: true})
	}
	return c.OK(d)
}

func (s *jiraSvc) linkCreated(ctx context.Context, u *core.User, a *jiraActor, key string, msg *core.Message, summary string, linkThread bool) {
	logged := func(what string, err error) {
		if err != nil {
			s.app.Log.Warn("jira: "+what, "key", key, "err", err)
		}
	}
	// A link back from the issue; some accounts may not add one, which is fine.
	_ = s.do(ctx, a, "POST", "/issue/"+key+"/remotelink", map[string]any{"globalId": "idaten=" + msg.ID.String(),
		"object": map[string]any{"url": s.permalink(msg.ID), "title": "Conversation in Idaten"}}, nil)
	// Someone who can read a channel but not post in it gets the issue, and leaves no trace in the channel.
	if _, err := s.app.CanPost(ctx, u, msg.ChannelID); err != nil {
		return
	}
	root := msg.RootID
	if root.IsZero() {
		root = msg.ID
	}
	logged("link", s.addLink(ctx, key, msg.ID, msg.ChannelID, "created", linkThread && root == msg.ID))
	if linkThread && root != msg.ID {
		logged("link thread", s.addLink(ctx, key, root, msg.ChannelID, "created", true))
	}
	logged("card on message", s.attachKeys(ctx, msg, key))
	body := "Created [" + key + "](" + s.c.base + "/browse/" + key + "): " + summary
	if linkThread {
		body += "\nReplies in this thread are copied to the issue as comments."
	}
	_, err := s.app.Messages.Post(ctx, u, core.PostInput{ChannelID: msg.ChannelID, RootID: root, Kind: "jira", Body: body, Props: map[string]any{"jiraKeys": []string{key}}, Silent: true})
	logged("reply", err)
}

// CreateJiraIssue lets other parts of this package, such as playbook runs, open an issue as u.
func CreateJiraIssue(ctx context.Context, app *core.App, u *core.User, project, issueType, summary, description string) (string, error) {
	s := jiraFor(app)
	if s == nil || s.c.base == "" {
		return "", errJiraOff
	}
	a, err := s.own(ctx, u.ID)
	if err != nil {
		return "", err
	}
	key, err := s.createIssue(ctx, a, jiraNewIssue{Project: project, Type: issueType, Summary: summary, Description: description})
	if err == nil {
		app.Audit(nil, "jira.issue.create", "jira_issue", key, map[string]any{"userId": u.ID.String()}, "success")
	}
	return key, err
}

// write starts a request that changes one issue.
func (s *jiraSvc) write(c *core.Ctx, in any) (string, *jiraActor, error) {
	key, err := jiraKey(c.Param("key"))
	if err != nil {
		return "", nil, err
	}
	if err := c.Bind(in); err != nil {
		return "", nil, err
	}
	a, err := s.own(c.Context(), c.User.ID)
	return key, a, err
}

// written audits a change, tells linked channels and answers with the issue as it is now.
func (s *jiraSvc) written(c *core.Ctx, a *jiraActor, key, action string) error {
	s.app.Audit(c, action, "jira_issue", key, map[string]any{"key": key}, "success")
	ctx := context.WithoutCancel(c.Context())
	d, err := s.detail(ctx, c.User, a, key)
	if err != nil {
		have, cerr := s.cached(ctx, a.viewer, []string{key})
		if cerr != nil || have[key].issue.Key == "" {
			return c.NoContent()
		}
		d = jiraEmptyDetail(have[key].issue)
		d.Stale = true
	} else {
		s.announce(ctx, d.JiraIssue)
	}
	return c.OK(d)
}

func (s *jiraSvc) edit(c *core.Ctx) error {
	var in struct {
		Summary     *string   `json:"summary"`
		Description *string   `json:"description"`
		Assignee    *string   `json:"assignee"`
		Priority    *string   `json:"priority"`
		Labels      *[]string `json:"labels"`
		DueDate     nullable  `json:"dueDate"`
	}
	key, a, err := s.write(c, &in)
	if err != nil {
		return err
	}
	f := map[string]any{}
	if in.Summary != nil {
		v := strings.Join(strings.Fields(*in.Summary), " ")
		if v == "" || len([]rune(v)) > 255 {
			return core.Invalid("summary", "Give the issue a summary of 255 characters or fewer.")
		}
		f["summary"] = v
	}
	if in.Description != nil {
		f["description"] = *in.Description
	}
	if in.Assignee != nil {
		who, field := any(*in.Assignee), "name"
		if *in.Assignee == "" {
			who = nil
		}
		if s.c.cloud {
			field = "accountId"
		}
		f["assignee"] = map[string]any{field: who}
	}
	if in.Priority != nil {
		f["priority"] = map[string]any{"name": *in.Priority}
	}
	if in.Labels != nil {
		for _, l := range *in.Labels {
			if l == "" || strings.ContainsAny(l, " \t\n") {
				return core.Invalid("labels", "Jira labels cannot be empty or contain spaces.")
			}
		}
		f["labels"] = append([]string{}, *in.Labels...)
	}
	if in.DueDate.Set {
		var v any
		if in.DueDate.Value != "" {
			if !validDate(in.DueDate.Value) {
				return core.Invalid("dueDate", "Use a date such as 2026-03-31.")
			}
			v = in.DueDate.Value
		}
		f["duedate"] = v
	}
	if len(f) == 0 {
		return core.BadRequest("Send at least one field to change.")
	}
	if err := s.do(c.Context(), a, "PUT", "/issue/"+key, map[string]any{"fields": f}, nil); err != nil {
		return jiraHuman(err)
	}
	return s.written(c, a, key, "jira.issue.edit")
}

// runTransition validates the given fields against the transition's screen and performs it.
func (s *jiraSvc) runTransition(ctx context.Context, a *jiraActor, key string, t jiraTransitionJSON, fields map[string]any) error {
	values, err := jiraFieldValues(t.fields(), fields, s.c.cloud)
	if err != nil {
		return err
	}
	body := map[string]any{"transition": map[string]any{"id": t.ID}}
	if len(values) > 0 {
		body["fields"] = values
	}
	if err := s.do(ctx, a, "POST", "/issue/"+key+"/transitions", body, nil); err != nil {
		return jiraHuman(err)
	}
	return nil
}

func (s *jiraSvc) transition(c *core.Ctx) error {
	var in struct {
		ID      string         `json:"id"`
		Fields  map[string]any `json:"fields"`
		Comment string         `json:"comment"`
	}
	key, a, err := s.write(c, &in)
	if err != nil {
		return err
	}
	ts, err := s.transitions(c.Context(), a, key)
	if err != nil {
		return jiraHuman(err)
	}
	i := slices.IndexFunc(ts, func(t jiraTransitionJSON) bool { return t.ID == in.ID })
	if i < 0 {
		return core.Conflict("%s can no longer make that move; it may have changed in Jira. Reload the issue and try again.", key)
	}
	if err := s.runTransition(c.Context(), a, key, ts[i], in.Fields); err != nil {
		return err
	}
	if strings.TrimSpace(in.Comment) != "" {
		if err := s.addComment(c.Context(), a, key, in.Comment); err != nil {
			s.app.Audit(c, "jira.issue.transition", "jira_issue", key, map[string]any{"key": key}, "success")
			var e *core.Error
			if errors.As(jiraHuman(err), &e) {
				return core.Conflict("%s moved to %s, but the comment was not added: %s", key, ts[i].To.Name, e.Msg)
			}
			return err
		}
	}
	return s.written(c, a, key, "jira.issue.transition")
}

func (s *jiraSvc) addComment(ctx context.Context, a *jiraActor, key, body string) error {
	return s.do(ctx, a, "POST", "/issue/"+key+"/comment", map[string]any{"body": core.Truncate(body, 32000)}, nil)
}

func (s *jiraSvc) comment(c *core.Ctx) error {
	var in struct {
		Body string `json:"body"`
	}
	key, a, err := s.write(c, &in)
	if err != nil {
		return err
	}
	if strings.TrimSpace(in.Body) == "" {
		return core.Invalid("body", "Write a comment first.")
	}
	if err := s.addComment(c.Context(), a, key, in.Body); err != nil {
		return jiraHuman(err)
	}
	return s.written(c, a, key, "jira.issue.comment")
}

func (s *jiraSvc) attachThread(c *core.Ctx) error {
	var in struct {
		MessageID core.ID `json:"messageId"`
	}
	key, a, err := s.write(c, &in)
	if err != nil {
		return err
	}
	ctx := c.Context()
	msg, err := s.app.Messages.Get(ctx, c.User, in.MessageID)
	if err != nil {
		return err
	}
	if msg.BurnSeconds != nil {
		return core.BadRequest("Messages that disappear after reading cannot be copied into Jira.")
	}
	text, err := s.threadText(ctx, msg, true)
	if err != nil {
		return err
	}
	if err := s.addComment(ctx, a, key, text); err != nil {
		return jiraHuman(err)
	}
	if _, err := s.app.CanPost(ctx, c.User, msg.ChannelID); err == nil {
		if err := s.addLink(context.WithoutCancel(ctx), key, msg.ID, msg.ChannelID, "mention", false); err == nil {
			err = s.attachKeys(context.WithoutCancel(ctx), msg, key)
			if err != nil {
				s.app.Log.Warn("jira: card on message", "key", key, "err", err)
			}
		}
	}
	return s.written(c, a, key, "jira.issue.attach_thread")
}
