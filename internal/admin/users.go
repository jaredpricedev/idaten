package admin

import (
	"context"
	"slices"
	"strings"
	"time"

	"idaten/internal/auth"
	"idaten/internal/core"
)

const systemAdmin = "system_admin"

type adminUser struct {
	core.WireUser
	AuthSource   string              `json:"authSource"`
	LastActiveAt *time.Time          `json:"lastActiveAt"`
	CreatedAt    time.Time           `json:"createdAt"`
	Attributes   map[string][]string `json:"attributes"`
	SessionCount int                 `json:"sessionCount"`
	Groups       []string            `json:"groups"`
	// ManagedBy names the identity provider that rewrites roles, guest status and attributes at the next sign-in.
	ManagedBy string `json:"managedBy"`
}

const adminUserCols = core.WireUserCols + `,u.auth_source,u.last_active_at,u.created_at,u.attributes,
 (SELECT count(*) FROM sessions s WHERE s.user_id=u.id AND s.expires_at>now()),
 ARRAY(SELECT g.name FROM group_members m JOIN groups g ON g.id=m.group_id WHERE m.user_id=u.id ORDER BY g.name)`

func (u *adminUser) dest() []any {
	return append(u.Dest(), &u.AuthSource, &u.LastActiveAt, &u.CreatedAt, &u.Attributes, &u.SessionCount, &u.Groups)
}

func (s *service) finish(u *adminUser) {
	if u.Attributes == nil {
		u.Attributes = map[string][]string{}
	}
	if u.Groups == nil {
		u.Groups = []string{}
	}
	if u.Roles == nil {
		u.Roles = []string{}
	}
	if u.AuthSource == "oidc" {
		u.ManagedBy = s.app.Cfg.OIDC.Name
	}
}

func (s *service) listUsers(c *core.Ctx) error {
	where := []string{"u.kind='person'", "u.username > $1"}
	args := []any{c.Query("cursor")}
	switch f := c.Query("filter"); f {
	case "", "all":
	case "active":
		where = append(where, "u.deactivated_at IS NULL")
	case "deactivated":
		where = append(where, "u.deactivated_at IS NOT NULL")
	case "guests":
		where = append(where, "u.is_guest")
	case "admins":
		where = append(where, "u.roles <> '{}'")
	default:
		return core.BadRequest("filter is active, deactivated, guests or admins.")
	}
	if q := strings.TrimSpace(c.Query("q")); q != "" {
		args = append(args, likeArg(q))
		where = append(where, "(u.username || ' ' || u.display_name || ' ' || u.email) ILIKE $2")
	}
	limit := limitOf(c)
	users, err := collect(c.Context(), s.app.DB, (*adminUser).dest, `SELECT `+adminUserCols+` FROM users u WHERE `+strings.Join(where, " AND ")+
		` ORDER BY u.username LIMIT `+itoa(int64(limit+1)), args...)
	if err != nil {
		return err
	}
	for i := range users {
		s.finish(&users[i])
	}
	return c.OK(page(users, limit, func(u adminUser) string { return u.Username }))
}

type target struct {
	id, owner   core.ID
	kind        string
	roles       []string
	guest       bool
	deactivated bool
}

func loadTarget(ctx context.Context, tx *core.Tx, id core.ID) (*target, error) {
	t := &target{id: id}
	err := tx.QueryRow(ctx, `SELECT kind,roles,is_guest,deactivated_at IS NOT NULL,owner_id FROM users WHERE id=$1 FOR UPDATE`, id).Scan(&t.kind, &t.roles, &t.guest, &t.deactivated, &t.owner)
	if core.IsNoRows(err) {
		return nil, core.NotFound("That person")
	}
	return t, err
}

// guardAdmin allows only a system admin to touch another account that holds any role.
func guardAdmin(c *core.Ctx, t *target) error {
	if len(t.roles) > 0 && t.id != c.User.ID && !slices.Contains(c.User.Roles, systemAdmin) {
		return core.Forbidden("Only a system admin can change another administrator's account.")
	}
	return nil
}

