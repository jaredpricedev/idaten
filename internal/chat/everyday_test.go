package chat

import (
	"context"
	"strings"
	"sync"
	"testing"

	"idaten/internal/core"
)

// newWorld is msgWorld with the channel routes too.
func newWorld(t *testing.T) *msgWorld {
	w := newMsgWorld(t)
	registerChannels(w.App)
	return w
}

func (w *msgWorld) thread(u *core.User, root core.ID) (out struct{ Messages []core.Message }) {
	w.T.Helper()
	w.Must(200, u, "GET", "/messages/"+root.String()+"/thread", nil, &out)
	return
}
func (w *msgWorld) timeline(u *core.User, ch core.ID) []core.Message {
	w.T.Helper()
	var p messagePage
	w.Must(200, u, "GET", "/channels/"+ch.String()+"/messages?limit=200", nil, &p)
	return p.Messages
}
func bodies(l []core.Message) string {
	var b []string
	for _, m := range l {
		if m.Kind != "system" {
			b = append(b, m.Body)
		}
	}
	return strings.Join(b, ",")
}
func (w *msgWorld) move(want int, u *core.User, in m) (out moveResult) {
	w.T.Helper()
	w.Must(want, u, "POST", "/messages/move", in, &out)
	return
}

func TestMoveConversationToAnotherChannel(t *testing.T) {
	w := newWorld(t)
	root := w.send(w.bob, w.town, "@alice @carol disk full")
	w.send(w.alice, w.town, "looking", m{"rootId": root.ID})
	w.send(w.bob, w.town, "thanks PLAT-12", m{"rootId": root.ID, "broadcast": true})
	w.send(w.carol, w.town, "after")
	w.Must(204, w.bob, "PUT", "/messages/"+root.ID.String()+"/pin", nil, nil)

	// carol is not in secret, bob may not move other people's replies into a private channel.
	w.move(403, w.bob, m{"messageIds": []core.ID{root.ID}, "channelId": w.secret})
	w.move(404, w.eve, m{"messageIds": []core.ID{root.ID}, "channelId": w.secret})
	w.move(404, w.carol, m{"messageIds": []core.ID{root.ID}, "channelId": w.secret})

	out := w.move(200, w.alice, m{"messageIds": []core.ID{root.ID}, "channelId": w.secret, "note": true})
	if out.Moved != 3 || out.RootID != root.ID {
		t.Fatalf("moved %+v", out)
	}
	if got := bodies(w.timeline(w.carol, w.town)); got != "after" {
		t.Fatalf("town still shows %q", got)
	}
	if got := bodies(w.timeline(w.bob, w.secret)); got != "@alice @carol disk full,thanks PLAT-12" {
		t.Fatalf("secret shows %q", got)
	}
	// Nobody in town who reconnects is sent the text again.
	if n := w.count(`SELECT count(*) FROM events WHERE target=$1 AND (data::text LIKE '%disk full%' OR data::text LIKE '%PLAT-12%' OR data::text LIKE '%looking%')`, w.town); n != 0 {
		t.Fatalf("%d events of town still hold the text", n)
	}
	th := w.thread(w.bob, root.ID)
	if len(th.Messages) != 3 || th.Messages[0].ReplyCount != 2 || th.Messages[0].PinnedAt != nil {
		t.Fatalf("thread after the move: %d messages, first %+v", len(th.Messages), th.Messages[0])
	}
	// Whoever is not in the new channel can no longer open it, is not reminded of it, and is not told its name.
	w.Must(404, w.carol, "GET", "/messages/"+root.ID.String(), nil, nil)
	if n := w.count(`SELECT mention_count FROM channel_members WHERE channel_id=$1 AND user_id=$2`, w.town, w.carol.ID); n != 0 {
		t.Fatalf("carol still has %d mentions in town", n)
	}
	var cu struct{ Items []any }
	w.Must(200, w.carol, "GET", "/catch-up", nil, &cu)
	if len(cu.Items) != 0 {
		t.Fatalf("carol's Catch up still lists a message she cannot open: %v", cu.Items)
	}
	for _, x := range w.timeline(w.carol, w.town) {
		if x.Kind == "system" && (strings.Contains(x.Body, "secret") || strings.Contains(x.Body, root.ID.String())) {
			t.Fatalf("the note names a private channel: %q", x.Body)
		}
	}
	if n := w.count(`SELECT count(*) FROM events WHERE target=$1 AND type='messages.moved' AND data->>'toChannelId' IS NOT NULL`, w.town); n != 0 {
		t.Fatal("the event tells the old channel which private channel it went to")
	}
	// Moving again keeps the whole trail.
	w.move(200, w.alice, m{"messageIds": []core.ID{root.ID}, "channelId": w.town})
	if n := w.count(`SELECT count(*) FROM message_moves WHERE message_id=$1`, root.ID); n != 2 {
		t.Fatalf("%d moves recorded", n)
	}
}

