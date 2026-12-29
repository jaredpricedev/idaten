package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"muster/internal/core"
)

// follower keeps a copy of a channel from nothing but the list of changes, as a bot would.
type follower struct {
	w     *msgWorld
	u     *core.User
	ch    core.ID
	at    int64
	copy  map[core.ID]*core.Message
	pages int
}

func (w *msgWorld) changes(u *core.User, ch core.ID, query string) (out channelChanges) {
	w.T.Helper()
	w.Must(200, u, "GET", "/channels/"+ch.String()+"/changes"+query, nil, &out)
	return
}

// follow starts at the present position.
func (w *msgWorld) follow(u *core.User, ch core.ID) *follower {
	w.T.Helper()
	p := w.changes(u, ch, "")
	if p.Next == 0 && w.count(`SELECT count(*) FROM messages`) > 0 || p.More || len(p.Changes) != 0 {
		w.T.Fatalf("a start that is not one: %+v", p)
	}
	return &follower{w: w, u: u, ch: ch, at: p.Next, copy: map[core.ID]*core.Message{}}
}

// read takes everything there is and returns it as "body: what what" lines, a message that is gone as its id.
func (f *follower) read(limit int) (got []string) {
	f.w.T.Helper()
	for {
		p := f.w.changes(f.u, f.ch, fmt.Sprintf("?after=%d&limit=%d", f.at, limit))
		f.pages++
		last := f.at
		seen := map[core.ID]bool{}
		for _, c := range p.Changes {
			if c.Position <= last || c.Position > p.Next || seen[c.ID] || len(c.What) == 0 || (c.Message == nil) != slices.Equal(c.What, []string{"left"}) {
				f.w.T.Fatalf("after %d, next %d: out of order, twice or without a reason: %+v", f.at, p.Next, c)
			}
			last, seen[c.ID] = c.Position, true
			name := c.ID.String()
			if c.Message == nil {
				delete(f.copy, c.ID)
			} else {
				if c.Message.ID != c.ID || c.Message.RootID != c.RootID || c.Message.ChannelID != f.ch {
					f.w.T.Fatalf("a change and its message disagree: %+v", c)
				}
				f.copy[c.ID], name = c.Message, c.Message.Body
			}
			got = append(got, name+": "+strings.Join(c.What, " "))
		}
		if p.Next < f.at || p.More && (p.Next == f.at || len(p.Changes) == 0) {
			f.w.T.Fatalf("the position does not move on: %d then %+v", f.at, p)
		}
		f.at = p.Next
		if !p.More {
			return got
		}
	}
}

func (f *follower) want(lines ...string) {
	f.w.T.Helper()
	if got := f.read(100); !slices.Equal(got, lines) {
		f.w.T.Fatalf("got %q, want %q", got, lines)
	}
}

// wantTogether is want for things that happened in one step, which have no order among them.
func (f *follower) wantTogether(lines ...string) {
	f.w.T.Helper()
	if got := sorted(f.read(100)); !slices.Equal(got, sorted(lines)) {
		f.w.T.Fatalf("got %q, want %q", got, lines)
	}
}

func (w *msgWorld) must(status int, u *core.User, method string, msg core.ID, rest string, body any) {
	w.T.Helper()
	w.Must(status, u, method, "/messages/"+msg.String()+rest, body, nil)
}

// The three things people told us, in their own order.
func TestCatchingUpMissesNothing(t *testing.T) {
	w := newWorld(t)
	var all []core.Message
	for i := range 6 {
		all = append(all, w.send(w.alice, w.town, fmt.Sprint("m", i)))
	}
	after := func(seq int64) channelChanges { return w.changes(w.bob, w.town, fmt.Sprintf("?after=%d", seq)) }

	// "I asked for everything after a message and got an empty list, although there was a reply."
	reply := w.send(w.carol, w.town, "late reply", m{"rootId": all[0].ID})
	got := after(all[5].Seq)
	if len(got.Changes) != 1 || got.Changes[0].ID != reply.ID || got.Changes[0].RootID != all[0].ID || !slices.Equal(got.Changes[0].What, []string{"new"}) || got.Next < reply.Seq {
		t.Fatalf("the reply is not in the list: %+v", got)
	}
	if !slices.ContainsFunc(got.Users, func(u core.WireUser) bool { return u.ID == w.carol.ID }) {
		t.Fatal("the author of the reply is not named")
	}

	// "An edit to a message I have read must move my cursor, although the id stays."
	before := got.Next
	w.must(200, w.alice, "PATCH", all[2].ID, "", m{"body": "m2, corrected"})
	got = after(before)
	if len(got.Changes) != 1 || got.Changes[0].ID != all[2].ID || got.Changes[0].Position <= before || got.Next < got.Changes[0].Position || got.Changes[0].Message.Body != "m2, corrected" {
		t.Fatalf("the edit is not in the list: %+v", got)
	}
	// Nothing new: an empty list that still says where to go on from.
	if again := after(got.Next); len(again.Changes) != 0 || again.Next != got.Next || again.More {
		t.Fatalf("nothing happened, but %+v", again)
	}

	// "An expired cursor must say so and give a safe starting point."
	w.Exec(`UPDATE message_changes SET at=now()-interval '91 days'`)
	w.must(200, w.alice, "PATCH", all[3].ID, "", m{"body": "m3, corrected"})
	if err := w.s.forgetChanges(context.Background()); err != nil {
		t.Fatal(err)
	}
	var refused struct{ Error core.Error }
	w.Must(410, w.bob, "GET", fmt.Sprintf("/channels/%s/changes?after=%d", w.town, before), nil, &refused)
	var next int64
	fmt.Sscan(refused.Error.Fields["next"], &next)
	if refused.Error.Code != "resync" || next < got.Next {
		t.Fatalf("refused with %+v", refused.Error)
	}
	w.must(204, w.bob, "PUT", all[4].ID, "/reactions/eyes", nil)
	if got := after(next); len(got.Changes) != 1 || got.Changes[0].ID != all[4].ID {
		t.Fatalf("going on from the position in the refusal: %+v", got)
	}
}

