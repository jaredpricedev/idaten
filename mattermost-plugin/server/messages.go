package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
)

// plain keeps words that people typed from calling anybody: the bot's posts would otherwise notify @channel for them.
func plain(s string) string { return strings.ReplaceAll(s, "@", "@\u200b") }

func (p *Plugin) userName(id string) string {
	if u, err := p.API.GetUser(id); err == nil {
		return u.GetDisplayName(model.ShowNicknameFullName)
	}
	return "Somebody"
}

func (p *Plugin) post(channel, root, text, upgrade string) *model.Post {
	x := &model.Post{UserId: p.botID, ChannelId: channel, RootId: root, Message: text}
	x.AddProp("upgradeId", upgrade)
	out, err := p.API.CreatePost(x)
	if err != nil {
		p.API.LogWarn("upgrade update not posted", "channel", channel, "err", err.Error())
		return nil
	}
	return out
}

// thread says where updates of a team go, if it chose a channel and that still stands.
func (p *Plugin) thread(t *teamDoc, team string) string {
	if t.Flow.ChannelID == "" {
		return ""
	}
	if c, err := p.API.GetChannel(t.Flow.ChannelID); err != nil || c.DeleteAt != 0 || c.TeamId != team {
		return ""
	}
	return t.Flow.ChannelID
}

// say writes what happened after the event `after` in the upgrade's thread.
func (p *Plugin) say(u *upgradeDoc, t *teamDoc, after int64) {
	channel := p.thread(t, u.TeamID)
	if channel == "" {
		return
	}
	v, _ := u.view(t, time.Now())
	root := u.PostID
	if root != "" {
		if old, err := p.API.GetPost(root); err != nil || old.DeleteAt != 0 || old.ChannelId != channel {
			root = "" // deleted, or the team chose another channel: a new thread
		}
	}
	var lines []string
	for _, e := range u.Events {
		if e.ID > after && e.Action != "start" {
			lines = append(lines, p.line(v, e))
		}
	}
	if len(lines) == 0 && (root != "" || after > 0) {
		return
	}
	if root == "" {
		body := fmt.Sprintf("Upgrade tracked: **%s %s**", plain(u.App), v.Versions[len(v.Versions)-1])
		if u.FromVersion != "" {
			body += ", from " + u.FromVersion
		}
		if len(v.Versions) > 1 {
			body += ", by way of " + strings.Join(v.Versions[:len(v.Versions)-1], ", ")
		}
		if v.Ticket != nil {
			body += ". Ticket: " + p.ticketLink(v.Ticket.Key)
		}
		x := p.post(channel, "", body, u.ID)
		if x == nil {
			return
		}
		had := u.PostID
		if kept, err := change(p, upgradeKVKey(u.ID), nil, func(d *upgradeDoc) error {
			if d.PostID == had {
				d.PostID = x.Id
			}
			return nil
		}); err != nil || kept.PostID != x.Id { // somebody else opened the thread at the same moment
			_ = p.API.DeletePost(x.Id)
			if err != nil {
				return
			}
			x.Id = kept.PostID
		}
		root = x.Id
		u.PostID = root
	}
	if len(lines) == 0 {
		return
	}
	if st := v.step(v.CurrentID); st != nil && v.Ended == nil && len(t.Flow.holders(st.Role)) == 0 { // whoever holds the role is told by tellTurns
		next := "Next: " + plain(st.Label)
		if st.Role != "" {
			next += ", " + plain(st.Role)
		}
		lines = append(lines, next)
	}
	p.post(channel, root, strings.Join(lines, "\n"), u.ID)
}

func (p *Plugin) ticketLink(k string) string {
	if base := p.config().jiraBase(); base != "" && jiraKeyRe.MatchString(k) {
		return fmt.Sprintf("[%s](%s/browse/%s)", k, base, k)
	}
	return plain(k)
}

