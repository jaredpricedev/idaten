package chat

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"idaten/internal/core"
)

type section struct {
	ID         core.ID   `json:"id"`
	Name       string    `json:"name"`
	Position   int       `json:"position"`
	Collapsed  bool      `json:"collapsed"`
	Sort       string    `json:"sort"`
	ChannelIDs []core.ID `json:"channelIds"`
	teamID     core.ID
}

// sections lists a person's sidebar sections, for one team or (zero id) all of them. Ids of channels they have
// since left are dropped.
func sections(ctx context.Context, app *core.App, user, teamID core.ID) ([]section, error) {
	return collect(ctx, app, func(s *section) []any {
		return []any{&s.teamID, &s.ID, &s.Name, &s.Position, &s.Collapsed, &s.Sort, &s.ChannelIDs}
	}, `SELECT s.team_id,s.id,s.name,s.position,s.collapsed,s.sort,
		ARRAY(SELECT x.id FROM unnest(s.channel_ids) WITH ORDINALITY x(id,n) WHERE EXISTS(SELECT 1 FROM channel_members m WHERE m.channel_id=x.id AND m.user_id=s.user_id) ORDER BY x.n)
		FROM sidebar_sections s WHERE s.user_id=$1 AND ($2::uuid IS NULL OR s.team_id=$2) ORDER BY s.team_id, s.position, s.id`, user, teamID)
}

type bookmark struct {
	ID       core.ID `json:"id"`
	Title    string  `json:"title"`
	URL      string  `json:"url"`
	FileID   core.ID `json:"fileId"`
	Emoji    string  `json:"emoji"`
	Position int     `json:"position"`
}

func bookmarkDest(b *bookmark) []any {
	return []any{&b.ID, &b.Title, &b.URL, &b.FileID, &b.Emoji, &b.Position}
}

const bookmarkCols = `id,title,url,file_id,emoji,position`

