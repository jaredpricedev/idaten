package collab_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"idaten/internal/collab"
	"idaten/internal/core"
	"idaten/internal/core/coretest"
	"idaten/internal/ws"

	"github.com/coder/websocket"
)

// messages stands in for the chat package: it records what collab asks of it.
type messages struct {
	mu    sync.Mutex
	posts []core.PostInput
	props map[core.ID]map[string]any
	app   *core.App
}

func (m *messages) Post(ctx context.Context, u *core.User, in core.PostInput) (*core.Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.posts = append(m.posts, in)
	id := core.NewID()
	return &core.Message{ID: id}, nil
}
func (m *messages) UpdateProps(_ context.Context, id core.ID, p map[string]any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.props[id] = p
	return nil
}
func (m *messages) Get(context.Context, *core.User, core.ID) (*core.Message, error) {
	return nil, core.NotFound("That message")
}

type fx struct {
	*coretest.Env
	msg                  *messages
	hub                  *ws.Hub
	ann, bob, eve        *core.User
	team, private, other core.ID
}

func setup(t *testing.T) *fx {
	f := &fx{msg: &messages{props: map[core.ID]map[string]any{}}}
	f.Env = coretest.New(t, func(app *core.App) {
		app.Messages = f.msg
		app.Cfg.PublicURL.Host = "idaten.test"
		f.hub = ws.Register(app)
		collab.Register(app)
	})
	f.ann, f.bob, f.eve = f.User("ann"), f.User("bob"), f.User("eve")
	f.team = f.Team("ops", f.ann, f.bob, f.eve)
	f.private = f.Channel(f.team, "private", "secret", f.ann, f.bob)
	return f
}

type page struct {
	ID          string  `json:"id"`
	ParentID    *string `json:"parentId"`
	Title       string  `json:"title"`
	CanEdit     bool    `json:"canEdit"`
	InitialText *string `json:"initialText"`
}
type state struct {
	Updates []string `json:"updates"`
	LastID  int64    `json:"lastId"`
}

func (f *fx) page(u *core.User, ch core.ID, body map[string]any) page {
	var p page
	f.Must(200, u, "POST", "/channels/"+ch.String()+"/pages", body, &p)
	return p
}
func (f *fx) update(u *core.User, p string, data string) int64 {
	var out struct {
		ID int64 `json:"id"`
	}
	f.Must(200, u, "POST", "/pages/"+p+"/updates", map[string]any{"update": base64.StdEncoding.EncodeToString([]byte(data)), "text": data}, &out)
	return out.ID
}
func (f *fx) state(p string, after int64) (s state, text []string) {
	f.Must(200, f.ann, "GET", "/pages/"+p+"/state?after="+strconv.FormatInt(after, 10), nil, &s)
	for _, u := range s.Updates {
		b, err := base64.StdEncoding.DecodeString(u)
		if err != nil {
			f.T.Fatal(err)
		}
		text = append(text, string(b))
	}
	return s, text
}

func TestPageAccess(t *testing.T) {
	f := setup(t)
	p := f.page(f.ann, f.private, map[string]any{"template": "runbook"})
	if p.InitialText == nil || !strings.Contains(*p.InitialText, "## Steps") || p.Title != "Runbook" {
		t.Fatalf("template not returned: %+v", p)
	}
	f.update(f.bob, p.ID, "hello")
	// eve is in the team but not in the private channel: every route must hide the page.
	for _, r := range []struct{ method, path string }{
		{"GET", "/pages/" + p.ID}, {"PATCH", "/pages/" + p.ID}, {"DELETE", "/pages/" + p.ID}, {"GET", "/pages/" + p.ID + "/state"},
		{"POST", "/pages/" + p.ID + "/updates"}, {"POST", "/pages/" + p.ID + "/compact"}, {"GET", "/pages/" + p.ID + "/versions"},
		{"POST", "/pages/" + p.ID + "/versions"}, {"GET", "/pages/" + p.ID + "/versions/" + core.NewID().String()},
		{"GET", "/channels/" + f.private.String() + "/pages"}, {"POST", "/channels/" + f.private.String() + "/pages"},
		{"GET", "/channels/" + f.private.String() + "/call"}, {"POST", "/channels/" + f.private.String() + "/call"},
	} {
		if got := f.Do(f.eve, r.method, r.path, map[string]any{"update": "aGk=", "state": "aGk=", "upTo": 1}, nil); got != 404 {
			t.Errorf("%s %s: got %d, want 404", r.method, r.path, got)
		}
	}
	// A public channel can be read without joining, but not written.
	open := f.Channel(f.team, "public", "open", f.ann)
	q := f.page(f.ann, open, map[string]any{"title": "Public"})
	var seen page
	f.Must(200, f.eve, "GET", "/pages/"+q.ID, nil, &seen)
	if seen.CanEdit {
		t.Error("a non-member is told they can edit")
	}
	f.Must(403, f.eve, "POST", "/pages/"+q.ID+"/updates", map[string]any{"update": "aGk=", "text": "vandal"}, nil)
	// In an announcement channel only those who can post may edit.
	f.Exec(`UPDATE channels SET posting='admins' WHERE id=$1`, f.private)
	f.Must(403, f.bob, "POST", "/pages/"+p.ID+"/updates", map[string]any{"update": "aGk="}, nil)
	f.update(f.ann, p.ID, "admin edit")
}

