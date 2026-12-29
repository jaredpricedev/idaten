package admin

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"muster/internal/core"
	"muster/internal/files"

	"github.com/jackc/pgx/v5"
)

// `muster import` loads a Mattermost bulk export (mmctl export create) in two passes. The first reads the file once,
// creating teams, channels, people and memberships and staging every post. The second inserts the staged posts in time
// order. import_map records what was done, so running it again, or after an interruption, adds only what is missing.

const (
	importSource = "mattermost"
	importLock   = 727278
	stageBatch   = 1000
	insertBatch  = 300
)

// ───────── the export's shapes: field names and JSON types as the file holds them
//
// Checked on December 28, 2026 against an export made with `mmctl export create` on Mattermost Team Edition 11.11.6,
// which holds every field below except priority, requested_ack, acknowledgements and acknowledged_at: those need a paid
// licence, and are named as Mattermost's public API reference names them. See docs/PROVENANCE.md before adding a field.

type mmLine struct {
	Type          string     `json:"type"`
	Version       int        `json:"version"`
	Team          *mmTeam    `json:"team"`
	Channel       *mmChannel `json:"channel"`
	User          *mmUser    `json:"user"`
	Bot           *mmBot     `json:"bot"`
	Post          *mmPost    `json:"post"`
	DirectChannel *mmDirect  `json:"direct_channel"`
	DirectPost    *mmPost    `json:"direct_post"`
	Emoji         *mmEmoji   `json:"emoji"`
}
type mmTeam struct {
	Name            string `json:"name"`
	DisplayName     string `json:"display_name"`
	Type            string `json:"type"`
	Description     string `json:"description"`
	AllowOpenInvite bool   `json:"allow_open_invite"`
}
type mmChannel struct {
	Team        string `json:"team"`
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Type        string `json:"type"`
	Header      string `json:"header"`
	Purpose     string `json:"purpose"`
	DeletedAt   int64  `json:"deleted_at"`
}
type mmUser struct {
	Username  string `json:"username"`
	Email     string `json:"email"`
	Nickname  string `json:"nickname"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Position  string `json:"position"`
	Roles     string `json:"roles"`
	DeleteAt  int64  `json:"delete_at"`
	Military  string `json:"military_time"`
	Notify    *struct {
		MentionKeys string `json:"mention_keys"`
	} `json:"notify_props"`
	Teams []mmMembership `json:"teams"`
}
type mmMembership struct {
	Name     string `json:"name"`
	Roles    string `json:"roles"`
	Channels []struct {
		Name   string `json:"name"`
		Roles  string `json:"roles"`
		Notify *struct {
			Desktop    string `json:"desktop"`
			MarkUnread string `json:"mark_unread"`
		} `json:"notify_props"`
	} `json:"channels"`
}
type mmBot struct {
	Username    string `json:"username"`
	Owner       string `json:"owner"`
	DisplayName string `json:"display_name"`
	DeleteAt    int64  `json:"delete_at"`
}
type mmDirect struct {
	Members      []string `json:"members"`
	Participants []struct {
		Username string `json:"username"`
	} `json:"participants"`
	Header string `json:"header"`
}
type mmPost struct {
	Team           string         `json:"team"`
	Channel        string         `json:"channel"`
	ChannelMembers []string       `json:"channel_members"`
	User           string         `json:"user"`
	Type           string         `json:"type"`
	Message        string         `json:"message"`
	Props          map[string]any `json:"props"`
	CreateAt       int64          `json:"create_at"`
	EditAt         int64          `json:"edit_at"`
	FlaggedBy      []string       `json:"flagged_by"`
	IsPinned       bool           `json:"is_pinned"`
	Reactions      []struct {
		User     string `json:"user"`
		CreateAt int64  `json:"create_at"`
		Emoji    string `json:"emoji_name"`
	} `json:"reactions"`
	Replies     []mmPost `json:"replies"`
	Attachments []struct {
		Path string `json:"path"`
	} `json:"attachments"`
	Followers []struct {
		User string `json:"user"`
	} `json:"thread_followers"`
	Priority *struct {
		Priority     string `json:"priority"`
		RequestedAck bool   `json:"requested_ack"`
	} `json:"priority"`
	Acks []struct {
		User string `json:"user"`
		At   int64  `json:"acknowledged_at"`
	} `json:"acknowledgements"`
}
type mmEmoji struct {
	Name  string `json:"name"`
	Image string `json:"image"`
}

// staged is a post with every name already resolved, waiting to be inserted.
type staged struct {
	Channel   core.ID        `json:"c"`
	User      core.ID        `json:"u"`
	Kind      string         `json:"k"`
	Body      string         `json:"b"`
	Props     map[string]any `json:"p"`
	CreateAt  int64          `json:"at"`
	EditAt    int64          `json:"ed,omitempty"`
	Pinned    bool           `json:"pin,omitempty"`
	Priority  string         `json:"pr,omitempty"`
	Ack       bool           `json:"ack,omitempty"`
	Reactions []stagedMark   `json:"re,omitempty"`
	Acks      []stagedMark   `json:"acks,omitempty"`
	Saved     []core.ID      `json:"sv,omitempty"`
	Followers []core.ID      `json:"fw,omitempty"`
	Files     []string       `json:"f,omitempty"`
}
type stagedMark struct {
	User  core.ID `json:"u"`
	Emoji string  `json:"e,omitempty"`
	At    int64   `json:"at"`
}

type person struct {
	id          core.ID
	username    string
	deactivated bool
}

type importer struct {
	app      *core.App
	out      io.Writer
	dry      bool
	team     string
	zip      map[string]*zip.File
	zipBase  string
	dir      *os.Root
	known    map[string]core.ID // import_map, without posts: kind + "\x00" + key
	people   map[string]*person // by Mattermost username
	renamed  map[string]string  // lower-case old username to new
	taken    map[string]bool    // usernames chosen during a dry run
	deferred map[string]*mmUser // --team: people outside the team, created only if something refers to them
	teams    map[string]core.ID
	channels map[string]core.ID // "team/name"
	directs  map[string]core.ID // sorted usernames
	stage    [][]any
	ord      int64
	counts   map[string]int
	skipped  map[string]int
}

func (im *importer) skip(reason string)     { im.skipped[reason]++ }
func (im *importer) say(f string, a ...any) { fmt.Fprintf(im.out, f+"\n", a...) }

// ImportMattermost runs `muster import [--dry-run] [--team name] <export.zip|export.jsonl>`.
func ImportMattermost(ctx context.Context, app *core.App, args []string) error {
	return runImport(ctx, app, args, os.Stdout)
}

func runImport(ctx context.Context, app *core.App, args []string, out io.Writer) error {
	fl := flag.NewFlagSet("import", flag.ContinueOnError)
	fl.SetOutput(out)
	dry := fl.Bool("dry-run", false, "read and check the file, write nothing")
	team := fl.String("team", "", "import only this team (its Mattermost name)")
	var files []string
	for rest := args; ; {
		if err := fl.Parse(rest); err != nil {
			return err
		}
		if fl.NArg() == 0 {
			break
		}
		files, rest = append(files, fl.Arg(0)), fl.Args()[1:]
	}
	if len(files) != 1 {
		return errors.New("usage: muster import [--dry-run] [--team name] <export.zip|export.jsonl>")
	}
	im := &importer{app: app, out: out, dry: *dry, team: *team, known: map[string]core.ID{}, people: map[string]*person{}, renamed: map[string]string{},
		taken: map[string]bool{}, deferred: map[string]*mmUser{}, teams: map[string]core.ID{}, channels: map[string]core.ID{}, directs: map[string]core.ID{},
		counts: map[string]int{}, skipped: map[string]int{}}

	lines, closer, err := im.open(files[0])
	if err != nil {
		return err
	}
	defer closer()

	if !im.dry {
		if im.app.Blobs == nil {
			return errors.New("file storage is not configured")
		}
		lock, err := app.DB.Acquire(ctx)
		if err != nil {
			return err
		}
		defer lock.Release()
		var got bool
		if err := lock.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, importLock).Scan(&got); err != nil {
			return fmt.Errorf("is the database migrated? Run muster migrate first: %w", err)
		}
		if !got {
			return errors.New("another import is running against this database")
		}
		defer lock.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, importLock)
		if _, err := app.DB.Exec(ctx, `DELETE FROM import_stage WHERE source=$1`, importSource); err != nil {
			return err
		}
	}
	rows, err := app.DB.Query(ctx, `SELECT kind || chr(1) || external_key, id FROM import_map WHERE source=$1 AND kind<>'post'`, importSource)
	if err != nil {
		return err
	}
	var k string
	var id core.ID
	if _, err := pgx.ForEachRow(rows, []any{&k, &id}, func() error { im.known[k] = id; return nil }); err != nil {
		return err
	}

	if err := im.read(ctx, lines); err != nil {
		return err
	}
	if !im.dry {
		if err := im.flush(ctx); err != nil {
			return err
		}
		if err := im.insert(ctx); err != nil {
			return err
		}
		if _, err := app.DB.Exec(ctx, `DELETE FROM import_stage WHERE source=$1`, importSource); err != nil {
			return err
		}
		app.Audit(nil, "import.completed", "system", importSource, map[string]any{"file": filepath.Base(files[0]), "added": im.counts, "skipped": im.skipped}, "")
	}
	im.summary()
	return nil
}

func (im *importer) summary() {
	if im.dry {
		im.say("\nDry run: nothing was written. A real run would add:")
	} else {
		im.say("\nImport finished. Added:")
	}
	for _, k := range slices.Sorted(maps.Keys(im.counts)) {
		im.say("  %-20s %d", k, im.counts[k])
	}
	if len(im.counts) == 0 {
		im.say("  nothing new")
	}
	if len(im.renamed) > 0 {
		im.say("Usernames changed (mentions in messages are rewritten to match):")
		for _, old := range slices.Sorted(maps.Keys(im.renamed)) {
			im.say("  @%s -> @%s", old, im.renamed[old])
		}
	}
	if len(im.skipped) > 0 {
		im.say("Skipped or changed:")
		for _, k := range slices.Sorted(maps.Keys(im.skipped)) {
			im.say("  %6d  %s", im.skipped[k], k)
		}
	}
}

// ───────── reading the file

func (im *importer) open(name string) (io.Reader, func(), error) {
	if !strings.EqualFold(filepath.Ext(name), ".zip") {
		f, err := os.Open(name)
		if err != nil {
			return nil, nil, err
		}
		if im.dir, err = os.OpenRoot(filepath.Dir(name)); err != nil {
			f.Close()
			return nil, nil, err
		}
		return f, func() { f.Close(); im.dir.Close() }, nil
	}
	z, err := zip.OpenReader(name)
	if err != nil {
		return nil, nil, fmt.Errorf("open %s: %w", name, err)
	}
	im.zip = map[string]*zip.File{}
	var jsonl *zip.File
	for _, f := range z.File {
		im.zip[f.Name] = f
		if strings.HasSuffix(f.Name, ".jsonl") && (jsonl == nil || len(f.Name) < len(jsonl.Name)) {
			jsonl = f
		}
	}
	if jsonl == nil {
		z.Close()
		return nil, nil, fmt.Errorf("%s holds no .jsonl file; is it a Mattermost bulk export?", name)
	}
	if d := path.Dir(jsonl.Name); d != "." {
		im.zipBase = d + "/"
	}
	r, err := jsonl.Open()
	if err != nil {
		z.Close()
		return nil, nil, err
	}
	return r, func() { r.Close(); z.Close() }, nil
}

var errMissing = errors.New("missing")

// attachment opens a file named by the export. Paths are relative to the JSONL, usually under data/, and can never
// leave that directory.
func (im *importer) attachment(p string) (io.ReadCloser, error) {
	p = path.Clean(strings.ReplaceAll(p, "\\", "/"))
	if !fs.ValidPath(p) || p == "." {
		return nil, errMissing
	}
	for _, c := range []string{p, "data/" + p} {
		if im.zip != nil {
			if f := im.zip[im.zipBase+c]; f != nil {
				return f.Open()
			}
		} else if f, err := im.dir.Open(c); err == nil {
			return f, nil
		}
	}
	return nil, errMissing
}

func (im *importer) read(ctx context.Context, r io.Reader) error {
	br := bufio.NewReaderSize(r, 1<<20)
	versioned := false
	for n := 1; ; n++ {
		raw, err := br.ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("line %d: %w", n, err)
		}
		last := err != nil
		if raw = bytes.TrimSpace(raw); len(raw) > 0 {
			var l mmLine
			if uerr := json.Unmarshal(raw, &l); uerr != nil {
				if !versioned {
					return fmt.Errorf("line %d is not JSON; is this a Mattermost bulk export? %w", n, uerr)
				}
				im.skip("lines that are not valid JSON")
			} else {
				if !versioned {
					if l.Type != "version" || l.Version != 1 {
						return errors.New("this is not a version 1 Mattermost bulk export: the first line must be the version line")
					}
					versioned = true
				} else if err := im.line(ctx, &l); err != nil {
					return fmt.Errorf("line %d (%s): %w", n, l.Type, err)
				}
			}
		}
		if n%5000 == 0 {
			im.say("read %d lines", n)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if last {
			if !versioned {
				return errors.New("the file is empty")
			}
			return nil
		}
	}
}

func (im *importer) line(ctx context.Context, l *mmLine) error {
	switch {
	case l.Type == "team" && l.Team != nil:
		return im.addTeam(ctx, l.Team)
	case l.Type == "channel" && l.Channel != nil:
		return im.addChannel(ctx, l.Channel)
	case l.Type == "user" && l.User != nil:
		return im.addUser(ctx, l.User)
	case l.Type == "bot" && l.Bot != nil:
		return im.addBot(ctx, l.Bot)
	case l.Type == "direct_channel" && l.DirectChannel != nil:
		return im.addDirect(ctx, l.DirectChannel)
	case l.Type == "post" && l.Post != nil:
		return im.addPost(ctx, l.Post, false)
	case l.Type == "direct_post" && l.DirectPost != nil:
		return im.addPost(ctx, l.DirectPost, true)
	case l.Type == "emoji" && l.Emoji != nil:
		return im.addEmoji(ctx, l.Emoji)
	case l.Type == "role" || l.Type == "scheme":
		im.skip(l.Type + " definitions (Muster roles are set up in Muster or Keycloak)")
	default:
		im.skip("lines of unsupported type " + core.Truncate(l.Type, 40))
	}
	return nil
}

// ───────── teams and channels

var nonSlug = regexp.MustCompile(`[^a-z0-9-]+`)

func slugOf(name string) string {
	s := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if len(s) > 63 {
		s = strings.TrimRight(s[:63], "-")
	}
	if s == "" {
		sum := sha256.Sum256([]byte(name))
		s = "x-" + hex.EncodeToString(sum[:4])
	}
	return s
}

func clean(s string) string { return strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "�") }

func millis(ms int64) time.Time {
	if ms <= 0 {
		return time.Now()
	}
	return time.UnixMilli(ms).UTC()
}

func (im *importer) find(kind, key string) (core.ID, bool) {
	id, ok := im.known[kind+"\x01"+key]
	return id, ok
}

// remember records a mapping in the same transaction as the thing it names.
func (im *importer) remember(ctx context.Context, tx *core.Tx, kind, key string, id core.ID) error {
	_, err := tx.Exec(ctx, `INSERT INTO import_map(source,kind,external_key,id) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, importSource, kind, key, id)
	if err == nil {
		im.known[kind+"\x01"+key] = id
	}
	return err
}

