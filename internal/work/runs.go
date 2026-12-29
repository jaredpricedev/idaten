package work

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"muster/internal/core"

	"github.com/jackc/pgx/v5"
)

type taskCounts struct {
	Total   int `json:"total"`
	Done    int `json:"done"` // done or skipped
	Overdue int `json:"overdue"`
}
type run struct {
	ID                  core.ID    `json:"id"`
	PlaybookID          core.ID    `json:"playbookId"`
	TeamID              core.ID    `json:"teamId"`
	ChannelID           core.ID    `json:"channelId"`
	Name                string     `json:"name"`
	Summary             string     `json:"summary"`
	OwnerID             core.ID    `json:"ownerId"`
	Status              string     `json:"status"`
	Severity            string     `json:"severity"`
	Severities          []string   `json:"severities"`
	UpdateEveryMinutes  *int       `json:"updateEveryMinutes"`
	NextUpdateAt        *time.Time `json:"nextUpdateAt"`
	Retrospective       string     `json:"retrospective"`
	RetrospectiveDoneAt *time.Time `json:"retrospectiveDoneAt"`
	JiraKey             *string    `json:"jiraKey"`
	StartedAt           time.Time  `json:"startedAt"`
	FinishedAt          *time.Time `json:"finishedAt"`
	TaskCounts          taskCounts `json:"taskCounts"`

	broadcast []core.ID
	template  string
}
type runTask struct {
	ID          core.ID    `json:"id"`
	Checklist   string     `json:"checklist"`
	Position    int        `json:"position"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Command     string     `json:"command"`
	AssigneeID  core.ID    `json:"assigneeId"`
	DueAt       *time.Time `json:"dueAt"`
	State       string     `json:"state"`
	ChangedBy   core.ID    `json:"changedBy"`
	ChangedAt   *time.Time `json:"changedAt"`
}
type runEvent struct {
	ID        int64     `json:"id"`
	Kind      string    `json:"kind"`
	ActorID   core.ID   `json:"actorId"`
	MessageID core.ID   `json:"messageId"`
	Text      string    `json:"text"`
	At        time.Time `json:"at"`
}
type runDetail struct {
	run
	Tasks    []runTask   `json:"tasks"`
	Timeline []runEvent  `json:"timeline"`
	Upgrade  *runUpgrade `json:"upgrade"` // the upgrade step the run is for
}
type runUpgrade struct {
	ID      core.ID `json:"id"`
	App     string  `json:"app"`
	Version string  `json:"version"`
	StepID  string  `json:"stepId"`
	Label   string  `json:"label"`
	State   string  `json:"state"` // the step's, "" when it left the line
	Offer   bool    `json:"offer"` // this run is finished and the step can be marked
}

const runCols = `r.id,r.playbook_id,r.team_id,r.channel_id,r.name,r.summary,r.owner_id,r.status,r.severity,r.severities,r.update_every_minutes,r.next_update_at,
 r.retrospective,r.retrospective_done_at,r.jira_key,r.started_at,r.finished_at,r.broadcast_channel_ids,r.retrospective_template,
 (SELECT count(*) FROM run_tasks t WHERE t.run_id=r.id),(SELECT count(*) FROM run_tasks t WHERE t.run_id=r.id AND t.state IN ('done','skipped')),
 (SELECT count(*) FROM run_tasks t WHERE t.run_id=r.id AND t.state IN ('open','in_progress') AND t.due_at<now() AND r.status='active')`

func (r *run) dest() []any {
	return []any{&r.ID, &r.PlaybookID, &r.TeamID, &r.ChannelID, &r.Name, &r.Summary, &r.OwnerID, &r.Status, &r.Severity, &r.Severities, &r.UpdateEveryMinutes, &r.NextUpdateAt,
		&r.Retrospective, &r.RetrospectiveDoneAt, &r.JiraKey, &r.StartedAt, &r.FinishedAt, &r.broadcast, &r.template, &r.TaskCounts.Total, &r.TaskCounts.Done, &r.TaskCounts.Overdue}
}

const taskCols = `id,checklist,position,title,description,command,assignee_id,due_at,state,changed_by,changed_at`

func (t *runTask) dest() []any {
	return []any{&t.ID, &t.Checklist, &t.Position, &t.Title, &t.Description, &t.Command, &t.AssigneeID, &t.DueAt, &t.State, &t.ChangedBy, &t.ChangedAt}
}

func (s *runs) routes() {
	app := s.app
	app.Handle("POST /api/v1/playbooks/{id}/runs", s.start, core.NoGuests(), core.Rate(20))
	app.Handle("GET /api/v1/teams/{id}/runs", s.list)
	app.Handle("GET /api/v1/runs/{id}", s.get)
	app.Handle("PATCH /api/v1/runs/{id}", s.patch)
	app.Handle("POST /api/v1/runs/{id}/updates", s.postUpdate, core.Rate(30))
	app.Handle("POST /api/v1/runs/{id}/finish", s.finish)
	app.Handle("POST /api/v1/runs/{id}/restore", s.restore)
	app.Handle("POST /api/v1/runs/{id}/tasks", s.addTask, core.Rate(120))
	app.Handle("PATCH /api/v1/run-tasks/{id}", s.patchTask, core.Rate(240))
	app.Handle("DELETE /api/v1/run-tasks/{id}", s.deleteTask)
	app.Handle("POST /api/v1/channels/{id}/checklist", s.checklist, core.Rate(20))
	app.Handle("POST /api/v1/runs/{id}/timeline", s.addTimeline, core.Rate(60))
}

type querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func loadRun(ctx context.Context, q querier, id core.ID) (*run, error) {
	r := &run{}
	err := q.QueryRow(ctx, `SELECT `+runCols+` FROM runs r WHERE r.id=$1`, id).Scan(r.dest()...)
	if core.IsNoRows(err) {
		return nil, core.NotFound("That run")
	}
	return r, err
}

// runFor loads a run whose channel the caller can read. With write it also requires membership, so someone looking
// at a public channel cannot change its run.
func (s *runs) runFor(c *core.Ctx, id core.ID, write bool) (*run, error) {
	r, err := loadRun(c.Context(), s.app.DB, id)
	if err != nil {
		return nil, err
	}
	x, err := s.app.CanRead(c.Context(), c.User, r.ChannelID)
	var ce *core.Error
	if errors.As(err, &ce) {
		return nil, core.NotFound("That run")
	}
	if err != nil {
		return nil, err
	}
	if write {
		if !x.Member {
			return nil, core.Forbidden("Join the run's channel before changing the run.")
		}
		if x.Channel.ArchivedAt != nil {
			return nil, core.Forbidden("The run's channel is archived. Unarchive it to change the run.")
		}
	}
	return r, nil
}

func (s *runs) runParam(c *core.Ctx, write bool) (*run, error) {
	id, err := c.ParamID("id")
	if err != nil {
		return nil, err
	}
	return s.runFor(c, id, write)
}

// change runs fn with the run row locked, so changes to one run and its tasks happen one at a time, then publishes
// the run. finishedOK allows changes to a finished run.
func (s *runs) change(ctx context.Context, id core.ID, finishedOK bool, fn func(tx *core.Tx, r *run) error) (*run, error) {
	var out *run
	err := s.app.Tx(ctx, func(tx *core.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM runs WHERE id=$1 FOR UPDATE`, id); err != nil {
			return err
		}
		r, err := loadRun(ctx, tx, id)
		if err != nil {
			return err
		}
		if r.Status == "finished" && !finishedOK {
			return core.Conflict("This run is finished. Restore it before making changes.")
		}
		link, err := linkOf(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := tx.LockOrder(ctx); err != nil {
			return err
		}
		if err := fn(tx, r); err != nil {
			return err
		}
		if out, err = loadRun(ctx, tx, id); err != nil {
			return err
		}
		if link != nil {
			// One run under way to a step: a finished one does not come back beside a newer one.
			if out.Status == "active" && r.Status == "finished" {
				if other, err := activeRun(ctx, tx, link.upgrade, link.step, id); err != nil {
					return err
				} else if !other.IsZero() {
					return core.Conflict("Another run is under way for the same upgrade step. Finish that one first.")
				}
			}
			if err := link.changed(ctx, tx); err != nil {
				return err
			}
		}
		return tx.Emit(ctx, core.ToChannel(out.ChannelID), "run.updated", map[string]any{"run": out})
	})
	return out, err
}