func TestEveryKindOfChangeIsListed(t *testing.T) {
	w := newWorld(t)
	q := w.send(w.bob, w.town, "question")
	a1, a2 := w.send(w.alice, w.town, "first answer", m{"rootId": q.ID}), w.send(w.alice, w.town, "second answer", m{"rootId": q.ID})
	x := w.send(w.alice, w.town, "plain")
	f := w.follow(w.carol, w.town)

	w.must(200, w.alice, "PATCH", x.ID, "", m{"body": "plain, edited"})
	f.want("plain, edited: edited")
	w.must(204, w.bob, "PUT", x.ID, "/reactions/eyes", nil)
	f.want("plain, edited: reactions")
	if r := f.copy[x.ID].Reactions; len(r) != 1 || r[0].UserIDs[0] != w.bob.ID {
		t.Fatalf("reactions %+v", r)
	}
	w.must(204, w.bob, "PUT", x.ID, "/reactions/eyes", nil)
	f.want() // it was there already
	w.must(204, w.bob, "DELETE", x.ID, "/reactions/eyes", nil)
	f.want("plain, edited: reactions")

	w.must(200, w.bob, "PUT", x.ID, "/mark", m{"kind": "decision"})
	f.want("plain, edited: marked")
	w.must(200, w.bob, "PUT", x.ID, "/mark", m{"kind": "decision", "ended": true})
	f.want("plain, edited: marked")
	w.must(200, w.bob, "DELETE", x.ID, "/mark", nil)
	f.want("plain, edited: marked")
	// An answer changes the question too, and takes the mark off the answer before it.
	w.must(200, w.bob, "PUT", a1.ID, "/mark", m{"kind": "answer"})
	f.want("first answer: marked", "question: marked")
	w.must(200, w.bob, "PUT", a2.ID, "/mark", m{"kind": "answer"})
	f.wantTogether("first answer: marked", "question: marked", "second answer: marked")
	w.must(204, w.alice, "DELETE", a2.ID, "", nil)
	f.wantTogether(": deleted", "question: marked")
	if d := f.copy[a2.ID]; d.DeletedAt == nil || d.Body != "" {
		t.Fatalf("deleted message: %+v", d)
	}

	// What the server changes: an alert somebody took.
	if err := w.s.UpdateProps(context.Background(), x.ID, m{"alert": m{"state": "firing"}}); err != nil {
		t.Fatal(err)
	}
	f.want("plain, edited: edited")
	// Not changes: pins, link previews, a reply count, and saying the same again.
	w.must(204, w.alice, "PUT", x.ID, "/pin", nil)
	if err := w.s.UpdateProps(context.Background(), x.ID, m{"previews": []m{{"url": "https://example.test"}}, "alert": m{"state": "firing"}}); err != nil {
		t.Fatal(err)
	}
	w.must(200, w.alice, "PATCH", x.ID, "", m{"body": "plain, edited"})
	f.want()

	// Several at once come as one entry, at the latest of them, as the message is now.
	w.must(204, w.bob, "PUT", x.ID, "/reactions/eyes", nil)
	w.must(200, w.alice, "PATCH", x.ID, "", m{"body": "final"})
	w.must(200, w.alice, "PUT", x.ID, "/mark", m{"kind": "decision"})
	n := w.send(w.alice, w.town, "new one")
	w.must(204, w.bob, "PUT", x.ID, "/reactions/ok", nil)
	f.want("new one: new", "final: edited reactions marked")
	w.must(204, w.alice, "DELETE", n.ID, "", nil)
	n2 := w.send(w.alice, w.town, "gone before anybody asked")
	w.must(204, w.alice, "DELETE", n2.ID, "", nil)
	f.want(": deleted", ": new deleted")

	// A message from a server that knows nothing of this list is there all the same.
	w.Exec(`UPDATE messages SET body='by an older server' WHERE id=$1`, x.ID)
	f.want("by an older server: edited")
}

func sorted(s []string) []string { s = slices.Clone(s); slices.Sort(s); return s }

func TestChangesPageByPage(t *testing.T) {
	w := newWorld(t)
	f := w.follow(w.bob, w.town)
	var want []string
	var ids []core.ID
	for i := range 7 {
		ids = append(ids, w.send(w.alice, w.town, fmt.Sprint("m", i)).ID)
	}
	for i, id := range ids {
		w.must(204, w.bob, "PUT", id, "/reactions/eyes", nil)
		want = append(want, fmt.Sprintf("m%d: new", i))
	}
	for i := range ids {
		want = append(want, fmt.Sprintf("m%d: reactions", i))
	}
	// Two at a time: each message is told when it is reached, and again at its later change.
	if got := f.read(2); !slices.Equal(got, want) || f.pages != 7 {
		t.Fatalf("%d pages: %q", f.pages, got)
	}
	for id, m := range f.copy {
		if len(m.Reactions) != 1 {
			t.Fatalf("%s has no reaction", id)
		}
	}
	// A page is never larger than asked for or than 200, and says that there is more only when there is.
	start := w.changes(w.bob, w.town, "?after=0&limit=14")
	if len(start.Changes) != 7 || start.More {
		t.Fatalf("everything in one page: %d, more %v", len(start.Changes), start.More)
	}
	if p := w.changes(w.bob, w.town, "?after=0&limit=13"); !p.More || p.Next != start.Next-1 {
		t.Fatalf("one short: more %v, next %d of %d", p.More, p.Next, start.Next)
	}
}

func TestChangesFollowAMove(t *testing.T) {
	w := newWorld(t)
	root := w.send(w.bob, w.town, "root")
	reply := w.send(w.alice, w.town, "reply", m{"rootId": root.ID})
	town, secret := w.follow(w.carol, w.town), w.follow(w.bob, w.secret)
	w.must(200, w.alice, "PATCH", reply.ID, "", m{"body": "reply 2"})

	w.move(200, w.alice, m{"messageIds": []core.ID{root.ID}, "channelId": w.secret})
	// Where it was: only that it is gone, not where it went or what it says. The edit before it no longer matters.
	town.wantTogether(root.ID.String()+": left", reply.ID.String()+": left")
	p := w.changes(w.carol, w.town, fmt.Sprintf("?after=%d", root.Seq))
	if raw, _ := json.Marshal(p); strings.Contains(string(raw), "reply 2") || strings.Contains(string(raw), w.secret.String()) || strings.Count(string(raw), `"rootId":"`+root.ID.String()) != 1 {
		t.Fatalf("the old channel is told %s", raw)
	}
	secret.wantTogether("root: arrived", "reply 2: arrived")
	if secret.copy[reply.ID].RootID != root.ID {
		t.Fatal("the reply lost its question")
	}

	// And back.
	w.move(200, w.alice, m{"messageIds": []core.ID{root.ID}, "channelId": w.town})
	secret.wantTogether(root.ID.String()+": left", reply.ID.String()+": left")
	town.wantTogether("root: arrived", "reply 2: arrived")
	// Whoever did not ask in between sees them once, here.
	late := &follower{w: w, u: w.carol, ch: w.town, at: reply.Seq, copy: map[core.ID]*core.Message{}}
	late.wantTogether("root: arrived", "reply 2: arrived")
	w.must(200, w.alice, "PATCH", reply.ID, "", m{"body": "reply 3"})
	town.want("reply 3: edited")
	secret.want()

	// Within a channel a message arrives in its new conversation.
	other := w.send(w.alice, w.town, "other")
	town.want("other: new")
	w.move(200, w.alice, m{"messageIds": []core.ID{reply.ID}, "rootId": other.ID})
	town.want("reply 3: arrived")
	if town.copy[reply.ID].RootID != other.ID {
		t.Fatal("the reply still hangs from its old question")
	}
}

