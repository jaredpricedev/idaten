package work

// Jira boards. Everything is read with the viewer's own token: a board's JQL must never become a way to read issues
// through someone else's permissions. The cards table holds only the issue key, so card ids are stable.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"muster/internal/core"

	"github.com/jackc/pgx/v5"
)

const boardFresh = 20 * time.Second

// columnFor finds the column that lists the issue's status, and otherwise one that fits its category, so nothing is hidden.
func (b *board) columnFor(i JiraIssue) string {
	for _, c := range b.Columns {
		if slices.ContainsFunc(c.Statuses, func(s string) bool { return strings.EqualFold(s, i.Status) }) {
			return c.ID
		}
	}
	last := len(b.Columns) - 1
	switch i.StatusCategory {
	case "done":
		for _, c := range b.Columns {
			if c.Done {
				return c.ID
			}
		}
		return b.Columns[last].ID
	case "in_progress":
		if last > 0 {
			return b.Columns[1].ID
		}
	}
	return b.Columns[0].ID
}

// boardIssues runs the board's search for one viewer, or uses the last answer when it is recent or Jira is down.
func (h *boards) boardIssues(ctx context.Context, s *jiraSvc, a *jiraActor, b *board) ([]JiraIssue, error) {
	var keys []string
	var age float64
	err := h.app.DB.QueryRow(ctx, `SELECT keys,extract(epoch FROM now()-fetched_at)::float8 FROM jira_board_cache WHERE board_id=$1 AND viewer=$2`, b.ID, a.viewer).Scan(&keys, &age)
	cached := err == nil
	if err != nil && !core.IsNoRows(err) {
		return nil, err
	}
	if cached && age < boardFresh.Seconds() {
		return s.cards(ctx, a, keys)
	}
	raws, err := s.search(ctx, a, b.JQL, 300, s.wanted(ctx, a), false)
	var issues []JiraIssue
	if err == nil {
		issues, err = s.toIssues(ctx, a, raws)
	}
	var e *jiraErr
	switch {
	case errors.Is(err, errJiraDown) && cached && age < jiraOutage.Seconds():
		have, err := s.cached(ctx, a.viewer, keys)
		if err != nil {
			return nil, err
		}
		out := []JiraIssue{}
		for _, k := range keys {
			if c, ok := have[k]; ok && c.granted < jiraOutage {
				c.issue.Stale = true
				out = append(out, c.issue)
			}
		}
		return out, nil
	case errors.As(err, &e) && e.Status == 400:
		return nil, core.Invalid("jql", "Jira cannot run this board's search: "+e.text())
	case err != nil:
		return nil, jiraHuman(err)
	}
	keys = make([]string, len(issues))
	for n, i := range issues {
		keys[n] = i.Key
	}
	_, err = h.app.DB.Exec(ctx, `INSERT INTO jira_board_cache(board_id,viewer,keys) VALUES($1,$2,$3) ON CONFLICT(board_id,viewer) DO UPDATE SET keys=$3,fetched_at=now()`, b.ID, a.viewer, keys)
	return issues, err
}

func (h *boards) jiraActor(ctx context.Context, u *core.User) (*jiraSvc, *jiraActor, error) {
	s := jiraFor(h.app)
	if s == nil || s.c.base == "" {
		return nil, nil, errJiraOff
	}
	a, err := s.own(ctx, u.ID)
	return s, a, err
}

