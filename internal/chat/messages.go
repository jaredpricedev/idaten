// The message routes: reading a channel, and acting on one message.
package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"idaten/internal/core"
	"idaten/internal/ws"

	"github.com/jackc/pgx/v5"
)

type messagePage struct {
	Messages []core.Message  `json:"messages"`
	Users    []core.WireUser `json:"users"`
	HasOlder bool            `json:"hasOlder"`
	HasNewer bool            `json:"hasNewer"`
}

func registerMessages(app *core.App) {
	s := &messages{app}
	app.Messages = s
	h := app.Handle
	h("GET /api/v1/channels/{id}/messages", s.list)
	h("POST /api/v1/channels/{id}/messages", s.post, core.Rate(120))
	h("GET /api/v1/channels/{id}/pins", s.pins)
	h("GET /api/v1/messages/{id}", s.get)
	h("PATCH /api/v1/messages/{id}", s.patch, core.Rate(60))
	h("DELETE /api/v1/messages/{id}", s.del)
	h("GET /api/v1/messages/{id}/revisions", s.revisions)
	h("PUT /api/v1/messages/{id}/reactions/{emoji}", s.react, core.Rate(240))
	h("DELETE /api/v1/messages/{id}/reactions/{emoji}", s.react, core.Rate(240))
	h("PUT /api/v1/messages/{id}/pin", s.pin)
	h("DELETE /api/v1/messages/{id}/pin", s.pin)
	h("POST /api/v1/messages/{id}/ack", s.ack)
	h("POST /api/v1/messages/{id}/read", s.readMessage)
	h("POST /api/v1/messages/{id}/reveal", s.reveal)
	h("POST /api/v1/messages/{id}/forward", s.forward, core.Rate(60))
	h("PUT /api/v1/messages/{id}/saved", s.save)
	h("DELETE /api/v1/messages/{id}/saved", s.unsave)
	h("GET /api/v1/saved", s.saved)
	h("PUT /api/v1/messages/{id}/mark", s.mark, core.Rate(60))
	h("DELETE /api/v1/messages/{id}/mark", s.unmark, core.Rate(60))
	h("GET /api/v1/channels/{id}/marks", s.marks)
	h("POST /api/v1/messages/move", s.move, core.Rate(30))
	registerThreads(s)
	registerSearch(s)
	registerCatchUp(s)
	registerChanges(s)
	registerDrafts(s)
	registerScheduled(s)
	app.Job("burn-on-read", time.Minute, s.burnExpired)
	app.OnSocket("typing", s.typing())
}