func TestNestingRefusesCycles(t *testing.T) {
	f := setup(t)
	a := f.page(f.ann, f.private, map[string]any{"title": "a"})
	b := f.page(f.ann, f.private, map[string]any{"title": "b", "parentId": a.ID})
	c := f.page(f.ann, f.private, map[string]any{"title": "c", "parentId": b.ID})
	f.Must(422, f.ann, "PATCH", "/pages/"+a.ID, map[string]any{"parentId": c.ID}, nil)
	f.Must(422, f.ann, "PATCH", "/pages/"+a.ID, map[string]any{"parentId": a.ID}, nil)
	elsewhere := f.page(f.ann, f.Channel(f.team, "private", "two", f.ann), map[string]any{})
	f.Must(422, f.ann, "PATCH", "/pages/"+a.ID, map[string]any{"parentId": elsewhere.ID}, nil)

	// Two people dragging two pages under each other at the same moment must not both succeed.
	for range 10 {
		x, y := f.page(f.ann, f.private, map[string]any{}), f.page(f.ann, f.private, map[string]any{})
		codes := make(chan int, 2)
		go func() { codes <- f.Do(f.ann, "PATCH", "/pages/"+x.ID, map[string]any{"parentId": y.ID}, nil) }()
		go func() { codes <- f.Do(f.bob, "PATCH", "/pages/"+y.ID, map[string]any{"parentId": x.ID}, nil) }()
		if p, q := <-codes, <-codes; p+q != 200+422 {
			t.Fatalf("got %d and %d, want one success and one refusal", p, q)
		}
	}
	// Deleting a page in the middle moves its subpages up.
	f.Must(204, f.ann, "DELETE", "/pages/"+b.ID, nil, nil)
	var got page
	f.Must(200, f.ann, "GET", "/pages/"+c.ID, nil, &got)
	if got.ParentID == nil || *got.ParentID != a.ID {
		t.Fatalf("subpage parent = %v, want %s", got.ParentID, a.ID)
	}
	f.Must(404, f.ann, "GET", "/pages/"+b.ID, nil, nil)
}