func TestChangesShowWhatTheChannelShows(t *testing.T) {
	w := newWorld(t)
	f, author := w.follow(w.bob, w.town), w.follow(w.alice, w.town)
	burn := w.send(w.alice, w.town, "zebra", m{"burnSeconds": 30})
	f.want(": new")
	author.want("zebra: new")
	if !f.copy[burn.ID].Burned {
		t.Fatal("a burn-on-read message without its flame")
	}
	w.must(200, w.bob, "POST", burn.ID, "/reveal", nil)
	if p := w.changes(w.bob, w.town, fmt.Sprintf("?after=%d", burn.Seq-1)); p.Changes[0].Message.Body != "zebra" {
		t.Fatalf("revealed, but %+v", p.Changes[0].Message)
	}
	w.Exec(`UPDATE messages SET expires_at=now()-interval '1 second' WHERE id=$1`, burn.ID)
	if err := w.s.burnExpired(context.Background()); err != nil {
		t.Fatal(err)
	}
	author.want(": deleted")

	// Erased by retention: gone, for those who had it and those who had not.
	old := w.send(w.alice, w.town, "expires")
	f.read(100)
	w.must(204, w.alice, "PUT", old.ID, "/reactions/eyes", nil)
	w.Exec(`DELETE FROM messages WHERE id=$1`, old.ID)
	f.want(old.ID.String() + ": left")
	if n := w.count(`SELECT count(*) FROM message_changes WHERE message_id=$1`, old.ID); n != 1 {
		t.Fatalf("%d rows are kept for an erased message", n)
	}
	// One that was deleted long before: its readers know already.
	w.must(204, w.alice, "DELETE", w.send(w.alice, w.town, "deleted").ID, "", nil)
	f.read(100)
	w.Exec(`DELETE FROM messages WHERE body='' AND deleted_at IS NOT NULL`)
	f.want()
}

func TestChangesAccessAndBadPositions(t *testing.T) {
	w := newWorld(t)
	msg := w.send(w.alice, w.secret, "quiet")
	w.send(w.alice, w.town, "loud")
	guest := w.User("guest")
	w.addTeam(w.team, guest)
	w.Exec(`UPDATE users SET is_guest=true WHERE id=$1`, guest.ID)
	for _, x := range []struct {
		who string
		u   *core.User
		ch  core.ID
	}{{"team member", w.carol, w.secret}, {"outsider", w.eve, w.secret}, {"outsider", w.eve, w.town}, {"guest", guest, w.town}} {
		base := "/channels/" + x.ch.String()
		for _, r := range [][2]string{{"GET", "/changes"}, {"GET", "/changes?after=0"}, {"GET", "/changes?after=99999999"}, {"GET", "/changes?after=x"}, {"GET", "/edits"}, {"POST", "/edits/seen"}} {
			if st, body := w.raw(x.u, r[0], base+r[1], m{"position": 1}); st != 404 {
				t.Errorf("%s: %s %s: %d %s", x.who, r[0], r[1], st, body)
			}
		}
	}
	// A guest in the channel, and somebody who looks at a public channel without having joined it.
	w.Exec(`INSERT INTO channel_members(channel_id,user_id) VALUES($1,$2)`, w.town, guest.ID)
	w.Exec(`DELETE FROM channel_members WHERE channel_id=$1 AND user_id=$2`, w.town, w.carol.ID)
	for _, u := range []*core.User{guest, w.carol} {
		if p := w.changes(u, w.town, "?after=0"); len(p.Changes) != 1 || p.Changes[0].Message.Body != "loud" {
			t.Fatalf("%s: %+v", u.Username, p)
		}
	}
	w.Must(204, w.carol, "POST", "/channels/"+w.town.String()+"/edits/seen", m{"position": 1}, nil)

	// Whoever is removed gets nothing more, whatever position they hold.
	f := w.follow(w.bob, w.secret)
	w.Must(204, w.alice, "DELETE", "/channels/"+w.secret.String()+"/members/"+w.bob.ID.String(), nil, nil)
	w.must(200, w.alice, "PATCH", msg.ID, "", m{"body": "quieter"})
	w.Must(404, w.bob, "GET", fmt.Sprintf("/channels/%s/changes?after=%d", w.secret, f.at), nil, nil)

	now := w.changes(w.alice, w.town, "").Next
	for _, bad := range []string{"-1", "x", "1.5", "1e3", "%20", "99999999999999999999", fmt.Sprint(now + 1), fmt.Sprint(now + 1000)} {
		var refused struct{ Error core.Error }
		w.Must(410, w.alice, "GET", "/channels/"+w.town.String()+"/changes?after="+bad, nil, &refused)
		if refused.Error.Code != "resync" || refused.Error.Fields["next"] != fmt.Sprint(now) {
			t.Errorf("after=%s: %+v", bad, refused.Error)
		}
	}
}

// The start of the list on a server that was in use before: what was changed then is not known, and is not kept quiet.
func TestChangesFromBeforeTheListBegan(t *testing.T) {
	w := newWorld(t)
	old := w.send(w.alice, w.town, "old")
	now := w.changes(w.bob, w.town, "").Next
	w.Exec(`UPDATE message_changes_start SET position=$1`, now)
	w.Must(410, w.bob, "GET", fmt.Sprintf("/channels/%s/changes?after=%d", w.town, old.Seq-1), nil, nil)
	if p := w.changes(w.bob, w.town, fmt.Sprintf("?after=%d", now)); p.Next != now || len(p.Changes) != 0 {
		t.Fatalf("the position given out does not work: %+v", p)
	}
}

