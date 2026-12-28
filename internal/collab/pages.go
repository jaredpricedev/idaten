package collab

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"muster/internal/core"
	"muster/internal/ws"

	"github.com/jackc/pgx/v5"
)

const (
	maxUpdate    = 512 << 10
	maxSnapshot  = 2900 << 10 // base64 of this still fits the 4 MB request limit
	maxText      = 1 << 20
	inlineUpdate = 32 << 10 // larger updates are announced without their bytes, to keep the event log small
	maxAwareness = 6 << 10
	maxPending   = 16 << 20 // stored updates of one page before it must be compacted; opening the page loads them all
)

// Page is the wire shape; keep in step with web/src/api/types.ts.
type Page struct {
	ID          core.ID   `json:"id"`
	ChannelID   core.ID   `json:"channelId"`
	ParentID    core.ID   `json:"parentId"`
	Title       string    `json:"title"`
	Emoji       string    `json:"emoji"`
	CreatorID   core.ID   `json:"creatorId"`
	UpdatedBy   core.ID   `json:"updatedBy"`
	Position    float64   `json:"position"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
	CanEdit     bool      `json:"canEdit"`
	InitialText *string   `json:"initialText,omitempty"`
}

const pageCols = `p.id,p.channel_id,p.parent_id,p.title,p.emoji,p.creator_id,p.updated_by,p.position,p.created_at,p.updated_at`

func (p *Page) dest() []any {
	return []any{&p.ID, &p.ChannelID, &p.ParentID, &p.Title, &p.Emoji, &p.CreatorID, &p.UpdatedBy, &p.Position, &p.CreatedAt, &p.UpdatedAt}
}

type rowQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func loadPage(ctx context.Context, q rowQuerier, id core.ID, suffix string) (*Page, error) {
	p := &Page{}
	err := q.QueryRow(ctx, `SELECT `+pageCols+` FROM pages p WHERE p.id=$1 AND p.archived_at IS NULL`+suffix, id).Scan(p.dest()...)
	if core.IsNoRows(err) {
		return nil, core.NotFound("That page")
	}
	p.CreatedAt, p.UpdatedAt = p.CreatedAt.UTC(), p.UpdatedAt.UTC()
	return p, err
}

// page returns the page in the URL if the caller may read it, and with edit, if they may also change it.
func (s *svc) page(c *core.Ctx, edit bool) (*Page, *core.ChannelAccess, error) {
	id, err := c.ParamID("id")
	if err != nil {
		return nil, nil, err
	}
	p, err := loadPage(c.Context(), s.app.DB, id, "")
	if err != nil {
		return nil, nil, err
	}
	x, err := s.app.CanRead(c.Context(), c.User, p.ChannelID)
	if err != nil {
		return nil, nil, core.NotFound("That page")
	}
	if edit {
		if x, err = s.app.CanPost(c.Context(), c.User, p.ChannelID); err != nil {
			return nil, nil, err
		}
	}
	p.CanEdit = x.CanPost
	return p, x, nil
}

// broadcast is the page as sent to a whole channel: canEdit can only reflect what every member may do.
func broadcast(p Page, ch *core.Channel) map[string]any {
	p.CanEdit, p.InitialText = ch.Posting == "everyone" && ch.ArchivedAt == nil, nil
	return map[string]any{"page": p}
}

func (s *svc) pageRoutes() {
	a := s.app
	a.Handle("GET /api/v1/channels/{id}/pages", s.listPages)
	a.Handle("POST /api/v1/channels/{id}/pages", s.createPage, core.Rate(60))
	a.Handle("GET /api/v1/pages/{id}", func(c *core.Ctx) error {
		p, _, err := s.page(c, false)
		if err != nil {
			return err
		}
		return c.OK(p)
	})
	a.Handle("PATCH /api/v1/pages/{id}", s.patchPage)
	a.Handle("DELETE /api/v1/pages/{id}", s.deletePage)
	a.Handle("GET /api/v1/pages/{id}/state", s.pageState)
	a.Handle("POST /api/v1/pages/{id}/updates", s.postUpdate, core.Rate(900))
	a.Handle("POST /api/v1/pages/{id}/compact", s.compact, core.Rate(30))
	a.Handle("GET /api/v1/pages/{id}/versions", s.listVersions)
	a.Handle("POST /api/v1/pages/{id}/versions", s.saveVersion, core.Rate(30))
	a.Handle("GET /api/v1/pages/{id}/versions/{vid}", s.getVersion)
	a.OnSocket("page.awareness", s.awareness)
}

func (s *svc) listPages(c *core.Ctx) error {
	ch, err := c.ParamID("id")
	if err != nil {
		return err
	}
	x, err := s.app.CanRead(c.Context(), c.User, ch)
	if err != nil {
		return err
	}
	rows, err := s.app.DB.Query(c.Context(), `SELECT `+pageCols+` FROM pages p WHERE p.channel_id=$1 AND p.archived_at IS NULL ORDER BY p.position,p.title,p.id`, ch)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (p Page, err error) {
		err = r.Scan(p.dest()...)
		p.CreatedAt, p.UpdatedAt, p.CanEdit = p.CreatedAt.UTC(), p.UpdatedAt.UTC(), x.CanPost
		return
	})
	if err != nil {
		return err
	}
	return c.OK(map[string]any{"items": items, "nextCursor": ""})
}

func (s *svc) createPage(c *core.Ctx) error {
	ch, err := c.ParamID("id")
	if err != nil {
		return err
	}
	x, err := s.app.CanPost(c.Context(), c.User, ch)
	if err != nil {
		return err
	}
	var in struct {
		Title    string  `json:"title"`
		ParentID core.ID `json:"parentId"`
		Template string  `json:"template"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	if in.Template == "" {
		in.Template = "blank"
	}
	tpl, ok := templates[in.Template]
	if !ok {
		return core.Invalid("template", "Choose one of: blank, meeting, runbook, incident-review, decision.")
	}
	title, err := cleanTitle(in.Title, tpl.title)
	if err != nil {
		return err
	}
	ctx := c.Context()
	var p *Page
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		if err := lock(ctx, tx, "pages", ch); err != nil {
			return err
		}
		if !in.ParentID.IsZero() {
			if err := checkParent(ctx, tx, ch, core.ID{}, in.ParentID); err != nil {
				return err
			}
		}
		id := core.NewID()
		if _, err := tx.Exec(ctx, `INSERT INTO pages(id,channel_id,parent_id,title,creator_id,updated_by,position)
			VALUES($1,$2,$3,$4,$5,$5,(SELECT COALESCE(max(position),0)+1 FROM pages WHERE channel_id=$2 AND parent_id IS NOT DISTINCT FROM $3 AND archived_at IS NULL))`,
			id, ch, in.ParentID, title, c.User.ID); err != nil {
			return err
		}
		if p, err = loadPage(ctx, tx, id, ""); err != nil {
			return err
		}
		return tx.Emit(ctx, core.ToChannel(ch), "page.changed", broadcast(*p, &x.Channel))
	})
	if err != nil {
		return err
	}
	p.CanEdit, p.InitialText = true, &tpl.text
	return c.OK(p)
}

