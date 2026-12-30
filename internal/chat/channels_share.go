// Sharing a channel with other teams. The channel keeps one home team, whose admins, retention and integrations apply.
package chat

import (
	"fmt"
	"slices"

	"idaten/internal/core"
)

const maxSharedTeams = 20

func registerSharing(app *core.App) {
	app.Handle("GET /api/v1/channels/{id}/teams", channelTeams)
	app.Handle("PUT /api/v1/channels/{id}/teams/{teamId}", shareChannel, core.NoGuests(), core.Rate(60))
	app.Handle("DELETE /api/v1/channels/{id}/teams/{teamId}", unshareChannel, core.NoGuests(), core.Rate(60))
}

type channelTeam struct {
	ID       core.ID `json:"id"`
	Name     string  `json:"name"`
	Home     bool    `json:"home"`     // the team the channel belongs to
	Members  int     `json:"members"`  // people of that team who are in the channel
	CanEnd   bool    `json:"canEnd"`   // the caller may end sharing with it: an admin here or of that team
	TeamSize int     `json:"teamSize"` // people who could read or join it
}

// channelTeams tells everyone in the channel which teams can see it.
func channelTeams(c *core.Ctx) error {
	x, err := readChannel(c)
	if err != nil {
		return err
	}
	ch := x.Channel
	out := items[channelTeam]{Items: []channelTeam{}}
	if ch.Direct() {
		return c.OK(out)
	}
	out.Items, err = collect(c.Context(), c.App, func(t *channelTeam) []any {
		return []any{&t.ID, &t.Name, &t.Home, &t.Members, &t.TeamSize, &t.CanEnd}
	}, `SELECT t.id,t.name,t.id=$2,
		(SELECT count(*) FROM channel_members m JOIN team_members x ON x.user_id=m.user_id AND x.team_id=t.id WHERE m.channel_id=$1),
		(SELECT count(*) FROM team_members x JOIN users u ON u.id=x.user_id AND u.deactivated_at IS NULL WHERE x.team_id=t.id),
		EXISTS(SELECT 1 FROM team_members x WHERE x.team_id=t.id AND x.user_id=$4 AND x.role='admin')
		FROM teams t WHERE t.id=$2 OR t.id=ANY($3) ORDER BY t.id<>$2, t.name`, ch.ID, ch.TeamID, ch.SharedWith, c.User.ID)
	if err != nil {
		return err
	}
	for i := range out.Items {
		t := &out.Items[i]
		t.CanEnd = !t.Home && (x.CanManage || t.CanEnd)
	}
	return c.OK(out)
}

func shareChannel(c *core.Ctx) error {
	ctx, app, u := c.Context(), c.App, c.User
	x, err := manageChannel(c)
	if err != nil {
		return err
	}
	ch := x.Channel
	team, err := c.ParamID("teamId")
	if err != nil {
		return err
	}
	switch {
	case ch.Slug == "general":
		return core.BadRequest("General belongs to one team. Share another channel instead.")
	case ch.ArchivedAt != nil:
		return core.Conflict("This channel is archived. Unarchive it before sharing it.")
	case ch.InTeam(team):
		return c.NoContent()
	}
	// Only a team the caller is in, so sharing cannot be used to look for teams or to push a channel at strangers.
	if _, err := app.TeamRole(ctx, u, team); err != nil {
		if !u.Can("teams.manage") {
			return err
		}
	}
	var name string
	err = lockedTx(ctx, app, func(tx *core.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT name FROM teams WHERE id=$1 AND archived_at IS NULL`, team).Scan(&name); err != nil {
			if core.IsNoRows(err) {
				return core.NotFound("That team")
			}
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE channels SET shared_team_ids=array_append(shared_team_ids,$2), updated_at=now()
			WHERE id=$1 AND NOT $2=ANY(shared_team_ids) AND cardinality(shared_team_ids)<$3`, ch.ID, team, maxSharedTeams)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return core.Conflict("A channel can be shared with up to %d teams, once each.", maxSharedTeams)
		}
		return emitChannel(ctx, tx, "channel.updated", ch.ID)
	})
	if err != nil {
		return err
	}
	app.Audit(c, "channel.share", "channel", ch.ID.String(), map[string]any{"teamId": team, "kind": ch.Kind}, "")
	who := "People in that team can read and join it."
	if ch.Kind == "private" {
		who = "People in that team can now be added to it."
	}
	system(ctx, app, u, ch.ID, "shared", fmt.Sprintf("@%s shared this channel with the team %s. %s", u.Username, name, who), map[string]any{"teamId": team})
	return c.NoContent()
}

// unshareChannel ends sharing with one team. People who were here only through that team lose the channel at once.
func unshareChannel(c *core.Ctx) error {
	ctx, app, u := c.Context(), c.App, c.User
	x, err := readChannel(c)
	if err != nil {
		return err
	}
	ch := x.Channel
	team, err := c.ParamID("teamId")
	if err != nil {
		return err
	}
	if !x.CanManage {
		if err := app.RequireTeamAdmin(ctx, u, team); err != nil {
			return core.Forbidden("Only an admin of the channel or of that team can end sharing.")
		}
	}
	if !slices.Contains(ch.SharedWith, team) {
		return core.NotFound("That shared team")
	}
	var name string
	removed := 0
	err = lockedTx(ctx, app, func(tx *core.Tx) error {
		if err := tx.QueryRow(ctx, `UPDATE channels c SET shared_team_ids=array_remove(shared_team_ids,$2), updated_at=now() FROM teams t WHERE c.id=$1 AND t.id=$2 RETURNING t.name`, ch.ID, team).Scan(&name); err != nil {
			return err
		}
		gone, err := collectIDs(ctx, tx, `SELECT m.user_id FROM channel_members m JOIN channels c ON c.id=m.channel_id
			WHERE m.channel_id=$1 AND NOT EXISTS(SELECT 1 FROM team_members t WHERE t.user_id=m.user_id AND `+core.TeamHas+`)`, ch.ID)
		if err != nil {
			return err
		}
		for _, id := range gone {
			if err := keepChannelAdmin(ctx, tx, ch.ID, id); err != nil {
				return core.Conflict("The only admin of this private channel is in that team. Make someone who stays an admin first.")
			}
			if err := tx.RemoveChannelMember(ctx, ch.ID, id); err != nil {
				return err
			}
		}
		removed = len(gone)
		return emitChannel(ctx, tx, "channel.updated", ch.ID)
	})
	if err != nil {
		return err
	}
	app.Audit(c, "channel.unshare", "channel", ch.ID.String(), map[string]any{"teamId": team, "removed": removed}, "")
	system(ctx, app, u, ch.ID, "unshared", fmt.Sprintf("@%s ended sharing with the team %s.", u.Username, name), map[string]any{"teamId": team})
	return c.NoContent()
}
