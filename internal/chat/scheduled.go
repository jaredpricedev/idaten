// Scheduled messages and reminders: work that is due later, claimed from the database so any pod can do it once.
package chat

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"idaten/internal/core"

	"github.com/jackc/pgx/v5"
)

type scheduled struct {
	ID        core.ID   `json:"id"`
	ChannelID core.ID   `json:"channelId"`
	RootID    core.ID   `json:"rootId"`
	Body      string    `json:"body"`
	FileIDs   []core.ID `json:"fileIds"`
	Priority  string    `json:"priority"`
	SendAt    time.Time `json:"sendAt"`
	Error     string    `json:"error"`
}

const scheduledCols = `id,channel_id,root_id,body,file_ids,priority,send_at,error`

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func registerScheduled(s *messages) {
	h := s.app.Handle
	h("GET /api/v1/scheduled", s.listScheduled)
	h("POST /api/v1/scheduled", s.addScheduled, core.Rate(60))
	h("PATCH /api/v1/scheduled/{id}", s.patchScheduled)
	h("DELETE /api/v1/scheduled/{id}", s.deleteScheduled)
	h("POST /api/v1/scheduled/{id}/send", s.sendScheduled, core.Rate(60))
	s.app.Job("scheduled-messages", 5*time.Second, s.sendDue)
	s.app.Job("reminders", 10*time.Second, s.remindDue)
}

func (s *messages) listScheduled(c *core.Ctx) error {
	rows, err := s.app.DB.Query(c.Context(), `SELECT `+scheduledCols+` FROM scheduled_messages WHERE user_id=$1 AND sent_at IS NULL ORDER BY send_at LIMIT 500`, c.User.ID)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[scheduled])
	if err != nil {
		return err
	}
	return c.OK(map[string]any{"items": items, "nextCursor": ""})
}

