package admin

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"

	"muster/internal/auth"
	"muster/internal/core"
)

type group struct {
	ID          core.ID `json:"id"`
	Name        string  `json:"name"`
	DisplayName string  `json:"displayName"`
	Source      string  `json:"source"`
	ExternalID  *string `json:"externalId"`
	Mentionable bool    `json:"mentionable"`
	MemberCount int     `json:"memberCount"`
}

func (g *group) dest() []any {
	return []any{&g.ID, &g.Name, &g.DisplayName, &g.Source, &g.ExternalID, &g.Mentionable, &g.MemberCount}
}

const groupSelect = `SELECT g.id,g.name,g.display_name,g.source,g.external_id,g.mentionable,
 (SELECT count(*) FROM group_members m WHERE m.group_id=g.id) FROM groups g `

func (s *service) listGroups(c *core.Ctx) error {
	groups, err := collect(c.Context(), s.app.DB, (*group).dest, groupSelect+`WHERE (g.name || ' ' || g.display_name) ILIKE $1 ORDER BY g.name LIMIT 1000`, likeArg(c.Query("q")))
	if err != nil {
		return err
	}
	return c.OK(items(groups))
}

func (s *service) group(ctx context.Context, id core.ID) (*group, error) {
	g := &group{}
	err := s.app.DB.QueryRow(ctx, groupSelect+`WHERE g.id=$1`, id).Scan(g.dest()...)
	if core.IsNoRows(err) {
		return nil, core.NotFound("That group")
	}
	return g, err
}

func (s *service) pathGroup(c *core.Ctx) (*group, error) {
	id, err := c.ParamID("id")
	if err != nil {
		return nil, err
	}
	return s.group(c.Context(), id)
}

var groupName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

type groupInput struct {
	Name        *string `json:"name"`
	DisplayName *string `json:"displayName"`
	Mentionable *bool   `json:"mentionable"`
	ExternalID  *string `json:"externalId"`
}