func TestSplitAndJoinConversations(t *testing.T) {
	w := newWorld(t)
	root := w.send(w.alice, w.town, "deploy")
	a := w.send(w.bob, w.town, "done?", m{"rootId": root.ID})
	b := w.send(w.bob, w.town, "also, lunch?", m{"rootId": root.ID})
	c := w.send(w.bob, w.town, "tacos", m{"rootId": root.ID, "broadcast": true})
	w.Must(200, w.alice, "PUT", "/messages/"+b.ID.String()+"/mark", m{"kind": "answer"}, nil)

	out := w.move(200, w.bob, m{"messageIds": []core.ID{c.ID, b.ID}, "note": true})
	if out.RootID != b.ID {
		t.Fatalf("the earliest message should start the new conversation: %+v", out)
	}
	if got := bodies(w.thread(w.bob, b.ID).Messages); got != "also, lunch?,tacos" {
		t.Fatalf("new conversation %q", got)
	}
	old := w.thread(w.bob, root.ID).Messages
	if bodies(old) != "deploy,done?" || old[0].ReplyCount != 1 {
		t.Fatalf("old conversation %q with %d replies", bodies(old), old[0].ReplyCount)
	}
	if strings.Contains(string(old[0].Props), "answered") {
		t.Fatal("the question still names an answer that moved away")
	}
	if got := bodies(w.timeline(w.bob, w.town)); got != "deploy,also, lunch?" {
		t.Fatalf("timeline %q", got)
	}
	// And back again, as part of the first one.
	w.move(400, w.bob, m{"messageIds": []core.ID{a.ID}, "rootId": root.ID})
	w.move(200, w.bob, m{"messageIds": []core.ID{b.ID}, "rootId": root.ID})
	if got := bodies(w.thread(w.bob, root.ID).Messages); got != "deploy,done?,also, lunch?,tacos" {
		t.Fatalf("joined conversation %q", got)
	}
	w.move(400, w.alice, m{"messageIds": []core.ID{root.ID}, "rootId": root.ID})
	// Two separate messages stay separate in another channel, or become one when asked.
	x, y := w.send(w.alice, w.town, "x"), w.send(w.alice, w.town, "y")
	w.move(200, w.alice, m{"messageIds": []core.ID{x.ID, y.ID}, "channelId": w.secret})
	if got := bodies(w.timeline(w.alice, w.secret)); got != "x,y" {
		t.Fatalf("secret %q", got)
	}
	w.move(200, w.alice, m{"messageIds": []core.ID{x.ID, y.ID}, "together": true})
	if got := bodies(w.timeline(w.alice, w.secret)); got != "x" {
		t.Fatalf("secret %q", got)
	}
}

