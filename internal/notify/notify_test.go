package notify

import (
	"bufio"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"idaten/internal/core"
	"idaten/internal/core/coretest"
)

// RFC 8291 appendix A.
func TestEncryptRFC8291(t *testing.T) {
	d := func(s string) []byte {
		b, err := decodeKey(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	sender, err := ecdh.P256().NewPrivateKey(d("yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := encrypt([]byte("When I grow up, I want to be a watermelon"),
		d("BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"), d("BTBZMqHH6r4Tts7J_aSIgg"), sender, d("DGv6ra1nlYgDCS1FRnbzlw"))
	if err != nil {
		t.Fatal(err)
	}
	const want = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
	if b64.EncodeToString(got) != want {
		t.Fatalf("got %s", b64.EncodeToString(got))
	}
}

func TestVAPIDTokenVerifies(t *testing.T) {
	k, _ := ecdh.P256().GenerateKey(rand.Reader)
	v, err := loadVAPID(b64.EncodeToString(k.Bytes()), "mailto:ops@example.test")
	if err != nil {
		t.Fatal(err)
	}
	h, err := v.authorization("https://push.example.test/send/abc", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	token, key, _ := strings.Cut(strings.TrimPrefix(h, "vapid t="), ", k=")
	parts := strings.Split(token, ".")
	pubRaw, _ := decodeKey(key)
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), pubRaw)
	if err != nil {
		t.Fatal(err)
	}
	sig, _ := decodeKey(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if len(sig) != 64 || !ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("signature does not verify")
	}
	claims, _ := decodeKey(parts[1])
	if !strings.Contains(string(claims), `"aud":"https://push.example.test"`) {
		t.Fatal(string(claims))
	}
}

type env struct {
	*coretest.Env
	s             *service
	sam, pat      *core.User
	team, channel core.ID
	seq           int
	pushes        atomic.Int32
	status        atomic.Int32
	push          *httptest.Server
}

func setup(t *testing.T) *env {
	e := &env{}
	k, _ := ecdh.P256().GenerateKey(rand.Reader)
	e.Env = coretest.New(t, func(a *core.App) {
		a.Cfg.Push.VAPIDPrivate = b64.EncodeToString(k.Bytes())
		a.Cfg.Push.IDOnly = true
		e.s = register(a)
	})
	e.status.Store(201)
	e.push = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Encoding") != "aes128gcm" || !strings.HasPrefix(r.Header.Get("Authorization"), "vapid ") {
			w.WriteHeader(400)
			return
		}
		e.pushes.Add(1)
		w.WriteHeader(int(e.status.Load()))
	}))
	t.Cleanup(e.push.Close)
	e.s.client = e.push.Client() // the real client refuses loopback addresses
	e.sam, e.pat = e.User("sam"), e.User("pat")
	e.team = e.Team("plat", e.sam, e.pat)
	e.channel = e.Channel(e.team, "private", "secret", e.sam, e.pat)
	return e
}

func (e *env) subscribe(u *core.User, path string) {
	e.T.Helper()
	k, _ := ecdh.P256().GenerateKey(rand.Reader)
	e.Must(204, u, "POST", "/push", map[string]any{"endpoint": e.push.URL + "/" + path, "keys": map[string]string{"p256dh": b64.EncodeToString(k.PublicKey().Bytes()), "auth": b64.EncodeToString(make([]byte, 16))}}, nil)
}

// message writes a message from pat that mentions sam.
func (e *env) message(priority string, persistent bool) core.ID {
	e.T.Helper()
	e.seq++
	id := core.NewID()
	e.Exec(`INSERT INTO messages(id,seq,channel_id,user_id,body,priority,persistent) VALUES($1,$2,$3,$4,'the words @sam',$5,$6)`, id, e.seq, e.channel, e.pat.ID, priority, persistent)
	e.Exec(`INSERT INTO mentions(message_id,user_id,reason,seq) VALUES($1,$2,'direct',$3)`, id, e.sam.ID, e.seq)
	return id
}

func (e *env) queue(msg core.ID, kind string) (id int64) {
	e.T.Helper()
	if err := e.App.DB.QueryRow(context.Background(), `INSERT INTO notification_queue(user_id,message_id,kind,payload) VALUES($1,$2,$3,'{"reason":"direct"}') RETURNING id`, e.sam.ID, msg, kind).Scan(&id); err != nil {
		e.T.Fatal(err)
	}
	return id
}

func (e *env) work() {
	e.T.Helper()
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if err := e.s.work(context.Background()); err != nil {
				e.T.Error(err)
			}
		})
	}
	wg.Wait()
}

