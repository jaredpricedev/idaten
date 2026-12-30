package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
)

// The commands answer in text, for Mattermost's phone apps, which do not show the panel.

func commands() []*model.Command {
	up := model.NewAutocompleteData("upgrade", "[track|done]", "Where upgrades are, and whose turn it is")
	up.AddCommand(model.NewAutocompleteData("track", "GitLab 18.2.0 18.5.0 from 17.11.4 ticket OPS-120", "Track an upgrade. List required stops before the target"))
	up.AddCommand(model.NewAutocompleteData("done", "[app] [note]", "Mark the next step of an upgrade done"))
	return []*model.Command{
		{Trigger: "upgrade", AutoComplete: true, AutoCompleteDesc: "Where upgrades are, and whose turn it is", AutoCompleteHint: "[track|done]", AutocompleteData: up},
		{Trigger: "ticket", AutoComplete: true, AutoCompleteDesc: "Your open Jira tickets, or one ticket", AutoCompleteHint: "[OPS-120]", AutocompleteData: model.NewAutocompleteData("ticket", "[OPS-120]", "Your open Jira tickets, or one ticket")},
	}
}

func (p *Plugin) ExecuteCommand(_ *plugin.Context, a *model.CommandArgs) (*model.CommandResponse, *model.AppError) {
	f := strings.Fields(a.Command)
	var text string
	var err error
	switch strings.ToLower(f[0]) {
	case "/upgrade":
		text, err = p.upgradeCommand(a.UserId, a.TeamId, f[1:])
	case "/ticket":
		text, err = p.ticketCommand(a.UserId, f[1:])
	}
	if err != nil {
		var e *apiError
		if text = "Something went wrong on the server. A system admin can find it in the log."; errors.As(err, &e) {
			text = e.Msg
		} else {
			p.API.LogError("command failed", "err", err.Error())
		}
	}
	return &model.CommandResponse{ResponseType: model.CommandResponseTypeEphemeral, Text: text}, nil
}

func (p *Plugin) upgradeCommand(user, team string, f []string) (string, error) {
	if err := p.inTeam(user, team); err != nil {
		return "", err
	}
	if len(f) == 0 || f[0] == "list" {
		b, err := p.board(team, false)
		if err != nil {
			return "", err
		}
		if len(b.Upgrades) == 0 {
			return "No upgrades are tracked. Start one with `/upgrade track GitLab 18.5.0`.", nil
		}
		var out []string
		for _, u := range b.Upgrades {
			out = append(out, "* "+p.summary(u, &b.Flow))
		}
		return strings.Join(out, "\n"), nil
	}
	switch f[0] {
	case "track":
		var in newUpgrade
		var app []string
		for i := 1; i < len(f); i++ {
			w := strings.Trim(f[i], ",")
			switch {
			case strings.EqualFold(w, "from") && i+1 < len(f) && len(app) > 0:
				i++
				in.FromVersion = f[i]
			case strings.EqualFold(w, "ticket") && i+1 < len(f) && len(app) > 0:
				i++
				in.Ticket = f[i]
			case len(in.Versions) == 0 && !versionRe.MatchString(w):
				app = append(app, w)
			default:
				in.Versions = append(in.Versions, w)
			}
		}
		in.App = strings.Join(app, " ")
		if in.App == "" || len(in.Versions) == 0 {
			return "Write the app and its versions, such as `/upgrade track GitLab 18.2.0 18.5.0 from 17.11.4 ticket OPS-120`.", nil
		}
		u, err := p.start(team, user, in)
		if err != nil {
			return "", err
		}
		t, err := p.team(team)
		if err != nil {
			return "", err
		}
		return "Tracking " + p.summary(u, &t.Flow), nil
	case "done":
		t, err := p.team(team)
		if err != nil {
			return "", err
		}
		rest := strings.Join(f[1:], " ")
		var hits []openRef
		for _, o := range t.Open {
			if len(rest) >= len(o.App) && strings.EqualFold(rest[:len(o.App)], o.App) && (len(rest) == len(o.App) || rest[len(o.App)] == ' ') {
				hits = append(hits, o)
			}
		}
		if len(hits) != 1 {
			if len(hits) > 1 {
				return "Several upgrades of that app are open. Mark this one in the Upgrades panel.", nil
			}
			return "Name the app of an open upgrade, such as `/upgrade done GitLab`. `/upgrade` lists them.", nil
		}
		d, err := p.upgrade(hits[0].ID)
		if err != nil {
			return "", err
		}
		u, _ := d.view(t, time.Now())
		if u.CurrentID == "" {
			return "Every step of that upgrade is already past.", nil
		}
		label := u.step(u.CurrentID).Label
		if u, err = p.act(d.ID, user, actIn{Action: "done", Step: u.CurrentID, Text: strings.TrimSpace(rest[len(hits[0].App):])}); err != nil {
			return "", err
		}
		return fmt.Sprintf("Marked **%s** done.\n%s", plain(label), p.summary(u, &t.Flow)), nil
	}
	return "Use `/upgrade`, `/upgrade track` or `/upgrade done`.", nil
}

func (p *Plugin) summary(u *upgradeView, flow *upgradeFlow) string {
	out := fmt.Sprintf("**%s %s**", plain(u.App), u.Versions[len(u.Versions)-1])
	if u.Ticket != nil {
		out += " (" + p.ticketLink(u.Ticket.Key) + ")"
	}
	st := u.step(u.CurrentID)
	if st == nil {
		return out + ": every step is past"
	}
	out += ": next is " + plain(st.Label)
	if st.Role != "" {
		out += ", " + plain(st.Role)
	}
	var who []string
	for _, h := range flow.holders(st.Role) {
		who = append(who, plain(p.userName(h)))
	}
	if len(who) > 0 {
		out += " (" + strings.Join(who, ", ") + ")"
	}
	if u.Blocked != nil {
		out += ". Waiting for: " + plain(u.Blocked.Text)
	}
	return out
}

func (p *Plugin) ticketCommand(user string, f []string) (string, error) {
	ctx, stop := context.WithTimeout(context.Background(), 12*time.Second)
	defer stop()
	if len(f) == 0 {
		l, err := p.search(ctx, user, "assignee = currentUser() AND resolution = Unresolved ORDER BY updated DESC")
		if err != nil {
			return "", linkHint(err)
		}
		if len(l) == 0 {
			return "No open tickets are assigned to you.", nil
		}
		var out []string
		for _, i := range l {
			out = append(out, fmt.Sprintf("* [%s](%s) %s, %s", i.Key, i.URL, plain(i.Summary), i.Status))
		}
		return strings.Join(out, "\n"), nil
	}
	k := strings.ToUpper(f[0])
	if !jiraKeyRe.MatchString(k) {
		return "Write a Jira key, such as `/ticket OPS-120`.", nil
	}
	i, err := p.issue(ctx, user, k)
	if err != nil {
		return "", linkHint(err)
	}
	who := i.Assignee
	if who == "" {
		who = "nobody"
	}
	return fmt.Sprintf("[%s](%s) **%s**\n%s, assigned to %s", i.Key, i.URL, plain(i.Summary), i.Status, plain(who)), nil
}

func linkHint(err error) error {
	var e *apiError
	if errors.As(err, &e) && e.Code == "jira_not_linked" {
		return &apiError{Status: e.Status, Code: e.Code, Msg: e.Msg + " Open the Upgrades and tickets panel in the web or desktop app to do that."}
	}
	return err
}
