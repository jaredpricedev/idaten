package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"muster/internal/core"
	"muster/internal/core/coretest"
)

type msgWorld struct {
	*coretest.Env
	s                                    *messages
	alice, bob, carol, eve               *core.User // eve is in no team
	team, town, secret, other, announced core.ID
}

func newMsgWorld(t *testing.T) *msgWorld {
	e := coretest.New(t, registerMessages)
	w := &msgWorld{Env: e, s: &messages{e.App}}
	w.alice, w.bob, w.carol, w.eve = e.User("alice"), e.User("bob"), e.User("carol"), e.User("eve")
	w.team = e.Team("plat", w.alice, w.bob, w.carol)
	w.town = e.Channel(w.team, "public", "town", w.alice, w.bob, w.carol)
	w.secret = e.Channel(w.team, "private", "secret", w.alice, w.bob)
	w.other = e.Channel(w.team, "private", "other", w.carol)
	w.announced = e.Channel(w.team, "public", "announced", w.alice, w.bob)
	e.Exec(`UPDATE channels SET posting='admins' WHERE id=$1`, w.announced)
	return w
}

type m = map[string]any

func (w *msgWorld) send(u *core.User, ch core.ID, body string, extra ...m) core.Message {
	w.T.Helper()
	in := m{"body": body}
	for _, x := range extra {
		for k, v := range x {
			in[k] = v
		}
	}
	var out core.Message
	w.Must(200, u, "POST", "/channels/"+ch.String()+"/messages", in, &out)
	return out
}

func (w *msgWorld) raw(u *core.User, method, path string, body any) (int, string) {
	w.T.Helper()
	var out json.RawMessage
	return w.Do(u, method, path, body, &out), string(out)
}

func (w *msgWorld) count(sql string, args ...any) (n int) {
	w.T.Helper()
	if err := w.App.DB.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		w.T.Fatal(err)
	}
	return n
}

func (w *msgWorld) reasons(msg core.ID) map[string]string {
	w.T.Helper()
	rows, err := w.App.DB.Query(context.Background(), `SELECT u.username,n.reason FROM mentions n JOIN users u ON u.id=n.user_id WHERE n.message_id=$1`, msg)
	if err != nil {
		w.T.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var u, r string
		rows.Scan(&u, &r)
		out[u] = r
	}
	return out
}

func TestConcurrentPostingKeepsOrderAndCounts(t *testing.T) {
	w := newMsgWorld(t)
	const n = 30
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			u := []*core.User{w.alice, w.carol}[i%2]
			var out core.Message
			if st := w.Do(u, "POST", "/channels/"+w.town.String()+"/messages", m{"body": fmt.Sprintf("@bob number %d", i)}, &out); st != 200 {
				t.Errorf("post %d: %d", i, st)
			}
		}()
	}
	wg.Wait()
	var page messagePage
	w.Must(200, w.bob, "GET", "/channels/"+w.town.String()+"/messages?limit=200", nil, &page)
	if len(page.Messages) != n || !slices.IsSortedFunc(page.Messages, func(a, b core.Message) int { return int(a.Seq - b.Seq) }) {
		t.Fatalf("got %d messages, or out of order", len(page.Messages))
	}
	if got := w.count(`SELECT mention_count FROM channel_members WHERE channel_id=$1 AND user_id=$2`, w.town, w.bob.ID); got != n {
		t.Fatalf("mention_count %d, want %d", got, n)
	}
	if got := w.count(`SELECT count(*) FROM channels c WHERE c.id=$1 AND c.last_seq=(SELECT max(seq) FROM messages WHERE channel_id=c.id)`, w.town); got != 1 {
		t.Fatal("channel last_seq is not the newest message")
	}
	// Event ids and sequence numbers must agree, or a resuming client could miss one.
	if got := w.count(`SELECT count(*) FROM (SELECT (data->'message'->>'seq')::bigint s, lag((data->'message'->>'seq')::bigint) OVER (ORDER BY id) p FROM events WHERE type='message.new') x WHERE s<p`); got != 0 {
		t.Fatalf("%d events out of sequence order", got)
	}
}

