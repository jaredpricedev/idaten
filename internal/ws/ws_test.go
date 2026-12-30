package ws_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"idaten/internal/core"
	"idaten/internal/core/coretest"
	"idaten/internal/db"
	"idaten/internal/ws"

	"github.com/coder/websocket"
)

type pod struct {
	app  *core.App
	hub  *ws.Hub
	url  string
	name string
}

type cluster struct {
	*coretest.Env
	a, b *pod
}

// auth takes the user, and optionally a session row, from test headers.
func auth(app *core.App) {
	app.Authenticate = func(r *http.Request) (*core.User, *core.Session, error) {
		id, err := core.ParseID(r.Header.Get("X-Test-User"))
		if err != nil {
			return nil, nil, core.ErrUnauthenticated
		}
		u, err := app.UserByID(r.Context(), id)
		var s *core.Session
		if sid, e := core.ParseID(r.Header.Get("X-Test-Session")); e == nil {
			s = &core.Session{ID: sid, UserID: id}
		}
		return u, s, err
	}
}

// newCluster runs two pods, each with its own pool and listener, on one database.
func newCluster(t *testing.T) *cluster {
	var hubA *ws.Hub
	env := coretest.New(t, func(app *core.App) {
		auth(app)
		app.Cfg.PodName = "pod-a"
		app.Cfg.ListenDSN += "&application_name=listener_a"
		hubA = ws.Register(app)
	})
	cfg := *env.App.Cfg
	cfg.PodName = "pod-b"
	cfg.ListenDSN = cfg.DatabaseURL + "&application_name=listener_b"
	pool, err := db.Open(context.Background(), cfg.DatabaseURL, 8)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // runs before coretest drops the database
	appB, err := core.New(&cfg, pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	auth(appB)
	hubB := ws.Register(appB)
	srvB := httptest.NewServer(appB.Mux)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{}, 2)
	for _, h := range []*ws.Hub{hubA, hubB} {
		go func() { h.Run(ctx); done <- struct{}{} }()
	}
	t.Cleanup(func() { cancel(); <-done; <-done; srvB.Close() })
	c := &cluster{Env: env, a: &pod{env.App, hubA, env.Srv.URL, "pod-a"}, b: &pod{appB, hubB, srvB.URL, "pod-b"}}
	eventually(t, "both listeners attached", func() bool { return hubA.Ready() && hubB.Ready() })
	return c
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

type frame struct {
	ID int64           `json:"id"`
	T  string          `json:"t"`
	D  json.RawMessage `json:"d"`
}

type client struct {
	t     *testing.T
	ws    *websocket.Conn
	in    chan frame
	err   chan error
	hello struct {
		LastID  int64  `json:"lastId"`
		Resumed bool   `json:"resumed"`
		ConnID  string `json:"connId"`
		Pod     string `json:"pod"`
	}
}

func dial(t *testing.T, p *pod, u *core.User, since int64, session ...core.ID) *client {
	t.Helper()
	h := http.Header{"X-Test-User": {u.ID.String()}}
	if len(session) > 0 {
		h.Set("X-Test-Session", session[0].String())
	}
	url := "ws" + strings.TrimPrefix(p.url, "http") + "/api/v1/ws?since=" + strconv.FormatInt(since, 10)
	conn, _, err := websocket.Dial(context.Background(), url, &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		t.Fatal(err)
	}
	conn.SetReadLimit(4 << 20)
	c := &client{t: t, ws: conn, in: make(chan frame, 4096), err: make(chan error, 1)}
	t.Cleanup(func() { conn.CloseNow() })
	go func() {
		for {
			_, b, err := conn.Read(context.Background())
			if err != nil {
				c.err <- err
				close(c.in)
				return
			}
			var f frame
			if err := json.Unmarshal(b, &f); err != nil {
				c.err <- err
				close(c.in)
				return
			}
			c.in <- f
		}
	}()
	f := c.next()
	if f.T != "hello" {
		t.Fatalf("first frame is %q, not hello", f.T)
	}
	if err := json.Unmarshal(f.D, &c.hello); err != nil {
		t.Fatal(err)
	}
	return c
}

func (c *client) next() frame {
	c.t.Helper()
	select {
	case f, ok := <-c.in:
		if !ok {
			c.t.Fatalf("socket closed: %v", <-c.err)
		}
		return f
	case <-time.After(10 * time.Second):
		c.t.Fatal("no frame within 10s")
		return frame{}
	}
}

// upTo collects the "test.*" frames until one named last arrives.
func (c *client) upTo(last string) (got []frame) {
	c.t.Helper()
	for {
		f := c.next()
		if strings.HasPrefix(f.T, "test.") {
			got = append(got, f)
			if f.T == last {
				return got
			}
		}
	}
}

func (c *client) send(v any) {
	c.t.Helper()
	b, _ := json.Marshal(v)
	if err := c.ws.Write(context.Background(), websocket.MessageText, b); err != nil {
		c.t.Fatal(err)
	}
}

func emit(t *testing.T, app *core.App, to core.Audience, typ string, data any) {
	t.Helper()
	if err := app.Emit(context.Background(), to, typ, data); err != nil {
		t.Fatal(err)
	}
}

func types(fs []frame) (out []string) {
	for _, f := range fs {
		out = append(out, f.T)
	}
	return out
}

func TestDeliveryAcrossPodsInOrder(t *testing.T) {
	c := newCluster(t)
	ann, bob := c.User("ann"), c.User("bob")
	team := c.Team("ops", ann, bob)
	ch := c.Channel(team, "private", "secret", ann, bob)
	onA, onB := dial(t, c.a, ann, 0), dial(t, c.b, bob, 0)
	if onA.hello.Pod != "pod-a" || onB.hello.Pod != "pod-b" {
		t.Fatalf("pods: %q %q", onA.hello.Pod, onB.hello.Pod)
	}

	const n = 300
	done := make(chan error, 2)
	for _, app := range []*core.App{c.a.app, c.b.app} { // both pods publish at once
		go func() {
			var err error
			for range n / 2 {
				if err = app.Emit(context.Background(), core.ToChannel(ch), "test.n", nil); err != nil {
					break
				}
			}
			done <- err
		}()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	emit(t, c.a.app, core.ToChannel(ch), "test.end", nil)
	for name, cl := range map[string]*client{"pod a": onA, "pod b": onB} {
		got := cl.upTo("test.end")
		if len(got) != n+1 {
			t.Fatalf("%s: got %d events, want %d", name, len(got), n+1)
		}
		for i := 1; i < len(got); i++ {
			if got[i].ID <= got[i-1].ID {
				t.Fatalf("%s: event %d arrived after %d", name, got[i].ID, got[i-1].ID)
			}
		}
	}
}

func TestResumeReplaysExactlyWhatWasMissed(t *testing.T) {
	c := newCluster(t)
	ann, bob, eve := c.User("ann"), c.User("bob"), c.User("eve")
	team := c.Team("ops", ann, bob, eve)
	mine := c.Channel(team, "private", "mine", ann, bob)
	theirs := c.Channel(team, "private", "theirs", eve)
	other := c.Team("other", eve)

	first := dial(t, c.a, ann, 0)
	emit(t, c.a.app, core.ToChannel(mine), "test.seen", nil)
	seen := first.upTo("test.seen")[0].ID
	first.ws.CloseNow()

	emit(t, c.a.app, core.ToChannel(mine), "test.channel", nil)
	emit(t, c.a.app, core.ToChannel(theirs), "test.LEAK-channel", nil)
	emit(t, c.a.app, core.ToUser(ann.ID), "test.me", nil)
	emit(t, c.a.app, core.ToUser(eve.ID), "test.LEAK-user", nil)
	emit(t, c.a.app, core.ToTeam(team), "test.team", nil)
	emit(t, c.a.app, core.ToTeam(other), "test.LEAK-team", nil)
	except := core.ToChannel(mine)
	except.Except = ann.ID
	emit(t, c.a.app, except, "test.LEAK-except", nil)
	emit(t, c.a.app, core.ToAll(), "test.all", nil)

	again := dial(t, c.b, ann, seen) // resumes on the other pod
	if !again.hello.Resumed {
		t.Fatal("not resumed")
	}
	emit(t, c.a.app, core.ToChannel(mine), "test.live", nil)
	want := []string{"test.channel", "test.me", "test.team", "test.all", "test.live"}
	if got := types(again.upTo("test.live")); !slices.Equal(got, want) {
		t.Fatalf("replayed %v, want %v", got, want)
	}
}

// Events published while a socket is connecting must arrive exactly once, whether by replay or live.
func TestResumeWhileEventsAreFlowing(t *testing.T) {
	c := newCluster(t)
	ann := c.User("ann")
	ch := c.Channel(c.Team("ops", ann), "private", "busy", ann)
	first := dial(t, c.a, ann, 0)
	emit(t, c.a.app, core.ToChannel(ch), "test.start", nil)
	since := first.upTo("test.start")[0].ID
	first.ws.CloseNow()

	const n = 400
	half := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		var err error
		for i := range n {
			if i == n/4 {
				close(half)
			}
			if err = c.a.app.Emit(context.Background(), core.ToChannel(ch), "test.n", i); err != nil {
				break
			}
		}
		done <- err
	}()
	<-half
	var clients []*client
	for _, p := range []*pod{c.a, c.b, c.a, c.b} {
		clients = append(clients, dial(t, p, ann, since))
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	emit(t, c.a.app, core.ToChannel(ch), "test.end", nil)
	for i, cl := range clients {
		got := cl.upTo("test.end")
		if len(got) != n+1 {
			t.Fatalf("client %d: got %d events, want %d", i, len(got), n+1)
		}
		for k, f := range got[:n] {
			if string(f.D) != strconv.Itoa(k) {
				t.Fatalf("client %d: event %d carries %s", i, k, f.D)
			}
		}
	}
}

func TestRemovedMemberStopsReceiving(t *testing.T) {
	c := newCluster(t)
	ann, bob := c.User("ann"), c.User("bob")
	ch := c.Channel(c.Team("ops", ann, bob), "private", "secret", ann, bob)
	onB := dial(t, c.b, bob, 0)
	emit(t, c.a.app, core.ToChannel(ch), "test.before", nil)
	onB.upTo("test.before")

	ctx := context.Background()
	err := c.a.app.Tx(ctx, func(tx *core.Tx) error {
		if err := tx.RemoveChannelMember(ctx, ch, bob.ID); err != nil {
			return err
		}
		return tx.Emit(ctx, core.ToChannel(ch), "test.LEAK-same-transaction", nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	emit(t, c.a.app, core.ToChannel(ch), "test.LEAK-later", nil)
	emit(t, c.a.app, core.ToUser(bob.ID), "test.marker", nil)
	if got := types(onB.upTo("test.marker")); !slices.Equal(got, []string{"test.marker"}) {
		t.Fatalf("removed member received %v", got)
	}
}

func TestRevokedSessionIsClosedOnEveryPod(t *testing.T) {
	c := newCluster(t)
	ann := c.User("ann")
	session := func() core.ID {
		id := core.NewID()
		c.Exec(`INSERT INTO sessions(id,token_hash,user_id,expires_at) VALUES($1,$2,$3,now()+interval '1 hour')`, id, core.HashToken(id.String()), ann.ID)
		return id
	}
	lost, kept := session(), session()
	a, b, other := dial(t, c.a, ann, 0, lost), dial(t, c.b, ann, 0, lost), dial(t, c.b, ann, 0, kept)

	c.Exec(`DELETE FROM sessions WHERE id=$1`, lost)
	emit(t, c.a.app, core.ToUser(ann.ID), "session.revoked", map[string]any{"sessionId": lost})
	emit(t, c.a.app, core.ToUser(ann.ID), "test.after", nil)

	for _, cl := range []*client{a, b} {
		for f := range cl.in {
			if f.T == "test.after" {
				t.Fatal("a revoked socket received a later event")
			}
		}
		if code := websocket.CloseStatus(<-cl.err); code != 4401 {
			t.Fatalf("close status %d, want 4401", code)
		}
	}
	other.upTo("test.after")

	// Reconnecting with the revoked session, as after a revocation the socket never heard about, is refused too.
	h := http.Header{"X-Test-User": {ann.ID.String()}, "X-Test-Session": {lost.String()}}
	conn, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(c.a.url, "http")+"/api/v1/ws", &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if _, _, err := conn.Read(context.Background()); websocket.CloseStatus(err) != 4401 {
		t.Fatalf("got %v, want close 4401", err)
	}
}

func TestSlowConsumerIsCutOffAndRecovers(t *testing.T) {
	c := newCluster(t)
	ann, bob := c.User("ann"), c.User("bob")
	ch := c.Channel(c.Team("ops", ann, bob), "private", "big", ann, bob)

	// A bounded receive buffer and no reads: the server's writes back up quickly.
	dialer := &net.Dialer{}
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dialer.DialContext(ctx, network, addr)
		if err == nil {
			conn.(*net.TCPConn).SetReadBuffer(256 << 10)
		}
		return conn, err
	}}}
	slow, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(c.a.url, "http")+"/api/v1/ws", &websocket.DialOptions{HTTPClient: hc, HTTPHeader: http.Header{"X-Test-User": {bob.ID.String()}}})
	if err != nil {
		t.Fatal(err)
	}
	defer slow.CloseNow()
	slow.SetReadLimit(1 << 20)
	_, hello, err := slow.Read(context.Background())
	if err != nil || !strings.Contains(string(hello), `"hello"`) {
		t.Fatalf("hello: %s %v", hello, err)
	}
	fast := dial(t, c.a, ann, 0)
	emit(t, c.a.app, core.ToChannel(ch), "test.start", nil)
	since := fast.upTo("test.start")[0].ID

	big := strings.Repeat("x", 64<<10) // 58 MB in all: more than the send queue and the kernel buffers hold
	const n = 900
	for i := range n {
		emit(t, c.a.app, core.ToChannel(ch), "test.n", map[string]any{"i": i, "pad": big})
		if i%50 == 49 { // the healthy client keeps up
			for got := 0; got < 50; {
				if fast.next().T == "test.n" {
					got++
				}
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	got := 0
	for ; ; got++ {
		if _, _, err := slow.Read(ctx); err != nil {
			if ctx.Err() != nil {
				t.Fatalf("the slow socket was never closed; read %d frames", got)
			}
			break
		}
	}
	if got >= n {
		t.Fatalf("the slow socket received all %d events; it was never cut off", got)
	}

	// Too far behind to replay: it is told to refetch. A shorter gap replays.
	back := dial(t, c.a, bob, since)
	if f := back.next(); f.T != "refetch" {
		t.Fatalf("after %d missed events got %q, want refetch", n, f.T)
	}
	emit(t, c.a.app, core.ToChannel(ch), "test.back", nil)
	back.upTo("test.back")
}

func TestDrainMovesClients(t *testing.T) {
	c := newCluster(t)
	ann := c.User("ann")
	ch := c.Channel(c.Team("ops", ann), "private", "c", ann)
	onA := dial(t, c.a, ann, 0)
	emit(t, c.a.app, core.ToChannel(ch), "test.one", nil)
	since := onA.upTo("test.one")[0].ID

	c.a.app.Draining.Store(true)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	drained := make(chan struct{})
	go func() { c.a.hub.Drain(ctx); close(drained) }()
	var d struct {
		DelayMs int64 `json:"delayMs"`
	}
	for {
		if f := onA.next(); f.T == "drain" {
			json.Unmarshal(f.D, &d)
			break
		}
	}
	if d.DelayMs < 0 || d.DelayMs >= c.a.app.Cfg.DrainTimeout.Milliseconds() {
		t.Fatalf("delayMs %d is outside the drain window", d.DelayMs)
	}
	if _, res, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(c.a.url, "http")+"/api/v1/ws", &websocket.DialOptions{HTTPHeader: http.Header{"X-Test-User": {ann.ID.String()}}}); err == nil || res.StatusCode != 503 {
		t.Fatal("a draining pod accepted a new socket")
	}
	// The client leaves as asked, something happens meanwhile, and it resumes on the other pod.
	onA.ws.Close(websocket.StatusNormalClosure, "")
	emit(t, c.b.app, core.ToChannel(ch), "test.meanwhile", nil)
	onB := dial(t, c.b, ann, since)
	if !onB.hello.Resumed {
		t.Fatal("not resumed on the other pod")
	}
	if got := types(onB.upTo("test.meanwhile")); !slices.Equal(got, []string{"test.meanwhile"}) {
		t.Fatalf("got %v", got)
	}
	select {
	case <-drained:
	case <-time.After(5 * time.Second):
		t.Fatal("drain did not return after the last client left")
	}
}

func TestListenerSurvivesTermination(t *testing.T) {
	c := newCluster(t)
	ann := c.User("ann")
	ch := c.Channel(c.Team("ops", ann), "private", "c", ann)
	onA := dial(t, c.a, ann, 0)
	emit(t, c.b.app, core.ToChannel(ch), "test.before", nil)
	onA.upTo("test.before")

	var killed int
	err := c.b.app.DB.QueryRow(context.Background(), `SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity WHERE application_name='listener_a' AND datname=current_database()`).Scan(&killed)
	if err != nil || killed != 1 {
		t.Fatalf("terminated %d listeners: %v", killed, err)
	}
	for range 20 { // published while pod a has no listener
		emit(t, c.b.app, core.ToChannel(ch), "test.n", nil)
	}
	emit(t, c.b.app, core.ToChannel(ch), "test.end", nil)
	if got := onA.upTo("test.end"); len(got) != 21 {
		t.Fatalf("got %d events after the listener was killed, want 21", len(got))
	}
	eventually(t, "the listener to report ready again", c.a.hub.Ready)
}

func TestEphemeralReachesOneSocketOnAnyPod(t *testing.T) {
	c := newCluster(t)
	ann := c.User("ann")
	one, two := dial(t, c.b, ann, 0), dial(t, c.b, ann, 0)
	// Larger than one NOTIFY can carry, with multi-byte text that must survive being split.
	big := strings.Repeat("sdp é 世界\r\n", 3000)
	id, err := core.ParseID(one.hello.ConnID)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Ephemeral(context.Background(), c.a.app, ws.ToConn(id), "test.signal", big); err != nil {
		t.Fatal(err)
	}
	emit(t, c.a.app, core.ToUser(ann.ID), "test.end", nil)
	got := one.upTo("test.signal")
	var s string
	if err := json.Unmarshal(got[len(got)-1].D, &s); err != nil || s != big {
		t.Fatalf("payload damaged: %d bytes, %v", len(s), err)
	}
	if got := types(two.upTo("test.end")); !slices.Equal(got, []string{"test.end"}) {
		t.Fatalf("the other socket received %v", got)
	}
}

// A dying pod that has lost the database must not keep clients until their scheduled move.
func TestDrainWithoutListenerReleasesClientsAtOnce(t *testing.T) {
	c := newCluster(t)
	ann := c.User("ann")
	dial(t, c.a, ann, 0)
	c.a.app.Cfg.DrainTimeout = time.Minute
	c.a.app.Draining.Store(true)
	c.a.hub.LoseListener()
	start := time.Now()
	c.a.hub.Drain(context.Background())
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("clients were held for %v", took)
	}
}

// News of what runs where names apps and environments, so it does not reach guests, live or on resume.
func TestRunningNewsSkipsGuests(t *testing.T) {
	c := newCluster(t)
	ann, gus := c.User("ann"), c.User("gus")
	c.Exec(`UPDATE users SET is_guest=true WHERE id=$1`, gus.ID)
	gus, err := c.a.app.UserByID(context.Background(), gus.ID)
	if err != nil {
		t.Fatal(err)
	}
	team := c.Team("ops", ann, gus)
	annAt := dial(t, c.a, ann, 0)
	// A pod that has seen no event yet answers 0, and coming back with 0 means a full reload, not a resume.
	emit(t, c.a.app, core.ToTeam(team), "test.first", nil)
	annAt.upTo("test.first")
	gusAt := dial(t, c.a, gus, 0)
	since := gusAt.hello.LastID
	emit(t, c.a.app, core.ToTeam(team), "running.changed", map[string]any{"teamId": team, "environment": "dev1", "app": "Vault"})
	emit(t, c.a.app, core.ToTeam(team), "test.end", nil)
	seen := func(cl *client) (got []string) {
		for {
			f := cl.next()
			got = append(got, f.T)
			if f.T == "test.end" {
				return got
			}
		}
	}
	if !slices.Contains(seen(annAt), "running.changed") {
		t.Fatal("a member did not hear of it")
	}
	if slices.Contains(seen(gusAt), "running.changed") {
		t.Fatal("a guest heard of it")
	}
	if got := seen(dial(t, c.a, gus, since)); slices.Contains(got, "running.changed") {
		t.Fatalf("a guest got it on resume: %v", got)
	}
}
