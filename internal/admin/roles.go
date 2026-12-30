package admin

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"idaten/internal/core"
)

type permission struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

var permissions = []permission{
	{"users.read", "See accounts and their sessions"},
	{"users.manage", "Edit, deactivate and sign out accounts"},
	{"roles.manage", "Create and edit roles"},
	{"groups.manage", "Manage groups and what they give access to"},
	{"teams.manage", "Manage all teams and list all channels"},
	{"settings.read", "See system settings and health"},
	{"settings.manage", "Change system settings and terms of service"},
	{"audit.read", "Search and export the audit log"},
	{"compliance.manage", "Legal holds, exports, message review and spillage removal"},
	{"messages.read_any", "Read any channel through audited compliance tools"},
	{"integrations.manage", "Manage all webhooks, commands and bots"},
	{"jira.manage", "Manage Jira connections and subscriptions"},
}

func (s *service) listPermissions(c *core.Ctx) error { return c.OK(items(permissions)) }

type role struct {
	Name        string   `json:"name"`
	DisplayName string   `json:"displayName"`
	Permissions []string `json:"permissions"`
	BuiltIn     bool     `json:"builtIn"`
	MemberCount int      `json:"memberCount"`
}

func (r *role) dest() []any {
	return []any{&r.Name, &r.DisplayName, &r.Permissions, &r.BuiltIn, &r.MemberCount}
}

const roleSelect = `SELECT r.name,r.display_name,r.permissions,r.built_in,
 (SELECT count(*) FROM users u WHERE r.name=ANY(u.roles) AND u.deactivated_at IS NULL) FROM roles r `

func (s *service) listRoles(c *core.Ctx) error {
	roles, err := collect(c.Context(), s.app.DB, (*role).dest, roleSelect+`ORDER BY r.built_in DESC, r.name`)
	if err != nil {
		return err
	}
	return c.OK(items(roles))
}

var roleName = regexp.MustCompile(`^[a-z0-9][a-z0-9_]{0,47}$`)

// checkPermissions keeps a role editor from handing out more than they hold themselves.
func checkPermissions(c *core.Ctx, perms []string) ([]string, error) {
	out := []string{}
	for _, p := range perms {
		if !slices.ContainsFunc(permissions, func(x permission) bool { return x.Key == p }) {
			return nil, core.Invalid("permissions", "Unknown permission: "+p)
		}
		if !c.User.Can(p) {
			return nil, core.Forbidden("You cannot give a role the %q permission because you do not hold it.", p)
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out, nil
}

func (s *service) roleByName(ctx context.Context, name string) (*role, error) {
	r := &role{}
	err := s.app.DB.QueryRow(ctx, roleSelect+`WHERE r.name=$1`, name).Scan(r.dest()...)
	if core.IsNoRows(err) {
		return nil, core.NotFound("That role")
	}
	return r, err
}

type roleInput struct {
	Name        string   `json:"name"`
	DisplayName string   `json:"displayName"`
	Permissions []string `json:"permissions"`
}

func (s *service) createRole(c *core.Ctx) error {
	var in roleInput
	if err := c.Bind(&in); err != nil {
		return err
	}
	if !roleName.MatchString(in.Name) {
		return core.Invalid("name", "Use lowercase letters, digits and underscores, up to 48 characters.")
	}
	if in.DisplayName = strings.TrimSpace(in.DisplayName); in.DisplayName == "" {
		in.DisplayName = in.Name
	}
	perms, err := checkPermissions(c, in.Permissions)
	if err != nil {
		return err
	}
	tag, err := s.app.DB.Exec(c.Context(), `INSERT INTO roles(name,display_name,permissions) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, in.Name, in.DisplayName, perms)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return core.Conflict("A role named %q already exists.", in.Name)
	}
	s.app.Audit(c, "role.created", "role", in.Name, map[string]any{"permissions": perms}, "")
	return c.JSON(201, role{Name: in.Name, DisplayName: in.DisplayName, Permissions: perms})
}

func (s *service) editable(c *core.Ctx) (*role, error) {
	r, err := s.roleByName(c.Context(), c.Param("name"))
	if err != nil {
		return nil, err
	}
	if r.BuiltIn {
		return nil, core.Conflict("Built-in roles cannot be changed. Create a new role instead.")
	}
	for _, p := range r.Permissions {
		if !c.User.Can(p) {
			return nil, core.Forbidden("This role holds permissions you do not, so you cannot change it.")
		}
	}
	return r, nil
}

func (s *service) updateRole(c *core.Ctx) error {
	r, err := s.editable(c)
	if err != nil {
		return err
	}
	in := roleInput{DisplayName: r.DisplayName, Permissions: r.Permissions}
	if err := c.Bind(&in); err != nil {
		return err
	}
	perms, err := checkPermissions(c, in.Permissions)
	if err != nil {
		return err
	}
	if in.DisplayName = strings.TrimSpace(in.DisplayName); in.DisplayName == "" {
		return core.Invalid("displayName", "Give the role a name.")
	}
	if _, err := s.app.DB.Exec(c.Context(), `UPDATE roles SET display_name=$2,permissions=$3 WHERE name=$1 AND NOT built_in`, r.Name, in.DisplayName, perms); err != nil {
		return err
	}
	s.app.Audit(c, "role.changed", "role", r.Name, map[string]any{"permissions": perms, "previousPermissions": r.Permissions}, "")
	r.DisplayName, r.Permissions = in.DisplayName, perms
	return c.OK(r)
}

func (s *service) deleteRole(c *core.Ctx) error {
	r, err := s.editable(c)
	if err != nil {
		return err
	}
	ctx := c.Context()
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		for _, q := range []string{
			`UPDATE users SET roles=array_remove(roles,$1),updated_at=now() WHERE $1=ANY(roles)`,
			`DELETE FROM auth_grants WHERE kind IN ('claim_role','group_role') AND target=$1`,
			`DELETE FROM group_links WHERE kind='role' AND target=$1`,
			`DELETE FROM roles WHERE name=$1 AND NOT built_in`,
		} {
			if _, err := tx.Exec(ctx, q, r.Name); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.app.Audit(c, "role.deleted", "role", r.Name, map[string]any{"members": r.MemberCount}, "")
	return c.NoContent()
}