func TestOldChangesAreForgotten(t *testing.T) {
	w := newWorld(t)
	x, y := w.send(w.alice, w.town, "x"), w.send(w.alice, w.town, "y")
	start := w.changes(w.bob, w.town, "").Next
	w.must(204, w.bob, "PUT", x.ID, "/reactions/eyes", nil)
	mid := w.changes(w.bob, w.town, "").Next
	w.Exec(`UPDATE message_changes SET at=now()-interval '90 days 1 minute'`)
	w.must(204, w.bob, "PUT", y.ID, "/reactions/eyes", nil)
	w.Exec(`UPDATE message_changes SET at=now()-interval '89 days' WHERE position>$1`, mid)
	for range 2 {
		if err := w.s.forgetChanges(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	w.Must(410, w.bob, "GET", fmt.Sprintf("/channels/%s/changes?after=%d", w.town, start), nil, nil)
	if p := w.changes(w.bob, w.town, fmt.Sprintf("?after=%d", mid)); len(p.Changes) != 1 || p.Changes[0].ID != y.ID {
		t.Fatalf("what is young enough: %+v", p)
	}
	// All of it old: the list is empty, and the newest position still works.
	w.Exec(`UPDATE message_changes SET at=now()-interval '91 days'`)
	now := w.changes(w.bob, w.town, "").Next
	if err := w.s.forgetChanges(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := w.count(`SELECT count(*) FROM message_changes`); n != 0 {
		t.Fatalf("%d rows are left", n)
	}
	if p := w.changes(w.bob, w.town, fmt.Sprintf("?after=%d", now)); p.Next != now || len(p.Changes) != 0 {
		t.Fatalf("after everything was forgotten: %+v", p)
	}
}

// Many people write in two channels, move things between them and change each other's threads while two readers go by
// their positions alone. In the end each reader's copy must be what the channel shows.
func TestFollowersEndWithWhatTheChannelShows(t *testing.T) {
	w := newWorld(t)
	w.Exec(`UPDATE channel_members SET role='admin'`)
	w.Exec(`INSERT INTO channel_members(channel_id,user_id,role) VALUES($1,$2,'admin') ON CONFLICT DO NOTHING`, w.secret, w.carol.ID)
	people, chans := []*core.User{w.alice, w.bob, w.carol}, []core.ID{w.town, w.secret}
	followers := []*follower{w.follow(w.carol, w.town), w.follow(w.bob, w.secret)}

	var mu sync.Mutex
	var known []core.Message
	pick := func(r *rand.Rand) core.Message {
		mu.Lock()
		defer mu.Unlock()
		return known[r.IntN(len(known))]
	}
	post := func(u *core.User, ch core.ID, in m) {
		var out core.Message
		if w.Do(u, "POST", "/channels/"+ch.String()+"/messages", in, &out) == 200 {
			mu.Lock()
			known = append(known, out)
			mu.Unlock()
		}
	}
	for i := range 4 {
		post(w.alice, chans[i%2], m{"body": fmt.Sprint("seed ", i)})
	}
	var writers sync.WaitGroup
	failed := make(chan string, 1000)
	for n := range 8 {
		writers.Go(func() {
			r := rand.New(rand.NewPCG(7, uint64(n)))
			for i := range 45 {
				u, x := people[r.IntN(3)], pick(r)
				id := "/messages/" + x.ID.String()
				author := people[slices.IndexFunc(people, func(p *core.User) bool { return p.ID == x.UserID })]
				st := 200
				switch k := r.IntN(100); {
				case k < 25:
					post(u, chans[r.IntN(2)], m{"body": fmt.Sprintf("%d.%d", n, i)})
				case k < 45: // a reply; the conversation may have moved or be a reply itself, then it is refused
					post(u, x.ChannelID, m{"body": fmt.Sprintf("re %d.%d", n, i), "rootId": x.ID, "broadcast": r.IntN(4) == 0})
				case k < 60:
					st = w.Do(author, "PATCH", id, m{"body": fmt.Sprintf("edit %d.%d", n, i)}, nil)
				case k < 72:
					st = w.Do(u, "PUT", id+"/reactions/"+[]string{"eyes", "ok", "tada"}[r.IntN(3)], nil, nil)
				case k < 78:
					st = w.Do(u, "DELETE", id+"/reactions/eyes", nil, nil)
				case k < 84:
					st = w.Do(u, "PUT", id+"/mark", m{"kind": []string{"decision", "answer"}[r.IntN(2)]}, nil)
				case k < 88:
					st = w.Do(u, "DELETE", id, nil, nil)
				default:
					in := m{"messageIds": []core.ID{x.ID}, "channelId": chans[r.IntN(2)], "note": r.IntN(5) == 0}
					if r.IntN(3) == 0 {
						in["rootId"] = pick(r).ID
					}
					st = w.Do(u, "POST", "/messages/move", in, nil)
				}
				if st >= 500 {
					failed <- fmt.Sprintf("%s: %d", id, st)
				}
			}
		})
	}
	done := make(chan struct{})
	var readers sync.WaitGroup
	for i, f := range followers {
		readers.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
					f.read(3 + 40*i)
				}
			}
		})
	}
	writers.Wait()
	close(done)
	readers.Wait()
	close(failed)
	for s := range failed {
		t.Error(s)
	}

	if n := w.count(`SELECT count(*) FROM messages q WHERE q.reply_count<>(SELECT count(*) FROM messages r WHERE r.root_id=q.id AND r.deleted_at IS NULL AND r.kind<>'system')`); n != 0 {
		t.Errorf("%d questions have a wrong number of replies", n)
	}
	if n := w.count(`SELECT count(*) FROM messages a LEFT JOIN messages q ON q.id=a.root_id WHERE a.props->'mark'->>'kind'='answer' AND q.deleted_at IS NULL AND q.props->>'answered' IS DISTINCT FROM a.id::text`); n != 0 {
		t.Errorf("%d answers are not named by their question", n)
	}
	if n := w.count(`SELECT count(*) FROM messages r JOIN messages q ON q.id=r.root_id WHERE q.channel_id<>r.channel_id OR q.root_id IS NOT NULL`); n != 0 {
		t.Errorf("%d replies hang from a message of another channel, or from a reply", n)
	}
	for _, f := range followers {
		f.read(100)
		// A new reply does not send its question again: whoever has the replies can count them.
		for _, x := range f.copy {
			x.ReplyCount, x.LastReplyAt, x.Repliers = 0, nil, nil
		}
		for _, x := range f.copy {
			if q := f.copy[x.RootID]; q != nil && x.DeletedAt == nil && x.Kind != "system" {
				q.ReplyCount++
			}
		}
		shows := func(x core.Message) string {
			x.LastReplyAt, x.Repliers = nil, nil
			b, _ := json.Marshal(x)
			return string(b)
		}
		var page messagePage
		n, before := 0, int64(1)<<60
		for {
			w.Must(200, f.u, "GET", fmt.Sprintf("/channels/%s/messages?limit=100&before=%d", f.ch, before), nil, &page)
			for _, x := range page.Messages {
				n++
				if mine := f.copy[x.ID]; mine == nil || shows(*mine) != shows(x) {
					has := "nothing"
					if mine != nil {
						has = shows(*mine)
					}
					t.Fatalf("the channel shows\n%s\nthe reader has\n%s", shows(x), has)
				}
			}
			if !page.HasOlder {
				break
			}
			before = page.Messages[0].Seq
		}
		visible, replies := 0, 0
		for _, x := range f.copy {
			var p struct{ Broadcast bool }
			json.Unmarshal(x.Props, &p)
			if (x.RootID.IsZero() || p.Broadcast) && (x.DeletedAt == nil || x.ReplyCount > 0) {
				visible++
			}
			if !x.RootID.IsZero() && x.DeletedAt == nil {
				replies++
				var one core.Message
				w.Must(200, f.u, "GET", "/messages/"+x.ID.String(), nil, &one)
				if shows(one) != shows(*x) {
					t.Fatalf("a reply is\n%s\nthe reader has\n%s", shows(one), shows(*x))
				}
			}
		}
		if n != visible || n == 0 {
			t.Fatalf("the channel shows %d messages, the reader has %d", n, visible)
		}
		if have := w.count(`SELECT count(*) FROM messages WHERE channel_id=$1 AND root_id IS NOT NULL AND deleted_at IS NULL`, f.ch); have != replies {
			t.Fatalf("there are %d replies, the reader has %d", have, replies)
		}
		t.Logf("%d messages, %d replies, %d requests", n, replies, f.pages)
	}
	if w.count(`SELECT count(*) FROM message_moves`) < 10 || w.count(`SELECT count(*) FROM messages WHERE deleted_at IS NOT NULL`) < 3 {
		t.Fatal("too little happened for this to prove anything")
	}
}

