package work

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"idaten/internal/core"

	"github.com/jackc/pgx/v5"
)

// ticketChanged takes in what Jira says about an issue. The Jira cache calls it whenever an issue changed.
func ticketChanged(ctx context.Context, app *core.App, i JiraIssue) {
	s := &upgradeSvc{app}
	rows, err := app.DB.Query(ctx, `UPDATE upgrades SET ticket_title=$2,ticket_status=$3,ticket_category=$4,ticket_updated=$5
		WHERE ticket=$1 AND ended_at IS NULL AND (ticket_updated IS NULL OR ticket_updated<=$5) AND (ticket_title,ticket_status,ticket_category) IS DISTINCT FROM ($2,$3,$4) RETURNING id`, i.Key, i.Summary, i.Status, i.StatusCategory, i.Updated)
	if err == nil {
		var ids []core.ID
		if ids, err = pgx.CollectRows(rows, pgx.RowTo[core.ID]); err == nil {
			err = s.resettle(ctx, ids...)
		}
	}
	if err != nil {
		app.Log.Warn("upgrades: a ticket change was not taken in", "ticket", i.Key, "err", err)
	}
}

// readTickets asks Jira about the tickets of open upgrades, for sites where Jira cannot send webhooks. Each is read with
// the account of whoever linked it.
func (s *upgradeSvc) readTickets(ctx context.Context) error {
	j := jiraFor(s.app)
	if j == nil || j.c.base == "" {
		return nil
	}
	rows, err := s.app.DB.Query(ctx, `SELECT ticket_by,array_agg(DISTINCT ticket) FROM upgrades WHERE ended_at IS NULL AND ticket ~ '^[A-Z]' AND ticket_by IS NOT NULL GROUP BY ticket_by LIMIT 200`)
	if err != nil {
		return err
	}
	type of struct {
		User core.ID
		Keys []string
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[of])
	if err != nil {
		return err
	}
	for _, o := range all {
		u, err := s.app.UserByID(ctx, o.User)
		if err != nil {
			continue
		}
		a, err := j.reader(ctx, u)
		if err != nil {
			continue // not linked, and no service account: nothing to read it with
		}
		got, err := j.refresh(ctx, a, o.Keys)
		if err != nil {
			continue // Jira is down or refused; the last status stays
		}
		for _, i := range got { // also what the cache already knew
			ticketChanged(ctx, s.app, i)
		}
	}
	return nil
}

// ───────── telling people

func (s *upgradeSvc) bot(ctx context.Context) (*core.User, error) { return (&runs{s.app}).bot(ctx) }

func (s *upgradeSvc) name(ctx context.Context, id core.ID) string {
	if u, err := s.app.UserByID(ctx, id); err == nil {
		return u.Name()
	}
	return "Somebody"
}

