package chat_test

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"idaten/internal/chat"
	"idaten/internal/core"
	"idaten/internal/core/coretest"
)

type sysPosts struct {
	core.Messages
	mu    sync.Mutex
	types []string
}

func (s *sysPosts) Post(_ context.Context, _ *core.User, in core.PostInput) (*core.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if in.Kind != "system" || !in.Silent || !in.SkipAccess {
		panic("system message posted without system flags")
	}
	s.types = append(s.types, in.Props["system"].(map[string]any)["type"].(string))
	return &core.Message{}, nil
}

type world struct {
	*coretest.Env
	sys                                         *sysPosts
	owner, mate, guest, outsider, removed, root *core.User
	excluded                                    *core.User
	team, pub, priv, ruled                      core.ID
}

const needSecret = `{"all":[{"attr":"clearance","op":"in","values":["secret"]}]}`

func newWorld(t *testing.T) *world {
	e := coretest.New(t, chat.Register)
	w := &world{Env: e, sys: &sysPosts{}}
	e.App.Messages = w.sys
	w.owner, w.mate, w.outsider = e.User("owner"), e.User("mate"), e.User("outsider")
	w.removed, w.excluded, w.root = e.User("removed"), e.User("excluded"), e.User("root", "system_admin")
	w.guest = e.User("guest")
	e.Exec(`UPDATE users SET is_guest=true WHERE id=$1`, w.guest.ID)
	w.guest.IsGuest = true
	for _, u := range []*core.User{w.owner, w.mate} {
		e.Exec(`UPDATE users SET attributes='{"clearance":["secret"]}' WHERE id=$1`, u.ID)
		u.Attributes = map[string][]string{"clearance": {"secret"}}
	}
	w.team = e.Team("ops", w.owner, w.mate, w.excluded, w.removed, w.guest)
	w.pub = e.Channel(w.team, "public", "pub", w.owner)
	w.priv = e.Channel(w.team, "private", "priv", w.owner, w.removed)
	// excluded keeps a stale membership of a channel whose rule they no longer meet.
	w.ruled = e.Channel(w.team, "private", "ruled", w.owner, w.excluded)
	e.Exec(`UPDATE channels SET access_policy=$2 WHERE id=$1`, w.ruled, needSecret)
	e.Must(204, w.owner, "DELETE", path("/channels/", w.priv, "/members/", w.removed.ID), nil, nil)
	return w
}

func path(parts ...any) string {
	var b strings.Builder
	for _, p := range parts {
		switch v := p.(type) {
		case string:
			b.WriteString(v)
		case core.ID:
			b.WriteString(v.String())
		}
	}
	return b.String()
}

func (w *world) count(sql string, a ...any) (n int) {
	w.T.Helper()
	if err := w.App.DB.QueryRow(context.Background(), sql, a...).Scan(&n); err != nil {
		w.T.Fatal(err)
	}
	return n
}

func (w *world) bookmark(ch core.ID) core.ID {
	var b struct{ ID core.ID }
	w.Must(201, w.owner, "POST", path("/channels/", ch, "/bookmarks"), map[string]any{"title": "Runbook", "url": "https://example.test/r"}, &b)
	return b.ID
}

