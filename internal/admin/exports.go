package admin

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"mime"
	"mime/quotedprintable"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"idaten/internal/core"
)

// An export is a zip: one file of messages per channel per UTC day, who was in each channel, optionally the attached
// files, and manifest.json with the SHA-256 of every entry.

type exportParams struct {
	From         *time.Time `json:"from"`
	To           *time.Time `json:"to"`
	UserIDs      []core.ID  `json:"userIds"`
	ChannelIDs   []core.ID  `json:"channelIds"`
	Format       string     `json:"format"`
	IncludeFiles bool       `json:"includeFiles"`
}

type export struct {
	ID         core.ID      `json:"id"`
	Name       string       `json:"name"`
	Params     exportParams `json:"params"`
	Status     string       `json:"status"`
	Messages   int64        `json:"messages"`
	Error      string       `json:"error"`
	FileID     core.ID      `json:"fileId"`
	CreatedAt  time.Time    `json:"createdAt"`
	FinishedAt *time.Time   `json:"finishedAt"`
}

func (e *export) dest() []any {
	return []any{&e.ID, &e.Name, &e.Params, &e.Status, &e.Messages, &e.Error, &e.FileID, &e.CreatedAt, &e.FinishedAt}
}

const exportCols = `id,name,params,status,messages,error,file_id,created_at,finished_at`

func (p *exportParams) normal() {
	if p.UserIDs == nil {
		p.UserIDs = []core.ID{}
	}
	if p.ChannelIDs == nil {
		p.ChannelIDs = []core.ID{}
	}
}

func (s *service) listExports(c *core.Ctx) error {
	list, err := collect(c.Context(), s.app.DB, (*export).dest, `SELECT `+exportCols+` FROM compliance_exports ORDER BY created_at DESC, id DESC LIMIT 200`)
	if err != nil {
		return err
	}
	for i := range list {
		list[i].Params.normal()
	}
	return c.OK(items(list))
}

// createExport accepts the parameters either beside the name or under "params".
func (s *service) createExport(c *core.Ctx) error {
	var in struct {
		Name   string        `json:"name"`
		Params *exportParams `json:"params"`
		exportParams
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	p := in.exportParams
	if in.Params != nil {
		p = *in.Params
	}
	p.normal()
	if p.Format == "" {
		p.Format = "jsonl"
	}
	if p.Format != "jsonl" && p.Format != "csv" && p.Format != "eml" {
		return core.Invalid("format", "Choose jsonl, csv or eml.")
	}
	if p.From != nil && p.To != nil && p.To.Before(*p.From) {
		return core.Invalid("to", "The end date is before the start date.")
	}
	if len(p.UserIDs)+len(p.ChannelIDs) > 5000 {
		return core.Invalid("userIds", "Choose 5,000 people and channels or fewer, or export everything.")
	}
	e := export{ID: core.NewID(), Name: strings.TrimSpace(in.Name), Params: p, Status: "queued"}
	if e.Name == "" {
		e.Name = "Export " + time.Now().UTC().Format("2006-01-02 15:04")
	}
	if err := s.app.DB.QueryRow(c.Context(), `INSERT INTO compliance_exports(id,name,params,creator_id) VALUES($1,$2,$3,$4) RETURNING created_at`, e.ID, e.Name, p, c.User.ID).Scan(&e.CreatedAt); err != nil {
		return err
	}
	s.app.Audit(c, "export.created", "export", e.ID.String(), map[string]any{"name": e.Name, "params": p}, "")
	return c.JSON(201, e)
}

func (s *service) downloadExport(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	var key, name string
	err = s.app.DB.QueryRow(c.Context(), `SELECT f.storage_key,f.name FROM compliance_exports e JOIN files f ON f.id=e.file_id WHERE e.id=$1 AND f.deleted_at IS NULL AND f.purpose='export'`, id).Scan(&key, &name)
	if core.IsNoRows(err) {
		return core.NotFound("That export file")
	}
	if err != nil {
		return err
	}
	body, bh, status, err := s.app.Blobs.Get(c.Context(), key, c.R.Header.Get("Range"))
	if err != nil {
		return err
	}
	defer body.Close()
	s.app.Audit(c, "export.downloaded", "export", id.String(), map[string]any{"range": c.R.Header.Get("Range")}, "")
	h := c.W.Header()
	for _, k := range []string{"Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := bh.Get(k); v != "" {
			h.Set(k, v)
		}
	}
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	h.Set("Cache-Control", "no-store")
	c.W.WriteHeader(status)
	if c.R.Method != http.MethodHead {
		io.Copy(c.W, body)
	}
	return nil
}

