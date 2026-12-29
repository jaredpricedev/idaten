package chat

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"muster/internal/core"
)

type team struct {
	ID            core.ID    `json:"id"`
	Slug          string     `json:"slug"`
	Name          string     `json:"name"`
	Description   string     `json:"description"`
	Open          bool       `json:"open"`
	Role          *string    `json:"role"`
	MemberCount   int        `json:"memberCount"`
	RetentionDays *int       `json:"retentionDays"`
	ArchivedAt    *time.Time `json:"archivedAt"`
}

// teams lists teams matching where; $1 is always the caller.
func teams(ctx context.Context, app *core.App, u *core.User, where string, args ...any) ([]team, error) {
	return collect(ctx, app, func(t *team) []any {
		return []any{&t.ID, &t.Slug, &t.Name, &t.Description, &t.Open, &t.Role, &t.MemberCount, &t.RetentionDays, &t.ArchivedAt}
	}, `SELECT t.id,t.slug,t.name,t.description,t.open,(SELECT role FROM team_members m WHERE m.team_id=t.id AND m.user_id=$1),
		(SELECT count(*) FROM team_members m JOIN users u ON u.id=m.user_id AND u.deactivated_at IS NULL WHERE m.team_id=t.id),
		t.retention_days,t.archived_at FROM teams t WHERE `+where+` ORDER BY t.name, t.id`, append([]any{u.ID}, args...)...)
}

func oneTeam(ctx context.Context, app *core.App, u *core.User, id core.ID) (*team, error) {
	list, err := teams(ctx, app, u, `t.id=$2`, id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, core.NotFound("That team")
	}
	return &list[0], nil
}

// siteRules are the parts of the "site" setting that decide who may create things.
type siteRules struct {
	TeamCreation           string `json:"teamCreation"`
	PublicChannelCreation  string `json:"publicChannelCreation"`
	PrivateChannelCreation string `json:"privateChannelCreation"`
	AllowReceipts          bool   `json:"allowReceipts"`
}

func siteSetting(ctx context.Context, app *core.App) (siteRules, error) {
	s := siteRules{"admins", "members", "members", true}
	err := app.Setting(ctx, "site", &s)
	return s, err
}

var slugRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

func text(field, v string, min, max int) (string, error) {
	v = strings.TrimSpace(v)
	n := len([]rune(v))
	if n < min {
		return "", core.Invalid(field, "This cannot be empty.")
	}
	if n > max {
		return "", core.Invalid(field, "This is too long.")
	}
	return v, nil
}

func isUnique(err error) bool {
	pe, ok := err.(*pgconn.PgError)
	return ok && pe.Code == "23505"
}

// lockedTx starts a transaction that already holds the event lock. Membership and channel changes use it so that
// "is this the last admin" checks cannot race, and so row locks are always taken after the event lock.
func lockedTx(ctx context.Context, app *core.App, fn func(tx *core.Tx) error) error {
	return app.Tx(ctx, func(tx *core.Tx) error {
		if err := tx.LockOrder(ctx); err != nil {
			return err
		}
		return fn(tx)
	})
}

// system posts a system message about something that already happened. A failure is logged, not returned:
// the change itself is committed.
func system(ctx context.Context, app *core.App, actor *core.User, ch core.ID, typ, body string, data map[string]any) {
	if app.Messages == nil {
		return
	}
	if data == nil {
		data = map[string]any{}
	}
	data["type"] = typ
	_, err := app.Messages.Post(context.WithoutCancel(ctx), actor, core.PostInput{ChannelID: ch, Kind: "system", Body: body,
		Props: map[string]any{"system": data}, Silent: true, SkipAccess: true})
	if err != nil {
		app.Log.Error("system message failed", "channel", ch.String(), "type", typ, "err", err)
	}
}

func generalChannel(ctx context.Context, app *core.App, teamID, user core.ID) (id core.ID) {
	err := app.DB.QueryRow(ctx, `SELECT c.id FROM channels c JOIN channel_members m ON m.channel_id=c.id AND m.user_id=$2 WHERE c.team_id=$1 AND c.slug='general'`, teamID, user).Scan(&id)
	if err != nil && !core.IsNoRows(err) {
		app.Log.Error("finding general channel", "err", err)
	}
	return id
}

