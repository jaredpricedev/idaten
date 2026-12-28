package work

// Jira's JSON and the shapes of web/src/api/types.ts, and the translation between them.

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"muster/internal/core"
)

type JiraIssue struct {
	Key             string    `json:"key"`
	URL             string    `json:"url"`
	Project         string    `json:"project"`
	Summary         string    `json:"summary"`
	Description     string    `json:"description"`
	Status          string    `json:"status"`
	StatusCategory  string    `json:"statusCategory"`
	Type            string    `json:"type"`
	TypeIcon        string    `json:"typeIcon"` // bug, story, task, epic, subtask or other
	Priority        string    `json:"priority"`
	Assignee        string    `json:"assignee"`
	AssigneeDisplay string    `json:"assigneeDisplay"`
	ReporterDisplay string    `json:"reporterDisplay"`
	Labels          []string  `json:"labels"`
	EpicKey         string    `json:"epicKey"`
	EpicName        string    `json:"epicName"`
	FixVersions     []string  `json:"fixVersions"`
	DueDate         *string   `json:"dueDate"`
	Updated         time.Time `json:"updated"`
	Stale           bool      `json:"stale"`
}

type jiraComment struct {
	ID      string    `json:"id"`
	Author  string    `json:"author"`
	Body    string    `json:"body"`
	Created time.Time `json:"created"`
}
type jiraTransition struct {
	ID             string      `json:"id"`
	Name           string      `json:"name"`
	To             string      `json:"to"`
	ToCategory     string      `json:"toCategory"`
	RequiredFields []JiraField `json:"requiredFields"`
}
type JiraField struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	Required bool         `json:"required"`
	Type     string       `json:"type"`
	Options  []jiraOption `json:"options"`
}
type jiraOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type jiraRef struct {
	Type    string `json:"type,omitempty"`
	Key     string `json:"key"`
	Summary string `json:"summary"`
	Status  string `json:"status"`
}
type jiraMessageRef struct {
	MessageID core.ID `json:"messageId"`
	ChannelID core.ID `json:"channelId"`
	Relation  string  `json:"relation"`
}
type JiraIssueDetail struct {
	JiraIssue
	Comments    []jiraComment    `json:"comments"`
	Transitions []jiraTransition `json:"transitions"`
	Links       []jiraRef        `json:"links"`
	Subtasks    []jiraRef        `json:"subtasks"`
	Messages    []jiraMessageRef `json:"messages"`
}

