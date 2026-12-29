package main

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
)

// Upgrade paths. The plugin keeps the record and says whose turn it is. It approves, pauses and deploys nothing.

const maxText = 300

var (
	jiraKeyRe = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,30}-[1-9]\d{0,8}$`)
	versionRe = regexp.MustCompile(`^[A-Za-z]{0,10}\d[\w.+-]{0,59}$`)
	stageIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
)

type board struct {
	Flow     upgradeFlow      `json:"flow"`
	Upgrades []*upgradeView   `json:"upgrades"`
	Pauses   []pause          `json:"pauses"`
	Running  []runningVersion `json:"running"`
	Admin    bool             `json:"admin"`
}

func (p *Plugin) board(team string, ended bool) (*board, error) {
	t, err := p.team(team)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	b := &board{Flow: t.Flow, Upgrades: []*upgradeView{}, Pauses: []pause{}, Running: append([]runningVersion{}, t.Running...)}
	for _, x := range t.Pauses {
		if (x.LiftedAt == nil || now.Sub(*x.LiftedAt) < 14*24*time.Hour) && (x.To == nil || now.Sub(*x.To) < 14*24*time.Hour) {
			b.Pauses = append(b.Pauses, x)
		}
	}
	var ids []string
	if ended {
		ids = t.Ended[:min(50, len(t.Ended))]
	} else {
		for _, r := range t.Open {
			ids = append(ids, r.ID)
		}
	}
	for _, id := range ids {
		u, err := p.upgrade(id)
		if err != nil {
			p.API.LogWarn("an upgrade in the list could not be read", "id", id, "err", err.Error())
			continue
		}
		v, _ := u.view(t, now)
		b.Upgrades = append(b.Upgrades, v)
		for _, st := range v.Steps {
			if st.Kind == "pause" && st.Mark != nil {
				x := pause{ID: u.ID + ":" + st.StageID, StageID: st.StageID, Text: u.App + " " + v.Versions[len(v.Versions)-1], From: st.Mark.At, To: st.Mark.To, UserID: st.Mark.UserID, UpgradeID: u.ID, LiftedAt: st.LiftedAt}
				if st.Mark.From != nil {
					x.From = *st.Mark.From
				}
				b.Pauses = append(b.Pauses, x)
			}
		}
	}
	if !ended {
		slices.SortStableFunc(b.Upgrades, func(a, b *upgradeView) int { return a.Since.Compare(b.Since) }) // the longest wait first
	}
	slices.SortStableFunc(b.Pauses, func(a, b pause) int { return a.From.Compare(b.From) })
	return b, nil
}

func (p *Plugin) getBoard(r *http.Request, user string) (any, error) {
	team := r.PathValue("team")
	if err := p.inTeam(user, team); err != nil {
		return nil, err
	}
	b, err := p.board(team, r.URL.Query().Get("ended") == "true")
	if b != nil {
		b.Admin = p.isTeamAdmin(user, team)
	}
	return b, err
}

// mine loads an upgrade that this person may see.
func (p *Plugin) mine(r *http.Request, user string) (*upgradeDoc, error) {
	u, err := p.upgrade(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	if p.inTeam(user, u.TeamID) != nil {
		return nil, notFound("That upgrade")
	}
	return u, nil
}

func (p *Plugin) withEvents(u *upgradeDoc, t *teamDoc) *upgradeView {
	v, _ := u.view(t, time.Now())
	v.Events = u.Events
	return v
}

func (p *Plugin) getUpgrade(r *http.Request, user string) (any, error) {
	u, err := p.mine(r, user)
	if err != nil {
		return nil, err
	}
	t, err := p.team(u.TeamID)
	if err != nil {
		return nil, err
	}
	return p.withEvents(u, t), nil
}

func cleanText(t string) (string, error) {
	t = strings.TrimSpace(t)
	if len([]rune(t)) > maxText {
		return "", invalid("text", fmt.Sprintf("Keep it under %d characters.", maxText))
	}
	return t, nil
}

// readTicketName takes a Jira key, or an address. An address in our own Jira becomes its key; any other stays an address,
// because two Jiras can both have an OPS-120.
func (p *Plugin) readTicketName(text string) (string, error) {
	t := strings.TrimSpace(text)
	if k := strings.ToUpper(t); jiraKeyRe.MatchString(k) {
		return k, nil
	}
	u, err := url.Parse(t)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || len(t) > 500 {
		return "", invalid("ticket", "Write a Jira key such as OPS-120, or the address of the ticket.")
	}
	if base := p.config().jiraBase(); base != "" {
		if k, ok := strings.CutPrefix(u.Scheme+"://"+u.Host+u.Path, base+"/browse/"); ok && jiraKeyRe.MatchString(k) {
			return k, nil
		}
	}
	return u.String(), nil
}

func checkPath(versions []string, from string) ([]string, error) {
	out := []string{}
	for _, v := range versions {
		if v = strings.TrimSpace(v); v == "" {
			continue
		}
		if !versionRe.MatchString(v) {
			return nil, invalid("versions", "Write each version as the app writes it, such as 18.5.0.")
		}
		if slices.Contains(out, v) {
			return nil, invalid("versions", v+" is in the path twice.")
		}
		if len(out) > 0 && pastVersion(out[len(out)-1], v) {
			return nil, invalid("versions", fmt.Sprintf("%s comes before %s. List the stops from oldest to newest.", v, out[len(out)-1]))
		}
		out = append(out, v)
	}
	if len(out) == 0 || len(out) > 12 {
		return nil, invalid("versions", "List the versions on the way, up to 12. One is enough when there are no required stops.")
	}
	if from != "" && !versionRe.MatchString(from) {
		return nil, invalid("fromVersion", "Write the version as the app writes it, such as 18.5.0.")
	}
	return out, nil
}

type newUpgrade struct {
	App         string   `json:"app"`
	FromVersion string   `json:"fromVersion"`
	Versions    []string `json:"versions"`
	Ticket      string   `json:"ticket"`
	Text        string   `json:"text"`
}

func (p *Plugin) startUpgrade(r *http.Request, user string) (any, error) {
	team := r.PathValue("team")
	if err := p.inTeam(user, team); err != nil {
		return nil, err
	}
	var in newUpgrade
	if err := bind(r, &in); err != nil {
		return nil, err
	}
	return p.start(team, user, in)
}

func (p *Plugin) start(team, user string, in newUpgrade) (*upgradeView, error) {
	in.App, in.FromVersion = strings.TrimSpace(in.App), strings.TrimSpace(in.FromVersion)
	if in.App == "" || len(in.App) > 80 || strings.ContainsAny(in.App, "\n\r") {
		return nil, invalid("app", "Name what is being upgraded, in up to 80 characters.")
	}
	var err error
	if in.Versions, err = checkPath(in.Versions, in.FromVersion); err != nil {
		return nil, err
	}
	if in.Text, err = cleanText(in.Text); err != nil {
		return nil, err
	}
	u := &upgradeDoc{ID: model.NewId(), TeamID: team, App: in.App, FromVersion: in.FromVersion, CreatorID: user, CreatedAt: time.Now().UTC()}
	if strings.TrimSpace(in.Ticket) != "" {
		if in.Ticket, err = p.readTicketName(in.Ticket); err != nil {
			return nil, err
		}
		u.Ticket, u.TicketBy = p.lookUp(user, in.Ticket), user
	}
	u.add(upgradeEvent{Action: "start", Text: in.Text, Data: upgradeData{Versions: in.Versions, Ticket: in.Ticket}, UserID: user})
	// The document first, then its place in the list: a crash in between leaves nothing that blocks a second try.
	if _, err := change(p, upgradeKVKey(u.ID), func() *upgradeDoc { return u }, func(*upgradeDoc) error { return nil }); err != nil {
		return nil, err
	}
	target := in.Versions[len(in.Versions)-1]
	if _, err := p.changeTeam(team, func(t *teamDoc) error {
		n := 0
		for _, o := range t.Open {
			if strings.EqualFold(o.App, in.App) {
				if n++; o.Target == target {
					return conflict("%s %s is already tracked.", in.App, target)
				}
			}
		}
		if n >= 20 || len(t.Open) >= 100 {
			return conflict("Too many upgrades are open. Finish or stop some first.")
		}
		t.Open = append(t.Open, openRef{u.ID, in.App, target})
		return nil
	}); err != nil {
		_ = p.API.KVDelete(upgradeKVKey(u.ID))
		return nil, err
	}
	return p.update(u.ID, user, func(*upgradeDoc, *teamDoc) error { return nil })
}

// update changes an upgrade, settles it, and tells the team. by is who did it; "" is the plugin.
func (p *Plugin) update(id, by string, fn func(*upgradeDoc, *teamDoc) error) (*upgradeView, error) {
	var t *teamDoc
	var before int64 // the last event people were told about
	u, err := change(p, upgradeKVKey(id), nil, func(u *upgradeDoc) (err error) {
		if t, err = p.team(u.TeamID); err != nil {
			return err
		}
		if before = 0; len(u.Events) > 1 || u.PostID != "" {
			before = u.Events[len(u.Events)-1].ID
		}
		if err := fn(u, t); err != nil {
			return err
		}
		u.settle(t, func(h string) bool { return p.inTeam(h, u.TeamID) == nil })
		if x, ok := u.Turns[by]; ok && x.Starts == nil { // whoever just acted can see that it is their turn again
			x.Told = true
			u.Turns[by] = x
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := p.index(u); err != nil {
		return nil, err
	}
	p.say(u, t, before)
	p.API.PublishWebSocketEvent("changed", map[string]any{"teamId": u.TeamID, "upgradeId": id}, &model.WebsocketBroadcast{TeamId: u.TeamID})
	return p.withEvents(u, t), nil
}

// resettle looks again at every open upgrade of a team, or of one app, after something outside changed.
func (p *Plugin) resettle(team, app string) error {
	t, err := p.team(team)
	if err != nil {
		return err
	}
	for _, o := range t.Open {
		if app == "" || strings.EqualFold(o.App, app) {
			if _, err := p.update(o.ID, "", func(*upgradeDoc, *teamDoc) error { return nil }); err != nil {
				return err
			}
		}
	}
	return nil
}

type actIn struct {
	Action   string     `json:"action"`
	Step     string     `json:"step"`
	Text     string     `json:"text"`
	Ticket   string     `json:"ticket"`
	From     *time.Time `json:"from"`
	To       *time.Time `json:"to"`
	Versions []string   `json:"versions"`
}

func (p *Plugin) postEvent(r *http.Request, user string) (any, error) {
	u, err := p.mine(r, user)
	if err != nil {
		return nil, err
	}
	var in actIn
	if err := bind(r, &in); err != nil {
		return nil, err
	}
	return p.act(u.ID, user, in)
}

// act records one thing a person said about an upgrade that they may see.
func (p *Plugin) act(id, user string, in actIn) (*upgradeView, error) {
	var err error
	if in.Text, err = cleanText(in.Text); err != nil {
		return nil, err
	}
	name := ""
	var ticket upgradeTicket
	if in.Action == "ticket" && strings.TrimSpace(in.Ticket) != "" {
		if name, err = p.readTicketName(in.Ticket); err != nil {
			return nil, err
		}
		if in.Step == "" {
			ticket = p.lookUp(user, name) // before the change: Jira can be slow
		}
	}
	return p.update(id, user, func(d *upgradeDoc, t *teamDoc) error {
		e := upgradeEvent{Action: in.Action, Step: in.Step, Text: in.Text, UserID: user, Data: upgradeData{Ticket: name}}
		u, fold := d.view(t, time.Now())
		if len(d.Events) >= 1000 {
			return conflict("This upgrade has 1000 updates. Stop tracking it and start a new one.")
		}
		if fold.ended != nil && in.Action != "reopen" {
			return conflict("This upgrade is no longer tracked. Open it again first.")
		}
		st := u.step(in.Step)
		if st == nil && slices.Contains([]string{"done", "undo", "lift", "blocked"}, in.Action) {
			return badRequest("That step is not on the line. The stages may have changed; look at the line again.")
		}
		if in.Action == "finish" || in.Action == "cancel" { // afterwards nobody would see that the pause is still on
			for _, x := range u.Steps {
				if x.Kind == "pause" && x.Mark != nil && x.LiftedAt == nil && (x.Mark.To == nil || x.Mark.To.After(time.Now())) {
					return conflict("The %s is still on. Lift it first, so everybody knows.", x.Label)
				}
			}
		}
		switch in.Action {
		case "done":
			switch {
			case st.Kind == "ticket":
				return badRequest("Link the ticket instead.")
			case st.Kind != "pause" && st.Mark != nil:
				return conflict("Somebody already marked %q.", st.Label)
			case st.Kind == "pause":
				if err := checkTimes(in.From, in.To); err != nil {
					return err
				}
				e.Data.From, e.Data.To = in.From, in.To
			}
			if h := t.Flow.holders(st.Role); len(h) > 0 && !slices.Contains(h, user) {
				e.Data.For = st.Role // people stand in for each other, and the line says so
			}
		case "undo":
			if st.Mark == nil && st.Seen == nil || st.Kind == "ticket" {
				return badRequest("Nothing is marked at that step.")
			}
		case "lift":
			if st.Kind != "pause" || st.Mark == nil || st.LiftedAt != nil {
				return badRequest("That pause is not on.")
			}
		case "blocked":
			if in.Text == "" {
				return invalid("text", "Say what it is waiting for.")
			}
			if u.CurrentID != in.Step {
				return conflict("The line has moved on. Look at it again.")
			}
		case "unblocked":
			if u.Blocked == nil {
				return badRequest("It is not waiting for anything.")
			}
			e.Step = u.CurrentID
		case "ticket":
			if stage, ok := strings.CutPrefix(in.Step, "ticket:"); ok {
				if !slices.ContainsFunc(t.Flow.Stages, func(x upgradeStage) bool { return x.ID == stage }) {
					return badRequest("There is no such stage.")
				}
			} else if in.Step != "" && in.Step != "ticket" {
				return badRequest("There is no such ticket.")
			} else {
				e.Step, d.Ticket, d.TicketBy = "", ticket, user
				d.Ticket.Key = name
			}
		case "path":
			v, err := checkPath(in.Versions, "")
			if err != nil {
				return err
			}
			for _, x := range u.Steps { // a stop that somebody was at stays in the record
				if x.Kind == "upgraded" && x.State == "done" && !slices.Contains(v, x.Version) {
					return conflict("%q is already done, so %s has to stay in the path.", x.Label, x.Version)
				}
			}
			e.Data.Versions = v
		case "finish":
			if u.CurrentID != "" {
				return conflict("A step is still open. Stop tracking the upgrade if it will not go on.")
			}
		case "cancel":
		case "reopen":
			if fold.ended == nil {
				return badRequest("It is already open.")
			}
		default:
			return badRequest("There is no such action.")
		}
		d.add(e)
		return nil
	})
}

func checkTimes(from, to *time.Time) error {
	if from != nil && to != nil && !from.Before(*to) {
		return invalid("to", "The end must be after the start.")
	}
	if to != nil && !to.After(time.Now()) {
		return invalid("to", "The end is already past.")
	}
	return nil
}

// ───────── pauses that belong to no upgrade

type pauseIn struct {
	StageID string     `json:"stageId"`
	Text    string     `json:"text"`
	From    *time.Time `json:"from"`
	To      *time.Time `json:"to"`
}

func (p *Plugin) addPause(r *http.Request, user string) (any, error) {
	team := r.PathValue("team")
	if err := p.inTeam(user, team); err != nil {
		return nil, err
	}
	var in pauseIn
	if err := bind(r, &in); err != nil {
		return nil, err
	}
	text, err := cleanText(in.Text)
	if err != nil {
		return nil, err
	}
	if text == "" {
		return nil, invalid("text", "Say what the pause is for.")
	}
	if err := checkTimes(in.From, in.To); err != nil {
		return nil, err
	}
	n := pause{ID: model.NewId(), StageID: in.StageID, Text: text, From: time.Now().UTC(), To: in.To, UserID: user}
	if in.From != nil {
		n.From = *in.From
	}
	return n, p.pauses(team, func(t *teamDoc) error {
		if !slices.ContainsFunc(t.Flow.Stages, func(s upgradeStage) bool { return s.ID == in.StageID }) {
			return invalid("stageId", "There is no such stage.")
		}
		old := time.Now().Add(-90 * 24 * time.Hour)
		t.Pauses = slices.DeleteFunc(t.Pauses, func(x pause) bool {
			return (x.LiftedAt != nil && x.LiftedAt.Before(old)) || (x.To != nil && x.To.Before(old))
		})
		if len(t.Pauses) >= 200 {
			return conflict("There are already 200 pauses. Lift some first.")
		}
		t.Pauses = append(t.Pauses, n)
		return nil
	})
}

func (p *Plugin) pauses(team string, fn func(*teamDoc) error) error {
	if _, err := p.changeTeam(team, fn); err != nil {
		return err
	}
	p.API.PublishWebSocketEvent("changed", map[string]any{"teamId": team}, &model.WebsocketBroadcast{TeamId: team})
	return nil
}

func (p *Plugin) onePause(r *http.Request, user string, fn func(*pause) error) (any, error) {
	team, id := r.PathValue("team"), r.PathValue("id")
	if err := p.inTeam(user, team); err != nil {
		return nil, err
	}
	var out pause
	return &out, p.pauses(team, func(t *teamDoc) error {
		i := slices.IndexFunc(t.Pauses, func(x pause) bool { return x.ID == id })
		if i < 0 {
			return notFound("That pause")
		}
		if t.Pauses[i].LiftedAt != nil {
			return conflict("That pause is already lifted.")
		}
		if err := fn(&t.Pauses[i]); err != nil {
			return err
		}
		out = t.Pauses[i]
		return nil
	})
}
func (p *Plugin) movePause(r *http.Request, user string) (any, error) {
	var in pauseIn
	if err := bind(r, &in); err != nil {
		return nil, err
	}
	return p.onePause(r, user, func(x *pause) error {
		from := &x.From
		if in.From != nil {
			from = in.From
		}
		if err := checkTimes(from, in.To); err != nil {
			return err
		}
		x.From, x.To = *from, in.To
		return nil
	})
}
func (p *Plugin) liftPause(r *http.Request, user string) (any, error) {
	return p.onePause(r, user, func(x *pause) error {
		now := time.Now().UTC()
		x.LiftedAt = &now
		return nil
	})
}

// ───────── the flow, and what the environments run

func (p *Plugin) saveFlow(r *http.Request, user string) (any, error) {
	team := r.PathValue("team")
	if err := p.inTeam(user, team); err != nil {
		return nil, err
	}
	if !p.isTeamAdmin(user, team) {
		return nil, forbidden("Only a team admin can change the stages and roles.")
	}
	var f upgradeFlow
	if err := bind(r, &f); err != nil {
		return nil, err
	}
	if err := checkFlow(&f); err != nil {
		return nil, err
	}
	for _, role := range f.Roles {
		for _, h := range role.UserIDs {
			if p.inTeam(h, team) != nil {
				return nil, invalid("roles", "Somebody in the role "+role.Name+" is not in this team, or is a guest.")
			}
		}
	}
	if f.ChannelID != "" {
		c, appErr := p.API.GetChannel(f.ChannelID)
		if appErr != nil || c.TeamId != team || c.DeleteAt != 0 || !p.API.HasPermissionToChannel(user, f.ChannelID, model.PermissionCreatePost) {
			return nil, invalid("channelId", "Choose a channel of this team that you can post in.")
		}
	}
	version := f.Version
	if err := p.pauses(team, func(t *teamDoc) error {
		if t.Flow.Version != version {
			return conflict("Somebody else changed the stages meanwhile. Close this, look again and make your change.")
		}
		f.Version = version + 1
		t.Flow = f
		return nil
	}); err != nil {
		return nil, err
	}
	return f, p.resettle(team, "")
}

func checkFlow(f *upgradeFlow) error {
	name := func(field, v string, required bool) error {
		if (required && v == "") || len([]rune(v)) > 60 || strings.ContainsAny(v, "\n\r") {
			return invalid(field, "Give every stage, role, sign-off and pause a name of up to 60 characters.")
		}
		return nil
	}
	clean := func(l []string, field string) ([]string, error) {
		out := []string{}
		for _, v := range l {
			if v = strings.TrimSpace(v); v == "" || slices.Contains(out, v) {
				continue
			}
			if err := name(field, v, true); err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		if len(out) > 40 {
			return nil, invalid(field, "That is more than 40.")
		}
		return out, nil
	}
	var err error
	if f.ApprovedStatuses, err = clean(f.ApprovedStatuses, "approvedStatuses"); err != nil {
		return err
	}
	if len(f.Stages) == 0 || len(f.Stages) > 8 {
		return invalid("stages", "A flow has 1 to 8 stages.")
	}
	if len(f.Roles) > 20 {
		return invalid("roles", "That is more than 20 roles.")
	}
	if f.Roles == nil {
		f.Roles = []upgradeRole{}
	}
	roles := map[string]bool{"": true}
	for i := range f.Roles {
		r := &f.Roles[i]
		if r.Name = strings.TrimSpace(r.Name); roles[r.Name] {
			return invalid("roles", "Every role needs a name of its own.")
		}
		if err := name("roles", r.Name, true); err != nil {
			return err
		}
		if roles[r.Name] = true; len(r.UserIDs) > 50 {
			return invalid("roles", "A role has at most 50 people.")
		}
		if r.UserIDs == nil {
			r.UserIDs = []string{}
		}
	}
	known := func(l ...string) error {
		for _, r := range l {
			if !roles[r] {
				return invalid("roles", fmt.Sprintf("There is no role called %q.", r))
			}
		}
		return nil
	}
	if err := known(f.TicketRole, f.ApprovedRole); err != nil {
		return err
	}
	ids, envs := map[string]bool{}, map[string]bool{}
	for i := range f.Stages {
		st := &f.Stages[i]
		if st.Name, st.PauseName = strings.TrimSpace(st.Name), strings.TrimSpace(st.PauseName); st.PauseName == "" {
			st.PauseName = "PAUSE"
		}
		if !stageIDRe.MatchString(st.ID) || ids[st.ID] {
			return invalid("stages", "Every stage needs an id of its own, in lower case.")
		}
		ids[st.ID] = true
		for _, err := range []error{name("stages", st.Name, true), name("stages", st.PauseName, true), known(st.PauseRole, st.UpgradeRole)} {
			if err != nil {
				return err
			}
		}
		if st.Environments, err = clean(st.Environments, "stages"); err != nil {
			return err
		}
		for _, e := range st.Environments {
			if envs[e] {
				return invalid("stages", e+" is in two stages.")
			}
			envs[e] = true
		}
		if st.Signoffs == nil {
			st.Signoffs = []upgradeSignoff{}
		}
		if len(st.Signoffs) > 5 {
			return invalid("stages", "A stage has at most 5 sign-offs.")
		}
		signs := map[string]bool{}
		for j := range st.Signoffs {
			g := &st.Signoffs[j]
			if g.Name = strings.TrimSpace(g.Name); !stageIDRe.MatchString(g.ID) || signs[g.ID] {
				return invalid("stages", "Every sign-off needs an id of its own, in lower case.")
			}
			signs[g.ID] = true
			if err := name("stages", g.Name, true); err != nil {
				return err
			}
			if err := known(g.Role); err != nil {
				return err
			}
		}
	}
	return nil
}

// report takes what environments run, from a bot in the team or a team admin.
func (p *Plugin) report(r *http.Request, user string) (any, error) {
	team := r.PathValue("team")
	if err := p.inTeam(user, team); err != nil {
		return nil, err
	}
	who, appErr := p.API.GetUser(user)
	if appErr != nil {
		return nil, appErr
	}
	if !who.IsBot && !p.isTeamAdmin(user, team) {
		return nil, forbidden("Only a bot or a team admin can report versions.")
	}
	var in struct {
		Items []struct {
			Environment string   `json:"environment"`
			App         string   `json:"app"`
			Version     string   `json:"version"`
			Versions    []string `json:"versions"`
		} `json:"items"`
	}
	if err := bind(r, &in); err != nil {
		return nil, err
	}
	if len(in.Items) == 0 || len(in.Items) > 500 {
		return nil, invalid("items", "Send 1 to 500 items.")
	}
	now := time.Now().UTC().Truncate(time.Second)
	var items []runningVersion
	for i, x := range in.Items {
		n := runningVersion{Environment: strings.TrimSpace(x.Environment), App: strings.TrimSpace(x.App), Versions: []string{}, ReportedAt: now, ReporterID: user}
		for _, v := range append(x.Versions, x.Version) {
			if v = strings.TrimSpace(v); v == "" || slices.Contains(n.Versions, v) {
				continue
			}
			if !versionRe.MatchString(v) {
				return nil, invalid("items", fmt.Sprintf("Item %d: %q does not look like a version.", i+1, cut(v, 60)))
			}
			n.Versions = append(n.Versions, v)
		}
		if n.Environment == "" || n.App == "" || len(n.Environment) > 60 || len(n.App) > 80 || len(n.Versions) == 0 || len(n.Versions) > 20 {
			return nil, invalid("items", fmt.Sprintf("Item %d needs an environment, an app and a version.", i+1))
		}
		items = append(items, n)
	}
	var apps []string
	if err := p.pauses(team, func(t *teamDoc) error {
		apps = nil
		for _, n := range items {
			i := slices.IndexFunc(t.Running, func(o runningVersion) bool { return o.Environment == n.Environment && strings.EqualFold(o.App, n.App) })
			if i < 0 {
				t.Running = append(t.Running, n)
			} else if slices.Equal(t.Running[i].Versions, n.Versions) {
				t.Running[i].ReportedAt = now
				continue
			} else {
				t.Running[i] = n
			}
			apps = append(apps, strings.ToLower(n.App))
		}
		if len(t.Running) > 2000 {
			return conflict("This team already has 2000 reported versions.")
		}
		return nil
	}); err != nil {
		return nil, err
	}
	changed := len(apps)
	slices.Sort(apps)
	for _, a := range slices.Compact(apps) {
		if err := p.resettle(team, a); err != nil {
			return nil, err
		}
	}
	return map[string]int{"changed": changed}, nil
}
