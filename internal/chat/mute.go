// Muting channels, one or many. A muted channel does not count @channel and @here as waiting for me, so changing it
// changes the badge: both are written by one statement.
package chat

import (
	"context"
	"strconv"

	"muster/internal/core"
)

const maxMuteAtOnce = 500

// setMutedSQL mutes or unmutes memberships of $1 in the channels $2, counts their badges again, and tells the person
// about each channel that changed, all in one statement: the publication lock is held meanwhile.
const setMutedSQL = `WITH o AS (UPDATE channel_members cm SET muted=$3, mention_count=(SELECT count(*) FROM mentions n JOIN messages g ON g.id=n.message_id
		WHERE n.user_id=$1 AND n.done_at IS NULL AND n.seq>cm.last_read_seq AND g.channel_id=cm.channel_id AND g.deleted_at IS NULL AND (g.root_id IS NULL OR g.props ? 'broadcast')
		AND n.reason<>'thread' AND NOT ($3 AND n.reason IN ('channel','here')))
	WHERE cm.user_id=$1 AND cm.channel_id=ANY($2) AND cm.muted<>$3 RETURNING cm.channel_id),
	e AS (INSERT INTO events(type,audience,target,data) SELECT 'membership.changed','user',$1,jsonb_build_object('channelId',channel_id,'joined',true) FROM o
		UNION ALL SELECT 'catchup.changed','user',$1,'null' WHERE EXISTS(SELECT 1 FROM o) RETURNING id),
	woken AS (SELECT pg_notify('muster_ev', '') FROM e)
	SELECT (SELECT count(*) FROM o), (SELECT count(*) FROM woken)`

// setMuted returns how many memberships changed. The caller holds the publication lock and has checked the channels.
func setMuted(ctx context.Context, tx *core.Tx, user core.ID, channels []core.ID, muted bool) (changed int, err error) {
	var events int
	err = tx.QueryRow(ctx, setMutedSQL, user, channels, muted).Scan(&changed, &events)
	return changed, err
}

func muteMany(c *core.Ctx) error {
	ctx, app, u := c.Context(), c.App, c.User
	var in struct {
		ChannelIDs []core.ID
		Muted      *bool
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	if in.Muted == nil {
		return core.Invalid("muted", "Send true to mute or false to unmute.")
	}
	if len(in.ChannelIDs) > maxMuteAtOnce {
		return core.Invalid("channelIds", "Change at most "+strconv.Itoa(maxMuteAtOnce)+" channels at once.")
	}
	// Only channels I am in and may still read. Anything else is passed over, so the answer says nothing about it.
	can, _, err := readable(ctx, app.DB, u)
	if err != nil {
		return err
	}
	mine := make([]core.ID, 0, len(in.ChannelIDs))
	for _, id := range in.ChannelIDs {
		if x := can[id]; x != nil && x.Member {
			mine = append(mine, id)
		}
	}
	changed := 0
	if len(mine) > 0 {
		err = lockedTx(ctx, app, func(tx *core.Tx) error {
			changed, err = setMuted(ctx, tx, u.ID, mine, *in.Muted)
			return err
		})
		if err != nil {
			return err
		}
	}
	return c.OK(map[string]int{"changed": changed})
}