// ───────── changed after I had read it

type editsPage struct {
	Items []struct {
		Message  core.Message
		Root     *core.Message
		Position int64
		At       time.Time
	}
	Users    []core.WireUser
	Position int64
}

func (w *msgWorld) editsOf(u *core.User, ch core.ID) (out editsPage) {
	w.T.Helper()
	w.Must(200, u, "GET", "/channels/"+ch.String()+"/edits", nil, &out)
	var c myChannel
	w.Must(200, u, "GET", "/channels/"+ch.String(), nil, &c)
	if c.Edited != len(out.Items) {
		w.T.Fatalf("%s: the channel counts %d, the list has %d", u.Username, c.Edited, len(out.Items))
	}
	return
}
func (w *msgWorld) wantEdits(u *core.User, ch core.ID, want ...string) editsPage {
	w.T.Helper()
	p := w.editsOf(u, ch)
	got := []string{}
	for _, i := range p.Items {
		got = append(got, i.Message.Body)
	}
	if !slices.Equal(got, want) {
		w.T.Fatalf("%s: edits %q, want %q", u.Username, got, want)
	}
	return p
}
func (w *msgWorld) readTo(u *core.User, x core.Message) {
	w.T.Helper()
	w.Must(204, u, "POST", "/channels/"+x.ChannelID.String()+"/read", m{"seq": x.Seq}, nil)
}
func (w *msgWorld) age(minutes int) {
	w.T.Helper()
	w.Exec(`UPDATE messages SET created_at=created_at-make_interval(mins=>$1)`, minutes)
}

func TestEditsAfterIHadReadThem(t *testing.T) {
	w := newWorld(t)
	one, two := w.send(w.alice, w.town, "one"), w.send(w.alice, w.town, "two")
	w.readTo(w.bob, one)
	edit := func(u *core.User, x core.Message, body string) {
		t.Helper()
		w.must(200, u, "PATCH", x.ID, "", m{"body": body})
	}

	edit(w.alice, one, "one.") // a typo corrected at once is not news
	w.wantEdits(w.bob, w.town)
	w.age(3)
	edit(w.alice, one, "one, really")
	edit(w.alice, two, "two, really")
	// Bob had read the first. Carol had read neither, and her author has nothing to be told.
	p := w.wantEdits(w.bob, w.town, "one, really")
	if p.Items[0].Position == 0 || p.Items[0].At.IsZero() || p.Items[0].Root != nil || len(p.Users) == 0 || p.Position < p.Items[0].Position {
		t.Fatalf("%+v", p)
	}
	w.wantEdits(w.carol, w.town)
	w.wantEdits(w.alice, w.town)
	// Reading on does not hide it, and what was already changed when it was read is not a change.
	w.readTo(w.bob, two)
	w.readTo(w.carol, two)
	w.wantEdits(w.bob, w.town, "one, really")
	w.wantEdits(w.carol, w.town)

	// Newest change first; one entry for a message however often it changes.
	edit(w.alice, two, "two, again")
	edit(w.alice, one, "one, again")
	edit(w.alice, two, "two, at last")
	p = w.wantEdits(w.bob, w.town, "two, at last", "one, again")
	w.wantEdits(w.carol, w.town, "two, at last", "one, again")

	// Seen, up to the position of the list: a later change is listed again.
	seen := "/channels/" + w.town.String() + "/edits/seen"
	edit(w.alice, one, "one, while you looked")
	events := func() int {
		return w.count(`SELECT count(*) FROM events WHERE target=$1 AND type='channel.read' AND data ? 'edited'`, w.bob.ID)
	}
	before := events()
	w.Must(204, w.bob, "POST", seen, m{"position": p.Position}, nil)
	w.wantEdits(w.bob, w.town, "one, while you looked")
	w.Must(204, w.bob, "POST", seen, m{"position": p.Position}, nil) // twice is once
	w.Must(204, w.bob, "POST", seen, m{"position": 1}, nil)          // never back
	w.wantEdits(w.bob, w.town, "one, while you looked")
	if n := events() - before; n != 1 {
		t.Fatalf("my other windows were told %d times", n)
	}
	w.Must(204, w.bob, "POST", seen, m{"position": int64(1) << 60}, nil) // nor past what there is
	w.wantEdits(w.bob, w.town)
	edit(w.alice, one, "one, after all")
	w.wantEdits(w.bob, w.town, "one, after all")
	w.wantEdits(w.carol, w.town, "one, after all", "two, at last")
	w.Must(422, w.bob, "POST", seen, m{}, nil)
	w.Must(422, w.bob, "POST", seen, m{"position": -1}, nil)

	// Deleted, or marked unread again: nothing I have read has changed.
	w.must(204, w.alice, "DELETE", one.ID, "", nil)
	w.wantEdits(w.carol, w.town, "two, at last")
	w.readTo(w.carol, one)
	w.wantEdits(w.carol, w.town)
}

func TestEditsOfReplies(t *testing.T) {
	w := newWorld(t)
	q := w.send(w.bob, w.town, "question")
	r := w.send(w.alice, w.town, "reply", m{"rootId": q.ID})
	end := w.send(w.alice, w.town, "later")
	w.age(5)
	w.readTo(w.bob, end)   // follows the thread, as its author, and has not opened it
	w.readTo(w.carol, end) // does not follow it
	w.must(200, w.alice, "PATCH", r.ID, "", m{"body": "reply, edited"})
	w.wantEdits(w.bob, w.town)
	if p := w.wantEdits(w.carol, w.town, "reply, edited"); p.Items[0].Root == nil || p.Items[0].Root.ID != q.ID {
		t.Fatalf("the question is missing: %+v", p.Items[0])
	}
	w.must(204, w.bob, "POST", q.ID, "/thread/read", m{"seq": r.Seq})
	w.wantEdits(w.bob, w.town) // he read the new text
	w.must(200, w.alice, "PATCH", r.ID, "", m{"body": "reply, edited twice"})
	w.wantEdits(w.bob, w.town, "reply, edited twice")
}

