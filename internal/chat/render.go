// Message loading, per-viewer hydration and text helpers shared by every read path.
package chat

import (
	"context"
	"encoding/json"
	"html"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"muster/internal/core"

	"github.com/jackc/pgx/v5"
)

type msgQuerier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
	SendBatch(context.Context, *pgx.Batch) pgx.BatchResults
}

// each queues a query and calls fn for every row, scanned into dest. All that is queued on b goes in one trip.
func each(b *pgx.Batch, dest []any, fn func() error, sql string, args ...any) {
	b.Queue(sql, args...).Query(func(rows pgx.Rows) error { _, err := pgx.ForEachRow(rows, dest, fn); return err })
}

const msgCols = `m.id,m.seq,m.channel_id,m.user_id,m.root_id,m.kind,m.body,m.props,m.priority,m.ack_requested,m.persistent,m.burn_seconds,m.expires_at,m.client_id,m.pinned_at,m.reply_count,m.last_reply_at,m.edited_at,m.deleted_at,m.created_at`

func msgDest(m *core.Message) []any {
	return []any{&m.ID, &m.Seq, &m.ChannelID, &m.UserID, &m.RootID, &m.Kind, &m.Body, &m.Props, &m.Priority, &m.AckRequested, &m.Persistent, &m.BurnSeconds, &m.ExpiresAt, &m.ClientID, &m.PinnedAt, &m.ReplyCount, &m.LastReplyAt, &m.EditedAt, &m.DeletedAt, &m.CreatedAt}
}

// oneBy joins the one message a row refers to, as m. OFFSET 0 keeps PostgreSQL from turning it into a plain join, for
// which it may choose to walk through every message on the server, and does so mostly in the first calls of a connection.
func oneBy(id string) string {
	return ` CROSS JOIN LATERAL (SELECT * FROM messages WHERE id=` + id + ` OFFSET 0) m `
}

// queryMsgs runs a query whose select list starts with msgCols. The result is raw: hydrate it before showing it.
func queryMsgs(ctx context.Context, q msgQuerier, sql string, args ...any) ([]*core.Message, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return collectMsgs(rows)
}

func collectMsgs(rows pgx.Rows) ([]*core.Message, error) {
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (*core.Message, error) {
		m := &core.Message{}
		return m, r.Scan(msgDest(m)...)
	})
}

// blank removes everything a reader must not see.
func blank(m *core.Message) {
	m.Body, m.Files, m.Props = "", []core.File{}, json.RawMessage("{}")
}

// hydrate fills files, reactions, acks, repliers and saved in one trip to the database, then applies what this viewer
// may see. It is the only way a stored message becomes a response: a zero viewer gives the broadcast form.
func hydrate(ctx context.Context, q msgQuerier, viewer core.ID, msgs []*core.Message) error {
	return hydrateWith(ctx, q, viewer, msgs, nil)
}

