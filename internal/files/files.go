// Package files stores and serves attachments, avatars and emoji.
package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"

	"idaten/internal/config"
	"idaten/internal/core"

	"github.com/jackc/pgx/v5"
)

const (
	maxAvatarBytes = 10 << 20
	maxEmojiBytes  = 512 << 10
)

// NewBlobs returns the store named by IDATEN_STORAGE_DRIVER.
func NewBlobs(c config.Storage) (core.Blobs, error) {
	switch c.Driver {
	case "", "disk":
		return newDisk(c.Path)
	case "s3":
		return newS3(c)
	}
	return nil, fmt.Errorf("IDATEN_STORAGE_DRIVER: %q is not supported; use disk or s3", c.Driver)
}

type service struct{ app *core.App }

func Register(app *core.App) {
	s := &service{app}
	app.Handle("POST /api/v1/files", s.upload, core.Rate(120))
	app.Handle("GET /api/v1/files/{id}", s.download)
	app.Handle("GET /api/v1/files/{id}/thumb", s.thumb)
	app.Handle("POST /api/v1/me/avatar", s.setAvatar, core.Rate(20))
	app.Handle("GET /api/v1/users/{id}/avatar", s.avatar)
	app.Handle("GET /api/v1/emoji", s.listEmoji)
	app.Handle("POST /api/v1/emoji", s.addEmoji, core.NoGuests(), core.Rate(30))
	app.Handle("GET /api/v1/emoji/{name}", s.getEmoji)
	app.Handle("DELETE /api/v1/emoji/{name}", s.deleteEmoji, core.NoGuests())
	app.Job("files-cleanup", 15*time.Minute, s.cleanup)
}

// ───────── receiving

type upload struct {
	f          *os.File // unlinked already; closing frees it
	name, mime string
	size       int64
	sum        string
}

func (u *upload) close() {
	if u != nil && u.f != nil {
		u.f.Close()
	}
}

func tooLarge(limit int64) *core.Error {
	size := fmt.Sprintf("%d MB", limit>>20)
	if limit < 1<<20 {
		size = fmt.Sprintf("%d KB", limit>>10)
	}
	return &core.Error{Status: 413, Code: "too_large", Msg: "That file is larger than the " + size + " limit. Choose a smaller file, or ask an admin about the upload limit."}
}

// receive reads a multipart body: the "file" part goes to a temporary file as it arrives, hashed and size-checked;
// other short parts come back as fields.
func receive(c *core.Ctx, limit int64, t *timing) (*upload, map[string]string, error) {
	const overhead = 1 << 20
	if c.R.ContentLength > limit+overhead {
		return nil, nil, tooLarge(limit)
	}
	c.R.Body = t.body(http.MaxBytesReader(c.W, c.R.Body, limit+overhead))
	// Whatever of the reading below is not spent waiting is our own work.
	from, waited := time.Now(), t.receive
	defer func() { t.store += time.Since(from) - (t.receive - waited) }()
	mr, err := c.R.MultipartReader()
	if err != nil {
		return nil, nil, core.BadRequest("Send the file as multipart/form-data in a part named \"file\".")
	}
	var up *upload
	fields := map[string]string{}
	fail := func(err error) (*upload, map[string]string, error) {
		up.close()
		var mb *http.MaxBytesError
		var ce *core.Error
		switch {
		case errors.As(err, &mb):
			return nil, nil, tooLarge(limit)
		case errors.As(err, &ce):
			return nil, nil, ce
		case errors.Is(err, io.ErrUnexpectedEOF):
			return nil, nil, core.BadRequest("The upload was cut off. Try again.")
		}
		return nil, nil, err
	}
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			var mb *http.MaxBytesError
			if !errors.As(err, &mb) && !errors.Is(err, io.ErrUnexpectedEOF) {
				err = core.BadRequest("The upload is not valid multipart/form-data.") // what the sender wrote, not a fault of ours
			}
			return fail(err)
		}
		switch {
		case p.FormName() == "file" && up == nil:
			if up, err = spool(p, limit); err != nil {
				return fail(err)
			}
		case p.FileName() == "" && len(fields) < 8:
			b, err := io.ReadAll(io.LimitReader(p, 4096))
			if err != nil {
				return fail(err)
			}
			fields[p.FormName()] = string(b)
		}
	}
	if up == nil {
		return fail(core.BadRequest("No file was sent. Put it in a multipart part named \"file\"."))
	}
	return up, fields, nil
}

