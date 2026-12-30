package work

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"muster/internal/core"

	"github.com/jackc/pgx/v5"
)

// What runs where: a record per environment and app of the version, image digest, state, who looks after it and the
// decision behind it. Reports come from outside. Muster deploys, approves and pauses nothing.

const (
	maxRunningEntries = 5000 // per team
	maxDigests        = 10
	runningKeepDays   = 400
	runningPage       = 50
)

// runningKeep is how many history rows one entry keeps of each kind, 200 in all. Each kind has its own share, so a state
// that flaps cannot push out the version changes.
var runningKeep = map[string]int{"version": 100, "state": 60, "owner": 20, "decision": 20}

var (
	imageDigest   = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	runningStates = []string{"healthy", "progressing", "failing", "unknown"}
)

func registerRunning(s *upgradeSvc) {
	s.app.Handle("PUT /api/v1/teams/{id}/running", s.report, core.NoGuests(), core.Rate(120))
	s.app.Handle("GET /api/v1/teams/{id}/running", s.listRunning, core.NoGuests())
	s.app.Handle("PATCH /api/v1/teams/{id}/running", s.editRunning, core.NoGuests(), core.Rate(60))
	s.app.Handle("DELETE /api/v1/teams/{id}/running", s.removeRunning, core.NoGuests(), core.Rate(60))
	s.app.Handle("GET /api/v1/teams/{id}/running/history", s.runningHistory, core.NoGuests())
	s.app.Job("running-history", time.Hour, func(ctx context.Context) error {
		_, err := s.app.DB.Exec(ctx, `DELETE FROM running_events WHERE at<now()-make_interval(days=>$1)`, runningKeepDays)
		return err
	})
}

type runningVersion struct {
	Environment  string     `json:"environment"`
	App          string     `json:"app"`
	Versions     []string   `json:"versions"`
	Digests      []string   `json:"digests"`
	State        string     `json:"state"`
	StateSince   *time.Time `json:"stateSince"`
	HealthySince *time.Time `json:"healthySince"` // null unless healthy
	ChangedAt    time.Time  `json:"changedAt"`    // when this version or digest was first seen
	OwnerID      core.ID    `json:"ownerId"`
	DecisionID   core.ID    `json:"decisionId"` // null too when the reader may not see the message
	ReportedAt   time.Time  `json:"reportedAt"`
	ReporterID   core.ID    `json:"reporterId"`
}

const runningCols = `r.environment,r.app,r.versions,r.digests,r.state,r.state_since,r.healthy_since,r.changed_at,r.owner_id,r.decision_id,r.reported_at,r.reporter_id`

func collectRunning(rows pgx.Rows, err error) ([]runningVersion, error) {
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[runningVersion])
	if out == nil {
		out = []runningVersion{}
	}
	return out, err
}

func loadRunning(ctx context.Context, q dbtx, team core.ID) ([]runningVersion, error) {
	return collectRunning(q.Query(ctx, `SELECT `+runningCols+` FROM running_versions r WHERE r.team_id=$1 ORDER BY r.app,r.environment`, team))
}

func loadOneRunning(ctx context.Context, q dbtx, team core.ID, env, app, lock string) (*runningVersion, error) {
	l, err := collectRunning(q.Query(ctx, `SELECT `+runningCols+` FROM running_versions r WHERE r.team_id=$1 AND r.environment=$2 AND r.app=$3 `+lock, team, env, app))
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, core.NotFound("That entry")
	}
	return &l[0], nil
}

// lockRunning lets one change of a team's record happen at a time, and gives the time of this one.
func lockRunning(ctx context.Context, tx *core.Tx, team core.ID) (now time.Time, err error) {
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,7312))`, team.String()); err != nil {
		return
	}
	err = tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now)
	return
}

// logRunning queues one history row, and drops the oldest of its kind beyond the share.
func logRunning(b *pgx.Batch, team core.ID, what string, r *runningVersion, by core.ID, at time.Time) {
	b.Queue(`INSERT INTO running_events(team_id,environment,app,at,what,versions,digests,state,owner_id,decision_id,user_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		team, r.Environment, r.App, at, what, r.Versions, r.Digests, r.State, orNull(r.OwnerID), orNull(r.DecisionID), orNull(by))
	b.Queue(`DELETE FROM running_events WHERE id IN (SELECT id FROM running_events WHERE team_id=$1 AND environment=$2 AND app=$3 AND what=$4 ORDER BY id DESC OFFSET $5)`,
		team, r.Environment, r.App, what, runningKeep[what])
}