// ───────── the worker

const (
	exportLease    = 90 * time.Second
	exportAttempts = 3
)

// startExport is the job: it starts one export in the background if this pod is not already running one.
func (s *service) startExport(ctx context.Context) error {
	if !s.exporting.CompareAndSwap(false, true) {
		return nil
	}
	s.app.Go(func() {
		defer s.exporting.Store(false)
		for ctx.Err() == nil {
			ran, err := s.runExport(ctx)
			if err != nil {
				s.app.Log.Error("export failed", "err", err)
			}
			if !ran || err != nil {
				return
			}
		}
	})
	return nil
}

type claimed struct {
	id, claim, creator core.ID
	name               string
	params             exportParams
	attempts           int
}

// claimExport takes the oldest queued export, or one whose pod stopped renewing its claim.
func (s *service) claimExport(ctx context.Context) (*claimed, error) {
	e := &claimed{claim: core.NewID()}
	err := s.app.DB.QueryRow(ctx, `UPDATE compliance_exports SET status='running', claim=$1, attempts=attempts+1, locked_until=now()+make_interval(secs=>$2)
		WHERE id=(SELECT id FROM compliance_exports WHERE status='queued' OR (status='running' AND locked_until<now()) ORDER BY created_at FOR UPDATE SKIP LOCKED LIMIT 1)
		RETURNING id,creator_id,name,params,attempts`, e.claim, exportLease.Seconds()).Scan(&e.id, &e.creator, &e.name, &e.params, &e.attempts)
	if core.IsNoRows(err) {
		return nil, nil
	}
	e.params.normal()
	return e, err
}

// runExport claims and builds one export. It reports whether there was one.
func (s *service) runExport(ctx context.Context) (bool, error) {
	e, err := s.claimExport(ctx)
	if e == nil || err != nil {
		return false, err
	}
	fail := func(msg string) error {
		_, err := s.app.DB.Exec(context.WithoutCancel(ctx), `UPDATE compliance_exports SET status='failed',error=$3,finished_at=now(),locked_until=NULL WHERE id=$1 AND claim=$2`, e.id, e.claim, msg)
		return err
	}
	if e.attempts > exportAttempts {
		return true, fail("The export was interrupted too many times. Narrow the date range or channels and create it again.")
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	beat := make(chan struct{})
	go func() { // keep the claim while working; stop if another pod has taken it
		defer close(beat)
		t := time.NewTicker(exportLease / 4)
		defer t.Stop()
		for {
			select {
			case <-work.Done():
				return
			case <-t.C:
				tag, err := s.app.DB.Exec(work, `UPDATE compliance_exports SET locked_until=now()+make_interval(secs=>$3) WHERE id=$1 AND claim=$2 AND status='running'`, e.id, e.claim, exportLease.Seconds())
				if err == nil && tag.RowsAffected() == 0 {
					cancel()
				}
			}
		}
	}()
	err = s.build(work, e)
	cancel()
	<-beat
	if err != nil {
		if ctx.Err() != nil { // shutting down: hand it straight to another pod, without counting the attempt
			_, err = s.app.DB.Exec(context.WithoutCancel(ctx), `UPDATE compliance_exports SET status='queued',locked_until=NULL,attempts=attempts-1 WHERE id=$1 AND claim=$2`, e.id, e.claim)
			return false, err
		}
		s.app.Log.Error("export failed", "export", e.id, "err", err)
		return true, fail("The export could not be written. Check storage health and create it again.")
	}
	return true, nil
}

type manifestEntry struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// archive writes zip entries one after another and records each one's digest.
type archive struct {
	z       *zip.Writer
	entries []manifestEntry
	w       io.Writer
	h       hash.Hash
	n       int64
}

func (a *archive) create(name string) error {
	a.close()
	w, err := a.z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Now().UTC()})
	if err != nil {
		return err
	}
	a.w, a.h, a.n = w, sha256.New(), 0
	a.entries = append(a.entries, manifestEntry{Name: name})
	return nil
}

func (a *archive) Write(p []byte) (int, error) {
	n, err := a.w.Write(p)
	a.h.Write(p[:n])
	a.n += int64(n)
	return n, err
}

func (a *archive) close() {
	if a.h != nil {
		e := &a.entries[len(a.entries)-1]
		e.Size, e.SHA256 = a.n, hex.EncodeToString(a.h.Sum(nil))
		a.h = nil
	}
}