func record(ctx context.Context, tx *core.Tx, runID core.ID, kind string, actor, message core.ID, text string) error {
	_, err := tx.Exec(ctx, `INSERT INTO run_events(run_id,kind,actor_id,message_id,text) VALUES($1,$2,$3,$4,$5)`, runID, kind, actor, message, text)
	return err
}

// catchUp tells people that their list of waiting work may have changed.
func catchUp(ctx context.Context, tx *core.Tx, users ...core.ID) error {
	slices.SortFunc(users, func(a, b core.ID) int { return strings.Compare(a.String(), b.String()) })
	for _, u := range slices.Compact(users) {
		if !u.IsZero() {
			if err := tx.Emit(ctx, core.ToUser(u), "catchup.changed", nil); err != nil {
				return err
			}
		}
	}
	return nil
}

func assignees(ctx context.Context, tx *core.Tx, runID core.ID) ([]core.ID, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT assignee_id FROM run_tasks WHERE run_id=$1 AND assignee_id IS NOT NULL AND state IN ('open','in_progress')`, runID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[core.ID])
}

// inviter is what someone may do about a channel's membership. A run must not be a way around the rule that only admins
// add people to a private channel, or guests to any channel.
type inviter struct {
	channel core.ID
	anyone  bool // an admin of the channel
	members bool // someone who may add people of the team, but no guests
	added   []core.ID
}

func inviterFor(ctx context.Context, tx *core.Tx, u *core.User, channel core.ID) (*inviter, error) {
	x, err := core.AccessVia(ctx, tx, u, channel)
	if err != nil {
		return nil, err
	}
	return &inviter{channel: channel, anyone: x.CanManage, members: x.Channel.Kind == "public" && x.Member && !u.IsGuest}, nil
}

func (s *runs) auditJoins(c *core.Ctx, inv *inviter) {
	if inv != nil && len(inv.added) > 0 {
		s.app.Audit(c, "channel.member_add", "channel", inv.channel.String(), map[string]any{"userIds": inv.added, "via": "run"}, "")
	}
}

// join puts a person in the run's channel. A refusal (the caller may not add them, they are not in the team, or the
// access rule bars them) is returned as ok=false.
func join(ctx context.Context, tx *core.Tx, inv *inviter, user core.ID, role string) (ok bool, refusal *core.Error, err error) {
	channel := inv.channel
	var member, guest bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM channel_members WHERE channel_id=$1 AND user_id=$2), COALESCE((SELECT is_guest FROM users WHERE id=$2),false)`, channel, user).Scan(&member, &guest); err != nil {
		return false, nil, err
	}
	if member {
		return true, nil, nil
	}
	if !inv.anyone && (guest || !inv.members) {
		return false, core.Forbidden("Only a channel or team admin can add people to this channel."), nil
	}
	defer func() {
		if ok {
			inv.added = append(inv.added, user)
		}
	}()
	err = tx.AddChannelMember(ctx, channel, user, role, "manual")
	var ce *core.Error
	if errors.As(err, &ce) {
		return false, ce, nil
	}
	return err == nil, nil, err
}

// ───────── starting

type startInput struct {
	Name    string  `json:"name"`
	Summary string  `json:"summary"`
	OwnerID core.ID `json:"ownerId"`
}

func (in *startInput) clean() error {
	in.Name, in.Summary = strings.TrimSpace(in.Name), strings.TrimSpace(in.Summary)
	if in.Name == "" || len([]rune(in.Name)) > 100 {
		return core.Invalid("name", "Give the run a name of up to 100 characters.")
	}
	if len(in.Summary) > 10000 {
		return core.Invalid("summary", "Keep the summary under 10000 characters.")
	}
	return nil
}

func slugify(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		} else {
			dash = true
		}
		if b.Len() >= 50 {
			break
		}
	}
	if b.Len() == 0 {
		return "run"
	}
	return b.String()
}

func (s *runs) newChannel(ctx context.Context, tx *core.Tx, team, creator core.ID, name string, private bool) (core.ID, error) {
	id, kind, slug := core.NewID(), "public", slugify(name)
	if private {
		kind = "private"
	}
	for try := 0; ; try++ {
		tag, err := tx.Exec(ctx, `INSERT INTO channels(id,team_id,kind,slug,name,creator_id) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT (team_id,slug) WHERE team_id IS NOT NULL DO NOTHING`,
			id, team, kind, slug, name, creator)
		if err != nil {
			return id, err
		}
		if tag.RowsAffected() == 1 {
			break
		}
		if try == 3 {
			return id, core.Conflict("A channel with that name already exists. Choose another run name.")
		}
		tail := core.NewID().String()
		slug = slugify(name) + "-" + tail[len(tail)-4:]
	}
	var ch core.Channel
	if err := tx.QueryRow(ctx, `SELECT `+core.ChannelCols+` FROM channels c WHERE id=$1`, id).Scan(ch.Dest()...); err != nil {
		return id, err
	}
	to := core.ToTeam(team)
	if private {
		to = core.ToUser(creator)
	}
	return id, tx.Emit(ctx, to, "channel.created", map[string]any{"channel": ch})
}