func runningEvent(team core.ID, env, app string) map[string]any {
	return map[string]any{"teamId": team, "environment": env, "app": app}
}

// ───────── reports

type runningItem struct {
	Environment string   `json:"environment"`
	App         string   `json:"app"`
	Version     string   `json:"version"`
	Versions    []string `json:"versions"` // during a rollout both run
	Digest      string   `json:"digest"`
	Digests     []string `json:"digests"`
	State       string   `json:"state"`
}

// add appends what is not in the list yet, keeping the order in which it was sent.
func add(l []string, v ...string) []string {
	for _, x := range v {
		if !slices.Contains(l, x) {
			l = append(l, x)
		}
	}
	return l
}
func sameSet(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

func (i *runningItem) check() error {
	i.Environment, i.App = strings.TrimSpace(i.Environment), strings.TrimSpace(i.App)
	all := i.Versions
	if i.Version != "" {
		all = append(all, i.Version)
	}
	if i.Environment == "" || i.App == "" || len(i.Environment) > 60 || len(i.App) > 80 || len(all) == 0 || len(all) > 10 {
		return core.BadRequest("Each item needs an environment, an app and 1 to 10 versions.")
	}
	for _, v := range all {
		if v == "" || len(v) > 80 || strings.ContainsAny(v, " \n\r\t") {
			return core.BadRequest("%q is not a version.", core.Truncate(v, 80))
		}
	}
	i.Versions = add([]string{}, all...)
	digests := i.Digests
	if i.Digest != "" {
		digests = append(digests, i.Digest)
	}
	i.Digests = []string{}
	for _, d := range digests {
		if d = strings.ToLower(strings.TrimSpace(d)); !imageDigest.MatchString(d) {
			return core.BadRequest("%q is not an image digest. Write sha256: and 64 hex digits.", core.Truncate(d, 80))
		}
		i.Digests = add(i.Digests, d)
	}
	if len(i.Digests) > maxDigests {
		return core.BadRequest("Send at most %d digests for one item.", maxDigests)
	}
	if i.State != "" && !slices.Contains(runningStates, i.State) {
		return core.BadRequest("%q is not a state. Send healthy, progressing, failing or unknown.", core.Truncate(i.State, 40))
	}
	return nil
}

// next is the entry after a report, and what kind of change it is: "" when only the time of the report is new.
func next(old *runningVersion, i *runningItem, now time.Time) (runningVersion, string) {
	n := runningVersion{Environment: i.Environment, App: i.App, State: "unknown", Versions: i.Versions, Digests: i.Digests}
	newImage := true
	if old != nil {
		n = *old
		versions := !sameSet(old.Versions, i.Versions)
		newImage = versions || (len(i.Digests) > 0 && !sameSet(old.Digests, i.Digests))
		if versions {
			n.Versions, n.Digests = i.Versions, i.Digests // the old digest belongs to the old version
		} else if newImage {
			n.Digests = i.Digests
		}
	}
	if i.State != "" {
		n.State = i.State
	} else if newImage {
		n.State = "unknown" // until something says otherwise
	}
	stateChanged := old == nil || n.State != old.State
	if newImage {
		n.ChangedAt = now
	}
	if (stateChanged || newImage) && (i.State != "" || (old != nil && old.StateSince != nil)) {
		n.StateSince = &now
	}
	switch {
	case n.State != "healthy":
		n.HealthySince = nil
	case stateChanged || newImage || n.HealthySince == nil:
		n.HealthySince = &now
	}
	switch {
	case newImage:
		return n, "version"
	case stateChanged:
		return n, "state"
	}
	return n, ""
}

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
		Items []runningItem `json:"items"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	if len(in.Items) == 0 || len(in.Items) > 500 {
		return core.BadRequest("Send 1 to 500 items.")
	}
	type key struct{ env, app string }
	items, at := []*runningItem{}, map[key]int{}
	var envs, names []string
	for n := range in.Items {
		i := &in.Items[n]
		if err := i.check(); err != nil {
			return err
		}
		k := key{i.Environment, i.App}
		if had, ok := at[k]; ok {
			items[had] = i // the same entry twice: the last one counts
			continue
		}
		at[k] = len(items)
		items, envs, names = append(items, i), append(envs, i.Environment), append(names, i.App)
	}
	apps := map[string]bool{}
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		now, err := lockRunning(ctx, tx, team)
		if err != nil {
			return err
		}
		have, err := collectRunning(tx.Query(ctx, `SELECT `+runningCols+` FROM running_versions r JOIN unnest($2::text[],$3::text[]) k(environment,app) USING (environment,app) WHERE r.team_id=$1 FOR UPDATE OF r`, team, envs, names))
		if err != nil {
			return err
		}
		old := map[key]*runningVersion{}
		for n := range have {
			old[key{have[n].Environment, have[n].App}] = &have[n]
		}
		data, events := &pgx.Batch{}, tx.Writes()
		added, changed := 0, false
		for _, i := range items {
			o := old[key{i.Environment, i.App}]
			n, what := next(o, i, now)
			if what == "" {
				if now.Sub(o.ReportedAt) >= time.Minute {
					data.Queue(`UPDATE running_versions SET reported_at=$4,reporter_id=$5 WHERE team_id=$1 AND environment=$2 AND app=$3`, team, i.Environment, i.App, now, c.User.ID)
				}
				continue
			}
			if o == nil {
				added++
			}
			if o == nil || !sameSet(o.Versions, n.Versions) {
				apps[i.App] = true
			}
			data.Queue(`INSERT INTO running_versions(team_id,environment,app,versions,digests,state,state_since,healthy_since,changed_at,reported_at,reporter_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
				ON CONFLICT(team_id,environment,app) DO UPDATE SET versions=$4,digests=$5,state=$6,state_since=$7,healthy_since=$8,changed_at=$9,reported_at=$10,reporter_id=$11`,
				team, n.Environment, n.App, n.Versions, n.Digests, n.State, n.StateSince, n.HealthySince, n.ChangedAt, now, c.User.ID)
			logRunning(data, team, what, &n, c.User.ID, now)
			events.Emit(core.ToTeam(team), "running.changed", runningEvent(team, n.Environment, n.App))
			changed = true
		}
		if data.Len() > 0 {
			if err := tx.SendBatch(ctx, data).Close(); err != nil {
				return err
			}
		}
		if added > 0 {
			var total int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM running_versions WHERE team_id=$1`, team).Scan(&total); err != nil {
				return err
			}
			if total > maxRunningEntries {
				return core.Conflict("This team already has %d reported versions.", maxRunningEntries)
			}
		}
		if !changed {
			return nil
		}
		return events.Send(ctx) // last: from here other writers of the server wait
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