func TestCatchUpListsChannelsWithOnlyEdits(t *testing.T) {
	w := newWorld(t)
	old := w.send(w.alice, w.town, "old")
	w.readTo(w.bob, old)
	w.age(5)
	w.must(200, w.alice, "PATCH", old.ID, "", m{"body": "new text"})
	catchUp := func() string {
		t.Helper()
		var out struct {
			Channels []struct {
				ChannelID      core.ID
				Unread, Edited int
				Latest         *core.Message
			}
		}
		w.Must(200, w.bob, "GET", "/catch-up", nil, &out)
		var s []string
		for _, c := range out.Channels {
			name := map[core.ID]string{w.town: "town", w.secret: "secret", w.announced: "announced"}[c.ChannelID]
			s = append(s, fmt.Sprintf("%s %d %d %v", name, c.Unread, c.Edited, c.Latest != nil))
		}
		return strings.Join(s, ", ")
	}
	if got := catchUp(); got != "town 0 1 false" {
		t.Fatal(got)
	}
	// Somebody joining is not something to read.
	w.Exec(`INSERT INTO messages(id,seq,channel_id,user_id,kind,body) VALUES($1,nextval('message_seq'),$2,$3,'system','@alice joined')`, core.NewID(), w.announced, w.alice.ID)
	w.Exec(`UPDATE channels SET last_seq=(SELECT max(seq) FROM messages) WHERE id=$1`, w.announced)
	w.send(w.alice, w.secret, "hello")
	if got := catchUp(); got != "secret 1 0 true, town 0 1 false" {
		t.Fatal(got)
	}
	w.send(w.alice, w.town, "more")
	if got := catchUp(); got != "town 1 1 true, secret 1 0 true" {
		t.Fatal(got)
	}
	// A mention is on the list by itself; the channel is there for its edits alone.
	w.send(w.alice, w.town, "@bob look")
	if got := catchUp(); got != "secret 1 0 true, town 0 1 false" {
		t.Fatal(got)
	}
	w.Must(204, w.bob, "PATCH", "/channels/"+w.town.String()+"/me", m{"muted": true}, nil)
	if got := catchUp(); got != "secret 1 0 true" {
		t.Fatal(got)
	}
}

func TestEditsStopCountingAtTwenty(t *testing.T) {
	w := newWorld(t)
	var last core.Message
	for i := range 23 {
		last = w.send(w.alice, w.town, fmt.Sprint(i))
	}
	w.readTo(w.bob, last)
	w.age(5)
	w.Exec(`UPDATE messages SET body=body||'!'`)
	if p := w.editsOf(w.bob, w.town); len(p.Items) != 20 {
		t.Fatalf("%d", len(p.Items))
	}
	// Somebody who joins now starts with nothing.
	dave := w.User("dave")
	w.addTeam(w.team, dave)
	w.Must(200, dave, "POST", "/channels/"+w.town.String()+"/join", nil, nil)
	w.wantEdits(dave, w.town)
}

// ───────── replies and answers in a channel page

func TestPageSaysWhatIsNewInItsThreads(t *testing.T) {
	w := newWorld(t)
	page := func(u *core.User) (p channelPage) {
		t.Helper()
		w.Must(200, u, "GET", "/channels/"+w.town.String()+"/messages", nil, &p)
		return
	}
	q := w.send(w.bob, w.town, "question")
	quiet := w.send(w.alice, w.town, "no replies")
	r1 := w.send(w.alice, w.town, "one", m{"rootId": q.ID})
	w.send(w.bob, w.town, "my own", m{"rootId": q.ID}) // answering reads the thread
	r2 := w.send(w.alice, w.town, "two", m{"rootId": q.ID})
	gone := w.send(w.alice, w.town, "gone", m{"rootId": q.ID})
	r3 := w.send(w.carol, w.town, "three", m{"rootId": q.ID})
	w.must(204, w.alice, "DELETE", gone.ID, "", nil)

	if p := page(w.bob); len(p.NewReplies) != 1 || p.NewReplies[q.ID] != (newReplies{2, r2.ID}) {
		t.Fatalf("bob: %+v", p.NewReplies)
	}
	w.must(204, w.bob, "POST", q.ID, "/thread/read", m{"seq": r2.Seq})
	if p := page(w.bob); p.NewReplies[q.ID] != (newReplies{1, r3.ID}) {
		t.Fatalf("bob, further on: %+v", p.NewReplies)
	}
	w.must(204, w.bob, "POST", q.ID, "/thread/read", m{"seq": r3.Seq})
	if p := page(w.bob); p.NewReplies == nil || len(p.NewReplies) != 0 {
		t.Fatalf("bob, at the end: %+v", p.NewReplies)
	}
	// A thread nobody asked me to follow counts from my place in the channel, or in the thread if I opened it.
	dave := w.User("dave")
	w.addTeam(w.team, dave)
	w.Exec(`INSERT INTO channel_members(channel_id,user_id) VALUES($1,$2)`, w.town, dave.ID)
	if p := page(dave); p.NewReplies[q.ID] != (newReplies{4, r1.ID}) {
		t.Fatalf("dave: %+v", p.NewReplies)
	}
	w.readTo(dave, r1)
	if p := page(dave); p.NewReplies[q.ID].Count != 3 {
		t.Fatalf("dave, further on in the channel: %+v", p.NewReplies)
	}
	w.must(204, dave, "POST", q.ID, "/thread/read", m{"seq": r2.Seq})
	if p := page(dave); p.NewReplies[q.ID] != (newReplies{1, r3.ID}) {
		t.Fatalf("dave, after opening the thread: %+v", p.NewReplies)
	}
	// Somebody who only looks has no place and is told nothing.
	w.Exec(`DELETE FROM channel_members WHERE channel_id=$1 AND user_id=$2`, w.town, dave.ID)
	if p := page(dave); len(p.Messages) != 2 || len(p.NewReplies) != 0 {
		t.Fatalf("dave, looking in: %+v", p)
	}
	w.Exec(`INSERT INTO messages(id,seq,channel_id,user_id,root_id,body) SELECT gen_random_uuid(),nextval('message_seq'),$1,$2,$3,'x' FROM generate_series(1,130)`, w.town, w.alice.ID, quiet.ID)
	w.Exec(`UPDATE messages SET reply_count=130 WHERE id=$1`, quiet.ID)
	if p := page(w.bob); p.NewReplies[quiet.ID].Count != 100 {
		t.Fatalf("a long thread: %+v", p.NewReplies)
	}
}