func usernames(ctx context.Context, app *core.App, ids []core.ID) string {
	var s string
	if err := app.DB.QueryRow(ctx, `SELECT COALESCE(string_agg('@'||username, ', ' ORDER BY username),'') FROM users WHERE id=ANY($1)`, ids).Scan(&s); err != nil {
		app.Log.Error("loading usernames", "err", err)
	}
	return s
}

func userIDs(in []core.ID) ([]core.ID, error) {
	slices.SortFunc(in, func(a, b core.ID) int { return slices.Compare(a[:], b[:]) })
	in = slices.Compact(in)
	if len(in) == 0 || in[0].IsZero() {
		return nil, core.Invalid("userIds", "Choose at least one person.")
	}
	if len(in) > 200 {
		return nil, core.Invalid("userIds", "Add at most 200 people at once.")
	}
	return in, nil
}

func roleBody(c *core.Ctx) (string, error) {
	var in struct {
		Role string `json:"role"`
	}
	if err := c.Bind(&in); err != nil {
		return "", err
	}
	if in.Role != "member" && in.Role != "admin" {
		return "", core.Invalid("role", `The role is "member" or "admin".`)
	}
	return in.Role, nil
}

type memberRow struct {
	User     core.WireUser `json:"user"`
	Role     string        `json:"role"`
	JoinedAt time.Time     `json:"joinedAt"`
}

// memberPage lists members of a team or channel by username. guest limits the list to people the guest may see.
func memberPage(c *core.Ctx, table, key string, id core.ID) (items[memberRow], error) {
	limit := max(c.QueryInt("limit", 50, 200), 1)
	sql := `SELECT ` + core.WireUserCols + `, m.role, m.joined_at FROM ` + table + ` m JOIN users u ON u.id=m.user_id
		WHERE m.` + key + `=$1 AND u.username>$2 AND (u.username || ' ' || u.display_name || ' ' || u.email) ILIKE $3`
	args := []any{id, c.Query("cursor"), likeContains(strings.TrimPrefix(c.Query("q"), "@")), limit + 1}
	if c.User.IsGuest {
		sql, args = sql+" AND "+visibleTo(5), append(args, c.User.ID)
	}
	list, err := collect(c.Context(), c.App, func(m *memberRow) []any { return append(m.User.Dest(), &m.Role, &m.JoinedAt) }, sql+` ORDER BY u.username LIMIT $4`, args...)
	p := items[memberRow]{Items: list}
	if len(list) > limit {
		p.Items, p.NextCursor = list[:limit], list[limit-1].User.Username
	}
	if err == nil && args[1] == "" && c.Query("q") == "" { // the first page also says how many there are
		err = c.App.DB.QueryRow(c.Context(), `SELECT count(*) FROM `+table+` m JOIN users u ON u.id=m.user_id WHERE m.`+key+`=$1 AND u.deactivated_at IS NULL`, id).Scan(&p.Total)
	}
	return p, err
}

