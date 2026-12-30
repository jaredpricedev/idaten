package admin

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"idaten/internal/core"
)

type obj = map[string]any

// mattermostExport writes a zip shaped like `mmctl export create` output.
func mattermostExport(t *testing.T, extraPosts ...obj) string {
	t.Helper()
	var lines bytes.Buffer
	enc := json.NewEncoder(&lines)
	line := func(kind string, v any) {
		key := kind
		if err := enc.Encode(obj{"type": kind, key: v}); err != nil {
			t.Fatal(err)
		}
	}
	const t0 = int64(1_700_000_000_000)
	enc.Encode(obj{"type": "version", "version": 1, "info": obj{"generator": "mattermost-server", "version": "11.2.0"}})
	line("role", obj{"name": "system_user"})
	line("team", obj{"name": "platform", "display_name": "Platform", "type": "O", "allow_open_invite": true, "description": "d"})
	line("team", obj{"name": "other", "display_name": "Other", "type": "I"})
	line("channel", obj{"team": "platform", "name": "town-square", "display_name": "Town Square", "type": "O", "header": "hi", "purpose": ""})
	line("channel", obj{"team": "platform", "name": "secret-ops", "display_name": "Secret Ops", "type": "P", "header": "", "purpose": "p"})
	line("channel", obj{"team": "platform", "name": "old", "display_name": "Old", "type": "O", "deleted_at": t0})
	line("channel", obj{"team": "other", "name": "elsewhere", "display_name": "Elsewhere", "type": "O"})
	user := func(name, email string, deleted int64, teams ...obj) {
		line("user", obj{"username": name, "email": email, "first_name": strings.ToUpper(name[:1]), "last_name": "Person", "position": "Engineer",
			"roles": "system_user", "delete_at": deleted, "military_time": "true", "notify_props": obj{"mention_keys": name + ",deploy"}, "teams": teams})
	}
	member := func(team, roles string, channels ...string) obj {
		var cs []obj
		for _, c := range channels {
			cs = append(cs, obj{"name": c, "roles": "channel_user", "notify_props": obj{"desktop": "mention", "mark_unread": "all"}})
		}
		return obj{"name": team, "roles": roles, "channels": cs}
	}
	user("alice", "Alice@Example.mil", 0, member("platform", "team_user team_admin", "town-square", "secret-ops", "old"))
	user("bob", "bob@example.mil", 0, member("platform", "team_user", "town-square", "secret-ops"), member("other", "team_user", "elsewhere"))
	user("_Weird Name!", "weird@example.mil", 0, member("platform", "team_user", "town-square"))
	user("taken", "taken-mm@example.mil", 0, member("platform", "team_user", "town-square"))
	user("existing", "already@example.mil", 0, member("platform", "team_user", "town-square"))
	user("leaver", "leaver@example.mil", t0+5000, member("platform", "team_user", "secret-ops"))
	line("bot", obj{"username": "ci-bot", "owner": "alice", "display_name": "CI"})

	post := func(channel, user, msg string, at int64, more obj) {
		p := obj{"team": "platform", "channel": channel, "user": user, "message": msg, "create_at": at, "type": "", "props": obj{}, "edit_at": 0}
		for k, v := range more {
			p[k] = v
		}
		line("post", p)
	}
	// Deliberately out of time order.
	post("town-square", "bob", "second", t0+2000, obj{"is_pinned": true, "flagged_by": []string{"alice"}})
	post("town-square", "alice", "first, hello @_Weird Name! and @taken.", t0+1000, obj{
		"reactions": []obj{{"user": "bob", "emoji_name": "+1", "create_at": t0 + 1500}},
		"replies": []obj{
			{"user": "bob", "message": "a reply", "create_at": t0 + 3000, "type": "", "attachments": []obj{{"path": "20231114/teams/noteam/x/notes.txt"}, {"path": "../../etc/passwd"}}},
			{"user": "ghost", "message": "from a deleted account", "create_at": t0 + 4000, "type": ""},
		},
		"attachments": []obj{{"path": "20231114/teams/noteam/x/pic.png"}, {"path": "20231114/missing.bin"}}})
	post("secret-ops", "leaver", "private history", t0+2500, nil)
	post("secret-ops", "alice", "joined", t0+100, obj{"type": "system_join_channel"})
	post("town-square", "ci-bot", "build ok", t0+3500, obj{"props": obj{"from_webhook": "true", "override_username": "ci", "attachments": []obj{{"text": "green"}}}})
	post("town-square", "taken", "dup", t0+6000, nil)
	post("town-square", "taken", "dup", t0+6000, nil) // two identical posts in the same millisecond are both kept
	for _, p := range extraPosts {
		line("post", p)
	}
	line("emoji", obj{"name": "party", "image": "emoji/abc/image"})
	line("direct_channel", obj{"participants": []obj{{"username": "alice"}, {"username": "bob"}}, "header": "h"})
	line("direct_channel", obj{"members": []string{"alice", "bob", "_Weird Name!"}})
	line("direct_post", obj{"channel_members": []string{"bob", "alice"}, "user": "bob", "message": "psst", "create_at": t0 + 7000, "type": "",
		"replies": []obj{{"user": "alice", "message": "what", "create_at": t0 + 8000, "type": ""}}, "reactions": nil, "attachments": nil})
	line("direct_post", obj{"channel_members": []string{"alice", "bob", "_Weird Name!"}, "user": "alice", "message": "group hi", "create_at": t0 + 9000, "type": ""})

	var pic bytes.Buffer
	png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 800, 600)))
	path := filepath.Join(t.TempDir(), "export.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for name, data := range map[string][]byte{
		"import.jsonl":                           lines.Bytes(),
		"data/20231114/teams/noteam/x/pic.png":   pic.Bytes(),
		"data/20231114/teams/noteam/x/notes.txt": []byte("notes"),
		"data/emoji/abc/image":                   pic.Bytes(),
	} {
		w, _ := z.Create(name)
		w.Write(data)
	}
	z.Close()
	f.Close()
	return path
}

