// Catching up: everything that happened in a channel since a position, and what others changed after I had read it.
//
// A position is a number on the line that messages.seq is drawn from. Every change to a message takes the next number
// on it, under the publication lock, and leaves a row in message_changes; the triggers in 0018_changes.sql do that. So
// numbers become visible in order, and whoever has read up to one has missed nothing below it.
package chat

import (
	"cmp"
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"muster/internal/core"

	"github.com/jackc/pgx/v5"
)

const (
	keepChanges = 90 * 24 * time.Hour
	maxEdits    = 20 // how many are listed, and where the count stops
)

func registerChanges(s *messages) {
	h := s.app.Handle
	h("GET /api/v1/channels/{id}/changes", s.changes)
	h("GET /api/v1/channels/{id}/edits", s.edits)
	h("POST /api/v1/channels/{id}/edits/seen", s.editsSeen, core.Rate(120))
	s.app.Job("message-changes", time.Hour, s.forgetChanges)
}

// positionSQL is where the list of changes starts and the newest position anybody can have been given. The second never
// goes down: whatever is erased leaves a row with a higher number, and what is forgotten moves the start up.
const positionSQL = `SELECT s.position, GREATEST(s.position, (SELECT max(seq) FROM messages), (SELECT max(position) FROM message_changes)) FROM message_changes_start s`

// windowSQL is what happened in channel $1 after position $2, up to $3: two walks along an index, merged. The channel and
// the position are compared and ordered as a pair, so that the walk stays within the channel.
const windowSQL = `SELECT * FROM (
	(SELECT m.seq AS position, m.id, 'new', NULL::uuid FROM messages m WHERE (m.channel_id,m.seq)>($1,$2) AND (m.channel_id,m.seq)<=($1,$3) ORDER BY m.channel_id, m.seq LIMIT $4)
	UNION ALL
	(SELECT position, message_id, kind, root_id FROM message_changes WHERE (channel_id,position)>($1,$2) AND (channel_id,position)<=($1,$3) ORDER BY channel_id, position LIMIT $4)
	) x ORDER BY position LIMIT $4`

type channelChange struct {
	Position int64         `json:"position"`
	What     []string      `json:"what"`
	ID       core.ID       `json:"id"`
	RootID   core.ID       `json:"rootId"`
	Message  *core.Message `json:"message"` // nil: it is no longer here
}

type channelChanges struct {
	Changes []*channelChange `json:"changes"`
	Users   []core.WireUser  `json:"users"`
	Next    int64            `json:"next"`
	More    bool             `json:"more"`
}

// whatOrder is the order the words come in, whatever order things happened in.
var whatOrder = []string{"new", "edited", "deleted", "reactions", "marked", "arrived", "left"}

func (c *channelChange) add(what string) {
	if what == "updated" { // alert state, attachments and the like: changed by the server, not a new text
		what = "edited"
	}
	if !slices.Contains(c.What, what) {
		c.What = append(c.What, what)
	}
}

