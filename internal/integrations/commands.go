package integrations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"idaten/internal/core"

	"github.com/jackc/pgx/v5"
)

type command struct {
	ID          core.ID `json:"id"` // zero (null) for built-ins
	TeamID      core.ID `json:"teamId"`
	Trigger     string  `json:"trigger"`
	Description string  `json:"description"`
	Hint        string  `json:"hint"`
	URL         string  `json:"url,omitempty"`
	Secret      string  `json:"secret,omitempty"`
}

type result struct {
	Ephemeral string        `json:"ephemeral,omitempty"`
	Message   *core.Message `json:"message,omitempty"`
	Open      string        `json:"open,omitempty"`
}

type invocation struct {
	c     *core.Ctx
	x     *core.ChannelAccess
	root  core.ID
	name  string
	args  string
	reply result
}

type builtin struct {
	trigger, hint, description string
	run                        func(*service, *invocation) error
}

var builtins []builtin

func init() {
	builtins = []builtin{
		{"help", "", "List the commands you can use here", (*service).cmdHelp},
		{"away", "", "Show yourself as away", (*service).cmdPresence},
		{"online", "", "Clear away or do not disturb", (*service).cmdPresence},
		{"offline", "", "Show yourself as offline", (*service).cmdPresence},
		{"dnd", "[for 2 hours | until 5pm]", "Stop notifications for a while", (*service).cmdPresence},
		{"status", "[:emoji:] [text] | clear", "Change or remove your status", (*service).cmdStatus},
		{"me", "[action]", "Post an action in italics", (*service).cmdMe},
		{"shrug", "[text]", "Add ¯\\_(ツ)_/¯ to a message", (*service).cmdShrug},
		{"topic", "[text]", "Set the channel header", (*service).cmdTopic},
		{"invite", "@name …", "Add people to this channel", (*service).cmdInvite},
		{"leave", "", "Leave this channel", (*service).cmdLeave},
		{"mute", "", "Mute or unmute this channel", (*service).cmdMute},
		{"remind", "[what] [in 20 minutes | tomorrow at 9am | friday 14:00]", "Get a reminder", (*service).cmdRemind},
		{"msg", "@name [message]", "Write to one person", (*service).cmdMsg},
		{"call", "", "Start or join a call here", (*service).cmdOpen},
		{"page", "@name [message]", "Urgent message that repeats until acknowledged", (*service).cmdPage},
		{"jira", "create SUMMARY | view KEY | assign KEY @name | transition KEY status", "Work with Jira issues", (*service).cmdJira},
		{"run", "", "Start a playbook run", (*service).cmdOpen},
		{"poll", "\"question\" \"first\" \"second\" …", "Ask the channel; people vote with reactions", (*service).cmdPoll},
	}
}

func (s *service) commandRoutes() {
	a := s.app
	a.Handle("GET /api/v1/teams/{id}/commands", s.listCommands)
	a.Handle("POST /api/v1/teams/{id}/commands", s.createCommand)
	a.Handle("DELETE /api/v1/commands/{id}", s.deleteCommand)
	a.Handle("POST /api/v1/channels/{id}/commands", s.runCommand, core.Rate(60))
}

func (s *service) listCommands(c *core.Ctx) error {
	ctx := c.Context()
	team, err := c.ParamID("id")
	if err != nil {
		return err
	}
	if err := s.teamMember(ctx, c.User, team); err != nil {
		return err
	}
	items := []command{}
	for _, b := range builtins {
		items = append(items, command{Trigger: b.trigger, Hint: b.hint, Description: b.description})
	}
	manage := s.manages(ctx, c.User, team)
	rows, err := s.app.DB.Query(ctx, `SELECT id,team_id,trigger,description,hint,url FROM slash_commands WHERE team_id=$1 ORDER BY trigger`, team)
	if err != nil {
		return err
	}
	var x command
	if _, err := pgx.ForEachRow(rows, []any{&x.ID, &x.TeamID, &x.Trigger, &x.Description, &x.Hint, &x.URL}, func() error {
		y := x
		if !manage {
			y.URL = "" // may carry a token
		}
		items = append(items, y)
		return nil
	}); err != nil {
		return err
	}
	return c.OK(map[string]any{"items": items, "nextCursor": ""})
}

var triggerRE = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

