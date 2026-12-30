// Catch up: one list of everything waiting on me, most pressing first.
package chat

import (
	"cmp"
	"context"
	"slices"
	"time"

	"muster/internal/core"

	"github.com/jackc/pgx/v5"
)

type taskItem struct {
	Type    string     `json:"type"`
	RunID   core.ID    `json:"runId"`
	RunName string     `json:"runName"`
	TaskID  core.ID    `json:"taskId"`
	Title   string     `json:"title"`
	DueAt   *time.Time `json:"dueAt"`
	At      time.Time  `json:"at"`
}
type cardItem struct {
	Type      string    `json:"type"`
	BoardID   core.ID   `json:"boardId"`
	BoardName string    `json:"boardName"`
	CardID    core.ID   `json:"cardId"`
	Title     string    `json:"title"`
	DueOn     *string   `json:"dueOn"`
	At        time.Time `json:"at"`
}
type upgradeItem struct { // an upgrade whose next step is mine
	Type      string    `json:"type"`
	UpgradeID core.ID   `json:"upgradeId"`
	TeamID    core.ID   `json:"teamId"`
	App       string    `json:"app"`
	Label     string    `json:"label"`
	At        time.Time `json:"at"`
	// The step's playbook run, if it has one or its stage names one.
	StepID    string  `json:"stepId"`
	Offer     string  `json:"offer"` // "" | start | running | confirm
	RunID     core.ID `json:"runId"`
	OpenTasks int     `json:"openTasks"`
}
type mentionItem struct {
	Type    string        `json:"type"`
	Reason  string        `json:"reason"`
	Count   int           `json:"count"`
	Message core.Message  `json:"message"`
	Root    *core.Message `json:"root"`
	Channel chanRef       `json:"channel"`
	At      time.Time     `json:"at"`
}
type messageItem struct { // ack and reminder
	Type    string       `json:"type"`
	Message core.Message `json:"message"`
	Channel chanRef      `json:"channel"`
	At      time.Time    `json:"at"`
}

// pending is one catch-up entry before its messages are loaded.
type pending struct {
	tier   int // lower is more pressing
	at     time.Time
	kind   string
	reason string
	count  int
	msg    core.ID
	root   core.ID
	work   any // ready-made task or card item
}

// Each tier has two levels: urgent, then the rest.
const (
	tierAck = iota
	tierDirect
	tierGroup
	tierThread
	tierKeyword
	tierChannel
	tierTask
	tierCard
	tierReminder
)

var reasonTier = map[string]int{"direct": tierDirect, "dm": tierDirect, "group": tierGroup, "thread": tierThread, "keyword": tierKeyword, "here": tierChannel, "channel": tierChannel}

func registerCatchUp(s *messages) {
	s.app.Handle("GET /api/v1/catch-up", s.catchUp)
	s.app.Handle("POST /api/v1/catch-up/done", s.catchUpDone)
}

