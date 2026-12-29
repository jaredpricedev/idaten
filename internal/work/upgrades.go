package work

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"muster/internal/core"

	"github.com/jackc/pgx/v5"
)

// Upgrade paths. Muster keeps the record and says whose turn it is. It approves, pauses and deploys nothing.

type upgradeSvc struct{ app *core.App }

func registerUpgrades(app *core.App) {
	s := &upgradeSvc{app}
	app.Handle("GET /api/v1/teams/{id}/upgrades", s.list, core.NoGuests())
	app.Handle("POST /api/v1/teams/{id}/upgrades", s.start, core.NoGuests(), core.Rate(30))
	app.Handle("PUT /api/v1/teams/{id}/upgrade-flow", s.saveFlow, core.NoGuests(), core.Rate(30))
	app.Handle("PUT /api/v1/teams/{id}/running", s.report, core.NoGuests(), core.Rate(120))
	app.Handle("POST /api/v1/teams/{id}/pauses", s.addPause, core.NoGuests(), core.Rate(30))
	app.Handle("PATCH /api/v1/pauses/{id}", s.movePause, core.NoGuests(), core.Rate(60))
	app.Handle("POST /api/v1/pauses/{id}/lift", s.liftPause, core.NoGuests(), core.Rate(60))
	app.Handle("GET /api/v1/upgrades/{id}", s.get, core.NoGuests())
	app.Handle("POST /api/v1/upgrades/{id}/events", s.act, core.NoGuests(), core.Rate(120))
	app.Handle("POST /api/v1/upgrades/{id}/runs", s.startRun, core.NoGuests(), core.Rate(20)) // upgrade_runs.go
	app.Job("upgrade-turns", 30*time.Second, s.tellTurns)
	app.Job("upgrade-tickets", 2*time.Minute, s.readTickets)
}

const maxUpgradeText = 300

var (
	upgradeKey     = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,30}-\d{1,9}$`)
	upgradeVersion = regexp.MustCompile(`^[A-Za-z]{0,10}\d[\w.+-]{0,59}$`)
	stageID        = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
)

type dbtx interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (s *upgradeSvc) flow(ctx context.Context, q dbtx, team core.ID) (*upgradeFlow, error) {
	f := defaultUpgradeFlow()
	var saved upgradeFlow
	var version int
	err := q.QueryRow(ctx, `SELECT definition,version FROM upgrade_flows WHERE team_id=$1`, team).Scan(&saved, &version)
	if core.IsNoRows(err) {
		return &f, nil
	}
	saved.Version = version
	return &saved, err
}

const upgradeCols = `u.id,u.team_id,u.app,u.from_version,u.ticket,u.ticket_title,u.ticket_status,u.ticket_category,u.message_id,u.creator_id,u.created_at`

func scanUpgrade(r pgx.CollectableRow) (*upgradeView, error) {
	v, t := &upgradeView{}, upgradeTicket{}
	err := r.Scan(&v.ID, &v.TeamID, &v.App, &v.FromVersion, &t.Key, &t.Title, &t.Status, &t.Category, &v.MessageID, &v.CreatorID, &v.CreatedAt)
	if t.Key != "" {
		v.Ticket = &t
	}
	return v, err
}

func loadRunning(ctx context.Context, q dbtx, team core.ID) ([]runningVersion, error) {
	rows, err := q.Query(ctx, `SELECT environment,app,versions,reported_at,reporter_id FROM running_versions WHERE team_id=$1 ORDER BY environment,app`, team)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[runningVersion])
	if out == nil {
		out = []runningVersion{}
	}
	return out, err
}

func loadEvents(ctx context.Context, q dbtx, ids []core.ID) (map[core.ID][]upgradeEvent, error) {
	rows, err := q.Query(ctx, `SELECT upgrade_id,id,action,step,text,data,actor_id,at FROM upgrade_events WHERE upgrade_id=ANY($1) ORDER BY id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[core.ID][]upgradeEvent{}
	for rows.Next() {
		var up core.ID
		var e upgradeEvent
		if err := rows.Scan(&up, &e.ID, &e.Action, &e.Step, &e.Text, &e.Data, &e.UserID, &e.At); err != nil {
			return nil, err
		}
		out[up] = append(out[up], e)
	}
	return out, rows.Err()
}

// ───────── reading

type pauseView struct {
	ID        string     `json:"id"` // of its own, or upgrade id and stage
	StageID   string     `json:"stageId"`
	Text      string     `json:"text"`
	From      time.Time  `json:"from"`
	To        *time.Time `json:"to"`
	UserID    core.ID    `json:"userId"`
	UpgradeID core.ID    `json:"upgradeId"` // null: it belongs to no upgrade
	LiftedAt  *time.Time `json:"liftedAt"`
}

