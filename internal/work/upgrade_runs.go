package work

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"muster/internal/core"

	"github.com/jackc/pgx/v5"
)

// Playbooks on the line. A stage can name a playbook; a step that upgrades that stage then offers to start it, and a
// finished run offers to mark the step. Both offers are worked out from state each time they are read. Neither does
// anything by itself: a run starts when somebody presses the button, and a step is marked through act like any other.

type stepPlaybook struct {
	ID      core.ID `json:"id"`
	Name    string  `json:"name"`
	Removed bool    `json:"removed"`
	RunName string  `json:"runName"` // what a run started here is called unless somebody changes it
}

// stepRun is the run of a step: the one under way, or the last one finished. Somebody who cannot open the run's channel
// is told that there is one and who owns it, and nothing else.
type stepRun struct {
	ID      core.ID `json:"id"`
	Name    string  `json:"name"`
	Status  string  `json:"status"`
	OwnerID core.ID `json:"ownerId"`
	Done    int     `json:"done"`
	Total   int     `json:"total"`
	CanOpen bool    `json:"canOpen"`

	finished *time.Time
	channel  core.ID
}

// runName is "GitLab 18.2.0 on dev".
func runName(u *upgradeView, st *upgradeStep, stage string) string {
	return core.Truncate(u.App+" "+st.Version+" on "+stage, 100)
}

// reached says why a step cannot be worked on now: nil when the line is at it, nothing holds it and its pause has begun.
func (u *upgradeView) reached(st *upgradeStep) error {
	switch {
	case u.Ended != nil:
		return core.Conflict("This upgrade is no longer tracked. Open it again first.")
	case st.ID != u.CurrentID:
		return core.Conflict("The line is not at %q. Look at it again.", st.Label)
	case u.Blocked != nil:
		return core.Conflict("%q is waiting for something: %s. Clear that on the upgrade first.", st.Label, u.Blocked.Text)
	case u.StartsAt != nil && u.StartsAt.After(time.Now()):
		return core.Conflict("The pause for %q has not begun.", st.Label)
	}
	return nil
}

// withRuns fills in the playbook, the run and the offer of every step that upgrades a stage.
func (s *upgradeSvc) withRuns(ctx context.Context, q dbtx, who *core.User, flow *upgradeFlow, events map[core.ID][]upgradeEvent, ups ...*upgradeView) error {
	ids, books := make([]core.ID, len(ups)), []core.ID{}
	for i, u := range ups {
		ids[i] = u.ID
	}
	for _, st := range flow.Stages {
		if !st.PlaybookID.IsZero() {
			books = append(books, st.PlaybookID)
		}
	}
	named := map[core.ID]*stepPlaybook{}
	if len(books) > 0 && len(ups) > 0 {
		rows, err := q.Query(ctx, `SELECT id,name,archived_at IS NOT NULL,'' FROM playbooks WHERE id=ANY($1) AND team_id=$2`, books, ups[0].TeamID)
		if err != nil {
			return err
		}
		all, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByPos[stepPlaybook])
		if err != nil {
			return err
		}
		for _, p := range all {
			named[p.ID] = p
		}
	}
	// The one under way comes first, then the one finished last.
	rows, err := q.Query(ctx, `SELECT x.upgrade_id,x.step,r.id,r.name,r.status,r.owner_id,r.finished_at,r.channel_id,
		(SELECT count(*) FROM run_tasks t WHERE t.run_id=r.id AND t.state IN ('done','skipped')),(SELECT count(*) FROM run_tasks t WHERE t.run_id=r.id)
		FROM upgrade_runs x JOIN runs r ON r.id=x.run_id WHERE x.upgrade_id=ANY($1) ORDER BY r.status, r.finished_at DESC NULLS LAST`, ids)
	if err != nil {
		return err
	}
	type at struct {
		upgrade core.ID
		step    string
	}
	runsAt := map[at]*stepRun{}
	var k at
	var r stepRun
	if _, err := pgx.ForEachRow(rows, []any{&k.upgrade, &k.step, &r.ID, &r.Name, &r.Status, &r.OwnerID, &r.finished, &r.channel, &r.Done, &r.Total}, func() error {
		if runsAt[k] == nil {
			v := r
			runsAt[k] = &v
		}
		r.finished = nil
		return nil
	}); err != nil {
		return err
	}
	for _, u := range ups {
		marked := foldUpgrade(events[u.ID]).marked
		for i := range u.Steps {
			st := &u.Steps[i]
			st.Playbook, st.Run, st.Offer = nil, runsAt[at{u.ID, st.ID}], ""
			if st.Kind != "upgraded" {
				continue
			}
			if x := slices.IndexFunc(flow.Stages, func(x upgradeStage) bool { return x.ID == st.StageID }); x >= 0 && !flow.Stages[x].PlaybookID.IsZero() {
				st.Playbook = &stepPlaybook{ID: flow.Stages[x].PlaybookID, Removed: true}
				if p := named[st.Playbook.ID]; p != nil && !p.Removed {
					*st.Playbook = *p
					st.Playbook.RunName = runName(u, st, flow.Stages[x].Name)
				}
			}
			switch run := st.Run; {
			case u.reached(st) != nil || run != nil && run.Status == "active":
			// A run finished before the step was last marked or taken back says nothing about it now.
			case run != nil && run.finished != nil && run.finished.After(marked[st.ID]):
				st.Offer = "confirm"
			case st.Playbook != nil && !st.Playbook.Removed:
				st.Offer = "start"
			}
			if st.Run != nil && who != nil {
				var ce *core.Error
				if _, err := s.app.CanRead(ctx, who, st.Run.channel); err == nil {
					st.Run.CanOpen = true
				} else if errors.As(err, &ce) {
					st.Run.Name, st.Run.Done, st.Run.Total = "", 0, 0
				} else {
					return err
				}
			}
		}
	}
	return nil
}