// issueCards gives each issue its card row and builds the card the viewer sees.
func (h *boards) issueCards(ctx context.Context, b *board, issues []JiraIssue) ([]card, error) {
	keys := make([]string, len(issues))
	users := []string{}
	for n, i := range issues {
		keys[n] = i.Key
		if i.Assignee != "" {
			users = append(users, i.Assignee)
		}
	}
	rows := map[string]card{}
	err := h.app.Tx(ctx, func(tx *core.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM boards WHERE id=$1 FOR UPDATE`, b.ID); err != nil {
			return err
		}
		have, err := tx.Query(ctx, `SELECT `+cardCols+` FROM cards WHERE board_id=$1 AND jira_key=ANY($2)`, b.ID, keys)
		if err != nil {
			return err
		}
		all, err := pgx.CollectRows(have, func(r pgx.CollectableRow) (k card, err error) { err = r.Scan(k.dest()...); return })
		if err != nil {
			return err
		}
		for _, k := range all {
			rows[*k.JiraKey] = k
		}
		for _, i := range issues {
			done := i.StatusCategory == "done"
			k, ok := rows[i.Key]
			if !ok {
				k = card{ID: core.NewID(), Version: 1}
				if _, err := tx.Exec(ctx, `INSERT INTO cards(id,board_id,column_id,position,title,jira_key,done_at) VALUES($1,$2,$3,0,'',$4,CASE WHEN $5 THEN now() END)`, k.ID, b.ID, b.columnFor(i), i.Key, done); err != nil {
					return err
				}
				rows[i.Key] = k
			} else if done != (k.DoneAt != nil) {
				if _, err := tx.Exec(ctx, `UPDATE cards SET done_at=CASE WHEN $2 THEN now() END WHERE id=$1`, k.ID, done); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	people := map[string]core.ID{}
	found, err := h.app.DB.Query(ctx, `SELECT a.jira_username,a.user_id FROM jira_accounts a JOIN team_members m ON m.user_id=a.user_id AND m.team_id=$1 WHERE a.jira_username=ANY($2)`, b.TeamID, users)
	if err != nil {
		return nil, err
	}
	var name string
	var id core.ID
	if _, err := pgx.ForEachRow(found, []any{&name, &id}, func() error { people[name] = id; return nil }); err != nil {
		return nil, err
	}
	out := make([]card, 0, len(issues))
	for n, i := range issues {
		k := rows[i.Key]
		v := card{ID: k.ID, BoardID: b.ID, ColumnID: b.columnFor(i), Position: float64(n+1) * 1000, Title: i.Summary, AssigneeID: people[i.Assignee],
			DueOn: i.DueDate, Labels: i.Labels, JiraKey: &i.Key, Jira: &i, Version: k.Version}
		if i.StatusCategory == "done" {
			v.DoneAt = &i.Updated
		}
		out = append(out, v)
	}
	return out, nil
}

func (h *boards) jiraCards(ctx context.Context, u *core.User, b *board) ([]card, error) {
	s, a, err := h.jiraActor(ctx, u)
	if err != nil {
		return nil, err
	}
	issues, err := h.boardIssues(ctx, s, a, b)
	if err != nil {
		return nil, err
	}
	cards, err := h.issueCards(ctx, b, issues)
	b.OpenCount = 0
	for _, k := range cards {
		if k.DoneAt == nil {
			b.OpenCount++
		}
	}
	return cards, err
}

// moveIssue runs the transition that takes the issue to one of the column's statuses.
func (h *boards) moveIssue(c *core.Ctx, b *board, k *card, column string) error {
	ctx := c.Context()
	col := b.column(column)
	if col == nil {
		return core.Invalid("columnId", "That column is not on this board.")
	}
	if k.JiraKey == nil {
		return core.NotFound("That card")
	}
	key := *k.JiraKey
	s, a, err := h.jiraActor(ctx, c.User)
	if err != nil {
		return err
	}
	got, err := s.refresh(ctx, a, []string{key})
	if err != nil {
		return jiraHuman(err)
	}
	issue, ok := got[key]
	if !ok {
		return core.NotFound("That card")
	}
	wants := func(status string) bool {
		return slices.ContainsFunc(col.Statuses, func(x string) bool { return strings.EqualFold(x, status) })
	}
	answer := func(i JiraIssue) error {
		cards, err := h.issueCards(ctx, b, []JiraIssue{i})
		if err != nil {
			return err
		}
		return c.OK(cards[0])
	}
	if wants(issue.Status) {
		return answer(issue) // the order within a column is Jira's
	}
	if len(col.Statuses) == 0 {
		return core.Conflict("The column %s has no Jira status. Add one in the board's settings.", col.Name)
	}
	ts, err := s.transitions(ctx, a, key)
	if err != nil {
		return jiraHuman(err)
	}
	var pick *jiraTransitionJSON
	for n := range ts {
		if !wants(ts[n].To.Name) {
			continue
		}
		if pick == nil {
			pick = &ts[n]
		}
		if len(ts[n].view().RequiredFields) == 0 {
			pick = &ts[n]
			break
		}
	}
	if pick == nil {
		return core.Conflict("Jira's workflow has no step for you from %s to %s on %s. Open the issue to see the moves it allows.", issue.Status, col.Name, key)
	}
	if t := pick.view(); len(t.RequiredFields) > 0 {
		names := map[string]string{}
		var list []string
		for _, f := range t.RequiredFields {
			names[f.ID] = f.Name + " is required."
			list = append(list, f.Name)
		}
		// The transition goes with the error so the interface can ask for the fields and send them to the transition route.
		return c.JSON(409, map[string]any{"error": &core.Error{Code: "needs_fields", Msg: "Jira needs " + strings.Join(list, ", ") + " to move " + key + " to " + t.To + ".", Fields: names},
			"key": key, "transition": t})
	}
	if err := s.runTransition(ctx, a, key, *pick, nil); err != nil {
		return err
	}
	h.app.Audit(c, "jira.issue.transition", "jira_issue", key, map[string]any{"key": key, "boardId": b.ID.String()}, "success")
	ctx = context.WithoutCancel(ctx)
	got, err = s.refresh(ctx, a, []string{key})
	if moved, ok := got[key]; err == nil && ok {
		issue = moved
		s.announce(ctx, issue)
	} else {
		issue.Status, issue.StatusCategory, issue.Stale = pick.To.Name, pick.To.category(), true
	}
	if err := h.app.Tx(ctx, func(tx *core.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE cards SET version=version+1,updated_at=now() WHERE id=$1`, k.ID); err != nil {
			return err
		}
		return h.changed(ctx, tx, b)
	}); err != nil {
		return err
	}
	return answer(issue)
}