func (s *messages) changes(c *core.Ctx) error {
	x, err := readChannel(c)
	if err != nil {
		return err
	}
	ctx, ch := c.Context(), x.Channel.ID
	out := channelChanges{Changes: []*channelChange{}, Users: []core.WireUser{}}
	// The position to go on from is taken before anything else is read, so what happens meanwhile comes next time.
	var start int64
	if err := s.app.DB.QueryRow(ctx, positionSQL).Scan(&start, &out.Next); err != nil {
		return err
	}
	from := c.Query("after")
	if from == "" {
		return c.OK(out)
	}
	resync := &core.Error{Status: 410, Code: "resync", Msg: "Changes since that position are not known any more. Note the position in fields.next, read the channel again, then ask for the changes after it.",
		Fields: map[string]string{"next": itoa(out.Next)}}
	after, err := strconv.ParseInt(from, 10, 64)
	if err != nil || after < start || after > out.Next {
		return resync
	}
	limit := max(1, c.QueryInt("limit", 100, 200))

	// A message can be in the window as new, and once for each kind of change.
	byID := map[core.ID]*channelChange{}
	var ids []core.ID
	n, last := 0, after
	var pos int64
	var id, root core.ID
	var kind string
	b := &pgx.Batch{}
	each(b, []any{&pos, &id, &kind, &root}, func() error {
		if n++; n > limit {
			out.More = true
			return nil
		}
		v := byID[id]
		if v == nil {
			v = &channelChange{ID: id}
			byID[id] = v
			ids = append(ids, id)
			out.Changes = append(out.Changes, v)
		}
		v.add(kind)
		v.Position, v.RootID, last = pos, root, pos
		return nil
	}, windowSQL, ch, after, out.Next, limit+1)
	// Read after the rows: if old ones were removed in between, this has moved too.
	b.Queue(`SELECT position FROM message_changes_start`).QueryRow(func(r pgx.Row) error { return r.Scan(&start) })
	if err := s.app.DB.SendBatch(ctx, b).Close(); err != nil {
		return err
	}
	if after < start {
		return resync
	}
	if out.More {
		out.Next = last
	}

	ms, err := queryMsgs(ctx, s.app.DB, `SELECT `+msgCols+` FROM messages m WHERE m.id=ANY($1) AND m.channel_id=$2`, ids, ch)
	if err != nil {
		return err
	}
	if err := hydrate(ctx, s.app.DB, c.User.ID, ms); err != nil {
		return err
	}
	for _, m := range ms {
		v := byID[m.ID]
		v.Message, v.RootID = m, m.RootID
		if m.DeletedAt != nil {
			v.add("deleted")
		}
		// It may have come back since the row was read.
		if v.What = slices.DeleteFunc(v.What, func(w string) bool { return w == "left" }); len(v.What) == 0 {
			v.add("arrived")
		}
	}
	for _, v := range out.Changes {
		if v.Message == nil { // whatever else happened to it, it is not here now
			v.What = []string{"left"}
		}
		slices.SortFunc(v.What, func(a, b string) int { return cmp.Compare(slices.Index(whatOrder, a), slices.Index(whatOrder, b)) })
	}
	slices.SortFunc(out.Changes, func(a, b *channelChange) int { return cmp.Compare(a.Position, b.Position) })
	if out.Users, err = people(ctx, s.app, ms); err != nil {
		return err
	}
	return c.OK(out)
}

// forgetChanges removes changes older than 90 days and moves the start of the list up with them, so that nobody who
// asks from before it is told that nothing happened.
func (s *messages) forgetChanges(ctx context.Context) error {
	for ctx.Err() == nil {
		var n int64
		err := s.app.Tx(ctx, func(tx *core.Tx) error {
			// Rows are walked in the order of their positions, which is also the order of time, up to the first young one.
			var upTo *int64
			if err := tx.QueryRow(ctx, `SELECT max(position) FROM (SELECT position FROM message_changes
				WHERE position<COALESCE((SELECT position FROM message_changes WHERE at>=$1 ORDER BY position LIMIT 1),$2) ORDER BY position LIMIT 5000) x`,
				time.Now().Add(-keepChanges), int64(1)<<62).Scan(&upTo); err != nil || upTo == nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE message_changes_start SET position=GREATEST(position,$1)`, *upTo); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM message_edits WHERE position<=$1`, *upTo); err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, `DELETE FROM message_changes WHERE position<=$1`, *upTo)
			n = tag.RowsAffected()
			return err
		})
		if err != nil || n == 0 {
			return err
		}
	}
	return ctx.Err()
}

// ───────── changed after I had read it

// unseenEdits is the texts others changed after the member of row cm had read them. How that is known is in 0018_changes.sql.
const unseenEdits = `unseen_edits(cm.channel_id,cm.user_id,cm.last_read_seq,cm.edits_checked,cm.edits_unseen) e`

const editedSQL = `(SELECT count(*) FROM (SELECT 1 FROM ` + unseenEdits + ` LIMIT 20) q)`

type editItem struct {
	Message  *core.Message `json:"message"`
	Root     *core.Message `json:"root"`
	Position int64         `json:"position"`
	At       time.Time     `json:"at"`
}