func TestRetryIsIdempotentUnderConcurrency(t *testing.T) {
	w := newMsgWorld(t)
	root := w.send(w.bob, w.town, "root")
	var wg sync.WaitGroup
	ids := make([]core.ID, 8)
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var out core.Message
			if st := w.Do(w.alice, "POST", "/channels/"+w.town.String()+"/messages", m{"body": "@bob once", "clientId": "c-1", "rootId": root.ID}, &out); st != 200 {
				t.Errorf("status %d", st)
			}
			ids[i] = out.ID
		}()
	}
	wg.Wait()
	for _, id := range ids {
		if id != ids[0] || id.IsZero() {
			t.Fatalf("retries returned different messages: %v", ids)
		}
	}
	if got := w.count(`SELECT reply_count FROM messages WHERE id=$1`, root.ID); got != 1 {
		t.Fatalf("reply_count %d", got)
	}
	if got := w.count(`SELECT count(*) FROM events WHERE type='message.new'`); got != 2 {
		t.Fatalf("%d message.new events, want 2", got)
	}
}

func TestAccessOnEveryRoute(t *testing.T) {
	w := newMsgWorld(t)
	msg := w.send(w.alice, w.secret, "the launch code is swordfish", m{"ackRequested": true})
	mid, ch := msg.ID.String(), w.secret.String()
	for _, u := range []*core.User{w.carol, w.eve} { // a team member outside the channel, and a stranger
		for _, r := range [][2]string{
			{"GET", "/channels/" + ch + "/messages"}, {"POST", "/channels/" + ch + "/messages"}, {"GET", "/channels/" + ch + "/pins"},
			{"GET", "/messages/" + mid}, {"PATCH", "/messages/" + mid}, {"DELETE", "/messages/" + mid}, {"GET", "/messages/" + mid + "/revisions"},
			{"GET", "/messages/" + mid + "/thread"}, {"PUT", "/messages/" + mid + "/reactions/eyes"}, {"DELETE", "/messages/" + mid + "/reactions/eyes"},
			{"PUT", "/messages/" + mid + "/pin"}, {"DELETE", "/messages/" + mid + "/pin"}, {"POST", "/messages/" + mid + "/ack"}, {"POST", "/messages/" + mid + "/reveal"},
			{"POST", "/messages/" + mid + "/forward"}, {"PUT", "/messages/" + mid + "/saved"}, {"PUT", "/messages/" + mid + "/follow"}, {"POST", "/messages/" + mid + "/thread/read"},
		} {
			st, body := w.raw(u, r[0], r[1], m{"body": "x", "channelId": w.town, "following": true, "seq": 1})
			if st != 404 || strings.Contains(body, "swordfish") {
				t.Errorf("%s %s %s: %d %s", u.Username, r[0], r[1], st, body)
			}
		}
		for _, r := range [][2]string{{"PUT", "/drafts"}, {"POST", "/scheduled"}} {
			if st, _ := w.raw(u, r[0], r[1], m{"channelId": w.secret, "body": "x", "sendAt": time.Now().Add(time.Hour)}); st != 404 {
				t.Errorf("%s %s: %d", u.Username, r[1], st)
			}
		}
		for _, path := range []string{"/search?q=swordfish", "/search?q=in:secret", "/search?q=from:alice", "/threads", "/saved", "/catch-up", "/scheduled"} {
			if _, body := w.raw(u, "GET", path, nil); strings.Contains(body, "swordfish") {
				t.Errorf("%s reads it through %s", u.Username, path)
			}
		}
	}
	// Forwarding: into a channel I cannot post to, and out of one I cannot read.
	if st, _ := w.raw(w.bob, "POST", "/messages/"+mid+"/forward", m{"channelId": w.announced}); st != 403 {
		t.Errorf("forward into an announcement channel: %d", st)
	}
	if st, _ := w.raw(w.bob, "POST", "/messages/"+mid+"/forward", m{"channelId": w.other}); st != 404 {
		t.Errorf("forward into a channel I cannot see: %d", st)
	}
	if st, _ := w.raw(w.carol, "POST", "/messages/"+mid+"/forward", m{"channelId": w.other}); st != 404 {
		t.Errorf("forward out of a channel I cannot read: %d", st)
	}
	w.Must(200, w.bob, "POST", "/messages/"+mid+"/forward", m{"channelId": w.town, "comment": "fyi"}, nil)
	w.Exec(`UPDATE channels SET classification='secret' WHERE id=$1`, w.secret)
	if st, _ := w.raw(w.bob, "POST", "/messages/"+mid+"/forward", m{"channelId": w.town}); st != 403 {
		t.Errorf("forward out of a marked channel: %d", st)
	}
	// Someone removed from a channel loses saved items and threads from it at once.
	w.Must(204, w.bob, "PUT", "/messages/"+mid+"/saved", nil, nil)
	w.Exec(`DELETE FROM channel_members WHERE channel_id=$1 AND user_id=$2`, w.secret, w.bob.ID)
	for _, path := range []string{"/saved", "/catch-up", "/search?q=swordfish+is:saved"} {
		if _, body := w.raw(w.bob, "GET", path, nil); strings.Contains(body, "the launch code is swordfish") && strings.Contains(body, ch) {
			t.Errorf("removed member still sees it at %s: %s", path, body)
		}
	}
}