// Nobody who cannot see a private or rule-bound channel may read or change anything in it, and they must not
// be told that it exists.
func TestHiddenChannelsRefuseEveryRoute(t *testing.T) {
	w := newWorld(t)
	marks := map[core.ID]core.ID{w.priv: w.bookmark(w.priv), w.ruled: w.bookmark(w.ruled)}
	cases := []struct {
		who string
		u   *core.User
		ch  core.ID
	}{
		{"guest", w.guest, w.priv}, {"outsider", w.outsider, w.priv}, {"removed member", w.removed, w.priv},
		{"team member", w.mate, w.priv}, {"system admin", w.root, w.priv}, {"rule-excluded member", w.excluded, w.ruled},
		{"guest on public", w.guest, w.pub}, {"outsider on public", w.outsider, w.pub},
	}
	for _, tc := range cases {
		c := path("/channels/", tc.ch)
		routes := []struct {
			method, path string
			body         any
		}{
			{"GET", c, nil}, {"PATCH", c, map[string]any{"header": "x"}}, {"PATCH", c, map[string]any{"kind": "public"}},
			{"POST", c + "/join", nil}, {"POST", c + "/leave", nil}, {"POST", c + "/archive", nil}, {"POST", c + "/unarchive", nil},
			{"GET", c + "/members", nil}, {"POST", c + "/members", map[string]any{"userIds": []core.ID{tc.u.ID}}},
			{"PATCH", path(c, "/members/", w.owner.ID), map[string]any{"role": "member"}}, {"DELETE", path(c, "/members/", w.owner.ID), nil},
			{"PATCH", c + "/me", map[string]any{"muted": true}}, {"POST", c + "/read", map[string]any{"seq": 1}},
			{"GET", c + "/bookmarks", nil}, {"POST", c + "/bookmarks", map[string]any{"title": "a", "url": "https://x.test"}},
			{"GET", c + "/files", nil}, {"GET", c + "/export", nil},
			{"GET", path("/users?channelId=", tc.ch), nil}, {"GET", path("/users?notInChannelId=", tc.ch), nil},
		}
		if id, ok := marks[tc.ch]; ok {
			routes = append(routes, []struct {
				method, path string
				body         any
			}{{"PATCH", path("/bookmarks/", id), map[string]any{"title": "z"}}, {"DELETE", path("/bookmarks/", id), nil}}...)
		}
		for _, r := range routes {
			if got := w.Do(tc.u, r.method, r.path, r.body, nil); got != 404 {
				t.Errorf("%s: %s %s = %d, want 404", tc.who, r.method, r.path, got)
			}
		}
	}
	if n := w.count(`SELECT count(*) FROM channel_members WHERE channel_id=$1 AND user_id=$2 AND role='admin'`, w.priv, w.owner.ID); n != 1 {
		t.Error("owner was changed by a refused request")
	}
}

// Seeing a public channel does not mean managing it.
func TestMembersCannotManage(t *testing.T) {
	w := newWorld(t)
	w.Must(200, w.mate, "POST", path("/channels/", w.pub, "/join"), nil, nil)
	w.Must(204, w.owner, "POST", path("/channels/", w.pub, "/members"), map[string]any{"userIds": []core.ID{w.guest.ID}}, nil)
	mark := w.bookmark(w.pub)
	c := path("/channels/", w.pub)
	for _, u := range []*core.User{w.mate, w.guest} {
		w.Must(403, u, "PATCH", c, map[string]any{"name": "x"}, nil)
		w.Must(403, u, "POST", c+"/archive", nil, nil)
		w.Must(403, u, "PATCH", path(c, "/members/", u.ID), map[string]any{"role": "admin"}, nil)
		w.Must(403, u, "DELETE", path(c, "/members/", w.owner.ID), nil, nil)
		w.Must(403, u, "GET", c+"/export", nil, nil)
	}
	w.Must(403, w.guest, "POST", c+"/members", map[string]any{"userIds": []core.ID{w.excluded.ID}}, nil)
	w.Must(403, w.mate, "POST", c+"/members", map[string]any{"userIds": []core.ID{w.guest.ID, w.removed.ID, w.root.ID}}, nil)
	// An announcement channel keeps bookmarks to its admins.
	w.Must(200, w.owner, "PATCH", c, map[string]any{"posting": "admins"}, nil)
	w.Must(403, w.mate, "DELETE", path("/bookmarks/", mark), nil, nil)
	w.Must(403, w.mate, "PATCH", path("/teams/", w.team), map[string]any{"name": "x"}, nil)
	w.Must(403, w.mate, "POST", path("/teams/", w.team, "/members"), map[string]any{"userIds": []core.ID{w.outsider.ID}}, nil)
	w.Must(403, w.mate, "DELETE", path("/teams/", w.team, "/members/", w.owner.ID), nil, nil)
	w.Must(403, w.guest, "POST", path("/teams/", w.team, "/channels"), map[string]any{"name": "g", "kind": "public"}, nil)
	w.Must(403, w.guest, "POST", "/teams", map[string]any{"name": "g", "slug": "g"}, nil)
	w.Must(404, w.outsider, "POST", path("/teams/", w.team, "/join"), nil, nil)
	w.Must(404, w.outsider, "GET", path("/teams/", w.team, "/channels"), nil, nil)
	w.Must(404, w.outsider, "GET", path("/teams/", w.team, "/members"), nil, nil)
	w.Must(404, w.outsider, "PUT", path("/teams/", w.team, "/sections"), map[string]any{"sections": []any{}}, nil)
}