func (s *service) checkGroupName(ctx context.Context, name string) error {
	if !groupName.MatchString(name) || name == "channel" || name == "here" || name == "all" {
		return core.Invalid("name", "Use lowercase letters, digits, dot, dash or underscore. channel, here and all are reserved.")
	}
	var taken bool
	if err := s.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE username=$1)`, name).Scan(&taken); err != nil {
		return err
	}
	if taken {
		return core.Conflict("@%s is a person's username. Pick another group name.", name)
	}
	return nil
}

func (s *service) createGroup(c *core.Ctx) error {
	var in groupInput
	if err := c.Bind(&in); err != nil {
		return err
	}
	g := group{ID: core.NewID(), Source: "custom", Mentionable: true}
	if in.Name != nil {
		g.Name = strings.ToLower(strings.TrimSpace(*in.Name))
	}
	if err := s.checkGroupName(c.Context(), g.Name); err != nil {
		return err
	}
	if in.DisplayName != nil {
		g.DisplayName = strings.TrimSpace(*in.DisplayName)
	}
	if g.DisplayName == "" {
		g.DisplayName = g.Name
	}
	if in.Mentionable != nil {
		g.Mentionable = *in.Mentionable
	}
	if in.ExternalID != nil && strings.TrimSpace(*in.ExternalID) != "" {
		// A Keycloak group path: sign-in keeps its membership. Someone who could set one up front would choose who joins it.
		e := strings.TrimSpace(*in.ExternalID)
		g.Source, g.ExternalID = "oidc", &e
	}
	if _, err := s.app.DB.Exec(c.Context(), `INSERT INTO groups(id,name,display_name,source,external_id,mentionable) VALUES($1,$2,$3,$4,$5,$6)`,
		g.ID, g.Name, g.DisplayName, g.Source, g.ExternalID, g.Mentionable); err != nil {
		return err
	}
	s.app.Audit(c, "group.created", "group", g.ID.String(), map[string]any{"name": g.Name, "externalId": g.ExternalID}, "")
	return c.JSON(201, g)
}

func (s *service) updateGroup(c *core.Ctx) error {
	g, err := s.pathGroup(c)
	if err != nil {
		return err
	}
	var in groupInput
	if err := c.Bind(&in); err != nil {
		return err
	}
	if in.Name != nil && *in.Name != g.Name {
		g.Name = strings.ToLower(strings.TrimSpace(*in.Name))
		if err := s.checkGroupName(c.Context(), g.Name); err != nil {
			return err
		}
	}
	if in.DisplayName != nil {
		if g.DisplayName = strings.TrimSpace(*in.DisplayName); g.DisplayName == "" {
			return core.Invalid("displayName", "Give the group a name.")
		}
	}
	if in.Mentionable != nil {
		g.Mentionable = *in.Mentionable
	}
	if _, err := s.app.DB.Exec(c.Context(), `UPDATE groups SET name=$2,display_name=$3,mentionable=$4 WHERE id=$1`, g.ID, g.Name, g.DisplayName, g.Mentionable); err != nil {
		return err
	}
	s.app.Audit(c, "group.changed", "group", g.ID.String(), map[string]any{"name": g.Name}, "")
	return c.OK(g)
}

// guardLink says whether the caller may decide who is reached by a link. A role link is a role grant, and a link to
// a private channel is access to it, so neither comes with groups.manage alone.
func (s *service) guardLink(c *core.Ctx, kind, target string) error {
	if slices.Contains(c.User.Roles, systemAdmin) {
		return nil
	}
	switch kind {
	case "role":
		return core.Forbidden("Only a system admin can manage groups that grant roles.")
	case "channel":
		id, err := core.ParseID(target)
		if err != nil {
			return core.NotFound("That channel")
		}
		var k string
		if err := s.app.DB.QueryRow(c.Context(), `SELECT kind FROM channels WHERE id=$1`, id).Scan(&k); err != nil {
			return err
		}
		if k == "private" {
			if _, err := s.app.CanManage(c.Context(), c.User, id); err != nil {
				return core.Forbidden("This group reaches a private channel. Only that channel's admin or a system admin can change it.")
			}
		}
	}
	return nil
}

func (s *service) guardGroup(c *core.Ctx, id core.ID) error {
	links, err := collect(c.Context(), s.app.DB, (*groupLink).dest, linkSelect+`WHERE l.group_id=$1`, id)
	if err != nil {
		return err
	}
	for _, l := range links {
		if err := s.guardLink(c, l.Kind, l.Target); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) deleteGroup(c *core.Ctx) error {
	g, err := s.pathGroup(c)
	if err != nil {
		return err
	}
	if err := s.guardGroup(c, g.ID); err != nil {
		return err
	}
	ctx := c.Context()
	if err := s.keepAnAdmin(ctx, g.ID); err != nil {
		return err
	}
	affected, err := s.members(ctx, g.ID)
	if err != nil {
		return err
	}
	if _, err := s.app.DB.Exec(ctx, `DELETE FROM groups WHERE id=$1`, g.ID); err != nil {
		return err
	}
	if err := s.sync(ctx, affected); err != nil {
		return err
	}
	s.app.Audit(c, "group.deleted", "group", g.ID.String(), map[string]any{"name": g.Name}, "")
	return c.NoContent()
}

func (s *service) setGroupMembers(c *core.Ctx) error {
	g, err := s.pathGroup(c)
	if err != nil {
		return err
	}
	var in struct {
		UserIDs []core.ID `json:"userIds"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	if g.Source != "custom" {
		return core.Conflict("This group's members come from %s. Change the group there.", s.app.Cfg.OIDC.Name)
	}
	if len(in.UserIDs) > 10000 {
		return core.Invalid("userIds", "A group holds up to 10,000 people.")
	}
	if err := s.guardGroup(c, g.ID); err != nil {
		return err
	}
	if in.UserIDs == nil {
		in.UserIDs = []core.ID{}
	}
	ctx := c.Context()
	before, err := s.members(ctx, g.ID)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(before, func(id core.ID) bool { return !slices.Contains(in.UserIDs, id) }) {
		if err := s.keepAnAdmin(ctx, g.ID); err != nil {
			return err
		}
	}
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM group_members WHERE group_id=$1 AND NOT user_id=ANY($2)`, g.ID, in.UserIDs); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO group_members(group_id,user_id) SELECT $1,id FROM users WHERE id=ANY($2) ON CONFLICT DO NOTHING`, g.ID, in.UserIDs)
		return err
	})
	if err != nil {
		return err
	}
	if err := s.sync(ctx, append(before, in.UserIDs...)); err != nil {
		return err
	}
	s.app.Audit(c, "group.members_set", "group", g.ID.String(), map[string]any{"userIds": in.UserIDs}, "")
	return c.NoContent()
}

type groupLink struct {
	ID         core.ID `json:"id"`
	GroupID    core.ID `json:"groupId"`
	Kind       string  `json:"kind"`
	Target     string  `json:"target"`
	TargetName string  `json:"targetName"`
	AsAdmin    bool    `json:"asAdmin"`
}

func (l *groupLink) dest() []any {
	return []any{&l.ID, &l.GroupID, &l.Kind, &l.Target, &l.TargetName, &l.AsAdmin}
}

const linkSelect = `SELECT l.id,l.group_id,l.kind,l.target,COALESCE(CASE l.kind
 WHEN 'team' THEN (SELECT name FROM teams WHERE id::text=l.target)
 WHEN 'channel' THEN (SELECT name FROM channels WHERE id::text=l.target)
 ELSE (SELECT display_name FROM roles WHERE name=l.target) END,'(deleted)'),l.as_admin FROM group_links l `

func (s *service) listLinks(c *core.Ctx) error {
	g, err := s.pathGroup(c)
	if err != nil {
		return err
	}
	links, err := collect(c.Context(), s.app.DB, (*groupLink).dest, linkSelect+`WHERE l.group_id=$1 ORDER BY l.kind,5`, g.ID)
	if err != nil {
		return err
	}
	return c.OK(items(links))
}

