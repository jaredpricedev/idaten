package work

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"muster/internal/core"

	"github.com/jackc/pgx/v5"
)

// createRunIssue files the Jira issue a playbook asks for, as the person starting the run (jira_write.go).
var createRunIssue = CreateJiraIssue

type playbookTask struct {
	Title       string  `json:"title"`
	Description string  `json:"description,omitempty"`
	Command     string  `json:"command,omitempty"`
	Assignee    *string `json:"assignee,omitempty"` // "owner", "starter", a user id, or nobody
	DueMinutes  *int    `json:"dueMinutes,omitempty"`
}
type playbookList struct {
	Name  string         `json:"name"`
	Tasks []playbookTask `json:"tasks"`
}
type playbookChannel struct {
	Mode           string    `json:"mode"` // new | existing
	ChannelID      core.ID   `json:"channelId"`
	Private        bool      `json:"private"`
	InviteUserIDs  []core.ID `json:"inviteUserIds"`
	InviteGroupIDs []core.ID `json:"inviteGroupIds"`
}
type playbookJira struct {
	Project   string `json:"project"`
	IssueType string `json:"issueType"`
}
type definition struct {
	Checklists            []playbookList  `json:"checklists"`
	Channel               playbookChannel `json:"channel"`
	Severities            []string        `json:"severities"`
	UpdateEveryMinutes    *int            `json:"updateEveryMinutes"`
	BroadcastChannelIDs   []core.ID       `json:"broadcastChannelIds"`
	RetrospectiveTemplate string          `json:"retrospectiveTemplate"`
	CreateJira            *playbookJira   `json:"createJira"`
	TriggerPhrases        []string        `json:"triggerPhrases"`
	Welcome               string          `json:"welcome"`
}