func (s *upgradeSvc) list(c *core.Ctx) error {
	team, err := c.ParamID("id")
	if err != nil {
		return err
	}
	if _, err := s.app.TeamRole(c.Context(), c.User, team); err != nil {
		return err
	}
	ctx, db := c.Context(), s.app.DB
	flow, err := s.flow(ctx, db, team)
	if err != nil {
		return err
	}
	sql := `SELECT ` + upgradeCols + ` FROM upgrades u WHERE u.team_id=$1 AND u.ended_at IS NULL ORDER BY u.created_at LIMIT 200`
	if c.Query("ended") == "true" {
		sql = `SELECT ` + upgradeCols + ` FROM upgrades u WHERE u.team_id=$1 AND u.ended_at IS NOT NULL ORDER BY u.ended_at DESC LIMIT 50`
	}
	rows, err := db.Query(ctx, sql, team)
	if err != nil {
		return err
	}
	ups, err := pgx.CollectRows(rows, scanUpgrade)
	if err != nil {
		return err
	}
	ids := make([]core.ID, len(ups))
	for i, u := range ups {
		ids[i] = u.ID
	}
	events, err := loadEvents(ctx, db, ids)
	if err != nil {
		return err
	}
	running, err := loadRunning(ctx, db, team)
	if err != nil {
		return err
	}
	rows, err = db.Query(ctx, `SELECT id::text,stage_id,text,from_at,to_at,creator_id,NULL::uuid,lifted_at FROM pauses WHERE team_id=$1 AND COALESCE(lifted_at,to_at,now())>now()-interval '14 days' ORDER BY from_at LIMIT 200`, team)
	if err != nil {
		return err
	}
	pauses, err := pgx.CollectRows(rows, pgx.RowToStructByPos[pauseView])
	if err != nil {
		return err
	}
	now := time.Now()
	for _, u := range ups {
		lineOf(u, foldUpgrade(events[u.ID]), flow, running, now)
		for _, st := range u.Steps {
			if st.Kind == "pause" && st.Mark != nil {
				p := pauseView{ID: u.ID.String() + ":" + st.StageID, StageID: st.StageID, Text: u.App + " " + u.Versions[len(u.Versions)-1], From: st.Mark.At, To: st.Mark.To, UserID: st.Mark.UserID, UpgradeID: u.ID, LiftedAt: st.LiftedAt}
				if st.Mark.From != nil {
					p.From = *st.Mark.From
				}
				pauses = append(pauses, p)
			}
		}
	}
	if err := s.withRuns(ctx, db, c.User, flow, events, ups...); err != nil {
		return err
	}
	slices.SortStableFunc(ups, func(a, b *upgradeView) int { return a.Since.Compare(b.Since) }) // the longest wait first
	if ups == nil {
		ups = []*upgradeView{}
	}
	if pauses == nil {
		pauses = []pauseView{}
	}
	return c.OK(map[string]any{"flow": flow, "upgrades": ups, "pauses": pauses, "running": running})
}