func spool(p *multipart.Part, limit int64) (*upload, error) {
	f, err := os.CreateTemp("", "idaten-upload-*")
	if err != nil {
		return nil, err
	}
	os.Remove(f.Name())
	up := &upload{f: f, name: cleanName(p.FileName())}
	h := sha256.New()
	if up.size, err = io.Copy(io.MultiWriter(f, h), io.LimitReader(p, limit+1)); err == nil && up.size > limit {
		err = tooLarge(limit)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	up.sum = hex.EncodeToString(h.Sum(nil))
	head := make([]byte, 512)
	n, err := f.ReadAt(head, 0)
	if err != nil && err != io.EOF {
		f.Close()
		return nil, err
	}
	up.mime = sniff(head[:n])
	return up, nil
}

func cleanName(n string) string {
	n = strings.ToValidUTF8(path.Base(strings.ReplaceAll(n, "\\", "/")), "")
	n = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, n)
	n = strings.TrimSpace(n)
	if n == "" || n == "." || n == ".." || n == "/" {
		return "file"
	}
	if r := []rune(n); len(r) > 200 {
		ext := path.Ext(n)
		if len(ext) > 20 {
			ext = ""
		}
		n = string(r[:200-len([]rune(ext))]) + ext
	}
	return n
}

// sniff decides the type from the bytes alone. What the browser claimed is never used.
func sniff(b []byte) string {
	t, _, _ := mime.ParseMediaType(http.DetectContentType(b))
	switch t {
	case "application/ogg":
		return "audio/ogg"
	case "audio/wave":
		return "audio/wav"
	case "text/plain", "text/xml", "text/html":
		low := bytes.ToLower(b)
		if bytes.Contains(low, []byte("<svg")) {
			return "image/svg+xml"
		}
		if bytes.Contains(low, []byte("<html")) || bytes.Contains(low, []byte("<!doctype html")) || bytes.Contains(low, []byte("<script")) {
			return "text/html"
		}
	case "application/octet-stream":
		if len(b) > 1 && b[0] == 0xff && (b[1] == 0xfb || b[1] == 0xf3 || b[1] == 0xf2) {
			return "audio/mpeg"
		}
	}
	return t
}

var inlineTypes = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "video/mp4": true, "video/webm": true,
	"audio/mpeg": true, "audio/ogg": true, "audio/wav": true, "application/pdf": true, "text/plain": true}

func inline(mimeType, name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".svg", ".svgz", ".html", ".htm", ".xhtml", ".xml":
		return false
	}
	return inlineTypes[mimeType]
}

// ───────── storing

type stored struct {
	core.File
	key string
}