func registerTeams(app *core.App) {
	app.Handle("GET /api/v1/teams", func(c *core.Ctx) error {
		where := `t.archived_at IS NULL AND (t.open OR EXISTS(SELECT 1 FROM team_members x WHERE x.team_id=t.id AND x.user_id=$1))`
		if c.User.IsGuest {
			where = `t.archived_at IS NULL AND EXISTS(SELECT 1 FROM team_members x WHERE x.team_id=t.id AND x.user_id=$1)`
		}
		list, err := teams(c.Context(), app, c.User, where)
		if err != nil {
			return err
		}
		return c.OK(items[team]{Items: list})
	})

	app.Handle("POST /api/v1/teams", func(c *core.Ctx) error {
		ctx, u := c.Context(), c.User
		s, err := siteSetting(ctx, app)
		if err != nil {
			return err
		}
		if s.TeamCreation == "admins" && !u.Can("teams.manage") {
			return core.Forbidden("Only an admin can create teams. Ask one to create it for you.")
		}
		var in struct {
			Name, Slug, Description string
			Open                    bool
		}
		if err := c.Bind(&in); err != nil {
			return err
		}
		if in.Name, err = text("name", in.Name, 1, 64); err != nil {
			return err
		}
		if in.Description, err = text("description", in.Description, 0, 500); err != nil {
			return err
		}
		if !slugRE.MatchString(in.Slug) {
			return core.Invalid("slug", "Use lowercase letters, numbers and hyphens, starting with a letter or number.")
		}
		id, general := core.NewID(), core.NewID()
		err = lockedTx(ctx, app, func(tx *core.Tx) error {
			if _, err := tx.Exec(ctx, `INSERT INTO teams(id,slug,name,description,open) VALUES($1,$2,$3,$4,$5)`, id, in.Slug, in.Name, in.Description, in.Open); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO channels(id,team_id,kind,slug,name,creator_id) VALUES($1,$2,'public','general','General',$3)`, general, id, u.ID); err != nil {
				return err
			}
			if err := tx.AddTeamMember(ctx, id, u.ID, "admin", "manual"); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `UPDATE channel_members SET role='admin' WHERE channel_id=$1 AND user_id=$2`, general, u.ID)
			return err
		})
		if isUnique(err) {
			return core.Conflict("A team with the address %q already exists. Choose another.", in.Slug)
		}
		if err != nil {
			return err
		}
		app.Audit(c, "team.create", "team", id.String(), map[string]any{"slug": in.Slug, "open": in.Open}, "")
		t, err := oneTeam(ctx, app, u, id)
		if err != nil {
			return err
		}
		return c.JSON(201, t)
	}, core.NoGuests())

	app.Handle("PATCH /api/v1/teams/{id}", func(c *core.Ctx) error {
		ctx, u := c.Context(), c.User
		id, err := c.ParamID("id")
		if err != nil {
			return err
		}
		if err := app.RequireTeamAdmin(ctx, u, id); err != nil {
			return err
		}
		t, err := oneTeam(ctx, app, u, id)
		if err != nil {
			return err
		}
		var in map[string]json.RawMessage
		if err := c.Bind(&in); err != nil {
			return err
		}
		changed := map[string]any{}
		for k, raw := range in {
			var err error
			switch k {
			case "name", "description":
				var v string
				if json.Unmarshal(raw, &v) != nil {
					return core.Invalid(k, "Send text.")
				}
				if k == "name" {
					t.Name, err = text(k, v, 1, 64)
					changed[k] = t.Name
				} else {
					t.Description, err = text(k, v, 0, 500)
					changed[k] = true
				}
			case "open":
				if json.Unmarshal(raw, &t.Open) != nil {
					return core.Invalid(k, "Send true or false.")
				}
				changed[k] = t.Open
			case "retentionDays":
				if !u.Can("compliance.manage") {
					return core.Forbidden("Only a compliance officer can change how long messages are kept.")
				}
				t.RetentionDays = nil
				if json.Unmarshal(raw, &t.RetentionDays) != nil || (t.RetentionDays != nil && *t.RetentionDays < 1) {
					return core.Invalid(k, "Send a number of days, or null to use the default.")
				}
				changed[k] = t.RetentionDays
			}
			if err != nil {
				return err
			}
		}
		if len(changed) == 0 {
			return c.OK(t)
		}
		err = lockedTx(ctx, app, func(tx *core.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE teams SET name=$2,description=$3,open=$4,retention_days=$5 WHERE id=$1`, id, t.Name, t.Description, t.Open, t.RetentionDays); err != nil {
				return err
			}
			ev := *t
			ev.Role = nil // the role is the caller's; everyone keeps their own
			return tx.Emit(ctx, core.ToTeam(id), "team.updated", map[string]any{"team": ev})
		})
		if err != nil {
			return err
		}
		app.Audit(c, "team.update", "team", id.String(), changed, "")
		return c.OK(t)
	})

	app.Handle("POST /api/v1/teams/{id}/join", func(c *core.Ctx) error {
		ctx, u := c.Context(), c.User
		id, err := c.ParamID("id")
		if err != nil {
			return err
		}
		t, err := oneTeam(ctx, app, u, id)
		if err != nil {
			return err
		}
		if t.ArchivedAt != nil || (t.Role == nil && !t.Open && !u.Can("teams.manage")) {
			return core.NotFound("That team")
		}
		if t.Role == nil {
			if err := lockedTx(ctx, app, func(tx *core.Tx) error { return tx.AddTeamMember(ctx, id, u.ID, "member", "manual") }); err != nil {
				return err
			}
			app.Audit(c, "team.member_add", "team", id.String(), map[string]any{"userId": u.ID, "self": true}, "")
			if g := generalChannel(ctx, app, id, u.ID); !g.IsZero() {
				system(ctx, app, u, g, "join", "@"+u.Username+" joined the team.", map[string]any{"userId": u.ID})
			}
			if t, err = oneTeam(ctx, app, u, id); err != nil {
				return err
			}
		}
		return c.OK(t)
	}, core.NoGuests())

	app.Handle("POST /api/v1/teams/{id}/leave", func(c *core.Ctx) error {
		id, err := c.ParamID("id")
		if err != nil {
			return err
		}
		return removeTeamMember(c, id, c.User.ID)
	})

	app.Handle("GET /api/v1/teams/{id}/members", func(c *core.Ctx) error {
		id, err := c.ParamID("id")
		if err != nil {
			return err
		}
		if !c.User.Can("teams.manage") {
			if _, err := app.TeamRole(c.Context(), c.User, id); err != nil {
				return err
			}
		}
		p, err := memberPage(c, "team_members", "team_id", id)
		if err != nil {
			return err
		}
		return c.OK(p)
	})

	app.Handle("POST /api/v1/teams/{id}/members", func(c *core.Ctx) error {
		ctx, u := c.Context(), c.User
		id, err := c.ParamID("id")
		if err != nil {
			return err
		}
		if err := app.RequireTeamAdmin(ctx, u, id); err != nil {
			return err
		}
		if _, err := oneTeam(ctx, app, u, id); err != nil {
			return err
		}
		var in struct{ UserIDs []core.ID }
		if err := c.Bind(&in); err != nil {
			return err
		}
		ids, err := userIDs(in.UserIDs)
		if err != nil {
			return err
		}
		var added []core.ID
		err = lockedTx(ctx, app, func(tx *core.Tx) error {
			added = nil
			for _, uid := range ids {
				var active, member bool
				err := tx.QueryRow(ctx, `SELECT deactivated_at IS NULL, EXISTS(SELECT 1 FROM team_members WHERE team_id=$2 AND user_id=$1) FROM users WHERE id=$1`, uid, id).Scan(&active, &member)
				if core.IsNoRows(err) || (err == nil && !active) {
					return core.Invalid("userIds", "One of those people does not exist or is deactivated.")
				}
				if err != nil {
					return err
				}
				if member {
					continue
				}
				if err := tx.AddTeamMember(ctx, id, uid, "member", "manual"); err != nil {
					return err
				}
				added = append(added, uid)
			}
			return nil
		})
		if err != nil {
			return err
		}
		if len(added) > 0 {
			app.Audit(c, "team.member_add", "team", id.String(), map[string]any{"userIds": added}, "")
			var g core.ID
			if err := app.DB.QueryRow(ctx, `SELECT c.id FROM channels c WHERE c.team_id=$1 AND c.slug='general' AND EXISTS(SELECT 1 FROM channel_members m WHERE m.channel_id=c.id AND m.user_id=ANY($2))`, id, added).Scan(&g); err == nil {
				system(ctx, app, u, g, "added", usernames(ctx, app, added)+" joined the team.", map[string]any{"userIds": added})
			}
		}
		return c.NoContent()
	})

	app.Handle("PATCH /api/v1/teams/{id}/members/{userId}", func(c *core.Ctx) error {
		ctx := c.Context()
		id, uid, err := twoIDs(c, "id", "userId")
		if err != nil {
			return err
		}
		if err := app.RequireTeamAdmin(ctx, c.User, id); err != nil {
			return err
		}
		role, err := roleBody(c)
		if err != nil {
			return err
		}
		err = lockedTx(ctx, app, func(tx *core.Tx) error {
			var old string
			var guest bool
			err := tx.QueryRow(ctx, `SELECT m.role,u.is_guest FROM team_members m JOIN users u ON u.id=m.user_id WHERE m.team_id=$1 AND m.user_id=$2`, id, uid).Scan(&old, &guest)
			if core.IsNoRows(err) {
				return core.NotFound("That team member")
			}
			if err != nil || old == role {
				return err
			}
			if guest && role == "admin" {
				return core.BadRequest("A guest cannot be a team admin.")
			}
			if role != "admin" {
				if err := keepTeamAdmin(ctx, tx, id, uid); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `UPDATE team_members SET role=$3 WHERE team_id=$1 AND user_id=$2`, id, uid, role); err != nil {
				return err
			}
			return tx.Emit(ctx, core.ToUser(uid), "membership.changed", map[string]any{"teamId": id, "joined": true})
		})
		if err != nil {
			return err
		}
		app.Audit(c, "team.member_role", "team", id.String(), map[string]any{"userId": uid, "role": role}, "")
		return c.NoContent()
	})

	app.Handle("DELETE /api/v1/teams/{id}/members/{userId}", func(c *core.Ctx) error {
		id, uid, err := twoIDs(c, "id", "userId")
		if err != nil {
			return err
		}
		if uid != c.User.ID {
			if err := app.RequireTeamAdmin(c.Context(), c.User, id); err != nil {
				return err
			}
		}
		return removeTeamMember(c, id, uid)
	})
}