func TestPageNamesAnswersThatAreNotInIt(t *testing.T) {
	w := newWorld(t)
	q := w.send(w.bob, w.town, "Which version?")
	a := w.send(w.alice, w.town, "> quoted\n\n**Version 18.5**, see [the notes](https://example.test/n)\nsecond line", m{"rootId": q.ID})
	page := func() (p channelPage) {
		t.Helper()
		w.Must(200, w.carol, "GET", "/channels/"+w.town.String()+"/messages", nil, &p)
		return
	}
	if p := page(); p.Answers == nil || len(p.Answers) != 0 {
		t.Fatalf("not marked: %+v", p.Answers)
	}
	w.must(200, w.bob, "PUT", a.ID, "/mark", m{"kind": "answer"})
	p := page()
	if p.Answers[q.ID] != (answerLine{a.ID, w.alice.ID, "quoted"}) || !slices.ContainsFunc(p.Users, func(u core.WireUser) bool { return u.ID == w.alice.ID }) {
		t.Fatalf("%+v", p.Answers)
	}
	w.must(200, w.alice, "PATCH", a.ID, "", m{"body": "**Version 18.5**, see [the notes](https://example.test/n)\nsecond line"})
	if p = page(); p.Answers[q.ID].Text != "Version 18.5, see the notes" {
		t.Fatalf("%+v", p.Answers)
	}
	// Shown in the channel too: it is in the page, so it is not repeated.
	b := w.send(w.alice, w.town, "18.6", m{"rootId": q.ID, "broadcast": true})
	w.must(200, w.bob, "PUT", b.ID, "/mark", m{"kind": "answer"})
	if p = page(); len(p.Answers) != 0 {
		t.Fatalf("%+v", p.Answers)
	}
	w.must(200, w.bob, "PUT", a.ID, "/mark", m{"kind": "answer"})
	w.must(204, w.alice, "DELETE", a.ID, "", nil)
	if p = page(); len(p.Answers) != 0 {
		t.Fatalf("a deleted answer: %+v", p.Answers)
	}
}