func (s *messages) edits(c *core.Ctx) error {
	x, err := readChannel(c)
	if err != nil {
		return err
	}
	ctx := c.Context()
	out := struct {
		Items    []editItem      `json:"items"`
		Users    []core.WireUser `json:"users"`
		Position int64           `json:"position"`
	}{Items: []editItem{}}
	var start int64
	if err := s.app.DB.QueryRow(ctx, positionSQL).Scan(&start, &out.Position); err != nil {
		return err
	}
	rows, err := s.app.DB.Query(ctx, `SELECT `+msgCols+`,e.position,e.at FROM channel_members cm CROSS JOIN LATERAL `+unseenEdits+` JOIN messages m ON m.id=e.message_id
		WHERE cm.channel_id=$1 AND cm.user_id=$2 AND e.position<=$3 ORDER BY e.position DESC LIMIT $4`, x.Channel.ID, c.User.ID, out.Position, maxEdits)
	if err != nil {
		return err
	}
	var all []*core.Message
	var want []core.ID
	if out.Items, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (editItem, error) {
		v := editItem{Message: &core.Message{}}
		err := r.Scan(append(msgDest(v.Message), &v.Position, &v.At)...)
		all = append(all, v.Message)
		if !v.Message.RootID.IsZero() {
			want = append(want, v.Message.RootID)
		}
		return v, err
	}); err != nil {
		return err
	}
	if len(want) > 0 {
		roots, err := queryMsgs(ctx, s.app.DB, `SELECT `+msgCols+` FROM messages m WHERE m.id=ANY($1)`, want)
		if err != nil {
			return err
		}
		for i := range out.Items {
			if n := slices.IndexFunc(roots, func(m *core.Message) bool { return m.ID == out.Items[i].Message.RootID }); n >= 0 {
				out.Items[i].Root = roots[n]
			}
		}
		all = append(all, roots...)
	}
	if err := hydrate(ctx, s.app.DB, c.User.ID, all); err != nil {
		return err
	}
	if out.Users, err = people(ctx, s.app, all); err != nil {
		return err
	}
	return c.OK(out)
}