func TestCompactionKeepsConcurrentUpdates(t *testing.T) {
	f := setup(t)
	p := f.page(f.ann, f.private, map[string]any{})
	f.update(f.ann, p.ID, "one")
	upTo := f.update(f.ann, p.ID, "two")
	later := f.update(f.bob, p.ID, "three") // arrived after ann built her snapshot
	snap := base64.StdEncoding.EncodeToString([]byte("one+two"))
	f.Must(204, f.ann, "POST", "/pages/"+p.ID+"/compact", map[string]any{"state": snap, "upTo": upTo}, nil)
	s, text := f.state(p.ID, 0)
	if strings.Join(text, ",") != "one+two,three" || s.LastID != later {
		t.Fatalf("state = %v lastId %d", text, s.LastID)
	}
	if _, text := f.state(p.ID, upTo); strings.Join(text, ",") != "three" {
		t.Fatalf("after=%d returned %v", upTo, text)
	}
	// A second compaction built on rows that are gone is refused and changes nothing.
	f.Must(409, f.bob, "POST", "/pages/"+p.ID+"/compact", map[string]any{"state": snap, "upTo": upTo - 1}, nil)

	// Writers racing a compactor: every update is in the snapshot or still in the log.
	var mu sync.Mutex
	sent := map[string]bool{}
	var wg sync.WaitGroup
	for w := range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 15 {
				v := "w" + strconv.Itoa(w) + "-" + strconv.Itoa(i)
				f.update(f.bob, p.ID, v)
				mu.Lock()
				sent[v] = true
				mu.Unlock()
			}
		}()
	}
	for range 10 {
		s, text := f.state(p.ID, 0)
		merged := base64.StdEncoding.EncodeToString([]byte(strings.Join(text, "+")))
		f.Must(204, f.ann, "POST", "/pages/"+p.ID+"/compact", map[string]any{"state": merged, "upTo": s.LastID}, nil)
	}
	wg.Wait()
	_, text = f.state(p.ID, 0)
	all := map[string]bool{}
	for _, v := range strings.Split(strings.Join(text, "+"), "+") {
		all[v] = true
	}
	for v := range sent {
		if !all[v] {
			t.Errorf("update %s was lost", v)
		}
	}
}

func TestVersionsAndLargeUpdates(t *testing.T) {
	f := setup(t)
	p := f.page(f.ann, f.private, map[string]any{})
	list := func() int {
		var out struct{ Items []struct{ ID string } }
		f.Must(200, f.ann, "GET", "/pages/"+p.ID+"/versions", nil, &out)
		return len(out.Items)
	}
	f.update(f.ann, p.ID, "one")
	f.update(f.ann, p.ID, "two")
	if n := list(); n != 0 {
		t.Fatalf("%d versions within the first 10 minutes", n)
	}
	f.Exec(`UPDATE pages SET created_at=now()-interval '11 minutes'`)
	f.update(f.ann, p.ID, "three")
	f.update(f.ann, p.ID, "four")
	if n := list(); n != 1 {
		t.Fatalf("%d versions, want 1", n)
	}
	var out struct {
		Items []struct{ ID string }
	}
	f.Must(200, f.ann, "GET", "/pages/"+p.ID+"/versions", nil, &out)
	var v struct {
		Updates []string `json:"updates"`
		Text    string   `json:"text"`
	}
	f.Must(200, f.ann, "GET", "/pages/"+p.ID+"/versions/"+out.Items[0].ID, nil, &v)
	// The automatic version holds the page as it was before the write that triggered it.
	if len(v.Updates) != 2 || v.Text != "two" {
		t.Fatalf("version = %+v", v)
	}

	big := strings.Repeat("b", 40<<10)
	id := f.update(f.ann, p.ID, big)
	var hasBytes bool
	if err := f.App.DB.QueryRow(context.Background(), `SELECT data ? 'update' FROM events WHERE type='page.update' AND (data->>'id')::bigint=$1`, id).Scan(&hasBytes); err != nil || hasBytes {
		t.Fatalf("large update kept in the event log (%v, %v)", hasBytes, err)
	}
	if _, text := f.state(p.ID, id-1); len(text) != 1 || text[0] != big {
		t.Fatal("large update cannot be fetched after the previous id")
	}
	f.Must(422, f.ann, "POST", "/pages/"+p.ID+"/updates", map[string]any{"update": base64.StdEncoding.EncodeToString(make([]byte, 512<<10+1))}, nil)
}

type call struct {
	Call struct {
		ID           string `json:"id"`
		Participants []struct {
			UserID string  `json:"userId"`
			ConnID *string `json:"connId"`
		} `json:"participants"`
	} `json:"call"`
	ICE []struct {
		URLs       []string `json:"urls"`
		Username   string   `json:"username"`
		Credential string   `json:"credential"`
	} `json:"iceServers"`
}

