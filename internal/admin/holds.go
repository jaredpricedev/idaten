package admin

import (
	"context"
	"strings"
	"time"

	"idaten/internal/core"
)

type hold struct {
	ID           core.ID    `json:"id"`
	Name         string     `json:"name"`
	Reason       string     `json:"reason"`
	UserIDs      []core.ID  `json:"userIds"`
	ChannelIDs   []core.ID  `json:"channelIds"`
	StartsAt     *time.Time `json:"startsAt"`
	EndsAt       *time.Time `json:"endsAt"`
	ReleasedAt   *time.Time `json:"releasedAt"`
	CreatedAt    time.Time  `json:"createdAt"`
	MessageCount int64      `json:"messageCount"`
}

func (h *hold) dest() []any {
	return []any{&h.ID, &h.Name, &h.Reason, &h.UserIDs, &h.ChannelIDs, &h.StartsAt, &h.EndsAt, &h.ReleasedAt, &h.CreatedAt, &h.MessageCount}
}

// The count follows msg_held: what the person wrote, what is in the channels, and the direct messages they are in.
const holdSelect = `SELECT h.id,h.name,h.reason,h.user_ids,h.channel_ids,h.starts_at,h.ends_at,h.released_at,h.created_at,
 (SELECT count(*) FROM (
    SELECT m.id,m.created_at FROM messages m WHERE m.user_id=ANY(h.user_ids)
    UNION SELECT m.id,m.created_at FROM messages m WHERE m.channel_id=ANY(h.channel_ids)
    UNION SELECT m.id,m.created_at FROM messages m JOIN message_moves v ON v.message_id=m.id WHERE v.from_channel=ANY(h.channel_ids)
    UNION SELECT m.id,m.created_at FROM messages m WHERE m.channel_id IN (SELECT c.id FROM channels c JOIN channel_members cm ON cm.channel_id=c.id WHERE c.team_id IS NULL AND cm.user_id=ANY(h.user_ids))
  ) x WHERE (h.starts_at IS NULL OR x.created_at>=h.starts_at) AND (h.ends_at IS NULL OR x.created_at<=h.ends_at))
 FROM legal_holds h `

func (s *service) listHolds(c *core.Ctx) error {
	holds, err := collect(c.Context(), s.app.DB, (*hold).dest, holdSelect+`ORDER BY (h.released_at IS NOT NULL), h.created_at DESC`)
	if err != nil {
		return err
	}
	return c.OK(items(holds))
}

func (s *service) createHold(c *core.Ctx) error {
	var in hold
	if err := c.Bind(&in); err != nil {
		return err
	}
	in.ID, in.Name, in.Reason = core.NewID(), strings.TrimSpace(in.Name), strings.TrimSpace(in.Reason)
	switch {
	case in.Name == "":
		return core.Invalid("name", "Give the hold a name, such as the case number.")
	case len(in.UserIDs)+len(in.ChannelIDs) == 0:
		return core.Invalid("userIds", "Choose at least one person or channel to hold.")
	case len(in.UserIDs)+len(in.ChannelIDs) > 1000:
		return core.Invalid("userIds", "A hold covers up to 1,000 people and channels. Create a second hold for the rest.")
	case in.StartsAt != nil && in.EndsAt != nil && in.EndsAt.Before(*in.StartsAt):
		return core.Invalid("endsAt", "The end date is before the start date.")
	}
	if in.UserIDs == nil {
		in.UserIDs = []core.ID{}
	}
	if in.ChannelIDs == nil {
		in.ChannelIDs = []core.ID{}
	}
	ctx := c.Context()
	var users, channels int
	if err := s.app.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM users WHERE id=ANY($1)), (SELECT count(*) FROM channels WHERE id=ANY($2))`, in.UserIDs, in.ChannelIDs).Scan(&users, &channels); err != nil {
		return err
	}
	if users != len(in.UserIDs) || channels != len(in.ChannelIDs) {
		return core.Invalid("userIds", "Some of those people or channels do not exist, or are listed twice.")
	}
	err := s.app.Tx(ctx, func(tx *core.Tx) error {
		// Waits for any purge in progress, so nothing covered is removed after this request returns.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, holdLock); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO legal_holds(id,name,reason,user_ids,channel_ids,starts_at,ends_at,creator_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`,
			in.ID, in.Name, in.Reason, in.UserIDs, in.ChannelIDs, in.StartsAt, in.EndsAt, c.User.ID)
		return err
	})
	if err != nil {
		return err
	}
	s.app.Audit(c, "legal_hold.created", "legal_hold", in.ID.String(), map[string]any{"name": in.Name, "userIds": in.UserIDs, "channelIds": in.ChannelIDs}, "")
	h, err := s.hold(ctx, in.ID)
	if err != nil {
		return err
	}
	return c.JSON(201, h)
}

func (s *service) hold(ctx context.Context, id core.ID) (*hold, error) {
	h := &hold{}
	err := s.app.DB.QueryRow(ctx, holdSelect+`WHERE h.id=$1`, id).Scan(h.dest()...)
	if core.IsNoRows(err) {
		return nil, core.NotFound("That legal hold")
	}
	return h, err
}

func (s *service) releaseHold(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	tag, err := s.app.DB.Exec(c.Context(), `UPDATE legal_holds SET released_at=now() WHERE id=$1 AND released_at IS NULL`, id)
	if err != nil {
		return err
	}
	h, err := s.hold(c.Context(), id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		s.app.Audit(c, "legal_hold.released", "legal_hold", id.String(), map[string]any{"name": h.Name}, "")
	}
	return c.OK(h)
}