func (s *service) createCommand(c *core.Ctx) error {
	ctx := c.Context()
	team, err := c.ParamID("id")
	if err != nil {
		return err
	}
	if err := s.teamMember(ctx, c.User, team); err != nil {
		return err
	}
	if !s.manages(ctx, c.User, team) {
		return core.Forbidden("Only a team admin can add slash commands.")
	}
	var in command
	if err := c.Bind(&in); err != nil {
		return err
	}
	in.ID, in.TeamID = core.NewID(), team
	in.Trigger = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(in.Trigger), "/"))
	if !triggerRE.MatchString(in.Trigger) {
		return core.Invalid("trigger", "Use up to 32 letters, numbers, hyphens or underscores.")
	}
	if slices.ContainsFunc(builtins, func(b builtin) bool { return b.trigger == in.Trigger }) {
		return core.Invalid("trigger", "That is a built-in command. Choose another word.")
	}
	if in.URL, err = checkURL(in.URL); err != nil {
		return err
	}
	in.Secret, _ = core.Token("")
	_, err = s.app.DB.Exec(ctx, `INSERT INTO slash_commands(id,team_id,trigger,url,description,hint,secret_enc,creator_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`,
		in.ID, team, in.Trigger, in.URL, clip(in.Description, 200), clip(in.Hint, 100), s.app.Seal("slash_command.secret", in.Secret), c.User.ID)
	if err != nil {
		return err
	}
	s.app.Audit(c, "command.create", "command", in.ID.String(), map[string]any{"trigger": in.Trigger, "host": hostOf(in.URL)}, "")
	return c.JSON(201, in)
}

func (s *service) deleteCommand(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	var team core.ID
	var trigger string
	err = s.app.DB.QueryRow(c.Context(), `SELECT team_id,trigger FROM slash_commands WHERE id=$1`, id).Scan(&team, &trigger)
	if core.IsNoRows(err) || (err == nil && !s.manages(c.Context(), c.User, team)) {
		return core.NotFound("That command")
	}
	if err != nil {
		return err
	}
	if _, err := s.app.DB.Exec(c.Context(), `DELETE FROM slash_commands WHERE id=$1`, id); err != nil {
		return err
	}
	s.app.Audit(c, "command.delete", "command", id.String(), map[string]any{"trigger": trigger}, "")
	return c.NoContent()
}