// editsSeen takes the changes up to a position off my list, and tells my other windows.
func (s *messages) editsSeen(c *core.Ctx) error {
	x, err := readChannel(c)
	if err != nil {
		return err
	}
	var in struct {
		Position *int64 `json:"position"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	if in.Position == nil || *in.Position < 0 {
		return core.Invalid("position", "Send the position that came with the list of edits.")
	}
	if !x.Member {
		return c.NoContent()
	}
	ctx, u := c.Context(), c.User.ID
	err = s.publish(ctx, func(tx *core.Tx) error {
		// Never back, and never past the newest change there is: a later one must still be listed.
		var v struct {
			ChannelID    core.ID `json:"channelId"`
			Seq          int64   `json:"seq"`
			Unread       int     `json:"unread"`
			MentionCount int     `json:"mentionCount"`
			Edited       int     `json:"edited"`
		}
		err := tx.QueryRow(ctx, `UPDATE channel_members cm SET edits_checked=GREATEST(cm.edits_checked,LEAST($3,p.newest)), edits_unseen=ARRAY(SELECT x FROM unnest(cm.edits_unseen) x WHERE x>$3)
			FROM (`+positionSQL+`) p(start,newest)
			WHERE cm.channel_id=$1 AND cm.user_id=$2 AND (cm.edits_checked<LEAST($3,p.newest) OR EXISTS(SELECT 1 FROM unnest(cm.edits_unseen) x WHERE x<=$3))
			RETURNING cm.channel_id,cm.last_read_seq,`+unreadSQL+`,cm.mention_count,`+editedSQL, x.Channel.ID, u, *in.Position).Scan(&v.ChannelID, &v.Seq, &v.Unread, &v.MentionCount, &v.Edited)
		if core.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := tx.Emit(ctx, core.ToUser(u), "channel.read", v); err != nil {
			return err
		}
		return tx.Emit(ctx, core.ToUser(u), "catchup.changed", nil)
	})
	if err != nil {
		return err
	}
	return c.NoContent()
}

// ───────── what a channel page says about replies that are not in it

type newReplies struct {
	Count int     `json:"count"`
	First core.ID `json:"first"`
}
type answerLine struct {
	ID     core.ID `json:"id"`
	UserID core.ID `json:"userId"`
	Text   string  `json:"text"`
}

// channelPage is a MessagePage of a channel.
type channelPage struct {
	messagePage
	NewReplies map[core.ID]newReplies `json:"newReplies"` // by root id
	Answers    map[core.ID]answerLine `json:"answers"`    // by question id, for answers that are not in the page
}

// newRepliesSQL counts, for the threads $1 of channel $2, the replies of others after the place of $3, and finds the first.
const newRepliesSQL = `SELECT r.id, count(*), (array_agg(x.id ORDER BY x.seq))[1] FROM unnest($1::uuid[]) r(id) JOIN channel_members cm ON cm.channel_id=$2 AND cm.user_id=$3
	LEFT JOIN threads_followed f ON f.root_id=r.id AND f.user_id=cm.user_id CROSS JOIN LATERAL (SELECT m.id,m.seq FROM messages m
		WHERE m.root_id IS NOT NULL AND (m.root_id,m.seq)>(r.id,read_place(f.following,f.last_read_seq,cm.last_read_seq)) AND (m.root_id,m.seq)<=(r.id,9223372036854775807)
			AND m.deleted_at IS NULL AND m.kind<>'system' AND m.user_id<>cm.user_id ORDER BY m.root_id, m.seq LIMIT 100) x
	GROUP BY r.id`

// about queues what fills NewReplies and Answers for the messages of a page, to go in the trip that hydrates them.
func (p *channelPage) about(b *pgx.Batch, viewer, channel core.ID, ms []*core.Message) {
	p.NewReplies, p.Answers = map[core.ID]newReplies{}, map[core.ID]answerLine{}
	var roots, answers []core.ID
	for _, m := range ms {
		if m.ReplyCount == 0 {
			continue
		}
		roots = append(roots, m.ID)
		if a := answered(m); !a.IsZero() && !slices.ContainsFunc(ms, func(o *core.Message) bool { return o.ID == a }) {
			answers = append(answers, a)
		}
	}
	if len(roots) > 0 {
		var root core.ID
		var n newReplies
		each(b, []any{&root, &n.Count, &n.First}, func() error { p.NewReplies[root] = n; return nil },
			newRepliesSQL, roots, channel, viewer)
	}
	if len(answers) > 0 {
		var m core.Message
		var file string
		each(b, append(msgDest(&m), &file), func() error {
			text := firstLine(m.Body)
			if text == "" {
				text = firstLine(attachmentText(&m))
			}
			if text == "" {
				text = file
			}
			p.Answers[m.RootID] = answerLine{m.ID, m.UserID, text}
			m = core.Message{}
			return nil
		}, `SELECT `+msgCols+`,COALESCE((SELECT f.name FROM files f WHERE f.message_id=m.id AND f.deleted_at IS NULL ORDER BY f.created_at,f.id LIMIT 1),'')
			FROM messages m WHERE m.id=ANY($1) AND m.channel_id=$2 AND m.root_id IS NOT NULL AND m.deleted_at IS NULL AND m.burn_seconds IS NULL`, answers, channel)
	}
}

// answered is the reply marked as the answer to a question, if there is one.
func answered(m *core.Message) core.ID {
	var p struct {
		Answered core.ID `json:"answered"`
	}
	if strings.Contains(string(m.Props), `"answered"`) {
		json.Unmarshal(m.Props, &p) // what cannot be read names nothing
	}
	return p.Answered
}

var (
	lineStart = regexp.MustCompile(`^(?:\s|>|#{1,6}\s|[-*+]\s|\d{1,9}[.)]\s|\[[ xX]\]\s)+`)
	lineRule  = regexp.MustCompile(`^[\s|:*_=-]*$`)
	mdLink    = regexp.MustCompile(`!?\[([^\]]*)\]\([^)\s]*(?:\s+"[^"]*")?\)`)
	mdAuto    = regexp.MustCompile(`<((?:https?://|mailto:)[^>\s]+)>`)
	mdStrong  = regexp.MustCompile("\\*\\*|__|~~|`+")
	mdOpen    = regexp.MustCompile(`(^|[\s("'])[*_]([^\s*_])`)
	mdClose   = regexp.MustCompile(`([^\s*_])[*_]($|[\s)"'.,;:!?])`)
)

// firstLine is the first line of a Markdown text that says something, without its marks.
func firstLine(body string) string {
	fenced := false
	for _, l := range strings.Split(body, "\n") {
		if t := strings.TrimLeft(l, " >"); strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fenced = !fenced
			continue
		}
		if !fenced {
			if lineRule.MatchString(l) {
				continue
			}
			l = lineStart.ReplaceAllString(l, "")
			l = mdAuto.ReplaceAllString(mdLink.ReplaceAllString(l, "$1"), "$1")
			l = mdStrong.ReplaceAllString(l, "")
			l = mdClose.ReplaceAllString(mdOpen.ReplaceAllString(l, "$1$2"), "$1$2")
		}
		if l = snippet(l, 200); l != "" {
			return l
		}
	}
	return ""
}