// hydrateWith is hydrate with more queries in the same trip.
func hydrateWith(ctx context.Context, q msgQuerier, viewer core.ID, msgs []*core.Message, more func(*pgx.Batch)) error {
	if len(msgs) == 0 {
		return nil
	}
	byID := map[core.ID][]*core.Message{}
	var ids, roots, burns, asked []core.ID
	for _, m := range msgs {
		m.Files, m.Reactions, m.Acks, m.Repliers = []core.File{}, []core.Reaction{}, []core.Ack{}, []core.ID{}
		m.Saved, m.Burned = false, false
		if byID[m.ID] == nil {
			ids = append(ids, m.ID)
			if m.ReplyCount > 0 {
				roots = append(roots, m.ID)
			}
			if m.BurnSeconds != nil {
				burns = append(burns, m.ID)
			}
			if m.AckRequested {
				asked = append(asked, m.ID)
			}
		}
		byID[m.ID] = append(byID[m.ID], m)
	}
	on := func(id core.ID, f func(*core.Message)) {
		for _, m := range byID[id] {
			f(m)
		}
	}
	b := &pgx.Batch{}
	var mid, uid core.ID
	var f core.File
	each(b, []any{&mid, &f.ID, &f.Name, &f.Mime, &f.Size, &f.Width, &f.Height, &f.HasThumb}, func() error {
		on(mid, func(m *core.Message) { m.Files = append(m.Files, f) })
		f = core.File{}
		return nil
	}, `SELECT message_id,id,name,mime,size,width,height,has_thumb FROM files WHERE message_id=ANY($1) AND deleted_at IS NULL ORDER BY created_at,id`, ids)

	var emoji string
	var users []core.ID
	each(b, []any{&mid, &emoji, &users}, func() error {
		r := core.Reaction{Emoji: emoji, UserIDs: slices.Clone(users)}
		on(mid, func(m *core.Message) { m.Reactions = append(m.Reactions, r) })
		users = nil
		return nil
	}, `SELECT message_id,emoji,array_agg(user_id ORDER BY created_at,user_id) FROM reactions WHERE message_id=ANY($1) GROUP BY message_id,emoji ORDER BY min(created_at),emoji`, ids)

	if len(asked) > 0 {
		var at time.Time
		each(b, []any{&mid, &uid, &at}, func() error {
			a := core.Ack{UserID: uid, At: at}
			on(mid, func(m *core.Message) { m.Acks = append(m.Acks, a) })
			return nil
		}, `SELECT message_id,user_id,created_at FROM acknowledgements WHERE message_id=ANY($1) ORDER BY created_at`, asked)
	}

	if len(roots) > 0 {
		each(b, []any{&mid, &uid}, func() error {
			on(mid, func(m *core.Message) { m.Repliers = append(m.Repliers, uid) })
			return nil
		}, `SELECT root_id,user_id FROM (SELECT root_id,user_id,row_number() OVER (PARTITION BY root_id ORDER BY max(seq) DESC) n
			FROM messages WHERE root_id=ANY($1) AND deleted_at IS NULL AND kind<>'system' GROUP BY root_id,user_id) x WHERE n<=4 ORDER BY root_id,n`, roots)
	}

	// Burn-on-read: each reader's timer runs from their own reveal, on the database clock.
	type reveal struct {
		until time.Time
		live  bool
	}
	revealed := map[core.ID]reveal{}
	if !viewer.IsZero() {
		each(b, []any{&mid}, func() error {
			on(mid, func(m *core.Message) { m.Saved = true })
			return nil
		}, `SELECT message_id FROM saved_messages WHERE user_id=$1 AND message_id=ANY($2)`, viewer, ids)
		if len(burns) > 0 {
			var rv reveal
			each(b, []any{&mid, &rv.until, &rv.live}, func() error { revealed[mid] = rv; return nil },
				`SELECT m.id, LEAST(r.revealed_at+make_interval(secs=>m.burn_seconds), m.expires_at), LEAST(r.revealed_at+make_interval(secs=>m.burn_seconds), m.expires_at)>now()
				FROM burn_reveals r JOIN messages m ON m.id=r.message_id WHERE r.user_id=$1 AND r.message_id=ANY($2)`, viewer, burns)
		}
	}
	if more != nil {
		more(b)
	}
	if err := q.SendBatch(ctx, b).Close(); err != nil {
		return err
	}

	for _, m := range msgs {
		if m.BurnSeconds != nil {
			expired := m.ExpiresAt != nil && !m.ExpiresAt.After(time.Now())
			switch rv, ok := revealed[m.ID]; {
			case m.UserID == viewer && !expired:
			case ok:
				until := rv.until
				m.ExpiresAt = &until // this reader's own deadline, for the countdown
				if !rv.live {
					m.Burned = true
					blank(m)
				}
			default:
				m.Burned = true
				blank(m)
			}
		}
		if m.DeletedAt != nil {
			blank(m)
		}
	}
	return nil
}

func values(msgs []*core.Message) []core.Message {
	out := make([]core.Message, len(msgs))
	for i, m := range msgs {
		out[i] = *m
	}
	return out
}