// checkParent refuses a parent in another channel, and one that is the page itself or below it.
func checkParent(ctx context.Context, tx *core.Tx, ch, page, parent core.ID) error {
	var found, cycle bool
	err := tx.QueryRow(ctx, `WITH RECURSIVE up AS (
		SELECT id,parent_id FROM pages WHERE id=$1 AND channel_id=$2 AND archived_at IS NULL
		UNION SELECT p.id,p.parent_id FROM pages p JOIN up ON p.id=up.parent_id)
		SELECT EXISTS(SELECT 1 FROM up), EXISTS(SELECT 1 FROM up WHERE id=$3)`, parent, ch, page).Scan(&found, &cycle)
	switch {
	case err != nil:
		return err
	case !found:
		return core.Invalid("parentId", "The parent page was not found in this channel.")
	case cycle:
		return core.Invalid("parentId", "A page cannot be moved under itself or one of its own subpages.")
	}
	return nil
}

func (s *svc) patchPage(c *core.Ctx) error {
	p, x, err := s.page(c, true)
	if err != nil {
		return err
	}
	var in struct {
		Title    *string         `json:"title"`
		Emoji    *string         `json:"emoji"`
		ParentID json.RawMessage `json:"parentId"` // absent: keep; null: move to the top level
		Position *float64        `json:"position"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	if in.Title != nil {
		t, err := cleanTitle(*in.Title, "Untitled")
		if err != nil {
			return err
		}
		in.Title = &t
	}
	if in.Emoji != nil && utf8.RuneCountInString(*in.Emoji) > 16 {
		return core.Invalid("emoji", "Use a single emoji.")
	}
	var parent core.ID
	if in.ParentID != nil {
		if err := json.Unmarshal(in.ParentID, &parent); err != nil {
			return core.Invalid("parentId", "parentId must be a page id or null.")
		}
	}
	ctx := c.Context()
	var out *Page
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		if err := lock(ctx, tx, "pages", p.ChannelID); err != nil {
			return err
		}
		if !parent.IsZero() {
			if err := checkParent(ctx, tx, p.ChannelID, p.ID, parent); err != nil {
				return err
			}
		}
		tag, err := tx.Exec(ctx, `UPDATE pages SET title=COALESCE($2,title), emoji=COALESCE($3,emoji), position=COALESCE($4,position),
			parent_id=CASE WHEN $5 THEN $6 ELSE parent_id END, updated_by=$7, updated_at=now() WHERE id=$1 AND archived_at IS NULL`,
			p.ID, in.Title, in.Emoji, in.Position, in.ParentID != nil, parent, c.User.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return core.NotFound("That page")
		}
		if out, err = loadPage(ctx, tx, p.ID, ""); err != nil {
			return err
		}
		return tx.Emit(ctx, core.ToChannel(p.ChannelID), "page.changed", broadcast(*out, &x.Channel))
	})
	if err != nil {
		return err
	}
	out.CanEdit = true
	return c.OK(out)
}

// deletePage archives the page. Its subpages move up one level so nothing disappears with it.
func (s *svc) deletePage(c *core.Ctx) error {
	p, x, err := s.page(c, true)
	if err != nil {
		return err
	}
	ctx := c.Context()
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		if err := lock(ctx, tx, "pages", p.ChannelID); err != nil {
			return err
		}
		var parent core.ID
		err := tx.QueryRow(ctx, `UPDATE pages SET archived_at=now(), updated_by=$2 WHERE id=$1 AND archived_at IS NULL RETURNING parent_id`, p.ID, c.User.ID).Scan(&parent)
		if core.IsNoRows(err) {
			return core.NotFound("That page")
		}
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `UPDATE pages p SET parent_id=$2, updated_at=now() WHERE p.parent_id=$1 AND p.archived_at IS NULL RETURNING `+pageCols, p.ID, parent)
		if err != nil {
			return err
		}
		moved, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (p Page, err error) { err = r.Scan(p.dest()...); return })
		if err != nil {
			return err
		}
		if err := tx.Emit(ctx, core.ToChannel(p.ChannelID), "page.deleted", map[string]any{"id": p.ID, "channelId": p.ChannelID}); err != nil {
			return err
		}
		for _, m := range moved {
			if err := tx.Emit(ctx, core.ToChannel(p.ChannelID), "page.changed", broadcast(m, &x.Channel)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.app.Audit(c, "page.delete", "page", p.ID.String(), map[string]any{"channelId": p.ChannelID.String(), "title": p.Title}, "")
	return c.NoContent()
}

// pageState returns the update log, or with ?after=<id> only what is newer than the caller already has.
func (s *svc) pageState(c *core.Ctx) error {
	p, _, err := s.page(c, false)
	if err != nil {
		return err
	}
	last := int64(c.QueryInt("after", 0, 1<<62))
	rows, err := s.app.DB.Query(c.Context(), `SELECT id,data FROM page_updates WHERE page_id=$1 AND id>$2 ORDER BY id`, p.ID, last)
	if err != nil {
		return err
	}
	updates := [][]byte{}
	var id int64
	var data []byte
	if _, err := pgx.ForEachRow(rows, []any{&id, &data}, func() error {
		updates, last = append(updates, append([]byte(nil), data...)), id
		return nil
	}); err != nil {
		return err
	}
	return c.OK(map[string]any{"updates": updates, "lastId": last})
}

// autoVersion keeps the state from before this write, at most once every 10 minutes of editing.
// The caller holds the page row lock.
const autoVersion = `INSERT INTO page_versions(id,page_id,user_id,title,body_text,state)
	SELECT $1,p.id,p.updated_by,p.title,p.body_text,(SELECT string_agg(int4send(length(data))||data, ''::bytea ORDER BY id) FROM page_updates WHERE page_id=p.id)
	FROM pages p, LATERAL (SELECT max(created_at) AS at FROM page_versions WHERE page_id=p.id) v
	WHERE p.id=$2 AND COALESCE(v.at,p.created_at) <= now() - interval '10 minutes'
	AND EXISTS(SELECT 1 FROM page_updates u WHERE u.page_id=p.id AND u.created_at > COALESCE(v.at,'-infinity'::timestamptz))`

func (s *svc) postUpdate(c *core.Ctx) error {
	p, x, err := s.page(c, true)
	if err != nil {
		return err
	}
	var in struct {
		Update []byte  `json:"update"`
		Text   *string `json:"text"`
		Title  *string `json:"title"`
		ConnID string  `json:"connId"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	switch {
	case len(in.Update) == 0:
		return core.Invalid("update", "The update is empty.")
	case len(in.Update) > maxUpdate:
		return core.Invalid("update", "This change is too large to save in one step (over 512 KB). Paste it in smaller pieces.")
	case len(in.ConnID) > 36:
		return core.Invalid("connId", "connId is not valid.")
	}
	if in.Text != nil {
		t := cleanText(*in.Text)
		in.Text = &t
	}
	if in.Title != nil {
		if strings.TrimSpace(*in.Title) == "" {
			in.Title = nil
		} else {
			t, err := cleanTitle(*in.Title, "")
			if err != nil {
				return err
			}
			in.Title = &t
		}
	}
	ctx := c.Context()
	var id int64
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		// The row lock makes update ids of one page commit in order, which lastId and compaction rely on.
		before, err := loadPage(ctx, tx, p.ID, ` FOR NO KEY UPDATE`)
		if err != nil {
			return err
		}
		var full bool
		if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(length(data)),0)+$2>$3 FROM page_updates WHERE page_id=$1`, p.ID, len(in.Update), maxPending).Scan(&full); err != nil {
			return err
		}
		if full {
			return core.Conflict("This page has too many unmerged changes. Reload it, then try again. If that does not help, split it into smaller pages.")
		}
		if _, err := tx.Exec(ctx, autoVersion, core.NewID(), p.ID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO page_updates(page_id,user_id,data) VALUES($1,$2,$3) RETURNING id`, p.ID, c.User.ID, in.Update).Scan(&id); err != nil {
			return err
		}
		after := *before
		if err := tx.QueryRow(ctx, `UPDATE pages p SET body_text=COALESCE($2,body_text), title=COALESCE($3,title), updated_by=$4, updated_at=now() WHERE id=$1 RETURNING `+pageCols,
			p.ID, in.Text, in.Title, c.User.ID).Scan(after.dest()...); err != nil {
			return err
		}
		ev := map[string]any{"pageId": p.ID, "id": id, "connId": in.ConnID}
		if len(in.Update) <= inlineUpdate {
			ev["update"] = base64.StdEncoding.EncodeToString(in.Update)
		}
		if err := tx.Emit(ctx, core.ToChannel(p.ChannelID), "page.update", ev); err != nil {
			return err
		}
		// Sidebars need to know about a new title or editor, not about every keystroke.
		if after.Title != before.Title || after.UpdatedBy != before.UpdatedBy || after.UpdatedAt.Sub(before.UpdatedAt) > time.Minute {
			return tx.Emit(ctx, core.ToChannel(p.ChannelID), "page.changed", broadcast(after, &x.Channel))
		}
		return nil
	})
	if err != nil {
		return err
	}
	return c.OK(map[string]any{"id": id})
}

