// Search. Whole words come from the full-text index and fragments (pod names, IPs, error codes) from the trigram index.
// Results are always restricted, in SQL, to channels the caller can read.
package chat

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"muster/internal/core"

	"github.com/jackc/pgx/v5"
)

const (
	searchPage   = 20
	searchWindow = 1000  // matches ranked at a time, newest first; paging moves to the next window
	recentSpan   = 20000 // sequence numbers checked first, row by row: bounded work whatever the words
	recentEnough = 40    // two pages of recent matches and there is no need to look further back yet
)

type searchQuery struct {
	terms, phrases, not []string
	from, in            []string
	has, is             []string
	before, after       time.Time
	nothing             bool // a filter that cannot match anything, such as an unreadable date
}

// parseSearch splits a query into words, "exact phrases", -exclusions and operators. Dates are days in loc.
func parseSearch(q string, loc *time.Location) (p searchQuery) {
	var tokens []string
	var b strings.Builder
	quoted := false
	for _, r := range q {
		switch {
		case r == '"':
			quoted = !quoted
			b.WriteRune(r)
		case unicode.IsSpace(r) && !quoted:
			if b.Len() > 0 {
				tokens = append(tokens, b.String())
				b.Reset()
			}
		default:
			b.WriteRune(r)
		}
	}
	if b.Len() > 0 {
		tokens = append(tokens, b.String())
	}
	for _, t := range tokens[:min(len(tokens), 16)] {
		neg := len(t) > 1 && t[0] == '-'
		if neg {
			t = t[1:]
		}
		if strings.HasPrefix(t, `"`) {
			if v := strings.TrimSpace(strings.Trim(t, `"`)); v != "" {
				if neg {
					p.not = append(p.not, v)
				} else {
					p.phrases = append(p.phrases, v)
				}
			}
			continue
		}
		op, v, ok := strings.Cut(t, ":")
		v = strings.Trim(v, `"`)
		if ok && v != "" && !neg {
			day, derr := time.ParseInLocation("2006-01-02", v, loc)
			switch strings.ToLower(op) {
			case "from":
				p.from = append(p.from, strings.ToLower(strings.TrimPrefix(v, "@")))
				continue
			case "in":
				p.in = append(p.in, strings.ToLower(strings.TrimLeft(v, "~#")))
				continue
			case "has":
				p.has = append(p.has, strings.ToLower(v))
				continue
			case "is":
				p.is = append(p.is, strings.ToLower(v))
				continue
			case "before", "after", "on":
				if derr != nil {
					p.nothing = true
					continue
				}
				switch strings.ToLower(op) {
				case "before":
					p.before = day
				case "after":
					p.after = day.AddDate(0, 0, 1)
				default:
					p.after, p.before = day, day.AddDate(0, 0, 1)
				}
				continue
			}
		}
		if neg {
			p.not = append(p.not, t)
		} else {
			p.terms = append(p.terms, t)
		}
	}
	return p
}

// prefixQuery turns a fragment into a to_tsquery prefix expression, for fragments too short for the trigram index.
func prefixQuery(s string) string {
	words := strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for i, w := range words {
		words[i] = strings.ToLower(w) + ":*"
	}
	return strings.Join(words, " & ")
}

// sqlArgs numbers parameters as conditions are built.
type sqlArgs struct{ list []any }

func (a *sqlArgs) add(v any) string {
	a.list = append(a.list, v)
	return "$" + strconv.Itoa(len(a.list))
}