func TestBurnOnReadLeaksNowhere(t *testing.T) {
	w := newMsgWorld(t)
	const secret = "zebra-passphrase"
	w.Exec(`INSERT INTO files(id,user_id,channel_id,name,mime,size,sha256,storage_key) VALUES('00000000-0000-7000-8000-000000000001',$1,$2,'zebra-passphrase.txt','text/plain',1,'x','k')`, w.alice.ID, w.town)
	root := w.send(w.alice, w.town, "@bob "+secret+" ABC-1", m{"burnSeconds": 30, "ackRequested": true, "fileIds": []string{"00000000-0000-7000-8000-000000000001"}})
	id := root.ID.String()
	if root.Body == "" || root.Burned {
		t.Fatal("the author should see their own message")
	}
	w.Must(204, w.alice, "PUT", "/messages/"+id+"/pin", nil, nil)
	w.Must(204, w.bob, "PUT", "/messages/"+id+"/saved", m{"remindAt": time.Now()}, nil)
	w.send(w.bob, w.town, "reply", m{"rootId": root.ID})
	if err := w.s.remindDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	paths := []string{"/channels/" + w.town.String() + "/messages", "/messages/" + id, "/messages/" + id + "/thread", "/threads", "/channels/" + w.town.String() + "/pins",
		"/saved", "/catch-up", "/search?q=zebra", "/search?q=passphrase+has:file", "/search?q=zebra-passphrase"}
	check := func(when string) {
		t.Helper()
		for _, p := range paths {
			if st, body := w.raw(w.bob, "GET", p, nil); st != 200 || strings.Contains(body, secret) {
				t.Errorf("%s: %s: %d %s", when, p, st, body)
			}
		}
	}
	check("before reveal")
	for _, table := range []string{"events", "notification_queue"} {
		if got := w.count(`SELECT count(*) FROM ` + table + ` x WHERE x::text LIKE '%zebra%'`); got != 0 {
			t.Errorf("%d rows of %s carry the text", got, table)
		}
	}
	if got := w.count(`SELECT count(*) FROM jira_links`); got != 0 {
		t.Error("burn message linked to Jira")
	}
	for _, r := range [][2]string{{"POST", "/messages/" + id + "/forward"}, {"PATCH", "/messages/" + id}} {
		if st, body := w.raw(w.bob, r[0], r[1], m{"channelId": w.town, "body": "x"}); st != 403 || strings.Contains(body, secret) {
			t.Errorf("%s: %d %s", r[1], st, body)
		}
	}
	w.Exec(`UPDATE channel_members SET role='admin' WHERE channel_id=$1 AND user_id=$2`, w.town, w.carol.ID)
	if st, _ := w.raw(w.carol, "GET", "/messages/"+id+"/revisions", nil); st != 403 {
		t.Errorf("a channel admin read burn history: %d", st)
	}

	var got core.Message
	w.Must(200, w.bob, "POST", "/messages/"+id+"/reveal", nil, &got)
	if !strings.Contains(got.Body, secret) || len(got.Files) != 1 || got.ExpiresAt == nil || time.Until(*got.ExpiresAt) > 31*time.Second {
		t.Fatalf("reveal: %+v", got)
	}
	w.Exec(`UPDATE burn_reveals SET revealed_at=now()-interval '1 minute'`)
	check("after the timer")
	if st, _ := w.raw(w.bob, "POST", "/messages/"+id+"/reveal", nil); st != 410 {
		t.Errorf("second reveal: %d", st)
	}
	w.Exec(`UPDATE messages SET expires_at=now()-interval '1 second' WHERE id=$1`, root.ID)
	if err := w.s.burnExpired(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.count(`SELECT count(*) FROM messages WHERE body LIKE '%zebra%'`) != 0 || w.count(`SELECT count(*) FROM files WHERE deleted_at IS NULL`) != 0 {
		t.Error("expired burn message was not cleared")
	}
	if st, body := w.raw(w.alice, "GET", "/messages/"+id, nil); st != 200 || strings.Contains(body, secret) {
		t.Errorf("author still has it after expiry: %s", body)
	}
}

func TestMentionRules(t *testing.T) {
	w := newMsgWorld(t)
	g := core.NewID()
	w.Exec(`INSERT INTO groups(id,name,display_name) VALUES($1,'sre','SRE')`, g)
	w.Exec(`INSERT INTO group_members(group_id,user_id) VALUES($1,$2),($1,$3),($1,$4)`, g, w.carol.ID, w.alice.ID, w.eve.ID)
	w.Exec(`UPDATE users SET prefs='{"keywords":["etcd"]}' WHERE id=$1`, w.bob.ID)

	check := func(body string, ch core.ID, want map[string]string) core.Message {
		t.Helper()
		msg := w.send(w.alice, ch, body)
		if got := w.reasons(msg.ID); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%q: got %v, want %v", body, got, want)
		}
		return msg
	}
	check("`@bob` and\n```\n@carol etcd @channel\n```\nmail alice@bob.mil", w.town, map[string]string{})
	check("@alice @eve @nobody", w.town, map[string]string{}) // the author and non-members are never mentioned
	check("hi @Bob.", w.town, map[string]string{"bob": "direct"})
	check("@sre look", w.town, map[string]string{"carol": "group"})
	check("Etcd is slow; etcdctl is not", w.town, map[string]string{"bob": "keyword"})
	check("@carol", w.secret, map[string]string{})
	check("@all", w.town, map[string]string{"bob": "channel", "carol": "channel"})
	w.Exec(`INSERT INTO connections(pod,user_id,count) VALUES('p',$1,1)`, w.carol.ID)
	check("@here", w.town, map[string]string{"carol": "here"})

	w.Exec(`UPDATE channel_members SET mention_count=0`)
	w.Exec(`UPDATE channel_members SET muted=true WHERE user_id=$1`, w.bob.ID)
	check("@channel", w.town, map[string]string{"bob": "channel", "carol": "channel"})
	if a, b := w.count(`SELECT mention_count FROM channel_members WHERE channel_id=$1 AND user_id=$2`, w.town, w.bob.ID), w.count(`SELECT mention_count FROM channel_members WHERE channel_id=$1 AND user_id=$2`, w.town, w.carol.ID); a != 0 || b != 1 {
		t.Errorf("muted badge %d (want 0), other %d (want 1)", a, b)
	}

	w.Exec(`INSERT INTO settings(key,value) VALUES('site','{"channelMentionLimit":2}')`)
	w.App.DropSettings()
	msg := check("@channel again", w.town, map[string]string{})
	if !strings.Contains(string(msg.Props), `"mentionsSuppressed"`) {
		t.Errorf("props do not say the mention was suppressed: %s", msg.Props)
	}

	// A thread reply reaches followers but never raises the channel badge.
	root := w.send(w.carol, w.town, "question")
	w.Exec(`UPDATE channel_members SET mention_count=0`)
	reply := w.send(w.alice, w.town, "answer", m{"rootId": root.ID})
	if got := w.reasons(reply.ID); got["carol"] != "thread" {
		t.Errorf("root author: %v", got)
	}
	if w.count(`SELECT COALESCE(sum(mention_count),0) FROM channel_members`) != 0 {
		t.Error("a thread reply raised a channel badge")
	}
	var list struct{ Items []threadSummary }
	w.Must(200, w.carol, "GET", "/threads?filter=unread", nil, &list)
	if len(list.Items) != 1 || list.Items[0].Unread != 1 || !list.Items[0].Following {
		t.Fatalf("carol's threads: %+v", list.Items)
	}
	w.Must(204, w.carol, "POST", "/messages/"+reply.ID.String()+"/thread/read", m{"seq": reply.Seq}, nil)
	w.Must(200, w.carol, "GET", "/threads?filter=unread", nil, &list)
	if len(list.Items) != 0 {
		t.Error("thread still unread")
	}
}

