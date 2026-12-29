// Threads: reading one, the list of those I follow, and my place in each.
package chat

import (
	"context"
	"math"

	"muster/internal/core"

	"github.com/jackc/pgx/v5"
)

type threadSummary struct {
	Root         core.Message  `json:"root"`
	LastReply    *core.Message `json:"lastReply"`
	Unread       int           `json:"unread"`
	MentionCount int           `json:"mentionCount"`
	Following    bool          `json:"following"`
	LastReadSeq  int64         `json:"lastReadSeq"`
	Channel      chanRef       `json:"channel"`
}

func registerThreads(s *messages) {
	h := s.app.Handle
	h("GET /api/v1/messages/{id}/thread", s.thread)
	h("GET /api/v1/threads", s.threads)
	h("PUT /api/v1/messages/{id}/follow", s.follow)
	h("POST /api/v1/messages/{id}/thread/read", s.threadRead)
}

// summaries builds thread summaries for u from raw root messages, in a fixed number of queries.
func (s *messages) summaries(ctx context.Context, u *core.User, chans map[core.ID]*readableChan, roots []*core.Message) ([]*threadSummary, []*core.Message, error) {
	ids := make([]core.ID, len(roots))
	for i, r := range roots {
		ids[i] = r.ID
	}
	last, err := queryMsgs(ctx, s.app.DB, `SELECT `+msgCols+` FROM unnest($1::uuid[]) r(id) CROSS JOIN LATERAL
		(SELECT * FROM messages WHERE root_id IS NOT NULL AND (root_id,seq)>=(r.id,0) AND (root_id,seq)<=(r.id,9223372036854775807) AND deleted_at IS NULL AND kind<>'system' ORDER BY root_id DESC, seq DESC LIMIT 1) m`, ids)
	if err != nil {
		return nil, nil, err
	}
	all := append(append([]*core.Message{}, roots...), last...)
	if err := hydrate(ctx, s.app.DB, u.ID, all); err != nil {
		return nil, nil, err
	}
	rf, err := refs(ctx, s.app.DB, u.ID, chans, roots)
	if err != nil {
		return nil, nil, err
	}
	out := make([]*threadSummary, len(roots))
	byID := map[core.ID]*threadSummary{}
	for i, r := range roots {
		out[i] = &threadSummary{Root: *r, Channel: rf[r.ChannelID]}
		byID[r.ID] = out[i]
	}
	for _, m := range last {
		byID[m.RootID].LastReply = m
	}
	rows, err := s.app.DB.Query(ctx, `SELECT r.id, COALESCE(f.following,false), COALESCE(f.last_read_seq,0), COALESCE(f.mention_count,0),
		CASE WHEN f.user_id IS NULL THEN 0 ELSE (SELECT count(*) FROM (SELECT 1 FROM messages x WHERE x.root_id IS NOT NULL AND (x.root_id,x.seq)>(r.id,f.last_read_seq) AND (x.root_id,x.seq)<=(r.id,9223372036854775807) AND x.deleted_at IS NULL AND x.kind<>'system' AND x.user_id<>$1 ORDER BY x.root_id, x.seq LIMIT 100) c) END
		FROM unnest($2::uuid[]) r(id) LEFT JOIN threads_followed f ON f.root_id=r.id AND f.user_id=$1`, u.ID, ids)
	if err != nil {
		return nil, nil, err
	}
	var id core.ID
	var following bool
	var read int64
	var mentions, unread int
	_, err = pgx.ForEachRow(rows, []any{&id, &following, &read, &mentions, &unread}, func() error {
		t := byID[id]
		t.Following, t.LastReadSeq, t.MentionCount, t.Unread = following, read, mentions, unread
		return nil
	})
	return out, all, err
}

// root resolves a message id (a root or any reply) to its thread's root, access-checked.
func (s *messages) root(c *core.Ctx) (*core.Message, *core.ChannelAccess, error) {
	id, err := c.ParamID("id")
	if err != nil {
		return nil, nil, err
	}
	m, x, err := s.load(c.Context(), c.User, id)
	if err != nil || m.RootID.IsZero() {
		return m, x, err
	}
	return s.load(c.Context(), c.User, m.RootID)
}

func (s *messages) thread(c *core.Ctx) error {
	root, x, err := s.root(c)
	if err != nil {
		return err
	}
	ctx := c.Context()
	limit, after := max(1, c.QueryInt("limit", 100, 200)), querySeq(c, "after")
	ms, err := queryMsgs(ctx, s.app.DB, `SELECT `+msgCols+` FROM messages m WHERE m.root_id IS NOT NULL AND (m.root_id,m.seq)>($1,$2) AND (m.root_id,m.seq)<=($1,9223372036854775807) AND m.deleted_at IS NULL ORDER BY m.root_id, m.seq LIMIT $3`, root.ID, after, limit+1)
	if err != nil {
		return err
	}
	newer := len(ms) > limit
	if newer {
		ms = ms[:limit]
	}
	if after == 0 {
		cp := *root
		ms = append([]*core.Message{&cp}, ms...)
	}
	ref := &readableChan{chanRef: chanRef{x.Channel.ID, x.Channel.Name, x.Channel.Kind}}
	sum, _, err := s.summaries(ctx, c.User, map[core.ID]*readableChan{x.Channel.ID: ref}, []*core.Message{root})
	if err != nil {
		return err
	}
	if err := hydrate(ctx, s.app.DB, c.User.ID, ms); err != nil {
		return err
	}
	users, err := people(ctx, s.app, ms)
	if err != nil {
		return err
	}
	return c.OK(struct {
		messagePage
		Thread *threadSummary `json:"thread"`
	}{messagePage{values(ms), users, after > 0, newer}, sum[0]})
}

