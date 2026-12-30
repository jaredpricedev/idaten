package chat

import (
	"context"
	"strconv"
	"strings"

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

type items[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"nextCursor"`
	Total      int64  `json:"total,omitempty"` // first page of a member list only
}

// visibleTo limits which users u the caller ($n) may see when the caller is a guest: themselves, people in a
// channel with them, and authors of messages in the guest's channels.
func visibleTo(n int) string {
	p := "$" + strconv.Itoa(n)
	return `(u.id=` + p + ` OR EXISTS(SELECT 1 FROM channel_members mine JOIN channel_members theirs ON theirs.channel_id=mine.channel_id
	 WHERE mine.user_id=` + p + ` AND theirs.user_id=u.id))`
}
func visibleOrAuthor(n int) string {
	p := "$" + strconv.Itoa(n)
	return `(` + visibleTo(n) + ` OR EXISTS(SELECT 1 FROM channel_members mine JOIN messages msg ON msg.channel_id=mine.channel_id
	 WHERE mine.user_id=` + p + ` AND msg.user_id=u.id))`
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func likeContains(q string) string { return "%" + likeEscaper.Replace(q) + "%" }

func groups(ctx context.Context, app *core.App, where string, args ...any) ([]group, error) {
	return collect(ctx, app, func(g *group) []any {
		return []any{&g.ID, &g.Name, &g.DisplayName, &g.Source, &g.ExternalID, &g.Mentionable, &g.MemberCount}
	}, `SELECT g.id,g.name,g.display_name,g.source,g.external_id,g.mentionable,
		(SELECT count(*) FROM group_members m JOIN users u ON u.id=m.user_id AND u.deactivated_at IS NULL WHERE m.group_id=g.id)
		FROM groups g WHERE `+where+` ORDER BY g.name LIMIT 500`, args...)
}

func registerPeople(app *core.App) {
	registerBootstrap(app)

	app.Handle("GET /api/v1/users", func(c *core.Ctx) error {
		ctx, u := c.Context(), c.User
		q := core.Truncate(strings.TrimPrefix(strings.TrimSpace(c.Query("q")), "@"), 100)
		var args []any
		arg := func(v any) string { args = append(args, v); return "$" + strconv.Itoa(len(args)) }
		where := []string{"true"}
		for _, k := range []string{"teamId", "channelId", "notInChannelId"} {
			if c.Query(k) == "" {
				continue
			}
			id, err := core.ParseID(c.Query(k))
			if err != nil {
				return core.Invalid(k, "That id is not valid.")
			}
			switch k {
			case "teamId":
				if !u.Can("teams.manage") {
					if _, err := app.TeamRole(ctx, u, id); err != nil {
						return err
					}
				}
				where = append(where, `EXISTS(SELECT 1 FROM team_members x WHERE x.user_id=u.id AND x.team_id=`+arg(id)+`)`)
			case "channelId":
				if _, err := app.CanRead(ctx, u, id); err != nil {
					return err
				}
				where = append(where, `EXISTS(SELECT 1 FROM channel_members x WHERE x.user_id=u.id AND x.channel_id=`+arg(id)+`)`)
			case "notInChannelId":
				x, err := app.CanRead(ctx, u, id)
				if err != nil {
					return err
				}
				where = append(where, `u.deactivated_at IS NULL AND NOT EXISTS(SELECT 1 FROM channel_members x WHERE x.user_id=u.id AND x.channel_id=`+arg(id)+`)`)
				if ch := x.Channel; !ch.Direct() {
					where = append(where, `EXISTS(SELECT 1 FROM team_members x WHERE x.user_id=u.id AND x.team_id=ANY(`+arg(append(ch.SharedWith, ch.TeamID))+`))`)
				}
			}
		}
		if u.IsGuest {
			args = append(args, u.ID)
			where = append(where, visibleTo(len(args)))
		}
		order := "u.deactivated_at IS NOT NULL, u.username"
		if q != "" {
			// The concatenation must match the users_trgm index expression.
			const hay = `(u.username || ' ' || u.display_name || ' ' || u.email)`
			raw, sub := arg(q), arg(likeContains(q))
			where = append(where, `(`+hay+` ILIKE `+sub+` OR `+raw+` <% `+hay+`)`)
			pre := arg(likeEscaper.Replace(q) + "%")
			word := arg("% " + likeEscaper.Replace(q) + "%")
			order = `u.deactivated_at IS NOT NULL, (u.username ILIKE ` + pre + ` OR u.display_name ILIKE ` + pre + ` OR u.display_name ILIKE ` + word + `) DESC,
				word_similarity(` + raw + `, ` + hay + `) DESC, u.username`
		}
		limit := c.QueryInt("limit", 20, 100)
		list, err := collect(ctx, app, (*core.WireUser).Dest, `SELECT `+core.WireUserCols+` FROM users u WHERE `+strings.Join(where, " AND ")+
			` ORDER BY `+order+` LIMIT `+arg(limit), args...)
		if err != nil {
			return err
		}
		return c.OK(items[core.WireUser]{Items: list})
	}, core.Rate(600))

	byIDs := func(ctx context.Context, u *core.User, ids []core.ID) ([]core.WireUser, error) {
		sql, args := `SELECT `+core.WireUserCols+` FROM users u WHERE u.id=ANY($1)`, []any{ids}
		if u.IsGuest {
			sql, args = sql+" AND "+visibleOrAuthor(2), append(args, u.ID)
		}
		return collect(ctx, app, (*core.WireUser).Dest, sql+" ORDER BY u.username", args...)
	}
	app.Handle("GET /api/v1/users/by-ids", func(c *core.Ctx) error {
		ids := []core.ID{}
		for _, s := range strings.Split(c.Query("ids"), ",") {
			if s == "" {
				continue
			}
			id, err := core.ParseID(s)
			if err != nil {
				return core.Invalid("ids", "Send ids as a comma-separated list.")
			}
			ids = append(ids, id)
		}
		if len(ids) > 500 {
			return core.Invalid("ids", "Ask for at most 500 people at once.")
		}
		list, err := byIDs(c.Context(), c.User, ids)
		if err != nil {
			return err
		}
		return c.OK(items[core.WireUser]{Items: list})
	})
	app.Handle("GET /api/v1/users/{id}", func(c *core.Ctx) error {
		id, err := c.ParamID("id")
		if err != nil {
			return err
		}
		list, err := byIDs(c.Context(), c.User, []core.ID{id})
		if err != nil {
			return err
		}
		if len(list) == 0 {
			return core.NotFound("That person")
		}
		return c.OK(list[0])
	})

	app.Handle("GET /api/v1/groups", func(c *core.Ctx) error {
		list, err := groups(c.Context(), app, `(g.name ILIKE $1 OR g.display_name ILIKE $1)`, likeContains(c.Query("q")))
		if err != nil {
			return err
		}
		return c.OK(items[group]{Items: list})
	}, core.NoGuests())
	app.Handle("GET /api/v1/groups/{id}/members", func(c *core.Ctx) error {
		id, err := c.ParamID("id")
		if err != nil {
			return err
		}
		var ok bool
		if err := app.DB.QueryRow(c.Context(), `SELECT EXISTS(SELECT 1 FROM groups WHERE id=$1)`, id).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return core.NotFound("That group")
		}
		list, err := collect(c.Context(), app, (*core.WireUser).Dest, `SELECT `+core.WireUserCols+` FROM users u JOIN group_members g ON g.user_id=u.id WHERE g.group_id=$1 ORDER BY u.username`, id)
		if err != nil {
			return err
		}
		return c.OK(items[core.WireUser]{Items: list})
	}, core.NoGuests())
}
