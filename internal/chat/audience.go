// Who can read what is written in a channel.
package chat

import (
	"context"

	"muster/internal/core"

	"github.com/jackc/pgx/v5"
)

const maxReaderGuests = 50

type readerTeam struct {
	ID     core.ID `json:"id"`
	Name   string  `json:"name"`
	People int     `json:"people"`
	Home   bool    `json:"home"`
	Open   bool    `json:"open"` // anybody who is not a guest may join it
}

type readers struct {
	People     int             `json:"people"`
	Members    int             `json:"members"`
	Teams      []readerTeam    `json:"teams"`
	Guests     []core.ID       `json:"guests"`
	GuestCount int             `json:"guestCount"`
	Users      []core.WireUser `json:"users"`
	Auditors   bool            `json:"auditors"`
}

func registerAudience(app *core.App) {
	app.Handle("GET /api/v1/channels/{id}/audience", func(c *core.Ctx) error {
		x, err := readChannel(c)
		if err != nil {
			return err
		}
		a, err := channelReaders(c.Context(), c.App, x.Channel)
		if err != nil {
			return err
		}
		return c.OK(a)
	})
}

// readerFacts is one set of accounts about which the access rules can only give one answer: the same membership,
// guest flag, teams and (for a channel with an access rule) attributes.
type readerFacts struct {
	member, guest bool
	attrs         map[string][]string
	teams         []core.ID // the channel's teams these people are in
	n             int
	guests        []core.ID
}

// The candidates are everybody who could possibly pass: team members of a public channel, members of any other. SQL
// only gathers the facts. Whether they can read is decided by ChannelAccess.Decide, the same code that lets them in,
// so the count cannot drift from the rule.
//
// $1 channel, $2 the channel's teams, $3 whether it has an access rule.
const (
	factCols  = `,u.is_guest, CASE WHEN $3 THEN u.attributes ELSE '{}'::jsonb END, COALESCE(p.teams,'{}'), count(*), COALESCE(array_agg(u.id) FILTER (WHERE u.is_guest),'{}')`
	inTeams   = `WITH p AS (SELECT user_id, array_agg(team_id) teams FROM team_members WHERE team_id=ANY($2) GROUP BY user_id) `
	liveUsers = ` u.kind='person' AND u.deactivated_at IS NULL`

	publicFacts = inTeams + `SELECT m.user_id IS NOT NULL` + factCols + ` FROM p JOIN users u ON u.id=p.user_id AND` + liveUsers + `
		LEFT JOIN channel_members m ON m.channel_id=$1 AND m.user_id=p.user_id GROUP BY 1,2,3,4`
	memberFacts = inTeams + `SELECT true` + factCols + ` FROM channel_members m JOIN users u ON u.id=m.user_id AND` + liveUsers + `
		LEFT JOIN p ON p.user_id=m.user_id WHERE m.channel_id=$1 GROUP BY 1,2,3,4`
)

func channelReaders(ctx context.Context, app *core.App, ch core.Channel) (*readers, error) {
	out := &readers{Teams: []readerTeam{}, Guests: []core.ID{}, Users: []core.WireUser{}}
	teams := []core.ID{}
	if !ch.Direct() {
		teams = append([]core.ID{ch.TeamID}, ch.SharedWith...)
	}
	sql := memberFacts
	if ch.Kind == "public" {
		sql = publicFacts
	}
	rows, err := app.DB.Query(ctx, sql, ch.ID, teams, ch.Policy != nil)
	if err != nil {
		return nil, err
	}
	var f readerFacts
	var guests []core.ID
	open := map[core.ID]int{} // per team, the people who need no invitation
	_, err = pgx.ForEachRow(rows, []any{&f.member, &f.guest, &f.attrs, &f.teams, &f.n, &f.guests}, func() error {
		x := core.ChannelAccess{Channel: ch, Member: f.member}
		if len(f.teams) > 0 {
			x.TeamRole = "member"
		}
		x.Decide(&core.User{IsGuest: f.guest, Attributes: f.attrs})
		f.attrs = nil // the next row must not add to this map
		if !x.CanRead {
			return nil
		}
		out.People += f.n
		if f.member {
			out.Members += f.n
		}
		guests = append(guests, f.guests...)
		if ch.Kind == "public" && !f.guest {
			for _, t := range f.teams {
				open[t] += f.n
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if ch.Kind == "public" {
		out.Teams, err = collect(ctx, app, func(t *readerTeam) []any { return []any{&t.ID, &t.Name, &t.Home, &t.Open} },
			`SELECT id,name,id=$2,open AND archived_at IS NULL FROM teams WHERE id=ANY($1) ORDER BY id<>$2, name, id`, teams, ch.TeamID)
		if err != nil {
			return nil, err
		}
		for i := range out.Teams {
			out.Teams[i].People = open[out.Teams[i].ID]
		}
	}

	if out.GuestCount = len(guests); out.GuestCount > 0 {
		out.Users, err = collect(ctx, app, (*core.WireUser).Dest,
			`SELECT `+core.WireUserCols+` FROM users u WHERE u.id=ANY($1) ORDER BY lower(COALESCE(NULLIF(u.display_name,''),u.username)), u.id LIMIT $2`, guests, maxReaderGuests)
		if err != nil {
			return nil, err
		}
		for _, u := range out.Users {
			out.Guests = append(out.Guests, u.ID)
		}
	}

	// Reading what others wrote takes compliance.manage and messages.read_any, from one role or two (see the admin
	// routes for export and review). Such a person can read this channel without being in the count.
	err = app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users u WHERE u.deactivated_at IS NULL AND u.roles<>'{}'
		AND EXISTS(SELECT 1 FROM roles r WHERE r.name=ANY(u.roles) AND r.permissions && '{*,compliance.manage}')
		AND EXISTS(SELECT 1 FROM roles r WHERE r.name=ANY(u.roles) AND r.permissions && '{*,messages.read_any}'))`).Scan(&out.Auditors)
	return out, err
}