func (s *service) runCommand(c *core.Ctx) error {
	ch, err := c.ParamID("id")
	if err != nil {
		return err
	}
	x, err := s.app.CanRead(c.Context(), c.User, ch)
	if err != nil {
		return err
	}
	var in struct {
		Text   string  `json:"text"`
		RootID core.ID `json:"rootId"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	if len(in.Text) > 4*maxText {
		return core.BadRequest("That command is too long.")
	}
	text, ok := strings.CutPrefix(strings.TrimSpace(in.Text), "/")
	if !ok || text == "" {
		return core.BadRequest("A command starts with /. Type /help to see them.")
	}
	name, args := text, ""
	if i := strings.IndexAny(text, " \n\t"); i >= 0 {
		name, args = text[:i], strings.TrimSpace(text[i+1:])
	}
	if !in.RootID.IsZero() {
		var ok bool
		if err := s.app.DB.QueryRow(c.Context(), `SELECT EXISTS(SELECT 1 FROM messages WHERE id=$1 AND channel_id=$2)`, in.RootID, ch).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return core.NotFound("That thread")
		}
	}
	v := &invocation{c: c, x: x, root: in.RootID, name: strings.ToLower(name), args: args}
	i := slices.IndexFunc(builtins, func(b builtin) bool { return b.trigger == v.name })
	if i >= 0 {
		err = builtins[i].run(s, v)
	} else {
		err = s.custom(v)
	}
	if err != nil {
		return err
	}
	return c.OK(v.reply)
}

// post sends a message as the caller; chat applies the posting rules.
func (s *service) post(v *invocation, in core.PostInput) error {
	if _, err := s.app.CanPost(v.c.Context(), v.c.User, v.x.Channel.ID); err != nil {
		return err
	}
	in.ChannelID, in.RootID = v.x.Channel.ID, v.root
	m, err := s.app.Messages.Post(v.c.Context(), v.c.User, in)
	v.reply.Message = m
	return err
}

func (s *service) cmdHelp(v *invocation) error {
	var b strings.Builder
	for _, x := range builtins {
		fmt.Fprintf(&b, "- `/%s%s` %s\n", x.trigger, pad(x.hint), x.description)
	}
	rows, err := s.app.DB.Query(v.c.Context(), `SELECT trigger,hint,description FROM slash_commands WHERE team_id=$1 ORDER BY trigger`, v.x.Channel.TeamID)
	if err != nil {
		return err
	}
	var t, h, d string
	_, err = pgx.ForEachRow(rows, []any{&t, &h, &d}, func() error { fmt.Fprintf(&b, "- `/%s%s` %s\n", t, pad(h), d); return nil })
	v.reply.Ephemeral = strings.TrimSpace(b.String())
	return err
}

func pad(s string) string {
	if s == "" {
		return ""
	}
	return " " + s
}

// myStatus is the body of PUT /me/status, starting from what is set now so that one command changes one thing.
func (s *service) myStatus(v *invocation) (m map[string]any, err error) {
	var manual, emoji, text string
	var until *time.Time
	err = s.app.DB.QueryRow(v.c.Context(), `SELECT CASE WHEN status_until<=now() THEN '' ELSE manual_status END, CASE WHEN status_until<=now() THEN '' ELSE status_emoji END,
		CASE WHEN status_until<=now() THEN '' ELSE status_text END, CASE WHEN status_until>now() THEN status_until END FROM users WHERE id=$1`, v.c.User.ID).Scan(&manual, &emoji, &text, &until)
	return map[string]any{"manualStatus": manual, "emoji": emoji, "text": text, "until": until}, err
}

func location(u *core.User) *time.Location {
	if l, err := time.LoadLocation(u.Timezone); err == nil {
		return l
	}
	return time.UTC
}

func (s *service) cmdPresence(v *invocation) error {
	st, err := s.myStatus(v)
	if err != nil {
		return err
	}
	say := map[string]string{"away": "You are shown as away.", "offline": "You are shown as offline.", "online": "You are back online.", "dnd": "Do not disturb is on."}[v.name]
	st["manualStatus"] = v.name
	if v.name == "online" {
		st["manualStatus"] = ""
	}
	if v.name == "dnd" && v.args != "" {
		arg := strings.TrimPrefix(strings.TrimPrefix(v.args, "for "), "until ")
		now := time.Now().In(location(v.c.User))
		at, _, ok := parseWhen("in "+arg, now)
		if !ok {
			at, _, ok = parseWhen("at "+arg, now)
		}
		if !ok {
			return core.BadRequest("Try /dnd for 2 hours, or /dnd until 5pm.")
		}
		st["until"] = at
		say = "Do not disturb is on until " + at.Format("Mon 15:04") + "."
	}
	v.reply.Ephemeral = say
	return s.self(v.c, "PUT", "/api/v1/me/status", st, nil)
}

var emojiRE = regexp.MustCompile(`^:([a-z0-9_+-]{1,64}):\s*`)

func (s *service) cmdStatus(v *invocation) error {
	st, err := s.myStatus(v)
	if err != nil {
		return err
	}
	switch {
	case v.args == "":
		return core.BadRequest("Try /status :palm_tree: On leave, or /status clear.")
	case v.args == "clear":
		st["emoji"], st["text"], st["until"] = "", "", nil
		v.reply.Ephemeral = "Your status is cleared."
	default:
		text, emoji := v.args, ""
		if m := emojiRE.FindStringSubmatch(text); m != nil {
			emoji, text = m[1], text[len(m[0]):]
		}
		st["emoji"], st["text"], st["until"] = emoji, clip(text, 100), nil
		v.reply.Ephemeral = "Your status is set."
	}
	return s.self(v.c, "PUT", "/api/v1/me/status", st, nil)
}

func (s *service) cmdMe(v *invocation) error {
	if v.args == "" {
		return core.BadRequest("Say what you are doing, for example /me restarts the runner.")
	}
	return s.post(v, core.PostInput{Body: "*" + v.args + "*"})
}

func (s *service) cmdShrug(v *invocation) error {
	return s.post(v, core.PostInput{Body: strings.TrimSpace(v.args + ` ¯\\\_(ツ)\_/¯`)})
}

func (s *service) cmdTopic(v *invocation) error {
	if v.args == "" {
		v.reply.Ephemeral = v.x.Channel.Header
		if v.reply.Ephemeral == "" {
			v.reply.Ephemeral = "This channel has no header. Set one with /topic followed by the text."
		}
		return nil
	}
	v.reply.Ephemeral = "The channel header is updated."
	return s.self(v.c, "PATCH", "/api/v1/channels/"+v.x.Channel.ID.String(), map[string]any{"header": v.args}, nil)
}

var nameRE = regexp.MustCompile(`@([a-z0-9][a-z0-9._-]{0,63})`)

// person finds an account by name. A guest finds only people they share a channel with, and cannot tell the rest from
// names that do not exist.
func (s *service) person(ctx context.Context, by *core.User, name string) (core.ID, error) {
	name = strings.ToLower(strings.TrimPrefix(name, "@"))
	var id core.ID
	err := s.app.DB.QueryRow(ctx, `SELECT id FROM users WHERE username=ANY($1) AND deactivated_at IS NULL
		AND (NOT $2 OR EXISTS(SELECT 1 FROM channel_members a JOIN channel_members b ON b.channel_id=a.channel_id WHERE a.user_id=$3 AND b.user_id=users.id)) ORDER BY length(username) DESC LIMIT 1`,
		[]string{name, strings.TrimRight(name, ".,:;")}, by.IsGuest, by.ID).Scan(&id)
	if core.IsNoRows(err) {
		return id, core.BadRequest("There is no one called @%s.", name)
	}
	return id, err
}

func (s *service) cmdInvite(v *invocation) error {
	names := nameRE.FindAllString(strings.ToLower(v.args), -1)
	if len(names) == 0 {
		return core.BadRequest("Name who to add, for example /invite @sam.")
	}
	if len(names) > 50 {
		return core.BadRequest("Add at most 50 people at once.")
	}
	var ids []core.ID
	for _, n := range names {
		id, err := s.person(v.c.Context(), v.c.User, n)
		if err != nil {
			return err
		}
		ids = append(ids, id)
	}
	v.reply.Ephemeral = "Added " + strings.Join(names, ", ") + "."
	return s.self(v.c, "POST", "/api/v1/channels/"+v.x.Channel.ID.String()+"/members", map[string]any{"userIds": ids}, nil)
}

func (s *service) cmdLeave(v *invocation) error {
	if v.x.Channel.Direct() {
		return core.BadRequest("You cannot leave a direct message. Close it from the sidebar instead.")
	}
	v.reply.Ephemeral = "You are no longer in this channel."
	return s.self(v.c, "POST", "/api/v1/channels/"+v.x.Channel.ID.String()+"/leave", nil, nil)
}

func (s *service) cmdMute(v *invocation) error {
	var muted bool
	err := s.app.DB.QueryRow(v.c.Context(), `SELECT muted FROM channel_members WHERE channel_id=$1 AND user_id=$2`, v.x.Channel.ID, v.c.User.ID).Scan(&muted)
	if core.IsNoRows(err) {
		return core.BadRequest("Join the channel first.")
	}
	if err != nil {
		return err
	}
	v.reply.Ephemeral = map[bool]string{false: "Channel muted. Type /mute again to turn notifications back on.", true: "Channel unmuted."}[muted]
	return s.self(v.c, "PATCH", "/api/v1/channels/"+v.x.Channel.ID.String()+"/me", map[string]any{"muted": !muted}, nil)
}

// direct opens (or finds) the caller's direct message with one other account.
func (s *service) direct(v *invocation, other core.ID) (core.ID, error) {
	var ch struct {
		ID core.ID `json:"id"`
	}
	err := s.self(v.c, "POST", "/api/v1/direct", map[string]any{"userIds": []core.ID{other}}, &ch)
	if err == nil && ch.ID.IsZero() {
		err = errNoRoute
	}
	return ch.ID, err
}

func (s *service) cmdRemind(v *invocation) error {
	ctx := v.c.Context()
	now := time.Now().In(location(v.c.User))
	at, what, ok := parseWhen(v.args, now)
	for _, p := range []string{"me ", "to ", "about "} {
		what = strings.TrimPrefix(what, p)
	}
	if !ok || what == "" || what == "me" {
		return core.BadRequest("Say what and when, for example /remind check the backup in 20 minutes, or /remind me to file the report friday 14:00.")
	}
	if at.Before(now) || at.After(now.AddDate(2, 0, 0)) {
		return core.BadRequest("Choose a time in the next two years.")
	}
	bot, err := s.systemBot(ctx, "idaten")
	if err != nil {
		return err
	}
	dm, err := s.direct(v, bot.ID)
	if err != nil {
		return err
	}
	var pending int
	if err := s.app.DB.QueryRow(ctx, `SELECT count(*) FROM reminders WHERE user_id=$1`, v.c.User.ID).Scan(&pending); err != nil {
		return err
	}
	if pending >= 100 {
		return core.BadRequest("You already have 100 reminders waiting.")
	}
	if _, err := s.app.DB.Exec(ctx, `INSERT INTO reminders(id,user_id,channel_id,body,due_at,run_at) VALUES($1,$2,$3,$4,$5,$5)`, core.NewID(), v.c.User.ID, dm, clip(what, 2000), at); err != nil {
		return err
	}
	v.reply.Ephemeral = fmt.Sprintf("I will remind you %s: %s", at.Format("Mon 2 Jan at 15:04 MST"), what)
	return nil
}

func (s *service) sendReminders(ctx context.Context) error {
	rows, err := s.app.DB.Query(ctx, `UPDATE reminders SET run_at=now()+interval '1 minute', attempts=attempts+1
		WHERE id IN (SELECT id FROM reminders WHERE run_at<=now() ORDER BY run_at LIMIT 50 FOR UPDATE SKIP LOCKED) RETURNING id,user_id,channel_id,body,attempts`)
	if err != nil {
		return err
	}
	type due struct {
		id, user, channel core.ID
		body              string
		attempts          int
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (d due, err error) {
		err = r.Scan(&d.id, &d.user, &d.channel, &d.body, &d.attempts)
		return
	})
	if err != nil || len(list) == 0 {
		return err
	}
	bot, err := s.systemBot(ctx, "idaten")
	if err != nil {
		return err
	}
	for _, d := range list {
		m, err := s.app.Messages.Post(ctx, bot, core.PostInput{ChannelID: d.channel, Kind: "bot", Body: "Reminder: " + d.body, SkipAccess: true, ClientID: "reminder-" + d.id.String()})
		if err != nil {
			s.app.Log.Error("reminder not delivered", "attempt", d.attempts, "err", err)
			if d.attempts < 10 {
				continue // the lease runs out and it is tried again
			}
		} else if err := s.app.Emit(ctx, core.ToUser(d.user), "reminder", map[string]any{"message": m, "channel": map[string]any{"id": d.channel, "name": "Idaten", "kind": "dm"}}); err != nil {
			return err
		}
		if _, err := s.app.DB.Exec(ctx, `DELETE FROM reminders WHERE id=$1`, d.id); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) cmdMsg(v *invocation) error {
	name, text, _ := strings.Cut(v.args, " ")
	if !strings.HasPrefix(name, "@") {
		return core.BadRequest("Name who to message, for example /msg @sam are you free?")
	}
	id, err := s.person(v.c.Context(), v.c.User, name)
	if err != nil {
		return err
	}
	dm, err := s.direct(v, id)
	if err != nil {
		return err
	}
	v.reply.Open = "channel:" + dm.String()
	if text = strings.TrimSpace(text); text != "" {
		v.reply.Message, err = s.app.Messages.Post(v.c.Context(), v.c.User, core.PostInput{ChannelID: dm, Body: text})
	}
	return err
}

func (s *service) cmdOpen(v *invocation) error {
	v.reply.Open = map[string]string{"call": "call", "run": "run:new"}[v.name]
	return nil
}

func (s *service) cmdPage(v *invocation) error {
	name, text, _ := strings.Cut(v.args, " ")
	if !strings.HasPrefix(name, "@") {
		return core.BadRequest("Name who to page, for example /page @sam the cluster is down.")
	}
	id, err := s.person(v.c.Context(), v.c.User, name)
	if err != nil {
		return err
	}
	var member bool
	if err := s.app.DB.QueryRow(v.c.Context(), `SELECT EXISTS(SELECT 1 FROM channel_members WHERE channel_id=$1 AND user_id=$2)`, v.x.Channel.ID, id).Scan(&member); err != nil {
		return err
	}
	if !member {
		return core.BadRequest("%s is not in this channel. Add them with /invite %s, then page again.", name, name)
	}
	if text = strings.TrimSpace(text); text == "" {
		text = "please respond."
	}
	return s.post(v, core.PostInput{Body: strings.TrimRight(strings.ToLower(name), ".,:;") + " " + text, Priority: "urgent", AckRequested: true, Persistent: true})
}

var keyRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]+-\d+$`)

// cmdJira does what it can through the work routes, and otherwise tells the interface which dialog to open.
func (s *service) cmdJira(v *invocation) error {
	f := strings.Fields(v.args)
	usage := core.BadRequest("Use /jira create SUMMARY, /jira view KEY, /jira assign KEY @name, or /jira transition KEY status.")
	if len(f) == 0 {
		return usage
	}
	verb := strings.ToLower(f[0])
	if verb == "create" {
		v.reply.Open = "jira:new:" + core.Truncate(strings.TrimSpace(strings.TrimSpace(v.args)[len(verb):]), 200)
		return nil
	}
	if keyRE.MatchString(strings.ToUpper(f[0])) { // "/jira ABC-1"
		verb, f = "view", append([]string{"view"}, f...)
	}
	if len(f) < 2 || !keyRE.MatchString(strings.ToUpper(f[1])) {
		return usage
	}
	key := strings.ToUpper(f[1])
	path := "/api/v1/jira/issues/" + url.PathEscape(key)
	switch verb {
	case "view":
		v.reply.Open = "jira:view:" + key
		return nil
	case "assign":
		if len(f) < 3 {
			v.reply.Open = "jira:assign:" + key
			return nil
		}
		// Jira usernames come from the same directory as ours.
		assignee := strings.TrimPrefix(f[2], "@")
		err := s.self(v.c, "PATCH", path, map[string]any{"assignee": assignee}, nil)
		if err == errNoRoute {
			v.reply.Open, err = "jira:assign:"+key, nil
		} else if err == nil {
			v.reply.Ephemeral = key + " is assigned to " + assignee + "."
		}
		return err
	case "transition", "move":
		var issue struct {
			Transitions []struct {
				ID             string            `json:"id"`
				Name           string            `json:"name"`
				To             string            `json:"to"`
				RequiredFields []json.RawMessage `json:"requiredFields"`
			} `json:"transitions"`
		}
		want := strings.Join(f[2:], " ")
		if want == "" {
			v.reply.Open = "jira:transition:" + key
			return nil
		}
		if err := s.self(v.c, "GET", path, nil, &issue); err != nil {
			if err == errNoRoute {
				v.reply.Open, err = "jira:transition:"+key, nil
			}
			return err
		}
		var names []string
		for _, t := range issue.Transitions {
			names = append(names, t.To)
			if !strings.EqualFold(t.Name, want) && !strings.EqualFold(t.To, want) {
				continue
			}
			if len(t.RequiredFields) > 0 {
				v.reply.Open = "jira:transition:" + key
				return nil
			}
			v.reply.Ephemeral = key + " moved to " + t.To + "."
			return s.self(v.c, "POST", path+"/transition", map[string]any{"id": t.ID}, nil)
		}
		return core.BadRequest("%s cannot move to %q. Possible: %s.", key, want, strings.Join(names, ", "))
	}
	return usage
}

var quoted = regexp.MustCompile(`"([^"]+)"|“([^”]+)”`)
var digits = []string{"one", "two", "three", "four", "five", "six", "seven", "eight", "nine"}

// cmdPoll posts the question and seeds one reaction per option from the Idaten account, so voting is one click.
func (s *service) cmdPoll(v *invocation) error {
	var parts []string
	for _, m := range quoted.FindAllStringSubmatch(v.args, -1) {
		parts = append(parts, m[1]+m[2])
	}
	if len(parts) < 3 || len(parts) > len(digits)+1 {
		return core.BadRequest(`Give a question and 2 to 9 options, each in quotes: /poll "Lunch?" "Tacos" "Pizza"`)
	}
	body := "**Poll: " + parts[0] + "**\n"
	for i, o := range parts[1:] {
		body += fmt.Sprintf("\n:%s: %s", digits[i], o)
	}
	bot, err := s.systemBot(v.c.Context(), "idaten")
	if err != nil {
		return err
	}
	if err := s.post(v, core.PostInput{Body: body}); err != nil {
		return err
	}
	ctx, m := v.c.Context(), v.reply.Message
	return s.app.Tx(ctx, func(tx *core.Tx) error {
		type reaction struct {
			Emoji   string    `json:"emoji"`
			UserIDs []core.ID `json:"userIds"`
		}
		var all []reaction
		for i := range parts[1:] {
			if _, err := tx.Exec(ctx, `INSERT INTO reactions(message_id,user_id,emoji,created_at) VALUES($1,$2,$3,now()+make_interval(secs=>$4)) ON CONFLICT DO NOTHING`,
				m.ID, bot.ID, digits[i], float64(i)/1000); err != nil {
				return err
			}
			all = append(all, reaction{digits[i], []core.ID{bot.ID}})
			m.Reactions = append(m.Reactions, core.Reaction{Emoji: digits[i], UserIDs: []core.ID{bot.ID}})
		}
		return tx.Emit(ctx, core.ToChannel(m.ChannelID), "reaction.changed", map[string]any{"messageId": m.ID, "channelId": m.ChannelID, "reactions": all})
	})
}

// custom sends a command to its URL and shows the answer.
func (s *service) custom(v *invocation) error {
	ctx, u := v.c.Context(), v.c.User
	var id core.ID
	var target, teamSlug string
	var sealed []byte
	err := s.app.DB.QueryRow(ctx, `SELECT s.id,s.url,s.secret_enc,t.slug FROM slash_commands s JOIN teams t ON t.id=s.team_id WHERE s.team_id=$1 AND s.trigger=$2`, v.x.Channel.TeamID, v.name).
		Scan(&id, &target, &sealed, &teamSlug)
	if core.IsNoRows(err) {
		return core.BadRequest("There is no /%s command. Type /help to see the commands.", v.name)
	}
	if err != nil {
		return err
	}
	if !v.x.Member {
		return core.Forbidden("Join the channel before using this command here.")
	}
	secret, err := s.app.Open("slash_command.secret", sealed)
	if err != nil {
		return err
	}
	form := url.Values{"command": {"/" + v.name}, "text": {v.args}, "channel_id": {v.x.Channel.ID.String()}, "channel_name": {v.x.Channel.Slug},
		"team_id": {v.x.Channel.TeamID.String()}, "team_domain": {teamSlug}, "user_id": {u.ID.String()}, "user_name": {u.Username}}
	if !v.root.IsZero() {
		form.Set("root_id", v.root.String())
	}
	status, body, err := s.callOut(ctx, 5*time.Second, target, secret, "application/x-www-form-urlencoded", []byte(form.Encode()))
	if msg := failure(status, err); msg != "" {
		s.app.Log.Warn("slash command failed", "command", id, "status", status, "err", msg)
		return &core.Error{Status: 502, Code: "command_failed", Msg: "/" + v.name + " did not answer. " + msg}
	}
	var m map[string]any
	if json.Unmarshal(body, &m) != nil {
		v.reply.Ephemeral = clip(strings.TrimSpace(string(body)), maxText)
		return nil
	}
	in := parseSlack(m)
	if str(m["response_type"]) != "in_channel" {
		out := []string{in.Text}
		for _, a := range in.Attachments {
			out = append(out, a.Pretext, a.Title, a.Text)
			for _, f := range a.Fields {
				out = append(out, f.Title+": "+f.Value)
			}
		}
		v.reply.Ephemeral = clip(strings.Join(slices.DeleteFunc(out, func(s string) bool { return s == "" }), "\n"), maxText)
		return nil
	}
	if strings.TrimSpace(in.Text) == "" && len(in.Attachments) == 0 {
		return nil
	}
	if _, err := s.app.CanPost(ctx, u, v.x.Channel.ID); err != nil {
		return err
	}
	bot, err := s.systemBot(ctx, "webhooks")
	if err != nil {
		return err
	}
	if in.Username == "" {
		in.Username = "/" + v.name
	}
	// The text came from outside, so it is posted by the webhook account, never in the caller's name.
	parts := split(in.Text, maxText)
	for i, text := range parts {
		p := map[string]any{"overrideName": clip(in.Username, 64)}
		if in.IconURL != "" {
			p["overrideIcon"] = in.IconURL
		}
		if i == len(parts)-1 && len(in.Attachments) > 0 {
			p["attachments"] = in.Attachments
		}
		if v.reply.Message, err = s.app.Messages.Post(ctx, bot, core.PostInput{ChannelID: v.x.Channel.ID, RootID: v.root, Kind: "bot", Body: text, Props: p, SkipAccess: true}); err != nil {
			return err
		}
	}
	return nil
}