type playbook struct {
	ID          core.ID    `json:"id"`
	TeamID      core.ID    `json:"teamId"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Definition  definition `json:"definition"`
	CanEdit     bool       `json:"canEdit"`
	ActiveRuns  int        `json:"activeRuns"`
	UpdatedAt   time.Time  `json:"updatedAt"`
	creator     core.ID
}

type runs struct{ app *core.App }

func registerPlaybooks(app *core.App) {
	s := &runs{app}
	app.Handle("GET /api/v1/teams/{id}/playbooks", s.listPlaybooks, core.NoGuests())
	app.Handle("POST /api/v1/teams/{id}/playbooks", s.createPlaybook, core.NoGuests(), core.Rate(30))
	app.Handle("GET /api/v1/playbooks/{id}", s.getPlaybook, core.NoGuests())
	app.Handle("PUT /api/v1/playbooks/{id}", s.savePlaybook, core.NoGuests(), core.Rate(60))
	app.Handle("DELETE /api/v1/playbooks/{id}", s.deletePlaybook, core.NoGuests())
	s.routes()
	app.Job("run-reminders", 30*time.Second, s.remind)
	app.Job("playbook-triggers", 5*time.Second, s.scanTriggers)
}

// clean trims the definition, fills empty lists and refuses what cannot work.
func (d *definition) clean() error {
	bad := func(msg string) error { return core.Invalid("definition", msg) }
	text := func(s *string, limit int, what string) error {
		*s = strings.TrimSpace(*s)
		if len(*s) > limit {
			return bad(what + " is too long.")
		}
		return nil
	}
	total := 0
	if len(d.Checklists) > 30 {
		return bad("A playbook can have at most 30 checklists.")
	}
	for i := range d.Checklists {
		l := &d.Checklists[i]
		if err := text(&l.Name, 200, "A checklist name"); err != nil {
			return err
		}
		if l.Name == "" {
			return bad("Give every checklist a name.")
		}
		if l.Tasks == nil {
			l.Tasks = []playbookTask{}
		}
		total += len(l.Tasks)
		for j := range l.Tasks {
			t := &l.Tasks[j]
			if err := errors.Join(text(&t.Title, 300, "A task title"), text(&t.Description, 10000, "A task description"), text(&t.Command, 4000, "A task command")); err != nil {
				return bad("A task title, description or command is too long.")
			}
			if t.Title == "" {
				return bad("Give every task a title.")
			}
			if a := t.Assignee; a != nil {
				if *a == "" {
					t.Assignee = nil
				} else if _, err := core.ParseID(*a); err != nil && *a != "owner" && *a != "starter" {
					return bad("A task assignee must be owner, starter or a person.")
				}
			}
			if m := t.DueMinutes; m != nil && (*m < 0 || *m > 525600) {
				return bad("A task's due time must be between 0 minutes and one year after the start.")
			}
		}
	}
	if total > 300 {
		return bad("A playbook can have at most 300 tasks.")
	}
	switch d.Channel.Mode {
	case "":
		d.Channel.Mode = "new"
	case "new":
	case "existing":
		if d.Channel.ChannelID.IsZero() {
			return bad("Choose the channel that runs use.")
		}
	default:
		return bad("The channel mode must be new or existing.")
	}
	if d.Channel.Mode == "new" {
		d.Channel.ChannelID = core.ID{}
	}
	if len(d.Channel.InviteUserIDs) > 200 || len(d.Channel.InviteGroupIDs) > 20 || len(d.BroadcastChannelIDs) > 20 || len(d.Severities) > 12 || len(d.TriggerPhrases) > 20 {
		return bad("Too many invitees, broadcast channels, severities or trigger phrases.")
	}
	if m := d.UpdateEveryMinutes; m != nil {
		if *m == 0 {
			d.UpdateEveryMinutes = nil
		} else if *m < 5 || *m > 43200 {
			return bad("Status updates can be due every 5 minutes to 30 days.")
		}
	}
	d.Severities = compactStrings(d.Severities, 40)
	d.TriggerPhrases = compactStrings(d.TriggerPhrases, 100)
	for _, p := range d.TriggerPhrases {
		if len([]rune(p)) < 3 {
			return bad("A trigger phrase needs at least 3 characters.")
		}
	}
	if err := errors.Join(text(&d.Welcome, 10000, "The welcome message"), text(&d.RetrospectiveTemplate, 20000, "The retrospective template")); err != nil {
		return bad("The welcome message or retrospective template is too long.")
	}
	if j := d.CreateJira; j != nil {
		if j.Project == "" && j.IssueType == "" {
			d.CreateJira = nil
		} else if j.Project == "" || j.IssueType == "" {
			return bad("To create a Jira issue, choose both a project and an issue type.")
		}
	}
	if d.Checklists == nil {
		d.Checklists = []playbookList{}
	}
	for _, p := range []*[]core.ID{&d.Channel.InviteUserIDs, &d.Channel.InviteGroupIDs, &d.BroadcastChannelIDs} {
		if *p == nil {
			*p = []core.ID{}
		}
	}
	return nil
}

func compactStrings(in []string, limit int) []string {
	out := []string{}
	for _, s := range in {
		if s = core.Truncate(strings.TrimSpace(s), limit); s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// checkChannels makes sure the editor may post in every channel the playbook newly points at.
func (s *runs) checkChannels(c *core.Ctx, team core.ID, d *definition, before *definition) error {
	var known []core.ID
	if before != nil {
		known = append(slices.Clone(before.BroadcastChannelIDs), before.Channel.ChannelID)
	}
	want := slices.Clone(d.BroadcastChannelIDs)
	if d.Channel.Mode == "existing" {
		want = append(want, d.Channel.ChannelID)
	}
	for _, id := range want {
		if slices.Contains(known, id) {
			continue
		}
		x, err := s.app.CanPost(c.Context(), c.User, id)
		if err != nil {
			return err
		}
		if x.Channel.TeamID != team {
			return core.Invalid("definition", "Playbook channels must belong to the same team.")
		}
	}
	return nil
}

const playbookCols = `p.id,p.team_id,p.name,p.description,p.definition,p.updated_at,p.creator_id,
 (SELECT count(*) FROM runs r WHERE r.playbook_id=p.id AND r.status='active')`

func scanPlaybook(row pgx.CollectableRow) (p playbook, err error) {
	err = row.Scan(&p.ID, &p.TeamID, &p.Name, &p.Description, &p.Definition, &p.UpdatedAt, &p.creator, &p.ActiveRuns)
	if err == nil {
		err = p.Definition.clean()
	}
	return
}

// playbookFor loads a playbook for a member of its team.
func (s *runs) playbookFor(c *core.Ctx) (*playbook, error) {
	id, err := c.ParamID("id")
	if err != nil {
		return nil, err
	}
	rows, err := s.app.DB.Query(c.Context(), `SELECT `+playbookCols+` FROM playbooks p WHERE p.id=$1 AND p.archived_at IS NULL`, id)
	if err != nil {
		return nil, err
	}
	p, err := pgx.CollectExactlyOneRow(rows, scanPlaybook)
	if core.IsNoRows(err) {
		return nil, core.NotFound("That playbook")
	}
	if err != nil {
		return nil, err
	}
	role, err := s.app.TeamRole(c.Context(), c.User, p.TeamID)
	if err != nil {
		return nil, core.NotFound("That playbook")
	}
	p.CanEdit = p.creator == c.User.ID || role == "admin" || c.User.Can("teams.manage")
	return &p, nil
}

func (s *runs) listPlaybooks(c *core.Ctx) error {
	team, err := c.ParamID("id")
	if err != nil {
		return err
	}
	role, err := s.app.TeamRole(c.Context(), c.User, team)
	if err != nil {
		return err
	}
	rows, err := s.app.DB.Query(c.Context(), `SELECT `+playbookCols+` FROM playbooks p WHERE p.team_id=$1 AND p.archived_at IS NULL ORDER BY lower(p.name)`, team)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, scanPlaybook)
	if err != nil {
		return err
	}
	for i := range items {
		items[i].CanEdit = items[i].creator == c.User.ID || role == "admin" || c.User.Can("teams.manage")
	}
	if items == nil {
		items = []playbook{}
	}
	return c.OK(map[string]any{"items": items, "nextCursor": ""})
}

func (s *runs) getPlaybook(c *core.Ctx) error {
	p, err := s.playbookFor(c)
	if err != nil {
		return err
	}
	return c.OK(p)
}

type playbookInput struct {
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Definition  definition `json:"definition"`
}

func bindPlaybook(c *core.Ctx) (*playbookInput, error) {
	in := &playbookInput{}
	if err := c.Bind(in); err != nil {
		return nil, err
	}
	in.Name, in.Description = strings.TrimSpace(in.Name), strings.TrimSpace(in.Description)
	if in.Name == "" || len([]rune(in.Name)) > 100 {
		return nil, core.Invalid("name", "Give the playbook a name of up to 100 characters.")
	}
	if len(in.Description) > 4000 {
		return nil, core.Invalid("description", "Keep the description under 4000 characters.")
	}
	return in, in.Definition.clean()
}

func (s *runs) createPlaybook(c *core.Ctx) error {
	team, err := c.ParamID("id")
	if err != nil {
		return err
	}
	if _, err := s.app.TeamRole(c.Context(), c.User, team); err != nil {
		return err
	}
	in, err := bindPlaybook(c)
	if err != nil {
		return err
	}
	if err := s.checkChannels(c, team, &in.Definition, nil); err != nil {
		return err
	}
	p := playbook{ID: core.NewID(), TeamID: team, Name: in.Name, Description: in.Description, Definition: in.Definition, CanEdit: true}
	def, _ := json.Marshal(in.Definition)
	if err := s.app.DB.QueryRow(c.Context(), `INSERT INTO playbooks(id,team_id,name,description,definition,creator_id) VALUES($1,$2,$3,$4,$5,$6) RETURNING updated_at`,
		p.ID, team, p.Name, p.Description, def, c.User.ID).Scan(&p.UpdatedAt); err != nil {
		return err
	}
	s.app.Audit(c, "playbook.created", "playbook", p.ID.String(), map[string]any{"name": p.Name}, "")
	return c.OK(p)
}

func (s *runs) savePlaybook(c *core.Ctx) error {
	p, err := s.playbookFor(c)
	if err != nil {
		return err
	}
	if !p.CanEdit {
		return core.Forbidden("Only the playbook's author or a team admin can change it.")
	}
	in, err := bindPlaybook(c)
	if err != nil {
		return err
	}
	if err := s.checkChannels(c, p.TeamID, &in.Definition, &p.Definition); err != nil {
		return err
	}
	p.Name, p.Description, p.Definition = in.Name, in.Description, in.Definition
	def, _ := json.Marshal(in.Definition)
	if err := s.app.DB.QueryRow(c.Context(), `UPDATE playbooks SET name=$2,description=$3,definition=$4,updated_at=now() WHERE id=$1 RETURNING updated_at`,
		p.ID, p.Name, p.Description, def).Scan(&p.UpdatedAt); err != nil {
		return err
	}
	s.app.Audit(c, "playbook.updated", "playbook", p.ID.String(), map[string]any{"name": p.Name}, "")
	return c.OK(p)
}

func (s *runs) deletePlaybook(c *core.Ctx) error {
	p, err := s.playbookFor(c)
	if err != nil {
		return err
	}
	if !p.CanEdit {
		return core.Forbidden("Only the playbook's author or a team admin can delete it.")
	}
	// Archived, not removed: runs still point at it.
	if _, err := s.app.DB.Exec(c.Context(), `UPDATE playbooks SET archived_at=now() WHERE id=$1`, p.ID); err != nil {
		return err
	}
	s.app.Audit(c, "playbook.deleted", "playbook", p.ID.String(), map[string]any{"name": p.Name}, "")
	return c.NoContent()
}