// pendingItems collects, groups and orders everything waiting on u, without loading message bodies.
func (s *messages) pendingItems(ctx context.Context, u *core.User, ids []core.ID) ([]pending, error) {
	b := &pgx.Batch{} // one trip for all of it
	var out []pending

	// Acknowledgements I owe: messages that asked and addressed me.
	owed := map[core.ID]bool{}
	var mid, root, ch core.ID
	var at time.Time
	var urgent bool
	each(b, []any{&mid, &at, &urgent}, func() error {
		owed[mid] = true
		tier := tierAck*2 + 1
		if urgent {
			tier = tierAck * 2
		}
		out = append(out, pending{tier: tier, at: at, kind: "ack", msg: mid})
		return nil
	}, `SELECT m.id,m.created_at,m.priority='urgent' FROM messages m JOIN mentions n ON n.message_id=m.id AND n.user_id=$1 AND n.reason<>'thread'
		WHERE m.ack_requested AND m.deleted_at IS NULL AND m.created_at>now()-interval '30 days' AND m.channel_id=ANY($2)
		AND NOT EXISTS(SELECT 1 FROM acknowledgements a WHERE a.message_id=m.id AND a.user_id=$1) ORDER BY n.seq DESC LIMIT 200`, u.ID, ids)

	// A reminder about a run task or an upgrade names it in props; the task is on the list itself, so the reminder is left out.
	// Mentions, grouped by thread, or by conversation for direct messages. Rows come newest first.
	var reason string
	var direct bool
	groups := map[core.ID]int{}
	each(b, []any{&mid, &root, &ch, &reason, &at, &direct, &urgent}, func() error {
		if owed[mid] {
			return nil
		}
		key := mid
		switch {
		case !root.IsZero():
			key = root
		case direct:
			key = ch
		}
		tier := reasonTier[reason] * 2
		if !urgent {
			tier++
		}
		i, ok := groups[key]
		if !ok {
			groups[key] = len(out)
			out = append(out, pending{tier: tier, at: at, kind: "mention", reason: reason, count: 1, msg: mid, root: root})
			return nil
		}
		g := &out[i]
		g.count++
		if tier < g.tier { // the group is as pressing as its strongest mention
			g.tier, g.reason = tier, reason
		}
		return nil
	}, `SELECT m.id,m.root_id,m.channel_id,n.reason,m.created_at,c.kind IN ('dm','group'),m.priority='urgent' FROM mentions n
		JOIN messages m ON m.id=n.message_id JOIN channels c ON c.id=m.channel_id
		WHERE n.user_id=$1 AND n.done_at IS NULL AND m.deleted_at IS NULL AND m.channel_id=ANY($2) AND NOT m.props ?| array['taskId','upgradeId'] ORDER BY n.seq DESC LIMIT 500`, u.ID, ids)

	each(b, []any{&mid, &at}, func() error {
		out = append(out, pending{tier: tierReminder * 2, at: at, kind: "reminder", msg: mid})
		return nil
	}, `SELECT m.id,s.remind_at FROM saved_messages s JOIN messages m ON m.id=s.message_id
		WHERE s.user_id=$1 AND s.remind_at<=now() AND m.deleted_at IS NULL AND m.channel_id=ANY($2) ORDER BY s.remind_at DESC LIMIT 100`, u.ID, ids)

	task := taskItem{Type: "task"}
	each(b, []any{&task.RunID, &task.RunName, &task.TaskID, &task.Title, &task.DueAt, &task.At}, func() error {
		v := task
		out = append(out, pending{tier: tierTask * 2, at: v.At, kind: "task", work: v})
		task.DueAt = nil
		return nil
	}, `SELECT r.id,r.name,t.id,t.title,t.due_at,COALESCE(t.due_at,r.started_at) FROM run_tasks t JOIN runs r ON r.id=t.run_id
		WHERE t.assignee_id=$1 AND t.state IN ('open','in_progress') AND r.status='active' AND r.channel_id=ANY($2)
		ORDER BY t.due_at NULLS LAST LIMIT 100`, u.ID, ids)

	// A turn is at the step the line has reached, so what a run offers there can be read in the same query. The rule is
	// withRuns' (internal/work/upgrade_runs.go). Every join is per turn: without one, none of them runs.
	up := upgradeItem{Type: "upgrade"}
	each(b, []any{&up.UpgradeID, &up.TeamID, &up.App, &up.Label, &up.At, &up.StepID, &up.Offer, &up.RunID, &up.OpenTasks}, func() error {
		out = append(out, pending{tier: tierTask * 2, at: up.At, kind: "upgrade", work: up})
		return nil
	}, `SELECT t.upgrade_id,u.team_id,u.app,t.label,GREATEST(t.since,t.starts_at),t.step,
		CASE WHEN r.status='active' THEN 'running' WHEN r.status='finished' THEN 'confirm' WHEN p.id IS NOT NULL THEN 'start' ELSE '' END,r.id,COALESCE(r.open,0)
		FROM upgrade_turns t JOIN upgrades u ON u.id=t.upgrade_id JOIN team_members tm ON tm.team_id=u.team_id AND tm.user_id=$1
		LEFT JOIN upgrade_flows f ON f.team_id=u.team_id AND t.step LIKE 'upgraded:%'
		LEFT JOIN playbooks p ON p.team_id=u.team_id AND p.archived_at IS NULL
			AND p.id::text=jsonb_path_query_first(f.definition,'$.stages[*] ? (@.id == $s).playbookId',jsonb_build_object('s',split_part(t.step,':',2)))#>>'{}'
		LEFT JOIN LATERAL (SELECT r.id,r.status,(SELECT count(*) FROM run_tasks k WHERE k.run_id=r.id AND k.state IN ('open','in_progress')) AS open
			FROM upgrade_runs x JOIN runs r ON r.id=x.run_id WHERE x.upgrade_id=t.upgrade_id AND x.step=t.step AND t.step LIKE 'upgraded:%'
			AND (r.status='active' OR r.finished_at>COALESCE((SELECT max(e.at) FROM upgrade_events e WHERE e.upgrade_id=t.upgrade_id AND e.step=t.step AND e.action IN ('done','undo')),'-infinity'))
			ORDER BY r.status,r.finished_at DESC LIMIT 1) r ON true
		WHERE t.user_id=$1 AND u.ended_at IS NULL AND t.starts_at<=now() ORDER BY 5 LIMIT 100`, u.ID)

	card := cardItem{Type: "card"}
	each(b, []any{&card.BoardID, &card.BoardName, &card.CardID, &card.Title, &card.DueOn, &card.At}, func() error {
		v := card
		out = append(out, pending{tier: tierCard * 2, at: v.At, kind: "card", work: v})
		card.DueOn = nil
		return nil
	}, `SELECT b.id,b.name,c.id,c.title,c.due_on::text,c.due_on::timestamptz FROM cards c JOIN boards b ON b.id=c.board_id
		JOIN team_members tm ON tm.team_id=b.team_id AND tm.user_id=$1
		WHERE c.assignee_id=$1 AND c.done_at IS NULL AND b.archived_at IS NULL AND c.due_on<=current_date+2 AND (b.channel_id IS NULL OR b.channel_id=ANY($2))
		ORDER BY c.due_on LIMIT 100`, u.ID, ids)

	if err := s.app.DB.SendBatch(ctx, b).Close(); err != nil {
		return nil, err
	}

	// Within a tier the newest comes first, except deadlines, where the soonest does.
	slices.SortStableFunc(out, func(a, b pending) int {
		if c := cmp.Compare(a.tier, b.tier); c != 0 || a.work != nil {
			return c
		}
		return b.at.Compare(a.at)
	})
	return out, nil
}