func (p *Plugin) line(u *upgradeView, e upgradeEvent) string {
	label := e.Step
	if st := u.step(e.Step); st != nil {
		label = st.Label
	}
	label = plain(label)
	role := ""
	if e.Data.For != "" {
		role = " for the " + plain(e.Data.For)
	}
	who := "The plugin"
	if e.UserID != "" {
		who = plain(p.userName(e.UserID))
	}
	out := ""
	switch e.Action {
	case "saw":
		return fmt.Sprintf("Done: **%s**. %s", label, plain(e.Text))
	case "done":
		out = fmt.Sprintf("%s marked **%s** done%s", who, label, role)
		if strings.HasPrefix(e.Step, "pause:") {
			out = fmt.Sprintf("%s set the **%s**%s", who, label, role)
			if e.Data.To != nil {
				out += ", until " + e.Data.To.UTC().Format("Mon 2 Jan 15:04 UTC")
			}
		}
	case "undo":
		out = fmt.Sprintf("%s took back **%s**", who, label)
	case "lift":
		out = fmt.Sprintf("%s lifted the **%s**", who, label)
	case "blocked":
		out = fmt.Sprintf("%s says **%s** waits", who, label)
	case "unblocked":
		out = who + " says it no longer waits"
	case "ticket":
		out = who + " removed the ticket"
		if e.Data.Ticket != "" {
			out = who + " linked " + p.ticketLink(e.Data.Ticket)
		}
	case "path":
		out = who + " changed the path: " + strings.Join(e.Data.Versions, ", ")
	case "finish":
		out = who + " finished it"
	case "cancel":
		out = who + " stopped tracking it"
	case "reopen":
		out = who + " opened it again"
	}
	if e.Text != "" {
		out += ": " + plain(e.Text)
	}
	return out
}

// tellTurns lets people know that a step waits for them, once. A step inside a planned pause starts with the pause.
// With a thread it is a mention there; for people who are not in that channel, and without a thread, it is a direct message.
func (p *Plugin) tellTurns() {
	p.eachTeam(func(team string, t *teamDoc) {
		channel := p.thread(t, team)
		for _, o := range t.Open {
			u, err := p.upgrade(o.ID)
			if err != nil {
				continue
			}
			now := time.Now()
			waits := func(x turn) bool { return !x.Told && (x.Starts == nil || !x.Starts.After(now)) }
			any := false
			for _, x := range u.Turns {
				any = any || waits(x)
			}
			if !any {
				continue
			}
			var tell map[string]turn
			if u, err = change(p, upgradeKVKey(o.ID), nil, func(d *upgradeDoc) error {
				tell = map[string]turn{}
				for h, x := range d.Turns {
					if waits(x) {
						tell[h] = x
						x.Told = true
						d.Turns[h] = x
					}
				}
				return nil
			}); err != nil {
				p.API.LogWarn("turns not claimed", "upgrade", o.ID, "err", err.Error())
				continue
			}
			mentions, order := map[string][]string{}, []string{}
			for h, x := range tell {
				who, appErr := p.API.GetUser(h)
				if appErr != nil || who.DeleteAt != 0 {
					continue
				}
				if channel != "" && u.PostID != "" {
					if _, appErr := p.API.GetChannelMember(channel, h); appErr == nil {
						if mentions[x.Label] == nil {
							order = append(order, x.Label)
						}
						mentions[x.Label] = append(mentions[x.Label], "@"+who.Username)
						continue
					}
				}
				dm, appErr := p.API.GetDirectChannel(h, p.botID)
				if appErr != nil {
					p.API.LogWarn("no direct channel", "err", appErr.Error())
					continue
				}
				p.post(dm.Id, "", fmt.Sprintf("Your turn on the upgrade to **%s %s**: **%s**", plain(u.App), o.Target, plain(x.Label)), u.ID)
			}
			for _, label := range order {
				p.post(channel, u.PostID, fmt.Sprintf("%s your turn: **%s**", strings.Join(mentions[label], " "), plain(label)), u.ID)
			}
		}
	})
}

func (p *Plugin) eachTeam(fn func(string, *teamDoc)) {
	teams, _, err := load[[]string](p, teamsKey)
	if err != nil {
		p.API.LogWarn("teams not read", "err", err.Error())
	}
	if teams == nil {
		return
	}
	for _, id := range *teams {
		t, err := p.team(id)
		if err != nil {
			p.API.LogWarn("team not read", "team", id, "err", err.Error())
			continue
		}
		fn(id, t)
	}
}
