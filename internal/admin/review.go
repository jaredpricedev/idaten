package admin

import (
	"slices"
	"strconv"

	"idaten/internal/core"
)

type messagePage struct {
	Messages []core.Message  `json:"messages"`
	Users    []core.WireUser `json:"users"`
	HasOlder bool            `json:"hasOlder"`
	HasNewer bool            `json:"hasNewer"`
}

// reviewMessages lets a compliance officer read any channel, including direct messages. Deleted messages show the text
// they had. Every call is audited.
func (s *service) reviewMessages(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	ctx := c.Context()
	var exists bool
	if err := s.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM channels WHERE id=$1)`, id).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return core.NotFound("That channel")
	}
	limit := limitOf(c)
	before, _ := strconv.ParseInt(c.Query("before"), 10, 64)
	after, _ := strconv.ParseInt(c.Query("after"), 10, 64)
	var ms []core.Message
	if after > 0 {
		ms, err = messages(ctx, s.app.DB, `WHERE (m.channel_id,m.seq)>($1,$2) AND (m.channel_id,m.seq)<=($1,9223372036854775807) ORDER BY m.channel_id, m.seq LIMIT $3`, id, after, limit+1)
	} else {
		if before <= 0 {
			before = 1<<63 - 1
		}
		ms, err = messages(ctx, s.app.DB, `WHERE (m.channel_id,m.seq)<($1,$2) AND (m.channel_id,m.seq)>=($1,0) ORDER BY m.channel_id DESC, m.seq DESC LIMIT $3`, id, before, limit+1)
	}
	if err != nil {
		return err
	}
	out := messagePage{}
	more := len(ms) > limit
	if more {
		ms = ms[:limit]
	}
	if after > 0 {
		out.HasNewer, out.HasOlder = more, true
	} else {
		slices.Reverse(ms)
		out.HasOlder, out.HasNewer = more, before != 1<<63-1
	}
	seen := map[core.ID]bool{}
	var users, deleted []core.ID
	for _, m := range ms {
		if !seen[m.UserID] {
			seen[m.UserID] = true
			users = append(users, m.UserID)
		}
		if m.DeletedAt != nil && m.Body == "" {
			deleted = append(deleted, m.ID)
		}
	}
	if len(deleted) > 0 {
		type kept struct {
			id   core.ID
			body string
		}
		revs, err := collect(ctx, s.app.DB, func(k *kept) []any { return []any{&k.id, &k.body} },
			`SELECT DISTINCT ON (message_id) message_id,body FROM message_revisions WHERE message_id=ANY($1) AND action='delete' ORDER BY message_id,created_at DESC`, deleted)
		if err != nil {
			return err
		}
		for _, r := range revs {
			for i := range ms {
				if ms[i].ID == r.id {
					ms[i].Body = r.body
				}
			}
		}
	}
	if out.Users, err = s.app.WireUsers(ctx, users...); err != nil {
		return err
	}
	if out.Users == nil {
		out.Users = []core.WireUser{}
	}
	out.Messages = ms
	s.app.Audit(c, "compliance.channel_reviewed", "channel", id.String(), map[string]any{"messages": len(ms), "before": before, "after": after}, "")
	return c.OK(out)
}