func (e env) snapshot() string {
	var parts []string
	for _, t := range []string{"users", "teams", "team_members", "channels", "channel_members", "messages", "files", "reactions", "saved_messages", "threads_followed", "custom_emoji", "import_map"} {
		parts = append(parts, fmt.Sprintf("%s=%d", t, e.count(`SELECT count(*) FROM `+t)))
	}
	return strings.Join(parts, " ")
}

func TestImportMattermost(t *testing.T) {
	e := setup(t)
	// Accounts that already exist: one with the same email, one that owns a username the export uses.
	existing := e.User("existing-already")
	e.Exec(`UPDATE users SET email='already@example.mil' WHERE id=$1`, existing.ID)
	e.User("taken")
	path := mattermostExport(t)

	before := e.snapshot()
	var out bytes.Buffer
	if err := runImport(bg, e.App, []string{path, "--dry-run"}, &out); err != nil {
		t.Fatal(err)
	}
	if e.snapshot() != before {
		t.Fatalf("dry run wrote something: %s\n%s", e.snapshot(), out.String())
	}

	out.Reset()
	if err := runImport(bg, e.App, []string{path}, &out); err != nil {
		t.Fatal(err, out.String())
	}
	log := out.String()
	for _, want := range []string{"@_weird name! -> @weird-name-", "@taken -> @taken-2", "attachments missing", "deleted placeholders", "role definitions"} {
		if want == "deleted placeholders" {
			want = "deactivated placeholders"
		}
		if !strings.Contains(log, want) {
			t.Errorf("summary lacks %q:\n%s", want, log)
		}
	}
	after := e.snapshot()

	one := func(sql string, a ...any) string {
		var s string
		if err := e.App.DB.QueryRow(bg, sql, a...).Scan(&s); err != nil {
			t.Fatal(err, sql)
		}
		return s
	}
	// Order: seq follows the original time, not the order in the file.
	if got := one(`SELECT string_agg(split_part(body,',',1),'|' ORDER BY seq) FROM messages`); got != "joined|first|second|private history|a reply|build ok|from a deleted account|dup|dup|psst|what|group hi" {
		t.Errorf("order: %s", got)
	}
	if got := one(`SELECT body FROM messages WHERE body LIKE 'first%'`); !strings.Contains(got, "@taken-2.") {
		t.Errorf("mention not rewritten: %s", got)
	}
	if got := one(`SELECT reply_count::text || ' ' || (created_at='2023-11-14 22:13:21Z')::text || ' ' || (last_reply_seq=(SELECT max(seq) FROM messages r WHERE r.root_id=m.id))::text FROM messages m WHERE body LIKE 'first%'`); got != "2 true true" {
		t.Errorf("thread root: %s", got)
	}
	if n := e.count(`SELECT count(*) FROM channel_members m JOIN channels c ON c.id=m.channel_id WHERE m.last_read_seq<c.last_seq OR m.mention_count>0`); n != 0 {
		t.Errorf("%d memberships show imported history as unread", n)
	}
	if n := e.count(`SELECT count(*) FROM message_changes`); n != 0 || e.count(`SELECT count(*) FROM reactions`) == 0 {
		t.Errorf("%d changes listed for messages that are new with everything on them", n)
	}
	if n := e.count(`SELECT count(*) FROM threads_followed f JOIN messages r ON r.id=f.root_id WHERE f.last_read_seq<r.last_reply_seq`); n != 0 {
		t.Errorf("%d threads show as unread", n)
	}
	// Town Square became general, the private channel stayed private, the archived one stayed archived.
	if got := one(`SELECT string_agg(c.slug||':'||c.kind||':'||(c.archived_at IS NOT NULL), ' ' ORDER BY c.slug) FROM channels c JOIN teams t ON t.id=c.team_id WHERE t.slug='platform'`); got != "general:public:false old:public:true secret-ops:private:false" {
		t.Errorf("channels: %s", got)
	}
	if got := one(`SELECT string_agg(kind, ' ' ORDER BY kind) FROM channels WHERE team_id IS NULL`); got != "dm group" {
		t.Errorf("direct channels: %s", got)
	}
	if got := one(`SELECT auth_source||' '||email||' '||(oidc_subject IS NULL)||' '||(prefs->>'clock24') FROM users WHERE username='alice'`); got != "import alice@example.mil true true" {
		t.Errorf("alice: %s", got)
	}
	if e.count(`SELECT count(*) FROM users WHERE username IN ('leaver','ghost') AND deactivated_at IS NOT NULL`) != 2 {
		t.Error("deactivated accounts came in active")
	}
	if e.count(`SELECT count(*) FROM channel_members m JOIN users u ON u.id=m.user_id WHERE u.username='leaver'`) != 1 {
		t.Error("the leaver lost their channel memberships")
	}
	if got := one(`SELECT u.kind||' '||o.username FROM users u JOIN users o ON o.id=u.owner_id WHERE u.username='ci-bot'`); got != "bot alice" {
		t.Errorf("bot: %s", got)
	}
	if e.count(`SELECT count(*) FROM users WHERE email='already@example.mil'`) != 1 {
		t.Error("the existing account was duplicated")
	}
	if got := one(`SELECT props->>'overrideName' FROM messages WHERE body='build ok'`); got != "ci" {
		t.Errorf("webhook props: %s", got)
	}
	if got := one(`SELECT emoji FROM reactions`); got != "thumbsup" {
		t.Errorf("reaction: %s", got)
	}
	if got := one(`SELECT string_agg(name||':'||mime||':'||has_thumb, ' ' ORDER BY name) FROM files WHERE message_id IS NOT NULL`); got != "notes.txt:text/plain:false pic.png:image/png:true" {
		t.Errorf("files: %s", got)
	}
	var keys []string
	rows, _ := e.App.DB.Query(bg, `SELECT storage_key FROM files`)
	for rows.Next() {
		var k string
		rows.Scan(&k)
		keys = append(keys, k)
	}
	rows.Close()
	for _, k := range keys {
		if !e.stored(k) {
			t.Error("missing blob", k)
		}
	}
	// A DM opened in Idaten finds the imported one.
	var alice, bob core.ID
	e.App.DB.QueryRow(bg, `SELECT (SELECT id FROM users WHERE username='alice'),(SELECT id FROM users WHERE username='bob')`).Scan(&alice, &bob)
	dmKey := one(`SELECT slug FROM channels WHERE kind='dm'`)
	if want := directSlug(alice, bob); dmKey != want {
		t.Errorf("dm slug %s, want %s", dmKey, want)
	}

	// Running it again changes nothing, including someone's later departure.
	e.Exec(`DELETE FROM channel_members WHERE user_id=$1 AND channel_id=(SELECT id FROM channels WHERE slug='secret-ops')`, bob)
	after = e.snapshot()
	out.Reset()
	if err := runImport(bg, e.App, []string{path}, &out); err != nil {
		t.Fatal(err)
	}
	if e.snapshot() != after || !strings.Contains(out.String(), "nothing new") {
		t.Errorf("second run changed things:\n %s\n %s\n%s", after, e.snapshot(), out.String())
	}

	// An interrupted run (some messages missing from the map and the table) is completed.
	e.Exec(`DELETE FROM import_map WHERE kind='post' AND id IN (SELECT id FROM messages WHERE body IN ('psst','what','group hi'))`)
	e.Exec(`DELETE FROM messages WHERE body IN ('what')`)
	e.Exec(`DELETE FROM messages WHERE body IN ('psst','group hi')`)
	if err := runImport(bg, e.App, []string{path}, &out); err != nil {
		t.Fatal(err)
	}
	if e.snapshot() != after {
		t.Errorf("resume: %s, want %s", e.snapshot(), after)
	}

	// A newer export adds only what is new.
	newer := mattermostExport(t, obj{"team": "platform", "channel": "town-square", "user": "alice", "message": "later", "create_at": int64(1_700_000_100_000), "type": ""})
	count := e.count(`SELECT count(*) FROM messages`)
	if err := runImport(bg, e.App, []string{newer}, &out); err != nil {
		t.Fatal(err)
	}
	if e.count(`SELECT count(*) FROM messages`) != count+1 {
		t.Error("incremental import did not add exactly the new post")
	}
}

func TestImportOneTeam(t *testing.T) {
	e := setup(t)
	var out bytes.Buffer
	if err := runImport(bg, e.App, []string{"--team", "platform", mattermostExport(t)}, &out); err != nil {
		t.Fatal(err, out.String())
	}
	if e.count(`SELECT count(*) FROM teams`) != 1 || e.count(`SELECT count(*) FROM channels WHERE team_id IS NULL`) != 0 || e.count(`SELECT count(*) FROM messages`) != 9 {
		t.Error(e.snapshot(), out.String())
	}
}