// save writes the blob (and thumbnail) and then calls insert in a transaction. Blobs are removed if that fails.
//
// The row comes first, marked as deleted a day from now, and is cleared once everything is in place. So a pod that dies
// halfway leaves a row that cleanup finds, and never bytes that nothing refers to.
func (s *service) save(ctx context.Context, userID, channelID core.ID, purpose, name, mimeType, sum string, r io.ReadSeeker, size int64, thumb bool, t *timing, insert func(*core.Tx, *stored) error) (*stored, error) {
	id := core.NewID()
	f := &stored{File: core.File{ID: id, Name: name, Mime: mimeType, Size: size}, key: "files/" + time.Now().UTC().Format("2006/01") + "/" + id.String()}
	var small []byte
	from := time.Now()
	if w, h, ok := dimensions(r, mimeType); ok {
		f.Width, f.Height = &w, &h
		if thumb && mimeType != "image/webp" && int64(w)*int64(h) <= maxPixels {
			b, _, err := render(r, mimeType, thumbEdge, false)
			if err != nil { // a damaged picture is still a file worth keeping
				s.app.Log.Info("no thumbnail", "file", id.String(), "err", err)
			} else {
				small, f.HasThumb = b, true
			}
		}
	}
	drawn := time.Now()
	t.preview += drawn.Sub(from)
	defer func() { t.store += time.Since(drawn) }()
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	if _, err := s.app.DB.Exec(ctx, `INSERT INTO files(id,user_id,channel_id,purpose,name,mime,size,sha256,width,height,has_thumb,storage_key,deleted_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,now()+interval '1 day')`,
		id, userID, channelID, purpose, f.Name, f.Mime, f.Size, sum, f.Width, f.Height, f.HasThumb, f.key); err != nil {
		return nil, err
	}
	discard := func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if errors.Join(s.app.Blobs.Delete(ctx, f.key), s.app.Blobs.Delete(ctx, f.key+".thumb")) == nil { // otherwise cleanup tries again
			s.app.DB.Exec(ctx, `DELETE FROM files WHERE id=$1 AND deleted_at IS NOT NULL`, id)
		}
	}
	if err := s.app.Blobs.Put(ctx, f.key, r, size, mimeType); err != nil {
		discard()
		return nil, err
	}
	if small != nil {
		if err := s.app.Blobs.Put(ctx, f.key+".thumb", bytes.NewReader(small), int64(len(small)), http.DetectContentType(small)); err != nil {
			discard()
			return nil, err
		}
	}
	err := s.app.Tx(ctx, func(tx *core.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE files SET deleted_at=NULL WHERE id=$1 AND storage_key=$2`, id, f.key)
		if err == nil && tag.RowsAffected() == 0 {
			err = errors.New("the upload was cleaned away while it was being stored")
		}
		if err != nil || insert == nil {
			return err
		}
		return insert(tx, f)
	})
	if err != nil {
		discard()
		return nil, err
	}
	return f, nil
}

// upload stores an attachment. ?purpose=page marks a picture embedded in a page, which no message will ever claim.
func (s *service) upload(c *core.Ctx) error {
	t := startTiming()
	ch, err := core.ParseID(c.Query("channelId"))
	if err != nil {
		return core.BadRequest("Say which channel the file is for with ?channelId=.")
	}
	purpose := c.Query("purpose")
	if purpose == "" {
		purpose = "message"
	}
	if purpose != "message" && purpose != "page" {
		return core.BadRequest("purpose must be message or page.")
	}
	if _, err := s.app.CanPost(c.Context(), c.User, ch); err != nil {
		return err
	}
	up, _, err := receive(c, s.app.Cfg.MaxUploadBytes, t)
	if err != nil {
		return err
	}
	defer up.close()
	f, err := s.save(c.Context(), c.User.ID, ch, purpose, up.name, up.mime, up.sum, up.f, up.size, true, t, nil)
	if err != nil {
		return err
	}
	s.app.Metrics.Add("idaten_upload_bytes_total", float64(up.size))
	t.header(c)
	return c.OK(f.File)
}

// ───────── serving

type row struct {
	stored
	sum, purpose      string
	userID, channelID core.ID
}

// authorize loads a file the caller may see. Every refusal is the same 404, so ids reveal nothing.
func (s *service) authorize(c *core.Ctx) (*row, bool, error) {
	id, err := c.ParamID("id")
	if err != nil {
		return nil, false, err
	}
	gone := core.NotFound("That file")
	f := &row{}
	f.File.ID = id
	var msgID, msgChannel, author core.ID
	var deleted, expired, burn, revealed bool
	err = s.app.DB.QueryRow(c.Context(), `SELECT f.name,f.mime,f.size,f.sha256,f.has_thumb,f.storage_key,f.purpose,f.user_id,f.channel_id,
		m.id,m.channel_id,m.user_id, COALESCE(m.deleted_at IS NOT NULL,false), COALESCE(m.expires_at<=now(),false), m.burn_seconds IS NOT NULL,
		EXISTS(SELECT 1 FROM burn_reveals b WHERE b.message_id=m.id AND b.user_id=$2 AND b.revealed_at+make_interval(secs=>m.burn_seconds)>now())
		FROM files f LEFT JOIN messages m ON m.id=f.message_id WHERE f.id=$1 AND f.deleted_at IS NULL`, id, c.User.ID).
		Scan(&f.Name, &f.Mime, &f.Size, &f.sum, &f.HasThumb, &f.key, &f.purpose, &f.userID, &f.channelID, &msgID, &msgChannel, &author, &deleted, &expired, &burn, &revealed)
	if core.IsNoRows(err) {
		return nil, false, gone
	}
	if err != nil {
		return nil, false, err
	}
	readable := func(ch core.ID) error {
		_, err := s.app.CanRead(c.Context(), c.User, ch)
		var ce *core.Error
		if errors.As(err, &ce) {
			return gone
		}
		return err
	}
	switch {
	case !msgID.IsZero():
		if deleted || expired || (burn && author != c.User.ID && !revealed) {
			return nil, false, gone
		}
		return f, burn, readable(msgChannel)
	case f.purpose == "avatar" || f.purpose == "emoji" || f.purpose == "brand":
		return f, false, nil
	case f.purpose == "export": // downloaded through the audited admin route only
		return nil, false, gone
	case f.purpose == "page":
		return f, false, readable(f.channelID)
	}
	// Unattached: the uploader, or anyone who can read a channel that bookmarks it.
	if f.userID == c.User.ID {
		return f, false, nil
	}
	var ch core.ID
	err = s.app.DB.QueryRow(c.Context(), `SELECT channel_id FROM channel_bookmarks WHERE file_id=$1 AND channel_id=$2 LIMIT 1`, id, f.channelID).Scan(&ch)
	if core.IsNoRows(err) {
		return nil, false, gone
	}
	if err != nil {
		return nil, false, err
	}
	return f, false, readable(ch)
}

func (s *service) download(c *core.Ctx) error {
	f, burn, err := s.authorize(c)
	if err != nil {
		return err
	}
	cache := "private, no-cache" // revalidate every time, so a deleted file stops being shown
	if burn {
		cache = "no-store"
	}
	return s.serve(c, f.key, f.Mime, f.Name, f.sum, cache)
}

func (s *service) thumb(c *core.Ctx) error {
	f, burn, err := s.authorize(c)
	if err != nil {
		return err
	}
	if !f.HasThumb {
		return core.NotFound("That thumbnail")
	}
	cache := "private, no-cache"
	if burn {
		cache = "no-store"
	}
	// The thumbnail's type is in its first bytes: PNG when the picture has transparency, otherwise JPEG.
	return s.serve(c, f.key+".thumb", "", "thumbnail", f.sum+"-t", cache)
}

// serve streams a blob with headers that stop it from running as part of this site. An empty mimeType is sniffed.
func (s *service) serve(c *core.Ctx, key, mimeType, name, etag, cache string) error {
	h := c.W.Header()
	etag = `"` + etag + `"`
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	if cache != "no-store" && c.R.Header.Get("If-None-Match") == etag {
		h.Set("ETag", etag)
		h.Set("Cache-Control", cache)
		c.W.WriteHeader(http.StatusNotModified)
		return nil
	}
	rng := c.R.Header.Get("Range")
	if ir := c.R.Header.Get("If-Range"); ir != "" && ir != etag {
		rng = ""
	}
	if mimeType == "" {
		rng = "" // the type is read from the start
	}
	body, bh, status, err := s.app.Blobs.Get(c.Context(), key, rng)
	if errors.Is(err, fs.ErrNotExist) {
		s.app.Log.Error("file row has no blob", "key", key)
		return core.NotFound("That file")
	}
	if err != nil {
		return err
	}
	defer body.Close()
	var rd io.Reader = body
	if mimeType == "" {
		head := make([]byte, 512)
		n, _ := io.ReadFull(body, head)
		mimeType = http.DetectContentType(head[:n])
		rd = io.MultiReader(bytes.NewReader(head[:n]), body)
	}
	for _, k := range []string{"Content-Length", "Content-Range"} {
		if v := bh.Get(k); v != "" {
			h.Set(k, v)
		}
	}
	disp := "attachment"
	if inline(mimeType, name) {
		disp = "inline"
	}
	if v := mime.FormatMediaType(disp, map[string]string{"filename": name}); v != "" {
		disp = v
	}
	if mimeType == "text/plain" {
		mimeType = "text/plain; charset=utf-8"
	}
	if mimeType == "application/pdf" { // the file viewer shows PDFs in a frame, on this site only; the sandbox stays
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Content-Security-Policy", "sandbox; default-src 'none'; frame-ancestors 'self'")
	}
	h.Set("Content-Type", mimeType)
	h.Set("Content-Disposition", disp)
	h.Set("Accept-Ranges", "bytes")
	h.Set("Cache-Control", cache)
	h.Set("ETag", etag)
	c.W.WriteHeader(status)
	if c.R.Method != http.MethodHead {
		if _, err := io.Copy(c.W, rd); err != nil {
			s.app.Log.Debug("download interrupted", "err", err)
		}
	}
	return nil
}

// ───────── avatars

// picture receives an image upload and checks that it is safe to decode.
func picture(c *core.Ctx, limit int64, allowWebP bool, t *timing) (*upload, map[string]string, error) {
	up, fields, err := receive(c, limit, t)
	if err != nil {
		return nil, nil, err
	}
	ok := up.mime == "image/png" || up.mime == "image/jpeg" || up.mime == "image/gif" || (allowWebP && up.mime == "image/webp")
	w, h, measured := dimensions(up.f, up.mime)
	switch {
	case !ok || !measured:
		up.close()
		if allowWebP {
			return nil, nil, core.Invalid("file", "Use a PNG, JPEG, GIF or WebP picture.")
		}
		return nil, nil, core.Invalid("file", "Use a PNG, JPEG or GIF picture.")
	case int64(w)*int64(h) > maxPixels:
		up.close()
		return nil, nil, core.Invalid("file", fmt.Sprintf("That picture is %d×%d pixels. The limit is 40 megapixels; resize it first.", w, h))
	}
	return up, fields, nil
}

func (s *service) setAvatar(c *core.Ctx) error {
	t := startTiming()
	up, _, err := picture(c, min(maxAvatarBytes, s.app.Cfg.MaxUploadBytes), false, t)
	if err != nil {
		return err
	}
	defer up.close()
	from := time.Now()
	b, mimeType, err := render(up.f, up.mime, avatarPx, true)
	t.preview += time.Since(from)
	if err != nil {
		return core.Invalid("file", "That picture could not be read. Save it again as PNG or JPEG and retry.")
	}
	sum := sha256.Sum256(b)
	ctx := c.Context()
	f, err := s.save(ctx, c.User.ID, core.ID{}, "avatar", "avatar", mimeType, hex.EncodeToString(sum[:]), bytes.NewReader(b), int64(len(b)), false, t,
		func(tx *core.Tx, f *stored) error {
			if _, err := tx.Exec(ctx, `UPDATE files SET deleted_at=now() WHERE deleted_at IS NULL AND purpose='avatar' AND id=(SELECT avatar_file FROM users WHERE id=$1 FOR UPDATE)`, c.User.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE users SET avatar_file=$2,updated_at=now() WHERE id=$1`, c.User.ID, f.ID); err != nil {
				return err
			}
			var u core.WireUser
			if err := tx.QueryRow(ctx, `SELECT `+core.WireUserCols+` FROM users u WHERE u.id=$1`, c.User.ID).Scan(u.Dest()...); err != nil {
				return err
			}
			return tx.Emit(ctx, core.ToAll(), "user.updated", map[string]any{"user": u})
		})
	if err != nil {
		return err
	}
	t.header(c)
	return c.OK(f.File)
}