type exportRow struct {
	ID        core.ID         `json:"id"`
	Seq       int64           `json:"seq"`
	ChannelID core.ID         `json:"channelId"`
	Channel   string          `json:"channel"`
	Team      string          `json:"team"`
	UserID    core.ID         `json:"userId"`
	Username  string          `json:"username"`
	Email     string          `json:"email"`
	RootID    core.ID         `json:"rootId"`
	Kind      string          `json:"kind"`
	Body      string          `json:"body"`
	Props     json.RawMessage `json:"props"`
	Priority  string          `json:"priority"`
	CreatedAt time.Time       `json:"createdAt"`
	EditedAt  *time.Time      `json:"editedAt"`
	DeletedAt *time.Time      `json:"deletedAt"`
	Revisions json.RawMessage `json:"revisions"`
	Reactions json.RawMessage `json:"reactions"`
	Moves     json.RawMessage `json:"moves"` // the channels it was in before, oldest first
	Files     []exportFile    `json:"files"`
	kind      string          // channel kind
}

type exportFile struct {
	ID     core.ID `json:"id"`
	Name   string  `json:"name"`
	Mime   string  `json:"mime"`
	Size   int64   `json:"size"`
	SHA256 string  `json:"sha256"`
	Path   string  `json:"path,omitempty"`
	key    string
}

const exportQuery = `SELECT m.id,m.seq,m.channel_id,CASE WHEN c.team_id IS NULL THEN c.kind ELSE c.slug END,COALESCE(t.slug,''),c.kind,
 m.user_id,u.username,u.email,m.root_id,m.kind,m.body,m.props,m.priority,m.created_at,m.edited_at,m.deleted_at,
 COALESCE((SELECT json_agg(json_build_object('action',v.action,'body',v.body,'props',v.props,'actorId',v.actor_id,'at',v.created_at) ORDER BY v.created_at) FROM message_revisions v WHERE v.message_id=m.id),'[]'),
 COALESCE((SELECT json_agg(json_build_object('userId',r.user_id,'emoji',r.emoji,'at',r.created_at) ORDER BY r.created_at) FROM reactions r WHERE r.message_id=m.id),'[]'),
 COALESCE((SELECT json_agg(json_build_object('fromChannelId',v.from_channel,'toChannelId',v.to_channel,'fromRootId',v.from_root,'actorId',v.mover_id,'at',v.at) ORDER BY v.id) FROM message_moves v WHERE v.message_id=m.id),'[]'),
 COALESCE((SELECT json_agg(json_build_object('id',f.id,'name',f.name,'mime',f.mime,'size',f.size,'sha256',f.sha256,'key',f.storage_key) ORDER BY f.id) FROM files f WHERE f.message_id=m.id AND f.storage_key<>''),'[]')
 FROM messages m JOIN channels c ON c.id=m.channel_id LEFT JOIN teams t ON t.id=c.team_id JOIN users u ON u.id=m.user_id
 WHERE ($1::timestamptz IS NULL OR m.created_at>=$1) AND ($2::timestamptz IS NULL OR m.created_at<=$2)
   AND (cardinality($3::uuid[])=0 OR m.user_id=ANY($3)) AND (cardinality($4::uuid[])=0 OR m.channel_id=ANY($4) OR m.id IN (SELECT message_id FROM message_moves WHERE from_channel=ANY($4)))
 ORDER BY m.channel_id, m.created_at, m.seq`

func channelDir(r *exportRow) string {
	name := r.Channel
	if r.Team != "" {
		name = r.Team + "-" + r.Channel
	}
	name = strings.Map(func(c rune) rune {
		if c == '/' || c == '\\' || c < 32 {
			return '_'
		}
		return c
	}, name)
	return path.Join("channels", core.Truncate(name, 80)+"_"+r.ChannelID.String())
}

