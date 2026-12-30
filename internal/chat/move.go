// Moving messages: putting a conversation where it belongs, or giving a topic its own.
//
// A message keeps its id, text, author, time and links. What changes is its channel, the conversation it hangs from, or
// both. message_moves records where it was, so legal holds, exports and the audit log follow it.
package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"idaten/internal/core"
)

const (
	maxMovePicked = 200
	maxMoveRows   = 2000 // picked messages plus the replies that come along
)

type moveInput struct {
	MessageIDs []core.ID `json:"messageIds"`
	ChannelID  core.ID   `json:"channelId"` // where to; empty means the same channel
	RootID     core.ID   `json:"rootId"`    // the conversation to join; empty means a new one
	Together   bool      `json:"together"`  // several top-level messages become one conversation instead of staying separate
	Note       bool      `json:"note"`      // leave a line where they were
}

type moveResult struct {
	Moved     int     `json:"moved"`
	ChannelID core.ID `json:"channelId"`
	MessageID core.ID `json:"messageId"` // the first moved message, for a link
	RootID    core.ID `json:"rootId"`    // the conversation they are in now, when they share one
}

func hasProp(m *core.Message, keys ...string) bool {
	var p map[string]json.RawMessage
	return json.Unmarshal(m.Props, &p) == nil && slices.ContainsFunc(keys, func(k string) bool { return p[k] != nil })
}

// mayLeave refuses to take content out of a marked or access-restricted channel into one that is protected differently.
func mayLeave(src, dst *core.Channel) bool {
	return src.ID == dst.ID || src.Policy == nil && (src.Classification == "" || src.Classification == dst.Classification)
}