// people loads the authors, repliers and acknowledgers of msgs, plus extra ids.
func people(ctx context.Context, app *core.App, msgs []*core.Message, extra ...core.ID) ([]core.WireUser, error) {
	seen := map[core.ID]bool{}
	ids := []core.ID{}
	add := func(id core.ID) {
		if !id.IsZero() && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for _, m := range msgs {
		add(m.UserID)
		for _, id := range m.Repliers {
			add(id)
		}
		for _, a := range m.Acks {
			add(a.UserID)
		}
	}
	for _, id := range extra {
		add(id)
	}
	if len(ids) == 0 {
		return []core.WireUser{}, nil
	}
	return app.WireUsers(ctx, ids...)
}

// ───────── channels a person can read

type chanRef struct {
	ID   core.ID `json:"id"`
	Name string  `json:"name"`
	Kind string  `json:"kind"`
}

type readableChan struct {
	chanRef
	TeamID core.ID
	Shared []core.ID
	Slug   string
	Member bool
}

func (c *readableChan) inTeam(team core.ID) bool {
	return c.TeamID == team || slices.Contains(c.Shared, team)
}

// readable lists every channel u may read, by the same rules as core.AccessVia. Queries restrict to these ids in SQL,
// so results are never filtered after the fact.
func readable(ctx context.Context, q msgQuerier, u *core.User) (map[core.ID]*readableChan, []core.ID, error) {
	const cols = `c.id,c.kind,c.team_id,c.shared_team_ids,c.slug,c.name,c.access_policy`
	const mine = `EXISTS(SELECT 1 FROM channel_members m WHERE m.channel_id=c.id AND m.user_id=$1)`
	rows, err := q.Query(ctx, `SELECT `+cols+`,true FROM channel_members cm JOIN channels c ON c.id=cm.channel_id
			WHERE cm.user_id=$1 AND (c.team_id IS NULL OR EXISTS(SELECT 1 FROM team_members t WHERE t.user_id=$1 AND `+core.TeamHas+`))
		UNION ALL SELECT `+cols+`,false FROM team_members t JOIN channels c ON c.team_id=t.team_id AND c.kind='public'
			WHERE t.user_id=$1 AND NOT $2 AND NOT `+mine+`
		UNION ALL SELECT `+cols+`,false FROM channels c WHERE c.shared_team_ids<>'{}' AND c.kind='public' AND NOT $2 AND NOT `+mine+`
			AND EXISTS(SELECT 1 FROM team_members t WHERE t.user_id=$1 AND t.team_id=ANY(c.shared_team_ids))
			AND NOT EXISTS(SELECT 1 FROM team_members t WHERE t.user_id=$1 AND t.team_id=c.team_id)`, u.ID, u.IsGuest)
	if err != nil {
		return nil, nil, err
	}
	out := map[core.ID]*readableChan{}
	ids := []core.ID{}
	var c readableChan
	var pol *core.Policy
	_, err = pgx.ForEachRow(rows, []any{&c.ID, &c.Kind, &c.TeamID, &c.Shared, &c.Slug, &c.Name, &pol, &c.Member}, func() error {
		if pol.Allows(u.Attributes) {
			v := c
			out[v.ID] = &v
			ids = append(ids, v.ID)
		}
		pol, c.Shared = nil, nil
		return nil
	})
	return out, ids, err
}

// refs resolves the {id,name,kind} shown next to a message. A dm or group is named after the other people in it.
func refs(ctx context.Context, q msgQuerier, viewer core.ID, chans map[core.ID]*readableChan, msgs []*core.Message) (map[core.ID]chanRef, error) {
	out := map[core.ID]chanRef{}
	var direct []core.ID
	for _, m := range msgs {
		c := chans[m.ChannelID]
		if c == nil {
			continue
		}
		if _, ok := out[c.ID]; !ok {
			out[c.ID] = c.chanRef
			if c.Kind == "dm" || c.Kind == "group" {
				direct = append(direct, c.ID)
			}
		}
	}
	if len(direct) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `SELECT m.channel_id, string_agg(COALESCE(NULLIF(u.display_name,''),u.username), ', ' ORDER BY u.username)
		FROM channel_members m JOIN users u ON u.id=m.user_id WHERE m.channel_id=ANY($1) AND m.user_id<>$2 GROUP BY m.channel_id`, direct, viewer)
	if err != nil {
		return nil, err
	}
	var id core.ID
	var name string
	_, err = pgx.ForEachRow(rows, []any{&id, &name}, func() error {
		r := out[id]
		r.Name = name
		out[id] = r
		return nil
	})
	return out, err
}

// ───────── text

// stripCode blanks fenced blocks and inline code spans, so names and keys inside them are ignored.
func stripCode(s string) string {
	if !strings.ContainsAny(s, "`~") {
		return s
	}
	lines := strings.Split(s, "\n")
	fence := ""
	for i, l := range lines {
		t := strings.TrimLeft(l, " >")
		if fence != "" {
			if strings.HasPrefix(t, fence) && strings.Trim(t, fence[:1]+" \r") == "" {
				fence = ""
			}
			lines[i] = ""
			continue
		}
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			n := len(t) - len(strings.TrimLeft(t, t[:1]))
			if t[0] == '~' || !strings.Contains(t[n:], "`") {
				fence = t[:n]
				lines[i] = ""
			}
		}
	}
	b := []byte(strings.Join(lines, "\n"))
	run := func(i int) int {
		n := 0
		for i+n < len(b) && b[i+n] == '`' {
			n++
		}
		return n
	}
	for i := 0; i < len(b); {
		n := run(i)
		if n == 0 {
			i++
			continue
		}
		j := i + n
		for j < len(b) {
			if m := run(j); m == n {
				break
			} else if m > 0 {
				j += m
			} else {
				j++
			}
		}
		if j >= len(b) { // no closing run: literal backticks
			i += n
			continue
		}
		for k := i; k < j+n; k++ {
			b[k] = ' '
		}
		i = j + n
	}
	return string(b)
}