func TestMoveRespectsMarkingsHoldsAndRaces(t *testing.T) {
	w := newWorld(t)
	w.Exec(`UPDATE channels SET classification='cui' WHERE id=$1`, w.secret)
	msg := w.send(w.alice, w.secret, "marked")
	w.move(403, w.alice, m{"messageIds": []core.ID{msg.ID}, "channelId": w.town})
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action='message.move' AND outcome='denied'`); n != 1 {
		t.Fatalf("%d refused moves in the audit log", n)
	}
	// A hold on the channel a message came from still holds it.
	held := w.send(w.alice, w.town, "evidence")
	w.Exec(`INSERT INTO legal_holds(id,name,channel_ids,user_ids) VALUES($1,'case',$2,'{}')`, core.NewID(), []core.ID{w.town})
	w.move(200, w.alice, m{"messageIds": []core.ID{held.ID}, "channelId": w.secret})
	if n := w.count(`SELECT count(*) FROM messages m WHERE id=$1 AND msg_held(channel_id,user_id,created_at)`, held.ID); n != 1 {
		t.Fatal("moving a message ended the legal hold on it")
	}
	if n := w.count(`SELECT count(*) FROM messages m WHERE id=$1 AND msg_held(channel_id,user_id,created_at)`, msg.ID); n != 0 {
		t.Fatal("a message that was never in the held channel is held")
	}
	// Replies sent while the conversation moves either arrive before it and go along, or are refused. None is left behind.
	root := w.send(w.alice, w.announced, "race")
	w.Exec(`UPDATE channels SET posting='everyone' WHERE id=$1`, w.announced)
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var raw any
			if st := w.Do(w.bob, "POST", "/channels/"+w.announced.String()+"/messages", m{"body": "r", "rootId": root.ID}, &raw); st != 200 && st != 409 && st != 422 {
				t.Errorf("reply: %d %v", st, raw)
			}
		}()
	}
	w.move(200, w.alice, m{"messageIds": []core.ID{root.ID}, "channelId": w.town})
	wg.Wait()
	if n := w.count(`SELECT count(*) FROM messages r JOIN messages m ON m.id=r.root_id WHERE r.channel_id<>m.channel_id`); n != 0 {
		t.Fatalf("%d replies are in another channel than their conversation", n)
	}
	if n := w.count(`SELECT count(*) FROM messages m WHERE id=$1 AND reply_count=(SELECT count(*) FROM messages WHERE root_id=m.id)`, root.ID); n != 1 {
		t.Fatal("the reply count is wrong after the race")
	}
}

func TestDecisionsAndAnswers(t *testing.T) {
	w := newWorld(t)
	q := w.send(w.bob, w.town, "Which version?")
	r1, r2 := w.send(w.alice, w.town, "17", m{"rootId": q.ID}), w.send(w.alice, w.town, "18", m{"rootId": q.ID})
	path := func(x core.Message) string { return "/messages/" + x.ID.String() + "/mark" }
	w.Must(400, w.bob, "PUT", path(q), m{"kind": "answer"}, nil)
	w.Must(200, w.bob, "PUT", path(r1), m{"kind": "answer"}, nil)
	w.Must(200, w.bob, "PUT", path(r2), m{"kind": "answer"}, nil)
	var got core.Message
	w.Must(200, w.bob, "GET", "/messages/"+r1.ID.String(), nil, &got)
	if strings.Contains(string(got.Props), "mark") {
		t.Fatal("a question has two answers")
	}
	w.Must(200, w.bob, "GET", "/messages/"+q.ID.String(), nil, &got)
	if !strings.Contains(string(got.Props), r2.ID.String()) {
		t.Fatalf("the question does not name its answer: %s", got.Props)
	}
	w.Must(200, w.alice, "PUT", path(q), m{"kind": "decision"}, nil)
	w.Must(200, w.alice, "PUT", path(q), m{"kind": "decision", "ended": true}, nil)
	var list struct{ Items []markedItem }
	w.Must(200, w.carol, "GET", "/channels/"+w.town.String()+"/marks", nil, &list)
	if len(list.Items) != 2 || list.Items[0].Root == nil || !strings.Contains(string(list.Items[1].Message.Props), "ended") {
		t.Fatalf("list %+v", list.Items)
	}
	w.Must(404, w.eve, "GET", "/channels/"+w.town.String()+"/marks", nil, nil)
	w.Must(404, w.eve, "PUT", path(q), m{"kind": "decision"}, nil)
	// The caller cannot forge a mark through props.
	fake := w.send(w.alice, w.town, "x", m{"props": m{"mark": m{"kind": "decision"}}})
	if strings.Contains(string(fake.Props), "mark") {
		t.Fatal("a mark was set through props")
	}
	w.Must(204, w.alice, "DELETE", "/messages/"+r2.ID.String(), nil, nil)
	w.Must(200, w.bob, "GET", "/messages/"+q.ID.String(), nil, &got)
	if strings.Contains(string(got.Props), "answered") {
		t.Fatal("the question names a deleted answer")
	}
}

func TestChannelSharedBetweenTeams(t *testing.T) {
	w := newWorld(t)
	dave, frank := w.User("dave"), w.User("frank")
	net := w.Team("net", dave, frank)
	town, secret := "/channels/"+w.town.String(), "/channels/"+w.secret.String()
	w.Must(404, dave, "GET", town, nil, nil)
	w.Must(404, w.alice, "PUT", town+"/teams/"+net.String(), nil, nil) // not a team she is in
	w.addTeam(net, w.alice)
	w.Must(403, w.bob, "PUT", town+"/teams/"+net.String(), nil, nil)
	w.Must(204, w.alice, "PUT", town+"/teams/"+net.String(), nil, nil)
	w.Must(204, w.alice, "PUT", secret+"/teams/"+net.String(), nil, nil)

	var ch myChannel
	w.Must(200, dave, "GET", town, nil, &ch)
	if ch.CanManage || ch.CanPost {
		t.Fatal("an admin of the other team manages the channel")
	}
	w.Must(404, dave, "GET", secret, nil, nil) // private stays private
	var browse struct {
		Items []struct{ Channel core.Channel }
	}
	w.Must(200, dave, "GET", "/teams/"+net.String()+"/channels?q=town", nil, &browse)
	if len(browse.Items) != 1 {
		t.Fatalf("the other team browses %d channels", len(browse.Items))
	}
	w.Must(200, dave, "POST", town+"/join", nil, nil)
	w.Must(204, w.alice, "POST", secret+"/members", m{"userIds": []core.ID{dave.ID}}, nil)
	w.send(dave, w.town, "hello from net @bob")
	w.send(dave, w.secret, "in here too")
	var found struct{ Messages []any }
	w.Must(200, frank, "GET", "/search?q=hello&teamId="+net.String(), nil, &found)
	if len(found.Messages) != 1 {
		t.Fatal("someone in the other team cannot find a message in the shared public channel")
	}
	var boot struct{ Channels []myChannel }
	registerPeople(w.App)
	w.Must(200, dave, "GET", "/bootstrap", nil, &boot)
	if len(boot.Channels) != 3 { // general, town, secret
		t.Fatalf("dave starts with %d channels", len(boot.Channels))
	}
}

func (w *msgWorld) addTeam(team core.ID, u *core.User) {
	w.T.Helper()
	if err := w.App.Tx(context.Background(), func(tx *core.Tx) error { return tx.AddTeamMember(context.Background(), team, u.ID, "admin", "manual") }); err != nil {
		w.T.Fatal(err)
	}
}

func TestEndingASharedChannel(t *testing.T) {
	w := newWorld(t)
	dave := w.User("dave")
	net := w.Team("net", dave, w.alice)
	town, secret := "/channels/"+w.town.String(), "/channels/"+w.secret.String()
	w.Must(204, w.alice, "PUT", town+"/teams/"+net.String(), nil, nil)
	w.Must(204, w.alice, "PUT", secret+"/teams/"+net.String(), nil, nil)
	w.Must(200, dave, "POST", town+"/join", nil, nil)
	w.Must(204, w.alice, "POST", secret+"/members", m{"userIds": []core.ID{dave.ID}}, nil)
	msg := w.send(dave, w.town, "mine")

	// alice is in both teams: leaving net keeps her in town; leaving plat would keep her through net.
	w.Must(204, w.alice, "POST", "/teams/"+net.String()+"/leave", nil, nil)
	if n := w.count(`SELECT count(*) FROM channel_members WHERE user_id=$1 AND channel_id=ANY($2)`, w.alice.ID, []core.ID{w.town, w.secret}); n != 2 {
		t.Fatalf("alice kept %d of 2 channels", n)
	}
	// The admin of the other team may end it too, but nobody else there may.
	w.Must(403, w.bob, "DELETE", town+"/teams/"+net.String(), nil, nil)
	w.Must(204, dave, "DELETE", town+"/teams/"+net.String(), nil, nil)
	w.Must(404, dave, "GET", town, nil, nil)
	w.Must(404, dave, "GET", "/messages/"+msg.ID.String(), nil, nil)
	// A private channel is never left without an admin.
	w.Exec(`UPDATE channel_members SET role=CASE WHEN user_id=$2 THEN 'admin' ELSE 'member' END WHERE channel_id=$1`, w.secret, dave.ID)
	w.Must(409, dave, "DELETE", secret+"/teams/"+net.String(), nil, nil)
	w.Must(204, dave, "POST", "/teams/"+net.String()+"/members", m{"userIds": []core.ID{w.carol.ID}}, nil)
	w.Must(204, dave, "PATCH", "/teams/"+net.String()+"/members/"+w.carol.ID.String(), m{"role": "admin"}, nil)
	w.Must(204, w.carol, "DELETE", "/teams/"+net.String()+"/members/"+dave.ID.String(), nil, nil)
	if n := w.count(`SELECT count(*) FROM channel_members WHERE channel_id=$1 AND role='admin'`, w.secret); n != 1 {
		t.Fatalf("the private channel has %d admins", n)
	}
	if n := w.count(`SELECT count(*) FROM channel_members WHERE channel_id=$1 AND user_id=$2`, w.secret, dave.ID); n != 0 {
		t.Fatal("dave kept the shared channel after leaving the team it came through")
	}
}

func TestReadReceiptsAreOptInAndStartFromNow(t *testing.T) {
	w := newWorld(t)
	town := "/channels/" + w.town.String()
	old := w.send(w.alice, w.town, "before")
	w.Must(204, w.bob, "POST", town+"/read", m{"seq": old.Seq}, nil)
	var out struct {
		Since *int64
		Items []readTo
	}
	w.Must(200, w.alice, "GET", town+"/receipts", nil, &out)
	if out.Since != nil || len(out.Items) != 0 {
		t.Fatal("receipts are shown before anyone turned them on")
	}
	w.Must(403, w.bob, "PATCH", town, m{"receipts": true}, nil)
	w.Must(200, w.alice, "PATCH", town, m{"receipts": true}, nil)
	at := func(u *core.User) int64 {
		w.Must(200, w.alice, "GET", town+"/receipts", nil, &out)
		for _, r := range out.Items {
			if r.UserID == u.ID {
				return r.Seq
			}
		}
		t.Fatalf("%s is missing", u.Username)
		return 0
	}
	if at(w.bob) != *out.Since || at(w.carol) != *out.Since {
		t.Fatal("what people read before receipts were on is visible")
	}
	msg := w.send(w.alice, w.town, "after")
	w.Must(204, w.bob, "POST", town+"/read", m{"seq": msg.Seq}, nil)
	if at(w.bob) != msg.Seq || at(w.carol) >= msg.Seq {
		t.Fatal("bob read it and carol did not")
	}
	w.Must(404, w.eve, "GET", town+"/receipts", nil, nil)
	// In a direct message either person may turn them on or off.
	var dm myChannel
	w.Must(200, w.alice, "POST", "/direct", m{"userIds": []core.ID{w.bob.ID}}, &dm)
	w.Must(200, w.alice, "PATCH", "/channels/"+dm.ID.String(), m{"receipts": true}, nil)
	w.Must(200, w.bob, "PATCH", "/channels/"+dm.ID.String(), m{"receipts": false}, nil)
	w.Exec(`INSERT INTO settings(key,value) VALUES('site','{"allowReceipts":false}') ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`)
	w.App.DropSettings()
	w.Must(403, w.alice, "PATCH", "/channels/"+dm.ID.String(), m{"receipts": true}, nil)
	w.Must(200, w.alice, "GET", town+"/receipts", nil, &out)
	if len(out.Items) != 0 {
		t.Fatal("the server-wide switch does not hide receipts that were on")
	}
}

// Every delete holds the publication lock, so it may not read through the day's events.
func TestDeleteFindsItsEventsByIndex(t *testing.T) {
	w := newWorld(t)
	msg := w.send(w.alice, w.town, "short-lived")
	var plan string
	if err := w.App.Tx(context.Background(), func(tx *core.Tx) error {
		if _, err := tx.Exec(context.Background(), `SET LOCAL enable_seqscan=off`); err != nil {
			return err
		}
		rows, err := tx.Query(context.Background(), `EXPLAIN SELECT 1 FROM events WHERE data->'message'->>'id'=ANY($1) AND type IN ('message.new','message.updated','reminder')`, []string{msg.ID.String()})
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var l string
			if err := rows.Scan(&l); err != nil {
				return err
			}
			plan += l + "\n"
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan, "events_message") {
		t.Fatalf("the index is not used:\n%s", plan)
	}
}