func TestLastAdminAndPrivacy(t *testing.T) {
	w := newWorld(t)
	team, priv := path("/teams/", w.team), path("/channels/", w.priv)
	w.Must(409, w.owner, "POST", team+"/leave", nil, nil)
	w.Must(409, w.owner, "PATCH", path(team, "/members/", w.owner.ID), map[string]any{"role": "member"}, nil)
	w.Must(204, w.owner, "POST", priv+"/members", map[string]any{"userIds": []core.ID{w.mate.ID}}, nil)
	w.Must(409, w.owner, "POST", priv+"/leave", nil, nil)
	w.Must(409, w.owner, "PATCH", path(priv, "/members/", w.owner.ID), map[string]any{"role": "member"}, nil)

	w.Must(403, w.owner, "PATCH", priv, map[string]any{"kind": "public"}, nil)
	// The rule may not lock out its author, and it removes the people it excludes.
	w.Must(422, w.owner, "PATCH", priv, map[string]any{"accessPolicy": map[string]any{"all": []any{map[string]any{"attr": "clearance", "op": "not_in", "values": []string{"secret"}}}}}, nil)
	w.Must(204, w.owner, "POST", priv+"/members", map[string]any{"userIds": []core.ID{w.excluded.ID}}, nil)
	w.Must(200, w.owner, "PATCH", priv, map[string]any{"accessPolicy": map[string]any{"all": []any{map[string]any{"attr": "clearance", "op": "in", "values": []string{"secret"}}}}}, nil)
	if n := w.count(`SELECT count(*) FROM channel_members WHERE channel_id=$1`, w.priv); n != 2 {
		t.Errorf("members after rule = %d, want 2", n)
	}
	w.Must(403, w.owner, "POST", priv+"/members", map[string]any{"userIds": []core.ID{w.excluded.ID}}, nil)

	// A system admin who is a member may open a private channel; its channel admin may not.
	e2 := w.Channel(w.team, "private", "open-me", w.owner)
	w.Must(204, w.owner, "POST", path(team, "/members"), map[string]any{"userIds": []core.ID{w.root.ID}}, nil)
	w.Must(204, w.owner, "POST", path("/channels/", e2, "/members"), map[string]any{"userIds": []core.ID{w.root.ID}}, nil)
	w.Must(200, w.root, "PATCH", path("/channels/", e2), map[string]any{"kind": "public"}, nil)

	// Removing the only admin of a private channel from the team hands the channel to the next member.
	solo := w.Channel(w.team, "private", "solo", w.mate, w.excluded)
	w.Must(204, w.owner, "DELETE", path(team, "/members/", w.mate.ID), nil, nil)
	if n := w.count(`SELECT count(*) FROM channel_members WHERE channel_id=$1 AND user_id=$2 AND role='admin'`, solo, w.excluded.ID); n != 1 {
		t.Error("orphaned private channel was not handed on")
	}

	// Demoting each other at the same moment must leave one team admin.
	w.Must(204, w.owner, "PATCH", path(team, "/members/", w.excluded.ID), map[string]any{"role": "admin"}, nil)
	var wg sync.WaitGroup
	for _, p := range [][2]*core.User{{w.owner, w.excluded}, {w.excluded, w.owner}} {
		wg.Go(func() { w.Do(p[0], "PATCH", path(team, "/members/", p[1].ID), map[string]any{"role": "member"}, nil) })
	}
	wg.Wait()
	if n := w.count(`SELECT count(*) FROM team_members WHERE team_id=$1 AND role='admin'`, w.team); n < 1 {
		t.Error("team was left without an admin")
	}
}