// runLink ties a run that is being started to the step it is for.
type runLink struct {
	upgrade core.ID
	step    string
}

// taken stops a second run for a step, and says which run the step has.
type taken struct{ run core.ID }

func (taken) Error() string { return "this step has a run" }

func activeRun(ctx context.Context, q querier, upgrade core.ID, step string, not core.ID) (id core.ID, err error) {
	err = q.QueryRow(ctx, `SELECT r.id FROM upgrade_runs x JOIN runs r ON r.id=x.run_id WHERE x.upgrade_id=$1 AND x.step=$2 AND r.status='active' AND r.id IS DISTINCT FROM $3 LIMIT 1`, upgrade, step, not).Scan(&id)
	if core.IsNoRows(err) {
		err = nil
	}
	return id, err
}

// claim holds the upgrade until the run exists, so that of two people pressing at once one starts it and the other is
// given it. It comes before the event lock, in the order act takes them.
func (l *runLink) claim(ctx context.Context, tx *core.Tx) error {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM upgrades WHERE id=$1 FOR UPDATE`, l.upgrade); err != nil {
		return err
	}
	if id, err := activeRun(ctx, tx, l.upgrade, l.step, core.ID{}); err != nil {
		return err
	} else if !id.IsZero() {
		return taken{id}
	}
	u, _, _, _, err := (&upgradeSvc{}).view(ctx, tx, l.upgrade, "")
	if err != nil {
		return err
	}
	if st := u.step(l.step); st != nil {
		return u.reached(st)
	}
	return core.Conflict("That step is not on the line. Look at it again.")
}

// save records the link and puts the start in the upgrade's history.
func (l *runLink) save(ctx context.Context, tx *core.Tx, run, by core.ID) error {
	if _, err := tx.Exec(ctx, `INSERT INTO upgrade_runs(run_id,upgrade_id,step) VALUES($1,$2,$3)`, run, l.upgrade, l.step); err != nil {
		return err
	}
	return addEvent(ctx, tx, l.upgrade, upgradeEvent{Action: "run", Step: l.step, Data: upgradeData{Run: &run}, UserID: by})
}

// linked is what a run is for, when it is for a step.
type linked struct {
	runLink
	team core.ID
}

// linkOf returns nil for a run that is not for an upgrade. Otherwise it holds the upgrade until the change is done, so
// that restoring a run and starting or confirming another cannot cross.
func linkOf(ctx context.Context, tx *core.Tx, run core.ID) (*linked, error) {
	l := &linked{}
	err := tx.QueryRow(ctx, `SELECT u.id,x.step,u.team_id FROM upgrade_runs x JOIN upgrades u ON u.id=x.upgrade_id WHERE x.run_id=$1 FOR UPDATE OF u`, run).Scan(&l.upgrade, &l.step, &l.team)
	if core.IsNoRows(err) {
		return nil, nil
	}
	return l, err
}

// changed tells open upgrade screens, and Catch up of whoever waits at the step.
func (l *linked) changed(ctx context.Context, tx *core.Tx) error {
	rows, err := tx.Query(ctx, `SELECT user_id FROM upgrade_turns WHERE upgrade_id=$1 AND step=$2`, l.upgrade, l.step)
	if err != nil {
		return err
	}
	who, err := pgx.CollectRows(rows, pgx.RowTo[core.ID])
	if err != nil {
		return err
	}
	if err := catchUp(ctx, tx, who...); err != nil {
		return err
	}
	return tx.Emit(ctx, core.ToTeam(l.team), "upgrade.changed", map[string]any{"teamId": l.team, "upgradeId": l.upgrade})
}

// startRun starts the playbook of a step's stage, or answers with the run the step already has.
func (s *upgradeSvc) startRun(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	var in struct {
		startInput
		Step string `json:"step"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	ctx, rs := c.Context(), &runs{s.app}
	u, flow, _, _, err := s.view(ctx, s.app.DB, id, "")
	if err != nil {
		return err
	}
	role, err := s.app.TeamRole(ctx, c.User, u.TeamID)
	if err != nil {
		return core.NotFound("That upgrade")
	}
	st := u.step(in.Step)
	if st == nil || st.Kind != "upgraded" {
		return core.BadRequest("A run is for a step that upgrades a stage. Look at the line again.")
	}
	existing := func(run core.ID) error {
		if _, err := rs.runFor(c, run, false); err != nil {
			var name string
			if err := s.app.DB.QueryRow(ctx, `SELECT COALESCE(NULLIF(x.display_name,''),x.username) FROM runs r JOIN users x ON x.id=r.owner_id WHERE r.id=$1`, run).Scan(&name); err != nil {
				return err
			}
			return core.Conflict("%s already has a run for %q, in a channel you are not in. Ask them to add you.", name, st.Label)
		}
		return rs.respond(c, run)
	}
	// Before anything about the playbook: whoever comes second needs the run, not the right to start one.
	if run, err := activeRun(ctx, s.app.DB, id, st.ID, core.ID{}); err != nil || !run.IsZero() {
		if err != nil {
			return err
		}
		return existing(run)
	}
	if err := u.reached(st); err != nil {
		return err
	}
	x := slices.IndexFunc(flow.Stages, func(x upgradeStage) bool { return x.ID == st.StageID })
	if x < 0 || flow.Stages[x].PlaybookID.IsZero() {
		return core.Conflict("The %q stage has no playbook.", st.StageID)
	}
	rows, err := s.app.DB.Query(ctx, `SELECT `+playbookCols+` FROM playbooks p WHERE p.id=$1 AND p.team_id=$2 AND p.archived_at IS NULL`, flow.Stages[x].PlaybookID, u.TeamID)
	if err != nil {
		return err
	}
	p, err := pgx.CollectExactlyOneRow(rows, scanPlaybook)
	if core.IsNoRows(err) {
		return core.Conflict("The playbook of the %s stage was removed. A team admin can choose another under Stages and roles.", flow.Stages[x].Name)
	}
	if err != nil {
		return err
	}
	if in.Name = strings.TrimSpace(in.Name); in.Name == "" {
		in.Name = runName(u, st, flow.Stages[x].Name)
	}
	in.OwnerID = c.User.ID
	if err := in.clean(); err != nil {
		return err
	}
	// The upgrade's channel, unless the playbook makes a channel for each run. A playbook that names a channel of its
	// own is followed only when the upgrade has none.
	var channel core.ID
	if p.Definition.Channel.Mode == "existing" {
		channel = p.Definition.Channel.ChannelID
		if !flow.ChannelID.IsZero() {
			var live bool
			if err := s.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM channels WHERE id=$1 AND team_id=$2 AND archived_at IS NULL)`, flow.ChannelID, u.TeamID).Scan(&live); err != nil {
				return err
			}
			if live {
				channel = flow.ChannelID
			}
		}
		x, err := s.app.CanPost(ctx, c.User, channel)
		if err != nil {
			return err
		}
		if x.Channel.TeamID != u.TeamID {
			return core.Conflict("The playbook's channel is in another team. Edit the playbook.")
		}
	} else if err := rs.mayCreate(c, role, p.Definition.Channel.Private); err != nil {
		return err
	}
	var t taken
	if err := rs.begin(c, u.TeamID, &p, channel, &in.startInput, &runLink{id, st.ID}); errors.As(err, &t) {
		return existing(t.run)
	} else if err != nil {
		return err
	}
	// The answer is written. What is left is the line in the upgrade's thread.
	after := context.WithoutCancel(ctx)
	if now, _, _, _, err := s.view(after, s.app.DB, id, ""); err == nil {
		var before int64
		if n := len(u.Events); n > 0 {
			before = u.Events[n-1].ID
		}
		s.say(after, now, before)
	}
	return nil
}

// upgradeOf says which upgrade step a run is for, to members of the upgrade's team. Others see the run without it.
func (s *runs) upgradeOf(c *core.Ctx, run core.ID) (*runUpgrade, error) {
	ctx, up := c.Context(), &upgradeSvc{s.app}
	out := &runUpgrade{}
	err := s.app.DB.QueryRow(ctx, `SELECT upgrade_id,step FROM upgrade_runs WHERE run_id=$1`, run).Scan(&out.ID, &out.StepID)
	if core.IsNoRows(err) || c.User.IsGuest {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	u, flow, _, _, err := up.view(ctx, s.app.DB, out.ID, "")
	if err != nil {
		return nil, err
	}
	var ce *core.Error
	if _, err := s.app.TeamRole(ctx, c.User, u.TeamID); errors.As(err, &ce) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if err := up.withRuns(ctx, s.app.DB, nil, flow, map[core.ID][]upgradeEvent{u.ID: u.Events}, u); err != nil {
		return nil, err
	}
	out.App = u.App
	if part := strings.SplitN(out.StepID, ":", 3); len(part) == 3 {
		out.Version, out.Label = part[2], part[1]+" on "+part[2] // if the stage or the version has left the line
	}
	if st := u.step(out.StepID); st != nil {
		out.Label, out.State, out.Offer = st.Label, st.State, st.Offer == "confirm" && st.Run.ID == run
	}
	return out, nil
}