// mayCreate applies the site's rule about who may create channels.
func (s *runs) mayCreate(c *core.Ctx, teamRole string, private bool) error {
	site := struct{ PublicChannelCreation, PrivateChannelCreation string }{}
	if err := s.app.Setting(c.Context(), "site", &site); err != nil {
		return err
	}
	rule := site.PublicChannelCreation
	if private {
		rule = site.PrivateChannelCreation
	}
	if rule == "admins" && teamRole != "admin" && !c.User.Can("teams.manage") {
		return core.Forbidden("Only team admins can create channels here, and this playbook creates one. Ask a team admin to start the run.")
	}
	return nil
}

func (s *runs) start(c *core.Ctx) error {
	p, err := s.playbookFor(c)
	if err != nil {
		return err
	}
	var in startInput
	if err := c.Bind(&in); err != nil {
		return err
	}
	if err := in.clean(); err != nil {
		return err
	}
	ctx, d := c.Context(), &p.Definition
	role, err := s.app.TeamRole(ctx, c.User, p.TeamID)
	if err != nil {
		return err
	}
	if d.Channel.Mode == "existing" {
		x, err := s.app.CanPost(ctx, c.User, d.Channel.ChannelID)
		if err != nil {
			return err
		}
		if !x.Channel.InTeam(p.TeamID) {
			return core.Conflict("The playbook's channel is in another team. Edit the playbook.")
		}
	} else if err := s.mayCreate(c, role, d.Channel.Private); err != nil {
		return err
	}
	return s.begin(c, p.TeamID, p, d.Channel.ChannelID, &in, nil)
}

// begin creates the run, its channel membership and its tasks in one transaction, then announces it. link is set for a
// run that is for an upgrade step.
func (s *runs) begin(c *core.Ctx, team core.ID, p *playbook, channel core.ID, in *startInput, link *runLink) error {
	ctx := c.Context()
	d, playbookID := &definition{}, core.ID{}
	if p != nil {
		d, playbookID = &p.Definition, p.ID
	}
	owner := in.OwnerID
	if owner.IsZero() {
		owner = c.User.ID
	}
	severity := ""
	if len(d.Severities) > 0 {
		severity = d.Severities[0]
	}
	id := core.NewID()
	var out *run
	var inv *inviter
	err := s.app.Tx(ctx, func(tx *core.Tx) error {
		if link != nil {
			if err := link.claim(ctx, tx); err != nil {
				return err
			}
		}
		if err := tx.LockOrder(ctx); err != nil {
			return err
		}
		created := channel.IsZero()
		if created {
			var err error
			if channel, err = s.newChannel(ctx, tx, team, c.User.ID, in.Name, d.Channel.Private); err != nil {
				return err
			}
			if err := tx.AddChannelMember(ctx, channel, c.User.ID, "admin", "manual"); err != nil {
				return err
			}
		}
		var err error
		if inv, err = inviterFor(ctx, tx, c.User, channel); err != nil {
			return err
		}
		role := "member"
		if created {
			role = "admin"
		}
		if ok, refusal, err := join(ctx, tx, inv, owner, role); err != nil {
			return err
		} else if !ok {
			return core.Invalid("ownerId", "That person cannot own this run: "+refusal.Msg)
		}
		invite := slices.Clone(d.Channel.InviteUserIDs)
		if len(d.Channel.InviteGroupIDs) > 0 {
			rows, err := tx.Query(ctx, `SELECT user_id FROM group_members WHERE group_id=ANY($1) LIMIT 1000`, d.Channel.InviteGroupIDs)
			if err != nil {
				return err
			}
			more, err := pgx.CollectRows(rows, pgx.RowTo[core.ID])
			if err != nil {
				return err
			}
			invite = append(invite, more...)
		}
		for _, l := range d.Checklists {
			for _, t := range l.Tasks {
				if t.Assignee != nil {
					if uid, err := core.ParseID(*t.Assignee); err == nil {
						invite = append(invite, uid)
					}
				}
			}
		}
		var missed []string
		for _, uid := range invite {
			ok, refusal, err := join(ctx, tx, inv, uid, "member")
			if err != nil {
				return err
			}
			if !ok && !slices.Contains(missed, refusal.Msg) {
				missed = append(missed, refusal.Msg)
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO runs(id,playbook_id,team_id,channel_id,name,summary,owner_id,severity,severities,update_every_minutes,next_update_at,broadcast_channel_ids,retrospective_template,creator_id)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,now()+make_interval(mins=>$10::int),$11,$12,$13)`,
			id, playbookID, team, channel, in.Name, in.Summary, owner, severity, orEmpty(d.Severities), d.UpdateEveryMinutes, orEmpty(d.BroadcastChannelIDs), d.RetrospectiveTemplate, c.User.ID); err != nil {
			return err
		}
		position := 0
		var assigned []core.ID
		for _, l := range d.Checklists {
			for _, t := range l.Tasks {
				var who core.ID
				if t.Assignee != nil {
					switch *t.Assignee {
					case "owner":
						who = owner
					case "starter":
						who = c.User.ID
					default:
						who, _ = core.ParseID(*t.Assignee)
					}
				}
				if !who.IsZero() {
					var member bool
					if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM channel_members WHERE channel_id=$1 AND user_id=$2)`, channel, who).Scan(&member); err != nil {
						return err
					}
					if !member {
						who = core.ID{}
					}
				}
				if _, err := tx.Exec(ctx, `INSERT INTO run_tasks(id,run_id,checklist,position,title,description,command,assignee_id,due_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,now()+make_interval(mins=>$9::int))`,
					core.NewID(), id, l.Name, position, t.Title, t.Description, t.Command, who, t.DueMinutes); err != nil {
					return err
				}
				position++
				assigned = append(assigned, who)
			}
		}
		if err := record(ctx, tx, id, "started", c.User.ID, core.ID{}, "Started the run"); err != nil {
			return err
		}
		if len(missed) > 0 {
			if err := record(ctx, tx, id, "note", c.User.ID, core.ID{}, "Some people were not invited. "+strings.Join(missed, " ")); err != nil {
				return err
			}
		}
		if out, err = loadRun(ctx, tx, id); err != nil {
			return err
		}
		if link != nil {
			if err := link.save(ctx, tx, id, c.User.ID); err != nil {
				return err
			}
			l := linked{*link, team}
			if err := l.changed(ctx, tx); err != nil {
				return err
			}
		}
		if err := tx.Emit(ctx, core.ToChannel(channel), "run.updated", map[string]any{"run": out}); err != nil {
			return err
		}
		return catchUp(ctx, tx, assigned...)
	})
	if err != nil {
		return err
	}
	s.app.Audit(c, "run.started", "run", id.String(), map[string]any{"name": in.Name, "playbook": playbookID.String()}, "")
	s.auditJoins(c, inv)
	// The run exists from here on; a failure to announce it or to reach Jira must not undo it.
	after := context.WithoutCancel(ctx)
	if d.CreateJira != nil {
		s.fileIssue(after, c.User, out, d.CreateJira)
	}
	s.announce(after, c.User, out, d.Welcome)
	return s.respond(c, id)
}

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func (s *runs) fileIssue(ctx context.Context, u *core.User, r *run, j *playbookJira) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	link := s.app.Cfg.PublicURL.String() + "/runs/" + r.ID.String()
	key, err := createRunIssue(ctx, s.app, u, j.Project, j.IssueType, r.Name, strings.TrimSpace(r.Summary+"\n\nRun: "+link))
	_, txErr := s.change(context.WithoutCancel(ctx), r.ID, true, func(tx *core.Tx, _ *run) error {
		if err != nil {
			why := "Check the Jira connection, then create the issue by hand."
			var ce *core.Error
			if errors.As(err, &ce) {
				why = ce.Msg
			}
			return record(ctx, tx, r.ID, "note", u.ID, core.ID{}, "The Jira issue was not created. "+why)
		}
		if _, err := tx.Exec(ctx, `UPDATE runs SET jira_key=$2 WHERE id=$1`, r.ID, key); err != nil {
			return err
		}
		return record(ctx, tx, r.ID, "jira", u.ID, core.ID{}, "Created Jira issue "+key)
	})
	if err != nil || txErr != nil {
		s.app.Log.Warn("run: jira issue", "run", r.ID.String(), "err", errors.Join(err, txErr))
	}
}

