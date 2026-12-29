package integrations

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const maxText = 16000

type attachment struct {
	Fallback   string  `json:"fallback,omitempty"`
	Color      string  `json:"color,omitempty"`
	Pretext    string  `json:"pretext,omitempty"`
	AuthorName string  `json:"author_name,omitempty"`
	AuthorLink string  `json:"author_link,omitempty"`
	Title      string  `json:"title,omitempty"`
	TitleLink  string  `json:"title_link,omitempty"`
	Text       string  `json:"text,omitempty"`
	Fields     []field `json:"fields,omitempty"`
	ImageURL   string  `json:"image_url,omitempty"`
	Footer     string  `json:"footer,omitempty"`
}
type field struct {
	Title string `json:"title"`
	Value string `json:"value"`
	Short bool   `json:"short,omitempty"`
}

// incoming is a webhook payload after it has been normalised.
type incoming struct {
	Text, Channel, Username, IconURL string
	Attachments                      []attachment
	Priority                         string
	RequestedAck, Persistent         bool
	// Set for alerts and Flux events: a later payload with the same Key edits the message.
	Key      string
	Resolved bool
	Firing   bool // something is wrong now and somebody can take it on; a Flux object merely progressing is not
}

var errPayload = errors.New("The payload has no text or attachments. Send Mattermost or Slack JSON, or a payload= form field.")

// parsePayload accepts JSON or a form with a payload= field.
func parsePayload(contentType string, body []byte) (*incoming, error) {
	t := strings.TrimSpace(string(body))
	if !strings.HasPrefix(t, "{") {
		if form, err := url.ParseQuery(t); err == nil {
			if p := form.Get("payload"); p != "" {
				t = strings.TrimSpace(p)
			} else if form.Get("text") != "" {
				return &incoming{Text: slackText(form.Get("text")), Channel: form.Get("channel"), Username: form.Get("username"), IconURL: form.Get("icon_url")}, nil
			}
		}
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(t), &m); err != nil {
		return nil, fmt.Errorf("The payload is not valid JSON: %v", err)
	}
	var in *incoming
	switch {
	case isAlerts(m):
		in = parseAlerts([]byte(t))
	case m["involvedObject"] != nil:
		in = parseFlux([]byte(t))
	default:
		in = parseSlack(m)
	}
	if in == nil || (strings.TrimSpace(in.Text) == "" && len(in.Attachments) == 0) {
		return nil, errPayload
	}
	return in, nil
}