// conditions builds the WHERE clause over messages m.
// With indexed false the text columns are wrapped so that the planner cannot answer from a whole-table word index.
func (p *searchQuery) conditions(a *sqlArgs, user core.ID, channels []core.ID, from []core.ID, indexed bool) string {
	body, search := "m.body", "m.search"
	if !indexed {
		body, search = "(m.body||'')", "(m.search||''::tsvector)"
	}
	w := []string{"m.deleted_at IS NULL", "m.burn_seconds IS NULL", "m.kind<>'system'", "m.channel_id=ANY(" + a.add(channels) + ")"}
	if len(p.from) > 0 {
		w = append(w, "m.user_id=ANY("+a.add(from)+")")
	}
	// Webhook alerts keep their text in attachments, so those are searched too.
	contains := func(pat string) string {
		return body + " ILIKE " + pat + " OR (m.props ? 'attachments' AND (m.props->>'attachments') ILIKE " + pat + ")"
	}
	for _, t := range p.terms {
		if q := prefixQuery(t); utf8.RuneCountInString(t) < 3 && q != "" {
			w = append(w, "("+search+" @@ to_tsquery('simple',"+a.add(q)+"))")
			continue
		}
		pat, word := a.add(likeContains(t)), a.add(t)
		w = append(w, "("+contains(pat)+" OR "+search+" @@ plainto_tsquery('english',"+word+"))")
	}
	for _, t := range p.phrases {
		w = append(w, "("+contains(a.add(likeContains(t)))+")")
	}
	for _, t := range p.not {
		pat := a.add(likeContains(t))
		w = append(w, "NOT (m.body ILIKE "+pat+" OR COALESCE((m.props->>'attachments') ILIKE "+pat+",false))")
	}
	if !p.before.IsZero() {
		w = append(w, "m.created_at<"+a.add(p.before))
	}
	if !p.after.IsZero() {
		w = append(w, "m.created_at>="+a.add(p.after))
	}
	for _, h := range p.has {
		switch h {
		case "file", "files":
			w = append(w, "EXISTS(SELECT 1 FROM files f WHERE f.message_id=m.id AND f.deleted_at IS NULL)")
		case "link", "links":
			w = append(w, "(m.body ILIKE '%http://%' OR m.body ILIKE '%https://%')")
		case "pin", "pins":
			w = append(w, "m.pinned_at IS NOT NULL")
		case "reaction", "reactions":
			w = append(w, "EXISTS(SELECT 1 FROM reactions r WHERE r.message_id=m.id)")
		default:
			w = append(w, "false")
		}
	}
	for _, v := range p.is {
		switch v {
		case "thread":
			w = append(w, "(m.root_id IS NOT NULL OR m.reply_count>0)")
		case "saved":
			w = append(w, "m.id IN (SELECT message_id FROM saved_messages WHERE user_id="+a.add(user)+")")
		case "decision", "answer":
			w = append(w, "m.props ? 'mark' AND m.props->'mark'->>'kind'="+a.add(v))
		case "answered":
			w = append(w, "m.props ? 'answered'")
		case "unread":
			w = append(w, "EXISTS(SELECT 1 FROM channel_members cm WHERE cm.channel_id=m.channel_id AND cm.user_id="+a.add(user)+" AND m.seq>cm.last_read_seq)")
		default:
			w = append(w, "false")
		}
	}
	return strings.Join(w, " AND ")
}

type searchHit struct {
	Message core.Message `json:"message"`
	Channel chanRef      `json:"channel"`
	Snippet string       `json:"snippet"`
}
type searchFile struct {
	File      core.File `json:"file"`
	MessageID core.ID   `json:"messageId"`
	ChannelID core.ID   `json:"channelId"`
	UserID    core.ID   `json:"userId"`
	CreatedAt time.Time `json:"createdAt"`
}
type searchPageHit struct {
	ID        core.ID `json:"id"`
	ChannelID core.ID `json:"channelId"`
	Title     string  `json:"title"`
	Snippet   string  `json:"snippet"`
}
type searchResult struct {
	Messages   []searchHit     `json:"messages"`
	Files      []searchFile    `json:"files"`
	Pages      []searchPageHit `json:"pages"`
	Users      []core.WireUser `json:"users"`
	NextCursor string          `json:"nextCursor"`
	TookMs     int64           `json:"tookMs"`
}

func registerSearch(s *messages) {
	// A search may run for seconds on a big history. Taking turns keeps connections free for everything else.
	slots := make(chan struct{}, max(2, int(s.app.Cfg.DBMaxConns)/4))
	s.app.Handle("GET /api/v1/search", func(c *core.Ctx) error {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
			return s.search(c)
		case <-time.After(5 * time.Second):
			return core.Unavailable("Many searches are running. Try again in a moment.")
		case <-c.Context().Done():
			return c.Context().Err()
		}
	}, core.Rate(120))
}