func TestEditAndDelete(t *testing.T) {
	w := newMsgWorld(t)
	msg := w.send(w.alice, w.town, "@bob the oldword is here")
	id := msg.ID.String()
	if st, _ := w.raw(w.carol, "PATCH", "/messages/"+id, m{"body": "hijack"}); st != 403 {
		t.Errorf("someone else edited: %d", st)
	}
	if st, _ := w.raw(w.carol, "DELETE", "/messages/"+id, nil); st != 403 {
		t.Errorf("someone else deleted: %d", st)
	}
	pushes := func(u *core.User) int {
		return w.count(`SELECT count(*) FROM notification_queue WHERE user_id=$1 AND kind='push'`, u.ID)
	}
	var out core.Message
	w.Must(200, w.alice, "PATCH", "/messages/"+id, m{"body": "@bob @carol the newword is here"}, &out)
	if out.EditedAt == nil || pushes(w.bob) != 1 || pushes(w.carol) != 1 {
		t.Errorf("edit: editedAt %v, pushes bob %d carol %d", out.EditedAt, pushes(w.bob), pushes(w.carol))
	}
	reply := w.send(w.bob, w.town, "keep me", m{"rootId": msg.ID})
	gone := w.send(w.bob, w.town, "@carol secretword", m{"rootId": msg.ID})
	w.Must(204, w.bob, "DELETE", "/messages/"+gone.ID.String(), nil, nil)
	if w.count(`SELECT reply_count FROM messages WHERE id=$1`, msg.ID) != 1 || w.count(`SELECT count(*) FROM events WHERE data::text LIKE '%secretword%'`) != 0 ||
		w.count(`SELECT count(*) FROM notification_queue WHERE payload::text LIKE '%secretword%'`) != 0 ||
		w.count(`SELECT count(*) FROM message_revisions WHERE message_id=$1 AND action='delete' AND body LIKE '%secretword%'`, gone.ID) != 1 {
		t.Error("delete left the text behind, lost the revision or miscounted replies")
	}
	w.Must(204, w.alice, "DELETE", "/messages/"+id, nil, nil) // the root
	var page messagePage
	w.Must(200, w.bob, "GET", "/messages/"+id+"/thread", nil, &page)
	if len(page.Messages) != 2 || page.Messages[0].Body != "" || page.Messages[0].DeletedAt == nil || page.Messages[1].ID != reply.ID {
		t.Errorf("thread after root delete: %+v", page.Messages)
	}
	if _, body := w.raw(w.bob, "GET", "/search?q=newword", nil); strings.Contains(body, "newword") {
		t.Error("search returns deleted text")
	}
	if got := w.count(`SELECT COALESCE(sum(mention_count),0) FROM channel_members`); got != 0 {
		t.Errorf("badges left: %d", got)
	}
}

