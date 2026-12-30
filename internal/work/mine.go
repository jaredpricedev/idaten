package work

import (
	"github.com/jackc/pgx/v5"

	"muster/internal/core"
)

type myTask struct {
	Task    runTask `json:"task"`
	RunID   core.ID `json:"runId"`
	RunName string  `json:"runName"`
}

type myCard struct {
	Card      card   `json:"card"`
	BoardName string `json:"boardName"`
	Column    string `json:"column"`
}

// mine is every open task and card with the caller's name on it, in one trip. Jira issues are not here: they are read
// from Jira as the person, and upgrade steps are part of Catch up.
func mine(app *core.App) func(*core.Ctx) error {
	// The rule of CanRead, for a channel c that may be missing: a member, or anyone but a guest when it is public, in a
	// team that has the channel. The access rule on the channel follows in Go.
	const sees = `(EXISTS(SELECT 1 FROM channel_members m WHERE m.channel_id=c.id AND m.user_id=$1) OR (c.kind='public' AND NOT $2))
		AND EXISTS(SELECT 1 FROM team_members t WHERE t.user_id=$1 AND ` + core.TeamHas + `)`
	return func(c *core.Ctx) error {
		tasks, cards := []myTask{}, []myCard{}
		var pol *core.Policy
		b := &pgx.Batch{}
		t := &runTask{}
		m := myTask{}
		b.Queue(`SELECT r.id,r.name,c.access_policy,k.id,k.checklist,k.position,k.title,k.description,k.command,k.assignee_id,k.due_at,k.state,k.changed_by,k.changed_at
			FROM run_tasks k JOIN runs r ON r.id=k.run_id JOIN channels c ON c.id=r.channel_id
			WHERE k.assignee_id=$1 AND k.state IN ('open','in_progress') AND r.status='active' AND `+sees+` ORDER BY k.due_at NULLS LAST,k.id LIMIT 500`, c.User.ID, c.User.IsGuest).
			Query(func(rows pgx.Rows) error {
				for rows.Next() {
					*t, pol = runTask{}, nil
					if err := rows.Scan(append([]any{&m.RunID, &m.RunName, &pol}, t.dest()...)...); err != nil {
						return err
					}
					if pol.Allows(c.User.Attributes) {
						tasks = append(tasks, myTask{*t, m.RunID, m.RunName})
					}
				}
				return rows.Err()
			})
		b.Queue(`SELECT b.name,COALESCE((SELECT x->>'name' FROM jsonb_array_elements(b.columns) x WHERE x->>'id'=k.column_id),''),c.access_policy,
			k.id,k.board_id,k.column_id,k.position,k.title,k.body,k.assignee_id,k.due_on::text,k.labels,k.jira_key,k.message_id,k.done_at,k.version
			FROM cards k JOIN boards b ON b.id=k.board_id LEFT JOIN channels c ON c.id=b.channel_id
			WHERE k.assignee_id=$1 AND k.done_at IS NULL AND b.kind='local' AND b.archived_at IS NULL
			AND EXISTS(SELECT 1 FROM team_members x WHERE x.user_id=$1 AND x.team_id=b.team_id) AND (b.channel_id IS NULL AND NOT $2 OR `+sees+`)
			ORDER BY k.due_on NULLS LAST,k.id LIMIT 500`, c.User.ID, c.User.IsGuest).
			Query(func(rows pgx.Rows) error {
				for rows.Next() {
					var x myCard
					pol = nil
					if err := rows.Scan(append([]any{&x.BoardName, &x.Column, &pol}, x.Card.dest()...)...); err != nil {
						return err
					}
					if pol.Allows(c.User.Attributes) {
						cards = append(cards, x)
					}
				}
				return rows.Err()
			})
		if err := app.DB.SendBatch(c.Context(), b).Close(); err != nil {
			return err
		}
		return c.OK(map[string]any{"tasks": tasks, "cards": cards})
	}
}