// checkBookmark allows only web and mail links, and only files already shared in this channel.
func checkBookmark(ctx context.Context, app *core.App, ch core.ID, b *bookmark) (err error) {
	if b.Title, err = text("title", b.Title, 1, 80); err != nil {
		return err
	}
	if b.Emoji, err = text("emoji", b.Emoji, 0, 66); err != nil {
		return err
	}
	if b.URL, err = text("url", b.URL, 0, 2000); err != nil {
		return err
	}
	if b.URL != "" {
		u, err := url.Parse(b.URL)
		if err != nil || !(u.Scheme == "mailto" || (u.Scheme == "http" || u.Scheme == "https") && u.Host != "") {
			return core.Invalid("url", "Use a link that starts with https://, http:// or mailto:.")
		}
	}
	if !b.FileID.IsZero() {
		var ok bool
		if err := app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM files WHERE id=$1 AND channel_id=$2 AND deleted_at IS NULL)`, b.FileID, ch).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return core.Invalid("fileId", "That file is not in this channel.")
		}
	}
	if (b.URL == "") == b.FileID.IsZero() {
		return core.Invalid("url", "A bookmark needs either a link or a file.")
	}
	return nil
}

func bookmarksChanged(ctx context.Context, tx *core.Tx, ch core.ID) error {
	return tx.Emit(ctx, core.ToChannel(ch), "bookmarks.changed", map[string]any{"channelId": ch})
}

func registerChannelExtras(app *core.App) {
	app.Handle("PUT /api/v1/teams/{id}/sections", putSections)

	app.Handle("GET /api/v1/channels/{id}/bookmarks", func(c *core.Ctx) error {
		x, err := readChannel(c)
		if err != nil {
			return err
		}
		list, err := collect(c.Context(), app, bookmarkDest, `SELECT `+bookmarkCols+` FROM channel_bookmarks WHERE channel_id=$1 ORDER BY position, id`, x.Channel.ID)
		if err != nil {
			return err
		}
		return c.OK(items[bookmark]{Items: list})
	})

	// Whoever may post may keep the channel's bookmarks.
	app.Handle("POST /api/v1/channels/{id}/bookmarks", func(c *core.Ctx) error {
		ctx := c.Context()
		id, err := c.ParamID("id")
		if err != nil {
			return err
		}
		if _, err := app.CanPost(ctx, c.User, id); err != nil {
			return err
		}
		var b bookmark
		if err := c.Bind(&b); err != nil {
			return err
		}
		if err := checkBookmark(ctx, app, id, &b); err != nil {
			return err
		}
		b.ID = core.NewID()
		err = lockedTx(ctx, app, func(tx *core.Tx) error {
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*), COALESCE(max(position)+1,0) FROM channel_bookmarks WHERE channel_id=$1`, id).Scan(&n, &b.Position); err != nil {
				return err
			}
			if n >= 50 {
				return core.Conflict("A channel holds at most 50 bookmarks. Delete one first.")
			}
			if _, err := tx.Exec(ctx, `INSERT INTO channel_bookmarks(id,channel_id,title,url,file_id,emoji,position,creator_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`,
				b.ID, id, b.Title, b.URL, b.FileID, b.Emoji, b.Position, c.User.ID); err != nil {
				return err
			}
			return bookmarksChanged(ctx, tx, id)
		})
		if err != nil {
			return err
		}
		return c.JSON(201, b)
	})

	// load finds a bookmark and checks that the caller may change it, hiding channels they cannot read.
	load := func(c *core.Ctx) (bookmark, core.ID, error) {
		var b bookmark
		var ch core.ID
		id, err := c.ParamID("id")
		if err != nil {
			return b, ch, err
		}
		err = app.DB.QueryRow(c.Context(), `SELECT channel_id,`+bookmarkCols+` FROM channel_bookmarks WHERE id=$1`, id).Scan(append([]any{&ch}, bookmarkDest(&b)...)...)
		if core.IsNoRows(err) {
			return b, ch, core.NotFound("That bookmark")
		}
		if err != nil {
			return b, ch, err
		}
		if _, err := app.CanRead(c.Context(), c.User, ch); err != nil {
			return b, ch, core.NotFound("That bookmark")
		}
		_, err = app.CanPost(c.Context(), c.User, ch)
		return b, ch, err
	}
	app.Handle("PATCH /api/v1/bookmarks/{id}", func(c *core.Ctx) error {
		ctx := c.Context()
		b, ch, err := load(c)
		if err != nil {
			return err
		}
		id := b.ID
		if err := c.Bind(&b); err != nil { // fields that are not sent keep their value
			return err
		}
		b.ID = id
		if err := checkBookmark(ctx, app, ch, &b); err != nil {
			return err
		}
		err = lockedTx(ctx, app, func(tx *core.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE channel_bookmarks SET title=$2,url=$3,file_id=$4,emoji=$5,position=$6 WHERE id=$1`, id, b.Title, b.URL, b.FileID, b.Emoji, b.Position); err != nil {
				return err
			}
			return bookmarksChanged(ctx, tx, ch)
		})
		if err != nil {
			return err
		}
		return c.OK(b)
	})
	app.Handle("DELETE /api/v1/bookmarks/{id}", func(c *core.Ctx) error {
		ctx := c.Context()
		b, ch, err := load(c)
		if err != nil {
			return err
		}
		err = lockedTx(ctx, app, func(tx *core.Tx) error {
			if _, err := tx.Exec(ctx, `DELETE FROM channel_bookmarks WHERE id=$1`, b.ID); err != nil {
				return err
			}
			return bookmarksChanged(ctx, tx, ch)
		})
		if err != nil {
			return err
		}
		return c.NoContent()
	})

	app.Handle("GET /api/v1/channels/{id}/files", channelFiles)
	app.Handle("GET /api/v1/channels/{id}/export", exportChannel, core.Rate(6))
}

func putSections(c *core.Ctx) error {
	ctx, app, u := c.Context(), c.App, c.User
	teamID, err := c.ParamID("id")
	if err != nil {
		return err
	}
	if _, err := app.TeamRole(ctx, u, teamID); err != nil {
		return err
	}
	var in struct{ Sections []json.RawMessage }
	if err := c.Bind(&in); err != nil {
		return err
	}
	if len(in.Sections) > 50 {
		return core.Invalid("sections", "Use at most 50 sections.")
	}
	list := make([]section, len(in.Sections))
	for i, raw := range in.Sections {
		var s struct {
			section
			ID string `json:"id"` // a section the interface has just made has no id yet
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			return core.Invalid("sections", "A section is not valid.")
		}
		if s.Sort == "" {
			s.Sort = "manual"
		}
		if !slices.Contains([]string{"manual", "alpha", "recent"}, s.Sort) {
			return core.Invalid("sections", "Sort a section manually, alphabetically or by recent activity.")
		}
		if s.Name, err = text("sections", s.Name, 1, 64); err != nil {
			return err
		}
		if len(s.ChannelIDs) > 1000 {
			return core.Invalid("sections", "A section holds too many channels.")
		}
		list[i] = s.section
		list[i].ID, _ = core.ParseID(s.ID)
		list[i].Position = i
	}
	err = lockedTx(ctx, app, func(tx *core.Tx) error {
		// Only ids that are already the caller's are kept, so nobody can claim or collide with another's.
		rows, err := tx.Query(ctx, `DELETE FROM sidebar_sections WHERE user_id=$1 AND team_id=$2 RETURNING id`, u.ID, teamID)
		if err != nil {
			return err
		}
		old, err := pgx.CollectRows(rows, pgx.RowTo[core.ID])
		if err != nil {
			return err
		}
		mine := map[core.ID]bool{}
		for _, id := range old {
			mine[id] = true
		}
		seen := map[core.ID]bool{}
		for _, s := range list {
			id := s.ID
			if !mine[id] {
				id = core.NewID()
			}
			delete(mine, s.ID)
			ids := []core.ID{}
			for _, ch := range s.ChannelIDs {
				if !seen[ch] { // a channel sits in one section
					seen[ch] = true
					ids = append(ids, ch)
				}
			}
			if _, err := tx.Exec(ctx, `INSERT INTO sidebar_sections(id,user_id,team_id,name,position,collapsed,sort,channel_ids) VALUES($1,$2,$3,$4,$5,$6,$7,
				ARRAY(SELECT x.id FROM unnest($8::uuid[]) WITH ORDINALITY x(id,n) JOIN channel_members m ON m.channel_id=x.id AND m.user_id=$2
				  JOIN channels c ON c.id=x.id WHERE c.team_id=$3 OR $3=ANY(c.shared_team_ids) OR c.team_id IS NULL ORDER BY x.n))`,
				id, u.ID, teamID, s.Name, s.Position, s.Collapsed, s.Sort, ids); err != nil {
				return err
			}
		}
		return tx.Emit(ctx, core.ToUser(u.ID), "sections.changed", map[string]any{"teamId": teamID})
	})
	if err != nil {
		return err
	}
	saved, err := sections(ctx, app, u.ID, teamID)
	if err != nil {
		return err
	}
	return c.OK(map[string]any{"sections": saved})
}

type channelFile struct {
	File      core.File `json:"file"`
	MessageID core.ID   `json:"messageId"`
	ChannelID core.ID   `json:"channelId"`
	UserID    core.ID   `json:"userId"`
	CreatedAt time.Time `json:"createdAt"`
}

// channelFiles lists files on messages that are still visible. Files of burn-on-read messages are never listed.
func channelFiles(c *core.Ctx) error {
	x, err := readChannel(c)
	if err != nil {
		return err
	}
	limit := max(c.QueryInt("limit", 50, 200), 1)
	var before core.ID
	if s := c.Query("cursor"); s != "" {
		if before, err = core.ParseID(s); err != nil {
			return core.Invalid("cursor", "That cursor is not valid.")
		}
	}
	list, err := collect(c.Context(), c.App, func(f *channelFile) []any {
		return []any{&f.File.ID, &f.File.Name, &f.File.Mime, &f.File.Size, &f.File.Width, &f.File.Height, &f.File.HasThumb, &f.MessageID, &f.ChannelID, &f.UserID, &f.CreatedAt}
	}, `SELECT f.id,f.name,f.mime,f.size,f.width,f.height,f.has_thumb,m.id,m.channel_id,m.user_id,f.created_at
		FROM files f JOIN messages m ON m.id=f.message_id
		WHERE f.channel_id=$1 AND m.channel_id=$1 AND f.deleted_at IS NULL AND f.purpose='message' AND m.deleted_at IS NULL
		AND m.burn_seconds IS NULL AND (m.expires_at IS NULL OR m.expires_at>now())
		AND f.name ILIKE $2 AND ($3::uuid IS NULL OR f.id<$3) ORDER BY f.id DESC LIMIT $4`,
		x.Channel.ID, likeContains(c.Query("q")), before, limit+1)
	if err != nil {
		return err
	}
	p := items[channelFile]{Items: list}
	if len(list) > limit {
		p.Items, p.NextCursor = list[:limit], list[limit-1].File.ID.String()
	}
	return c.OK(p)
}

// csvSafe stops a spreadsheet from running a cell as a formula.
func csvSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

type exportRow struct {
	ID        core.ID    `json:"id"`
	Seq       int64      `json:"seq"`
	CreatedAt time.Time  `json:"createdAt"`
	UserID    core.ID    `json:"userId"`
	Username  string     `json:"username"`
	RootID    core.ID    `json:"rootId"`
	Kind      string     `json:"kind"`
	Body      string     `json:"body"`
	EditedAt  *time.Time `json:"editedAt"`
	Files     []string   `json:"files"`
}

// exportChannel sends what a channel admin can see: no deleted or expired messages, no burn-on-read content.
// Exports for legal purposes, which include those, are in the admin area.
func exportChannel(c *core.Ctx) error {
	x, err := manageChannel(c)
	if err != nil {
		return err
	}
	format := c.Query("format")
	if format == "" {
		format = "jsonl"
	}
	if format != "jsonl" && format != "csv" {
		return core.Invalid("format", "Export as jsonl or csv.")
	}
	rows, err := c.App.DB.Query(c.Context(), `SELECT m.id,m.seq,m.created_at,m.user_id,u.username,m.root_id,m.kind,
		CASE WHEN m.burn_seconds IS NULL THEN m.body ELSE '' END, m.edited_at,
		CASE WHEN m.burn_seconds IS NULL THEN ARRAY(SELECT f.name FROM files f WHERE f.message_id=m.id AND f.deleted_at IS NULL ORDER BY f.id) ELSE '{}'::text[] END
		FROM messages m JOIN users u ON u.id=m.user_id
		WHERE m.channel_id=$1 AND m.deleted_at IS NULL AND (m.expires_at IS NULL OR m.expires_at>now()) ORDER BY m.seq`, x.Channel.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	// Written to a file first: a reader who takes the reply slowly must not hold a database connection meanwhile.
	f, err := os.CreateTemp("", "idaten-channel-*")
	if err != nil {
		return err
	}
	defer f.Close()
	os.Remove(f.Name())
	buf := bufio.NewWriter(f)
	c.App.Audit(c, "channel.export", "channel", x.Channel.ID.String(), map[string]any{"format": format}, "")
	enc, w := json.NewEncoder(buf), csv.NewWriter(buf)
	if format == "csv" {
		w.Write([]string{"seq", "createdAt", "username", "userId", "id", "rootId", "kind", "body", "editedAt", "files"})
	}
	var r exportRow
	_, err = pgx.ForEachRow(rows, []any{&r.ID, &r.Seq, &r.CreatedAt, &r.UserID, &r.Username, &r.RootID, &r.Kind, &r.Body, &r.EditedAt, &r.Files}, func() error {
		if format == "jsonl" {
			return enc.Encode(r)
		}
		root, edited := "", ""
		if !r.RootID.IsZero() {
			root = r.RootID.String()
		}
		if r.EditedAt != nil {
			edited = r.EditedAt.UTC().Format(time.RFC3339)
		}
		return w.Write([]string{strconv.FormatInt(r.Seq, 10), r.CreatedAt.UTC().Format(time.RFC3339), r.Username, r.UserID.String(), r.ID.String(), root, r.Kind, csvSafe(r.Body), edited, csvSafe(strings.Join(r.Files, "; "))})
	})
	w.Flush()
	if err := errors.Join(err, w.Error(), buf.Flush()); err != nil {
		return err
	}
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	h := c.W.Header()
	h.Set("Content-Type", map[string]string{"jsonl": "application/x-ndjson", "csv": "text/csv; charset=utf-8"}[format])
	h.Set("Content-Disposition", `attachment; filename="`+x.Channel.Slug+`.`+format+`"`)
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Length", strconv.FormatInt(size, 10))
	c.W.WriteHeader(200)
	io.Copy(c.W, f) // the length tells a client that lost the connection that its copy is short
	return nil
}