// post sends a run message as author and returns it; failures are logged, not fatal.
func (s *runs) post(ctx context.Context, author *core.User, channel core.ID, body string, props map[string]any, clientID string) *core.Message {
	if s.app.Messages == nil {
		return nil
	}
	m, err := s.app.Messages.Post(ctx, author, core.PostInput{ChannelID: channel, Kind: "run", Body: body, Props: props, ClientID: clientID, SkipAccess: true})
	if err != nil {
		s.app.Log.Warn("run: post failed", "channel", channel.String(), "err", err)
		return nil
	}
	return m
}

// announce posts the welcome message and a pinned status card.
func (s *runs) announce(ctx context.Context, u *core.User, r *run, welcome string) {
	props := map[string]any{"runId": r.ID}
	if welcome != "" {
		s.post(ctx, u, r.ChannelID, welcome, props, "")
	}
	m := s.post(ctx, u, r.ChannelID, "Run started: "+r.Name, props, "")
	if m == nil {
		return
	}
	if _, err := s.app.DB.Exec(ctx, `UPDATE runs SET status_message_id=$2 WHERE id=$1`, r.ID, m.ID); err != nil {
		s.app.Log.Warn("run: status card", "err", err)
	}
	if _, err := s.app.DB.Exec(ctx, `UPDATE messages SET pinned_at=now(), pinned_by=$2 WHERE id=$1`, m.ID, u.ID); err != nil {
		s.app.Log.Warn("run: pin status card", "err", err)
		return
	}
	if err := s.app.Messages.UpdateProps(ctx, m.ID, props); err != nil { // tells open screens about the pin
		s.app.Log.Warn("run: status card", "err", err)
	}
}