func querySeq(c *core.Ctx, k string) int64 {
	n, err := strconv.ParseInt(c.Query(k), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// visible is what a channel timeline shows: top-level messages and broadcast replies; a deleted one only while it has replies.
const visible = `(m.root_id IS NULL OR m.props ? 'broadcast') AND (m.deleted_at IS NULL OR m.reply_count>0)`

func (s *messages) list(c *core.Ctx) error {
	ch, err := c.ParamID("id")
	if err != nil {
		return err
	}
	ctx := c.Context()
	if _, err := s.app.CanRead(ctx, c.User, ch); err != nil {
		return err
	}
	limit := max(1, c.QueryInt("limit", 50, 200))
	before, after, around := querySeq(c, "before"), querySeq(c, "after"), querySeq(c, "around")
	// The channel and the place in it are compared and ordered as a pair. Ordered by seq alone, PostgreSQL may walk through
	// the messages of every channel to find the few of a quiet one.
	side := func(cond string) string {
		if cond[0] == '<' {
			return `(m.channel_id,m.seq)` + cond + `($1,$2) AND (m.channel_id,m.seq)>=($1,0)`
		}
		return `(m.channel_id,m.seq)` + cond + `($1,$2) AND (m.channel_id,m.seq)<=($1,9223372036854775807)`
	}
	fetch := func(cond, order string, seq int64, n int) ([]*core.Message, bool, error) {
		ms, err := queryMsgs(ctx, s.app.DB, `SELECT `+msgCols+` FROM messages m WHERE `+side(cond)+` AND `+visible+` ORDER BY m.channel_id `+order+`, m.seq `+order+` LIMIT $3`, ch, seq, n+1)
		more := len(ms) > n
		if more {
			ms = ms[:n]
		}
		if order == "DESC" {
			slices.Reverse(ms)
		}
		return ms, more, err
	}
	exists := func(cond string, seq int64) (ok bool, err error) {
		err = s.app.DB.QueryRow(ctx, `SELECT (SELECT true FROM messages m WHERE `+side(cond)+` AND `+visible+` ORDER BY m.channel_id, m.seq LIMIT 1) IS NOT NULL`, ch, seq).Scan(&ok)
		return
	}
	var ms []*core.Message
	var older, newer bool
	switch {
	case around > 0:
		var a, b []*core.Message
		if a, older, err = fetch("<=", "DESC", around, limit/2+1); err != nil {
			return err
		}
		if b, newer, err = fetch(">", "ASC", around, max(1, limit/2)); err != nil {
			return err
		}
		ms = append(a, b...)
	case after > 0:
		if ms, newer, err = fetch(">", "ASC", after, limit); err != nil {
			return err
		}
		if older, err = exists("<=", after); err != nil {
			return err
		}
	case before > 0:
		if ms, older, err = fetch("<", "DESC", before, limit); err != nil {
			return err
		}
		if newer, err = exists(">=", before); err != nil {
			return err
		}
	default:
		if ms, older, err = fetch("<", "DESC", math.MaxInt64, limit); err != nil {
			return err
		}
	}
	// What is new in the threads of these messages, and answers that are not among them, come in the trip that fills them.
	p := channelPage{messagePage: messagePage{HasOlder: older, HasNewer: newer}, NewReplies: map[core.ID]newReplies{}, Answers: map[core.ID]answerLine{}}
	if err := hydrateWith(ctx, s.app.DB, c.User.ID, ms, func(b *pgx.Batch) { p.about(b, c.User.ID, ch, ms) }); err != nil {
		return err
	}
	var by []core.ID
	for _, a := range p.Answers {
		by = append(by, a.UserID)
	}
	if p.Users, err = people(ctx, s.app, ms, by...); err != nil {
		return err
	}
	p.Messages = values(ms)
	return c.OK(p)
}

func (s *messages) post(c *core.Ctx) error {
	ch, err := c.ParamID("id")
	if err != nil {
		return err
	}
	var in struct {
		Body         string         `json:"body"`
		RootID       core.ID        `json:"rootId"`
		FileIDs      []core.ID      `json:"fileIds"`
		Priority     string         `json:"priority"`
		AckRequested bool           `json:"ackRequested"`
		Persistent   bool           `json:"persistent"`
		BurnSeconds  *int           `json:"burnSeconds"`
		ClientID     string         `json:"clientId"`
		Broadcast    bool           `json:"broadcast"`
		Props        map[string]any `json:"props"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	// Access is checked before the idempotency lookup, so a client id never answers for a channel the caller cannot use.
	x, err := s.app.CanPost(c.Context(), c.User, ch)
	if err != nil {
		return err
	}
	m, err := s.postTo(c.Context(), c.User, &x.Channel, core.PostInput{ChannelID: ch, RootID: in.RootID, Body: in.Body, FileIDs: in.FileIDs, Priority: in.Priority,
		AckRequested: in.AckRequested, Persistent: in.Persistent, BurnSeconds: in.BurnSeconds, ClientID: in.ClientID, Broadcast: in.Broadcast, Props: callerProps(c.User, in.Props)})
	if err != nil {
		return err
	}
	return c.OK(m)
}

func (s *messages) get(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	m, err := s.Get(c.Context(), c.User, id)
	if err != nil {
		return err
	}
	return c.OK(m)
}

func (s *messages) patch(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	var in struct {
		Body string `json:"body"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	m, err := s.edit(c.Context(), c.User, id, in.Body)
	if err != nil {
		return err
	}
	return c.OK(m)
}

func (s *messages) del(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	if err := s.remove(c.Context(), c, id); err != nil {
		return err
	}
	return c.NoContent()
}

type revision struct {
	ID        core.ID         `json:"id"`
	Body      string          `json:"body"`
	Props     json.RawMessage `json:"props"`
	Action    string          `json:"action"`
	ActorID   core.ID         `json:"actorId"`
	CreatedAt time.Time       `json:"createdAt"`
}

func (s *messages) revisions(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	m, x, err := s.load(c.Context(), c.User, id)
	if err != nil {
		return err
	}
	// A burn-on-read body is for its readers and their timers only, so admins do not get its history.
	if m.UserID != c.User.ID && (!x.CanManage || m.BurnSeconds != nil) {
		return core.Forbidden("Only the author or a channel admin can see earlier versions.")
	}
	rows, err := s.app.DB.Query(c.Context(), `SELECT id,body,props,action,actor_id,created_at FROM message_revisions WHERE message_id=$1 ORDER BY created_at,id`, id)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[revision])
	if err != nil {
		return err
	}
	if m.UserID != c.User.ID {
		s.app.Audit(c, "message.revisions.read", "message", id.String(), map[string]any{"channelId": m.ChannelID}, "")
	}
	return c.OK(map[string]any{"items": items, "nextCursor": ""})
}

// act loads a message for a change by a channel member: it must exist, be readable, undeleted and in a live channel.
func (s *messages) act(c *core.Ctx) (*core.Message, *core.ChannelAccess, error) {
	id, err := c.ParamID("id")
	if err != nil {
		return nil, nil, err
	}
	m, x, err := s.load(c.Context(), c.User, id)
	switch {
	case err != nil:
		return nil, nil, err
	case !x.Member:
		return nil, nil, core.Forbidden("Join the channel first.")
	case x.Channel.ArchivedAt != nil:
		return nil, nil, core.Forbidden("This channel is archived. Unarchive it to change its messages.")
	case m.DeletedAt != nil:
		return nil, nil, core.Conflict("That message was deleted.")
	}
	return m, x, nil
}

// publish runs a change and its events under the publication lock.
func (s *messages) publish(ctx context.Context, fn func(tx *core.Tx) error) error {
	return s.app.Tx(ctx, func(tx *core.Tx) error {
		if err := tx.LockOrder(ctx); err != nil {
			return err
		}
		return fn(tx)
	})
}

var emojiRe = regexp.MustCompile(`^[a-z0-9_+-]{1,64}$`)

func (s *messages) react(c *core.Ctx) error {
	m, _, err := s.act(c)
	if err != nil {
		return err
	}
	emoji, ctx := c.Param("emoji"), c.Context()
	if !emojiRe.MatchString(emoji) {
		return core.Invalid("emoji", "That is not an emoji name.")
	}
	err = s.publish(ctx, func(tx *core.Tx) error {
		// The message may have been moved or deleted since it was looked up; then there is nothing here to react to.
		const here = ` FROM messages m WHERE m.id=$1 AND m.channel_id=$4 AND m.deleted_at IS NULL`
		sql := `DELETE FROM reactions WHERE message_id=$1 AND user_id=$2 AND emoji=$3 AND EXISTS(SELECT 1` + here + `)`
		if c.R.Method == "PUT" {
			var n int
			var has bool
			if err := tx.QueryRow(ctx, `SELECT count(DISTINCT emoji), COALESCE(bool_or(emoji=$2),false) FROM reactions WHERE message_id=$1`, m.ID, emoji).Scan(&n, &has); err != nil {
				return err
			}
			if !has && n >= 50 {
				return core.Conflict("This message already has 50 different reactions.")
			}
			sql = `INSERT INTO reactions(message_id,user_id,emoji) SELECT m.id,$2,$3` + here + ` ON CONFLICT DO NOTHING`
		}
		tag, err := tx.Exec(ctx, sql, m.ID, c.User.ID, emoji, m.ChannelID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		cur := *m
		if err := hydrate(ctx, tx, core.ID{}, []*core.Message{&cur}); err != nil {
			return err
		}
		return tx.Emit(ctx, core.ToChannel(m.ChannelID), "reaction.changed", map[string]any{"messageId": m.ID, "channelId": m.ChannelID, "reactions": cur.Reactions})
	})
	if err != nil {
		return err
	}
	return c.NoContent()
}

func (s *messages) pin(c *core.Ctx) error {
	m, _, err := s.act(c)
	if err != nil {
		return err
	}
	ctx := c.Context()
	if _, err := s.app.CanPost(ctx, c.User, m.ChannelID); err != nil {
		return err
	}
	sql := `UPDATE messages SET pinned_at=NULL,pinned_by=NULL WHERE id=$1 AND pinned_at IS NOT NULL AND $2::uuid IS NOT NULL`
	if c.R.Method == "PUT" {
		sql = `UPDATE messages SET pinned_at=now(),pinned_by=$2 WHERE id=$1 AND pinned_at IS NULL`
	}
	err = s.publish(ctx, func(tx *core.Tx) error {
		tag, err := tx.Exec(ctx, sql, m.ID, c.User.ID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return emitUpdated(ctx, tx, m.ID)
	})
	if err != nil {
		return err
	}
	return c.NoContent()
}

func (s *messages) pins(c *core.Ctx) error {
	ch, err := c.ParamID("id")
	if err != nil {
		return err
	}
	ctx := c.Context()
	if _, err := s.app.CanRead(ctx, c.User, ch); err != nil {
		return err
	}
	ms, err := queryMsgs(ctx, s.app.DB, `SELECT `+msgCols+` FROM messages m WHERE m.channel_id=$1 AND m.pinned_at IS NOT NULL AND m.deleted_at IS NULL ORDER BY m.pinned_at DESC LIMIT 200`, ch)
	if err != nil {
		return err
	}
	if err := hydrate(ctx, s.app.DB, c.User.ID, ms); err != nil {
		return err
	}
	return c.OK(map[string]any{"items": values(ms), "nextCursor": ""})
}

func (s *messages) ack(c *core.Ctx) error {
	m, _, err := s.act(c)
	if err != nil {
		return err
	}
	ctx := c.Context()
	if !m.AckRequested {
		return core.BadRequest("That message does not ask for an acknowledgement.")
	}
	if m.UserID == c.User.ID {
		return core.BadRequest("You cannot acknowledge your own message.")
	}
	err = s.publish(ctx, func(tx *core.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO acknowledgements(message_id,user_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, m.ID, c.User.ID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE notification_queue SET done_at=now(),outcome='acknowledged' WHERE message_id=$1 AND user_id=$2 AND kind='persistent' AND done_at IS NULL`, m.ID, c.User.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE mentions SET done_at=COALESCE(done_at,now()) WHERE message_id=$1 AND user_id=$2`, m.ID, c.User.ID); err != nil {
			return err
		}
		cur := *m
		if err := hydrate(ctx, tx, core.ID{}, []*core.Message{&cur}); err != nil {
			return err
		}
		if err := tx.Emit(ctx, core.ToChannel(m.ChannelID), "message.acked", map[string]any{"messageId": m.ID, "channelId": m.ChannelID, "acks": cur.Acks}); err != nil {
			return err
		}
		return tx.Emit(ctx, core.ToUser(c.User.ID), "catchup.changed", nil)
	})
	if err != nil {
		return err
	}
	return c.NoContent()
}

// reveal starts this reader's burn timer and returns the body.
func (s *messages) reveal(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	ctx := c.Context()
	m, x, err := s.load(ctx, c.User, id)
	if err != nil {
		return err
	}
	if m.BurnSeconds == nil {
		return core.BadRequest("That message does not disappear after reading.")
	}
	gone := &core.Error{Status: 410, Code: "burned", Msg: "This message has burned and can no longer be read."}
	if m.DeletedAt != nil || (m.ExpiresAt != nil && !m.ExpiresAt.After(time.Now())) {
		return gone
	}
	if m.UserID != c.User.ID {
		if !x.Member {
			return core.Forbidden("Join the channel to read this message.")
		}
		if _, err := s.app.DB.Exec(ctx, `INSERT INTO burn_reveals(message_id,user_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, id, c.User.ID); err != nil {
			return err
		}
	}
	if err := hydrate(ctx, s.app.DB, c.User.ID, []*core.Message{m}); err != nil {
		return err
	}
	if m.Burned {
		return gone
	}
	return c.OK(m)
}

// forward quotes a message into another channel. The reader of the source chooses; the rules below stop a marked or
// restricted channel's content from moving somewhere less protected.
func (s *messages) forward(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	var in struct {
		ChannelID core.ID `json:"channelId"`
		Comment   string  `json:"comment"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	ctx := c.Context()
	m, src, err := s.load(ctx, c.User, id)
	if err != nil {
		return err
	}
	dst, err := s.app.CanPost(ctx, c.User, in.ChannelID)
	if err != nil {
		return err
	}
	switch {
	case m.DeletedAt != nil:
		return core.Conflict("That message was deleted.")
	case m.BurnSeconds != nil:
		return core.Forbidden("Messages that disappear after reading cannot be forwarded.")
	case m.Kind == "system":
		return core.BadRequest("System messages cannot be forwarded.")
	}
	if !mayLeave(&src.Channel, &dst.Channel) {
		s.app.Audit(c, "message.forward", "message", id.String(), map[string]any{"from": src.Channel.ID, "to": dst.Channel.ID}, "denied")
		return core.Forbidden("This channel is marked or access restricted, so its messages cannot be forwarded to a channel with a different marking or rule.")
	}
	if err := hydrate(ctx, s.app.DB, c.User.ID, []*core.Message{m}); err != nil {
		return err
	}
	author, err := s.app.UserByID(ctx, m.UserID)
	if err != nil {
		return err
	}
	from := "a direct message"
	if !src.Channel.Direct() {
		from = "~" + src.Channel.Slug
	}
	text := m.Body
	var names []string
	for _, f := range m.Files {
		names = append(names, f.Name)
	}
	if len(names) > 0 {
		text = strings.TrimSpace(text + "\n\nFiles in the original: " + strings.Join(names, ", "))
	}
	var original []map[string]any
	var p struct {
		Attachments []map[string]any `json:"attachments"`
	}
	if json.Unmarshal(m.Props, &p) == nil {
		original = p.Attachments
	}
	att := append([]map[string]any{{"author_name": author.Name(), "text": text, "footer": "Forwarded from " + from, "title_link": fmt.Sprintf("/m/%s", id), "fallback": snippet(text, 120)}}, original...)
	out, err := s.Post(ctx, c.User, core.PostInput{ChannelID: dst.Channel.ID, Body: in.Comment,
		Props: map[string]any{"attachments": att, "forwarded": map[string]any{"messageId": id, "channelId": src.Channel.ID}}})
	if err != nil {
		return err
	}
	if src.Channel.Kind != "public" {
		s.app.Audit(c, "message.forward", "message", id.String(), map[string]any{"from": src.Channel.ID, "to": dst.Channel.ID}, "")
	}
	return c.OK(out)
}

// ───────── saved messages and reminders

func (s *messages) save(c *core.Ctx) error {
	var in struct {
		RemindAt  *time.Time `json:"remindAt"`
		IfNoReply bool       `json:"ifNoReply"`
	}
	if c.R.ContentLength != 0 {
		if err := c.Bind(&in); err != nil {
			return err
		}
	}
	// Ordinary reminders allow a minute of clock skew.
	earliest := time.Now().Add(-time.Minute)
	if in.IfNoReply {
		earliest = time.Now()
	}
	if (in.IfNoReply && in.RemindAt == nil) || (in.RemindAt != nil && !in.RemindAt.After(earliest)) {
		return core.Invalid("remindAt", "Choose a reminder time in the future.")
	}
	return s.setSaved(c, true, in.RemindAt, in.IfNoReply)
}
func (s *messages) unsave(c *core.Ctx) error { return s.setSaved(c, false, nil, false) }

func (s *messages) setSaved(c *core.Ctx, saved bool, remind *time.Time, ifNoReply bool) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	ctx := c.Context()
	if saved {
		if _, _, err := s.load(ctx, c.User, id); err != nil {
			return err
		}
	}
	err = s.publish(ctx, func(tx *core.Tx) error {
		if saved {
			_, err = tx.Exec(ctx, `INSERT INTO saved_messages(user_id,message_id,remind_at,reply_target)
				SELECT $1,m.id,$3,CASE WHEN $4 THEN COALESCE(m.root_id,CASE WHEN c.kind='dm' THEN m.channel_id ELSE m.id END) END
				FROM messages m JOIN channels c ON c.id=m.channel_id WHERE m.id=$2
				ON CONFLICT (user_id,message_id) DO UPDATE SET remind_at=$3,reminded_at=NULL,reply_target=excluded.reply_target`, c.User.ID, id, remind, ifNoReply)
		} else {
			_, err = tx.Exec(ctx, `DELETE FROM saved_messages WHERE user_id=$1 AND message_id=$2`, c.User.ID, id)
		}
		if err != nil {
			return err
		}
		if err := tx.Emit(ctx, core.ToUser(c.User.ID), "saved.changed", map[string]any{"messageId": id, "saved": saved}); err != nil {
			return err
		}
		return tx.Emit(ctx, core.ToUser(c.User.ID), "catchup.changed", nil)
	})
	if err != nil {
		return err
	}
	return c.NoContent()
}

type savedItem struct {
	Message   core.Message `json:"message"`
	Channel   chanRef      `json:"channel"`
	RemindAt  *time.Time   `json:"remindAt"`
	IfNoReply bool         `json:"ifNoReply,omitempty"`
}

func (s *messages) saved(c *core.Ctx) error {
	ctx := c.Context()
	chans, ids, err := readable(ctx, s.app.DB, c.User)
	if err != nil {
		return err
	}
	before := time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	if t, err := time.Parse(time.RFC3339Nano, c.Query("cursor")); err == nil {
		before = t
	}
	limit := max(1, c.QueryInt("limit", 50, 200))
	followUps := c.Query("followUps") == "true"
	rows, err := s.app.DB.Query(ctx, `SELECT `+msgCols+`,s.remind_at,s.created_at,s.reply_target IS NOT NULL FROM saved_messages s`+oneBy("s.message_id")+`
		WHERE s.user_id=$1 AND s.created_at<$2 AND m.channel_id=ANY($3) AND m.deleted_at IS NULL
		AND (NOT $5 OR (s.reply_target IS NOT NULL AND s.remind_at>now())) ORDER BY s.created_at DESC LIMIT $4`, c.User.ID, before, ids, limit+1, followUps)
	if err != nil {
		return err
	}
	var ms []*core.Message
	var reminds []*time.Time
	var conditional []bool
	var made []time.Time
	for rows.Next() {
		m := &core.Message{}
		var r *time.Time
		var at time.Time
		var follow bool
		if err := rows.Scan(append(msgDest(m), &r, &at, &follow)...); err != nil {
			rows.Close()
			return err
		}
		ms, reminds, made = append(ms, m), append(reminds, r), append(made, at)
		conditional = append(conditional, follow)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	next := ""
	if len(ms) > limit {
		ms, next = ms[:limit], made[limit-1].UTC().Format(time.RFC3339Nano)
	}
	if err := hydrate(ctx, s.app.DB, c.User.ID, ms); err != nil {
		return err
	}
	rf, err := refs(ctx, s.app.DB, c.User.ID, chans, ms)
	if err != nil {
		return err
	}
	items := []savedItem{}
	for i, m := range ms {
		items = append(items, savedItem{*m, rf[m.ChannelID], reminds[i], conditional[i]})
	}
	return c.OK(map[string]any{"items": items, "nextCursor": next})
}

// ───────── burn-on-read expiry

// burnExpired clears the text and files of burn-on-read messages past their lifetime. Under a legal hold the content is
// first copied to the revision log and the files are kept.
func (s *messages) burnExpired(ctx context.Context) error {
	return s.publish(ctx, func(tx *core.Tx) error {
		ids, err := collectIDs(ctx, tx, `SELECT id FROM messages WHERE burn_seconds IS NOT NULL AND NOT props ? 'cleared' AND expires_at<=now() ORDER BY expires_at LIMIT 200 FOR UPDATE SKIP LOCKED`)
		if err != nil || len(ids) == 0 {
			return err
		}
		const held = `msg_held(m.channel_id,m.user_id,m.created_at)`
		if _, err := tx.Exec(ctx, `INSERT INTO message_revisions(id,message_id,body,props,action)
			SELECT gen_random_uuid(),m.id,m.body,m.props,'delete' FROM messages m WHERE m.id=ANY($1) AND m.deleted_at IS NULL AND `+held, ids); err != nil {
			return err
		}
		// The files job removes the bytes of retired rows.
		if _, err := tx.Exec(ctx, `UPDATE files f SET deleted_at=now() FROM messages m WHERE f.message_id=m.id AND m.id=ANY($1) AND f.deleted_at IS NULL AND NOT `+held, ids); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE messages SET body='',props='{"cleared":true}' WHERE id=ANY($1)`, ids); err != nil {
			return err
		}
		for _, id := range ids {
			if err := emitUpdated(ctx, tx, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// ───────── typing

// typing relays "is typing" to the channel. It is throttled per person and channel on this pod, which holds the socket.
func (s *messages) typing() core.SocketHandler {
	var mu sync.Mutex
	last := map[[2]core.ID]time.Time{}
	return func(ctx context.Context, u *core.User, _ string, data []byte) {
		var in struct {
			ChannelID core.ID `json:"channelId"`
			RootID    core.ID `json:"rootId"`
		}
		if json.Unmarshal(data, &in) != nil || in.ChannelID.IsZero() {
			return
		}
		now, k := time.Now(), [2]core.ID{u.ID, in.ChannelID}
		mu.Lock()
		if now.Sub(last[k]) < 2*time.Second {
			mu.Unlock()
			return
		}
		if len(last) > 4096 {
			for k, t := range last {
				if now.Sub(t) > 2*time.Second {
					delete(last, k)
				}
			}
		}
		last[k] = now
		mu.Unlock()
		if _, err := s.app.CanPost(ctx, u, in.ChannelID); err != nil {
			return
		}
		to := core.ToChannel(in.ChannelID)
		to.Except = u.ID
		if err := ws.Ephemeral(ctx, s.app, to, "typing", map[string]any{"channelId": in.ChannelID, "rootId": in.RootID, "userId": u.ID}); err != nil {
			s.app.Log.Debug("typing not sent", "err", err)
		}
	}
}