func (s *upgradeSvc) view(ctx context.Context, q dbtx, id core.ID, lock string) (*upgradeView, *upgradeFlow, *upgradeFold, []runningVersion, error) {
	rows, err := q.Query(ctx, `SELECT `+upgradeCols+` FROM upgrades u WHERE u.id=$1 `+lock, id)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	u, err := pgx.CollectExactlyOneRow(rows, scanUpgrade)
	if core.IsNoRows(err) {
		return nil, nil, nil, nil, core.NotFound("That upgrade")
	}
	if err != nil {
		return nil, nil, nil, nil, err
	}
	flow, err := s.flow(ctx, q, u.TeamID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	running, err := loadRunning(ctx, q, u.TeamID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	events, err := loadEvents(ctx, q, []core.ID{id})
	if err != nil {
		return nil, nil, nil, nil, err
	}
	u.Events = events[id]
	fold := foldUpgrade(u.Events)
	lineOf(u, fold, flow, running, time.Now())
	return u, flow, fold, running, nil
}

func (s *upgradeSvc) get(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	u, flow, _, _, err := s.view(c.Context(), s.app.DB, id, "")
	if err != nil {
		return err
	}
	if _, err := s.app.TeamRole(c.Context(), c.User, u.TeamID); err != nil {
		return core.NotFound("That upgrade")
	}
	if err := s.withRuns(c.Context(), s.app.DB, c.User, flow, map[core.ID][]upgradeEvent{id: u.Events}, u); err != nil {
		return err
	}
	return c.OK(u)
}

// ───────── changing

func addEvent(ctx context.Context, tx *core.Tx, id core.ID, e upgradeEvent) error {
	_, err := tx.Exec(ctx, `INSERT INTO upgrade_events(upgrade_id,action,step,text,data,actor_id) VALUES($1,$2,$3,$4,$5,$6)`, id, e.Action, e.Step, e.Text, e.Data, orNull(e.UserID))
	return err
}
func orNull(id core.ID) any {
	if id.IsZero() {
		return nil
	}
	return id
}

// settle writes down what can be read now and was not yet, then works out whose turn it is. The caller holds the row lock.
func (s *upgradeSvc) settle(ctx context.Context, tx *core.Tx, id core.ID) (*upgradeView, error) {
	u, flow, fold, running, err := s.view(ctx, tx, id, "")
	if err != nil {
		return nil, err
	}
	if fold.ended == nil {
		saw := false
		for i := range u.Steps {
			st := &u.Steps[i]
			// Taken back by a person: a machine does not overrule that.
			if st.Kind == "ticket" || st.Mark != nil || st.Seen != nil || fold.undone[st.ID] {
				continue
			}
			if ok, text := seeStep(st, flow, u.Ticket, u.App, running); ok {
				saw = true
				if err := addEvent(ctx, tx, id, upgradeEvent{Action: "saw", Step: st.ID, Text: core.Truncate(text, maxUpgradeText)}); err != nil {
					return nil, err
				}
			}
		}
		if saw {
			if u, flow, fold, _, err = s.view(ctx, tx, id, ""); err != nil {
				return nil, err
			}
		}
	}
	type turn struct {
		step, label string
		starts      *time.Time // null: now
	}
	turns := map[core.ID]turn{}
	give := func(st *upgradeStep, label string, starts *time.Time) {
		for _, h := range flow.holders(st.Role) {
			if _, ok := turns[h]; !ok {
				turns[h] = turn{st.ID, label, starts}
			}
		}
	}
	if fold.ended == nil {
		if st := u.step(u.CurrentID); st != nil && u.Blocked == nil {
			var starts *time.Time
			if u.StartsAt != nil && u.StartsAt.After(time.Now()) {
				starts = u.StartsAt
			}
			give(st, st.Label, starts)
		}
		for _, l := range u.Liftable {
			st := u.step(l)
			give(st, "Lift the "+st.Label, nil)
		}
	}
	rows, err := tx.Query(ctx, `SELECT user_id,step FROM upgrade_turns WHERE upgrade_id=$1`, id)
	if err != nil {
		return nil, err
	}
	had := map[core.ID]string{}
	var who core.ID
	var step string
	if _, err := pgx.ForEachRow(rows, []any{&who, &step}, func() error { had[who] = step; return nil }); err != nil {
		return nil, err
	}
	var changed []core.ID
	for h := range had {
		if _, ok := turns[h]; !ok {
			changed = append(changed, h)
			if _, err := tx.Exec(ctx, `DELETE FROM upgrade_turns WHERE upgrade_id=$1 AND user_id=$2`, id, h); err != nil {
				return nil, err
			}
		}
	}
	for h, t := range turns {
		if had[h] != t.step {
			changed = append(changed, h)
		}
		// Same step again: only its start can have moved, and nobody is told twice.
		if _, err := tx.Exec(ctx, `INSERT INTO upgrade_turns(upgrade_id,user_id,step,label,since,starts_at) SELECT $1,$2,$3,$4,$5,COALESCE($6::timestamptz,now())
			WHERE EXISTS(SELECT 1 FROM team_members m JOIN users x ON x.id=m.user_id WHERE m.team_id=$7 AND m.user_id=$2 AND x.deactivated_at IS NULL)
			ON CONFLICT(upgrade_id,user_id) DO UPDATE SET step=$3,label=$4,since=$5,starts_at=CASE WHEN upgrade_turns.step=$3 AND $6::timestamptz IS NULL THEN LEAST(upgrade_turns.starts_at,now()) ELSE COALESCE($6::timestamptz,now()) END,
			told_at=CASE WHEN upgrade_turns.step=$3 AND $6::timestamptz IS NULL THEN upgrade_turns.told_at END`, id, h, t.step, t.label, u.Since, t.starts, u.TeamID); err != nil {
			return nil, err
		}
	}
	if err := catchUp(ctx, tx, changed...); err != nil {
		return nil, err
	}
	return u, tx.Emit(ctx, core.ToTeam(u.TeamID), "upgrade.changed", map[string]any{"teamId": u.TeamID, "upgradeId": id})
}

// resettle takes the row lock and settles, for changes that came from outside: Jira, a version report, the flow.
func (s *upgradeSvc) resettle(ctx context.Context, ids ...core.ID) error {
	slices.SortFunc(ids, func(a, b core.ID) int { return strings.Compare(a.String(), b.String()) })
	for _, id := range ids {
		var before, after int64
		var u *upgradeView
		err := s.app.Tx(ctx, func(tx *core.Tx) (err error) {
			if _, err = tx.Exec(ctx, `SELECT 1 FROM upgrades WHERE id=$1 FOR UPDATE`, id); err != nil {
				return err
			}
			if err = tx.QueryRow(ctx, `SELECT COALESCE(max(id),0) FROM upgrade_events WHERE upgrade_id=$1`, id).Scan(&before); err != nil {
				return err
			}
			if u, err = s.settle(ctx, tx, id); err != nil {
				return err
			}
			return tx.QueryRow(ctx, `SELECT COALESCE(max(id),0) FROM upgrade_events WHERE upgrade_id=$1`, id).Scan(&after)
		})
		if err != nil {
			return err
		}
		if after > before {
			s.say(ctx, u, before)
		}
	}
	return nil
}

func cleanUpgradeText(t string) (string, error) {
	t = strings.TrimSpace(t)
	if len([]rune(t)) > maxUpgradeText {
		return "", core.Invalid("text", fmt.Sprintf("Keep it under %d characters.", maxUpgradeText))
	}
	return t, nil
}

// readTicketName takes a Jira key, or an address. An address in our own Jira becomes its key; any other stays an address,
// because two Jiras can both have an OPS-120.
func (s *upgradeSvc) readTicketName(text string) (string, error) {
	t := strings.TrimSpace(text)
	if k := strings.ToUpper(t); upgradeKey.MatchString(k) {
		return k, nil
	}
	bad := core.Invalid("ticket", "Write a Jira key such as OPS-120, or the address of the ticket.")
	u, err := url.Parse(t)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || len(t) > 500 {
		return "", bad
	}
	if base := s.app.Cfg.Jira.URL; base != "" {
		if k, ok := strings.CutPrefix(u.Scheme+"://"+u.Host+u.Path, base+"/browse/"); ok && upgradeKey.MatchString(k) {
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
		if !upgradeVersion.MatchString(v) {
			return nil, core.Invalid("versions", "Write each version as the app writes it, such as 18.5.0.")
		}
		if slices.Contains(out, v) {
			return nil, core.Invalid("versions", v+" is in the path twice.")
		}
		if len(out) > 0 && pastVersion(out[len(out)-1], v) {
			return nil, core.Invalid("versions", fmt.Sprintf("%s comes before %s. List the stops from oldest to newest.", v, out[len(out)-1]))
		}
		out = append(out, v)
	}
	if len(out) == 0 || len(out) > 12 {
		return nil, core.Invalid("versions", "List the versions on the way, up to 12. One is enough when there are no required stops.")
	}
	if from != "" && !upgradeVersion.MatchString(from) {
		return nil, core.Invalid("fromVersion", "Write the version as the app writes it, such as 18.5.0.")
	}
	return out, nil
}

// lookUp reads a ticket as the person linking it, so nobody can put a ticket's title in front of the team that they could
// not read themselves. A ticket that cannot be read is linked by its key alone.
func (s *upgradeSvc) lookUp(ctx context.Context, u *core.User, ticket string) *JiraIssue {
	j := jiraFor(s.app)
	if !upgradeKey.MatchString(ticket) || j == nil || j.c.base == "" {
		return nil
	}
	a, err := j.reader(ctx, u)
	if err != nil {
		return nil
	}
	got, err := j.refresh(ctx, a, []string{ticket})
	if i, ok := got[ticket]; ok && err == nil {
		return &i
	}
	return nil
}
func setTicket(ctx context.Context, tx *core.Tx, id core.ID, ticket string, by core.ID, i *JiraIssue) error {
	if i == nil {
		i = &JiraIssue{}
	}
	var updated any
	if !i.Updated.IsZero() {
		updated = i.Updated
	}
	_, err := tx.Exec(ctx, `UPDATE upgrades SET ticket=$2,ticket_by=$3,ticket_title=$4,ticket_status=$5,ticket_category=$6,ticket_updated=$7 WHERE id=$1`, id, ticket, by, i.Summary, i.Status, i.StatusCategory, updated)
	return err
}

func (s *upgradeSvc) start(c *core.Ctx) error {
	team, err := c.ParamID("id")
	if err != nil {
		return err
	}
	if _, err := s.app.TeamRole(c.Context(), c.User, team); err != nil {
		return err
	}
	var in struct {
		App         string   `json:"app"`
		FromVersion string   `json:"fromVersion"`
		Versions    []string `json:"versions"`
		Ticket      string   `json:"ticket"`
		Text        string   `json:"text"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	in.App, in.FromVersion = strings.TrimSpace(in.App), strings.TrimSpace(in.FromVersion)
	if in.App == "" || len(in.App) > 80 || strings.ContainsAny(in.App, "\n\r") {
		return core.Invalid("app", "Name what is being upgraded, in up to 80 characters.")
	}
	if in.Versions, err = checkPath(in.Versions, in.FromVersion); err != nil {
		return err
	}
	if in.Text, err = cleanUpgradeText(in.Text); err != nil {
		return err
	}
	ctx := c.Context()
	var issue *JiraIssue
	if in.Ticket = strings.TrimSpace(in.Ticket); in.Ticket != "" {
		if in.Ticket, err = s.readTicketName(in.Ticket); err != nil {
			return err
		}
		issue = s.lookUp(ctx, c.User, in.Ticket)
	}
	id := core.NewID()
	var u *upgradeView
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		// One line per app and target, also when two people press the button at once.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,7311))`, team.String()+"|"+strings.ToLower(in.App)); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id FROM upgrades WHERE team_id=$1 AND ended_at IS NULL AND lower(app)=lower($2)`, team, in.App)
		if err != nil {
			return err
		}
		open, err := pgx.CollectRows(rows, pgx.RowTo[core.ID])
		if err != nil {
			return err
		}
		events, err := loadEvents(ctx, tx, open)
		if err != nil {
			return err
		}
		target := in.Versions[len(in.Versions)-1]
		for _, e := range events {
			if v := foldUpgrade(e).versions; v[len(v)-1] == target {
				return core.Conflict("%s %s is already tracked.", in.App, target)
			}
		}
		if len(open) >= 20 {
			return core.Conflict("20 upgrades of %s are open. Finish or stop some first.", in.App)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO upgrades(id,team_id,app,from_version,creator_id) VALUES($1,$2,$3,$4,$5)`, id, team, in.App, in.FromVersion, c.User.ID); err != nil {
			return err
		}
		if err := setTicket(ctx, tx, id, in.Ticket, c.User.ID, issue); err != nil {
			return err
		}
		if err := addEvent(ctx, tx, id, upgradeEvent{Action: "start", Text: in.Text, Data: upgradeData{Versions: in.Versions, Ticket: in.Ticket}, UserID: c.User.ID}); err != nil {
			return err
		}
		u, err = s.settle(ctx, tx, id)
		return err
	})
	if err != nil {
		return err
	}
	s.app.Audit(c, "upgrade.start", "upgrade", id.String(), map[string]any{"app": in.App, "versions": in.Versions}, "")
	s.say(ctx, u, 0)
	return c.JSON(201, u)
}