func (s *messages) move(c *core.Ctx) error {
	ctx, app, u := c.Context(), s.app, c.User
	var in moveInput
	if err := c.Bind(&in); err != nil {
		return err
	}
	ids, err := userIDs(in.MessageIDs)
	if err != nil {
		return err
	}
	if len(ids) == 0 || len(ids) > maxMovePicked {
		return core.Invalid("messageIds", fmt.Sprintf("Choose between 1 and %d messages.", maxMovePicked))
	}
	picked, err := queryMsgs(ctx, app.DB, `SELECT `+msgCols+` FROM messages m WHERE m.id=ANY($1) ORDER BY m.seq`, ids)
	if err != nil {
		return err
	}
	if len(picked) == 0 {
		return core.NotFound("That message")
	}
	from := picked[0].ChannelID
	src, err := app.CanRead(ctx, u, from)
	if err != nil {
		return core.NotFound("That message")
	}
	if len(picked) != len(ids) || slices.ContainsFunc(picked, func(m *core.Message) bool { return m.ChannelID != from }) {
		return core.BadRequest("Some of those messages are gone, or are not in the same channel. Choose them again.")
	}
	// A reply chosen together with the message it hangs from comes along anyway.
	picked = slices.DeleteFunc(picked, func(m *core.Message) bool { return slices.Contains(ids, m.RootID) })
	ids = ids[:0]
	for _, m := range picked {
		ids = append(ids, m.ID)
	}
	if in.ChannelID.IsZero() {
		in.ChannelID = from
	}
	switch {
	case !src.Member:
		return core.Forbidden("Join the channel before moving its messages.")
	case src.Channel.ArchivedAt != nil:
		return core.Forbidden("This channel is archived. Unarchive it to change its messages.")
	}
	dst, err := app.CanPost(ctx, u, in.ChannelID)
	if err != nil {
		return err
	}
	same := dst.Channel.ID == from

	var tops, replies int
	mine, started := true, true
	for _, m := range picked {
		switch {
		case m.DeletedAt != nil:
			return core.Conflict("One of those messages was deleted. Choose them again.")
		case m.BurnSeconds != nil:
			return core.BadRequest("Burn-on-read messages stay where they are.")
		case m.Kind != "user" && m.Kind != "bot" && m.Kind != "jira" || hasProp(m, "runId", "upgradeId", "callId", "alert"):
			return core.BadRequest("Messages that belong to an alert, a run, an upgrade or a call stay where they are, because Idaten keeps updating them there.")
		case m.ID == in.RootID:
			return core.BadRequest("A message cannot be moved into itself.")
		}
		if m.RootID.IsZero() {
			tops++
		} else {
			replies++
			started = false
		}
		mine = mine && m.UserID == u.ID
		started = started && m.UserID == u.ID
	}
	// The replies come along with the message that started a conversation, so moving one can move other people's words.
	alone := true
	if tops > 0 {
		if err := app.DB.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM messages WHERE root_id=ANY($1) AND user_id<>$2 AND deleted_at IS NULL AND kind<>'system')`, ids, u.ID).Scan(&alone); err != nil {
			return err
		}
	}
	sameAudience := same || src.Channel.Kind == "public" && dst.Channel.Kind == "public" && src.Channel.TeamID == dst.Channel.TeamID && len(dst.Channel.SharedWith) == 0
	if !src.CanManage && !(mine && alone) && !(started && sameAudience) {
		return core.Forbidden("You can move what you wrote, and conversations you started between public channels of one team. For the rest, ask a channel admin.")
	}
	if !mayLeave(&src.Channel, &dst.Channel) {
		app.Audit(c, "message.move", "channel", from.String(), map[string]any{"to": dst.Channel.ID, "messageIds": ids}, "denied")
		return core.Forbidden("This channel is marked or access restricted, so its messages cannot move to a channel with a different marking or rule.")
	}
	joins := func(q msgQuerier) error { // the conversation to join is one, and is there
		if in.RootID.IsZero() {
			return nil
		}
		var ok bool
		if err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE id=$1 AND channel_id=$2 AND root_id IS NULL AND deleted_at IS NULL AND kind<>'system' AND burn_seconds IS NULL)`, in.RootID, dst.Channel.ID).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return core.Invalid("rootId", "The conversation you chose is not in that channel any more.")
		}
		return nil
	}
	if err := joins(app.DB); err != nil {
		return err
	}
	regroup := !in.RootID.IsZero() || replies > 0 || in.Together && tops > 1
	if same && !regroup {
		return core.BadRequest("Those messages are already there. Choose another channel or conversation.")
	}

	out := moveResult{ChannelID: dst.Channel.ID}
	oldRoots := map[core.ID]bool{} // conversations that lose replies
	err = s.publish(ctx, func(tx *core.Tx) error {
		// Everything is read again under the publication lock: no reply can arrive between here and the change.
		if err := joins(tx); err != nil {
			return err
		}
		rows, err := queryMsgs(ctx, tx, `SELECT `+msgCols+` FROM messages m WHERE m.id=ANY($1) OR m.root_id=ANY($1) ORDER BY m.seq LIMIT $2 FOR UPDATE`, ids, maxMoveRows+1)
		if err != nil {
			return err
		}
		if len(rows) > maxMoveRows {
			return core.BadRequest("That is more than %d messages with their replies. Move a smaller part.", maxMoveRows)
		}
		seen := 0
		head := in.RootID
		for _, m := range rows {
			if !slices.Contains(ids, m.ID) {
				continue
			}
			seen++
			// Whether it is a reply decided above what kind of move this is.
			was := slices.IndexFunc(picked, func(p *core.Message) bool { return p.ID == m.ID })
			if m.ChannelID != from || m.DeletedAt != nil || picked[was].RootID != m.RootID {
				return core.Conflict("One of those messages was moved or deleted meanwhile. Choose them again.")
			}
			if !m.RootID.IsZero() {
				if m.RootID == in.RootID {
					return core.BadRequest("Those messages are already in that conversation.")
				}
				oldRoots[m.RootID] = true
			}
			if regroup && head.IsZero() {
				head = m.ID // the earliest one starts the new conversation
			}
			if out.MessageID.IsZero() {
				out.MessageID = m.ID
			}
		}
		if seen != len(ids) {
			return core.Conflict("One of those messages was moved or deleted meanwhile. Choose them again.")
		}
		all := make([]core.ID, len(rows))
		var kept, ended []core.ID // conversations that stay whole, and those that became part of another
		for i, m := range rows {
			all[i] = m.ID
			if m.RootID.IsZero() {
				if !regroup || m.ID == head {
					kept = append(kept, m.ID)
				} else {
					ended = append(ended, m.ID)
				}
			}
		}
		out.Moved = len(rows)
		if regroup {
			out.RootID = head
		} else if tops == 1 {
			out.RootID = ids[0]
		}
		origin := map[string]any{"by": u.ID, "at": time.Now().UTC().Truncate(time.Second)}
		if same && len(oldRoots) == 1 {
			for id := range oldRoots {
				origin["rootId"] = id
			}
		} else if !same && src.Channel.Kind == "public" { // the name of a private channel is not for everyone at the other end
			origin["channelId"] = from
		}
		if _, err := tx.Exec(ctx, `INSERT INTO message_moves(message_id,from_channel,to_channel,from_root,mover_id) SELECT m.id,m.channel_id,$2,m.root_id,$3 FROM messages m WHERE m.id=ANY($1) ORDER BY m.seq`, all, dst.Channel.ID, u.ID); err != nil {
			return err
		}
		// A pin belongs to its channel. "Also shown in the channel" means nothing for a reply that starts a conversation.
		if _, err := tx.Exec(ctx, `UPDATE messages SET channel_id=$2,
			root_id=CASE WHEN $3 THEN NULLIF($4::uuid,id) ELSE root_id END,
			props=CASE WHEN $3 THEN props-'broadcast' ELSE props END || CASE WHEN id=$4 OR root_id IS NULL AND NOT $3 THEN jsonb_build_object('moved',$5::jsonb) ELSE '{}' END,
			reply_count=CASE WHEN $3 THEN 0 ELSE reply_count END, last_reply_at=CASE WHEN $3 THEN NULL ELSE last_reply_at END, last_reply_seq=CASE WHEN $3 THEN NULL ELSE last_reply_seq END,
			pinned_at=CASE WHEN channel_id=$2 THEN pinned_at END, pinned_by=CASE WHEN channel_id=$2 THEN pinned_by END WHERE id=ANY($1)`, all, dst.Channel.ID, regroup, head, origin); err != nil {
			return err
		}
		// A pending follow-up stays with its message even after a split or merge.
		if _, err := tx.Exec(ctx, `UPDATE saved_messages s SET reply_target=COALESCE(m.root_id,CASE WHEN $2 THEN m.channel_id ELSE m.id END)
			FROM messages m WHERE s.message_id=m.id AND m.id=ANY($1) AND s.reply_target IS NOT NULL`, all, dst.Channel.Kind == "dm"); err != nil {
			return err
		}
		if !same {
			for _, sql := range []string{
				`UPDATE files SET channel_id=$2 WHERE message_id=ANY($1)`,
				`UPDATE jira_links SET channel_id=$2 WHERE message_id=ANY($1)`,
				`UPDATE channels c SET last_seq=GREATEST(c.last_seq,x.seq), last_message_at=GREATEST(c.last_message_at,x.at) FROM (SELECT max(seq) seq, max(created_at) at FROM messages WHERE id=ANY($1)) x WHERE c.id=$2`,
				// Someone who is not at the other end no longer follows, and is not told about what is waiting to be sent.
				`UPDATE notification_queue q SET done_at=now(),outcome='Not sent: the message was moved' WHERE q.message_id=ANY($1) AND q.done_at IS NULL AND NOT EXISTS(SELECT 1 FROM channel_members m WHERE m.channel_id=$2 AND m.user_id=q.user_id)`,
				`DELETE FROM threads_followed f WHERE f.root_id=ANY($1) AND NOT EXISTS(SELECT 1 FROM channel_members m WHERE m.channel_id=$2 AND m.user_id=f.user_id)`,
				// Replies being written go to the new place, for people who are there too.
				`UPDATE drafts d SET channel_id=$2 WHERE d.root_id=ANY($1) AND EXISTS(SELECT 1 FROM channel_members m WHERE m.channel_id=$2 AND m.user_id=d.user_id)`,
				`UPDATE scheduled_messages d SET channel_id=$2 WHERE d.root_id=ANY($1) AND d.sent_at IS NULL AND EXISTS(SELECT 1 FROM channel_members m WHERE m.channel_id=$2 AND m.user_id=d.user_id)`,
			} {
				if _, err := tx.Exec(ctx, sql, all, dst.Channel.ID); err != nil {
					return err
				}
			}
			// A window of the old channel that reconnects must not be sent what is no longer there.
			if err := blankEvents(ctx, tx, all, dst.Channel.ID); err != nil {
				return err
			}
		}
		if len(ended) > 0 {
			if _, err := tx.Exec(ctx, `DELETE FROM threads_followed WHERE root_id=ANY($1)`, ended); err != nil {
				return err
			}
		}
		roots := append([]core.ID{}, kept...)
		for id := range oldRoots {
			roots = append(roots, id)
		}
		if regroup {
			if !slices.Contains(roots, head) {
				roots = append(roots, head)
			}
			// The people whose words are here follow the conversation they are now in, up to date with what was moved.
			if _, err := tx.Exec(ctx, `INSERT INTO threads_followed AS f(root_id,user_id,last_read_seq) SELECT $1,m.user_id,max(x.seq) FROM messages m
				JOIN channel_members cm ON cm.channel_id=$3 AND cm.user_id=m.user_id, (SELECT max(seq) seq FROM messages WHERE id=ANY($2)) x
				WHERE m.id=ANY($2) AND m.deleted_at IS NULL AND m.kind<>'system' GROUP BY m.user_id ON CONFLICT (root_id,user_id) DO NOTHING`, head, all, dst.Channel.ID); err != nil {
				return err
			}
		}
		if err := recountReplies(ctx, tx, roots); err != nil {
			return err
		}
		if err := dropAnswers(ctx, tx, roots); err != nil {
			return err
		}
		if regroup { // a reply that now starts a conversation answers nothing
			if _, err := tx.Exec(ctx, `UPDATE messages SET props=props-'mark' WHERE id=ANY($1) AND props->'mark'->>'kind'='answer' AND root_id IS NULL`, all); err != nil {
				return err
			}
		}
		touched, err := collectIDs(ctx, tx, `SELECT DISTINCT user_id FROM mentions WHERE message_id=ANY($1)`, all)
		if err != nil {
			return err
		}
		if len(touched) > 0 {
			if _, err := tx.Exec(ctx, `UPDATE channel_members m SET mention_count=(SELECT count(*) FROM mentions n JOIN messages g ON g.id=n.message_id
				WHERE n.user_id=m.user_id AND n.done_at IS NULL AND n.seq>m.last_read_seq AND g.channel_id=m.channel_id AND g.deleted_at IS NULL AND (g.root_id IS NULL OR g.props ? 'broadcast')
				AND n.reason<>'thread' AND NOT (m.muted AND n.reason IN ('channel','here'))) WHERE m.channel_id=ANY($1) AND m.user_id=ANY($2)`, []core.ID{from, dst.Channel.ID}, touched); err != nil {
				return err
			}
			for _, id := range touched {
				if err := tx.Emit(ctx, core.ToUser(id), "catchup.changed", nil); err != nil {
					return err
				}
			}
		}
		// Each end learns only what it may know: the old place does not hear the id of a private channel.
		there := any(dst.Channel.ID)
		if !same && dst.Channel.Kind != "public" {
			there = nil
		}
		lost := []core.ID{}
		for id := range oldRoots {
			lost = append(lost, id)
		}
		if err := tx.Emit(ctx, core.ToChannel(from), "messages.moved", map[string]any{"channelId": from, "messageIds": all, "toChannelId": there, "rootId": out.RootID, "oldRootIds": lost}); err != nil {
			return err
		}
		if !same {
			if err := tx.Emit(ctx, core.ToChannel(dst.Channel.ID), "messages.moved", map[string]any{"channelId": nil, "messageIds": all, "toChannelId": dst.Channel.ID, "rootId": out.RootID, "oldRootIds": lost}); err != nil {
				return err
			}
		}
		for id := range oldRoots {
			if err := emitThreadUpdated(ctx, tx, from, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	app.Audit(c, "message.move", "message", out.MessageID.String(), map[string]any{"from": from, "to": dst.Channel.ID, "rootId": out.RootID, "count": out.Moved, "messageIds": ids}, "")
	if in.Note {
		s.moveNote(ctx, u, src, dst, oldRoots, out)
	}
	return c.OK(out)
}

// moveNote leaves a line where the messages were. It names the other channel only if everyone here may know it.
func (s *messages) moveNote(ctx context.Context, u *core.User, src, dst *core.ChannelAccess, oldRoots map[core.ID]bool, out moveResult) {
	what, open := "a message", dst.Channel.ID == src.Channel.ID || dst.Channel.Kind == "public"
	if out.Moved > 1 {
		what = fmt.Sprintf("%d messages", out.Moved)
	}
	where := "another channel"
	switch {
	case dst.Channel.ID == src.Channel.ID && out.RootID == out.MessageID:
		where = "their own conversation"
		if out.Moved == 1 {
			where = "its own conversation"
		}
	case dst.Channel.ID == src.Channel.ID:
		where = "another conversation in this channel"
	case open:
		where = "~" + dst.Channel.Slug
	}
	body := fmt.Sprintf("@%s moved %s to %s.", u.Username, what, where)
	data := map[string]any{"type": "moved", "count": out.Moved}
	if open {
		body += fmt.Sprintf(" [Go there](/m/%s)", out.MessageID)
	}
	places := []core.ID{}
	for id := range oldRoots {
		places = append(places, id)
	}
	if len(places) == 0 {
		places = append(places, core.ID{})
	}
	for _, root := range places {
		if _, err := s.Post(context.WithoutCancel(ctx), u, core.PostInput{ChannelID: src.Channel.ID, RootID: root, Kind: "system", Body: body, Props: map[string]any{"system": data}, Silent: true, SkipAccess: true}); err != nil {
			s.app.Log.Error("move note failed", "channel", src.Channel.ID.String(), "err", err)
		}
	}
}

// recountReplies sets the reply counters of conversations from their replies.
func recountReplies(ctx context.Context, tx *core.Tx, roots []core.ID) error {
	if len(roots) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE messages r SET reply_count=x.n, last_reply_at=x.at, last_reply_seq=x.seq FROM (
		SELECT t.id, count(m.id) n, max(m.created_at) at, max(m.seq) seq FROM unnest($1::uuid[]) t(id) LEFT JOIN messages m ON m.root_id=t.id AND m.deleted_at IS NULL AND m.kind<>'system' GROUP BY t.id) x WHERE r.id=x.id`, roots)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE threads_followed f SET mention_count=(SELECT count(*) FROM mentions n JOIN messages m ON m.id=n.message_id WHERE n.user_id=f.user_id AND n.reason<>'thread' AND m.root_id=f.root_id AND n.seq>f.last_read_seq)
		WHERE f.root_id=ANY($1) AND f.mention_count>0`, roots)
	return err
}