func (s *service) build(ctx context.Context, e *claimed) error {
	tmp, err := os.CreateTemp("", "idaten-export-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	a := &archive{z: zip.NewWriter(tmp)}
	p := e.params

	rows, err := s.app.DB.Query(ctx, exportQuery, p.From, p.To, p.UserIDs, p.ChannelIDs)
	if err != nil {
		return err
	}
	defer rows.Close()
	var count int64
	var current string
	var day dayWriter
	channels := map[core.ID]string{}
	var files []exportFile
	for rows.Next() {
		var r exportRow
		var rawFiles []byte
		if err := rows.Scan(&r.ID, &r.Seq, &r.ChannelID, &r.Channel, &r.Team, &r.kind, &r.UserID, &r.Username, &r.Email, &r.RootID, &r.Kind, &r.Body, &r.Props,
			&r.Priority, &r.CreatedAt, &r.EditedAt, &r.DeletedAt, &r.Revisions, &r.Reactions, &r.Moves, &rawFiles); err != nil {
			return err
		}
		var fs []struct {
			exportFile
			Key string `json:"key"`
		}
		if err := json.Unmarshal(rawFiles, &fs); err != nil {
			return err
		}
		r.Files = []exportFile{}
		for _, f := range fs {
			x := f.exportFile
			x.key = f.Key
			if p.IncludeFiles {
				x.Path = path.Join("files", x.ID.String(), safeName(x.Name))
				files = append(files, x)
			}
			r.Files = append(r.Files, x)
		}
		dir := channelDir(&r)
		channels[r.ChannelID] = dir
		r.CreatedAt = r.CreatedAt.UTC()
		name := path.Join(dir, r.CreatedAt.Format(time.DateOnly)+"."+p.Format)
		if name != current {
			if day != nil {
				if err := day.finish(); err != nil {
					return err
				}
			}
			if err := a.create(name); err != nil {
				return err
			}
			if day, err = newDayWriter(p.Format, a, s.app.Cfg.PublicURL.Hostname(), &r); err != nil {
				return err
			}
			current = name
		}
		if err := day.write(&r); err != nil {
			return err
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	if day != nil {
		if err := day.finish(); err != nil {
			return err
		}
	}
	for id, dir := range channels {
		if err := s.writeMembership(ctx, a, id, dir); err != nil {
			return err
		}
	}
	missing := []string{}
	for _, f := range files {
		body, _, _, err := s.app.Blobs.Get(ctx, f.key, "")
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			missing = append(missing, f.ID.String())
			continue
		}
		err = a.create(f.Path)
		if err == nil {
			_, err = io.Copy(a, body)
		}
		body.Close()
		if err != nil {
			return err
		}
	}
	a.close()
	manifest := map[string]any{"name": e.name, "createdAt": time.Now().UTC(), "params": p, "messages": count, "entries": a.entries, "missingFiles": missing,
		"note": "Membership lists current members and the join and leave history the server still holds."}
	if a.entries == nil {
		manifest["entries"] = []manifestEntry{}
	}
	mw, err := a.z.Create("manifest.json")
	if err != nil {
		return err
	}
	enc := json.NewEncoder(mw)
	enc.SetIndent("", " ")
	if err := enc.Encode(manifest); err != nil {
		return err
	}
	if err := a.z.Close(); err != nil {
		return err
	}
	return s.store(ctx, e, tmp, count)
}

func safeName(n string) string {
	n = path.Base(strings.ReplaceAll(n, "\\", "/"))
	if n == "." || n == ".." || n == "/" || n == "" {
		return "file"
	}
	return n
}

// store saves the finished zip and records it, unless the claim has moved to another pod.
func (s *service) store(ctx context.Context, e *claimed, tmp *os.File, count int64) error {
	size, err := tmp.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	sum := sha256.New()
	if _, err := io.Copy(sum, tmp); err != nil {
		return err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	fileID := core.NewID()
	key := "exports/" + e.id.String() + "/" + fileID.String() + ".zip"
	if err := s.app.Blobs.Put(ctx, key, tmp, size, "application/zip"); err != nil {
		return err
	}
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO files(id,user_id,purpose,name,mime,size,sha256,storage_key) VALUES($1,$2,'export',$3,'application/zip',$4,$5,$6)`,
			fileID, e.creator, "export-"+time.Now().UTC().Format("20060102-150405")+".zip", size, hex.EncodeToString(sum.Sum(nil)), key); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE compliance_exports SET status='done',file_id=$3,messages=$4,error='',finished_at=now(),locked_until=NULL WHERE id=$1 AND claim=$2 AND status='running'`, e.id, e.claim, fileID, count)
		if err == nil && tag.RowsAffected() == 0 {
			err = fmt.Errorf("export %s was taken over by another pod", e.id)
		}
		return err
	})
	if err != nil {
		s.app.Blobs.Delete(context.WithoutCancel(ctx), key)
	}
	return err
}

// writeMembership records who is in a channel and the changes the server still knows about.
func (s *service) writeMembership(ctx context.Context, a *archive, channel core.ID, dir string) error {
	if err := a.create(path.Join(dir, "members.jsonl")); err != nil {
		return err
	}
	rows, err := s.app.DB.Query(ctx, `SELECT row_to_json(x) FROM (
		SELECT 'current' AS record, m.user_id AS "userId", u.username, u.email, m.role, m.joined_at AS at FROM channel_members m JOIN users u ON u.id=m.user_id WHERE m.channel_id=$1
		UNION ALL SELECT 'event:' || COALESCE(m.props->'system'->>'type',''), m.user_id, u.username, u.email, '', m.created_at FROM messages m JOIN users u ON u.id=m.user_id
			WHERE m.channel_id=$1 AND m.kind='system' AND m.props->'system'->>'type' ~ '(join|leave|add|remove)'
		ORDER BY at) x`, channel)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var line []byte
		if err := rows.Scan(&line); err != nil {
			return err
		}
		if _, err := a.Write(append(line, '\n')); err != nil {
			return err
		}
	}
	return rows.Err()
}