func TestOneLiveCallAndCap(t *testing.T) {
	f := setup(t)
	f.App.Cfg.Calls.MaxParticipants = 3
	f.App.Cfg.Calls.TURN, f.App.Cfg.Calls.TURNSecret, f.App.Cfg.Calls.TURNDigest = []string{"turn:turn.test:3478"}, "a-shared-secret-of-enough-length", "sha1"
	var people []*core.User
	for i := range 6 {
		u := f.User("p" + strconv.Itoa(i))
		people = append(people, u)
	}
	team := f.Team("big", people...)
	ch := f.Channel(team, "private", "standup", people...)

	type res struct {
		code int
		call call
	}
	out := make(chan res, len(people))
	for _, u := range people {
		go func() {
			var r res
			r.code = f.Do(u, "POST", "/channels/"+ch.String()+"/call", nil, &r.call)
			out <- r
		}()
	}
	ids, joined, full := map[string]bool{}, 0, 0
	var ice call
	for range people {
		switch r := <-out; r.code {
		case 200:
			joined++
			ids[r.call.Call.ID] = true
			ice = r.call
		case 409:
			full++
		default:
			t.Fatalf("status %d", r.code)
		}
	}
	if len(ids) != 1 || joined != 3 || full != 3 {
		t.Fatalf("calls=%d joined=%d full=%d, want 1, 3, 3", len(ids), joined, full)
	}
	if len(f.msg.posts) != 1 || f.msg.posts[0].Kind != "call" {
		t.Fatalf("posted %+v", f.msg.posts)
	}
	turn := ice.ICE[0]
	expiry, _, _ := strings.Cut(turn.Username, ":")
	at, _ := strconv.ParseInt(expiry, 10, 64)
	m := hmac.New(sha1.New, []byte("a-shared-secret-of-enough-length"))
	m.Write([]byte(turn.Username))
	if turn.Credential != base64.StdEncoding.EncodeToString(m.Sum(nil)) || time.Until(time.Unix(at, 0)) <= 0 || time.Until(time.Unix(at, 0)) > 24*time.Hour {
		t.Fatalf("TURN credential not in coturn's form: %+v", turn)
	}
}