func twoIDs(c *core.Ctx, a, b string) (core.ID, core.ID, error) {
	x, err := c.ParamID(a)
	if err != nil {
		return x, x, err
	}
	y, err := c.ParamID(b)
	return x, y, err
}

// keepTeamAdmin refuses to take admin rights from the only active admin of a team.
func keepTeamAdmin(ctx context.Context, tx *core.Tx, teamID, user core.ID) error {
	var last bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM team_members WHERE team_id=$1 AND user_id=$2 AND role='admin')
		AND NOT EXISTS(SELECT 1 FROM team_members m JOIN users u ON u.id=m.user_id WHERE m.team_id=$1 AND m.user_id<>$2 AND m.role='admin' AND u.deactivated_at IS NULL)`, teamID, user).Scan(&last)
	if err == nil && last {
		return core.Conflict("This is the only team admin. Make someone else an admin first.")
	}
	return err
}

func removeTeamMember(c *core.Ctx, teamID, uid core.ID) error {
	ctx, app, self := c.Context(), c.App, uid == c.User.ID
	general := generalChannel(ctx, app, teamID, uid)
	err := lockedTx(ctx, app, func(tx *core.Tx) error {
		var member bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM team_members WHERE team_id=$1 AND user_id=$2)`, teamID, uid).Scan(&member); err != nil {
			return err
		}
		if !member {
			return core.NotFound("That team member")
		}
		if err := keepTeamAdmin(ctx, tx, teamID, uid); err != nil {
			return err
		}
		// Private channels where this person is the only admin would be left with nobody to manage them.
		rows, err := tx.Query(ctx, `SELECT c.id, c.name, heir.user_id FROM channels c
			JOIN channel_members me ON me.channel_id=c.id AND me.user_id=$2 AND me.role='admin'
			JOIN LATERAL (SELECT m.user_id FROM channel_members m JOIN users u ON u.id=m.user_id
			  WHERE m.channel_id=c.id AND m.user_id<>$2 AND NOT u.is_guest AND u.deactivated_at IS NULL ORDER BY m.joined_at, m.user_id LIMIT 1) heir ON true
			WHERE `+core.LosesChannel+` AND c.kind='private' AND c.archived_at IS NULL
			AND NOT EXISTS(SELECT 1 FROM channel_members m JOIN users u ON u.id=m.user_id WHERE m.channel_id=c.id AND m.user_id<>$2 AND m.role='admin' AND u.deactivated_at IS NULL)`, teamID, uid)
		if err != nil {
			return err
		}
		type orphan struct {
			ch   core.ID
			name string
			heir core.ID
		}
		var orphans []orphan
		for rows.Next() {
			var o orphan
			if err := rows.Scan(&o.ch, &o.name, &o.heir); err != nil {
				rows.Close()
				return err
			}
			orphans = append(orphans, o)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, o := range orphans {
			if self {
				return core.Conflict("You are the only admin of the private channel %q. Make someone else an admin there first.", o.name)
			}
			if _, err := tx.Exec(ctx, `UPDATE channel_members SET role='admin' WHERE channel_id=$1 AND user_id=$2`, o.ch, o.heir); err != nil {
				return err
			}
			if err := tx.Emit(ctx, core.ToUser(o.heir), "membership.changed", map[string]any{"channelId": o.ch, "joined": true}); err != nil {
				return err
			}
		}
		return tx.RemoveTeamMember(ctx, teamID, uid)
	})
	if err != nil {
		return err
	}
	app.Audit(c, "team.member_remove", "team", teamID.String(), map[string]any{"userId": uid, "self": self}, "")
	if !general.IsZero() {
		if self {
			system(ctx, app, c.User, general, "leave", "@"+c.User.Username+" left the team.", map[string]any{"userId": uid})
		} else {
			system(ctx, app, c.User, general, "removed", usernames(ctx, app, []core.ID{uid})+" was removed from the team.", map[string]any{"userId": uid})
		}
	}
	return c.NoContent()
}
