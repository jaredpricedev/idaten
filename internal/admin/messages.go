package admin

import (
	"context"
	"encoding/json"

	"idaten/internal/core"

	"github.com/jackc/pgx/v5"
)

type querier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

const messageCols = `m.id,m.seq,m.channel_id,m.user_id,m.root_id,m.kind,m.body,m.props,m.priority,m.ack_requested,m.persistent,m.burn_seconds,m.expires_at,
 m.client_id,m.pinned_at,m.reply_count,m.last_reply_at,m.edited_at,m.deleted_at,m.created_at,
 COALESCE((SELECT json_agg(json_build_object('id',f.id,'name',f.name,'mime',f.mime,'size',f.size,'width',f.width,'height',f.height,'hasThumb',f.has_thumb) ORDER BY f.id) FROM files f WHERE f.message_id=m.id AND f.deleted_at IS NULL),'[]'),
 COALESCE((SELECT json_agg(json_build_object('emoji',emoji,'userIds',ids) ORDER BY first) FROM (SELECT emoji,json_agg(user_id ORDER BY created_at) AS ids,min(created_at) AS first FROM reactions WHERE message_id=m.id GROUP BY emoji) r),'[]'),
 COALESCE((SELECT json_agg(json_build_object('userId',user_id,'at',created_at) ORDER BY created_at) FROM acknowledgements WHERE message_id=m.id),'[]'),
 ARRAY(SELECT user_id FROM messages r WHERE r.root_id=m.id AND r.deleted_at IS NULL GROUP BY user_id ORDER BY max(seq) DESC LIMIT 4)`

// messages loads wire messages. tail is the WHERE (and ORDER BY) clause over "messages m".
func messages(ctx context.Context, q querier, tail string, args ...any) ([]core.Message, error) {
	rows, err := q.Query(ctx, `SELECT `+messageCols+` FROM messages m `+tail, args...)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (m core.Message, err error) {
		var files, reactions, acks []byte
		if err = r.Scan(&m.ID, &m.Seq, &m.ChannelID, &m.UserID, &m.RootID, &m.Kind, &m.Body, &m.Props, &m.Priority, &m.AckRequested, &m.Persistent, &m.BurnSeconds, &m.ExpiresAt,
			&m.ClientID, &m.PinnedAt, &m.ReplyCount, &m.LastReplyAt, &m.EditedAt, &m.DeletedAt, &m.CreatedAt, &files, &reactions, &acks, &m.Repliers); err != nil {
			return
		}
		if m.Repliers == nil {
			m.Repliers = []core.ID{}
		}
		for raw, into := range map[*[]byte]any{&files: &m.Files, &reactions: &m.Reactions, &acks: &m.Acks} {
			if err = json.Unmarshal(*raw, into); err != nil {
				return
			}
		}
		return
	})
	if out == nil {
		out = []core.Message{}
	}
	return out, err
}

// emitUpdated tells every open client to redraw these messages.
func emitUpdated(ctx context.Context, tx *core.Tx, ids []core.ID) error {
	if len(ids) == 0 {
		return nil
	}
	ms, err := messages(ctx, tx, `WHERE m.id=ANY($1) ORDER BY m.seq`, ids)
	if err != nil {
		return err
	}
	for _, m := range ms {
		if err := tx.Emit(ctx, core.ToChannel(m.ChannelID), "message.updated", map[string]any{"message": m.Redacted()}); err != nil {
			return err
		}
	}
	return nil
}
