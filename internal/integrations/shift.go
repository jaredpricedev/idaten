package integrations

import (
	"context"
	"time"

	"idaten/internal/core"

	"github.com/jackc/pgx/v5"
)

// Replay and handover are two views of the same read-only channel snapshot.
// Only include data the viewer can open. In particular, never copy message
// bodies out of event logs, which can outlive a deletion, move or expiry.
type shiftSnapshot struct {
	At        time.Time         `json:"at"`
	Alerts    []shiftAlert      `json:"alerts"`
	Changes   []ownerChange     `json:"changes"`
	Decisions []shiftDecision   `json:"decisions"`
	Work      []shiftWork       `json:"work"`
	Names     map[string]string `json:"names"`
	Limited   bool              `json:"limited"`
}

type shiftAlert struct {
	MessageID  core.ID    `json:"messageId"`
	Title      string     `json:"title"`
	Owner      core.ID    `json:"owner"`
	FiredAt    time.Time  `json:"firedAt"`
	ResolvedAt *time.Time `json:"resolvedAt"`
}

type ownerChange struct {
	MessageID core.ID   `json:"messageId"`
	At        time.Time `json:"at"`
	ActorID   core.ID   `json:"actorId"`
	Action    string    `json:"action"`
	UserID    core.ID   `json:"userId"`
}

type shiftDecision struct {
	MessageID core.ID    `json:"messageId"`
	Text      string     `json:"text"`
	At        time.Time  `json:"at"`
	By        core.ID    `json:"by"`
	Ended     *time.Time `json:"ended"`
}

type shiftWork struct {
	ID       core.ID    `json:"id"`
	ParentID core.ID    `json:"parentId"`
	Kind     string     `json:"kind"`
	Source   string     `json:"source"`
	Title    string     `json:"title"`
	Owner    core.ID    `json:"owner"`
	DueAt    *time.Time `json:"dueAt"`
	DueOn    *string    `json:"dueOn"`
}

func (s *service) shift(c *core.Ctx) error {
	ch, err := c.ParamID("id")
	if err != nil {
		return err
	}
	ctx := c.Context()
	var out shiftSnapshot
	opts := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	err = pgx.BeginTxFunc(ctx, s.app.DB, opts, func(tx pgx.Tx) error {
		if _, err := core.AccessVia(ctx, tx, c.User, ch); err != nil {
			return err
		}
		return out.load(ctx, tx, ch, c.User.ID)
	})
	if err != nil {
		return err
	}
	return c.OK(out)
}

// Each group has its own budget so a rush of resolved alerts cannot crowd
// out firing ones. Surface truncation to both the reviewer and the reader.
func shiftRows[T any](ctx context.Context, tx pgx.Tx, limited *bool, n int, sql string, args ...any) ([]T, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[T])
	if len(items) > n {
		*limited = true
		items = items[:n]
	}
	return items, err
}

func (s *shiftSnapshot) load(ctx context.Context, tx pgx.Tx, ch, viewer core.ID) error {
	if err := tx.QueryRow(ctx, "SELECT now()").Scan(&s.At); err != nil {
		return err
	}
	var messages, people []core.ID
	for _, state := range []string{"firing", "resolved"} {
		// Match listAlerts' definition of a tracked alert. Require the
		// message to still be in this channel before reading its title.
		alerts, err := shiftRows[shiftAlert](ctx, tx, &s.Limited, 100, `
			SELECT a.message_id, left(coalesce(m.props->'attachments'->0->>'title', ''), 240), a.owner_id, a.fired_at, a.resolved_at
			FROM alerts a JOIN messages m ON m.id=a.message_id AND m.channel_id=a.channel_id
			WHERE a.channel_id=$1 AND a.state=$2 AND m.deleted_at IS NULL AND m.burn_seconds IS NULL
			  AND NOT (m.props ? 'dataRemoved')
			  AND (a.state='resolved' OR EXISTS (SELECT FROM webhook_alerts w WHERE w.message_id=a.message_id))
			ORDER BY a.fired_at DESC,a.message_id LIMIT 101`, ch, state)
		if err != nil {
			return err
		}
		s.Alerts = append(s.Alerts, alerts...)
		for _, a := range alerts {
			messages = append(messages, a.MessageID)
			people = append(people, a.Owner)
		}
	}
	if s.Alerts == nil {
		s.Alerts = []shiftAlert{}
	}
	var err error
	s.Changes, err = shiftRows[ownerChange](ctx, tx, &s.Limited, 500, `
		SELECT message_id,at,actor_id,action,user_id FROM alert_events
		WHERE message_id=ANY($1) ORDER BY at DESC,id DESC LIMIT 501`, messages)
	if err != nil {
		return err
	}
	for _, x := range s.Changes {
		people = append(people, x.ActorID, x.UserID)
	}

	s.Decisions, err = shiftRows[shiftDecision](ctx, tx, &s.Limited, 100, `
		SELECT id,CASE WHEN length(body)>400 THEN left(body,399)||'…' ELSE body END, (props->'mark'->>'at')::timestamptz,
		       (props->'mark'->>'by')::uuid, (props->'mark'->>'ended')::timestamptz
		FROM messages WHERE channel_id=$1 AND deleted_at IS NULL AND burn_seconds IS NULL
		  AND props ? 'mark' AND props->'mark'->>'kind'='decision' AND NOT (props ? 'dataRemoved')
		ORDER BY coalesce(props->'mark'->>'ended',props->'mark'->>'at') DESC, seq DESC LIMIT 101`, ch)
	if err != nil {
		return err
	}
	for _, x := range s.Decisions {
		people = append(people, x.By)
	}

	// Active run tasks inherit their run channel's access. A local board
	// also requires membership of its owning (possibly different) team.
	s.Work, err = shiftRows[shiftWork](ctx, tx, &s.Limited, 100, `
		SELECT * FROM (
			SELECT t.id,r.id AS parent,'task' AS kind,left(r.name,180),left(t.title,300),t.assignee_id,t.due_at,NULL::text AS due_on
			FROM run_tasks t JOIN runs r ON r.id=t.run_id
			WHERE r.channel_id=$1 AND r.status='active' AND t.state IN ('open','in_progress')
			UNION ALL
			SELECT c.id,b.id,'card',left(b.name,180),left(c.title,300),c.assignee_id,NULL::timestamptz,to_char(c.due_on,'YYYY-MM-DD')
			FROM cards c JOIN boards b ON b.id=c.board_id
			JOIN team_members m ON m.team_id=b.team_id AND m.user_id=$2
			JOIN teams tm ON tm.id=m.team_id AND tm.archived_at IS NULL
			WHERE b.channel_id=$1 AND b.archived_at IS NULL AND b.kind='local' AND c.done_at IS NULL
		) w ORDER BY coalesce(due_at,due_on::date::timestamptz) NULLS LAST, id LIMIT 101`, ch, viewer)
	if err != nil {
		return err
	}
	for _, x := range s.Work {
		people = append(people, x.Owner)
	}
	s.Names = map[string]string{}
	rows, err := tx.Query(ctx, `SELECT id,coalesce(nullif(display_name,''),username) FROM users WHERE id=ANY($1)`, people)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id core.ID
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return err
		}
		s.Names[id.String()] = name
	}
	return rows.Err()
}