// ───────── reading

type runningDecision struct {
	ChannelID core.ID `json:"channelId"`
	Text      string  `json:"text"` // the first line
	Ended     bool    `json:"ended"`
}

func isNotFound(err error) bool {
	var e *core.Error
	return errors.As(err, &e) && e.Status == 404
}

// firstLine is what a list shows of a decision: the first line with words in it, without its Markdown markers.
func firstLine(body string) string {
	for l := range strings.Lines(body) {
		if l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "#>-* ")); l != "" {
			return core.Truncate(strings.ReplaceAll(l, "**", ""), 200)
		}
	}
	return ""
}

// readDecisions returns those of the messages that u can read. A message that lost its mark no longer stands.
func (s *upgradeSvc) readDecisions(ctx context.Context, u *core.User, ids []core.ID) (map[core.ID]runningDecision, error) {
	out := map[core.ID]runningDecision{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.app.DB.Query(ctx, `SELECT id,channel_id,body,COALESCE(props->'mark'->>'kind'='decision' AND props->'mark'->>'ended' IS NULL,false)
		FROM messages WHERE id=ANY($1) AND deleted_at IS NULL AND burn_seconds IS NULL`, ids)
	if err != nil {
		return nil, err
	}
	type found struct {
		ID, Channel core.ID
		Body        string
		Stands      bool
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[found])
	if err != nil {
		return nil, err
	}
	can := map[core.ID]bool{}
	for _, m := range all {
		ok, known := can[m.Channel]
		if !known {
			_, err := s.app.CanRead(ctx, u, m.Channel)
			if ok = err == nil; !ok && !isNotFound(err) {
				return nil, err
			}
			can[m.Channel] = ok
		}
		if ok {
			out[m.ID] = runningDecision{m.Channel, firstLine(m.Body), !m.Stands}
		}
	}
	return out, nil
}

// hideDecisions clears the ids of decisions the reader may not see, and returns the ones they may.
func (s *upgradeSvc) hideDecisions(ctx context.Context, u *core.User, items []runningVersion) (map[core.ID]runningDecision, error) {
	var ids []core.ID
	for _, r := range items {
		if !r.DecisionID.IsZero() {
			ids = append(ids, r.DecisionID)
		}
	}
	seen, err := s.readDecisions(ctx, u, ids)
	if err != nil {
		return nil, err
	}
	for n := range items {
		if _, ok := seen[items[n].DecisionID]; !ok {
			items[n].DecisionID = core.ID{}
		}
	}
	return seen, nil
}

func (s *upgradeSvc) teamOf(c *core.Ctx) (core.ID, error) {
	team, err := c.ParamID("id")
	if err != nil {
		return team, err
	}
	_, err = s.app.TeamRole(c.Context(), c.User, team)
	return team, err
}

func (s *upgradeSvc) listRunning(c *core.Ctx) error {
	team, err := s.teamOf(c)
	if err != nil {
		return err
	}
	ctx := c.Context()
	owner, state, q := c.Query("owner"), c.Query("state"), strings.ToLower(strings.TrimSpace(c.Query("q")))
	var want core.ID
	switch owner {
	case "", "none":
	case "me":
		want = c.User.ID
	default:
		if want, err = core.ParseID(owner); err != nil {
			return core.Invalid("owner", "Send a person's id, me or none.")
		}
	}
	if state != "" && !slices.Contains(runningStates, state) {
		return core.Invalid("state", "Send healthy, progressing, failing or unknown.")
	}
	all, err := loadRunning(ctx, s.app.DB, team)
	if err != nil {
		return err
	}
	var people []core.ID
	for _, r := range all {
		people = append(people, r.OwnerID, r.ReporterID)
	}
	users, err := s.app.WireUsers(ctx, people...)
	if err != nil {
		return err
	}
	name := map[core.ID]string{}
	for _, u := range users {
		name[u.ID] = strings.ToLower(u.DisplayName + "\n" + u.Username)
	}
	items := []runningVersion{}
	named := map[core.ID]bool{}
	for _, r := range all {
		if (owner == "none" && !r.OwnerID.IsZero()) || (!want.IsZero() && r.OwnerID != want) || (state != "" && r.State != state) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(strings.Join(append(append([]string{r.App, r.Environment}, r.Versions...), r.Digests...), "\n"))+"\n"+name[r.OwnerID], q) {
			continue
		}
		items = append(items, r)
		named[r.OwnerID], named[r.ReporterID] = true, true
	}
	users = slices.DeleteFunc(users, func(u core.WireUser) bool { return !named[u.ID] })
	if users == nil {
		users = []core.WireUser{}
	}
	decisions, err := s.hideDecisions(ctx, c.User, items)
	if err != nil {
		return err
	}
	return c.OK(map[string]any{"items": items, "users": users, "decisions": decisions})
}