// say writes what happened after the event `after` in the upgrade's thread, when the team chose a channel for that.
func (s *upgradeSvc) say(ctx context.Context, u *upgradeView, after int64) {
	if s.app.Messages == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	flow, err := s.flow(ctx, s.app.DB, u.TeamID)
	if err != nil || flow.ChannelID.IsZero() {
		return
	}
	// The channel may have been archived, or moved out of the team's reach, since it was chosen.
	var ok bool
	if err := s.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM channels WHERE id=$1 AND (team_id=$2 OR $2=ANY(shared_team_ids)) AND archived_at IS NULL)`, flow.ChannelID, u.TeamID).Scan(&ok); err != nil || !ok {
		return
	}
	bot, err := s.bot(ctx)
	if err != nil {
		s.app.Log.Warn("upgrades: no bot to post with", "err", err)
		return
	}
	target := u.Versions[len(u.Versions)-1]
	props := map[string]any{"upgradeId": u.ID}
	if u.MessageID.IsZero() {
		body := fmt.Sprintf("Upgrade tracked: **%s %s**", u.App, target)
		if u.FromVersion != "" {
			body += ", from " + u.FromVersion
		}
		if len(u.Versions) > 1 {
			body += ", by way of " + strings.Join(u.Versions[:len(u.Versions)-1], ", ")
		}
		if u.Ticket != nil {
			body += ". Ticket: " + u.Ticket.Key
		}
		m, err := s.app.Messages.Post(ctx, bot, core.PostInput{ChannelID: flow.ChannelID, Kind: "run", Body: body, Props: props, ClientID: "upgrade-" + u.ID.String(), SkipAccess: true, Silent: true})
		if err != nil {
			s.app.Log.Warn("upgrades: post failed", "err", err)
			return
		}
		if _, err := s.app.DB.Exec(ctx, `UPDATE upgrades SET message_id=$2 WHERE id=$1 AND message_id IS NULL`, u.ID, m.ID); err != nil {
			s.app.Log.Warn("upgrades: thread not kept", "err", err)
		}
		u.MessageID = m.ID
	}
	var lines []string
	var last int64
	var actor core.ID
	for _, e := range u.Events {
		if e.ID > after && e.Action != "start" {
			lines, last, actor = append(lines, s.line(ctx, u, e)), e.ID, e.UserID
		}
	}
	if len(lines) == 0 {
		return
	}
	if st := u.step(u.CurrentID); st != nil && u.Ended == nil && len(flow.holders(st.Role)) == 0 { // whoever holds the role is told by tellTurns
		lines = append(lines, "Next: "+st.Label+ifText(st.Role != "", ", "+st.Role))
	}
	// When nobody is going to be told of their turn, this is where the thread offers the playbook.
	if st := u.step(u.CurrentID); st != nil && !slices.ContainsFunc(flow.holders(st.Role), func(h core.ID) bool { return h != actor }) {
		if err := s.withRuns(ctx, s.app.DB, nil, flow, map[core.ID][]upgradeEvent{u.ID: u.Events}, u); err != nil {
			s.app.Log.Warn("upgrades: playbook not offered", "err", err)
		} else if st.Offer == "start" {
			lines = append(lines, fmt.Sprintf("Playbook for %s: %s", st.Label, st.Playbook.Name))
			props = map[string]any{"upgradeId": u.ID, "upgradeStep": st.ID}
		}
	}
	if _, err := s.app.Messages.Post(ctx, bot, core.PostInput{ChannelID: flow.ChannelID, RootID: u.MessageID, Kind: "run", Body: strings.Join(lines, "\n"), Props: props, ClientID: fmt.Sprintf("upgrade-%s-%d", u.ID, last), SkipAccess: true, Silent: true}); err != nil {
		s.app.Log.Warn("upgrades: post failed", "err", err)
	}
}
func ifText(ok bool, t string) string {
	if ok {
		return t
	}
	return ""
}

func (s *upgradeSvc) line(ctx context.Context, u *upgradeView, e upgradeEvent) string {
	label := e.Step
	if st := u.step(e.Step); st != nil {
		label = st.Label
	}
	who := s.name(ctx, e.UserID)
	out := ""
	switch e.Action {
	case "saw":
		return fmt.Sprintf("Done: **%s**. %s", label, e.Text)
	case "done":
		out = fmt.Sprintf("%s marked **%s** done%s%s", who, label, ifText(e.Data.For != "", " for the "+e.Data.For), ifText(e.Data.Run != nil, ", after its run"))
		if strings.HasPrefix(e.Step, "pause:") {
			out = fmt.Sprintf("%s set the **%s**%s", who, label, ifText(e.Data.For != "", " for the "+e.Data.For))
			if e.Data.To != nil {
				out += ", until " + e.Data.To.UTC().Format("Mon 2 Jan 15:04 UTC")
			}
		}
	case "run":
		out = fmt.Sprintf("%s started a run for **%s**", who, label)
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
			out = who + " linked " + e.Data.Ticket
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
	return out + ifText(e.Text != "", ": "+e.Text)
}

// tellTurns lets people know that a step waits for them, once, when it starts to. A step inside a planned pause starts
// with the pause. It is on their Catch up either way; with a channel chosen it is also a mention in the upgrade's thread,
// which reaches them by push or email as they have set it.
func (s *upgradeSvc) tellTurns(ctx context.Context) error {
	type due struct {
		User, Upgrade           core.ID
		Username, Label         string
		Message, Channel, Actor core.ID
		Step                    string
		Playbook                *string // of the step's stage, when it can still be started
	}
	var all []due
	err := s.app.Tx(ctx, func(tx *core.Tx) error {
		rows, err := tx.Query(ctx, `WITH t AS (UPDATE upgrade_turns SET told_at=now() WHERE (upgrade_id,user_id) IN
			(SELECT upgrade_id,user_id FROM upgrade_turns WHERE told_at IS NULL AND starts_at<=now() ORDER BY starts_at LIMIT 200 FOR UPDATE SKIP LOCKED) RETURNING user_id,upgrade_id,label,step)
			SELECT t.user_id,u.id,x.username,t.label,u.message_id,m.channel_id,(SELECT e.actor_id FROM upgrade_events e WHERE e.upgrade_id=u.id ORDER BY e.id DESC LIMIT 1),t.step,
			(SELECT p.name FROM upgrade_flows f JOIN playbooks p ON p.team_id=f.team_id AND p.archived_at IS NULL
				AND p.id::text=jsonb_path_query_first(f.definition,'$.stages[*] ? (@.id == $s).playbookId',jsonb_build_object('s',split_part(t.step,':',2)))#>>'{}'
				WHERE f.team_id=u.team_id AND t.step LIKE 'upgraded:%' AND NOT EXISTS(SELECT 1 FROM upgrade_runs x JOIN runs r ON r.id=x.run_id WHERE x.upgrade_id=u.id AND x.step=t.step AND r.status='active'))
			FROM t JOIN upgrades u ON u.id=t.upgrade_id JOIN users x ON x.id=t.user_id LEFT JOIN messages m ON m.id=u.message_id AND m.deleted_at IS NULL
			ORDER BY u.id,x.username`)
		if err != nil {
			return err
		}
		if all, err = pgx.CollectRows(rows, pgx.RowToStructByPos[due]); err != nil {
			return err
		}
		users := make([]core.ID, len(all))
		for i, d := range all {
			users[i] = d.User
		}
		return catchUp(ctx, tx, users...)
	})
	if err != nil || len(all) == 0 || s.app.Messages == nil {
		return err
	}
	type key struct {
		upgrade core.ID
		label   string
	}
	names, first := map[key][]string{}, map[key]due{}
	var order []key
	for _, d := range all {
		if d.Channel.IsZero() || d.User == d.Actor { // whoever just moved the line knows
			continue
		}
		k := key{d.Upgrade, d.Label}
		if _, ok := first[k]; !ok {
			order, first[k] = append(order, k), d
		}
		names[k] = append(names[k], "@"+d.Username)
	}
	if len(order) == 0 {
		return nil
	}
	bot, err := s.bot(ctx)
	if err != nil {
		return err
	}
	for _, k := range order {
		d := first[k]
		body, props := fmt.Sprintf("%s your turn: **%s**", strings.Join(names[k], " "), k.label), map[string]any{"upgradeId": d.Upgrade}
		if d.Playbook != nil {
			body, props["upgradeStep"] = body+". Playbook: "+*d.Playbook, d.Step
		}
		if _, err := s.app.Messages.Post(ctx, bot, core.PostInput{ChannelID: d.Channel, RootID: d.Message, Kind: "run", SkipAccess: true, Props: props, Body: body}); err != nil {
			s.app.Log.Warn("upgrades: turn not posted", "err", err)
		}
	}
	return nil
}
