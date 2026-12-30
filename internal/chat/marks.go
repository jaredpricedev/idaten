// Decisions and answers: marking the message that settled something, and finding it again.
package chat

import (
	"context"
	"time"

	"idaten/internal/core"
)

// mark is props.mark. It travels with the message, so reading a channel costs nothing extra.
//
// A decision can stop standing without being unmarked: the list then shows it as an earlier decision. An answer is a
// reply; the question it answers carries props.answered, the id of that reply, and has one answer at a time.
type mark struct {
	Kind  string     `json:"kind"` // decision | answer
	By    core.ID    `json:"by"`
	At    time.Time  `json:"at"`
	Ended *time.Time `json:"ended,omitempty"` // a decision that no longer stands, since when
}

func (s *messages) mark(c *core.Ctx) error {
	var in struct {
		Kind  string `json:"kind"`
		Ended bool   `json:"ended"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	m, _, err := s.act(c)
	if err != nil {
		return err
	}
	ctx, u := c.Context(), c.User
	if _, err := s.app.CanPost(ctx, u, m.ChannelID); err != nil {
		return err
	}
	switch {
	case in.Kind != "decision" && in.Kind != "answer":
		return core.Invalid("kind", `A mark is "decision" or "answer".`)
	case in.Kind == "answer" && m.RootID.IsZero():
		return core.BadRequest("An answer is a reply to the question. Mark one of the replies.")
	case in.Kind == "answer" && in.Ended:
		return core.Invalid("ended", "Only a decision can stop standing. To take back an answer, remove its mark.")
	case m.BurnSeconds != nil:
		return core.BadRequest("A burn-on-read message cannot be marked, because it will be gone.")
	case m.Kind == "system":
		return core.BadRequest("Mark a message somebody wrote.")
	}
	v := mark{Kind: in.Kind, By: u.ID, At: time.Now().UTC().Truncate(time.Second)}
	if in.Ended {
		v.Ended = &v.At
	}
	err = s.publish(ctx, func(tx *core.Tx) error {
		// Ending a decision keeps who made the mark and when; every other change is a new mark.
		tag, err := tx.Exec(ctx, `UPDATE messages SET props=props || jsonb_build_object('mark', CASE WHEN $3 AND props->'mark'->>'kind'='decision'
			THEN props->'mark' || jsonb_build_object('ended',$2::jsonb->'ended') ELSE $2::jsonb END) WHERE id=$1 AND deleted_at IS NULL AND channel_id=$4 AND root_id IS NOT DISTINCT FROM $5`, m.ID, v, in.Ended, m.ChannelID, m.RootID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return core.Conflict("That message was moved or deleted meanwhile. Look at it again.")
		}
		if in.Kind == "answer" {
			if _, err := tx.Exec(ctx, `UPDATE messages SET props=props || jsonb_build_object('answered',$2::uuid) WHERE id=$1`, m.RootID, m.ID); err != nil {
				return err
			}
		}
		if !m.RootID.IsZero() {
			if err := dropAnswers(ctx, tx, []core.ID{m.RootID}); err != nil {
				return err
			}
		}
		return emitUpdated(ctx, tx, m.ID)
	})
	if err != nil {
		return err
	}
	return s.get(c)
}

func (s *messages) unmark(c *core.Ctx) error {
	m, _, err := s.act(c)
	if err != nil {
		return err
	}
	ctx := c.Context()
	if _, err := s.app.CanPost(ctx, c.User, m.ChannelID); err != nil {
		return err
	}
	err = s.publish(ctx, func(tx *core.Tx) error {
		var ch, root core.ID
		err := tx.QueryRow(ctx, `UPDATE messages SET props=props-'mark' WHERE id=$1 AND props ? 'mark' RETURNING channel_id,root_id`, m.ID).Scan(&ch, &root)
		if core.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if ch != m.ChannelID || root != m.RootID {
			return errMoved
		}
		if !m.RootID.IsZero() {
			if err := dropAnswers(ctx, tx, []core.ID{m.RootID}); err != nil {
				return err
			}
		}
		return emitUpdated(ctx, tx, m.ID)
	})
	if err != nil {
		return err
	}
	return s.get(c)
}

// dropAnswers puts questions and their answers back in step after a mark, a deletion or a move: a question names an
// answer only while that reply is there and marked, and a reply is marked only while its question names it.
func dropAnswers(ctx context.Context, tx *core.Tx, roots []core.ID) error {
	ids, err := collectIDs(ctx, tx, `UPDATE messages r SET props=r.props-'answered' WHERE r.id=ANY($1) AND r.props ? 'answered'
		AND NOT EXISTS(SELECT 1 FROM messages a WHERE a.root_id=r.id AND a.id::text=r.props->>'answered' AND a.deleted_at IS NULL AND a.props->'mark'->>'kind'='answer') RETURNING r.id`, roots)
	if err != nil {
		return err
	}
	stale, err := collectIDs(ctx, tx, `UPDATE messages a SET props=a.props-'mark' FROM messages r WHERE a.root_id=ANY($1) AND r.id=a.root_id AND a.props->'mark'->>'kind'='answer'
		AND r.props->>'answered' IS DISTINCT FROM a.id::text RETURNING a.id`, roots)
	if err != nil {
		return err
	}
	named, err := collectIDs(ctx, tx, `SELECT id FROM messages WHERE id=ANY($1) AND props ? 'answered'`, roots)
	if err != nil {
		return err
	}
	for _, id := range append(append(ids, stale...), named...) {
		if err := emitUpdated(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}

type markedItem struct {
	Message core.Message  `json:"message"`
	Root    *core.Message `json:"root"` // the question, or the start of the thread a decision was made in
}

// marks lists what was decided or answered in a channel, newest first.
func (s *messages) marks(c *core.Ctx) error {
	ch, err := c.ParamID("id")
	if err != nil {
		return err
	}
	ctx := c.Context()
	if _, err := s.app.CanRead(ctx, c.User, ch); err != nil {
		return err
	}
	limit, before := max(1, c.QueryInt("limit", 30, 100)), querySeq(c, "cursor")
	ms, err := queryMsgs(ctx, s.app.DB, `SELECT `+msgCols+` FROM messages m WHERE (m.channel_id,m.seq)<($1,CASE WHEN $3::bigint>0 THEN $3::bigint ELSE 9223372036854775807 END) AND (m.channel_id,m.seq)>=($1,0) AND m.props ? 'mark' AND m.deleted_at IS NULL
		AND ($2='' OR m.props->'mark'->>'kind'=$2) ORDER BY m.channel_id DESC, m.seq DESC LIMIT $4`, ch, c.Query("kind"), before, limit+1)
	if err != nil {
		return err
	}
	next := ""
	if len(ms) > limit {
		ms = ms[:limit]
		next = itoa(ms[limit-1].Seq)
	}
	var want []core.ID
	for _, m := range ms {
		if !m.RootID.IsZero() {
			want = append(want, m.RootID)
		}
	}
	roots, err := queryMsgs(ctx, s.app.DB, `SELECT `+msgCols+` FROM messages m WHERE m.id=ANY($1)`, want)
	if err != nil {
		return err
	}
	all := append(append([]*core.Message{}, ms...), roots...)
	if err := hydrate(ctx, s.app.DB, c.User.ID, all); err != nil {
		return err
	}
	users, err := people(ctx, s.app, all)
	if err != nil {
		return err
	}
	byID := map[core.ID]*core.Message{}
	for _, r := range roots {
		byID[r.ID] = r
	}
	items := make([]markedItem, len(ms))
	for i, m := range ms {
		items[i] = markedItem{*m, byID[m.RootID]}
	}
	return c.OK(map[string]any{"items": items, "users": users, "nextCursor": next})
}