// str turns any JSON scalar into text; tools disagree about whether field values are strings.
func str(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	}
	return ""
}
func list(v any) []map[string]any {
	a, _ := v.([]any)
	var out []map[string]any
	for _, e := range a {
		if m, ok := e.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

var slackLink = regexp.MustCompile(`<((?:https?|mailto):[^<>|\s]+)(?:\|([^<>]*))?>`)
var slackSpecial = regexp.MustCompile(`<!(channel|here|everyone)(?:\|[^>]*)?>`)

// slackText converts Slack link and mention syntax to Markdown.
func slackText(s string) string {
	s = slackSpecial.ReplaceAllStringFunc(s, func(m string) string {
		if strings.HasPrefix(m, "<!here") {
			return "@here"
		}
		return "@channel"
	})
	return slackLink.ReplaceAllStringFunc(s, func(m string) string {
		p := slackLink.FindStringSubmatch(m)
		if p[2] == "" {
			return p[1]
		}
		return "[" + p[2] + "](" + p[1] + ")"
	})
}

var colors = map[string]string{"good": "#2e7d32", "warning": "#ed6c02", "danger": "#d32f2f"}

var hexColor = regexp.MustCompile(`^#[0-9a-fA-F]{3,8}$`)

func webURL(s string) string {
	if strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://") {
		return s
	}
	return ""
}

func parseSlack(m map[string]any) *incoming {
	in := &incoming{Text: slackText(str(m["text"])), Channel: str(m["channel"]), Username: str(m["username"]), IconURL: webURL(str(m["icon_url"]))}
	for _, a := range list(m["attachments"]) {
		at := attachment{Fallback: slackText(str(a["fallback"])), Color: str(a["color"]), Pretext: slackText(str(a["pretext"])),
			AuthorName: str(a["author_name"]), AuthorLink: webURL(str(a["author_link"])), Title: slackText(str(a["title"])), TitleLink: webURL(str(a["title_link"])),
			Text: slackText(str(a["text"])), ImageURL: webURL(str(a["image_url"])), Footer: str(a["footer"])}
		if c, ok := colors[at.Color]; ok {
			at.Color = c
		} else if !hexColor.MatchString(at.Color) {
			at.Color = ""
		}
		for _, f := range list(a["fields"]) {
			short, _ := strconv.ParseBool(str(f["short"]))
			at.Fields = append(at.Fields, field{slackText(str(f["title"])), slackText(str(f["value"])), short})
		}
		if t := blockText(a["blocks"]); t != "" && at.Text == "" {
			at.Text = t
		}
		in.Attachments = append(in.Attachments, at)
	}
	if in.Text == "" {
		in.Text = blockText(m["blocks"])
	}
	switch p := m["priority"].(type) {
	case string:
		in.Priority = p
	case map[string]any:
		in.Priority = str(p["priority"])
		in.RequestedAck, _ = p["requested_ack"].(bool)
		in.Persistent, _ = p["persistent_notifications"].(bool)
	}
	if in.Priority != "urgent" && in.Priority != "important" {
		in.Priority = ""
	}
	in.Persistent = in.Persistent && in.Priority == "urgent"
	return in
}

// blockText reads the text out of Slack Block Kit sections, headers and context lines.
func blockText(v any) string {
	var out []string
	text := func(o any) string {
		t, _ := o.(map[string]any)
		return slackText(str(t["text"]))
	}
	for _, b := range list(v) {
		switch str(b["type"]) {
		case "header":
			out = append(out, "**"+text(b["text"])+"**")
		case "section":
			out = append(out, text(b["text"]))
			for _, f := range list(b["fields"]) {
				out = append(out, text(f))
			}
		case "context":
			for _, e := range list(b["elements"]) {
				out = append(out, text(e))
			}
		}
	}
	return strings.TrimSpace(strings.Join(slices.DeleteFunc(out, func(s string) bool { return s == "" }), "\n"))
}

// ───────── Alertmanager v4 and Grafana alerting

func isAlerts(m map[string]any) bool {
	_, ok := m["alerts"].([]any)
	return ok && str(m["groupKey"]) != ""
}

type alertGroup struct {
	GroupKey        string            `json:"groupKey"`
	Status          string            `json:"status"`
	Receiver        string            `json:"receiver"`
	OrgID           *int              `json:"orgId"` // only Grafana sends this
	GroupLabels     map[string]string `json:"groupLabels"`
	CommonLabels    map[string]string `json:"commonLabels"`
	ExternalURL     string            `json:"externalURL"`
	TruncatedAlerts int               `json:"truncatedAlerts"`
	Alerts          []struct {
		Status       string            `json:"status"`
		Labels       map[string]string `json:"labels"`
		Annotations  map[string]string `json:"annotations"`
		GeneratorURL string            `json:"generatorURL"`
		DashboardURL string            `json:"dashboardURL"`
		PanelURL     string            `json:"panelURL"`
		SilenceURL   string            `json:"silenceURL"`
		ValueString  string            `json:"valueString"`
	} `json:"alerts"`
}

func parseAlerts(body []byte) *incoming {
	var g alertGroup
	if json.Unmarshal(body, &g) != nil {
		return nil
	}
	source, prefix := "Alertmanager", "am:"
	if g.OrgID != nil {
		source, prefix = "Grafana", "grafana:"
	}
	firing := 0
	for _, a := range g.Alerts {
		if a.Status != "resolved" {
			firing++
		}
	}
	resolved := g.Status == "resolved"
	name := g.CommonLabels["alertname"]
	if name == "" {
		name = g.GroupLabels["alertname"]
	}
	if name == "" {
		name = fmt.Sprintf("%d alerts", len(g.Alerts))
	}
	head := "Firing: " + name
	if firing > 1 {
		head = fmt.Sprintf("%d firing: %s", firing, name)
	}
	color := "#d32f2f"
	switch {
	case resolved:
		head, color = "Resolved: "+name, "#2e7d32"
	case g.CommonLabels["severity"] == "warning":
		color = "#ed6c02"
	case g.CommonLabels["severity"] == "info" || g.CommonLabels["severity"] == "none":
		color = "#1976d2"
	}
	at := attachment{Color: color, Title: head, TitleLink: webURL(g.ExternalURL), Fallback: head}
	var lines []string
	for i, a := range g.Alerts {
		if i == 20 {
			lines = append(lines, fmt.Sprintf("…and %d more", len(g.Alerts)-20))
			break
		}
		summary := a.Annotations["summary"]
		if summary == "" {
			summary = a.Labels["alertname"]
		}
		mark := "" // the title and colour give the state of the group; only a mixed group needs it on each alert
		if a.Status == "resolved" && !resolved {
			mark = "Resolved: "
		}
		var where []string
		for _, k := range slices.Sorted(maps.Keys(a.Labels)) {
			if _, common := g.CommonLabels[k]; !common || (k == "instance" || k == "pod") && len(g.Alerts) > 1 {
				if k != "alertname" && len(where) < 6 {
					where = append(where, k+" "+a.Labels[k])
				}
			}
		}
		line := mark + "**" + summary + "**"
		if summary == name && mark == "" { // the title says it already
			line = ""
		}
		if len(where) > 0 {
			line = strings.TrimSpace(line + " " + strings.Join(where, ", "))
		}
		if d := a.Annotations["description"]; d != "" {
			line = strings.TrimSpace(line + "\n" + clip(d, 500))
		}
		if a.ValueString != "" {
			line += "\n`" + clip(strings.ReplaceAll(a.ValueString, "`", "'"), 200) + "`"
		}
		var links []string
		for _, l := range [][2]string{{"Source", a.GeneratorURL}, {"Dashboard", a.DashboardURL}, {"Panel", a.PanelURL}, {"Silence", a.SilenceURL}, {"Runbook", a.Annotations["runbook_url"]}} {
			if webURL(l[1]) != "" {
				links = append(links, "["+l[0]+"]("+l[1]+")")
			}
		}
		if len(links) > 0 {
			line += "\n" + strings.Join(links, ", ")
		}
		lines = append(lines, line)
	}
	if g.TruncatedAlerts > 0 {
		lines = append(lines, fmt.Sprintf("%d alerts were left out by the sender.", g.TruncatedAlerts))
	}
	at.Text = clip(strings.Join(lines, "\n\n"), maxText)
	for _, k := range []string{"severity", "cluster", "namespace", "pod", "instance", "job", "service"} {
		if v := g.CommonLabels[k]; v != "" && len(at.Fields) < 6 && (len(g.Alerts) == 1 || k != "pod" && k != "instance") {
			at.Fields = append(at.Fields, field{strings.ToUpper(k[:1]) + k[1:], v, true})
		}
	}
	return &incoming{Username: source, Attachments: []attachment{at}, Key: prefix + g.GroupKey, Resolved: resolved, Firing: !resolved}
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

// ───────── Flux notification-controller (generic provider)

func parseFlux(body []byte) *incoming {
	var e struct {
		InvolvedObject struct{ Kind, Namespace, Name string } `json:"involvedObject"`
		Severity       string                                 `json:"severity"`
		Message        string                                 `json:"message"`
		Reason         string                                 `json:"reason"`
		Metadata       map[string]string                      `json:"metadata"`
		Controller     string                                 `json:"reportingController"`
	}
	if json.Unmarshal(body, &e) != nil || e.InvolvedObject.Name == "" {
		return nil
	}
	o := e.InvolvedObject
	obj := o.Kind + " " + o.Namespace + "/" + o.Name
	title, color := obj+": "+e.Reason, "#2e7d32"
	failing := e.Severity == "error"
	if failing {
		color = "#d32f2f"
	}
	at := attachment{Color: color, Title: title, Fallback: title, Text: clip(e.Message, maxText), Footer: "Flux"}
	if e.Controller != "" {
		at.Footer = e.Controller
	}
	for _, k := range slices.Sorted(maps.Keys(e.Metadata)) {
		short := k[strings.LastIndex(k, "/")+1:]
		if e.Metadata[k] != "" && len(at.Fields) < 6 {
			at.Fields = append(at.Fields, field{short, e.Metadata[k], true})
		}
	}
	// "Progressing" is an intermediate state and must not mark a failure as recovered.
	return &incoming{Username: "Flux", Attachments: []attachment{at}, Key: "flux:" + obj, Resolved: !failing && !strings.HasPrefix(e.Reason, "Progressing"), Firing: failing}
}

// ───────── long text

// split cuts text into parts of at most limit characters, at line boundaries where possible. A code block that
// is cut is closed in one part and reopened in the next.
func split(text string, limit int) []string {
	if utf8.RuneCountInString(text) <= limit {
		return []string{text}
	}
	room := limit - 8 // for the closing and reopening fences
	var parts []string
	var cur strings.Builder
	n, fence := 0, ""
	flush := func() {
		s := strings.TrimRight(cur.String(), "\n")
		cur.Reset()
		n = 0
		if fence != "" {
			s += "\n```"
		}
		if strings.TrimSpace(s) != "" {
			parts = append(parts, s)
		}
		if fence != "" {
			cur.WriteString("```\n")
			n = 4
		}
	}
	for _, line := range strings.SplitAfter(text, "\n") {
		l := utf8.RuneCountInString(line)
		if n+l > room && n > 4 {
			flush()
		}
		for l > room-n { // one line longer than a message
			r := []rune(line)
			cur.WriteString(string(r[:room-n]))
			line, l = string(r[room-n:]), l-(room-n)
			flush()
		}
		cur.WriteString(line)
		n += l
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			if fence == "" {
				fence = "```"
			} else {
				fence = ""
			}
		}
	}
	fence = ""
	flush()
	return parts
}