// checklist starts a run without a playbook in the channel.
func (s *runs) checklist(c *core.Ctx) error {
	ch, err := c.ParamID("id")
	if err != nil {
		return err
	}
	x, err := s.app.CanPost(c.Context(), c.User, ch)
	if err != nil {
		return err
	}
	if x.Channel.Direct() {
		return core.BadRequest("Checklists work in team channels, not in direct messages.")
	}
	var in struct {
		startInput
		Tasks []struct {
			Title string `json:"title"`
		} `json:"tasks"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	if in.Name == "" {
		in.Name = "Checklist"
	}
	if err := in.clean(); err != nil {
		return err
	}
	list := playbookList{Name: "Tasks", Tasks: []playbookTask{}}
	for _, t := range in.Tasks {
		list.Tasks = append(list.Tasks, playbookTask{Title: t.Title})
	}
	d := definition{Checklists: []playbookList{list}, Channel: playbookChannel{Mode: "existing", ChannelID: ch}}
	if err := d.clean(); err != nil {
		return err
	}
	// In a shared channel the run belongs to the channel's own team if the caller is in it, else to the one they came through.
	var team core.ID
	if err := s.app.DB.QueryRow(c.Context(), `SELECT t.team_id FROM team_members t JOIN channels c ON c.id=$1 WHERE t.user_id=$2 AND `+core.TeamHas+` ORDER BY t.team_id<>c.team_id LIMIT 1`, ch, c.User.ID).Scan(&team); err != nil {
		return err
	}
	return s.begin(c, team, &playbook{Definition: d}, ch, &in.startInput, nil)
}

// ───────── reading

func (s *runs) list(c *core.Ctx) error {
	team, err := c.ParamID("id")
	if err != nil {
		return err
	}
	if _, err := s.app.TeamRole(c.Context(), c.User, team); err != nil {
		return err
	}
	status := c.Query("status")
	if status != "" && status != "active" && status != "finished" {
		return core.BadRequest("status must be active or finished.")
	}
	// The same rule as CanRead: members, or anyone but a guest when the channel is public; then the access rule.
	rows, err := s.app.DB.Query(c.Context(), `SELECT `+runCols+`, ch.access_policy FROM runs r JOIN channels ch ON ch.id=r.channel_id
		WHERE r.team_id=$1 AND ($2='' OR r.status=$2)
		AND (EXISTS(SELECT 1 FROM channel_members m WHERE m.channel_id=ch.id AND m.user_id=$3) OR (ch.kind='public' AND NOT $4))
		ORDER BY r.status, r.started_at DESC LIMIT 500`, team, status, c.User.ID, c.User.IsGuest)
	if err != nil {
		return err
	}
	defer rows.Close()
	items := []*run{}
	for rows.Next() {
		r := &run{}
		var pol *core.Policy
		if err := rows.Scan(append(r.dest(), &pol)...); err != nil {
			return err
		}
		if pol.Allows(c.User.Attributes) {
			items = append(items, r)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return c.OK(map[string]any{"items": items, "nextCursor": ""})
}

func (s *runs) get(c *core.Ctx) error {
	r, err := s.runParam(c, false)
	if err != nil {
		return err
	}
	return s.respond(c, r.ID)
}

// syncPins copies messages pinned in the run's channel during the run into its timeline.
func (s *runs) syncPins(ctx context.Context, id core.ID) error {
	_, err := s.app.DB.Exec(ctx, `INSERT INTO run_events(run_id,kind,actor_id,message_id,at)
		SELECT r.id,'pinned',m.pinned_by,m.id,m.pinned_at FROM runs r JOIN messages m ON m.channel_id=r.channel_id
		WHERE r.id=$1 AND m.pinned_at>=r.started_at AND (r.finished_at IS NULL OR m.pinned_at<=r.finished_at) AND m.deleted_at IS NULL
		AND NOT EXISTS(SELECT 1 FROM runs o WHERE o.channel_id=m.channel_id AND o.status_message_id=m.id) ON CONFLICT (run_id,message_id) WHERE kind='pinned' DO NOTHING`, id)
	return err
}

// respond writes the run with its tasks and timeline. The caller has already checked access.
func (s *runs) respond(c *core.Ctx, id core.ID) error {
	ctx := c.Context()
	if err := s.syncPins(ctx, id); err != nil {
		return err
	}
	r, err := loadRun(ctx, s.app.DB, id)
	if err != nil {
		return err
	}
	out := runDetail{run: *r}
	rows, err := s.app.DB.Query(ctx, `SELECT `+taskCols+` FROM run_tasks WHERE run_id=$1 ORDER BY position,id`, id)
	if err != nil {
		return err
	}
	if out.Tasks, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (t runTask, err error) { err = row.Scan(t.dest()...); return }); err != nil {
		return err
	}
	// Message text is read now, never copied, so deleted and burn-on-read messages do not live on in the timeline.
	rows, err = s.app.DB.Query(ctx, `SELECT * FROM (SELECT e.id,e.kind,e.actor_id,e.message_id,
		CASE WHEN e.message_id IS NULL OR e.text<>'' AND e.kind<>'message' THEN e.text
		     WHEN m.deleted_at IS NOT NULL OR m.burn_seconds IS NOT NULL OR m.id IS NULL THEN '' ELSE left(m.body,500) END,e.at
		FROM run_events e LEFT JOIN messages m ON m.id=e.message_id AND m.channel_id=$2 WHERE e.run_id=$1 ORDER BY e.at DESC,e.id DESC LIMIT 500) x ORDER BY 6,1`, id, r.ChannelID)
	if err != nil {
		return err
	}
	if out.Timeline, err = pgx.CollectRows(rows, pgx.RowToStructByPos[runEvent]); err != nil {
		return err
	}
	out.Tasks, out.Timeline = orEmpty(out.Tasks), orEmpty(out.Timeline)
	if out.Upgrade, err = s.upgradeOf(c, id); err != nil {
		return err
	}
	return c.OK(out)
}

// ───────── changing

// field reads one member of a PATCH body; present is false when it was not sent.
func field[T any](body map[string]json.RawMessage, name string, into *T) (present bool, err error) {
	raw, ok := body[name]
	if !ok {
		return false, nil
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return false, core.Invalid(name, "The value of "+name+" is not valid.")
	}
	return true, nil
}

type runPatch struct {
	name, summary, severity, retrospective *string
	owner                                  *core.ID
	every                                  *int
	setEvery                               bool
}

func (s *runs) patch(c *core.Ctx) error {
	r, err := s.runParam(c, true)
	if err != nil {
		return err
	}
	body := map[string]json.RawMessage{}
	if err := c.Bind(&body); err != nil {
		return err
	}
	var p runPatch
	var e1, e2, e3, e4, e5, e6 error
	_, e1 = field(body, "name", &p.name)
	_, e2 = field(body, "summary", &p.summary)
	_, e3 = field(body, "severity", &p.severity)
	_, e4 = field(body, "retrospective", &p.retrospective)
	_, e5 = field(body, "ownerId", &p.owner)
	p.setEvery, e6 = field(body, "updateEveryMinutes", &p.every)
	if err := errors.Join(e1, e2, e3, e4, e5, e6); err != nil {
		return err
	}
	ctx, me := c.Context(), c.User.ID
	var inv *inviter
	_, err = s.change(ctx, r.ID, true, func(tx *core.Tx, r *run) error {
		if r.Status == "finished" && (p.owner != nil || p.severity != nil || p.setEvery) {
			return core.Conflict("This run is finished. Restore it before changing its owner, severity or update timer.")
		}
		set := func(sql string, v any) error { _, err := tx.Exec(ctx, sql, r.ID, v); return err }
		if p.name != nil && strings.TrimSpace(*p.name) != r.Name {
			n := strings.TrimSpace(*p.name)
			if n == "" || len([]rune(n)) > 100 {
				return core.Invalid("name", "Give the run a name of up to 100 characters.")
			}
			if err := errors.Join(set(`UPDATE runs SET name=$2 WHERE id=$1`, n), record(ctx, tx, r.ID, "renamed", me, core.ID{}, "Renamed the run to “"+n+"”")); err != nil {
				return err
			}
		}
		if p.summary != nil && *p.summary != r.Summary {
			if len(*p.summary) > 10000 {
				return core.Invalid("summary", "Keep the summary under 10000 characters.")
			}
			if err := errors.Join(set(`UPDATE runs SET summary=$2 WHERE id=$1`, *p.summary), record(ctx, tx, r.ID, "summary", me, core.ID{}, "Changed the summary")); err != nil {
				return err
			}
		}
		if p.severity != nil && *p.severity != r.Severity {
			if *p.severity != "" && len(r.Severities) > 0 && !slices.Contains(r.Severities, *p.severity) {
				return core.Invalid("severity", "Choose one of: "+strings.Join(r.Severities, ", ")+".")
			}
			v := core.Truncate(*p.severity, 40)
			text := "Set severity to " + v
			if v == "" {
				text = "Cleared the severity"
			}
			if err := errors.Join(set(`UPDATE runs SET severity=$2 WHERE id=$1`, v), record(ctx, tx, r.ID, "severity", me, core.ID{}, text)); err != nil {
				return err
			}
		}
		if p.owner != nil && *p.owner != r.OwnerID {
			if p.owner.IsZero() {
				return core.Invalid("ownerId", "A run needs an owner. Choose another person.")
			}
			var err error
			if inv, err = inviterFor(ctx, tx, c.User, r.ChannelID); err != nil {
				return err
			}
			ok, refusal, err := join(ctx, tx, inv, *p.owner, "member")
			if err != nil {
				return err
			}
			if !ok {
				return core.Invalid("ownerId", "That person cannot own this run: "+refusal.Msg)
			}
			var name string
			if err := tx.QueryRow(ctx, `SELECT username FROM users WHERE id=$1`, *p.owner).Scan(&name); err != nil {
				return err
			}
			if err := errors.Join(set(`UPDATE runs SET owner_id=$2, update_reminded_at=NULL WHERE id=$1`, *p.owner), record(ctx, tx, r.ID, "owner", me, core.ID{}, "Made @"+name+" the owner")); err != nil {
				return err
			}
			if err := catchUp(ctx, tx, r.OwnerID, *p.owner); err != nil {
				return err
			}
		}
		if p.setEvery {
			every := p.every
			if every != nil && *every == 0 {
				every = nil
			}
			if every != nil && (*every < 5 || *every > 43200) {
				return core.Invalid("updateEveryMinutes", "Status updates can be due every 5 minutes to 30 days.")
			}
			if _, err := tx.Exec(ctx, `UPDATE runs SET update_every_minutes=$2, next_update_at=now()+make_interval(mins=>$2::int), update_reminded_at=NULL WHERE id=$1`, r.ID, every); err != nil {
				return err
			}
			text := "Turned off the update timer"
			if every != nil {
				text = fmt.Sprintf("Set status updates to every %d minutes", *every)
			}
			if err := record(ctx, tx, r.ID, "timer", me, core.ID{}, text); err != nil {
				return err
			}
		}
		if p.retrospective != nil && *p.retrospective != r.Retrospective {
			if len(*p.retrospective) > 100000 {
				return core.Invalid("retrospective", "Keep the retrospective under 100000 characters.")
			}
			done := r.Status == "finished" && strings.TrimSpace(*p.retrospective) != "" && strings.TrimSpace(*p.retrospective) != strings.TrimSpace(r.template)
			if _, err := tx.Exec(ctx, `UPDATE runs SET retrospective=$2, retrospective_done_at=CASE WHEN $3 THEN now() ELSE NULL END WHERE id=$1`, r.ID, *p.retrospective, done); err != nil {
				return err
			}
			if done && r.RetrospectiveDoneAt == nil {
				return record(ctx, tx, r.ID, "retrospective", me, core.ID{}, "Wrote the retrospective")
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.auditJoins(c, inv)
	return s.respond(c, r.ID)
}

func (s *runs) postUpdate(c *core.Ctx) error {
	r, err := s.runParam(c, true)
	if err != nil {
		return err
	}
	var in struct {
		Text          string `json:"text"`
		NextInMinutes *int   `json:"nextInMinutes"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	in.Text = strings.TrimSpace(in.Text)
	if in.Text == "" || len(in.Text) > 10000 {
		return core.Invalid("text", "Write an update of up to 10000 characters.")
	}
	if n := in.NextInMinutes; n != nil && (*n < 0 || *n > 43200) {
		return core.Invalid("nextInMinutes", "The next update can be due within 30 days.")
	}
	ctx := c.Context()
	out, err := s.change(ctx, r.ID, false, func(tx *core.Tx, r *run) error {
		next := r.UpdateEveryMinutes
		if in.NextInMinutes != nil {
			next = in.NextInMinutes
		}
		if next != nil && *next == 0 {
			next = nil
		}
		if _, err := tx.Exec(ctx, `UPDATE runs SET next_update_at=now()+make_interval(mins=>$2::int), update_reminded_at=NULL WHERE id=$1`, r.ID, next); err != nil {
			return err
		}
		return record(ctx, tx, r.ID, "update", c.User.ID, core.ID{}, in.Text)
	})
	if err != nil {
		return err
	}
	after := context.WithoutCancel(ctx)
	body := "**Status update: " + out.Name + "**"
	if out.Severity != "" {
		body += " (" + out.Severity + ")"
	}
	body += "\n\n" + in.Text
	s.post(after, c.User, out.ChannelID, body, map[string]any{"runId": out.ID}, "")
	rows, err := s.app.DB.Query(after, `SELECT id FROM channels WHERE id=ANY($1) AND id<>$2 AND (team_id=$3 OR $3=ANY(shared_team_ids)) AND archived_at IS NULL`, out.broadcast, out.ChannelID, out.TeamID)
	if err != nil {
		return err
	}
	targets, err := pgx.CollectRows(rows, pgx.RowTo[core.ID])
	if err != nil {
		return err
	}
	for _, ch := range targets { // no runId: readers there may not be able to open the run
		s.post(after, c.User, ch, body, nil, "")
	}
	return s.respond(c, r.ID)
}

func (s *runs) finish(c *core.Ctx) error  { return s.setStatus(c, "finished") }
func (s *runs) restore(c *core.Ctx) error { return s.setStatus(c, "active") }

// setStatus finishes or restores a run. Doing either twice changes nothing.
func (s *runs) setStatus(c *core.Ctx, status string) error {
	r, err := s.runParam(c, true)
	if err != nil {
		return err
	}
	ctx := c.Context()
	if err := s.syncPins(ctx, r.ID); err != nil {
		return err
	}
	changed := false
	out, err := s.change(ctx, r.ID, true, func(tx *core.Tx, r *run) error {
		if r.Status == status {
			return nil
		}
		changed = true
		sql, text := `UPDATE runs SET status='active', finished_at=NULL, retrospective_done_at=NULL, next_update_at=now()+make_interval(mins=>update_every_minutes), update_reminded_at=NULL WHERE id=$1`, "Restored the run"
		kind := "restored"
		if status == "finished" {
			sql, text, kind = `UPDATE runs SET status='finished', finished_at=now(), next_update_at=NULL,
				retrospective=CASE WHEN retrospective='' THEN retrospective_template ELSE retrospective END WHERE id=$1`, "Finished the run", "finished"
		}
		if _, err := tx.Exec(ctx, sql, r.ID); err != nil {
			return err
		}
		if err := record(ctx, tx, r.ID, kind, c.User.ID, core.ID{}, text); err != nil {
			return err
		}
		who, err := assignees(ctx, tx, r.ID)
		if err != nil {
			return err
		}
		return catchUp(ctx, tx, who...)
	})
	if err != nil {
		return err
	}
	if changed {
		s.app.Audit(c, "run."+status, "run", r.ID.String(), map[string]any{"name": out.Name}, "")
		body := "Run restored: " + out.Name
		if status == "finished" {
			body = "Run finished: " + out.Name + ". Write the retrospective while the details are fresh."
			var owner string
			if s.app.DB.QueryRow(ctx, `SELECT username FROM users WHERE id=$1`, out.OwnerID).Scan(&owner) == nil {
				body = "@" + owner + " " + body
			}
		}
		s.post(context.WithoutCancel(ctx), c.User, out.ChannelID, body, map[string]any{"runId": out.ID}, "")
	}
	return s.respond(c, r.ID)
}

// ───────── tasks

var taskStates = map[string]string{"open": "Reopened", "in_progress": "Started", "done": "Completed", "skipped": "Skipped"}

// checkAssignee makes sure the person is in the run's channel, adding them when they may be.
func checkAssignee(ctx context.Context, tx *core.Tx, inv *inviter, who core.ID) (string, error) {
	ok, refusal, err := join(ctx, tx, inv, who, "member")
	if err != nil {
		return "", err
	}
	if !ok {
		return "", core.Invalid("assigneeId", "That person cannot take this task: "+refusal.Msg)
	}
	var name string
	err = tx.QueryRow(ctx, `SELECT username FROM users WHERE id=$1`, who).Scan(&name)
	return name, err
}

type taskPatch struct {
	Title, Description, Command, State, Checklist *string
	Position                                      *int
	Assignee                                      core.ID
	DueAt                                         *time.Time
	setAssignee, setDue                           bool
}

func bindTask(c *core.Ctx) (*taskPatch, error) {
	body := map[string]json.RawMessage{}
	if err := c.Bind(&body); err != nil {
		return nil, err
	}
	p := &taskPatch{}
	var errs [8]error
	_, errs[0] = field(body, "title", &p.Title)
	_, errs[1] = field(body, "description", &p.Description)
	_, errs[2] = field(body, "command", &p.Command)
	_, errs[3] = field(body, "state", &p.State)
	_, errs[4] = field(body, "checklist", &p.Checklist)
	_, errs[5] = field(body, "position", &p.Position)
	p.setAssignee, errs[6] = field(body, "assigneeId", &p.Assignee)
	p.setDue, errs[7] = field(body, "dueAt", &p.DueAt)
	if err := errors.Join(errs[:]...); err != nil {
		return nil, err
	}
	trim := func(s *string, limit int, name string, required bool) error {
		if s == nil {
			return nil
		}
		*s = strings.TrimSpace(*s)
		if len(*s) > limit || required && *s == "" {
			return core.Invalid(name, fmt.Sprintf("The %s must be 1 to %d characters.", name, limit))
		}
		return nil
	}
	if p.State != nil && taskStates[*p.State] == "" {
		return nil, core.Invalid("state", "The state must be open, in_progress, done or skipped.")
	}
	return p, errors.Join(trim(p.Title, 300, "title", true), trim(p.Checklist, 200, "checklist", true), trim(p.Description, 10000, "description", false), trim(p.Command, 4000, "command", false))
}

// place moves a task to index at within its checklist and renumbers the run's tasks. It returns the
// other tasks whose number changed.
func place(ctx context.Context, tx *core.Tx, runID, task core.ID, checklist string, at int) (moved []core.ID, err error) {
	rows, err := tx.Query(ctx, `SELECT id,checklist FROM run_tasks WHERE run_id=$1 ORDER BY position,id`, runID)
	if err != nil {
		return nil, err
	}
	type item struct {
		ID   core.ID
		List string
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[item])
	if err != nil {
		return nil, err
	}
	all = slices.DeleteFunc(all, func(i item) bool { return i.ID == task })
	// Checklists stay in the order they first appear; the task goes to slot `at` of its list.
	insert, seen := len(all), 0
	for i, it := range all {
		if it.List != checklist {
			continue
		}
		if seen == at {
			insert = i
			break
		}
		seen++
		insert = i + 1
	}
	all = slices.Insert(all, insert, item{task, checklist})
	ids := make([]core.ID, len(all))
	for i, it := range all {
		ids[i] = it.ID
	}
	rows, err = tx.Query(ctx, `UPDATE run_tasks t SET position=x.n-1 FROM unnest($1::uuid[]) WITH ORDINALITY x(id,n) WHERE t.id=x.id AND t.position<>x.n-1 RETURNING t.id`, ids)
	if err != nil {
		return nil, err
	}
	moved, err = pgx.CollectRows(rows, pgx.RowTo[core.ID])
	return slices.DeleteFunc(moved, func(id core.ID) bool { return id == task }), err
}

func emitTask(ctx context.Context, tx *core.Tx, r *run, id core.ID) (*runTask, error) {
	t := &runTask{}
	if err := tx.QueryRow(ctx, `SELECT `+taskCols+` FROM run_tasks WHERE id=$1`, id).Scan(t.dest()...); err != nil {
		return nil, err
	}
	return t, tx.Emit(ctx, core.ToChannel(r.ChannelID), "run.task", map[string]any{"runId": r.ID, "task": t})
}

func (s *runs) addTask(c *core.Ctx) error {
	r, err := s.runParam(c, true)
	if err != nil {
		return err
	}
	p, err := bindTask(c)
	if err != nil {
		return err
	}
	if p.Title == nil {
		return core.Invalid("title", "Give the task a title.")
	}
	val := func(s *string, def string) string {
		if s == nil {
			return def
		}
		return *s
	}
	ctx := c.Context()
	var out *runTask
	var inv *inviter
	_, err = s.change(ctx, r.ID, false, func(tx *core.Tx, r *run) error {
		if r.TaskCounts.Total >= 500 {
			return core.Conflict("A run can have at most 500 tasks.")
		}
		if !p.Assignee.IsZero() {
			var err error
			if inv, err = inviterFor(ctx, tx, c.User, r.ChannelID); err != nil {
				return err
			}
			if _, err := checkAssignee(ctx, tx, inv, p.Assignee); err != nil {
				return err
			}
		}
		list := val(p.Checklist, "Tasks")
		id := core.NewID()
		if _, err := tx.Exec(ctx, `INSERT INTO run_tasks(id,run_id,checklist,position,title,description,command,assignee_id,due_at,state,changed_by,changed_at)
			VALUES($1,$2,$3,(SELECT COALESCE(max(position),-1)+1 FROM run_tasks WHERE run_id=$2),$4,$5,$6,$7,$8,$9,$10,now())`,
			id, r.ID, list, *p.Title, val(p.Description, ""), val(p.Command, ""), p.Assignee, p.DueAt, val(p.State, "open"), c.User.ID); err != nil {
			return err
		}
		at := 1 << 30
		if p.Position != nil {
			at = max(*p.Position, 0)
		}
		if _, err := place(ctx, tx, r.ID, id, list, at); err != nil {
			return err
		}
		if err := record(ctx, tx, r.ID, "task", c.User.ID, core.ID{}, "Added “"+*p.Title+"”"); err != nil {
			return err
		}
		if out, err = emitTask(ctx, tx, r, id); err != nil {
			return err
		}
		return catchUp(ctx, tx, p.Assignee)
	})
	if err != nil {
		return err
	}
	s.auditJoins(c, inv)
	return c.OK(out)
}

// taskRun finds the run of a task and checks that the caller may change it.
func (s *runs) taskRun(c *core.Ctx) (core.ID, *run, error) {
	id, err := c.ParamID("id")
	if err != nil {
		return id, nil, err
	}
	var runID core.ID
	err = s.app.DB.QueryRow(c.Context(), `SELECT run_id FROM run_tasks WHERE id=$1`, id).Scan(&runID)
	if core.IsNoRows(err) {
		return id, nil, core.NotFound("That task")
	}
	if err != nil {
		return id, nil, err
	}
	r, err := s.runFor(c, runID, true)
	var ce *core.Error
	if errors.As(err, &ce) && ce.Status == 404 {
		return id, nil, core.NotFound("That task")
	}
	return id, r, err
}

func (s *runs) patchTask(c *core.Ctx) error {
	id, r, err := s.taskRun(c)
	if err != nil {
		return err
	}
	p, err := bindTask(c)
	if err != nil {
		return err
	}
	ctx, me := c.Context(), c.User.ID
	var out *runTask
	var inv *inviter
	_, err = s.change(ctx, r.ID, false, func(tx *core.Tx, r *run) error {
		var old runTask
		if err := tx.QueryRow(ctx, `SELECT `+taskCols+` FROM run_tasks WHERE id=$1 FOR UPDATE`, id).Scan(old.dest()...); core.IsNoRows(err) {
			return core.NotFound("That task")
		} else if err != nil {
			return err
		}
		t := old
		for _, f := range []struct {
			to   *string
			from *string
		}{{&t.Title, p.Title}, {&t.Description, p.Description}, {&t.Command, p.Command}, {&t.State, p.State}, {&t.Checklist, p.Checklist}} {
			if f.from != nil {
				*f.to = *f.from
			}
		}
		if p.setAssignee {
			t.AssigneeID = p.Assignee
		}
		if p.setDue {
			t.DueAt = p.DueAt
		}
		var events []string
		if t.State != old.State {
			events = append(events, taskStates[t.State]+" “"+t.Title+"”")
		}
		if t.AssigneeID != old.AssigneeID {
			if t.AssigneeID.IsZero() {
				events = append(events, "Unassigned “"+t.Title+"”")
			} else {
				var err error
				if inv, err = inviterFor(ctx, tx, c.User, r.ChannelID); err != nil {
					return err
				}
				name, err := checkAssignee(ctx, tx, inv, t.AssigneeID)
				if err != nil {
					return err
				}
				events = append(events, "Assigned “"+t.Title+"” to @"+name)
			}
		}
		sameDue := t.DueAt == nil && old.DueAt == nil || t.DueAt != nil && old.DueAt != nil && t.DueAt.Equal(*old.DueAt)
		rearm := !sameDue || t.AssigneeID != old.AssigneeID
		if _, err := tx.Exec(ctx, `UPDATE run_tasks SET checklist=$2,title=$3,description=$4,command=$5,assignee_id=$6,due_at=$7,state=$8,
			changed_by=CASE WHEN $9 THEN $10 ELSE changed_by END, changed_at=CASE WHEN $9 THEN now() ELSE changed_at END,
			reminded_at=CASE WHEN $11 THEN NULL ELSE reminded_at END WHERE id=$1`,
			id, t.Checklist, t.Title, t.Description, t.Command, t.AssigneeID, t.DueAt, t.State, t.State != old.State, me, rearm); err != nil {
			return err
		}
		if p.Position != nil || t.Checklist != old.Checklist {
			at := 1 << 30
			if p.Position != nil {
				at = max(*p.Position, 0)
			}
			moved, err := place(ctx, tx, r.ID, id, t.Checklist, at)
			if err != nil {
				return err
			}
			// Others moved too; publish every task whose number changed.
			for _, o := range moved {
				if _, err := emitTask(ctx, tx, r, o); err != nil {
					return err
				}
			}
		}
		for _, e := range events {
			if err := record(ctx, tx, r.ID, "task", me, core.ID{}, e); err != nil {
				return err
			}
		}
		if out, err = emitTask(ctx, tx, r, id); err != nil {
			return err
		}
		return catchUp(ctx, tx, old.AssigneeID, t.AssigneeID)
	})
	if err != nil {
		return err
	}
	s.auditJoins(c, inv)
	return c.OK(out)
}

func (s *runs) deleteTask(c *core.Ctx) error {
	id, r, err := s.taskRun(c)
	if err != nil {
		return err
	}
	ctx := c.Context()
	_, err = s.change(ctx, r.ID, false, func(tx *core.Tx, r *run) error {
		var title string
		var who core.ID
		err := tx.QueryRow(ctx, `DELETE FROM run_tasks WHERE id=$1 RETURNING title,assignee_id`, id).Scan(&title, &who)
		if core.IsNoRows(err) {
			return core.NotFound("That task")
		}
		if err != nil {
			return err
		}
		if err := record(ctx, tx, r.ID, "task", c.User.ID, core.ID{}, "Removed “"+title+"”"); err != nil {
			return err
		}
		return catchUp(ctx, tx, who)
	})
	if err != nil {
		return err
	}
	return c.NoContent()
}

func (s *runs) addTimeline(c *core.Ctx) error {
	r, err := s.runParam(c, true)
	if err != nil {
		return err
	}
	var in struct {
		MessageID core.ID `json:"messageId"`
		Text      string  `json:"text"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	in.Text = strings.TrimSpace(in.Text)
	if len(in.Text) > 4000 {
		return core.Invalid("text", "Keep a timeline note under 4000 characters.")
	}
	ctx, kind := c.Context(), "note"
	if !in.MessageID.IsZero() {
		// Only this channel's messages: anything else would show one channel's words to another's members.
		var ok bool
		if err := s.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE id=$1 AND channel_id=$2 AND deleted_at IS NULL)`, in.MessageID, r.ChannelID).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return core.Invalid("messageId", "Only messages from the run's channel can go on its timeline.")
		}
		kind, in.Text = "message", ""
	} else if in.Text == "" {
		return core.Invalid("text", "Write a note or choose a message.")
	}
	if _, err := s.change(ctx, r.ID, true, func(tx *core.Tx, r *run) error {
		return record(ctx, tx, r.ID, kind, c.User.ID, in.MessageID, in.Text)
	}); err != nil {
		return err
	}
	return s.respond(c, r.ID)
}
