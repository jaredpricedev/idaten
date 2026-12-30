// Acting on one message from outside the channel: marking it read from a notification, and putting it on a person's
// Catch up because an alert is theirs to look at.
package chat

import (
	"context"
	"encoding/json"

	"idaten/internal/core"
)

// readMessage does the right thing from a message id alone, which is all a push notification carries: the channel is
// read up to the message, or the thread if the reply is only there. Nothing moves backwards, and an acknowledgement
// that is owed stays owed.
func (s *messages) readMessage(c *core.Ctx) error {
	ctx, u := c.Context(), c.User
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	m, x, err := s.load(ctx, u, id)
	if err != nil {
		return err
	}
	if x.Member {
		var props map[string]any
		json.Unmarshal(m.Props, &props)
		if m.RootID.IsZero() || props["broadcast"] != nil {
			err = readChannelTo(ctx, s.app, u.ID, &x.Channel, m.Seq, true, true)
		} else {
			err = s.readThreadTo(ctx, u.ID, m.RootID, m.Seq)
			if err == nil && x.Channel.ReceiptsSince != nil {
				noteRead(s.app, x.Channel.ID, m.RootID, u.ID, m.Seq)
			}
		}
		if err != nil {
			return err
		}
	}
	// A reminder about this message is what the notification was for, so it is dealt with too.
	tag, err := s.app.DB.Exec(ctx, `UPDATE saved_messages SET remind_at=NULL,reply_target=NULL WHERE user_id=$1 AND message_id=$2 AND remind_at<=now()`, u.ID, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		if err := s.app.Emit(ctx, core.ToUser(u.ID), "catchup.changed", nil); err != nil {
			return err
		}
	}
	return c.NoContent()
}

// Address puts a message on a person's Catch up, like a mention of them, and queues a notification. The caller has
// checked that they may read it. why is "oncall" or "handover".
func (s *messages) Address(ctx context.Context, tx *core.Tx, msg, user core.ID, why string) error {
	if err := tx.LockOrder(ctx); err != nil {
		return err
	}
	var channel core.ID
	if err := tx.QueryRow(ctx, `INSERT INTO mentions(message_id,user_id,reason,seq) SELECT id,$2,'direct',seq FROM messages WHERE id=$1
		ON CONFLICT (message_id,user_id) DO UPDATE SET done_at=NULL, reason='direct' RETURNING (SELECT channel_id FROM messages WHERE id=$1)`, msg, user).Scan(&channel); err != nil {
		return err
	}
	if err := tx.Emit(ctx, core.ToUser(user), "mention", map[string]any{"messageId": msg, "channelId": channel, "reason": "direct"}); err != nil {
		return err
	}
	// After "mention", which open screens count for themselves: this gives them the true number.
	if err := recount(ctx, tx, user, []core.ID{channel}); err != nil {
		return err
	}
	if err := tx.Emit(ctx, core.ToUser(user), "catchup.changed", nil); err != nil {
		return err
	}
	// Somebody on call who follows the channel already has a notification for a new alert; one is enough.
	_, err := tx.Exec(ctx, `INSERT INTO notification_queue(user_id,message_id,kind,payload)
		SELECT u.id,$1,k,jsonb_build_object('reason',$3::text) FROM users u, unnest(ARRAY['push','email']) k
		WHERE u.id=$2 AND (k='push' OR u.prefs->>'notifyEmail' IN ('immediate','hourly'))
		AND ($3::text<>'oncall' OR NOT EXISTS(SELECT 1 FROM notification_queue q WHERE q.user_id=$2 AND q.message_id=$1 AND q.kind=k AND q.payload ? 'reason'))`, msg, user, why)
	return err
}

// Unaddress takes the message off the person's Catch up and drops what was queued to tell them.
func (s *messages) Unaddress(ctx context.Context, tx *core.Tx, msg, user core.ID) error {
	if err := tx.LockOrder(ctx); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE notification_queue SET done_at=now(), outcome='Not sent: the alert was taken or handed on'
		WHERE done_at IS NULL AND user_id=$2 AND message_id=$1 AND payload->>'reason' IN ('oncall','handover')`, msg, user); err != nil {
		return err
	}
	channels, err := collectIDs(ctx, tx, `UPDATE mentions n SET done_at=now() FROM messages m WHERE n.message_id=$1 AND n.user_id=$2 AND n.done_at IS NULL AND m.id=n.message_id RETURNING m.channel_id`, msg, user)
	if err != nil || len(channels) == 0 {
		return err
	}
	if err := recount(ctx, tx, user, channels); err != nil {
		return err
	}
	return tx.Emit(ctx, core.ToUser(user), "catchup.changed", nil)
}