func TestDirectMessagesAreCreatedOnceAndReopen(t *testing.T) {
	w := newWorld(t)
	var wg sync.WaitGroup
	ids := make([]core.ID, 10)
	for i := range ids {
		wg.Go(func() {
			a, b := w.owner, w.mate
			if i%2 == 1 {
				a, b = b, a
			}
			var ch struct{ ID core.ID }
			if code := w.Do(a, "POST", "/direct", map[string]any{"userIds": []core.ID{b.ID}}, &ch); code != 200 {
				t.Errorf("direct = %d", code)
			}
			ids[i] = ch.ID
		})
	}
	wg.Wait()
	for _, id := range ids {
		if id != ids[0] || id.IsZero() {
			t.Fatalf("more than one channel: %v", ids)
		}
	}
	dm := path("/channels/", ids[0])
	w.Must(204, w.mate, "PATCH", dm+"/me", map[string]any{"hidden": true}, nil)
	var got struct {
		Hidden    bool
		MemberIDs []core.ID
		CanPost   bool
		CanManage bool
	}
	w.Must(200, w.mate, "POST", "/direct", map[string]any{"userIds": []core.ID{w.owner.ID}}, &got)
	if got.Hidden || len(got.MemberIDs) != 2 || !got.CanPost || got.CanManage {
		t.Errorf("reopened dm = %+v", got)
	}
	w.Must(404, w.outsider, "GET", dm, nil, nil)
	w.Must(404, w.root, "GET", dm, nil, nil)
	w.Must(400, w.owner, "POST", dm+"/leave", nil, nil)
	w.Must(400, w.owner, "POST", dm+"/members", map[string]any{"userIds": []core.ID{w.outsider.ID}}, nil)
	// A guest can only write to people who already share a channel with them.
	w.Must(404, w.guest, "POST", "/direct", map[string]any{"userIds": []core.ID{w.outsider.ID}}, nil)
}

func TestGuestsSeeOnlyTheirPeople(t *testing.T) {
	w := newWorld(t)
	w.Channel(w.team, "private", "vendor", w.owner, w.guest)
	var users struct{ Items []struct{ Username string } }
	names := func() (s string) {
		for _, u := range users.Items {
			s += u.Username + " "
		}
		return s
	}
	w.Must(200, w.guest, "GET", "/users", nil, &users)
	if names() != "guest owner " {
		t.Errorf("guest search = %q", names())
	}
	w.Must(200, w.guest, "GET", path("/users?q=mate"), nil, &users)
	if len(users.Items) != 0 {
		t.Errorf("guest found %q", names())
	}
	w.Must(404, w.guest, "GET", path("/users/", w.mate.ID), nil, nil)
	w.Must(200, w.guest, "GET", path("/users/by-ids?ids=", w.mate.ID, ",", w.owner.ID), nil, &users)
	if names() != "owner " {
		t.Errorf("guest by-ids = %q", names())
	}
	var members struct {
		Items []struct{ User struct{ Username string } }
	}
	w.Must(200, w.guest, "GET", path("/teams/", w.team, "/members"), nil, &members)
	if len(members.Items) != 2 || members.Items[0].User.Username != "guest" || members.Items[1].User.Username != "owner" {
		t.Errorf("guest team members = %+v", members.Items)
	}
	w.Must(403, w.guest, "GET", "/groups", nil, nil)
}

func TestUserSearchRanking(t *testing.T) {
	w := newWorld(t)
	w.User("zed-mate")
	gone := w.User("mateo")
	w.Exec(`UPDATE users SET deactivated_at=now() WHERE id=$1`, gone.ID)
	var users struct{ Items []struct{ Username string } }
	w.Must(200, w.owner, "GET", "/users?q=mat", nil, &users)
	var s []string
	for _, u := range users.Items {
		s = append(s, u.Username)
	}
	if strings.Join(s, " ") != "mate zed-mate mateo" {
		t.Errorf("order = %v", s)
	}
}

func (w *world) message(ch core.ID, author *core.User, root core.ID, body string, mention ...*core.User) (core.ID, int64) {
	w.T.Helper()
	id := core.NewID()
	var seq int64
	err := w.App.DB.QueryRow(context.Background(), `INSERT INTO messages(id,seq,channel_id,user_id,root_id,body) VALUES($1,nextval('message_seq'),$2,$3,$4,$5) RETURNING seq`, id, ch, author.ID, root, body).Scan(&seq)
	if err != nil {
		w.T.Fatal(err)
	}
	w.Exec(`UPDATE channels SET last_seq=$2 WHERE id=$1`, ch, seq)
	for _, u := range mention {
		w.Exec(`INSERT INTO mentions(message_id,user_id,reason,seq) VALUES($1,$2,'direct',$3)`, id, u.ID, seq)
	}
	return id, seq
}