func (s *service) avatar(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	var fid core.ID
	var key, mimeType, sum string
	err = s.app.DB.QueryRow(c.Context(), `SELECT f.id,f.storage_key,f.mime,f.sha256 FROM users u JOIN files f ON f.id=u.avatar_file WHERE u.id=$1 AND f.deleted_at IS NULL`, id).Scan(&fid, &key, &mimeType, &sum)
	if core.IsNoRows(err) {
		return core.NotFound("That avatar") // the interface draws a default one
	}
	if err != nil {
		return err
	}
	cache := "private, no-cache"
	if c.Query("v") == fid.String() { // the address changes with the picture
		cache = "private, max-age=31536000, immutable"
	}
	return s.serve(c, key, mimeType, "avatar", sum, cache)
}

// ───────── custom emoji

var emojiName = regexp.MustCompile(`^[a-z0-9_+-]{1,64}$`)

type emoji struct {
	Name      string  `json:"name"`
	FileID    core.ID `json:"fileId"`
	CreatorID core.ID `json:"creatorId"`
}

func (s *service) listEmoji(c *core.Ctx) error {
	rows, err := s.app.DB.Query(c.Context(), `SELECT name,file_id,creator_id FROM custom_emoji ORDER BY name`)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[emoji])
	if err != nil {
		return err
	}
	if items == nil {
		items = []emoji{}
	}
	return c.OK(map[string]any{"items": items, "nextCursor": ""})
}