// act records one thing a person said about an upgrade.
func (s *upgradeSvc) act(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	var in struct {
		Action   string     `json:"action"`
		Step     string     `json:"step"`
		Text     string     `json:"text"`
		Ticket   string     `json:"ticket"`
		From     *time.Time `json:"from"`
		To       *time.Time `json:"to"`
		Versions []string   `json:"versions"`
		Run      core.ID    `json:"run"` // with done: the finished run whose offer this takes up
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	if in.Text, err = cleanUpgradeText(in.Text); err != nil {
		return err
	}
	ctx := c.Context()
	u, _, _, _, err := s.view(ctx, s.app.DB, id, "")
	if err != nil {
		return err
	}
	if _, err := s.app.TeamRole(ctx, c.User, u.TeamID); err != nil {
		return core.NotFound("That upgrade")
	}
	e := upgradeEvent{Action: in.Action, Step: in.Step, Text: in.Text, UserID: c.User.ID}
	var issue *JiraIssue
	if in.Action == "ticket" {
		if strings.TrimSpace(in.Ticket) != "" {
			if e.Data.Ticket, err = s.readTicketName(in.Ticket); err != nil {
				return err
			}
			if in.Step == "" {
				issue = s.lookUp(ctx, c.User, e.Data.Ticket) // before the lock: Jira can be slow
			}
		}
	}
	var before int64
	var after *upgradeFlow
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		var flow *upgradeFlow
		var fold *upgradeFold
		u, flow, fold, _, err = s.view(ctx, tx, id, "FOR UPDATE")
		if err != nil {
			return err
		}
		if n := len(u.Events); n >= 1000 {
			return core.Conflict("This upgrade has 1000 updates. Stop tracking it and start a new one.")
		} else if n > 0 {
			before = u.Events[n-1].ID
		}
		if fold.ended != nil && in.Action != "reopen" {
			return core.Conflict("This upgrade is no longer tracked. Open it again first.")
		}
		st := u.step(in.Step)
		need := func() error {
			if st == nil {
				return core.BadRequest("That step is not on the line. The stages may have changed; look at the line again.")
			}
			return nil
		}
		switch in.Action {
		case "done":
			if err := need(); err != nil {
				return err
			}
			switch {
			case st.Kind == "ticket":
				return core.BadRequest("Link the ticket instead.")
			case st.Kind != "pause" && st.Mark != nil:
				return core.Conflict("Somebody already marked %q.", st.Label)
			case st.Kind == "pause":
				now := time.Now()
				if in.From != nil && in.To != nil && !in.From.Before(*in.To) {
					return core.Invalid("to", "The end must be after the start.")
				}
				if in.To != nil && !in.To.After(now) {
					return core.Invalid("to", "The end is already past.")
				}
				e.Data.From, e.Data.To = in.From, in.To
			}
			if !in.Run.IsZero() { // taking up a run's offer asks for all that the offer does, on top of the above
				if err := s.withRuns(ctx, tx, nil, flow, map[core.ID][]upgradeEvent{id: u.Events}, u); err != nil {
					return err
				}
				if err := u.reached(st); err != nil {
					return err
				}
				if st.Offer != "confirm" || st.Run.ID != in.Run {
					return core.Conflict("That run no longer offers to mark %q. Look at the line again.", st.Label)
				}
				e.Data.Run = &in.Run
			}
			if h := flow.holders(st.Role); len(h) > 0 && !slices.Contains(h, c.User.ID) {
				e.Data.For = st.Role // people stand in for each other, and the line says so
			}
		case "undo":
			if err := need(); err != nil {
				return err
			}
			if st.Mark == nil && st.Seen == nil || st.Kind == "ticket" {
				return core.BadRequest("Nothing is marked at that step.")
			}
		case "lift":
			if err := need(); err != nil {
				return err
			}
			if st.Kind != "pause" || st.Mark == nil || st.LiftedAt != nil {
				return core.BadRequest("That pause is not on.")
			}
		case "blocked":
			if err := need(); err != nil {
				return err
			}
			if in.Text == "" {
				return core.Invalid("text", "Say what it is waiting for.")
			}
			if u.CurrentID != in.Step {
				return core.Conflict("The line has moved on. Look at it again.")
			}
		case "unblocked":
			if u.Blocked == nil {
				return core.BadRequest("It is not waiting for anything.")
			}
			e.Step = u.CurrentID
		case "ticket":
			if stage, ok := strings.CutPrefix(in.Step, "ticket:"); ok {
				if !slices.ContainsFunc(flow.Stages, func(x upgradeStage) bool { return x.ID == stage }) {
					return core.BadRequest("There is no such stage.")
				}
			} else if e.Step = ""; in.Step != "" && in.Step != "ticket" {
				return core.BadRequest("There is no such ticket.")
			} else if err := setTicket(ctx, tx, id, e.Data.Ticket, c.User.ID, issue); err != nil {
				return err
			}
		case "path":
			if e.Data.Versions, err = checkPath(in.Versions, ""); err != nil {
				return err
			}
			for v := range slices.Values(u.Versions) { // a stop that somebody was at stays in the record
				for _, x := range u.Steps {
					if x.Kind == "upgraded" && x.Version == v && x.State == "done" && !slices.Contains(e.Data.Versions, v) {
						return core.Conflict("%q is already done, so %s has to stay in the path.", x.Label, v)
					}
				}
			}
		case "finish":
			if err := u.heldBy("finish it"); err != nil {
				return err
			}
			if u.CurrentID != "" {
				return core.Conflict("A step is still open. Stop tracking the upgrade if it will not go on.")
			}
		case "cancel":
			if err := u.heldBy("stop tracking it"); err != nil {
				return err
			}
		case "reopen":
			if fold.ended == nil {
				return core.BadRequest("It is already open.")
			}
		default:
			return core.BadRequest("There is no such action.")
		}
		if in.Action == "finish" || in.Action == "cancel" {
			if _, err := tx.Exec(ctx, `UPDATE upgrades SET ended_at=now() WHERE id=$1`, id); err != nil {
				return err
			}
		} else if in.Action == "reopen" {
			if _, err := tx.Exec(ctx, `UPDATE upgrades SET ended_at=NULL WHERE id=$1`, id); err != nil {
				return err
			}
		}
		if err := addEvent(ctx, tx, id, e); err != nil {
			return err
		}
		if u, err = s.settle(ctx, tx, id); err != nil {
			return err
		}
		after = flow
		return nil
	})
	if err != nil {
		return err
	}
	if err := s.withRuns(ctx, s.app.DB, c.User, after, map[core.ID][]upgradeEvent{id: u.Events}, u); err != nil {
		return err
	}
	s.app.Audit(c, "upgrade."+in.Action, "upgrade", id.String(), map[string]any{"app": u.App, "step": e.Step, "for": e.Data.For}, "")
	s.say(ctx, u, before)
	return c.OK(u)
}