func TestReadStateAndBootstrap(t *testing.T) {
	w := newWorld(t)
	w.Must(200, w.mate, "POST", path("/channels/", w.pub, "/join"), nil, nil)
	first, s1 := w.message(w.pub, w.owner, core.ID{}, "one", w.mate)
	w.message(w.pub, w.mate, core.ID{}, "own message does not count")
	w.message(w.pub, w.owner, first, "a reply does not count", w.mate)
	_, s4 := w.message(w.pub, w.owner, core.ID{}, "two", w.mate)

	type boot struct {
		Me       struct{ Username, AuthSource string }
		Channels []struct {
			ID                   core.ID
			Unread, MentionCount int
			LastReadSeq          int64
		}
		EventID      int64
		CatchUpCount int
	}
	get := func(u *core.User) (b boot, unread, mentions int) {
		w.Must(200, u, "GET", "/bootstrap", nil, &b)
		for _, c := range b.Channels {
			if c.ID == w.pub {
				unread, mentions = c.Unread, c.MentionCount
			}
		}
		return
	}
	b, unread, _ := get(w.mate)
	if unread != 2 || b.CatchUpCount != 2 || b.EventID == 0 || b.Me.Username != "mate" {
		t.Errorf("bootstrap: unread=%d catchUp=%d event=%d me=%s", unread, b.CatchUpCount, b.EventID, b.Me.Username)
	}
	read := path("/channels/", w.pub, "/read")
	w.Must(204, w.mate, "POST", read, map[string]any{"seq": s4 + 1000}, nil)
	b, unread, mentions := get(w.mate)
	// The reply mention stays in catch up: reading the channel does not read the thread.
	if unread != 0 || mentions != 0 || b.CatchUpCount != 1 {
		t.Errorf("after read: unread=%d mentions=%d catchUp=%d", unread, mentions, b.CatchUpCount)
	}
	w.Must(204, w.mate, "POST", read, map[string]any{"seq": s1}, nil)
	if _, unread, mentions = get(w.mate); unread != 1 || mentions != 1 {
		t.Errorf("mark unread: unread=%d mentions=%d", unread, mentions)
	}
	// Undoing a read moves the position back too, but leaves alone the mentions that were dealt with.
	w.Must(204, w.mate, "POST", read, map[string]any{"seq": s4 + 1000}, nil)
	w.Must(204, w.mate, "POST", read, map[string]any{"seq": s1, "keepCleared": true}, nil)
	if _, unread, mentions = get(w.mate); unread != 1 || mentions != 0 {
		t.Errorf("undo a read: unread=%d mentions=%d", unread, mentions)
	}
	for range 120 {
		w.message(w.pub, w.owner, core.ID{}, "noise")
	}
	if _, unread, _ = get(w.mate); unread != 100 {
		t.Errorf("unread cap = %d", unread)
	}
	// A rule-excluded member is not told about the channel.
	b, _, _ = get(w.excluded)
	for _, c := range b.Channels {
		if c.ID == w.ruled {
			t.Error("bootstrap lists a channel the rule excludes")
		}
	}
}

func TestExportAndFiles(t *testing.T) {
	w := newWorld(t)
	w.message(w.priv, w.owner, core.ID{}, "=HYPERLINK(evil)")
	gone, _ := w.message(w.priv, w.owner, core.ID{}, "deleted text")
	w.Exec(`UPDATE messages SET deleted_at=now() WHERE id=$1`, gone)
	burn, _ := w.message(w.priv, w.owner, core.ID{}, "burn text")
	w.Exec(`UPDATE messages SET burn_seconds=30 WHERE id=$1`, burn)
	for _, m := range []core.ID{gone, burn} {
		w.Exec(`INSERT INTO files(id,user_id,channel_id,message_id,name,mime,size,sha256,storage_key) VALUES($1,$2,$3,$4,'hidden.txt','text/plain',1,'x','k')`, core.NewID(), w.owner.ID, w.priv, m)
	}
	var files struct{ Items []any }
	w.Must(200, w.owner, "GET", path("/channels/", w.priv, "/files"), nil, &files)
	if len(files.Items) != 0 {
		t.Error("files of deleted or burn-on-read messages are listed")
	}
	req, _ := http.NewRequest("GET", w.Srv.URL+path("/api/v1/channels/", w.priv, "/export?format=csv"), nil)
	req.Header.Set("X-Test-User", w.owner.ID.String())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(bufio.NewReader(res.Body))
	s := string(body)
	if !strings.Contains(s, "'=HYPERLINK") || strings.Contains(s, "deleted text") || strings.Contains(s, "burn text") || strings.Contains(s, "hidden.txt") {
		t.Errorf("export:\n%s", s)
	}
	if w.count(`SELECT count(*) FROM audit_log WHERE action='channel.export'`) != 1 {
		t.Error("export was not audited")
	}
}