// compact replaces every update up to upTo with one snapshot. The snapshot takes the id upTo, so updates that
// arrived meanwhile stay after it and a client that already has upTo does not fetch it again.
func (s *svc) compact(c *core.Ctx) error {
	p, _, err := s.page(c, true)
	if err != nil {
		return err
	}
	var in struct {
		State []byte `json:"state"`
		UpTo  int64  `json:"upTo"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	if len(in.State) == 0 || len(in.State) > maxSnapshot {
		return core.Invalid("state", "The snapshot must be between 1 byte and 2.9 MB.")
	}
	ctx := c.Context()
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		if _, err := loadPage(ctx, tx, p.ID, ` FOR NO KEY UPDATE`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, autoVersion, core.NewID(), p.ID); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE page_updates SET data=$3, snapshot=true, user_id=$4 WHERE page_id=$1 AND id=$2`, p.ID, in.UpTo, in.State, c.User.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return core.Conflict("The page was compacted by someone else. Load its state again.")
		}
		_, err = tx.Exec(ctx, `DELETE FROM page_updates WHERE page_id=$1 AND id<$2`, p.ID, in.UpTo)
		return err
	})
	if err != nil {
		return err
	}
	return c.NoContent()
}

type version struct {
	ID        core.ID   `json:"id"`
	Title     string    `json:"title"`
	UserID    core.ID   `json:"userId"`
	CreatedAt time.Time `json:"createdAt"`
}