func (s *service) addEmoji(c *core.Ctx) error {
	t := startTiming()
	up, fields, err := picture(c, maxEmojiBytes, true, t)
	if err != nil {
		return err
	}
	defer up.close()
	name := strings.Trim(strings.ToLower(strings.TrimSpace(fields["name"])), ":")
	if !emojiName.MatchString(name) {
		return core.Invalid("name", "Use 1 to 64 characters: lowercase letters, digits, _ + or -.")
	}
	ctx := c.Context()
	var src io.ReadSeeker = up.f
	mimeType, size, sum := up.mime, up.size, up.sum
	if up.mime == "image/jpeg" { // re-encode so a photo's location does not travel with the emoji
		from := time.Now()
		b, m, err := render(up.f, up.mime, 128, false)
		t.preview += time.Since(from)
		if err != nil {
			return core.Invalid("file", "That picture could not be read. Save it again and retry.")
		}
		h := sha256.Sum256(b)
		src, mimeType, size, sum = bytes.NewReader(b), m, int64(len(b)), hex.EncodeToString(h[:])
	}
	var out emoji
	_, err = s.save(ctx, c.User.ID, core.ID{}, "emoji", name, mimeType, sum, src, size, false, t, func(tx *core.Tx, f *stored) error {
		tag, err := tx.Exec(ctx, `INSERT INTO custom_emoji(name,file_id,creator_id) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, name, f.ID, c.User.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return core.Conflict("An emoji named :%s: already exists. Choose another name.", name)
		}
		out = emoji{name, f.ID, c.User.ID}
		return tx.Emit(ctx, core.ToAll(), "emoji.changed", nil)
	})
	if err != nil {
		return err
	}
	s.app.Audit(c, "emoji.created", "emoji", name, nil, "")
	t.header(c)
	return c.OK(out)
}

func (s *service) getEmoji(c *core.Ctx) error {
	name := c.Param("name")
	var fid core.ID
	var key, mimeType, sum string
	err := s.app.DB.QueryRow(c.Context(), `SELECT f.id,f.storage_key,f.mime,f.sha256 FROM custom_emoji e JOIN files f ON f.id=e.file_id WHERE e.name=$1 AND f.deleted_at IS NULL`, name).Scan(&fid, &key, &mimeType, &sum)
	if core.IsNoRows(err) {
		return core.NotFound("That emoji")
	}
	if err != nil {
		return err
	}
	cache := "private, no-cache"
	if c.Query("v") == fid.String() {
		cache = "private, max-age=31536000, immutable"
	}
	return s.serve(c, key, mimeType, name+"."+strings.TrimPrefix(mimeType, "image/"), sum, cache)
}

func (s *service) deleteEmoji(c *core.Ctx) error {
	name, ctx := c.Param("name"), c.Context()
	err := s.app.Tx(ctx, func(tx *core.Tx) error {
		var creator, file core.ID
		err := tx.QueryRow(ctx, `SELECT creator_id,file_id FROM custom_emoji WHERE name=$1 FOR UPDATE`, name).Scan(&creator, &file)
		if core.IsNoRows(err) {
			return core.NotFound("That emoji")
		}
		if err != nil {
			return err
		}
		if creator != c.User.ID && !c.User.Can("settings.manage") {
			return core.Forbidden("Only the person who added this emoji or an admin can delete it.")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM custom_emoji WHERE name=$1`, name); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE files SET deleted_at=now() WHERE id=$1`, file); err != nil {
			return err
		}
		return tx.Emit(ctx, core.ToAll(), "emoji.changed", nil)
	})
	if err != nil {
		return err
	}
	s.app.Audit(c, "emoji.deleted", "emoji", name, nil, "")
	return c.NoContent()
}

// ───────── cleanup

// cleanup retires uploads nothing refers to after 24 hours, then removes the bytes of every retired file. The row stays
// as a record, with an empty storage key.
func (s *service) cleanup(ctx context.Context) error {
	if _, err := s.app.DB.Exec(ctx, `UPDATE files f SET deleted_at=now() WHERE f.deleted_at IS NULL AND f.message_id IS NULL AND f.purpose='message'
		AND f.created_at < now() - interval '24 hours'
		AND NOT EXISTS(SELECT 1 FROM channel_bookmarks b WHERE b.file_id=f.id)
		AND NOT EXISTS(SELECT 1 FROM scheduled_messages x WHERE x.sent_at IS NULL AND f.id=ANY(x.file_ids))
		AND NOT EXISTS(SELECT 1 FROM drafts d WHERE d.user_id=f.user_id AND strpos(d.props::text, f.id::text)>0)`); err != nil {
		return err
	}
	// In small batches until nothing is left: deleting a busy channel retires thousands at once, and they take disk until
	// they are gone. A batch that could not remove something ends the run, so that a store in trouble is not hammered.
	for {
		n, err := s.removeRetired(ctx, 500)
		if err != nil || n < 500 {
			return err
		}
	}
}

func (s *service) removeRetired(ctx context.Context, most int) (n int, err error) {
	var failed error
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id,storage_key FROM files WHERE deleted_at<=now() AND storage_key<>'' ORDER BY deleted_at LIMIT $1 FOR UPDATE SKIP LOCKED`, most)
		if err != nil {
			return err
		}
		type item struct {
			ID  core.ID
			Key string
		}
		items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[item])
		if err != nil {
			return err
		}
		n = len(items)
		for _, it := range items {
			if err := errors.Join(s.app.Blobs.Delete(ctx, it.Key), s.app.Blobs.Delete(ctx, it.Key+".thumb")); err != nil {
				failed = err // keep the row as it is and try again next time
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE files SET storage_key='' WHERE id=$1`, it.ID); err != nil {
				return err
			}
		}
		return nil
	})
	return n, errors.Join(err, failed)
}