// window ranks a batch of the newest matches below upto and returns the requested page of them. next is the cursor for
// what follows: further down the same batch, or the batch of older matches.
func (s *messages) window(ctx context.Context, p *searchQuery, user core.ID, channels, from []core.ID, upto int64, offset int) (ids []core.ID, next string, err error) {
	run := func(floor int64) ([]core.ID, int, int64, error) {
		a := &sqlArgs{}
		// A range of sequence numbers is read in order; otherwise "seq+0" keeps the planner off the sequence index,
		// so the word indexes do the selecting.
		where, order := "", "m.seq+0"
		if floor > 0 {
			where, order = p.conditions(a, user, channels, from, false)+" AND m.seq>="+a.add(floor), "m.seq"
		} else {
			where = p.conditions(a, user, channels, from, true)
		}
		inner := "SELECT m.id,m.seq,m.created_at,m.body,m.search FROM messages m WHERE " + where + " AND m.seq<" + a.add(upto) + " ORDER BY " + order + " DESC LIMIT " + a.add(searchWindow)
		score := "0"
		if words := append(append([]string{}, p.terms...), p.phrases...); len(words) > 0 {
			joined := strings.Join(words, " ")
			score = "ts_rank(c.search,plainto_tsquery('english'," + a.add(joined) + ")) + CASE WHEN c.body ILIKE " + a.add(likeContains(joined)) + " THEN 0.5 ELSE 0 END"
		}
		// Relevance, weighted by age: a month-old hit counts about half as much as today's.
		sql := `WITH c AS MATERIALIZED (` + inner + `), r AS (SELECT c.id,c.seq,(0.2+` + score + `)*(0.3+1/(1+extract(epoch FROM now()-c.created_at)/2592000)) s FROM c),
			t AS (SELECT count(*) n, min(seq) low FROM c)
			SELECT r.id,t.n,t.low FROM t LEFT JOIN LATERAL (SELECT id,seq,s FROM r ORDER BY s DESC, seq DESC LIMIT ` + a.add(searchPage) + ` OFFSET ` + a.add(offset) + `) r ON true ORDER BY r.s DESC, r.seq DESC`
		rows, err := s.app.DB.Query(ctx, sql, a.list...)
		if err != nil {
			return nil, 0, 0, err
		}
		var out []core.ID
		var id core.ID
		var n int
		var low *int64
		var lowest int64
		_, err = pgx.ForEachRow(rows, []any{&id, &n, &low}, func() error {
			if !id.IsZero() {
				out = append(out, id)
			}
			if low != nil {
				lowest = *low
			}
			return nil
		})
		return out, n, lowest, err
	}
	// The recent range starts below the newest message the date filter allows.
	hint := upto
	if !p.before.IsZero() {
		err := s.app.DB.QueryRow(ctx, `SELECT seq FROM messages WHERE created_at<$1 ORDER BY created_at DESC LIMIT 1`, p.before).Scan(&hint)
		if core.IsNoRows(err) {
			return nil, "", nil
		}
		if err != nil {
			return nil, "", err
		}
	}
	floor := max(1, min(hint, upto)-recentSpan)
	ids, n, low, err := run(floor)
	if err != nil {
		return nil, "", err
	}
	older := int64(0) // where the next batch starts
	switch {
	case n == searchWindow:
		older = low
	case n >= recentEnough:
		older = floor
	default: // few recent matches: ask the indexes for everything
		if ids, n, low, err = run(0); err != nil {
			return nil, "", err
		}
		if n == searchWindow {
			older = low
		}
	}
	switch {
	case offset+len(ids) < n:
		next = itoa(upto) + ":" + strconv.Itoa(offset+len(ids))
	case older > 1:
		next = itoa(older) + ":0"
	}
	return ids, next, nil
}