func (e *env) row(id int64) (outcome string, done bool) {
	e.T.Helper()
	if err := e.App.DB.QueryRow(context.Background(), `SELECT outcome, done_at IS NOT NULL FROM notification_queue WHERE id=$1`, id).Scan(&outcome, &done); err != nil {
		e.T.Fatal(err)
	}
	return
}

func (e *env) want(id int64, contains string, done bool) {
	e.T.Helper()
	o, d := e.row(id)
	if !strings.Contains(o, contains) || d != done {
		e.T.Errorf("got %q done=%v, want %q done=%v", o, d, contains, done)
	}
}

func TestDeliveryExactlyOnceAndSubscriptionCleanup(t *testing.T) {
	e := setup(t)
	e.subscribe(e.sam, "a")
	var rows []int64
	for range 25 {
		rows = append(rows, e.queue(e.message("", false), "push"))
	}
	e.work()
	if n := e.pushes.Load(); n != 25 {
		t.Fatalf("%d pushes for 25 rows", n)
	}
	e.want(rows[0], "Sent to 1 browser", true)

	e.status.Store(503)
	r := e.queue(e.message("", false), "push")
	e.work()
	e.want(r, "will try again", false)

	e.status.Store(410)
	e.Exec(`UPDATE notification_queue SET run_at=now() WHERE id=$1`, r)
	e.work()
	var n int
	e.App.DB.QueryRow(context.Background(), `SELECT count(*) FROM push_subscriptions`).Scan(&n)
	if n != 0 {
		t.Fatal("a gone subscription was kept")
	}
	var log struct {
		Items []struct{ Outcome string }
	}
	e.Must(200, e.sam, "GET", "/notifications/log", nil, &log)
	if len(log.Items) != 26 {
		t.Fatal(len(log.Items))
	}
	e.Must(200, e.pat, "GET", "/notifications/log", nil, &log)
	if len(log.Items) != 0 {
		t.Fatal("log shows someone else's notifications")
	}
}

func TestSendTimeRules(t *testing.T) {
	e := setup(t)
	e.subscribe(e.sam, "a")

	read := e.queue(e.message("", false), "push")
	e.Exec(`UPDATE channel_members SET last_read_seq=$2 WHERE user_id=$1`, e.sam.ID, e.seq)
	e.work()
	e.want(read, "already read", true)

	gone := e.message("", false)
	g := e.queue(gone, "push")
	e.Exec(`UPDATE messages SET deleted_at=now() WHERE id=$1`, gone)
	e.work()
	e.want(g, "deleted", true)

	e.Exec(`INSERT INTO connections(pod,user_id,count,active) VALUES('p',$1,1,true)`, e.sam.ID)
	busy := e.queue(e.message("", false), "push")
	e.work()
	e.want(busy, "using Idaten", false)
	e.Exec(`DELETE FROM connections`)

	e.Exec(`UPDATE users SET prefs='{"quietHours":{"enabled":true,"from":"22:00","to":"07:00","days":[]}}' WHERE id=$1`, e.sam.ID)
	e.s.now = func() time.Time { return time.Date(2026, 12, 29, 3, 0, 0, 0, time.UTC) }
	quiet := e.queue(e.message("", false), "push")
	page := e.message("urgent", true)
	first, again := e.queue(page, "push"), e.queue(page, "persistent")
	e.work()
	e.want(quiet, "Held: quiet hours until 07:00", false)
	e.want(first, "Sent to 1 browser", true) // urgent persistent ignores quiet hours
	e.want(again, "repeat 1 of 12", false)
	for range 20 {
		e.Exec(`UPDATE notification_queue SET run_at=now() WHERE id=$1 AND done_at IS NULL`, again)
		e.work()
	}
	e.want(again, "repeat 12 of 12", true)
	if n := e.pushes.Load(); n != 13 { // the first push and 12 repeats
		t.Errorf("%d pushes", n)
	}

	acked := e.message("urgent", true)
	a := e.queue(acked, "persistent")
	e.Exec(`INSERT INTO acknowledgements(message_id,user_id) VALUES($1,$2)`, acked, e.sam.ID)
	e.work()
	e.want(a, "acknowledged", true)

	left := e.queue(e.message("", false), "push")
	e.Exec(`DELETE FROM channel_members WHERE user_id=$1 AND channel_id=$2`, e.sam.ID, e.channel)
	e.work()
	e.want(left, "no longer read", true)
}