// check refuses at scheduling time what would certainly fail at send time.
func (s *messages) check(ctx context.Context, u *core.User, v *scheduled) error {
	if _, err := s.app.CanPost(ctx, u, v.ChannelID); err != nil {
		return err
	}
	if err := checkBody(v.Body); err != nil {
		return err
	}
	if v.FileIDs == nil {
		v.FileIDs = []core.ID{}
	}
	if strings.TrimSpace(v.Body) == "" && len(v.FileIDs) == 0 {
		return core.Invalid("body", "Write a message or attach a file.")
	}
	if v.Priority != "" && v.Priority != "important" && v.Priority != "urgent" {
		return core.Invalid("priority", `Priority is "important", "urgent" or empty.`)
	}
	if v.SendAt.Before(time.Now()) || v.SendAt.After(time.Now().AddDate(1, 0, 0)) {
		return core.Invalid("sendAt", "Choose a time between now and one year from now.")
	}
	if !v.RootID.IsZero() {
		var ok bool
		if err := s.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE id=$1 AND channel_id=$2 AND root_id IS NULL)`, v.RootID, v.ChannelID).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return core.Invalid("rootId", "The thread you are replying to is not in this channel.")
		}
	}
	if len(v.FileIDs) > 0 {
		var n int
		if err := s.app.DB.QueryRow(ctx, `SELECT count(*) FROM files WHERE id=ANY($1) AND user_id=$2 AND message_id IS NULL AND purpose='message' AND deleted_at IS NULL`, v.FileIDs, u.ID).Scan(&n); err != nil {
			return err
		}
		if n != len(v.FileIDs) || n > maxFiles {
			return core.Invalid("fileIds", "One of the files cannot be attached. Upload it again.")
		}
	}
	return nil
}

func (s *messages) addScheduled(c *core.Ctx) error {
	var v scheduled
	if err := c.Bind(&v); err != nil {
		return err
	}
	if err := s.check(c.Context(), c.User, &v); err != nil {
		return err
	}
	v.ID, v.Error = core.NewID(), ""
	var count int
	if err := s.app.DB.QueryRow(c.Context(), `SELECT count(*) FROM scheduled_messages WHERE user_id=$1 AND sent_at IS NULL`, c.User.ID).Scan(&count); err != nil {
		return err
	}
	if count >= 500 {
		return core.Conflict("You already have 500 scheduled messages. Delete some first.")
	}
	if _, err := s.app.DB.Exec(c.Context(), `INSERT INTO scheduled_messages(id,user_id,channel_id,root_id,body,file_ids,priority,send_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`,
		v.ID, c.User.ID, v.ChannelID, v.RootID, v.Body, v.FileIDs, v.Priority, v.SendAt); err != nil {
		return err
	}
	return c.OK(v)
}

// own reads the caller's unsent row. Anyone else's id looks like no row at all. It takes no lock: a transaction held
// while checking or posting would need a second connection, and enough requests at once would then wait for each other
// for ever.
func (s *messages) own(ctx context.Context, user, id core.ID) (*scheduled, error) {
	rows, err := s.app.DB.Query(ctx, `SELECT `+scheduledCols+` FROM scheduled_messages WHERE id=$1 AND user_id=$2 AND sent_at IS NULL`, id, user)
	if err != nil {
		return nil, err
	}
	v, err := pgx.CollectExactlyOneRow(rows, pgx.RowToAddrOfStructByPos[scheduled])
	if core.IsNoRows(err) {
		return nil, core.NotFound("That scheduled message")
	}
	return v, err
}

func (s *messages) patchScheduled(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	var in struct {
		Body     *string    `json:"body"`
		FileIDs  *[]core.ID `json:"fileIds"`
		Priority *string    `json:"priority"`
		SendAt   *time.Time `json:"sendAt"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	ctx := c.Context()
	v, err := s.own(ctx, c.User.ID, id)
	if err != nil {
		return err
	}
	if in.Body != nil {
		v.Body = *in.Body
	}
	if in.FileIDs != nil {
		v.FileIDs = *in.FileIDs
	}
	if in.Priority != nil {
		v.Priority = *in.Priority
	}
	if in.SendAt != nil {
		v.SendAt = *in.SendAt
	}
	if err := s.check(ctx, c.User, v); err != nil {
		return err
	}
	v.Error = ""
	tag, err := s.app.DB.Exec(ctx, `UPDATE scheduled_messages SET body=$2,file_ids=$3,priority=$4,send_at=$5,error='' WHERE id=$1 AND sent_at IS NULL`, id, v.Body, v.FileIDs, v.Priority, v.SendAt)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return core.NotFound("That scheduled message") // sent meanwhile
	}
	return c.OK(v)
}

func (s *messages) deleteScheduled(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	tag, err := s.app.DB.Exec(c.Context(), `DELETE FROM scheduled_messages WHERE id=$1 AND user_id=$2 AND sent_at IS NULL`, id, c.User.ID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return core.NotFound("That scheduled message")
	}
	return c.NoContent()
}

// deliver posts a claimed row as its author. The row id is the idempotency key, so a crash between posting and marking
// cannot send twice. Access is checked again by Post.
func (s *messages) deliver(ctx context.Context, user core.ID, v *scheduled) (*core.Message, error) {
	u, err := s.app.UserByID(ctx, user)
	if err != nil {
		return nil, err
	}
	var active bool
	if err := s.app.DB.QueryRow(ctx, `SELECT deactivated_at IS NULL FROM users WHERE id=$1`, user).Scan(&active); err != nil {
		return nil, err
	}
	if !active {
		return nil, core.Forbidden("This account is deactivated.")
	}
	return s.Post(ctx, u, core.PostInput{ChannelID: v.ChannelID, RootID: v.RootID, Body: v.Body, FileIDs: v.FileIDs, Priority: v.Priority, ClientID: v.ID.String()})
}

func (s *messages) sendScheduled(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	ctx := c.Context()
	v, err := s.own(ctx, c.User.ID, id)
	if err != nil {
		return err
	}
	// The job may send the same row now; the row id as client id makes both the same message.
	m, err := s.deliver(ctx, c.User.ID, v)
	if err != nil {
		return err
	}
	if _, err := s.app.DB.Exec(context.WithoutCancel(ctx), `UPDATE scheduled_messages SET sent_at=now(),error='' WHERE id=$1 AND sent_at IS NULL`, id); err != nil {
		return err
	}
	return c.OK(m)
}