// catchUpCount is the number of entries in the list, for bootstrap.
func catchUpCount(ctx context.Context, app *core.App, u *core.User, readable []core.ID) (int, error) {
	p, err := (&messages{app}).pendingItems(ctx, u, readable)
	return len(p), err
}

type unreadChannel struct {
	ChannelID core.ID       `json:"channelId"`
	Unread    int           `json:"unread"`
	Edited    int           `json:"edited"`
	Latest    *core.Message `json:"latest"`
}

func (s *messages) catchUp(c *core.Ctx) error {
	ctx, u := c.Context(), c.User
	chans, ids, err := readable(ctx, s.app.DB, u)
	if err != nil {
		return err
	}
	list, err := s.pendingItems(ctx, u, ids)
	if err != nil {
		return err
	}
	var want []core.ID
	for _, p := range list {
		if !p.msg.IsZero() {
			want = append(want, p.msg)
		}
		if !p.root.IsZero() {
			want = append(want, p.root)
		}
	}
	// The messages of the list, and in the same trip the channels where others changed what I had read, newest change first.
	b := &pgx.Batch{}
	var msgs []*core.Message
	b.Queue(`SELECT `+msgCols+` FROM messages m WHERE m.id=ANY($1)`, want).Query(func(rows pgx.Rows) (err error) { msgs, err = collectMsgs(rows); return })
	var changed []core.ID
	edited := map[core.ID]int{}
	var ch core.ID
	var n int
	each(b, []any{&ch, &n}, func() error { changed = append(changed, ch); edited[ch] = n; return nil },
		`SELECT cm.channel_id,x.n FROM channel_members cm JOIN channels c ON c.id=cm.channel_id CROSS JOIN LATERAL (SELECT count(*) n,max(position) p FROM (SELECT e.position FROM `+unseenEdits+` ORDER BY e.position DESC LIMIT 20) q) x
		WHERE cm.user_id=$1 AND NOT cm.muted AND NOT cm.hidden AND c.archived_at IS NULL AND c.id=ANY($2) AND x.n>0 ORDER BY x.p DESC LIMIT 100`, u.ID, ids)
	if err := s.app.DB.SendBatch(ctx, b).Close(); err != nil {
		return err
	}

	// Channels with unread messages that are not addressed to me.
	addressed := map[core.ID]bool{}
	for _, m := range msgs {
		addressed[m.ChannelID] = true
	}
	// By channel and place as a pair, as in messages.list: a quiet channel must not cost a walk through all the others.
	latest, err := queryMsgs(ctx, s.app.DB, `SELECT `+msgCols+` FROM channel_members cm JOIN channels c ON c.id=cm.channel_id CROSS JOIN LATERAL
		(SELECT * FROM messages x WHERE (x.channel_id,x.seq)>(c.id,cm.last_read_seq) AND (x.channel_id,x.seq)<=(c.id,9223372036854775807) AND x.user_id<>cm.user_id AND x.kind<>'system' AND x.deleted_at IS NULL
			AND (x.root_id IS NULL OR x.props ? 'broadcast') ORDER BY x.channel_id DESC, x.seq DESC LIMIT 1) m
		WHERE cm.user_id=$1 AND NOT cm.muted AND NOT cm.hidden AND c.archived_at IS NULL AND c.last_seq>cm.last_read_seq AND c.id=ANY($2)
		ORDER BY m.seq DESC LIMIT 100`, u.ID, ids)
	if err != nil {
		return err
	}
	latest = slices.DeleteFunc(latest, func(m *core.Message) bool { return addressed[m.ChannelID] })
	counts := map[core.ID]int{}
	if len(latest) > 0 {
		var chIDs []core.ID
		for _, m := range latest {
			chIDs = append(chIDs, m.ChannelID)
		}
		rows, err := s.app.DB.Query(ctx, `SELECT cm.channel_id,`+unreadSQL+` FROM channel_members cm WHERE cm.user_id=$1 AND cm.channel_id=ANY($2)`, u.ID, chIDs)
		if err != nil {
			return err
		}
		var id core.ID
		var n int
		if _, err := pgx.ForEachRow(rows, []any{&id, &n}, func() error { counts[id] = n; return nil }); err != nil {
			return err
		}
	}

	all := append(append([]*core.Message{}, msgs...), latest...)
	if err := hydrate(ctx, s.app.DB, u.ID, all); err != nil {
		return err
	}
	rf, err := refs(ctx, s.app.DB, u.ID, chans, all)
	if err != nil {
		return err
	}
	byID := map[core.ID]*core.Message{}
	for _, m := range msgs {
		byID[m.ID] = m
	}
	items := []any{}
	for _, p := range list {
		if p.work != nil {
			items = append(items, p.work)
			continue
		}
		m := byID[p.msg]
		if m == nil {
			continue
		}
		if p.kind == "mention" {
			items = append(items, mentionItem{"mention", p.reason, p.count, *m, byID[p.root], rf[m.ChannelID], p.at})
		} else {
			items = append(items, messageItem{p.kind, *m, rf[m.ChannelID], p.at})
		}
	}
	unread := []unreadChannel{}
	for _, m := range latest {
		unread = append(unread, unreadChannel{m.ChannelID, counts[m.ChannelID], edited[m.ChannelID], m})
		delete(edited, m.ChannelID)
	}
	// Then those with only changes. What is new in a channel that has an entry in the list is not counted here either.
	for _, id := range changed {
		if n, ok := edited[id]; ok {
			unread = append(unread, unreadChannel{ChannelID: id, Edited: n})
		}
	}
	users, err := people(ctx, s.app, all)
	if err != nil {
		return err
	}
	return c.OK(map[string]any{"items": items, "channels": unread, "users": users})
}