func (s *messages) search(c *core.Ctx) error {
	start := time.Now()
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()
	u := c.User
	loc, err := time.LoadLocation(u.Timezone)
	if err != nil {
		loc = time.UTC
	}
	q := c.Query("q")
	if len(q) > 500 {
		return core.BadRequest("That search is too long. Use fewer words.")
	}
	p := parseSearch(q, loc)
	out := searchResult{Messages: []searchHit{}, Files: []searchFile{}, Pages: []searchPageHit{}, Users: []core.WireUser{}}
	done := func() error {
		out.TookMs = time.Since(start).Milliseconds()
		return c.OK(out)
	}
	if p.nothing || len(p.terms)+len(p.phrases)+len(p.from)+len(p.in)+len(p.has)+len(p.is) == 0 && p.before.IsZero() && p.after.IsZero() {
		return done()
	}
	chans, ids, err := readable(ctx, s.app.DB, u)
	if err != nil {
		return err
	}
	if team := c.QueryID("teamId"); !team.IsZero() {
		ids = ids[:0]
		for id, ch := range chans {
			if ch.TeamID.IsZero() || ch.inTeam(team) {
				ids = append(ids, id)
			}
		}
	}
	var from []core.ID
	if len(p.from) > 0 {
		names := append([]string{}, p.from...)
		for i, n := range names {
			if n == "me" {
				names[i] = u.Username
			}
		}
		if from, err = collectIDs(ctx, s.app.DB, `SELECT id FROM users WHERE username=ANY($1)`, names); err != nil {
			return err
		}
		if len(from) == 0 {
			return done()
		}
	}
	if len(p.in) > 0 {
		// in:channel-slug, or in:@person for the direct message with them.
		var keep, direct []core.ID
		var partners []string
		for _, n := range p.in {
			if name, ok := strings.CutPrefix(n, "@"); ok {
				partners = append(partners, name)
			}
		}
		if len(partners) > 0 {
			if direct, err = collectIDs(ctx, s.app.DB, `SELECT c.id FROM channels c JOIN channel_members m ON m.channel_id=c.id JOIN users x ON x.id=m.user_id
				WHERE c.kind='dm' AND c.id=ANY($1) AND x.username=ANY($2) AND x.id<>$3`, ids, partners, u.ID); err != nil {
				return err
			}
		}
		keep = direct
		for _, id := range ids {
			ch := chans[id]
			for _, n := range p.in {
				if !ch.TeamID.IsZero() && (strings.EqualFold(ch.Slug, n) || strings.EqualFold(ch.Name, n)) {
					keep = append(keep, id)
					break
				}
			}
		}
		ids = keep
		if len(ids) == 0 {
			return done()
		}
	}

	upto, offset := int64(0), 0
	cursor := c.Query("cursor")
	if a, b, ok := strings.Cut(cursor, ":"); ok {
		upto, _ = strconv.ParseInt(a, 10, 64)
		offset, _ = strconv.Atoi(b)
		offset = min(max(offset, 0), searchWindow)
	}
	if upto <= 0 {
		if err := s.app.DB.QueryRow(ctx, `SELECT COALESCE(max(seq),0)+1 FROM messages`).Scan(&upto); err != nil {
			return err
		}
	}
	terms := append(append([]string{}, p.terms...), p.phrases...)
	hits, next, err := s.window(ctx, &p, u.ID, ids, from, upto, offset)
	if err != nil {
		return err
	}
	out.NextCursor = next
	ms, err := queryMsgs(ctx, s.app.DB, `SELECT `+msgCols+` FROM unnest($1::uuid[]) WITH ORDINALITY x(id,n) JOIN messages m ON m.id=x.id ORDER BY x.n`, hits)
	if err != nil {
		return err
	}
	if err := hydrate(ctx, s.app.DB, u.ID, ms); err != nil {
		return err
	}
	rf, err := refs(ctx, s.app.DB, u.ID, chans, ms)
	if err != nil {
		return err
	}
	for _, m := range ms {
		text := m.Body
		if !containsAny(text, terms) {
			if a := attachmentText(m); a != "" && (text == "" || containsAny(a, terms)) {
				text = a
			}
		}
		out.Messages = append(out.Messages, searchHit{*m, rf[m.ChannelID], highlight(text, terms)})
	}

	// Files, pages and people come with the first page only.
	if cursor == "" && len(terms) > 0 {
		if err := s.searchOther(ctx, u, &p, terms, ids, from, &out); err != nil {
			return err
		}
	}
	return done()
}