// sendDue claims one due row at a time, so a slow or failing one holds back nothing else.
func (s *messages) sendDue(ctx context.Context) error {
	var failed error
	skip := []core.ID{}
	for range 200 {
		var id core.ID
		err := pgx.BeginFunc(ctx, s.app.DB, func(tx pgx.Tx) error {
			var user core.ID
			var v scheduled
			err := tx.QueryRow(ctx, `SELECT user_id,`+scheduledCols+` FROM scheduled_messages WHERE sent_at IS NULL AND error='' AND send_at<=now() AND NOT id=ANY($1)
				ORDER BY send_at LIMIT 1 FOR UPDATE SKIP LOCKED`, skip).Scan(&user, &v.ID, &v.ChannelID, &v.RootID, &v.Body, &v.FileIDs, &v.Priority, &v.SendAt, &v.Error)
			if err != nil {
				return err
			}
			id = v.ID
			_, err = s.deliver(ctx, user, &v)
			var refused *core.Error
			if errors.As(err, &refused) && refused.Status < 500 {
				_, err = tx.Exec(ctx, `UPDATE scheduled_messages SET error=$2 WHERE id=$1`, id, refused.Msg)
				return err
			}
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE scheduled_messages SET sent_at=now() WHERE id=$1`, id)
			return err
		})
		switch {
		case core.IsNoRows(err):
			return failed
		case err != nil && id.IsZero():
			return err
		case err != nil: // try the others; this one is retried next run
			skip, failed = append(skip, id), err
		}
	}
	return failed
}

// remindDue tells people about saved messages whose reminder time has come, once each. Each reminder has its own short
// transaction, so the publication lock is held only for the insert.
func (s *messages) remindDue(ctx context.Context) error {
	for range 500 {
		var user, id core.ID
		err := s.app.DB.QueryRow(ctx, `SELECT user_id,message_id FROM saved_messages WHERE remind_at<=now() AND reminded_at IS NULL ORDER BY remind_at LIMIT 1`).Scan(&user, &id)
		if core.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := s.remind(ctx, user, id); err != nil {
			return err
		}
	}
	return nil
}

// remind prepares the event, then claims the reminder and publishes it in one transaction.
func (s *messages) remind(ctx context.Context, user, id core.ID) error {
	u, err := s.app.UserByID(ctx, user)
	if err != nil {
		return err
	}
	m, x, err := s.load(ctx, u, id)
	var refused *core.Error
	lapsed := errors.As(err, &refused) // no longer readable: the reminder lapses quietly
	if err != nil && !lapsed {
		return err
	}
	var payload map[string]any
	if !lapsed && m.DeletedAt == nil {
		if err := hydrate(ctx, s.app.DB, core.ID{}, []*core.Message{m}); err != nil {
			return err
		}
		name := x.Channel.Name
		if x.Channel.Direct() {
			name = ""
		}
		author, err := s.app.UserByID(ctx, m.UserID)
		if err != nil {
			return err
		}
		payload = map[string]any{"reason": "reminder", "channelId": m.ChannelID, "channelName": name, "author": author.Name()}
		if m.BurnSeconds == nil {
			payload["snippet"] = snippet(m.Body, 180)
		}
	}
	// Order this claim with new replies, which can cancel the reminder.
	return s.publish(ctx, func(tx *core.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE saved_messages SET reminded_at=now(),reply_target=NULL WHERE user_id=$1 AND message_id=$2 AND reminded_at IS NULL AND remind_at<=now()`, user, id)
		if err != nil || tag.RowsAffected() == 0 || payload == nil {
			return err
		}
		if err := tx.Emit(ctx, core.ToUser(user), "reminder", map[string]any{"message": m, "channel": x.Channel}); err != nil {
			return err
		}
		if err := tx.Emit(ctx, core.ToUser(user), "catchup.changed", nil); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO notification_queue(user_id,message_id,kind,payload) VALUES($1,$2,'push',$3)`, user, id, payload)
		return err
	})
}
