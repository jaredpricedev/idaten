package admin

import (
	"time"

	"idaten/internal/core"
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

func (t *team) dest() []any {
	return []any{&t.ID, &t.Slug, &t.Name, &t.Description, &t.Open, &t.Role, &t.MemberCount, &t.RetentionDays, &t.ArchivedAt}
}

func (s *service) listTeams(c *core.Ctx) error {
	teams, err := collect(c.Context(), s.app.DB, (*team).dest, `SELECT t.id,t.slug,t.name,t.description,t.open,
		(SELECT role FROM team_members m WHERE m.team_id=t.id AND m.user_id=$1),
		(SELECT count(*) FROM team_members m WHERE m.team_id=t.id),t.retention_days,t.archived_at FROM teams t ORDER BY lower(t.name),t.id LIMIT 2000`, c.User.ID)
	if err != nil {
		return err
	}
	return c.OK(items(teams))
}

// adminChannel is a Channel with its size. Direct and group messages are private conversations and are not listed.
type adminChannel struct {
	core.Channel
	MemberCount int `json:"memberCount"`
}

func (a *adminChannel) dest() []any { return append(a.Dest(), &a.MemberCount) }

func (s *service) listChannels(c *core.Ctx) error {
	// A compliance officer places holds on, exports and reviews channels they are not in, so they must be able to find them.
	if !c.User.Can("teams.manage") && !c.User.Can("compliance.manage") {
		return core.Forbidden("Your account may not list all channels.")
	}
	limit := limitOf(c)
	channels, err := collect(c.Context(), s.app.DB, (*adminChannel).dest, `SELECT `+core.ChannelCols+`,
		(SELECT count(*) FROM channel_members m WHERE m.channel_id=c.id) FROM channels c
		WHERE c.team_id IS NOT NULL AND c.id > $1 AND (c.name || ' ' || c.slug || ' ' || c.purpose) ILIKE $2 ORDER BY c.id LIMIT `+itoa(int64(limit+1)),
		cursorID(c), likeArg(c.Query("q")))
	if err != nil {
		return err
	}
	return c.OK(page(channels, limit, func(a adminChannel) string { return a.ID.String() }))
}

// cursorID reads an id cursor; the zero id (all zeros, before every real one) starts the list.
func cursorID(c *core.Ctx) string { return c.QueryID("cursor").String() }