func containsAny(s string, terms []string) bool {
	low := strings.ToLower(s)
	for _, t := range terms {
		if strings.Contains(low, strings.ToLower(t)) {
			return true
		}
	}
	return false
}

func (s *messages) searchOther(ctx context.Context, u *core.User, p *searchQuery, terms []string, channels, from []core.ID, out *searchResult) error {
	patterns := make([]string, len(terms))
	for i, t := range terms {
		patterns[i] = likeContains(t)
	}
	// Files by name. Operators about message state do not apply to files, pages or people, so they are left out then.
	if len(p.has)+len(p.is)+len(p.not) == 0 {
		a := &sqlArgs{}
		w := "f.name ILIKE ALL(" + a.add(patterns) + ") AND f.deleted_at IS NULL AND m.deleted_at IS NULL AND m.burn_seconds IS NULL AND m.channel_id=ANY(" + a.add(channels) + ")"
		if len(from) > 0 {
			w += " AND m.user_id=ANY(" + a.add(from) + ")"
		}
		if !p.before.IsZero() {
			w += " AND m.created_at<" + a.add(p.before)
		}
		if !p.after.IsZero() {
			w += " AND m.created_at>=" + a.add(p.after)
		}
		rows, err := s.app.DB.Query(ctx, `SELECT f.id,f.name,f.mime,f.size,f.width,f.height,f.has_thumb,m.id,m.channel_id,m.user_id,m.created_at
			FROM files f JOIN messages m ON m.id=f.message_id WHERE `+w+` ORDER BY m.seq DESC LIMIT 10`, a.list...)
		if err != nil {
			return err
		}
		var f searchFile
		if _, err := pgx.ForEachRow(rows, []any{&f.File.ID, &f.File.Name, &f.File.Mime, &f.File.Size, &f.File.Width, &f.File.Height, &f.File.HasThumb, &f.MessageID, &f.ChannelID, &f.UserID, &f.CreatedAt}, func() error {
			out.Files = append(out.Files, f)
			f = searchFile{}
			return nil
		}); err != nil {
			return err
		}
	}
	if len(p.from)+len(p.has)+len(p.is)+len(p.not) > 0 || !p.before.IsZero() || !p.after.IsZero() {
		return nil
	}
	rows, err := s.app.DB.Query(ctx, `SELECT id,channel_id,title,body_text FROM pages WHERE archived_at IS NULL AND channel_id=ANY($1)
		AND (search @@ websearch_to_tsquery('english',$2) OR (title || ' ' || body_text) ILIKE ALL($3)) ORDER BY title ILIKE ALL($3) DESC, updated_at DESC LIMIT 10`, channels, strings.Join(terms, " "), patterns)
	if err != nil {
		return err
	}
	var pg searchPageHit
	var body string
	if _, err := pgx.ForEachRow(rows, []any{&pg.ID, &pg.ChannelID, &pg.Title, &body}, func() error {
		pg.Snippet = highlight(body, terms)
		out.Pages = append(out.Pages, pg)
		return nil
	}); err != nil {
		return err
	}
	if len(p.in) > 0 {
		return nil
	}
	// Guests find only people they share a channel with.
	people, err := collectIDs(ctx, s.app.DB, `SELECT id FROM users u WHERE (username || ' ' || display_name || ' ' || email) ILIKE ALL($1) AND deactivated_at IS NULL
		AND (NOT $2 OR EXISTS(SELECT 1 FROM channel_members a JOIN channel_members b ON a.channel_id=b.channel_id WHERE a.user_id=$3 AND b.user_id=u.id)) ORDER BY username LIMIT 8`, patterns, u.IsGuest, u.ID)
	if err != nil || len(people) == 0 {
		return err
	}
	out.Users, err = s.app.WireUsers(ctx, people...)
	return err
}