func (im *importer) addTeam(ctx context.Context, t *mmTeam) error {
	if im.team != "" && !strings.EqualFold(t.Name, im.team) {
		im.skip("teams other than --team")
		return nil
	}
	if id, ok := im.find("team", t.Name); ok {
		im.teams[t.Name] = id
		return nil
	}
	slug := slugOf(t.Name)
	id := core.NewID()
	var existing core.ID
	err := im.app.DB.QueryRow(ctx, `SELECT id FROM teams WHERE slug=$1`, slug).Scan(&existing)
	if err != nil && !core.IsNoRows(err) {
		return err
	}
	found := err == nil
	if found {
		id = existing
		im.skip("teams merged into an existing team with the same address")
	} else {
		im.counts["teams"]++
	}
	im.teams[t.Name] = id
	if im.dry {
		return nil
	}
	return im.app.Tx(ctx, func(tx *core.Tx) error {
		if !found {
			name := clean(t.DisplayName)
			if name == "" {
				name = t.Name
			}
			if _, err := tx.Exec(ctx, `INSERT INTO teams(id,slug,name,description,open) VALUES($1,$2,$3,$4,$5)`, id, slug, name, clean(t.Description), t.AllowOpenInvite && t.Type == "O"); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO channels(id,team_id,kind,slug,name) VALUES($1,$2,'public','general','General')`, core.NewID(), id); err != nil {
				return err
			}
		}
		return im.remember(ctx, tx, "team", t.Name, id)
	})
}

// channelSlug maps Mattermost's default channel onto ours.
func channelSlug(name string) string {
	if name == "town-square" {
		return "general"
	}
	return slugOf(name)
}

func (im *importer) addChannel(ctx context.Context, ch *mmChannel) error {
	team, ok := im.teams[ch.Team]
	if !ok {
		im.skip("channels in teams that were not imported")
		return nil
	}
	key := ch.Team + "/" + ch.Name
	if id, ok := im.find("channel", key); ok {
		im.channels[key] = id
		return nil
	}
	kind := "public"
	if ch.Type == "P" {
		kind = "private"
	}
	slug, name := channelSlug(ch.Name), clean(ch.DisplayName)
	if name == "" {
		name = ch.Name
	}
	id := core.NewID()
	var existing core.ID
	var existingKind string
	err := im.app.DB.QueryRow(ctx, `SELECT id,kind FROM channels WHERE team_id=$1 AND slug=$2`, team, slug).Scan(&existing, &existingKind)
	if err != nil && !core.IsNoRows(err) {
		return err
	}
	found := err == nil
	// Never fold a private channel's history into a public one that happens to share its name.
	if found && existingKind == "public" && kind == "private" {
		sum := sha256.Sum256([]byte(key))
		slug, found = core.Truncate(slug, 50)+"-"+hex.EncodeToString(sum[:4]), false
		im.skip("private channels renamed because a public channel already had the name")
	}
	if found {
		id = existing
		if slug != "general" {
			im.skip("channels merged into an existing channel with the same address")
		}
	} else if slug != "general" { // every team already has one
		im.counts["channels"]++
	}
	im.channels[key] = id
	if im.dry {
		return nil
	}
	var archived *time.Time
	if ch.DeletedAt > 0 {
		t := millis(ch.DeletedAt)
		archived = &t
	}
	return im.app.Tx(ctx, func(tx *core.Tx) error {
		if !found {
			if _, err := tx.Exec(ctx, `INSERT INTO channels(id,team_id,kind,slug,name,purpose,header,archived_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`,
				id, team, kind, slug, name, clean(ch.Purpose), clean(ch.Header), archived); err != nil {
				return err
			}
		} else if slug == "general" {
			// Take over the empty default channel's name and description.
			if _, err := tx.Exec(ctx, `UPDATE channels SET name=$2,purpose=$3,header=$4 WHERE id=$1 AND name='General' AND purpose='' AND header='' AND last_seq=0`,
				id, name, clean(ch.Purpose), clean(ch.Header)); err != nil {
				return err
			}
		}
		return im.remember(ctx, tx, "channel", key, id)
	})
}

// ───────── people

var nonUsername = regexp.MustCompile(`[^a-z0-9._-]+`)

func baseUsername(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimLeft(nonUsername.ReplaceAllString(s, "-"), "._-")
	if len(s) > 64 {
		s = s[:64]
	}
	switch s {
	case "", "channel", "here", "all":
		s = strings.TrimRight("user-"+s, "-")
	}
	return s
}

// freeName picks a username nobody has, adding -2, -3 and so on.
func (im *importer) freeName(ctx context.Context, old string) (string, error) {
	base := baseUsername(old)
	name := base
	for i := 2; ; i++ {
		var taken bool
		if err := im.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE username=$1) OR EXISTS(SELECT 1 FROM groups WHERE name=$1)`, name).Scan(&taken); err != nil {
			return "", err
		}
		if !taken && !im.taken[name] {
			if !strings.EqualFold(name, old) {
				im.renamed[strings.ToLower(old)] = name
			}
			im.taken[name] = true
			return name, nil
		}
		suffix := fmt.Sprintf("-%d", i)
		name = base[:min(len(base), 64-len(suffix))] + suffix
	}
}

func (im *importer) addUser(ctx context.Context, u *mmUser) error {
	if u.Username == "" {
		im.skip("users without a username")
		return nil
	}
	if im.team != "" && !slices.ContainsFunc(u.Teams, func(t mmMembership) bool { return strings.EqualFold(t.Name, im.team) }) {
		im.deferred[u.Username] = u
		return nil
	}
	p, err := im.ensureUser(ctx, u, "person", core.ID{})
	if err != nil {
		return err
	}
	return im.memberships(ctx, u, p)
}

// ensureUser finds or creates the account for an exported user.
func (im *importer) ensureUser(ctx context.Context, u *mmUser, kind string, owner core.ID) (*person, error) {
	if p := im.people[u.Username]; p != nil {
		return p, nil
	}
	if id, ok := im.find("user", u.Username); ok {
		p := &person{id: id}
		if err := im.app.DB.QueryRow(ctx, `SELECT username,deactivated_at IS NOT NULL FROM users WHERE id=$1`, id).Scan(&p.username, &p.deactivated); err != nil {
			return nil, fmt.Errorf("user %s is recorded as imported but is gone: %w", u.Username, err)
		}
		if p.username != strings.ToLower(u.Username) {
			im.renamed[strings.ToLower(u.Username)] = p.username
		}
		im.people[u.Username] = p
		return p, nil
	}
	email := strings.ToLower(strings.TrimSpace(clean(u.Email)))
	if email == "" || kind == "bot" {
		email = baseUsername(u.Username) + "@import.invalid"
		if kind == "person" {
			im.skip("users without an email address (they cannot be linked at first sign-in by email)")
		}
	}
	// Someone who already has an account with this address is that person.
	p := &person{}
	err := im.app.DB.QueryRow(ctx, `SELECT id,username,deactivated_at IS NOT NULL FROM users WHERE lower(email)=$1 AND kind=$2`, email, kind).Scan(&p.id, &p.username, &p.deactivated)
	switch {
	case err == nil:
		im.skip("users matched to an existing account by email (their profile is left as it is)")
		if p.username != strings.ToLower(u.Username) {
			im.renamed[strings.ToLower(u.Username)] = p.username
		}
		im.people[u.Username] = p
		if im.dry {
			return p, nil
		}
		return p, im.app.Tx(ctx, func(tx *core.Tx) error { return im.remember(ctx, tx, "user", u.Username, p.id) })
	case !core.IsNoRows(err):
		return nil, err
	}
	p.id = core.NewID()
	if p.username, err = im.freeName(ctx, u.Username); err != nil {
		return nil, err
	}
	p.deactivated = u.DeleteAt > 0
	im.people[u.Username] = p
	im.counts[map[string]string{"person": "users", "bot": "bots"}[kind]]++
	if im.dry {
		return p, nil
	}
	display := strings.TrimSpace(clean(u.FirstName + " " + u.LastName))
	if display == "" {
		display = clean(u.Nickname)
	}
	guest := slices.Contains(strings.Fields(u.Roles), "system_guest")
	if slices.Contains(strings.Fields(u.Roles), "system_admin") {
		im.skip("system admin roles not carried over (grant them in Keycloak)")
	}
	prefs := map[string]any{}
	if u.Military != "" {
		prefs["clock24"] = u.Military == "true"
	}
	if u.Notify != nil {
		var keys []string
		for _, k := range strings.Split(u.Notify.MentionKeys, ",") {
			if k = strings.TrimSpace(clean(k)); k != "" && !strings.EqualFold(strings.TrimPrefix(k, "@"), u.Username) && len(keys) < 30 {
				keys = append(keys, k)
			}
		}
		if keys != nil {
			prefs["keywords"] = keys
		}
	}
	source := "import" // the first Keycloak sign-in with the same verified email or username takes this account over
	if kind == "bot" {
		source = "bot"
	}
	var deactivated *time.Time
	if p.deactivated {
		t := millis(u.DeleteAt)
		deactivated = &t
	}
	var ownerArg any
	if !owner.IsZero() {
		ownerArg = owner
	}
	return p, im.app.Tx(ctx, func(tx *core.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO users(id,username,email,display_name,title,kind,is_guest,auth_source,prefs,owner_id,deactivated_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
			p.id, p.username, email, display, core.Truncate(clean(u.Position), 128), kind, guest, source, prefs, ownerArg, deactivated); err != nil {
			return fmt.Errorf("user %s: %w", u.Username, err)
		}
		return im.remember(ctx, tx, "user", u.Username, p.id)
	})
}

// person resolves a username referred to by a post, reaction or direct channel. Accounts missing from the export get
// a deactivated placeholder, so their history keeps its author.
func (im *importer) person(ctx context.Context, name string) (*person, error) {
	if name == "" {
		return nil, nil
	}
	if p := im.people[name]; p != nil {
		return p, nil
	}
	if u := im.deferred[name]; u != nil {
		return im.ensureUser(ctx, u, "person", core.ID{})
	}
	if _, ok := im.find("user", name); !ok {
		im.skip("users referred to but not in the export (created as deactivated placeholders)")
		return im.ensureUser(ctx, &mmUser{Username: name, DeleteAt: time.Now().UnixMilli()}, "person", core.ID{})
	}
	return im.ensureUser(ctx, &mmUser{Username: name}, "person", core.ID{})
}

func (im *importer) addBot(ctx context.Context, b *mmBot) error {
	if im.team != "" {
		im.deferred[b.Username] = &mmUser{Username: b.Username, Nickname: b.DisplayName, DeleteAt: b.DeleteAt}
		return nil
	}
	var owner core.ID
	if p := im.people[b.Owner]; p != nil {
		owner = p.id
	}
	_, err := im.ensureUser(ctx, &mmUser{Username: b.Username, Nickname: b.DisplayName, DeleteAt: b.DeleteAt}, "bot", owner)
	return err
}

// join adds someone to a channel once. A later run does not add back someone who has left since.
func (im *importer) join(ctx context.Context, tx *core.Tx, channel core.ID, p *person, role string) (bool, error) {
	key := channel.String() + "|" + p.id.String()
	if _, done := im.find("member", key); done {
		return false, nil
	}
	if p.deactivated {
		// AddChannelMember refuses deactivated accounts, but their place in old conversations is history worth keeping.
		if _, err := tx.Exec(ctx, `INSERT INTO channel_members(channel_id,user_id,role,last_read_seq) SELECT id,$2,$3,last_seq FROM channels WHERE id=$1 ON CONFLICT DO NOTHING`, channel, p.id, role); err != nil {
			return false, err
		}
	} else if err := tx.AddChannelMember(ctx, channel, p.id, role, "manual"); err != nil {
		var ce *core.Error
		if !errors.As(err, &ce) {
			return false, err
		}
		im.skip("memberships refused: " + ce.Msg)
		return false, nil
	}
	return true, im.remember(ctx, tx, "member", key, channel)
}

func roleOf(roles, admin string) string {
	if slices.Contains(strings.Fields(roles), admin) {
		return "admin"
	}
	return "member"
}

func (im *importer) memberships(ctx context.Context, u *mmUser, p *person) error {
	if im.dry {
		return nil
	}
	return im.app.Tx(ctx, func(tx *core.Tx) error {
		for _, t := range u.Teams {
			team, ok := im.teams[t.Name]
			if !ok {
				continue
			}
			key := "team:" + team.String() + "|" + p.id.String()
			if _, done := im.find("member", key); !done {
				role := roleOf(t.Roles, "team_admin")
				if p.deactivated {
					if _, err := tx.Exec(ctx, `INSERT INTO team_members(team_id,user_id,role) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, team, p.id, role); err != nil {
						return err
					}
				} else if err := tx.AddTeamMember(ctx, team, p.id, role, "manual"); err != nil {
					return err
				}
				if err := im.remember(ctx, tx, "member", key, team); err != nil {
					return err
				}
				im.counts["team memberships"]++
			}
			for _, c := range t.Channels {
				ch, ok := im.channels[t.Name+"/"+c.Name]
				if !ok {
					im.skip("memberships of channels not in the export")
					continue
				}
				added, err := im.join(ctx, tx, ch, p, roleOf(c.Roles, "channel_admin"))
				if err != nil {
					return err
				}
				// AddTeamMember may have joined general a moment ago, so apply the role and preferences either way.
				if _, done := im.find("member", ch.String()+"|"+p.id.String()); !done {
					continue
				}
				if added {
					im.counts["channel memberships"]++
					notify, muted := "default", false
					if c.Notify != nil {
						notify = map[string]string{"all": "all", "mention": "mentions", "none": "none"}[c.Notify.Desktop]
						if notify == "" {
							notify = "default"
						}
						muted = c.Notify.MarkUnread == "mention"
					}
					if _, err := tx.Exec(ctx, `UPDATE channel_members SET role=$3,notify=$4,muted=$5 WHERE channel_id=$1 AND user_id=$2`, ch, p.id, roleOf(c.Roles, "channel_admin"), notify, muted); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
}

// direct returns the direct or group message for a set of usernames, creating it as the chat API would.
func (im *importer) direct(ctx context.Context, names []string, header string) (core.ID, error) {
	names = slices.Clone(names)
	slices.Sort(names)
	names = slices.Compact(names)
	key := strings.Join(names, " ")
	if id, ok := im.directs[key]; ok {
		return id, nil
	}
	if len(names) == 0 || len(names) > 8 {
		im.skip("group messages with no members or more than 8")
		im.directs[key] = core.ID{}
		return core.ID{}, nil
	}
	var members []*person
	for _, n := range names {
		p, err := im.person(ctx, n)
		if err != nil {
			return core.ID{}, err
		}
		if p != nil {
			members = append(members, p)
		}
	}
	ids := make([]core.ID, len(members))
	for i, p := range members {
		ids[i] = p.id
	}
	slug, kind := directSlug(ids...), "dm"
	if len(ids) > 2 {
		kind = "group"
	}
	id := core.NewID()
	var existing core.ID
	err := im.app.DB.QueryRow(ctx, `SELECT id FROM channels WHERE team_id IS NULL AND slug=$1`, slug).Scan(&existing)
	if err != nil && !core.IsNoRows(err) {
		return id, err
	}
	found := err == nil
	if found {
		id = existing
	} else {
		im.counts["direct and group messages"]++
	}
	im.directs[key] = id
	if im.dry {
		return id, nil
	}
	return id, im.app.Tx(ctx, func(tx *core.Tx) error {
		if !found {
			if _, err := tx.Exec(ctx, `INSERT INTO channels(id,kind,slug,header) VALUES($1,$2,$3,$4)`, id, kind, slug, clean(header)); err != nil {
				return err
			}
		}
		for _, p := range members {
			if _, err := im.join(ctx, tx, id, p, "member"); err != nil {
				return err
			}
		}
		return nil
	})
}

func (im *importer) addDirect(ctx context.Context, d *mmDirect) error {
	if im.team != "" {
		im.skip("direct and group messages (not part of a team, so left out with --team)")
		return nil
	}
	names := d.Members
	for _, p := range d.Participants {
		names = append(names, p.Username)
	}
	_, err := im.direct(ctx, names, d.Header)
	return err
}

// ───────── emoji

var emojiChars = regexp.MustCompile(`^[a-z0-9_+-]{1,64}$`)

func (im *importer) addEmoji(ctx context.Context, e *mmEmoji) error {
	name := strings.ToLower(e.Name)
	if !emojiChars.MatchString(name) {
		im.skip("custom emoji with names Muster does not allow")
		return nil
	}
	var exists bool
	if err := im.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM custom_emoji WHERE name=$1)`, name).Scan(&exists); err != nil {
		return err
	}
	if exists {
		if _, ok := im.find("emoji", name); !ok {
			im.skip("custom emoji whose name is already in use")
		}
		return nil
	}
	f, err := im.spool(e.Image, 1<<20)
	if err != nil {
		im.skip("custom emoji with a missing or oversized image")
		return nil
	}
	defer f.close()
	if !strings.HasPrefix(f.mime, "image/") || f.mime == "image/svg+xml" {
		im.skip("custom emoji that are not PNG, JPEG, GIF or WebP")
		return nil
	}
	im.counts["custom emoji"]++
	if im.dry {
		return nil
	}
	id := core.NewID()
	key := "files/import/" + id.String()
	if err := im.app.Blobs.Put(ctx, key, f.f, f.size, f.mime); err != nil {
		return err
	}
	return im.app.Tx(ctx, func(tx *core.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO files(id,purpose,name,mime,size,sha256,storage_key) VALUES($1,'emoji',$2,$3,$4,$5,$6)`, id, name, f.mime, f.size, f.sum, key); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO custom_emoji(name,file_id) VALUES($1,$2)`, name, id); err != nil {
			return err
		}
		return im.remember(ctx, tx, "emoji", name, id)
	})
}

type spooled struct {
	f         *os.File
	size      int64
	sum, mime string
}

func (s *spooled) close() { s.f.Close() }

// spool copies an attachment to an unlinked temporary file, hashing and sniffing it on the way.
func (im *importer) spool(p string, limit int64) (*spooled, error) {
	r, err := im.attachment(p)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	f, err := os.CreateTemp("", "muster-import-*")
	if err != nil {
		return nil, err
	}
	os.Remove(f.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(r, limit+1))
	if err == nil && n > limit {
		err = errors.New("too large")
	}
	head := make([]byte, 512)
	var k int
	if err == nil {
		if k, err = f.ReadAt(head, 0); errors.Is(err, io.EOF) {
			err = nil
		}
	}
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	t, _, _ := mime.ParseMediaType(http.DetectContentType(head[:k]))
	return &spooled{f, n, hex.EncodeToString(h.Sum(nil)), t}, nil
}

// ───────── posts

var mention = regexp.MustCompile(`@[A-Za-z0-9][A-Za-z0-9._-]*`)

// rewriteMentions follows renamed usernames into message text.
func (im *importer) rewriteMentions(body string) string {
	if len(im.renamed) == 0 {
		return body
	}
	return mention.ReplaceAllStringFunc(body, func(m string) string {
		name, tail := m[1:], ""
		for name != "" {
			if n, ok := im.renamed[strings.ToLower(name)]; ok {
				return "@" + n + tail
			}
			last := name[len(name)-1]
			if last != '.' && last != '-' && last != '_' {
				break
			}
			name, tail = name[:len(name)-1], string(last)+tail
		}
		return m
	})
}

var systemTypes = map[string]string{
	"system_join_channel": "join", "system_leave_channel": "leave", "system_add_to_channel": "added", "system_remove_from_channel": "removed",
	"system_join_team": "join", "system_leave_team": "leave", "system_add_to_team": "added", "system_remove_from_team": "removed",
	"system_header_change": "header", "system_purpose_change": "purpose", "system_displayname_change": "rename", "system_channel_deleted": "archived",
}

var emojiAlias = map[string]string{"+1": "thumbsup", "-1": "thumbsdown"}

func (im *importer) addPost(ctx context.Context, p *mmPost, direct bool) error {
	var channel core.ID
	if direct {
		if im.team != "" {
			im.skip("direct and group messages (not part of a team, so left out with --team)")
			return nil
		}
		var err error
		if channel, err = im.direct(ctx, p.ChannelMembers, ""); err != nil {
			return err
		}
	} else {
		if im.team != "" && !strings.EqualFold(p.Team, im.team) {
			im.skip("posts in teams other than --team")
			return nil
		}
		channel = im.channels[p.Team+"/"+p.Channel]
	}
	if channel.IsZero() {
		im.skip("posts in channels that were not imported")
		return nil
	}
	root, err := im.stagePost(ctx, p, channel, 0, 0)
	if err != nil || root == 0 {
		if root == 0 && len(p.Replies) > 0 {
			im.skipped["replies to skipped posts"] += len(p.Replies)
		}
		return err
	}
	for i := range p.Replies {
		if _, err := im.stagePost(ctx, &p.Replies[i], channel, root, p.CreateAt); err != nil {
			return err
		}
	}
	return nil
}

// stagePost resolves one post and queues it. It returns the post's position in the stage, or 0 when it was skipped.
func (im *importer) stagePost(ctx context.Context, p *mmPost, channel core.ID, rootOrd, rootAt int64) (int64, error) {
	author, err := im.person(ctx, p.User)
	if err != nil {
		return 0, err
	}
	if author == nil || p.CreateAt <= 0 {
		im.skip("posts without an author or time")
		return 0, nil
	}
	s := staged{Channel: channel, User: author.id, Kind: "user", Body: clean(p.Message), Props: map[string]any{}, CreateAt: p.CreateAt, EditAt: p.EditAt, Pinned: p.IsPinned}
	switch {
	case strings.HasPrefix(p.Type, "system_"):
		s.Kind = "system"
		t := systemTypes[p.Type]
		if t == "" {
			t = strings.TrimPrefix(p.Type, "system_")
		}
		s.Props["system"] = map[string]any{"type": t}
	default:
		s.Body = im.rewriteMentions(s.Body)
	}
	for from, to := range map[string]string{"override_username": "overrideName", "override_icon_url": "overrideIcon", "attachments": "attachments"} {
		if v, ok := p.Props[from]; ok && v != nil {
			s.Props[to] = v
		}
	}
	if len(p.Attachments) == 0 && s.Body == "" && s.Props["attachments"] == nil {
		im.skip("empty posts, such as ones from plugins that are not supported")
		return 0, nil
	}
	if p.Priority != nil {
		if p.Priority.Priority == "urgent" || p.Priority.Priority == "important" {
			s.Priority = p.Priority.Priority
		}
		s.Ack = p.Priority.RequestedAck
	}
	mark := func(name, emoji string, at int64) (stagedMark, bool, error) {
		u, err := im.person(ctx, name)
		if err != nil || u == nil {
			return stagedMark{}, false, err
		}
		return stagedMark{u.id, emoji, at}, true, nil
	}
	for _, r := range p.Reactions {
		e := clean(r.Emoji)
		if a, ok := emojiAlias[e]; ok {
			e = a
		}
		m, ok, err := mark(r.User, e, r.CreateAt)
		if err != nil {
			return 0, err
		}
		if ok && e != "" {
			s.Reactions = append(s.Reactions, m)
		}
	}
	for _, a := range p.Acks {
		m, ok, err := mark(a.User, "", a.At)
		if err != nil {
			return 0, err
		}
		if ok {
			s.Acks = append(s.Acks, m)
		}
	}
	for _, name := range p.FlaggedBy {
		u, err := im.person(ctx, name)
		if err != nil {
			return 0, err
		}
		if u != nil {
			s.Saved = append(s.Saved, u.id)
		}
	}
	for _, f := range p.Followers {
		u, err := im.person(ctx, f.User)
		if err != nil {
			return 0, err
		}
		if u != nil {
			s.Followers = append(s.Followers, u.id)
		}
	}
	for _, a := range p.Attachments {
		s.Files = append(s.Files, a.Path)
	}
	im.ord++
	if im.dry {
		im.counts["posts in the file"]++
		for _, f := range s.Files {
			if r, err := im.attachment(f); err != nil {
				im.skip("attachments missing from the export")
			} else {
				r.Close()
				im.counts["attachments in the file"]++
			}
		}
		return im.ord, nil
	}
	// A root is known by channel, author and time; a reply also by its root's time. The text's hash orders the rare
	// posts that share all of those.
	base := channel.String() + "|" + author.id.String() + "|" + itoa(p.CreateAt)
	var rootArg *int64
	if rootOrd != 0 {
		base += "|" + itoa(rootAt)
		rootArg = &rootOrd
	}
	sum := sha256.Sum256([]byte(p.Message))
	data, err := json.Marshal(s)
	if err != nil {
		return 0, err
	}
	im.stage = append(im.stage, []any{importSource, im.ord, rootArg, max(p.CreateAt, rootAt), base, hex.EncodeToString(sum[:8]), data})
	if len(im.stage) >= stageBatch {
		return im.ord, im.flush(ctx)
	}
	return im.ord, nil
}

func (im *importer) flush(ctx context.Context) error {
	if len(im.stage) == 0 {
		return nil
	}
	_, err := im.app.DB.CopyFrom(ctx, pgx.Identifier{"import_stage"}, []string{"source", "ord", "root_ord", "sort_at", "base", "hash", "data"}, pgx.CopyFromRows(im.stage))
	im.stage = im.stage[:0]
	return err
}

type pending struct {
	ord          int64
	key, rootKey string
	s            staged
	id           core.ID
	files        []newFile
}

type newFile struct {
	id        core.ID
	name, key string
	mime, sum string
	size      int64
	w, h      *int
	thumb     bool
}

// insert writes the staged posts in time order, a batch per transaction.
func (im *importer) insert(ctx context.Context) error {
	db := im.app.DB
	if _, err := db.Exec(ctx, `UPDATE import_stage s SET key=x.key FROM (
		SELECT ord, base || '#' || row_number() OVER (PARTITION BY base ORDER BY hash, ord) AS key FROM import_stage WHERE source=$1) x
		WHERE s.source=$1 AND s.ord=x.ord`, importSource); err != nil {
		return err
	}
	var total, done int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM import_stage WHERE source=$1`, importSource).Scan(&total); err != nil {
		return err
	}
	var afterAt, afterOrd int64 = -1, -1
	for {
		type row struct {
			pending
			at   int64
			data []byte
		}
		rows, err := collect(ctx, db, func(r *row) []any { return []any{&r.ord, &r.at, &r.key, &r.rootKey, &r.data} },
			`SELECT s.ord,s.sort_at,s.key,COALESCE(r.key,''),s.data FROM import_stage s LEFT JOIN import_stage r ON r.source=s.source AND r.ord=s.root_ord
			 WHERE s.source=$1 AND (s.sort_at,s.ord)>($2,$3) ORDER BY s.sort_at,s.ord LIMIT `+itoa(insertBatch), importSource, afterAt, afterOrd)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		afterAt, afterOrd = rows[len(rows)-1].at, rows[len(rows)-1].ord
		var keys []string
		for _, r := range rows {
			keys = append(keys, r.key, r.rootKey)
		}
		ids := map[string]core.ID{}
		mapped, err := db.Query(ctx, `SELECT external_key,id FROM import_map WHERE source=$1 AND kind='post' AND external_key=ANY($2)`, importSource, keys)
		if err != nil {
			return err
		}
		var k string
		var id core.ID
		if _, err := pgx.ForEachRow(mapped, []any{&k, &id}, func() error { ids[k] = id; return nil }); err != nil {
			return err
		}
		var batch []*pending
		for i := range rows {
			p := &rows[i].pending
			if _, ok := ids[p.key]; ok {
				continue
			}
			if err := json.Unmarshal(rows[i].data, &p.s); err != nil {
				return err
			}
			p.id = core.NewID()
			ids[p.key] = p.id
			batch = append(batch, p)
		}
		if err := im.insertPosts(ctx, batch, ids); err != nil {
			return err
		}
		done += len(rows)
		if done == total || done%(insertBatch*10) == 0 {
			im.say("messages %d of %d", done, total)
		}
	}
}

// storeFiles uploads a post's attachments before the transaction that records them.
func (im *importer) storeFiles(ctx context.Context, p *pending) error {
	for _, ref := range p.s.Files {
		f, err := im.spool(ref, 4<<30)
		if errors.Is(err, errMissing) {
			im.skip("attachments missing from the export")
			continue
		}
		if err != nil {
			im.skip("attachments that could not be read")
			continue
		}
		nf := newFile{id: core.NewID(), name: attachmentName(ref), mime: f.mime, sum: f.sum, size: f.size}
		nf.key = "files/import/" + nf.id.String()
		thumb, w, h := files.Preview(f.f, f.mime)
		nf.w, nf.h = w, h
		if _, err = f.f.Seek(0, io.SeekStart); err == nil {
			err = im.app.Blobs.Put(ctx, nf.key, f.f, f.size, f.mime)
		}
		f.close()
		if err != nil {
			return fmt.Errorf("store attachment %s: %w", nf.name, err)
		}
		if thumb != nil {
			if err := im.app.Blobs.Put(ctx, nf.key+".thumb", bytes.NewReader(thumb), int64(len(thumb)), http.DetectContentType(thumb)); err != nil {
				return fmt.Errorf("store thumbnail of %s: %w", nf.name, err)
			}
			nf.thumb = true
		}
		p.files = append(p.files, nf)
	}
	return nil
}

func attachmentName(p string) string {
	n := safeName(clean(p))
	n = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, n)
	if r := []rune(n); len(r) > 200 {
		n = string(r[len(r)-200:])
	}
	if strings.TrimSpace(n) == "" {
		return "file"
	}
	return n
}

func (im *importer) insertPosts(ctx context.Context, batch []*pending, ids map[string]core.ID) (err error) {
	if len(batch) == 0 {
		return nil
	}
	for _, p := range batch {
		if err := im.storeFiles(ctx, p); err != nil {
			return err
		}
	}
	defer func() {
		if err == nil {
			return
		}
		ctx := context.WithoutCancel(ctx)
		for _, p := range batch {
			for _, f := range p.files {
				im.app.Blobs.Delete(ctx, f.key)
				im.app.Blobs.Delete(ctx, f.key+".thumb")
			}
		}
	}()
	added := map[string]int{}
	err = im.app.Tx(ctx, func(tx *core.Tx) error {
		// Sequence numbers are drawn under the event lock, as for live messages.
		if err := tx.LockOrder(ctx); err != nil {
			return err
		}
		// A new message is one entry in the list of changes; the reactions it comes with are not more of them.
		if _, err := tx.Exec(ctx, `SELECT set_config('muster.importing','on',true)`); err != nil {
			return err
		}
		b := &pgx.Batch{}
		var channels, roots, posted []core.ID
		for _, p := range batch {
			s := p.s
			var root any
			if p.rootKey != "" {
				id, ok := ids[p.rootKey]
				if !ok {
					return fmt.Errorf("a reply's root post is missing from the import")
				}
				root = id
				roots = append(roots, id)
			}
			var edited, pinned *time.Time
			var pinnedBy any
			if s.EditAt > 0 {
				t := millis(s.EditAt)
				edited = &t
			}
			if s.Pinned {
				t := millis(s.CreateAt)
				pinned, pinnedBy = &t, s.User
			}
			b.Queue(`INSERT INTO messages(id,seq,channel_id,user_id,root_id,kind,body,props,priority,ack_requested,edited_at,pinned_at,pinned_by,created_at)
				VALUES($1,nextval('message_seq'),$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
				p.id, s.Channel, s.User, root, s.Kind, s.Body, s.Props, s.Priority, s.Ack, edited, pinned, pinnedBy, millis(s.CreateAt))
			b.Queue(`INSERT INTO import_map(source,kind,external_key,id) VALUES($1,'post',$2,$3)`, importSource, p.key, p.id)
			for _, f := range p.files {
				b.Queue(`INSERT INTO files(id,user_id,channel_id,message_id,purpose,name,mime,size,sha256,width,height,has_thumb,storage_key,created_at)
					VALUES($1,$2,$3,$4,'message',$5,$6,$7,$8,$9,$10,$11,$12,$13)`, f.id, s.User, s.Channel, p.id, f.name, f.mime, f.size, f.sum, f.w, f.h, f.thumb, f.key, millis(s.CreateAt))
				added["attachments"]++
			}
			for _, r := range s.Reactions {
				b.Queue(`INSERT INTO reactions(message_id,user_id,emoji,created_at) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, p.id, r.User, r.Emoji, millis(r.At))
				added["reactions"]++
			}
			for _, a := range s.Acks {
				b.Queue(`INSERT INTO acknowledgements(message_id,user_id,created_at) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, p.id, a.User, millis(a.At))
			}
			for _, u := range s.Saved {
				b.Queue(`INSERT INTO saved_messages(user_id,message_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, u, p.id)
				added["saved messages"]++
			}
			// Everyone who wrote in a thread or followed it follows it here.
			follow := s.Followers
			if root != nil {
				follow = append(follow, s.User)
				b.Queue(`INSERT INTO threads_followed(root_id,user_id) SELECT $1,user_id FROM messages WHERE id=$1 ON CONFLICT DO NOTHING`, root)
				added["replies"]++
			}
			target := any(p.id)
			if root != nil {
				target = root
			}
			for _, u := range follow {
				b.Queue(`INSERT INTO threads_followed(root_id,user_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, target, u)
			}
			channels = append(channels, s.Channel)
			posted = append(posted, p.id)
			added["messages"]++
		}
		if err := tx.SendBatch(ctx, b).Close(); err != nil {
			return err
		}
		if err := recountThreads(ctx, tx, roots); err != nil {
			return err
		}
		// History arrives already read.
		for _, q := range []struct {
			sql string
			ids []core.ID
		}{
			{`UPDATE channels c SET last_seq=GREATEST(c.last_seq,x.seq), last_message_at=GREATEST(c.last_message_at,x.at), created_at=LEAST(c.created_at,x.first)
				FROM (SELECT channel_id, max(seq) AS seq, max(created_at) AS at, min(created_at) AS first FROM messages WHERE id=ANY($1) GROUP BY 1) x WHERE c.id=x.channel_id`, posted},
			{`UPDATE channel_members m SET last_read_seq=c.last_seq, mention_count=0 FROM channels c WHERE c.id=m.channel_id AND c.id=ANY($1)`, channels},
			{`UPDATE threads_followed f SET last_read_seq=r.last_reply_seq, mention_count=0 FROM messages r WHERE r.id=f.root_id AND r.id=ANY($1) AND r.last_reply_seq IS NOT NULL`, append(roots, posted...)},
		} {
			if _, err := tx.Exec(ctx, q.sql, q.ids); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		for k, n := range added {
			im.counts[k] += n
		}
	}
	return err
}

// directSlug is the address the server gives a direct or group message in POST /direct.
func directSlug(members ...core.ID) string {
	ids := slices.Clone(members)
	slices.SortFunc(ids, func(a, b core.ID) int { return slices.Compare(a[:], b[:]) })
	ids = slices.Compact(ids)
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = id.String()
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, ",")))
	return hex.EncodeToString(sum[:])
}