// lockAdmins locks every active system admin, so two requests cannot each remove "the other one".
func lockAdmins(ctx context.Context, tx *core.Tx) ([]core.ID, error) {
	return collect(ctx, tx, scalar[core.ID], `SELECT id FROM users WHERE 'system_admin'=ANY(roles) AND deactivated_at IS NULL AND kind='person' ORDER BY id FOR UPDATE`)
}

func lastAdmin(admins []core.ID, id core.ID) bool { return len(admins) == 1 && admins[0] == id }

var errLastAdmin = core.Conflict("This is the only active system admin. Give someone else the system admin role first.")

type userPatch struct {
	Roles       *[]string            `json:"roles"`
	IsGuest     *bool                `json:"isGuest"`
	Deactivated *bool                `json:"deactivated"`
	Attributes  *map[string][]string `json:"attributes"`
}

func cleanAttributes(in map[string][]string) (map[string][]string, error) {
	out := map[string][]string{}
	if len(in) > 50 {
		return nil, core.Invalid("attributes", "Use 50 attributes or fewer.")
	}
	for k, vs := range in {
		k = strings.TrimSpace(k)
		if k == "" || len(k) > 64 || len(vs) > 100 {
			return nil, core.Invalid("attributes", "An attribute needs a name of up to 64 characters and at most 100 values.")
		}
		var keep []string
		for _, v := range vs {
			if v = strings.TrimSpace(v); v != "" && len(v) <= 200 && !slices.Contains(keep, v) {
				keep = append(keep, v)
			}
		}
		if keep != nil {
			out[k] = keep
		}
	}
	return out, nil
}

func (s *service) patchUser(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	var in userPatch
	if err := c.Bind(&in); err != nil {
		return err
	}
	ctx := c.Context()
	isRoot := slices.Contains(c.User.Roles, systemAdmin)
	detail := map[string]any{}
	var ended []core.ID
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		// The event lock comes before any row lock, as at sign-in; the other order can deadlock with it.
		if err := tx.LockOrder(ctx); err != nil {
			return err
		}
		admins, err := lockAdmins(ctx, tx)
		if err != nil {
			return err
		}
		t, err := loadTarget(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := guardAdmin(c, t); err != nil {
			return err
		}
		if in.Roles != nil {
			roles := slices.Clone(*in.Roles)
			slices.Sort(roles)
			roles = slices.Compact(roles)
			if roles == nil {
				roles = []string{}
			}
			before := slices.Clone(t.roles)
			slices.Sort(before)
			if !slices.Equal(before, roles) {
				if !isRoot {
					return core.Forbidden("Only a system admin can grant or remove roles.")
				}
				if t.kind != "person" && len(roles) > 0 {
					return core.BadRequest("Bots cannot hold roles.")
				}
				var known int
				if err := tx.QueryRow(ctx, `SELECT count(*) FROM roles WHERE name=ANY($1)`, roles).Scan(&known); err != nil {
					return err
				}
				if known != len(roles) {
					return core.Invalid("roles", "One of those roles does not exist.")
				}
				if !slices.Contains(roles, systemAdmin) && lastAdmin(admins, id) {
					return errLastAdmin
				}
				if _, err := tx.Exec(ctx, `UPDATE users SET roles=$2,updated_at=now() WHERE id=$1`, id, roles); err != nil {
					return err
				}
				detail["roles"], detail["previousRoles"] = roles, before
				t.roles = roles
			}
		}
		if in.IsGuest != nil && *in.IsGuest != t.guest {
			if *in.IsGuest && len(t.roles) > 0 {
				return core.Conflict("Remove this account's roles before making it a guest.")
			}
			if _, err := tx.Exec(ctx, `UPDATE users SET is_guest=$2,updated_at=now() WHERE id=$1`, id, *in.IsGuest); err != nil {
				return err
			}
			detail["isGuest"] = *in.IsGuest
		}
		if in.Attributes != nil {
			attrs, err := cleanAttributes(*in.Attributes)
			if err != nil {
				return err
			}
			// Attributes open channels with access rules, so nobody sets their own.
			if id == c.User.ID && !isRoot {
				return core.Forbidden("Ask a system admin to change your own attributes.")
			}
			if _, err := tx.Exec(ctx, `UPDATE users SET attributes=$2,updated_at=now() WHERE id=$1`, id, attrs); err != nil {
				return err
			}
			if _, err := tx.EnforcePolicy(ctx, id, core.ID{}); err != nil {
				return err
			}
			detail["attributes"] = attrs
		}
		if in.Deactivated != nil && *in.Deactivated != t.deactivated {
			if *in.Deactivated {
				if id == c.User.ID {
					return core.Conflict("You cannot deactivate your own account. Ask another admin.")
				}
				if lastAdmin(admins, id) {
					return errLastAdmin
				}
				if ended, err = deactivate(ctx, tx, id); err != nil {
					return err
				}
			} else if _, err := tx.Exec(ctx, `UPDATE users SET deactivated_at=NULL,updated_at=now() WHERE id=$1`, id); err != nil {
				return err
			}
			detail["deactivated"] = *in.Deactivated
		}
		if len(detail) == 0 {
			return nil
		}
		return emitUser(ctx, tx, id)
	})
	if err != nil {
		return err
	}
	for _, u := range ended {
		if err := auth.RevokeUser(ctx, s.app, u); err != nil {
			return err
		}
	}
	// Repeating the request ends anything a failed attempt left behind.
	if in.Deactivated != nil && *in.Deactivated && len(ended) == 0 {
		if err := auth.RevokeUser(ctx, s.app, id); err != nil {
			return err
		}
	}
	if len(detail) > 0 {
		s.app.Audit(c, "user.changed", "user", id.String(), detail, "")
	}
	u := adminUser{}
	if err := s.app.DB.QueryRow(ctx, `SELECT `+adminUserCols+` FROM users u WHERE u.id=$1`, id).Scan(u.dest()...); err != nil {
		return err
	}
	s.finish(&u)
	return c.OK(u)
}