var jiraKeyRe = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,30}-[1-9][0-9]{0,9}$`)

// jiraTime reads Jira's "2026-03-01T10:11:12.000+0000".
type jiraTime struct{ time.Time }

func (t *jiraTime) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	for _, f := range []string{"2006-01-02T15:04:05.999-0700", time.RFC3339Nano} {
		if v, err := time.Parse(f, s); err == nil {
			t.Time = v.UTC()
			return nil
		}
	}
	return nil
}

type jiraUser struct {
	Name        string `json:"name"`
	AccountID   string `json:"accountId"`
	DisplayName string `json:"displayName"`
}

// id is what Jira wants back to name this person: the username on Data Center, the account id on Cloud.
func (u *jiraUser) id() string {
	if u == nil {
		return ""
	}
	if u.AccountID != "" {
		return u.AccountID
	}
	return u.Name
}
func (u *jiraUser) display() string {
	if u == nil {
		return ""
	}
	return u.DisplayName
}

type jiraNamed struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Value   string `json:"value"`
	IconURL string `json:"iconUrl"`
	Subtask bool   `json:"subtask"`
}
type jiraStatusJSON struct {
	Name     string `json:"name"`
	Category struct {
		Key string `json:"key"`
	} `json:"statusCategory"`
}

func (s jiraStatusJSON) category() string {
	switch s.Category.Key {
	case "done":
		return "done"
	case "indeterminate":
		return "in_progress"
	}
	return "todo"
}

type jiraRawComment struct {
	ID         string          `json:"id"`
	Author     *jiraUser       `json:"author"`
	Body       string          `json:"body"`
	Created    jiraTime        `json:"created"`
	Visibility json.RawMessage `json:"visibility"` // set when only a role or group may read it
}

func (c jiraRawComment) view() jiraComment {
	return jiraComment{ID: c.ID, Author: c.Author.display(), Body: c.Body, Created: c.Created.Time}
}

type jiraShort struct {
	Key    string `json:"key"`
	Fields struct {
		Summary   string         `json:"summary"`
		Status    jiraStatusJSON `json:"status"`
		IssueType jiraNamed      `json:"issuetype"`
	} `json:"fields"`
}

type jiraHistory struct {
	ID      string    `json:"id"`
	Author  *jiraUser `json:"author"`
	Created jiraTime  `json:"created"`
	Items   []struct {
		Field      string `json:"field"`
		FromString string `json:"fromString"`
		ToString   string `json:"toString"`
	} `json:"items"`
}

type jiraRaw struct {
	Key       string                     `json:"key"`
	Fields    map[string]json.RawMessage `json:"fields"`
	Changelog struct {
		Histories []jiraHistory `json:"histories"`
	} `json:"changelog"`
}

func (r *jiraRaw) get(name string, into any) {
	if v, ok := r.Fields[name]; ok {
		_ = json.Unmarshal(v, into)
	}
}

// complete reports whether the payload carries enough to replace a cached issue. Comment webhooks do not.
func (r *jiraRaw) complete() bool {
	for _, f := range []string{"summary", "description", "status", "issuetype", "labels", "updated"} {
		if _, ok := r.Fields[f]; !ok {
			return false
		}
	}
	return true
}

func jiraTypeIcon(name string, sub bool) string {
	n := strings.ToLower(name)
	switch {
	case sub || strings.Contains(n, "sub-task") || strings.Contains(n, "subtask"):
		return "subtask"
	case strings.Contains(n, "bug") || strings.Contains(n, "incident"):
		return "bug"
	case strings.Contains(n, "story"):
		return "story"
	case strings.Contains(n, "epic"):
		return "epic"
	case strings.Contains(n, "task"):
		return "task"
	}
	return "other"
}

// issue converts raw. epicField is Data Center's "Epic Link" custom field id; Cloud uses parent.
func (r *jiraRaw) issue(base, epicField string) JiraIssue {
	i := JiraIssue{Key: r.Key, URL: base + "/browse/" + r.Key, Labels: []string{}, FixVersions: []string{}}
	i.Project, _, _ = strings.Cut(r.Key, "-")
	r.get("summary", &i.Summary)
	r.get("description", &i.Description)
	var st jiraStatusJSON
	r.get("status", &st)
	i.Status, i.StatusCategory = st.Name, st.category()
	var ty, pr jiraNamed
	r.get("issuetype", &ty)
	r.get("priority", &pr)
	i.Type, i.TypeIcon, i.Priority = ty.Name, jiraTypeIcon(ty.Name, ty.Subtask), pr.Name
	var as, rep *jiraUser
	r.get("assignee", &as)
	r.get("reporter", &rep)
	i.Assignee, i.AssigneeDisplay, i.ReporterDisplay = as.id(), as.display(), rep.display()
	r.get("labels", &i.Labels)
	var fv []jiraNamed
	r.get("fixVersions", &fv)
	for _, v := range fv {
		i.FixVersions = append(i.FixVersions, v.Name)
	}
	r.get("duedate", &i.DueDate)
	var up jiraTime
	r.get("updated", &up)
	i.Updated = up.Time
	if epicField != "" {
		r.get(epicField, &i.EpicKey)
	}
	if i.EpicKey == "" {
		var p *jiraShort
		r.get("parent", &p)
		if p != nil && strings.EqualFold(p.Fields.IssueType.Name, "epic") {
			i.EpicKey, i.EpicName = p.Key, p.Fields.Summary
		}
	}
	if i.Labels == nil {
		i.Labels = []string{}
	}
	return i
}

// ───────── fields on create and transition screens

type jiraFieldMeta struct {
	FieldID         string `json:"fieldId"`
	Name            string `json:"name"`
	Required        bool   `json:"required"`
	HasDefaultValue bool   `json:"hasDefaultValue"`
	Schema          struct {
		Type   string `json:"type"`
		Items  string `json:"items"`
		System string `json:"system"`
		Custom string `json:"custom"`
	} `json:"schema"`
	AllowedValues []jiraNamed `json:"allowedValues"`
}

func (m jiraFieldMeta) field(id string) JiraField {
	f := JiraField{ID: id, Name: m.Name, Required: m.Required && !m.HasDefaultValue, Type: "unsupported", Options: []jiraOption{}}
	for _, v := range m.AllowedValues {
		n := v.Name
		if n == "" {
			n = v.Value
		}
		f.Options = append(f.Options, jiraOption{v.ID, n})
	}
	s := m.Schema
	switch {
	case s.Type == "array" && s.Items == "string":
		f.Type = "labels"
	case s.Type == "array" && len(f.Options) > 0:
		f.Type = "multiselect"
	case s.Type == "user":
		f.Type = "user"
	case len(f.Options) > 0 && !strings.HasPrefix(s.Type, "option-with"):
		f.Type = "select"
	case s.Type == "number":
		f.Type = "number"
	case s.Type == "date":
		f.Type = "date"
	case s.Type == "string" && (s.System == "description" || s.System == "environment" || strings.HasSuffix(s.Custom, ":textarea")):
		f.Type = "multiline"
	case s.Type == "string":
		f.Type = "text"
	}
	return f
}

// jiraFieldValues turns what the interface sent into what Jira expects, and names every missing or bad field at once.
func jiraFieldValues(meta []JiraField, in map[string]any, cloud bool) (map[string]any, error) {
	out, bad := map[string]any{}, map[string]string{}
	user := func(s string) any {
		if cloud {
			return map[string]any{"accountId": s}
		}
		return map[string]any{"name": s}
	}
	for id := range in {
		if !slices.ContainsFunc(meta, func(f JiraField) bool { return f.ID == id }) {
			bad[id] = "Jira does not accept the field " + id + " here."
		}
	}
	for _, f := range meta {
		v, ok := in[f.ID]
		var list []string
		var s string
		switch x := v.(type) {
		case string:
			s = strings.TrimSpace(x)
		case float64:
			s = strconv.FormatFloat(x, 'f', -1, 64)
		case []any:
			for _, e := range x {
				if t, _ := e.(string); strings.TrimSpace(t) != "" {
					list = append(list, strings.TrimSpace(t))
				}
			}
		}
		if (f.Type == "labels" || f.Type == "multiselect") && s != "" {
			list = strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
		}
		if !ok || (s == "" && len(list) == 0) {
			if f.Required {
				bad[f.ID] = f.Name + " is required."
			}
			continue
		}
		known := func(id string) bool {
			return slices.ContainsFunc(f.Options, func(o jiraOption) bool { return o.ID == id })
		}
		switch f.Type {
		case "text", "multiline":
			out[f.ID] = s
		case "date":
			if _, err := time.Parse(time.DateOnly, s); err != nil {
				bad[f.ID] = f.Name + " must be a date such as 2026-03-31."
			}
			out[f.ID] = s
		case "number":
			n, err := strconv.ParseFloat(s, 64)
			if err != nil {
				bad[f.ID] = f.Name + " must be a number."
			}
			out[f.ID] = n
		case "select":
			if !known(s) {
				bad[f.ID] = "Choose a value for " + f.Name + " from the list."
			}
			out[f.ID] = map[string]any{"id": s}
		case "multiselect":
			var a []any
			for _, e := range list {
				if !known(e) {
					bad[f.ID] = "Choose values for " + f.Name + " from the list."
				}
				a = append(a, map[string]any{"id": e})
			}
			out[f.ID] = a
		case "labels":
			out[f.ID] = list
		case "user":
			out[f.ID] = user(s)
		default:
			bad[f.ID] = f.Name + " is a kind of field Muster cannot fill in. Do this step in Jira."
		}
	}
	if len(bad) > 0 {
		msgs := make([]string, 0, len(bad))
		for _, m := range bad {
			msgs = append(msgs, m)
		}
		slices.Sort(msgs)
		return nil, &core.Error{Status: 422, Code: "invalid", Msg: strings.Join(msgs, " "), Fields: bad}
	}
	return out, nil
}