func (s *service) createLink(c *core.Ctx) error {
	g, err := s.pathGroup(c)
	if err != nil {
		return err
	}
	var in struct {
		Kind    string `json:"kind"`
		Target  string `json:"target"`
		AsAdmin bool   `json:"asAdmin"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	ctx := c.Context()
	var exists bool
	switch in.Kind {
	case "team", "channel":
		id, err := core.ParseID(in.Target)
		if err != nil {
			return core.Invalid("target", "Choose a "+in.Kind+".")
		}
		in.Target = id.String()
		q := `SELECT EXISTS(SELECT 1 FROM teams WHERE id=$1 AND archived_at IS NULL)`
		if in.Kind == "channel" {
			q = `SELECT EXISTS(SELECT 1 FROM channels WHERE id=$1 AND kind IN ('public','private') AND archived_at IS NULL)`
		}
		if err := s.app.DB.QueryRow(ctx, q, id).Scan(&exists); err != nil {
			return err
		}
	case "role":
		if err := s.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM roles WHERE name=$1)`, in.Target).Scan(&exists); err != nil {
			return err
		}
		in.AsAdmin = false
	default:
		return core.Invalid("kind", "A link is to a team, a channel or a role.")
	}
	if !exists {
		return core.NotFound("That " + in.Kind)
	}
	if err := s.guardLink(c, in.Kind, in.Target); err != nil {
		return err
	}
	if err := s.guardGroup(c, g.ID); err != nil {
		return err
	}
	id := core.NewID()
	if err := s.app.DB.QueryRow(ctx, `INSERT INTO group_links(id,group_id,kind,target,as_admin) VALUES($1,$2,$3,$4,$5)
		ON CONFLICT (group_id,kind,target) DO UPDATE SET as_admin=EXCLUDED.as_admin RETURNING id`, id, g.ID, in.Kind, in.Target, in.AsAdmin).Scan(&id); err != nil {
		return err
	}
	affected, err := s.members(ctx, g.ID)
	if err != nil {
		return err
	}
	if err := s.sync(ctx, affected); err != nil {
		return err
	}
	s.app.Audit(c, "group.link_created", "group", g.ID.String(), map[string]any{"kind": in.Kind, "target": in.Target, "asAdmin": in.AsAdmin}, "")
	var l groupLink
	if err := s.app.DB.QueryRow(ctx, linkSelect+`WHERE l.id=$1`, id).Scan(l.dest()...); err != nil {
		return err
	}
	return c.JSON(201, l)
}

func (s *service) deleteLink(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	ctx := c.Context()
	var l groupLink
	err = s.app.DB.QueryRow(ctx, linkSelect+`WHERE l.id=$1`, id).Scan(l.dest()...)
	if core.IsNoRows(err) {
		return core.NotFound("That link")
	}
	if err != nil {
		return err
	}
	if err := s.guardLink(c, l.Kind, l.Target); err != nil && !(l.Kind == "channel" && errors.Is(err, core.ErrNoRows)) {
		return err
	}
	if l.Kind == "role" && l.Target == systemAdmin {
		if err := s.keepAnAdmin(ctx, l.GroupID); err != nil {
			return err
		}
	}
	affected, err := s.members(ctx, l.GroupID)
	if err != nil {
		return err
	}
	if _, err := s.app.DB.Exec(ctx, `DELETE FROM group_links WHERE id=$1`, id); err != nil {
		return err
	}
	if err := s.sync(ctx, affected); err != nil {
		return err
	}
	s.app.Audit(c, "group.link_deleted", "group", l.GroupID.String(), map[string]any{"kind": l.Kind, "target": l.Target}, "")
	return c.NoContent()
}

// members lists who a group reaches, before or after a change.
func (s *service) members(ctx context.Context, group core.ID) ([]core.ID, error) {
	return collect(ctx, s.app.DB, scalar[core.ID], `SELECT user_id FROM group_members WHERE group_id=$1`, group)
}

// sync applies group links to the people a change touched. Sign-in runs the same code, so the two never disagree.
func (s *service) sync(ctx context.Context, users []core.ID) error {
	slices.SortFunc(users, func(a, b core.ID) int { return slices.Compare(a[:], b[:]) })
	for _, id := range slices.Compact(users) {
		if id.IsZero() {
			continue // zero means everyone to SyncGroups
		}
		if err := auth.SyncGroups(ctx, s.app, id); err != nil {
			return err
		}
	}
	return nil
}

// keepAnAdmin refuses a change to a group that hands out system_admin when every active system admin has the role only
// through such a group: the change could leave nobody able to administer the server.
func (s *service) keepAnAdmin(ctx context.Context, group core.ID) error {
	var risky bool
	err := s.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM group_links WHERE group_id=$1 AND kind='role' AND target='system_admin')
		AND NOT EXISTS(SELECT 1 FROM users u WHERE 'system_admin'=ANY(u.roles) AND u.deactivated_at IS NULL AND u.kind='person'
			AND NOT EXISTS(SELECT 1 FROM auth_grants g WHERE g.user_id=u.id AND g.kind='group_role' AND g.target='system_admin'))`, group).Scan(&risky)
	if err == nil && risky {
		return core.Conflict("Every system admin gets the role through a group. Give one person the system admin role directly first.")
	}
	return err
}