func emitUser(ctx context.Context, tx *core.Tx, id core.ID) error {
	var u core.WireUser
	if err := tx.QueryRow(ctx, `SELECT `+core.WireUserCols+` FROM users u WHERE u.id=$1`, id).Scan(u.Dest()...); err != nil {
		return err
	}
	return tx.Emit(ctx, core.ToAll(), "user.updated", map[string]any{"user": u})
}

// deactivate turns off an account and the bots it owns. The caller ends their sessions after commit with the ids.
func deactivate(ctx context.Context, tx *core.Tx, id core.ID) ([]core.ID, error) {
	ids, err := collect(ctx, tx, scalar[core.ID], `UPDATE users SET deactivated_at=now(),updated_at=now() WHERE (id=$1 OR (owner_id=$1 AND kind='bot')) AND deactivated_at IS NULL RETURNING id`, id)
	if err != nil {
		return nil, err
	}
	for _, u := range ids {
		if _, err := tx.Exec(ctx, `DELETE FROM push_subscriptions WHERE user_id=$1`, u); err != nil {
			return nil, err
		}
		if u != id {
			if err := emitUser(ctx, tx, u); err != nil {
				return nil, err
			}
		}
	}
	return ids, nil
}

// signOutUser ends sessions but keeps personal tokens: it is "sign out everywhere", not deactivation.
func (s *service) signOutUser(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	ctx := c.Context()
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		if err := tx.LockOrder(ctx); err != nil {
			return err
		}
		t, err := loadTarget(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := guardAdmin(c, t); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, id); err != nil {
			return err
		}
		return tx.Emit(ctx, core.ToUser(id), "session.revoked", map[string]any{"sessionId": nil})
	})
	if err != nil {
		return err
	}
	s.app.Audit(c, "user.signed_out", "user", id.String(), nil, "")
	return c.NoContent()
}