type runningHistoryItem struct {
	ID         int64     `json:"id"`
	At         time.Time `json:"at"`
	What       string    `json:"what"`
	Versions   []string  `json:"versions"`
	Digests    []string  `json:"digests"`
	State      string    `json:"state"`
	OwnerID    core.ID   `json:"ownerId"`
	DecisionID core.ID   `json:"decisionId"`
	UserID     core.ID   `json:"userId"`
}

func (s *upgradeSvc) runningHistory(c *core.Ctx) error {
	team, err := s.teamOf(c)
	if err != nil {
		return err
	}
	ctx, env, app := c.Context(), c.Query("environment"), c.Query("app")
	if _, err := loadOneRunning(ctx, s.app.DB, team, env, app, ""); err != nil {
		return err
	}
	cursor, _ := strconv.ParseInt(c.Query("cursor"), 10, 64)
	rows, err := s.app.DB.Query(ctx, `SELECT id,at,what,versions,digests,state,owner_id,decision_id,user_id FROM running_events
		WHERE team_id=$1 AND environment=$2 AND app=$3 AND ($4::bigint<=0 OR id<$4) AND at>now()-make_interval(days=>$5) ORDER BY id DESC LIMIT $6`, team, env, app, cursor, runningKeepDays, runningPage+1)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[runningHistoryItem])
	if err != nil {
		return err
	}
	if items == nil {
		items = []runningHistoryItem{}
	}
	more := ""
	if len(items) > runningPage {
		items = items[:runningPage]
		more = strconv.FormatInt(items[runningPage-1].ID, 10)
	}
	var ids []core.ID
	for _, e := range items {
		if !e.DecisionID.IsZero() {
			ids = append(ids, e.DecisionID)
		}
	}
	seen, err := s.readDecisions(ctx, c.User, ids)
	if err != nil {
		return err
	}
	for n := range items {
		if _, ok := seen[items[n].DecisionID]; !ok {
			items[n].DecisionID = core.ID{}
		}
	}
	return c.OK(map[string]any{"items": items, "nextCursor": more})
}

// ───────── who looks after it, and the decision behind it