func TestSearchPartialWordsAndOperators(t *testing.T) {
	w := newMsgWorld(t)
	w.send(w.alice, w.town, "pod payment-api-7f9c4d8b6-xk2lp is in CrashLoopBackOff <b>at</b> 10.42.7.19")
	w.send(w.bob, w.town, "deployed the gateway, see https://git.example.mil")
	w.send(w.alice, w.secret, "payment keys rotated")
	w.send(w.bob, w.town, "disk full", m{"priority": "important"})
	find := func(u *core.User, q string) searchResult {
		t.Helper()
		var r searchResult
		w.Must(200, u, "GET", "/search?q="+strings.NewReplacer(" ", "+", `"`, "%22", ":", "%3A").Replace(q), nil, &r)
		return r
	}
	for q, want := range map[string]int{
		"7f9c4d": 1, "crashloop": 1, "10.42.7": 1, "xk2": 1, "deploying": 1, "payment": 2, "payment -keys": 1, `"keys rotated"`: 1,
		"from:bob": 2, "from:alice in:town": 1, "has:link": 1, "payment in:secret": 1, "ga": 1, "nothinghere": 0, "from:nobody": 0, "after:2999-01-01": 0, "100%": 0,
	} {
		if got := len(find(w.alice, q).Messages); got != want {
			t.Errorf("%q: %d hits, want %d", q, got, want)
		}
	}
	if n := len(find(w.carol, "payment").Messages); n != 1 {
		t.Errorf("carol sees %d, want only the public one", n)
	}
	if s := find(w.alice, "crashloop").Messages[0].Snippet; !strings.Contains(s, "<mark>CrashLoop</mark>BackOff") || !strings.Contains(s, "&lt;b&gt;") {
		t.Errorf("snippet: %s", s)
	}
}

