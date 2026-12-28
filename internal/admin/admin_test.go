package admin

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"muster/internal/config"
	"muster/internal/core"
	"muster/internal/core/coretest"
	"muster/internal/files"
)

type env struct {
	*coretest.Env
	s *service
}

func setup(t *testing.T) env {
	t.Helper()
	e := coretest.New(t, Register)
	blobs, err := files.NewBlobs(config.Storage{Driver: "disk", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	e.App.Blobs = blobs
	return env{e, &service{app: e.App}}
}

var bg = context.Background()

func (e env) msg(ch core.ID, u *core.User, body string, ageDays int, root core.ID) core.ID {
	e.T.Helper()
	id := core.NewID()
	var r any
	if !root.IsZero() {
		r = root
	}
	e.Exec(`INSERT INTO messages(id,seq,channel_id,user_id,root_id,body,created_at) VALUES($1,nextval('message_seq'),$2,$3,$4,$5,now()-make_interval(days=>$6))`, id, ch, u.ID, r, body, ageDays)
	if !root.IsZero() {
		e.Exec(`UPDATE messages SET reply_count=reply_count+1 WHERE id=$1`, root)
	}
	return id
}

func (e env) count(sql string, a ...any) int {
	e.T.Helper()
	var n int
	if err := e.App.DB.QueryRow(bg, sql, a...).Scan(&n); err != nil {
		e.T.Fatal(err)
	}
	return n
}

func (e env) file(ch core.ID, u *core.User, msg core.ID, name, content string) (core.ID, string) {
	e.T.Helper()
	id := core.NewID()
	key := "files/test/" + id.String()
	if err := e.App.Blobs.Put(bg, key, strings.NewReader(content), int64(len(content)), "text/plain"); err != nil {
		e.T.Fatal(err)
	}
	var m any
	if !msg.IsZero() {
		m = msg
	}
	sum := sha256.Sum256([]byte(content))
	e.Exec(`INSERT INTO files(id,user_id,channel_id,message_id,name,mime,size,sha256,storage_key) VALUES($1,$2,$3,$4,$5,'text/plain',$6,$7,$8)`, id, u.ID, ch, m, name, len(content), hex.EncodeToString(sum[:]), key)
	return id, key
}

func (e env) stored(key string) bool {
	body, _, _, err := e.App.Blobs.Get(bg, key, "")
	if err != nil {
		return false
	}
	body.Close()
	return true
}

func TestPermissionsOnEveryRoute(t *testing.T) {
	e := setup(t)
	plain, viewer := e.User("plain"), e.User("viewer1", "viewer")
	officer, root := e.User("officer", "compliance_officer"), e.User("root", "system_admin")
	id := core.NewID().String()
	routes := []struct{ method, path, perm string }{
		{"GET", "/admin/overview", "settings.read"}, {"GET", "/admin/settings", "settings.read"}, {"PUT", "/admin/settings", "settings.manage"},
		{"GET", "/admin/users", "users.read"}, {"PATCH", "/admin/users/" + id, "users.manage"}, {"POST", "/admin/users/" + id + "/sign-out", "users.manage"},
		{"GET", "/admin/roles", "roles.manage"}, {"POST", "/admin/roles", "roles.manage"}, {"PUT", "/admin/roles/x", "roles.manage"}, {"DELETE", "/admin/roles/x", "roles.manage"}, {"GET", "/admin/permissions", "roles.manage"},
		{"GET", "/admin/groups", "groups.manage"}, {"POST", "/admin/groups", "groups.manage"}, {"PATCH", "/admin/groups/" + id, "groups.manage"}, {"DELETE", "/admin/groups/" + id, "groups.manage"},
		{"PUT", "/admin/groups/" + id + "/members", "groups.manage"}, {"GET", "/admin/groups/" + id + "/links", "groups.manage"}, {"POST", "/admin/groups/" + id + "/links", "groups.manage"}, {"DELETE", "/admin/group-links/" + id, "groups.manage"},
		{"GET", "/admin/teams", "teams.manage"},
		{"GET", "/admin/audit", "audit.read"}, {"GET", "/admin/audit/export", "audit.read"},
		{"GET", "/admin/legal-holds", "compliance.manage"}, {"POST", "/admin/legal-holds", "compliance.manage"}, {"POST", "/admin/legal-holds/" + id + "/release", "compliance.manage"},
		{"GET", "/admin/exports", "compliance.manage"}, {"POST", "/admin/exports", "compliance.manage"}, {"GET", "/admin/exports/" + id + "/download", "compliance.manage"},
		{"GET", "/admin/review/channels/" + id + "/messages", "compliance.manage"}, {"POST", "/admin/spillage/" + id + "/remove", "compliance.manage"},
		{"GET", "/admin/retention/preview", "compliance.manage"}, {"GET", "/admin/terms", "settings.manage"}, {"POST", "/admin/terms", "settings.manage"},
	}
	status := func(u *core.User, method, path string) int {
		var body io.Reader
		if method != "GET" && method != "DELETE" {
			body = strings.NewReader("{}")
		}
		req, _ := http.NewRequest(method, e.Srv.URL+"/api/v1"+path, body)
		if u != nil {
			req.Header.Set("X-Test-User", u.ID.String())
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	for _, r := range routes {
		if got := status(nil, r.method, r.path); got != 401 {
			t.Errorf("anonymous %s %s: %d", r.method, r.path, got)
		}
		for _, u := range []*core.User{plain, viewer, officer, root} {
			got := status(u, r.method, r.path)
			if allowed := u.Can(r.perm); allowed && (got == 403 || got >= 500) || !allowed && got != 403 {
				t.Errorf("%s %s %s: %d, holds %s: %v", u.Username, r.method, r.path, got, r.perm, allowed)
			}
		}
	}
	// Two permissions open the list of channels: managing teams, and compliance work on channels one is not in.
	for u, want := range map[*core.User]int{nil: 401, plain: 403, viewer: 403, officer: 200, root: 200} {
		if got := status(u, "GET", "/admin/channels"); got != want {
			t.Errorf("GET /admin/channels: %d, want %d", got, want)
		}
	}
	if got := status(nil, "GET", "/public"); got != 200 {
		t.Errorf("GET /public without sign-in: %d", got)
	}
}

func TestRolesAndAccounts(t *testing.T) {
	e := setup(t)
	root, mgr, other := e.User("root", "system_admin"), e.User("mgr", "user_manager"), e.User("bob")
	auditor := e.User("auditor", "viewer")
	patch := func(want int, as *core.User, who *core.User, body map[string]any) {
		t.Helper()
		e.Must(want, as, "PATCH", "/admin/users/"+who.ID.String(), body, nil)
	}
	patch(403, mgr, other, map[string]any{"roles": []string{"system_admin"}}) // only system admins grant roles
	patch(403, mgr, mgr, map[string]any{"roles": []string{"system_admin"}})
	patch(403, mgr, root, map[string]any{"deactivated": true}) // and only they touch other admins
	patch(403, mgr, auditor, map[string]any{"isGuest": true})
	e.Must(403, mgr, "POST", "/admin/users/"+root.ID.String()+"/sign-out", nil, nil)
	patch(403, mgr, mgr, map[string]any{"attributes": map[string][]string{"clearance": {"top-secret"}}})
	patch(409, root, root, map[string]any{"roles": []string{}}) // the last system admin stays one
	patch(409, root, root, map[string]any{"deactivated": true})

	bot := core.NewID()
	e.Exec(`INSERT INTO users(id,username,email,kind,owner_id,auth_source) VALUES($1,'bobbot','bot@x.test','bot',$2,'bot')`, bot, other.ID)
	e.Exec(`INSERT INTO sessions(id,token_hash,user_id,expires_at) VALUES($1,'h1',$2,now()+interval '1 hour')`, core.NewID(), other.ID)
	e.Exec(`INSERT INTO access_tokens(id,user_id,token_hash,name) VALUES($1,$2,'t1','x')`, core.NewID(), other.ID)
	patch(200, mgr, other, map[string]any{"deactivated": true})
	if n := e.count(`SELECT (SELECT count(*) FROM sessions)+(SELECT count(*) FROM access_tokens)`); n != 0 {
		t.Errorf("sessions and tokens left after deactivation: %d", n)
	}
	if e.count(`SELECT count(*) FROM users WHERE id=$1 AND deactivated_at IS NOT NULL`, bot) != 1 {
		t.Error("the bot of a deactivated person is still active")
	}
	if e.count(`SELECT count(*) FROM events WHERE type='session.revoked' AND target=$1`, other.ID) == 0 {
		t.Error("no session.revoked event: open sockets stay open")
	}

	// A role editor cannot give away what they do not hold.
	e.Exec(`INSERT INTO roles(name,display_name,permissions) VALUES('editor','Editor','{roles.manage}')`)
	ed := e.User("ed", "editor")
	e.Must(403, ed, "POST", "/admin/roles", map[string]any{"name": "sneaky", "permissions": []string{"compliance.manage"}}, nil)
}

func TestGroupLinksCannotBeUsedToEscalate(t *testing.T) {
	e := setup(t)
	root, mgr, bob := e.User("root", "system_admin"), e.User("mgr", "user_manager"), e.User("bob")
	team := e.Team("eng", root, mgr, bob)
	secret := e.Channel(team, "private", "secret", root)

	var g group
	e.Must(201, mgr, "POST", "/admin/groups", map[string]any{"name": "sre"}, &g)
	base := "/admin/groups/" + g.ID.String()
	e.Must(403, mgr, "POST", base+"/links", map[string]any{"kind": "role", "target": "system_admin"}, nil)
	e.Must(403, mgr, "POST", base+"/links", map[string]any{"kind": "channel", "target": secret.String()}, nil)
	var link groupLink
	e.Must(201, root, "POST", base+"/links", map[string]any{"kind": "channel", "target": secret.String()}, &link)
	e.Must(403, mgr, "PUT", base+"/members", map[string]any{"userIds": []core.ID{mgr.ID}}, nil)

	e.Must(204, root, "PUT", base+"/members", map[string]any{"userIds": []core.ID{bob.ID}}, nil)
	member := func() int {
		return e.count(`SELECT count(*) FROM channel_members WHERE channel_id=$1 AND user_id=$2`, secret, bob.ID)
	}
	if member() != 1 {
		t.Fatal("the channel link did not add the group member")
	}
	e.Must(204, root, "DELETE", "/admin/group-links/"+link.ID.String(), nil, nil)
	if member() != 0 {
		t.Fatal("removing the link left the member it added")
	}
}

func TestSettings(t *testing.T) {
	e := setup(t)
	root := e.User("root", "system_admin")
	e.Must(422, root, "PUT", "/admin/settings", map[string]any{"retention": map[string]any{"auditDays": 1}}, nil)
	e.Must(422, root, "PUT", "/admin/settings", map[string]any{"classification": map[string]any{"enabled": true, "system": "nope"}}, nil)
	var out Settings
	e.Must(200, root, "PUT", "/admin/settings", map[string]any{"site": map[string]any{"name": "Ops chat"}}, &out)
	if out.Site.Name != "Ops chat" || out.Site.EditWindowSeconds != -1 || !out.Site.AllowBurnOnRead {
		t.Errorf("a partial update lost other fields: %+v", out.Site)
	}
	var pub publicSettings
	e.Must(200, nil, "GET", "/public", nil, &pub)
	if pub.SiteName != "Ops chat" || pub.Classification.Enabled || len(pub.Classification.Markings) != 11 {
		t.Errorf("public settings: %+v", pub)
	}
	e.Exec(`INSERT INTO teams(id,slug,name) VALUES($1,'t','t')`, core.NewID())
	e.Exec(`INSERT INTO channels(id,team_id,kind,slug,classification) SELECT $1,id,'public','x','secret' FROM teams`, core.NewID())
	e.Must(409, root, "PUT", "/admin/settings", map[string]any{"classification": map[string]any{"markings": []Marking{}}}, nil)
}

func TestHoldBeatsRetention(t *testing.T) {
	e := setup(t)
	root, alice, bob := e.User("root", "system_admin"), e.User("alice"), e.User("bob")
	team := e.Team("eng", root, alice, bob)
	ch, other, heldCh := e.Channel(team, "public", "a", alice, bob), e.Channel(team, "public", "b", bob), e.Channel(team, "public", "c", bob)

	old := e.msg(ch, bob, "old", 100, core.ID{})
	fresh := e.msg(ch, bob, "fresh", 1, core.ID{})
	byHeld := e.msg(ch, alice, "from a held person", 100, core.ID{})
	inHeldChannel := e.msg(heldCh, bob, "in a held channel", 100, core.ID{})
	liveRoot := e.msg(other, bob, "old root, new reply", 100, core.ID{})
	liveReply := e.msg(other, bob, "new", 1, liveRoot)
	deadRoot := e.msg(other, bob, "old root", 100, core.ID{})
	deadReply := e.msg(other, bob, "old reply", 99, deadRoot)
	heldReplyRoot := e.msg(other, bob, "root of a held reply", 100, core.ID{})
	heldReply := e.msg(other, alice, "held reply", 99, heldReplyRoot)
	_, oldKey := e.file(ch, bob, old, "old.txt", "old file")
	_, heldKey := e.file(ch, alice, byHeld, "held.txt", "held file")
	_, looseKey := e.file(ch, alice, core.ID{}, "loose.txt", "held person's upload")
	e.Exec(`UPDATE files SET created_at=now()-interval '100 days'`)
	// Edit history and deleted messages past the grace period, held and not.
	e.Exec(`INSERT INTO message_revisions(id,message_id,body,action,created_at) VALUES($1,$2,'v0','edit',now()-interval '90 days'),($3,$4,'v0','edit',now()-interval '90 days')`, core.NewID(), fresh, core.NewID(), byHeld)
	gone := e.msg(heldCh, bob, "", 5, core.ID{})
	e.Exec(`UPDATE messages SET deleted_at=now()-interval '40 days' WHERE id=$1`, gone)
	e.Exec(`INSERT INTO audit_log(at,actor_id,action) VALUES(now()-interval '200 days',$1,'held.entry'),(now()-interval '200 days',$2,'free.entry')`, alice.ID, bob.ID)

	var h hold
	e.Must(201, root, "POST", "/admin/legal-holds", map[string]any{"name": "case 7", "userIds": []core.ID{alice.ID}, "channelIds": []core.ID{heldCh}}, &h)
	if h.MessageCount != 4 {
		t.Errorf("hold covers %d messages, want 4", h.MessageCount)
	}
	e.Must(200, root, "PUT", "/admin/settings", map[string]any{"retention": map[string]any{"messageDays": 30, "fileDays": 30, "auditDays": 90, "purgeDeletedDays": 30}}, nil)

	var pre struct{ Messages, Files, Held int }
	e.Must(200, root, "GET", "/admin/retention/preview", nil, &pre)
	if err := e.s.retention(bg); err != nil {
		t.Fatal(err)
	}
	exists := func(id core.ID) bool { return e.count(`SELECT count(*) FROM messages WHERE id=$1`, id) == 1 }
	for name, c := range map[string]struct {
		id   core.ID
		keep bool
	}{"old": {old, false}, "fresh": {fresh, true}, "held person": {byHeld, true}, "held channel": {inHeldChannel, true}, "held deleted": {gone, true},
		"root with live reply": {liveRoot, true}, "live reply": {liveReply, true}, "dead root": {deadRoot, false}, "dead reply": {deadReply, false},
		"root of held reply": {heldReplyRoot, true}, "held reply": {heldReply, true}} {
		if exists(c.id) != c.keep {
			t.Errorf("%s: exists=%v, want %v", name, exists(c.id), c.keep)
		}
	}
	// old, deadRoot, deadReply and the old.txt attachment go.
	if pre.Messages != 3 || pre.Files != 1 || pre.Held != 4 {
		t.Errorf("preview %+v", pre)
	}
	if e.stored(oldKey) || !e.stored(heldKey) || !e.stored(looseKey) {
		t.Errorf("blobs: expired %v, held attachment %v, held upload %v", e.stored(oldKey), e.stored(heldKey), e.stored(looseKey))
	}
	if e.count(`SELECT count(*) FROM message_revisions WHERE message_id=$1`, fresh) != 0 || e.count(`SELECT count(*) FROM message_revisions WHERE message_id=$1`, byHeld) != 1 {
		t.Error("revision purge did not follow the hold")
	}
	if e.count(`SELECT count(*) FROM audit_log WHERE action='held.entry'`) != 1 || e.count(`SELECT count(*) FROM audit_log WHERE action='free.entry'`) != 0 {
		t.Error("audit purge did not follow the hold")
	}

	// Spillage on held content needs an explicit override.
	path := "/admin/spillage/" + byHeld.String() + "/remove"
	e.Must(409, root, "POST", path, map[string]any{"reason": "x"}, nil)
	e.Must(204, root, "POST", path, map[string]any{"reason": "x", "overrideHold": true}, nil)

	// Released, the rest goes on the next run.
	e.Must(200, root, "POST", "/admin/legal-holds/"+h.ID.String()+"/release", nil, nil)
	if err := e.s.retention(bg); err != nil {
		t.Fatal(err)
	}
	if exists(inHeldChannel) || exists(heldReply) || e.stored(looseKey) {
		t.Error("released content was not purged")
	}
}

func TestSpillageLeavesNoTrace(t *testing.T) {
	pgDump, err := exec.LookPath("pg_dump")
	if err != nil {
		t.Skip("pg_dump is not on PATH")
	}
	e := setup(t)
	root, bob := e.User("root", "system_admin"), e.User("bob")
	team := e.Team("eng", root, bob)
	ch := e.Channel(team, "private", "ops", bob, root)
	const secret = "ZEBRA-SPILL <9911> \"quoted\"\nsecond & line"
	const marker = "ZEBRA-SPILL"
	id := e.msg(ch, bob, secret, 0, core.ID{})
	e.Exec(`INSERT INTO message_revisions(id,message_id,body,props,action) VALUES($1,$2,$3,'{}','edit')`, core.NewID(), id, secret+" (before edit)")
	e.Exec(`UPDATE messages SET props=jsonb_build_object('previews',jsonb_build_array(jsonb_build_object('title',$2::text))) WHERE id=$1`, id, secret)
	_, key := e.file(ch, bob, id, marker+".txt", secret)
	if err := e.App.Blobs.Put(bg, key+".thumb", strings.NewReader("thumb"), 5, "image/png"); err != nil {
		t.Fatal(err)
	}
	if err := e.App.Tx(bg, func(tx *core.Tx) error {
		return tx.Emit(bg, core.ToChannel(ch), "message.new", map[string]any{"message": map[string]any{"id": id, "body": secret}})
	}); err != nil {
		t.Fatal(err)
	}
	e.Exec(`INSERT INTO notification_queue(user_id,message_id,kind,payload) VALUES($1,$2,'email',jsonb_build_object('text',$3::text))`, root.ID, id, secret)
	e.Exec(`INSERT INTO webhook_deliveries(webhook_id,payload) VALUES($1,jsonb_build_object('text',$2::text))`, core.NewID(), secret)
	board := core.NewID()
	e.Exec(`INSERT INTO boards(id,team_id,name) VALUES($1,$2,'b')`, board, team)
	e.Exec(`INSERT INTO cards(id,board_id,column_id,position,title,body,message_id) VALUES($1,$2,'a',1,$3,$3,$4)`, core.NewID(), board, secret, id)
	e.Exec(`INSERT INTO drafts(user_id,channel_id,body) VALUES($1,$2,$3)`, root.ID, ch, "quoting: "+secret)
	forward := e.msg(ch, root, "fyi", 0, core.ID{})
	e.Exec(`UPDATE messages SET props=jsonb_build_object('forwarded',jsonb_build_object('messageId',$2::text),'attachments',jsonb_build_array(jsonb_build_object('text',$3::text))) WHERE id=$1`, forward, id.String(), secret)
	copied := e.msg(ch, root, "he said "+secret, 0, core.ID{})

	var out struct {
		PossibleCopies []copyRef `json:"possibleCopies"`
	}
	e.Must(422, root, "POST", "/admin/spillage/"+id.String()+"/remove", map[string]any{}, nil)
	e.Must(200, root, "POST", "/admin/spillage/"+id.String()+"/remove", map[string]any{"reason": "INC-1"}, &out)
	if len(out.PossibleCopies) != 1 || out.PossibleCopies[0].MessageID != copied {
		t.Errorf("possible copies: %+v", out.PossibleCopies)
	}
	// Someone else's message repeating the text is theirs to remove; then nothing is left.
	e.Must(204, root, "POST", "/admin/spillage/"+copied.String()+"/remove", map[string]any{"reason": "INC-1"}, nil)

	dump, err := exec.Command(pgDump, "--inserts", e.App.Cfg.DatabaseURL).Output()
	if err != nil {
		t.Fatal(err)
	}
	if i := bytes.Index(dump, []byte(marker)); i >= 0 {
		t.Fatalf("the removed text is still in the database: …%s…", dump[max(0, i-200):min(len(dump), i+100)])
	}
	if e.stored(key) || e.stored(key+".thumb") {
		t.Error("the file or its thumbnail is still stored")
	}
	if e.count(`SELECT count(*) FROM messages WHERE id=$1 AND props->>'dataRemoved'='true' AND body=''`, id) != 1 {
		t.Error("no tombstone")
	}
	if e.count(`SELECT count(*) FROM events WHERE type='message.updated' AND data->'message'->>'id'=$1`, id.String()) != 1 {
		t.Error("clients were not told to drop it")
	}
	sum := sha256.Sum256([]byte(secret))
	if e.count(`SELECT count(*) FROM audit_log WHERE action='spillage.removed' AND target_id=$1 AND detail->>'sha256'=$2`, id.String(), hex.EncodeToString(sum[:])) != 1 {
		t.Error("the audit entry does not carry the hash of the removed text")
	}
}

func TestExportClaimedOnceRestartsAndNeutralisesFormulas(t *testing.T) {
	e := setup(t)
	root, bob := e.User("root", "system_admin"), e.User("bob")
	team := e.Team("eng", root, bob)
	ch := e.Channel(team, "private", "ops", bob)
	id := e.msg(ch, bob, `=HYPERLINK("http://evil","x")`, 0, core.ID{})
	e.Exec(`INSERT INTO message_revisions(id,message_id,body,action) VALUES($1,$2,'first draft','edit')`, core.NewID(), id)
	e.file(ch, bob, id, "../../evil.txt", "attached")

	var x export
	e.Must(201, root, "POST", "/admin/exports", map[string]any{"name": "case", "format": "csv", "includeFiles": true, "channelIds": []core.ID{ch}}, &x)

	var wg sync.WaitGroup
	got := make(chan *claimed, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := e.s.claimExport(bg)
			if err != nil {
				t.Error(err)
			}
			got <- c
		}()
	}
	wg.Wait()
	a, b := <-got, <-got
	if (a == nil) == (b == nil) {
		t.Fatalf("two workers: claims %v and %v, want exactly one", a, b)
	}
	// The claiming pod dies: once its lease runs out another takes over.
	if c, _ := e.s.claimExport(bg); c != nil {
		t.Fatal("claimed while the lease was live")
	}
	e.Exec(`UPDATE compliance_exports SET locked_until=now()-interval '1 second'`)
	if ran, err := e.s.runExport(bg); !ran || err != nil {
		t.Fatal(ran, err)
	}
	if n := e.count(`SELECT count(*) FROM compliance_exports WHERE status='done' AND messages=1 AND attempts=2`); n != 1 {
		var msg string
		e.App.DB.QueryRow(bg, `SELECT status||' '||error FROM compliance_exports`).Scan(&msg)
		t.Fatal("export did not finish: " + msg)
	}

	req, _ := http.NewRequest("GET", e.Srv.URL+"/api/v1/admin/exports/"+x.ID.String()+"/download", nil)
	req.Header.Set("X-Test-User", root.ID.String())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(res.StatusCode, err)
	}
	entries := map[string][]byte{}
	for _, f := range z.File {
		r, _ := f.Open()
		entries[f.Name], _ = io.ReadAll(r)
	}
	var manifest struct{ Entries []manifestEntry }
	if err := json.Unmarshal(entries["manifest.json"], &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest.Entries) != 3 {
		t.Fatalf("entries: %+v", manifest.Entries)
	}
	for _, m := range manifest.Entries {
		sum := sha256.Sum256(entries[m.Name])
		if hex.EncodeToString(sum[:]) != m.SHA256 || strings.Contains(m.Name, "..") {
			t.Errorf("entry %s: digest or name is wrong", m.Name)
		}
		if strings.HasSuffix(m.Name, ".csv") {
			rows, err := csv.NewReader(bytes.NewReader(entries[m.Name])).ReadAll()
			if err != nil || len(rows) != 2 {
				t.Fatal(err, rows)
			}
			if !strings.HasPrefix(rows[1][10], "'=") || !strings.Contains(rows[1][15], "first draft") {
				t.Errorf("body %q, revisions %q", rows[1][10], rows[1][15])
			}
		}
	}
	if e.count(`SELECT count(*) FROM audit_log WHERE action IN ('export.created','export.downloaded')`) != 2 {
		t.Error("creation and download are not both audited")
	}
	e.Must(201, root, "POST", "/admin/exports", map[string]any{"format": "eml"}, nil)
	if ran, err := e.s.runExport(bg); !ran || err != nil || e.count(`SELECT count(*) FROM compliance_exports WHERE status='done'`) != 2 {
		t.Fatal("eml export failed", ran, err)
	}
}

func TestAuditSearchAndReview(t *testing.T) {
	e := setup(t)
	root := e.User("root", "system_admin")
	for _, a := range []string{"user.a", "user.b", "user.c", "other"} {
		e.Exec(`INSERT INTO audit_log(action,actor_name) VALUES($1,'=cmd')`, a)
	}
	var page1, page2 list[auditEntry]
	e.Must(200, root, "GET", "/admin/audit?action=user.&limit=2", nil, &page1)
	e.Must(200, root, "GET", "/admin/audit?action=user.&limit=2&cursor="+page1.NextCursor, nil, &page2)
	if len(page1.Items) != 2 || len(page2.Items) != 1 || page1.Items[0].Action != "user.c" || page2.Items[0].Action != "user.a" || page2.NextCursor != "" {
		t.Errorf("paging: %+v %+v", page1, page2)
	}
	req, _ := http.NewRequest("GET", e.Srv.URL+"/api/v1/admin/audit/export?format=csv&action=user.", nil)
	req.Header.Set("X-Test-User", root.ID.String())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	rows, err := csv.NewReader(res.Body).ReadAll()
	if err != nil || len(rows) != 4 || rows[1][3] != "'=cmd" {
		t.Errorf("export: %v %v", err, rows)
	}
	if e.count(`SELECT count(*) FROM audit_log WHERE action IN ('audit.read','audit.exported')`) != 3 {
		t.Error("reading the log is not audited")
	}

	team := e.Team("eng", root)
	ch := e.Channel(team, "private", "p", root)
	id := e.msg(ch, root, "", 0, core.ID{})
	e.Exec(`UPDATE messages SET deleted_at=now() WHERE id=$1`, id)
	e.Exec(`INSERT INTO message_revisions(id,message_id,body,action) VALUES($1,$2,'what it said','delete')`, core.NewID(), id)
	var mp messagePage
	e.Must(200, e.User("officer", "compliance_officer"), "GET", "/admin/review/channels/"+ch.String()+"/messages", nil, &mp)
	if len(mp.Messages) != 1 || mp.Messages[0].Body != "what it said" || e.count(`SELECT count(*) FROM audit_log WHERE action='compliance.channel_reviewed'`) != 1 {
		t.Errorf("review: %+v", mp)
	}
	var overview map[string]any
	e.Must(200, root, "GET", "/admin/overview", nil, &overview)
}