func TestSilentAndRemovedParticipantsEndTheCall(t *testing.T) {
	f := setup(t)
	var dm core.ID = core.NewID()
	f.Exec(`INSERT INTO channels(id,kind,slug) VALUES($1,'dm','x')`, dm)
	f.Exec(`INSERT INTO channel_members(channel_id,user_id) VALUES($1,$2),($1,$3)`, dm, f.ann.ID, f.bob.ID)
	var in call
	f.Must(200, f.ann, "POST", "/channels/"+dm.String()+"/call", nil, &in)
	var rung core.ID
	if err := f.App.DB.QueryRow(context.Background(), `SELECT target FROM events WHERE type='call.ringing'`).Scan(&rung); err != nil || rung != f.bob.ID {
		t.Fatalf("ringing went to %v (%v), want bob", rung, err)
	}
	f.Must(200, f.bob, "POST", "/channels/"+dm.String()+"/call", nil, &in)
	f.Exec(`UPDATE call_participants SET last_seen_at=now()-interval '1 minute' WHERE user_id=$1`, f.ann.ID)
	f.Exec(`DELETE FROM job_state`)
	ctx, cancel := context.WithCancel(context.Background())
	f.App.RunJobs(ctx)
	defer func() { cancel(); f.App.Wait() }()
	waitFor(t, "the silent participant to be dropped", func() bool {
		var n int
		f.App.DB.QueryRow(context.Background(), `SELECT count(*) FROM call_participants WHERE left_at IS NULL`).Scan(&n)
		return n == 1
	})
	f.Must(204, f.bob, "POST", "/calls/"+in.Call.ID+"/leave", nil, nil)
	f.Must(204, f.bob, "GET", "/channels/"+dm.String()+"/call", nil, nil)
	f.msg.mu.Lock()
	defer f.msg.mu.Unlock()
	if len(f.msg.props) != 1 {
		t.Fatalf("call message not updated once: %v", f.msg.props)
	}
	for _, p := range f.msg.props {
		if _, ok := p["durationSeconds"]; !ok {
			t.Fatalf("no duration in %v", p)
		}
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

type sock struct {
	conn   *websocket.Conn
	id     string
	frames chan map[string]json.RawMessage
}

func (f *fx) dial(u *core.User) *sock {
	c, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(f.Srv.URL, "http")+"/api/v1/ws", &websocket.DialOptions{HTTPHeader: http.Header{"X-Test-User": {u.ID.String()}}})
	if err != nil {
		f.T.Fatal(err)
	}
	f.T.Cleanup(func() { c.CloseNow() })
	c.SetReadLimit(1 << 20)
	s := &sock{conn: c, frames: make(chan map[string]json.RawMessage, 256)}
	read := func() map[string]json.RawMessage {
		_, b, err := c.Read(context.Background())
		if err != nil {
			return nil
		}
		var m map[string]json.RawMessage
		json.Unmarshal(b, &m)
		return m
	}
	var hello struct{ ConnID string }
	json.Unmarshal(read()["d"], &hello)
	s.id = hello.ConnID
	go func() {
		for m := read(); m != nil; m = read() {
			s.frames <- m
		}
	}()
	return s
}
func (s *sock) send(t string, d any) {
	b, _ := json.Marshal(map[string]any{"t": t, "d": d})
	s.conn.Write(context.Background(), websocket.MessageText, b)
}
func (s *sock) wait(t *testing.T, typ string) string {
	t.Helper()
	for {
		select {
		case m := <-s.frames:
			if string(m["t"]) == `"`+typ+`"` {
				return string(m["d"])
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no %s frame", typ)
		}
	}
}
func (s *sock) none(t *testing.T, typ string) {
	t.Helper()
	for {
		select {
		case m := <-s.frames:
			if string(m["t"]) == `"`+typ+`"` {
				t.Fatalf("unexpected %s: %s", typ, m["d"])
			}
		case <-time.After(400 * time.Millisecond):
			return
		}
	}
}

func TestSignallingAndCursorsAreAccessChecked(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { f.hub.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	waitFor(t, "the listener", f.hub.Ready)
	a, b, e := f.dial(f.ann), f.dial(f.bob), f.dial(f.eve)

	var in call
	f.Must(200, f.ann, "POST", "/channels/"+f.private.String()+"/call", nil, &in)
	f.Must(200, f.bob, "POST", "/channels/"+f.private.String()+"/call", nil, &in)
	id := in.Call.ID
	a.send("call.alive", map[string]any{"callId": id})
	b.send("call.alive", map[string]any{"callId": id})
	waitFor(t, "both connection ids", func() bool {
		var n int
		f.App.DB.QueryRow(context.Background(), `SELECT count(conn_id) FROM call_participants WHERE left_at IS NULL`).Scan(&n)
		return n == 2
	})

	// An offer far larger than one NOTIFY arrives whole, at the addressed socket.
	sdp := strings.Repeat("a=candidate:1 1 udp 2122260223 10.0.0.1 54321 typ host\r\n", 400)
	a.send("call.signal", map[string]any{"callId": id, "to": b.id, "data": map[string]string{"sdp": sdp}})
	var got struct {
		CallID, From, FromUser string
		Data                   struct{ SDP string }
	}
	if err := json.Unmarshal([]byte(b.wait(t, "call.signal")), &got); err != nil || got.Data.SDP != sdp || got.From != a.id || got.FromUser != f.ann.ID.String() {
		t.Fatalf("signal damaged: %v from %s", err, got.From)
	}
	// Someone outside the call can neither send into it nor be targeted by it.
	e.send("call.alive", map[string]any{"callId": id})
	e.send("call.signal", map[string]any{"callId": id, "to": b.id, "data": 1})
	a.send("call.signal", map[string]any{"callId": id, "to": e.id, "data": 1})
	b.none(t, "call.signal")
	e.none(t, "call.signal")

	p := f.page(f.ann, f.private, map[string]any{})
	a.send("page.awareness", map[string]any{"pageId": p.ID, "data": "Y3Vyc29y"})
	if d := b.wait(t, "page.awareness"); !strings.Contains(d, `"connId":"`+a.id+`"`) || !strings.Contains(d, "Y3Vyc29y") {
		t.Fatalf("awareness = %s", d)
	}
	e.send("page.awareness", map[string]any{"pageId": p.ID, "data": "ZXZl"})
	b.none(t, "page.awareness")
}