func TestTeamAndChannelCreation(t *testing.T) {
	w := newWorld(t)
	var team struct {
		ID   core.ID
		Role string
	}
	w.Must(403, w.outsider, "POST", "/teams", map[string]any{"name": "New", "slug": "new"}, nil) // admins only, unless a setting opens it
	w.Exec(`INSERT INTO settings(key,value) VALUES('site','{"teamCreation":"members"}')`)
	w.App.DropSettings()
	w.Must(201, w.outsider, "POST", "/teams", map[string]any{"name": "New", "slug": "new"}, &team)
	if team.Role != "admin" || w.count(`SELECT count(*) FROM channels c JOIN channel_members m ON m.channel_id=c.id WHERE c.team_id=$1 AND c.slug='general' AND m.role='admin'`, team.ID) != 1 {
		t.Error("new team has no general channel with its creator as admin")
	}
	w.Must(409, w.outsider, "POST", "/teams", map[string]any{"name": "New", "slug": "new"}, nil)
	channels := path("/teams/", w.team, "/channels")
	w.Must(201, w.mate, "POST", channels, map[string]any{"name": "Incident Room", "kind": "private"}, nil)
	w.Must(409, w.owner, "POST", channels, map[string]any{"name": "incident room", "kind": "public"}, nil)
	w.Must(403, w.mate, "POST", channels, map[string]any{"name": "x", "kind": "private", "memberIds": []core.ID{w.excluded.ID}, "accessPolicy": map[string]any{"all": []any{map[string]any{"attr": "clearance", "op": "in", "values": []string{"secret"}}}}}, nil)
	if w.count(`SELECT count(*) FROM channels WHERE slug='x'`) != 0 {
		t.Error("a refused create left a channel behind")
	}
	w.Exec(`INSERT INTO settings(key,value) VALUES('site','{"teamCreation":"admins","privateChannelCreation":"admins"}') ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`)
	w.App.DropSettings()
	w.Must(403, w.mate, "POST", "/teams", map[string]any{"name": "No", "slug": "no"}, nil)
	w.Must(403, w.mate, "POST", channels, map[string]any{"name": "y", "kind": "private"}, nil)
	w.Must(201, w.mate, "POST", channels, map[string]any{"name": "y", "kind": "public"}, nil)

	// Sections keep only the caller's own channels and ids.
	var secs struct {
		Sections []struct {
			ID         core.ID
			ChannelIDs []core.ID
		}
	}
	sp := path("/teams/", w.team, "/sections")
	w.Must(200, w.owner, "PUT", sp, map[string]any{"sections": []any{map[string]any{"id": "", "name": "Mine", "channelIds": []core.ID{w.pub}}}}, &secs)
	owners := secs.Sections[0].ID
	w.Must(200, w.mate, "PUT", sp, map[string]any{"sections": []any{map[string]any{"id": owners, "name": "Theirs", "channelIds": []core.ID{w.priv}}}}, &secs)
	if secs.Sections[0].ID == owners || len(secs.Sections[0].ChannelIDs) != 0 {
		t.Errorf("another person's section or channel was accepted: %+v", secs)
	}
	for _, typ := range []string{"removed"} {
		if !strings.Contains(strings.Join(w.sys.types, " "), typ) {
			t.Errorf("no %s system message", typ)
		}
	}
}

func TestChannelMarkingStaysWithinTheSystem(t *testing.T) {
	w := newWorld(t)
	w.Exec(`INSERT INTO settings(key,value) VALUES('classification','{"enabled":true,"system":"cui","markings":[{"key":"unclassified"},{"key":"cui"},{"key":"secret"},{"key":"tlp-red"}]}') ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`)
	w.App.DropSettings()
	for key, want := range map[string]int{"unclassified": 201, "cui": 201, "tlp-red": 201, "secret": 422} {
		w.Must(want, w.owner, "POST", "/teams/"+w.team.String()+"/channels", map[string]any{"name": "m " + key, "kind": "private", "classification": key}, nil)
	}
}