// heldBy refuses to end an upgrade whose own pause is still on: the pause would leave the screen with it, and nobody
// could lift it.
func (u *upgradeView) heldBy(before string) error {
	for _, st := range u.Steps {
		if st.Kind == "pause" && st.Mark != nil && st.LiftedAt == nil && (st.Mark.To == nil || st.Mark.To.After(time.Now())) {
			return core.Conflict("The %s is still on. Lift it, then %s.", st.Label, before)
		}
	}
	return nil
}

// ───────── the flow

func (s *upgradeSvc) saveFlow(c *core.Ctx) error {
	team, err := c.ParamID("id")
	if err != nil {
		return err
	}
	ctx := c.Context()
	if _, err := s.app.TeamRole(ctx, c.User, team); err != nil {
		return err
	}
	if err := s.app.RequireTeamAdmin(ctx, c.User, team); err != nil {
		return err
	}
	var f upgradeFlow
	if err := c.Bind(&f); err != nil {
		return err
	}
	if err := checkFlow(&f); err != nil {
		return err
	}
	if !f.ChannelID.IsZero() {
		x, err := s.app.CanPost(ctx, c.User, f.ChannelID)
		if err != nil {
			return err
		}
		if x.Channel.TeamID != team {
			return core.Invalid("channelId", "Choose a channel of this team.")
		}
	}
	var people []core.ID
	for _, r := range f.Roles {
		people = append(people, r.UserIDs...)
	}
	// A newly named playbook must be a live one of this team. One that was already named may since have been removed.
	before, err := s.flow(ctx, s.app.DB, team)
	if err != nil {
		return err
	}
	for _, st := range f.Stages {
		if st.PlaybookID.IsZero() || slices.ContainsFunc(before.Stages, func(x upgradeStage) bool { return x.PlaybookID == st.PlaybookID }) {
			continue
		}
		var ok bool
		if err := s.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM playbooks WHERE id=$1 AND team_id=$2 AND archived_at IS NULL)`, st.PlaybookID, team).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return core.Invalid("stages", "Choose a playbook of this team for "+st.Name+".")
		}
	}
	version := f.Version
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		var outside int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM (SELECT DISTINCT unnest($1::uuid[]) id) x WHERE NOT EXISTS(SELECT 1 FROM team_members m JOIN users u ON u.id=m.user_id WHERE m.team_id=$2 AND m.user_id=x.id AND NOT u.is_guest)`, people, team).Scan(&outside); err != nil {
			return err
		}
		if outside > 0 {
			return core.Invalid("roles", "Somebody in a role is not in this team, or is a guest.")
		}
		f.Version = version + 1
		tag, err := tx.Exec(ctx, `INSERT INTO upgrade_flows(team_id,definition,version,updated_by) SELECT $1,$2,$3,$4 WHERE $5=0
			ON CONFLICT(team_id) DO NOTHING`, team, f, f.Version, c.User.ID, version)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			if tag, err = tx.Exec(ctx, `UPDATE upgrade_flows SET definition=$2,version=$3,updated_by=$4,updated_at=now() WHERE team_id=$1 AND version=$5`, team, f, f.Version, c.User.ID, version); err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return core.Conflict("Somebody else changed the stages meanwhile. Reload and make your change again.")
			}
		}
		return tx.Emit(ctx, core.ToTeam(team), "upgrade.changed", map[string]any{"teamId": team, "upgradeId": nil})
	})
	if err != nil {
		return err
	}
	s.app.Audit(c, "upgrade.flow", "team", team.String(), map[string]any{"version": f.Version}, "")
	ids, err := s.open(ctx, team, "")
	if err != nil {
		return err
	}
	if err := s.resettle(ctx, ids...); err != nil {
		return err
	}
	return c.OK(f)
}

