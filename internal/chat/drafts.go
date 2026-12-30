// Drafts follow a person between devices.
package chat

import (
	"context"
	"encoding/json"
	"time"

	"idaten/internal/core"

	"github.com/jackc/pgx/v5"
)

type draft struct {
	ChannelID core.ID        `json:"channelId"`
	RootID    core.ID        `json:"rootId"`
	Body      string         `json:"body"`
	Props     map[string]any `json:"props"`
	UpdatedAt time.Time      `json:"updatedAt"`
}

func registerDrafts(s *messages) { s.app.Handle("PUT /api/v1/drafts", s.putDraft, core.Rate(300)) }

// draftsFor lists my drafts in channels I can still read, for bootstrap.
func draftsFor(ctx context.Context, app *core.App, u *core.User) ([]draft, error) {
	_, ids, err := readable(ctx, app.DB, u)
	if err != nil {
		return nil, err
	}
	rows, err := app.DB.Query(ctx, `SELECT channel_id,NULLIF(root_id,'00000000-0000-0000-0000-000000000000'),body,props,updated_at FROM drafts WHERE user_id=$1 AND channel_id=ANY($2) ORDER BY updated_at DESC LIMIT 500`, u.ID, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[draft])
}

func (s *messages) putDraft(c *core.Ctx) error {
	var d draft
	if err := c.Bind(&d); err != nil {
		return err
	}
	ctx := c.Context()
	if _, err := s.app.CanRead(ctx, c.User, d.ChannelID); err != nil {
		return err
	}
	if err := checkBody(d.Body); err != nil {
		return err
	}
	if d.Props == nil {
		d.Props = map[string]any{}
	}
	if b, _ := json.Marshal(d.Props); len(b) > 16<<10 {
		return core.Invalid("props", "The draft's properties are too large.")
	}
	// The zero id means "not in a thread"; the primary key cannot hold null.
	root := d.RootID.String()
	err := s.publish(ctx, func(tx *core.Tx) error {
		if d.Body == "" {
			d.Props, d.UpdatedAt = map[string]any{}, time.Now()
			tag, err := tx.Exec(ctx, `DELETE FROM drafts WHERE user_id=$1 AND channel_id=$2 AND root_id=$3::uuid`, c.User.ID, d.ChannelID, root)
			if err != nil || tag.RowsAffected() == 0 {
				return err
			}
		} else if err := tx.QueryRow(ctx, `INSERT INTO drafts(user_id,channel_id,root_id,body,props) VALUES($1,$2,$3::uuid,$4,$5)
			ON CONFLICT (user_id,channel_id,root_id) DO UPDATE SET body=$4,props=$5,updated_at=now() RETURNING updated_at`, c.User.ID, d.ChannelID, root, d.Body, d.Props).Scan(&d.UpdatedAt); err != nil {
			return err
		}
		return tx.Emit(ctx, core.ToUser(c.User.ID), "draft.changed", map[string]any{"draft": d})
	})
	if err != nil {
		return err
	}
	return c.NoContent()
}