// An alert handed to somebody, or theirs because they are on call, is addressed to them by name.
func TestAlertNotifications(t *testing.T) {
	e := setup(t)
	e.subscribe(e.sam, "a")
	row := func(msg core.ID, reason string) (id int64) {
		id = e.queue(msg, "push")
		e.Exec(`UPDATE notification_queue SET payload=jsonb_build_object('reason',$2::text) WHERE id=$1`, id, reason)
		return id
	}
	e.Exec(`UPDATE channel_members SET muted=true, notify='none' WHERE user_id=$1`, e.sam.ID)
	old := e.message("", false)
	call := row(e.message("", false), "oncall")
	e.work()
	e.want(call, "Sent to 1 browser", true)
	e.Exec(`UPDATE channel_members SET last_read_seq=$2 WHERE user_id=$1`, e.sam.ID, e.seq)
	handed, seen := row(old, "handover"), row(old, "oncall")
	e.work()
	e.want(handed, "Sent to 1 browser", true) // news even though the message was read
	e.want(seen, "already read", true)
}

// fakeSMTP accepts one message at a time and returns what was sent.
func fakeSMTP(t *testing.T) (string, int, chan string) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	got := make(chan string, 4)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			r := bufio.NewReader(c)
			say := func(s string) { io.WriteString(c, s+"\r\n") }
			say("220 hi")
			for {
				line, err := r.ReadString('\n')
				if err != nil {
					break
				}
				switch cmd := strings.ToUpper(line); {
				case strings.HasPrefix(cmd, "DATA"):
					say("354 go")
					var b strings.Builder
					for {
						l, err := r.ReadString('\n')
						if err != nil || l == ".\r\n" {
							break
						}
						b.WriteString(l)
					}
					got <- b.String()
					say("250 ok")
				case strings.HasPrefix(cmd, "QUIT"):
					say("221 bye")
				default:
					say("250 ok")
				}
			}
			c.Close()
		}
	}()
	a := l.Addr().(*net.TCPAddr)
	return "127.0.0.1", a.Port, got
}

func TestEmail(t *testing.T) {
	e := setup(t)
	host, port, got := fakeSMTP(t)
	c := &e.App.Cfg.SMTP
	c.Host, c.Port, c.From, c.TLS = host, port, "idaten@example.test", "none"
	e.Exec(`UPDATE users SET prefs='{"notifyEmail":"immediate"}' WHERE id=$1`, e.sam.ID)
	recv := func() string {
		select {
		case m := <-got:
			return m
		case <-time.After(5 * time.Second):
			t.Fatal("no mail")
			return ""
		}
	}
	r := e.queue(e.message("", false), "email")
	e.work()
	e.want(r, "Emailed sam@example.test", true)
	m := recv()
	if !strings.Contains(m, "multipart/alternative") || !strings.Contains(m, "List-Unsubscribe: <http://idaten.test/settings/notifications>") || !strings.Contains(m, "~secret") || strings.Contains(m, "the words") {
		t.Errorf("id-only mail:\n%s", m)
	}
	if strings.Contains(m, "<img") {
		t.Error("remote content")
	}

	e.App.Cfg.Push.IDOnly = false
	e.queue(e.message("", false), "email")
	e.work()
	if m := recv(); !strings.Contains(m, "the words") {
		t.Errorf("excerpt missing:\n%s", m)
	}
	e.Exec(`UPDATE channels SET classification='secret' WHERE id=$1`, e.channel)
	e.queue(e.message("", false), "email")
	e.work()
	if m := recv(); strings.Contains(m, "the words") || strings.Contains(m, "~secret") || strings.Contains(m, "pat in") {
		t.Errorf("a marked channel leaked into mail:\n%s", m)
	}

	// Hourly: several messages, one mail.
	e.Exec(`UPDATE users SET prefs='{"notifyEmail":"hourly"}' WHERE id=$1`, e.sam.ID)
	for range 3 {
		e.queue(e.message("", false), "email")
	}
	e.work()
	e.Exec(`UPDATE email_digest SET queued_at=now()-interval '20 minutes'`)
	for range 2 {
		if err := e.s.digests(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if m := recv(); !strings.Contains(m, "3 unread messages") {
		t.Error(m)
	}
	if len(got) != 0 {
		t.Error("more than one digest")
	}
}

func TestPushRejectsBadSubscriptions(t *testing.T) {
	e := setup(t)
	for _, ep := range []string{"http://push.example.test/x", "file:///etc/passwd"} {
		e.Must(422, e.sam, "POST", "/push", map[string]any{"endpoint": ep, "keys": map[string]string{"p256dh": "AA", "auth": "AA"}}, nil)
	}
	// An https endpoint that resolves inside the cluster is refused when sending.
	k, _ := ecdh.P256().GenerateKey(rand.Reader)
	sub := subscription{"https://127.0.0.1:1/x", b64.EncodeToString(k.PublicKey().Bytes()), b64.EncodeToString(make([]byte, 16))}
	real := *e.s
	real.client = e.App.SafeClient(time.Second)
	if err := real.push(context.Background(), sub, []byte("x"), false); err == nil || e.pushes.Load() != 0 {
		t.Fatal(err)
	}
}