func checkFlow(f *upgradeFlow) error {
	name := func(field, v string, required bool) error {
		if (required && v == "") || len([]rune(v)) > 60 || strings.ContainsAny(v, "\n\r") {
			return core.Invalid(field, "Give every stage, role, sign-off and pause a name of up to 60 characters.")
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
			return nil, core.Invalid(field, "That is more than 40.")
		}
		return out, nil
	}
	var err error
	if f.ApprovedStatuses, err = clean(f.ApprovedStatuses, "approvedStatuses"); err != nil {
		return err
	}
	if len(f.Stages) == 0 || len(f.Stages) > 8 {
		return core.Invalid("stages", "A flow has 1 to 8 stages.")
	}
	if len(f.Roles) > 20 {
		return core.Invalid("roles", "That is more than 20 roles.")
	}
	if f.Roles == nil {
		f.Roles = []upgradeRole{}
	}
	roles := map[string]bool{"": true}
	for i := range f.Roles {
		r := &f.Roles[i]
		if r.Name = strings.TrimSpace(r.Name); roles[r.Name] {
			return core.Invalid("roles", "Every role needs a name of its own.")
		}
		if err := name("roles", r.Name, true); err != nil {
			return err
		}
		if roles[r.Name] = true; len(r.UserIDs) > 50 {
			return core.Invalid("roles", "A role has at most 50 people.")
		}
		if r.UserIDs == nil {
			r.UserIDs = []core.ID{}
		}
	}
	known := func(r string) error {
		if !roles[r] {
			return core.Invalid("roles", fmt.Sprintf("There is no role called %q.", r))
		}
		return nil
	}
	if err := errors.Join(known(f.TicketRole), known(f.ApprovedRole)); err != nil {
		return core.Invalid("roles", "Choose roles from the list.")
	}
	ids, envs := map[string]bool{}, map[string]bool{}
	for i := range f.Stages {
		st := &f.Stages[i]
		if st.Name, st.PauseName = strings.TrimSpace(st.Name), strings.TrimSpace(st.PauseName); st.PauseName == "" {
			st.PauseName = "PAUSE"
		}
		if !stageID.MatchString(st.ID) || ids[st.ID] {
			return core.Invalid("stages", "Every stage needs an id of its own, in lower case.")
		}
		ids[st.ID] = true
		for _, err := range []error{name("stages", st.Name, true), name("stages", st.PauseName, true), known(st.PauseRole), known(st.UpgradeRole)} {
			if err != nil {
				return err
			}
		}
		if st.Environments, err = clean(st.Environments, "stages"); err != nil {
			return err
		}
		for _, e := range st.Environments {
			if envs[e] {
				return core.Invalid("stages", e+" is in two stages.")
			}
			envs[e] = true
		}
		if st.Signoffs == nil {
			st.Signoffs = []upgradeSignoff{}
		}
		if len(st.Signoffs) > 5 {
			return core.Invalid("stages", "A stage has at most 5 sign-offs.")
		}
		signs := map[string]bool{}
		for j := range st.Signoffs {
			g := &st.Signoffs[j]
			if g.Name = strings.TrimSpace(g.Name); !stageID.MatchString(g.ID) || signs[g.ID] {
				return core.Invalid("stages", "Every sign-off needs an id of its own, in lower case.")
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

func (s *upgradeSvc) open(ctx context.Context, team core.ID, app string) ([]core.ID, error) {
	rows, err := s.app.DB.Query(ctx, `SELECT id FROM upgrades WHERE team_id=$1 AND ended_at IS NULL AND ($2='' OR lower(app)=lower($2))`, team, app)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[core.ID])
}

// ───────── what the environments run

// report takes what environments run, from a bot or a team admin. A pipeline or a CronJob in each cluster can send it.
func (s *upgradeSvc) report(c *core.Ctx) error {
	team, err := c.ParamID("id")
	if err != nil {
		return err
	}
	ctx := c.Context()
	role, err := s.app.TeamRole(ctx, c.User, team)
	if err != nil {
		return err
	}
	if c.User.Kind != "bot" && role != "admin" {
		return core.Forbidden("Only a bot or a team admin can report versions.")
	}
	var in struct {
		Items []struct {
			Environment string   `json:"environment"`
			App         string   `json:"app"`
			Version     string   `json:"version"`
			Versions    []string `json:"versions"` // during a rollout both run
		} `json:"items"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	if len(in.Items) == 0 || len(in.Items) > 500 {
		return core.BadRequest("Send 1 to 500 items.")
	}
	apps := map[string]bool{}
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		for _, i := range in.Items {
			if i.Version != "" {
				i.Versions = append(i.Versions, i.Version)
			}
			i.Environment, i.App = strings.TrimSpace(i.Environment), strings.TrimSpace(i.App)
			if i.Environment == "" || i.App == "" || len(i.Environment) > 60 || len(i.App) > 80 || len(i.Versions) == 0 || len(i.Versions) > 10 {
				return core.BadRequest("Each item needs an environment, an app and 1 to 10 versions.")
			}
			for _, v := range i.Versions {
				if v == "" || len(v) > 80 || strings.ContainsAny(v, " \n\r\t") {
					return core.BadRequest("%q is not a version.", core.Truncate(v, 80))
				}
			}
			var changed bool
			if err := tx.QueryRow(ctx, `WITH old AS (SELECT versions FROM running_versions WHERE team_id=$1 AND environment=$2 AND app=$3)
				INSERT INTO running_versions(team_id,environment,app,versions,reporter_id) VALUES($1,$2,$3,$4,$5)
				ON CONFLICT(team_id,environment,app) DO UPDATE SET versions=$4,reporter_id=$5,reported_at=now()
				RETURNING (SELECT versions FROM old) IS DISTINCT FROM $4::text[]`, team, i.Environment, i.App, i.Versions, c.User.ID).Scan(&changed); err != nil {
				return err
			}
			if changed {
				apps[i.App] = true
			}
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM running_versions WHERE team_id=$1`, team).Scan(&n); err != nil {
			return err
		}
		if n > 5000 {
			return core.Conflict("This team already has 5000 reported versions.")
		}
		return nil
	})
	if err != nil {
		return err
	}
	var ids []core.ID
	for a := range apps {
		more, err := s.open(ctx, team, a)
		if err != nil {
			return err
		}
		ids = append(ids, more...)
	}
	if err := s.resettle(ctx, ids...); err != nil {
		return err
	}
	return c.OK(map[string]any{"changed": len(apps)})
}

// ───────── pauses without an upgrade

func (s *upgradeSvc) pauseTimes(from, to *time.Time) (time.Time, error) {
	now := time.Now()
	start := now
	if from != nil {
		start = *from
	}
	if to != nil && (!to.After(start) || !to.After(now)) {
		return start, core.Invalid("to", "The end must be after the start, and not past.")
	}
	return start, nil
}
func (s *upgradeSvc) addPause(c *core.Ctx) error {
	team, err := c.ParamID("id")
	if err != nil {
		return err
	}
	ctx := c.Context()
	if _, err := s.app.TeamRole(ctx, c.User, team); err != nil {
		return err
	}
	var in struct {
		StageID string     `json:"stageId"`
		Text    string     `json:"text"`
		From    *time.Time `json:"from"`
		To      *time.Time `json:"to"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	if in.Text, err = cleanUpgradeText(in.Text); err != nil {
		return err
	}
	if in.Text == "" {
		return core.Invalid("text", "Say what it is for.")
	}
	flow, err := s.flow(ctx, s.app.DB, team)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(flow.Stages, func(x upgradeStage) bool { return x.ID == in.StageID }) {
		return core.Invalid("stageId", "Choose a stage.")
	}
	from, err := s.pauseTimes(in.From, in.To)
	if err != nil {
		return err
	}
	p := pauseView{StageID: in.StageID, Text: in.Text, From: from, To: in.To, UserID: c.User.ID}
	id := core.NewID()
	p.ID = id.String()
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO pauses(id,team_id,stage_id,text,from_at,to_at,creator_id) VALUES($1,$2,$3,$4,$5,$6,$7)`, id, team, in.StageID, in.Text, from, in.To, c.User.ID); err != nil {
			return err
		}
		return tx.Emit(ctx, core.ToTeam(team), "upgrade.changed", map[string]any{"teamId": team, "upgradeId": nil})
	})
	if err != nil {
		return err
	}
	s.app.Audit(c, "pause.set", "pause", p.ID, map[string]any{"stage": in.StageID}, "")
	return c.JSON(201, p)
}