func (s *upgradeSvc) editRunning(c *core.Ctx) error {
	team, err := s.teamOf(c)
	if err != nil {
		return err
	}
	ctx := c.Context()
	var in struct {
		Environment string          `json:"environment"`
		App         string          `json:"app"`
		OwnerID     json.RawMessage `json:"ownerId"` // left out: stays; null: nobody
		DecisionID  json.RawMessage `json:"decisionId"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	read := func(raw json.RawMessage, field string) (id core.ID, err error) {
		if len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &id); err != nil || id.IsZero() {
				return id, core.Invalid(field, "Send an id, or null.")
			}
		}
		return id, nil
	}
	owner, err := read(in.OwnerID, "ownerId")
	if err != nil {
		return err
	}
	decision, err := read(in.DecisionID, "decisionId")
	if err != nil {
		return err
	}
	if in.OwnerID == nil && in.DecisionID == nil {
		return core.BadRequest("Send an owner or a decision.")
	}
	if !owner.IsZero() {
		var ok bool
		if err := s.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM team_members m JOIN users u ON u.id=m.user_id WHERE m.team_id=$1 AND m.user_id=$2 AND NOT u.is_guest AND u.deactivated_at IS NULL AND u.kind<>'bot')`, team, owner).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return core.Invalid("ownerId", "Choose a person in this team who is not a guest.")
		}
	}
	if !decision.IsZero() {
		var channel core.ID
		var is bool
		err := s.app.DB.QueryRow(ctx, `SELECT channel_id,COALESCE(props->'mark'->>'kind'='decision',false) FROM messages WHERE id=$1 AND deleted_at IS NULL AND burn_seconds IS NULL`, decision).Scan(&channel, &is)
		if err == nil {
			_, err = s.app.CanRead(ctx, c.User, channel)
		}
		if core.IsNoRows(err) || isNotFound(err) {
			return core.NotFound("That message")
		}
		if err != nil {
			return err
		}
		if !is {
			return core.Invalid("decisionId", "That message is not marked as a decision. Mark it first, then choose it here.")
		}
	}
	var out *runningVersion
	var did []string
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		now, err := lockRunning(ctx, tx, team)
		if err != nil {
			return err
		}
		if out, err = loadOneRunning(ctx, tx, team, in.Environment, in.App, "FOR UPDATE"); err != nil {
			return err
		}
		data := &pgx.Batch{}
		did = nil
		if in.OwnerID != nil && out.OwnerID != owner {
			out.OwnerID, did = owner, append(did, "owner")
			logRunning(data, team, "owner", out, c.User.ID, now)
		}
		if in.DecisionID != nil && out.DecisionID != decision {
			out.DecisionID, did = decision, append(did, "decision")
			logRunning(data, team, "decision", out, c.User.ID, now)
		}
		if len(did) == 0 {
			return nil
		}
		data.Queue(`UPDATE running_versions SET owner_id=$4,decision_id=$5 WHERE team_id=$1 AND environment=$2 AND app=$3`, team, out.Environment, out.App, orNull(out.OwnerID), orNull(out.DecisionID))
		if err := tx.SendBatch(ctx, data).Close(); err != nil {
			return err
		}
		return tx.Emit(ctx, core.ToTeam(team), "running.changed", runningEvent(team, out.Environment, out.App))
	})
	if err != nil {
		return err
	}
	for _, what := range did {
		s.app.Audit(c, "running."+what, "team", team.String(), map[string]any{"environment": out.Environment, "app": out.App, "ownerId": out.OwnerID, "decisionId": out.DecisionID}, "")
	}
	one := []runningVersion{*out}
	if _, err := s.hideDecisions(ctx, c.User, one); err != nil {
		return err
	}
	return c.OK(one[0])
}

// ───────── taking a retired app off the list

// removeRunning drops one entry and its history, for those who may also report. A later report starts it afresh.
func (s *upgradeSvc) removeRunning(c *core.Ctx) error {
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
		return core.Forbidden("Only a bot or a team admin can remove an entry.")
	}
	env, app := c.Query("environment"), c.Query("app")
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		if _, err := lockRunning(ctx, tx, team); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM running_versions WHERE team_id=$1 AND environment=$2 AND app=$3`, team, env, app)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return core.NotFound("That entry")
		}
		return tx.Emit(ctx, core.ToTeam(team), "running.changed", runningEvent(team, env, app))
	})
	if err != nil {
		return err
	}
	s.app.Audit(c, "running.remove", "team", team.String(), map[string]any{"environment": env, "app": app}, "")
	// Open upgrades of the app read these reports: their screens look again.
	ids, err := s.open(ctx, team, app)
	if err != nil {
		return err
	}
	if err := s.resettle(ctx, ids...); err != nil {
		return err
	}
	return c.NoContent()
}