func (s *svc) listVersions(c *core.Ctx) error {
	p, _, err := s.page(c, false)
	if err != nil {
		return err
	}
	rows, err := s.app.DB.Query(c.Context(), `SELECT id,title,user_id,created_at FROM page_versions WHERE page_id=$1 ORDER BY created_at DESC,id DESC LIMIT 200`, p.ID)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (v version, err error) {
		err = r.Scan(&v.ID, &v.Title, &v.UserID, &v.CreatedAt)
		v.CreatedAt = v.CreatedAt.UTC()
		return
	})
	if err != nil {
		return err
	}
	return c.OK(map[string]any{"items": items, "nextCursor": ""})
}

func (s *svc) saveVersion(c *core.Ctx) error {
	p, _, err := s.page(c, true)
	if err != nil {
		return err
	}
	ctx := c.Context()
	v := version{ID: core.NewID(), UserID: c.User.ID}
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		if _, err := loadPage(ctx, tx, p.ID, ` FOR NO KEY UPDATE`); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO page_versions(id,page_id,user_id,title,body_text,state)
			SELECT $1,p.id,$3,p.title,p.body_text,COALESCE((SELECT string_agg(int4send(length(data))||data, ''::bytea ORDER BY id) FROM page_updates WHERE page_id=p.id),''::bytea)
			FROM pages p WHERE p.id=$2 RETURNING title,created_at`, v.ID, p.ID, c.User.ID).Scan(&v.Title, &v.CreatedAt)
	})
	if err != nil {
		return err
	}
	v.CreatedAt = v.CreatedAt.UTC()
	return c.OK(v)
}

// getVersion returns the Yjs updates that make up a version. The server never merges them.
func (s *svc) getVersion(c *core.Ctx) error {
	p, _, err := s.page(c, false)
	if err != nil {
		return err
	}
	vid, err := c.ParamID("vid")
	if err != nil {
		return err
	}
	var state []byte
	var text string
	err = s.app.DB.QueryRow(c.Context(), `SELECT state,body_text FROM page_versions WHERE id=$1 AND page_id=$2`, vid, p.ID).Scan(&state, &text)
	if core.IsNoRows(err) {
		return core.NotFound("That version")
	}
	if err != nil {
		return err
	}
	updates := unframe(state)
	out := map[string]any{"updates": updates, "text": text, "state": ""}
	if len(updates) == 1 {
		out["state"] = updates[0]
	}
	return c.OK(out)
}

// unframe splits the stored form of a version: each update preceded by its length in 4 bytes.
func unframe(b []byte) [][]byte {
	out := [][]byte{}
	for len(b) >= 4 {
		n := int(binary.BigEndian.Uint32(b))
		if n < 0 || n > len(b)-4 {
			break
		}
		out, b = append(out, b[4:4+n]), b[4+n:]
	}
	return out
}

type awareKey struct{ user, page core.ID }
type awareEntry struct {
	channel core.ID // zero: no access
	until   time.Time
}

// awareChannel says which channel a page's cursors go to, or zero if the user may not read it.
func (s *svc) awareChannel(ctx context.Context, user, page core.ID) core.ID {
	k := awareKey{user, page}
	s.mu.Lock()
	e, ok := s.aware[k]
	s.mu.Unlock()
	if ok && time.Now().Before(e.until) {
		return e.channel
	}
	e = awareEntry{until: time.Now().Add(awareTTL)}
	if u, err := s.app.UserByID(ctx, user); err == nil { // fresh attributes: access rules may have changed
		if p, err := loadPage(ctx, s.app.DB, page, ""); err == nil {
			if _, err := s.app.CanRead(ctx, u, p.ChannelID); err == nil {
				e.channel = p.ChannelID
			}
		}
	}
	s.mu.Lock()
	if len(s.aware) > 10000 {
		clear(s.aware)
	}
	s.aware[k] = e
	s.mu.Unlock()
	return e.channel
}

// awareness relays cursor positions and selections; nothing is stored.
func (s *svc) awareness(ctx context.Context, u *core.User, connID string, data []byte) {
	var in struct {
		PageID core.ID `json:"pageId"`
		Data   string  `json:"data"`
	}
	if json.Unmarshal(data, &in) != nil || in.PageID.IsZero() || in.Data == "" || len(in.Data) > maxAwareness {
		return
	}
	ch := s.awareChannel(ctx, u.ID, in.PageID)
	if ch.IsZero() {
		return
	}
	if err := ws.Ephemeral(ctx, s.app, core.ToChannel(ch), "page.awareness", map[string]any{"pageId": in.PageID, "connId": connID, "userId": u.ID, "data": in.Data}); err != nil {
		s.app.Log.Warn("page awareness not sent", "err", err)
	}
}

func cleanTitle(t, fallback string) (string, error) {
	t = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(t, "")))
	if t == "" {
		return fallback, nil
	}
	if utf8.RuneCountInString(t) > 200 {
		return "", core.Invalid("title", "Keep the title to 200 characters.")
	}
	return t, nil
}

// cleanText is the searchable copy of a page: valid UTF-8 without control characters, at most 1 MB.
func cleanText(t string) string {
	t = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, strings.ToValidUTF8(t, ""))
	if len(t) > maxText {
		n := maxText
		for !utf8.RuneStart(t[n]) {
			n--
		}
		t = t[:n]
	}
	return t
}