// catchUpDone clears entries. Naming one message of a grouped entry clears its whole thread or conversation up to the
// newest named message. Owed acknowledgements stay until acknowledged.
func (s *messages) catchUpDone(c *core.Ctx) error {
	var in struct {
		MessageIDs []core.ID `json:"messageIds"`
		All        bool      `json:"all"`
		Undo       bool      `json:"undo"` // put back what the call that cleared these messages cleared
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	if !in.All && len(in.MessageIDs) == 0 {
		return core.BadRequest("Name the messages to clear, or set all to true.")
	}
	ctx := c.Context()
	err := s.publish(ctx, func(tx *core.Tx) error {
		// One call stamps one done_at on everything it clears, so that stamp identifies what to reopen.
		q, args := `WITH back AS (UPDATE mentions n SET done_at=NULL FROM messages m WHERE n.user_id=$1 AND m.id=n.message_id AND n.done_at IN
			(SELECT done_at FROM mentions WHERE user_id=$1 AND message_id=ANY($2) AND done_at>now()-interval '1 day') RETURNING m.channel_id) SELECT DISTINCT channel_id FROM back`, []any{c.User.ID, in.MessageIDs}
		if !in.Undo {
			q, args = `WITH named AS (SELECT m.id,m.seq,m.channel_id,m.root_id,c.kind IN ('dm','group') direct FROM messages m JOIN channels c ON c.id=m.channel_id WHERE m.id=ANY($3)),
			done AS (UPDATE mentions n SET done_at=now() FROM messages m WHERE n.user_id=$1 AND n.done_at IS NULL AND m.id=n.message_id AND ($2 OR EXISTS(
				SELECT 1 FROM named x WHERE n.message_id=x.id OR n.seq<=x.seq AND (x.root_id IS NOT NULL AND m.root_id=x.root_id OR x.root_id IS NULL AND x.direct AND m.channel_id=x.channel_id AND m.root_id IS NULL)))
			RETURNING m.channel_id) SELECT DISTINCT channel_id FROM done`, []any{c.User.ID, in.All, in.MessageIDs}
		}
		touched, err := collectIDs(ctx, tx, q, args...)
		if err != nil {
			return err
		}
		if in.Undo { // reminders this call cleared are due again now
			if _, err := tx.Exec(ctx, `UPDATE saved_messages SET remind_at=reminded_at WHERE user_id=$1 AND remind_at IS NULL AND reminded_at IS NOT NULL AND message_id=ANY($2)`, c.User.ID, in.MessageIDs); err != nil {
				return err
			}
		} else if _, err := tx.Exec(ctx, `UPDATE saved_messages SET remind_at=NULL WHERE user_id=$1 AND remind_at<=now() AND ($2 OR message_id=ANY($3))`, c.User.ID, in.All, in.MessageIDs); err != nil {
			return err
		}
		if err := recount(ctx, tx, c.User.ID, touched); err != nil {
			return err
		}
		return tx.Emit(ctx, core.ToUser(c.User.ID), "catchup.changed", nil)
	})
	if err != nil {
		return err
	}
	return c.NoContent()
}

// recount makes the badges of these channels follow what is still unread and still open, and says so to the person.
func recount(ctx context.Context, tx *core.Tx, user core.ID, channels []core.ID) error {
	if len(channels) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `UPDATE channel_members cm SET mention_count=(SELECT count(*) FROM mentions n JOIN messages m ON m.id=n.message_id
		WHERE n.user_id=$1 AND n.done_at IS NULL AND n.reason<>'thread' AND m.channel_id=cm.channel_id AND n.seq>cm.last_read_seq AND (m.root_id IS NULL OR m.props ? 'broadcast')
		AND NOT (cm.muted AND n.reason IN ('channel','here')))
		FROM channels c WHERE c.id=cm.channel_id AND cm.user_id=$1 AND cm.channel_id=ANY($2) RETURNING cm.channel_id,cm.last_read_seq,cm.mention_count,
		`+unreadSQL, user, channels)
	if err != nil {
		return err
	}
	type read struct {
		ChannelID    core.ID `json:"channelId"`
		Seq          int64   `json:"seq"`
		MentionCount int     `json:"mentionCount"`
		Unread       int     `json:"unread"`
	}
	changed, err := pgx.CollectRows(rows, pgx.RowToStructByPos[read])
	if err != nil {
		return err
	}
	for _, r := range changed {
		if err := tx.Emit(ctx, core.ToUser(user), "channel.read", r); err != nil {
			return err
		}
	}
	return nil
}