type dayWriter interface {
	write(*exportRow) error
	finish() error
}

type jsonlDay struct{ e *json.Encoder }

func (d jsonlDay) write(r *exportRow) error { return d.e.Encode(r) }
func (d jsonlDay) finish() error            { return nil }

type csvDay struct{ w *csv.Writer }

func (d csvDay) write(r *exportRow) error {
	id := func(v core.ID) string {
		if v.IsZero() {
			return ""
		}
		return v.String()
	}
	when := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.UTC().Format(time.RFC3339Nano)
	}
	names := make([]string, len(r.Files))
	for i, f := range r.Files {
		names[i] = f.Name
	}
	rec := []string{id(r.ID), itoa(r.Seq), r.CreatedAt.Format(time.RFC3339Nano), r.Team, r.Channel, id(r.UserID), r.Username, r.Email, id(r.RootID), r.Kind,
		r.Body, string(r.Props), r.Priority, when(r.EditedAt), when(r.DeletedAt), string(r.Revisions), string(r.Reactions), strings.Join(names, "; "), string(r.Moves)}
	for i := range rec {
		rec[i] = csvSafe(rec[i])
	}
	return d.w.Write(rec)
}
func (d csvDay) finish() error { d.w.Flush(); return d.w.Error() }

// emlDay is one RFC 5322 message holding a channel's day as a plain-text transcript.
type emlDay struct{ q *quotedprintable.Writer }

func (d emlDay) write(r *exportRow) error {
	var b strings.Builder
	fmt.Fprintf(&b, "[%s] %s <%s> id=%s", r.CreatedAt.Format(time.RFC3339), r.Username, r.Email, r.ID)
	if !r.RootID.IsZero() {
		fmt.Fprintf(&b, " reply-to=%s", r.RootID)
	}
	if r.EditedAt != nil {
		fmt.Fprintf(&b, " edited=%s", r.EditedAt.UTC().Format(time.RFC3339))
	}
	if r.DeletedAt != nil {
		fmt.Fprintf(&b, " deleted=%s", r.DeletedAt.UTC().Format(time.RFC3339))
	}
	b.WriteString("\n" + r.Body + "\n")
	var revs []struct {
		Action, Body string
		At           time.Time
	}
	if err := json.Unmarshal(r.Revisions, &revs); err != nil {
		return err
	}
	for _, v := range revs {
		fmt.Fprintf(&b, "  before %s at %s: %s\n", v.Action, v.At.UTC().Format(time.RFC3339), v.Body)
	}
	for _, f := range r.Files {
		fmt.Fprintf(&b, "  attachment: %s (%d bytes, sha256 %s)\n", f.Name, f.Size, f.SHA256)
	}
	b.WriteString("\n")
	_, err := io.WriteString(d.q, b.String())
	return err
}
func (d emlDay) finish() error { return d.q.Close() }

func newDayWriter(format string, w io.Writer, host string, r *exportRow) (dayWriter, error) {
	switch format {
	case "csv":
		c := csv.NewWriter(w)
		return csvDay{c}, c.Write([]string{"id", "seq", "createdAt", "team", "channel", "userId", "username", "email", "rootId", "kind", "body", "props", "priority", "editedAt", "deletedAt", "revisions", "reactions", "files", "moves"})
	case "eml":
		day := r.CreatedAt.Truncate(24 * time.Hour)
		subject := fmt.Sprintf("%s %s", strings.TrimPrefix(r.Team+"/"+r.Channel, "/"), day.Format(time.DateOnly))
		subject = strings.NewReplacer("\r", " ", "\n", " ").Replace(subject)
		_, err := fmt.Fprintf(w, "From: Idaten export <export@%s>\r\nTo: Compliance <compliance@%s>\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s.%s@%s>\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n",
			host, host, mime.QEncoding.Encode("utf-8", subject), day.Format(time.RFC1123Z), r.ChannelID, day.Format("20060102"), host)
		return emlDay{quotedprintable.NewWriter(w)}, err
	}
	e := json.NewEncoder(w)
	e.SetEscapeHTML(false)
	return jsonlDay{e}, nil
}