func (s *messages) threads(c *core.Ctx) error {
	ctx := c.Context()
	chans, ids, err := readable(ctx, s.app.DB, c.User)
	if err != nil {
		return err
	}
	before := querySeq(c, "cursor")
	limit := max(1, c.QueryInt("limit", 30, 100))
	which := "f.last_reply_seq>0"
	if c.Query("filter") == "unread" {
		which = "f.last_reply_seq>f.last_read_seq"
	}
	if before == 0 {
		before = math.MaxInt64
	}
	roots, err := queryMsgs(ctx, s.app.DB, `SELECT `+msgCols+` FROM threads_followed f JOIN messages m ON m.id=f.root_id
		WHERE f.user_id=$1 AND f.following AND `+which+` AND f.last_reply_seq<$3 AND m.reply_count>0 AND m.channel_id=ANY($2) ORDER BY f.last_reply_seq DESC LIMIT $4`, c.User.ID, ids, before, limit+1)
	if err != nil {
		return err
	}
	next := ""
	if len(roots) > limit {
		roots = roots[:limit]
		var seq int64
		if err := s.app.DB.QueryRow(ctx, `SELECT last_reply_seq FROM messages WHERE id=$1`, roots[limit-1].ID).Scan(&seq); err != nil {
			return err
		}
		next = itoa(seq)
	}
	items, msgs, err := s.summaries(ctx, c.User, chans, roots)
	if err != nil {
		return err
	}
	users, err := people(ctx, s.app, msgs)
	if err != nil {
		return err
	}
	return c.OK(map[string]any{"items": items, "users": users, "nextCursor": next})
}

// threadUnreadCount is the number of followed threads with replies I have not read, for bootstrap. It stops at 100,
// which is shown as "99+".
func threadUnreadCount(ctx context.Context, app *core.App, u *core.User, readable []core.ID) (n int, err error) {
	err = app.DB.QueryRow(ctx, `SELECT count(*) FROM (SELECT 1 FROM threads_followed f JOIN messages m ON m.id=f.root_id
		WHERE f.user_id=$1 AND f.following AND f.last_reply_seq>f.last_read_seq AND m.reply_count>0 AND m.channel_id=ANY($2) LIMIT 100) x`, u.ID, readable).Scan(&n)
	return
}

func (s *messages) follow(c *core.Ctx) error {
	root, x, err := s.root(c)
	if err != nil {
		return err
	}
	var in struct {
		Following bool `json:"following"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	if !x.Member {
		return core.Forbidden("Join the channel to follow its threads.")
	}
	// A new follower starts with the existing replies read. Under the publication lock, as everything that moves a place.
	if err := s.publish(c.Context(), func(tx *core.Tx) error {
		_, err := tx.Exec(c.Context(), `INSERT INTO threads_followed(root_id,user_id,following,last_read_seq) SELECT id,$2,$3,COALESCE(last_reply_seq,seq) FROM messages WHERE id=$1
		ON CONFLICT (root_id,user_id) DO UPDATE SET following=$3`, root.ID, c.User.ID, in.Following)
		return err
	}); err != nil {
		return err
	}
	return c.NoContent()
}

func (s *messages) threadRead(c *core.Ctx) error {
	root, x, err := s.root(c)
	if err != nil {
		return err
	}
	var in struct {
		Seq int64 `json:"seq"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	if x.Member {
		if err := s.readThreadTo(c.Context(), c.User.ID, root.ID, in.Seq); err != nil {
			return err
		}
		if x.Channel.ReceiptsSince != nil {
			noteRead(s.app, x.Channel.ID, root.ID, c.User.ID, in.Seq)
		}
	}
	return c.NoContent()
}

// readThreadTo records that a member has read a thread up to seq. The position never moves back.
func (s *messages) readThreadTo(ctx context.Context, user, root core.ID, seq int64) error {
	return s.publish(ctx, func(tx *core.Tx) error {
		// Reading a thread does not start following it. The position never moves back: clearing an older reply after
		// answering must not make my own answer unread.
		var now int64
		if err := tx.QueryRow(ctx, `INSERT INTO threads_followed AS f(root_id,user_id,following,last_read_seq) VALUES($1,$2,false,$3)
			ON CONFLICT (root_id,user_id) DO UPDATE SET last_read_seq=GREATEST(f.last_read_seq,$3),
			mention_count=(SELECT count(*) FROM mentions n JOIN messages m ON m.id=n.message_id WHERE n.user_id=$2 AND n.reason<>'thread' AND m.root_id=$1 AND n.seq>GREATEST(f.last_read_seq,$3))
			RETURNING last_read_seq`, root, user, seq).Scan(&now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE mentions n SET done_at=now() FROM messages m WHERE n.user_id=$2 AND n.done_at IS NULL AND m.id=n.message_id AND (m.root_id=$1 OR m.id=$1) AND n.seq<=$3`, root, user, min(seq, now)); err != nil {
			return err
		}
		if err := tx.Emit(ctx, core.ToUser(user), "thread.read", map[string]any{"rootId": root, "seq": now}); err != nil {
			return err
		}
		return tx.Emit(ctx, core.ToUser(user), "catchup.changed", nil)
	})
}