func TestFirstLine(t *testing.T) {
	for in, want := range map[string]string{
		"":                                 "",
		"plain":                            "plain",
		"\n\n## A *small* heading\nx":      "A small heading",
		"- [x] done `kubectl get po`":      "done kubectl get po",
		"1. use snake_case_name, not that": "use snake_case_name, not that",
		"```sh\nkubectl get **po**\n```":   "kubectl get **po**",
		"---\n| a | b |":                   "| a | b |",
		"![a picture](https://x.test/p.png \"t\") and <https://x.test/a>": "a picture and https://x.test/a",
		"2 * 3 * 4 = 24":         "2 * 3 * 4 = 24",
		"_yes_, **no**.":         "yes, no.",
		strings.Repeat("a", 300): strings.Repeat("a", 199) + "…",
	} {
		if got := firstLine(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// The same rules written down plainly: every message remembers whether its text changed after I had read it. Random
// steps must give the same list as the positions kept with my membership.
func TestEditsAgreeWithAPlainModel(t *testing.T) {
	w := newWorld(t)
	type place struct {
		following bool
		seq       int64
	}
	for round := range 6 {
		r := rand.New(rand.NewPCG(11, uint64(round)))
		bob := w.User(fmt.Sprint("reader-", round)) // another person each time: the API limits how much one may do in a minute
		w.addTeam(w.team, bob)
		ch := w.Channel(w.team, "public", fmt.Sprint("model-", round), w.alice, bob)
		var all, roots []core.Message
		for i := range 4 {
			roots = append(roots, w.send(w.alice, ch, fmt.Sprint("root ", i)))
			all = append(all, roots[i])
		}
		for i := range 8 {
			all = append(all, w.send(w.alice, ch, fmt.Sprint("reply ", i), m{"rootId": roots[r.IntN(4)].ID}))
		}
		w.age(5)
		var channel int64
		threads := map[core.ID]*place{}
		unseen := map[core.ID]int64{} // message id → position of its newest change
		at := func(x core.Message) int64 {
			if p := threads[x.RootID]; p != nil && p.following {
				return p.seq
			} else if p != nil {
				return max(p.seq, channel)
			}
			return channel
		}
		moved := func(change func()) { // what was unread until now is read as it is
			for _, x := range all {
				if x.Seq > at(x) {
					delete(unseen, x.ID)
				}
			}
			change()
		}
		log := []string{}
		for step := range 120 {
			x := all[r.IntN(len(all))]
			root := x.RootID
			if root.IsZero() {
				root = x.ID
			}
			last := roots[0].Seq
			for _, y := range all {
				if y.RootID == root {
					last = max(last, y.Seq)
				}
			}
			what := ""
			switch k := r.IntN(100); {
			case k < 40:
				what = "edit"
				w.Exec(`UPDATE messages SET body=$2 WHERE id=$1`, x.ID, fmt.Sprintf("%s, step %d", x.Body, step)) // the API allows 60 a minute
				delete(unseen, x.ID)
				if at(x) >= x.Seq {
					unseen[x.ID] = w.changes(bob, ch, "").Next
				}
			case k < 65:
				what = "read"
				moved(func() { channel = x.Seq })
				w.readTo(bob, x)
			case k < 80:
				what = "thread read"
				moved(func() {
					if p := threads[root]; p == nil {
						threads[root] = &place{false, x.Seq}
					} else {
						p.seq = max(p.seq, x.Seq)
					}
				})
				w.must(204, bob, "POST", root, "/thread/read", m{"seq": x.Seq})
			case k < 90:
				what = "follow"
				on := r.IntN(2) == 0
				if threads[root] == nil && last == roots[0].Seq {
					continue // no replies: its place is its own seq, which this model does not know
				}
				moved(func() {
					if p := threads[root]; p == nil {
						threads[root] = &place{on, last}
					} else {
						p.following = on
					}
				})
				w.must(204, bob, "PUT", root, "/follow", m{"following": on})
			default:
				what = "seen"
				p := w.editsOf(bob, ch).Position
				if r.IntN(2) == 0 {
					p -= int64(r.IntN(6))
				}
				for id, at := range unseen {
					if at <= p {
						delete(unseen, id)
					}
				}
				w.Must(204, bob, "POST", "/channels/"+ch.String()+"/edits/seen", m{"position": max(p, 0)}, nil)
			}
			log = append(log, fmt.Sprintf("%s %s", what, x.Body))
			var want, got []string
			for _, y := range all {
				if unseen[y.ID] > 0 && y.Seq <= at(y) {
					want = append(want, y.ID.String())
				}
			}
			for _, i := range w.editsOf(bob, ch).Items {
				got = append(got, i.Message.ID.String())
			}
			if !slices.Equal(sorted(got), sorted(want)) {
				t.Fatalf("round %d, step %d: listed %q, want %q, after\n%s", round, step, got, want, strings.Join(log, "\n"))
			}
		}
	}
}

// During a rolling update servers that know nothing of the list write beside this one. These are their statements.
func TestAnOlderServerFillsTheListToo(t *testing.T) {
	w := newWorld(t)
	old := w.send(w.alice, w.town, "old")
	w.readTo(w.bob, old)
	w.age(5)
	f := w.follow(w.bob, w.town)
	older := func(run func(exec func(sql string, args ...any))) {
		t.Helper()
		ctx := context.Background()
		tx, err := w.App.DB.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		exec := func(sql string, args ...any) {
			t.Helper()
			if _, err := tx.Exec(ctx, sql, args...); err != nil {
				t.Fatal(err)
			}
		}
		exec(`SELECT pg_advisory_xact_lock(727275)`)
		run(exec)
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	id, reply := core.NewID(), core.NewID()
	older(func(exec func(string, ...any)) {
		exec(`INSERT INTO messages(id,seq,channel_id,user_id,root_id,kind,body,props,created_at) VALUES($1,nextval('message_seq'),$2,$3,NULL,'user','posted','{}',now())`, id, w.town, w.alice.ID)
		exec(`UPDATE channels SET last_seq=(SELECT seq FROM messages WHERE id=$2) WHERE id=$1`, w.town, id)
		exec(`UPDATE channel_members SET last_read_seq=(SELECT seq FROM messages WHERE id=$3),mention_count=0,hidden=false WHERE channel_id=$1 AND user_id=$2`, w.town, w.alice.ID, id)
	})
	older(func(exec func(string, ...any)) {
		exec(`INSERT INTO messages(id,seq,channel_id,user_id,root_id,body) VALUES($1,nextval('message_seq'),$2,$3,$4,'replied')`, reply, w.town, w.carol.ID, id)
		exec(`UPDATE messages SET reply_count=reply_count+1,last_reply_at=now(),last_reply_seq=(SELECT seq FROM messages WHERE id=$2) WHERE id=$1`, id, reply)
		exec(`INSERT INTO threads_followed(root_id,user_id,last_read_seq) SELECT $1,$2,seq FROM messages WHERE id=$3 ON CONFLICT DO NOTHING`, id, w.carol.ID, reply)
	})
	f.want("posted: new", "replied: new")
	older(func(exec func(string, ...any)) {
		exec(`UPDATE messages SET body='old, edited',props=(props - ARRAY['jiraKeys','mentionsSuppressed','previews']) || '{}',edited_at=now() WHERE id=$1`, old.ID)
	})
	older(func(exec func(string, ...any)) {
		exec(`INSERT INTO reactions(message_id,user_id,emoji) VALUES($1,$2,'ok') ON CONFLICT DO NOTHING`, id, w.carol.ID)
	})
	f.want("old, edited: edited", "posted: reactions")
	// Bob reads on through the older server: the edit he has not seen stays on his list.
	older(func(exec func(string, ...any)) {
		exec(`UPDATE channel_members m SET last_read_seq=GREATEST(LEAST($3, c.last_seq), 0) FROM channels c WHERE c.id=m.channel_id AND m.channel_id=$1 AND m.user_id=$2`, w.town, w.bob.ID, int64(1)<<40)
	})
	w.wantEdits(w.bob, w.town, "old, edited")
	w.wantEdits(w.carol, w.town)
	older(func(exec func(string, ...any)) {
		exec(`UPDATE messages SET deleted_at=now(),deleted_by=$2,body='',props='{}',pinned_at=NULL,pinned_by=NULL WHERE id=$1`, old.ID, w.alice.ID)
	})
	older(func(exec func(string, ...any)) {
		exec(`UPDATE messages SET channel_id=$2,props=props||'{"moved":{}}' WHERE id=ANY($1)`, []core.ID{id, reply}, w.secret)
	})
	if got := f.read(100); len(got) != 3 || got[0] != ": deleted" || !strings.HasSuffix(got[1], ": left") || !strings.HasSuffix(got[2], ": left") {
		t.Fatalf("%q", got)
	}
	w.wantEdits(w.bob, w.town)
	// Its retention erases rows without the lock held first.
	if _, err := w.App.DB.Exec(context.Background(), `DELETE FROM messages WHERE id=$1`, reply); err != nil {
		t.Fatal(err)
	}
	s := w.changes(w.bob, w.secret, "?after=0&limit=200")
	if l := s.Changes[len(s.Changes)-1]; l.ID != reply || !slices.Equal(l.What, []string{"left"}) || l.RootID != id {
		t.Fatalf("%+v", l)
	}
	// A member it adds starts with nothing changed.
	dave := w.User("dave")
	w.addTeam(w.team, dave)
	w.Exec(`INSERT INTO channel_members(channel_id,user_id,role,source,last_read_seq) SELECT id,$2,'member','manual',last_seq FROM channels WHERE id=$1`, w.town, dave.ID)
	w.wantEdits(dave, w.town)
}

// Every statement that runs under the publication lock or when the app opens has an index to go by.
func TestCatchingUpGoesByIndexes(t *testing.T) {
	w := newWorld(t)
	x := w.send(w.alice, w.town, "x")
	w.readTo(w.bob, x)
	ctx := context.Background()
	for name, q := range map[string]struct {
		sql  string
		args []any
		by   []string
	}{
		"newest position": {positionSQL, nil, []string{"messages_seq_key", "message_changes_position"}},
		"window":          {windowSQL, []any{w.town, 0, 100, 50}, []string{"messages_channel_all", "message_changes_channel"}},
		"edited":          {`SELECT ` + editedSQL + ` FROM channel_members cm WHERE cm.user_id=$1`, []any{w.bob.ID}, []string{"message_edits_channel", "channel_members_user"}},
		"new replies":     {newRepliesSQL, []any{[]core.ID{x.ID}, w.town, w.bob.ID}, []string{"messages_thread", "channel_members_pkey"}},
	} {
		var plan strings.Builder
		if err := w.App.Tx(ctx, func(tx *core.Tx) error {
			// With this little data a plan that reads and sorts everything looks cheap; it must also be possible without.
			if _, err := tx.Exec(ctx, `SET LOCAL enable_seqscan=off; SET LOCAL enable_sort=off; SET LOCAL enable_incremental_sort=off`); err != nil {
				return err
			}
			rows, err := tx.Query(ctx, `EXPLAIN `+q.sql, q.args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var l string
				if err := rows.Scan(&l); err != nil {
					return err
				}
				plan.WriteString(l + "\n")
			}
			return rows.Err()
		}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, i := range q.by {
			if !strings.Contains(plan.String(), i) {
				t.Errorf("%s does not use %s:\n%s", name, i, plan.String())
			}
		}
	}
}