var (
	mentionRe = regexp.MustCompile(`@([A-Za-z0-9][A-Za-z0-9._-]*)`)
	jiraRe    = regexp.MustCompile(`\b[A-Z][A-Z0-9_]{1,9}-\d+\b`)
)

type mentionNames struct {
	names                  []string
	channel, all, hereOnly bool
}

// parseMentions finds @names in text that already had code removed. An address such as a@b.mil is not a mention.
func parseMentions(s string) (p mentionNames) {
	for _, x := range mentionRe.FindAllStringSubmatchIndex(s, -1) {
		if x[0] > 0 {
			r, _ := utf8.DecodeLastRuneInString(s[:x[0]])
			if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("_@./-", r) {
				continue
			}
		}
		full := strings.ToLower(s[x[2]:x[3]])
		for _, n := range []string{full, strings.TrimRight(full, "._-")} {
			switch n {
			case "channel":
				p.channel = true
			case "all":
				p.all = true
			case "here":
				p.hereOnly = true
			default:
				if !slices.Contains(p.names, n) {
					p.names = append(p.names, n)
				}
			}
		}
	}
	return p
}

func jiraKeys(s string) []string {
	var out []string
	for _, k := range jiraRe.FindAllString(s, -1) {
		if !slices.Contains(out, k) && len(out) < 20 {
			out = append(out, k)
		}
	}
	return out
}

// hasWord reports whether word occurs in lower (already lower case) on word boundaries.
func hasWord(lower, word string) bool {
	word = strings.ToLower(strings.TrimSpace(word))
	if word == "" {
		return false
	}
	isw := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }
	for from := 0; ; {
		i := strings.Index(lower[from:], word)
		if i < 0 {
			return false
		}
		i += from
		before, _ := utf8.DecodeLastRuneInString(lower[:i])
		after, _ := utf8.DecodeRuneInString(lower[i+len(word):])
		if (i == 0 || !isw(before)) && (i+len(word) == len(lower) || !isw(after)) {
			return true
		}
		from = i + 1
	}
}

// snippet is a one-line plain preview for notifications.
func snippet(body string, n int) string {
	return core.Truncate(strings.Join(strings.Fields(body), " "), n)
}

// highlight cuts about 200 characters around the first hit, escapes HTML and wraps every hit in <mark>.
func highlight(body string, terms []string) string {
	const width, lead = 200, 60
	text := []rune(strings.Join(strings.Fields(body), " "))
	low := make([]rune, len(text))
	for i, r := range text {
		low[i] = unicode.ToLower(r)
	}
	lows := string(low)
	mark := make([]bool, len(text))
	first := -1
	find := func(t string) {
		n := utf8.RuneCountInString(t)
		at := 0 // runes before from; counted as we go, or a long text of short hits takes quadratic time
		for from := 0; n > 0; {
			i := strings.Index(lows[from:], t)
			if i < 0 {
				return
			}
			at += utf8.RuneCountInString(lows[from : from+i])
			i += from
			for k := at; k < at+n; k++ {
				mark[k] = true
			}
			if first < 0 || at < first {
				first = at
			}
			from, at = i+len(t), at+n
		}
	}
	for _, t := range terms {
		find(strings.ToLower(t))
	}
	if first < 0 { // the hit was by word stem ("deploying" found "deployed")
		for _, t := range terms {
			if r := []rune(strings.ToLower(t)); len(r) > 4 {
				find(string(r[:len(r)-3]))
			}
		}
	}
	start := max(0, first-lead)
	end := min(len(text), start+width)
	var b strings.Builder
	if start > 0 {
		b.WriteString("…")
	}
	for i := start; i < end; {
		j := i + 1
		for j < end && mark[j] == mark[i] {
			j++
		}
		if mark[i] {
			b.WriteString("<mark>" + html.EscapeString(string(text[i:j])) + "</mark>")
		} else {
			b.WriteString(html.EscapeString(string(text[i:j])))
		}
		i = j
	}
	if end < len(text) {
		b.WriteString("…")
	}
	return b.String()
}

// attachmentText is the readable text of webhook attachments.
func attachmentText(m *core.Message) string {
	var p struct {
		Attachments []struct {
			Pretext, Title, Text, Fallback string
			Fields                         []struct {
				Title string
				Value any
			}
		} `json:"attachments"`
	}
	if json.Unmarshal(m.Props, &p) != nil {
		return ""
	}
	var b []string
	for _, a := range p.Attachments {
		b = append(b, a.Pretext, a.Title, a.Text)
		for _, f := range a.Fields {
			if v, ok := f.Value.(string); ok {
				b = append(b, f.Title, v)
			}
		}
		if a.Text == "" && a.Title == "" {
			b = append(b, a.Fallback)
		}
	}
	return strings.TrimSpace(strings.Join(b, " "))
}