func (s *upgradeSvc) changePause(c *core.Ctx, action string, fn func(tx *core.Tx, id core.ID, from time.Time) error) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	ctx := c.Context()
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		var team core.ID
		var from time.Time
		var lifted *time.Time
		if err := tx.QueryRow(ctx, `SELECT p.team_id,p.from_at,p.lifted_at FROM pauses p JOIN team_members m ON m.team_id=p.team_id AND m.user_id=$2 WHERE p.id=$1 FOR UPDATE OF p`, id, c.User.ID).Scan(&team, &from, &lifted); core.IsNoRows(err) {
			return core.NotFound("That pause")
		} else if err != nil {
			return err
		}
		if lifted != nil {
			return core.Conflict("That pause is already lifted.")
		}
		if err := fn(tx, id, from); err != nil {
			return err
		}
		return tx.Emit(ctx, core.ToTeam(team), "upgrade.changed", map[string]any{"teamId": team, "upgradeId": nil})
	})
	if err != nil {
		return err
	}
	s.app.Audit(c, action, "pause", id.String(), nil, "")
	return c.NoContent()
}
func (s *upgradeSvc) movePause(c *core.Ctx) error {
	var in struct {
		From *time.Time `json:"from"`
		To   *time.Time `json:"to"` // null: until somebody lifts it
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	return s.changePause(c, "pause.move", func(tx *core.Tx, id core.ID, from time.Time) error {
		if in.From == nil {
			in.From = &from
		}
		start, err := s.pauseTimes(in.From, in.To)
		if err != nil {
			return err
		}
		_, err = tx.Exec(c.Context(), `UPDATE pauses SET from_at=$2,to_at=$3 WHERE id=$1`, id, start, in.To)
		return err
	})
}
func (s *upgradeSvc) liftPause(c *core.Ctx) error {
	return s.changePause(c, "pause.lift", func(tx *core.Tx, id core.ID, _ time.Time) error {
		_, err := tx.Exec(c.Context(), `UPDATE pauses SET lifted_at=now(),lifted_by=$2 WHERE id=$1`, id, c.User.ID)
		return err
	})
}