func TestSearchPaging(t *testing.T) {
	w := newMsgWorld(t)
	w.Exec(`INSERT INTO messages(id,seq,channel_id,user_id,body) SELECT gen_random_uuid(),nextval('message_seq'),$1,$2,'needle '||g FROM generate_series(1,1045) g`, w.town, w.alice.ID)
	seen := map[core.ID]bool{}
	cursor := ""
	for pages := 0; pages < 100; pages++ {
		var r searchResult
		w.Must(200, w.alice, "GET", "/search?q=needle&cursor="+cursor, nil, &r)
		for _, h := range r.Messages {
			if seen[h.Message.ID] {
				t.Fatal("a hit came back twice")
			}
			seen[h.Message.ID] = true
		}
		if cursor = r.NextCursor; cursor == "" {
			break
		}
	}
	if len(seen) != 1045 {
		t.Fatalf("paged through %d of 1045", len(seen))
	}
}

func TestScheduledAndRemindersRunOnce(t *testing.T) {
	w := newMsgWorld(t)
	ctx := context.Background()
	var ok, refused scheduled
	later := time.Now().Add(time.Hour)
	w.Must(200, w.alice, "POST", "/scheduled", m{"channelId": w.town, "body": "good morning", "sendAt": later}, &ok)
	w.Must(200, w.bob, "POST", "/scheduled", m{"channelId": w.secret, "body": "too late", "sendAt": later}, &refused)
	if st, _ := w.raw(w.carol, "DELETE", "/scheduled/"+ok.ID.String(), nil); st != 404 {
		t.Errorf("someone else deleted it: %d", st)
	}
	w.Exec(`UPDATE scheduled_messages SET send_at=now()`)
	w.Exec(`DELETE FROM channel_members WHERE channel_id=$1 AND user_id=$2`, w.secret, w.bob.ID)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := w.s.sendDue(ctx); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := w.count(`SELECT count(*) FROM messages WHERE body='good morning'`); n != 1 {
		t.Fatalf("sent %d times", n)
	}
	var list struct{ Items []scheduled }
	w.Must(200, w.bob, "GET", "/scheduled", nil, &list)
	if len(list.Items) != 1 || list.Items[0].Error == "" || w.count(`SELECT count(*) FROM messages WHERE body='too late'`) != 0 {
		t.Fatalf("refused send: %+v", list.Items)
	}

	msg := w.send(w.alice, w.town, "remember this")
	w.Must(204, w.carol, "PUT", "/messages/"+msg.ID.String()+"/saved", m{"remindAt": time.Now()}, nil)
	for range 3 {
		if err := w.s.remindDue(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := w.count(`SELECT count(*) FROM events WHERE type='reminder'`); n != 1 {
		t.Fatalf("reminded %d times", n)
	}
}

func TestCatchUpOrderAndDone(t *testing.T) {
	w := newMsgWorld(t)
	root := w.send(w.carol, w.town, "topic")
	w.send(w.bob, w.town, "@channel heads up")
	w.send(w.bob, w.town, "@carol one", m{"rootId": root.ID})
	w.send(w.bob, w.town, "@carol two", m{"rootId": root.ID})
	urgent := w.send(w.alice, w.town, "@carol now", m{"priority": "urgent", "persistent": true})
	w.send(w.alice, w.announced, "not addressed to carol")
	if w.count(`SELECT count(*) FROM notification_queue WHERE kind='persistent' AND user_id=$1 AND run_at>now()+interval '4 minutes'`, w.carol.ID) != 1 {
		t.Error("persistent notification not queued")
	}
	type item struct {
		Type, Reason string
		Count        int
		Message      core.Message
	}
	var cu struct {
		Items    []item
		Channels []unreadChannel
	}
	w.Must(200, w.carol, "GET", "/catch-up", nil, &cu)
	if len(cu.Items) != 3 || cu.Items[0].Type != "ack" || cu.Items[0].Message.ID != urgent.ID || cu.Items[1].Reason != "direct" || cu.Items[1].Count != 2 || cu.Items[2].Reason != "channel" {
		t.Fatalf("items: %+v", cu.Items)
	}
	w.Must(204, w.carol, "POST", "/catch-up/done", m{"messageIds": []core.ID{cu.Items[1].Message.ID}}, nil)
	w.Must(200, w.carol, "GET", "/catch-up", nil, &cu)
	if len(cu.Items) != 2 {
		t.Fatalf("after clearing the thread: %+v", cu.Items)
	}
	w.Must(204, w.carol, "POST", "/messages/"+urgent.ID.String()+"/ack", nil, nil)
	w.Must(204, w.carol, "POST", "/catch-up/done", m{"all": true}, nil)
	w.Must(200, w.carol, "GET", "/catch-up", nil, &cu)
	if len(cu.Items) != 0 || w.count(`SELECT count(*) FROM notification_queue WHERE kind='persistent' AND done_at IS NULL`) != 0 {
		t.Fatalf("left: %+v", cu.Items)
	}
}

func TestTypingNeedsPostAccess(t *testing.T) {
	var typing core.SocketHandler
	e := coretest.New(t, func(app *core.App) {
		app.OnSocket = func(_ string, h core.SocketHandler) { typing = h }
		registerMessages(app)
	})
	alice, eve := e.User("alice"), e.User("eve")
	ch := e.Channel(e.Team("plat", alice), "private", "secret", alice)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := e.App.DB.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `LISTEN muster_eph`); err != nil {
		t.Fatal(err)
	}
	data := []byte(`{"channelId":"` + ch.String() + `"}`)
	typing(ctx, eve, "c1", data)
	typing(ctx, alice, "c2", data)
	n, err := conn.Conn().WaitForNotification(ctx)
	if err != nil || !strings.Contains(n.Payload, alice.ID.String()) || strings.Contains(n.Payload, eve.ID.String()) {
		t.Fatalf("got %v %v", n, err)
	}
}
