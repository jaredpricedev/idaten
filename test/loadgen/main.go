// Command loadgen is a TEST TOOL. It writes users, a team, channels and access tokens STRAIGHT INTO THE DATABASE,
// bypassing every permission check, then opens sockets against running servers, posts messages at a set rate and
// reports how they were delivered. Never point it at a database that holds real data.
//
//	go run ./test/loadgen -db postgres://…/idaten_loadtest -urls http://127.0.0.1:8080,http://127.0.0.1:8081
//
// Its tokens expire after an hour and are deleted, and its users deactivated, when it exits.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"idaten/internal/core"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"
)

type client struct {
	n       int
	channel int
	user    core.ID
	token   string
	base    int // index into urls

	got    map[int]bool // message numbers received
	lastID int64
	msgSeq int64
}

type stats struct {
	sync.Mutex
	latency, post            []time.Duration
	dup, order               int
	reconnects, refetch      atomic.Int64
	drains, postFail, resume atomic.Int64
	resync                   atomic.Int64 // reconnects the server could not resume: a browser would refetch
	closes                   map[string]int
}

var (
	urls     []string
	st       = stats{closes: map[string]int{}}
	stopping atomic.Bool
)

func main() {
	dsn := flag.String("db", "", "database URL of the servers under test (required; a throwaway database)")
	list := flag.String("urls", "http://127.0.0.1:8080", "server base URLs, comma separated; sockets are spread across them")
	sockets := flag.Int("sockets", 1500, "sockets to open, one user each")
	channels := flag.Int("channels", 30, "channels the users are spread over; each message reaches one channel's members")
	rate := flag.Float64("rate", 100, "messages posted per second")
	dur := flag.Duration("duration", time.Minute, "how long to post")
	grace := flag.Duration("grace", 10*time.Second, "how long to wait for stragglers before counting a message lost")
	messages := flag.Int("messages", 0, "post this many messages instead of posting for -duration")
	atOnce := flag.Int("at-once", 400, "most messages on their way at one time")
	files := flag.Bool("files", false, "attach a file to every message, then download each one and compare it")
	compress := flag.Bool("compress", true, "negotiate permessage-deflate as browsers do")
	flag.Parse()
	if *dsn == "" || *sockets < 1 || *channels < 1 || *channels > *sockets || *rate <= 0 || *atOnce < 1 {
		flag.Usage()
		os.Exit(2)
	}
	urls = strings.Split(strings.TrimRight(*list, "/"), ",")
	total := *messages
	if total == 0 {
		total = int(*rate * dur.Seconds())
	}
	if err := run(*dsn, *sockets, *channels, *rate, total, *atOnce, *grace, *files, *compress); err != nil {
		fmt.Fprintln(os.Stderr, "loadgen:", err)
		os.Exit(1)
	}
}

func run(dsn string, n, nch int, rate float64, total, atOnce int, grace time.Duration, files, compress bool) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer db.Close(context.Background())
	clients, chans, cleanup, err := seed(ctx, db, n, nch)
	if err != nil {
		return err
	}
	defer cleanup()

	hc := &http.Client{Timeout: 2 * time.Minute, Transport: &http.Transport{MaxIdleConnsPerHost: 64}}
	rctx, stopReading := context.WithCancel(context.Background())
	defer stopReading()
	var readers, connected sync.WaitGroup
	gate := make(chan struct{}, 40)
	start := time.Now()
	var failed atomic.Int64
	for _, c := range clients {
		connected.Add(1)
		readers.Add(1)
		gate <- struct{}{}
		go func() {
			defer readers.Done()
			ws, err := c.dial(rctx, compress)
			for attempt := 0; err != nil && attempt < 5 && rctx.Err() == nil; attempt++ {
				st.closed("while connecting: " + err.Error())
				time.Sleep(time.Second)
				ws, err = c.dial(rctx, compress)
			}
			<-gate
			connected.Done()
			if err != nil {
				if failed.Add(1) == 1 {
					fmt.Println("first connect failure:", err)
				}
				return
			}
			c.read(rctx, ws, compress)
		}()
	}
	connected.Wait()
	if failed.Load() > 0 {
		return fmt.Errorf("%d of %d sockets failed to connect", failed.Load(), n)
	}
	fmt.Printf("connected %d sockets to %d server(s) in %v\n", n, len(urls), time.Since(start).Round(time.Millisecond))
	time.Sleep(2 * time.Second) // let presence traffic from connecting settle

	// Post on a fixed schedule, so a slow server cannot lower the offered rate unnoticed.
	var pool []*sample
	quiet := make(chan struct{})
	if files {
		pool, fs.upload = samples(), map[string][]time.Duration{}
		fs.files = make([]sentFile, total)
		go browse(hc, clients, chans, quiet)
	}
	sentTo := make([]int, total) // channel of each accepted message, -1 if the post failed
	var posts sync.WaitGroup
	inflight := make(chan struct{}, atOnce)
	start = time.Now()
	for i := 0; i < total && ctx.Err() == nil; i++ {
		time.Sleep(time.Until(start.Add(time.Duration(float64(i) / rate * float64(time.Second)))))
		ch := rand.IntN(nch)
		members := chans[ch].members
		from := members[rand.IntN(len(members))]
		inflight <- struct{}{}
		posts.Add(1)
		go func() {
			defer posts.Done()
			defer func() { <-inflight }()
			sentTo[i] = -1
			ids := []string{}
			if files {
				s := pool[rand.IntN(len(pool))]
				id := attach(hc, from, chans[ch].id, s)
				if id == "" {
					st.postFail.Add(1)
					return
				}
				fs.files[i] = sentFile{id: id, s: s, token: from.token, base: from.base}
				ids = append(ids, id)
			}
			t0 := time.Now()
			body, _ := json.Marshal(map[string]any{"body": fmt.Sprintf("lg %d %d", i, t0.UnixNano()), "clientId": core.NewID().String(), "fileIds": ids})
			// A retry with the same clientId is what a browser does when a server goes away mid-request.
			for attempt := range 5 {
				req, _ := http.NewRequest("POST", urls[(from.base+attempt)%len(urls)]+"/api/v1/channels/"+chans[ch].id.String()+"/messages", bytes.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+from.token)
				req.Header.Set("Content-Type", "application/json")
				res, err := hc.Do(req)
				if err != nil {
					continue
				}
				b, _ := io.ReadAll(res.Body)
				res.Body.Close()
				if res.StatusCode >= 200 && res.StatusCode < 300 {
					sentTo[i] = ch
					if files {
						fs.files[i].posted = true
					}
					st.Lock()
					st.post = append(st.post, time.Since(t0))
					st.Unlock()
					return
				}
				if st.postFail.Load() == 0 {
					fmt.Println("first failed post:", res.Status, string(b))
				}
				if res.StatusCode < 500 {
					break
				}
			}
			st.postFail.Add(1)
		}()
	}
	posts.Wait()
	took := time.Since(start)
	close(quiet)
	time.Sleep(grace)
	stopping.Store(true)
	stopReading()
	readers.Wait()

	expected, lost, accepted := 0, 0, 0
	for i, ch := range sentTo {
		if ch < 0 || i >= total {
			continue
		}
		accepted++
		for _, c := range chans[ch].members {
			expected++
			if !c.got[i] {
				lost++
			}
		}
	}
	fmt.Printf("posted %d messages in %v (%.1f/s), %d failed; %d channels of about %d members\n", accepted, took.Round(time.Millisecond), float64(accepted)/took.Seconds(), st.postFail.Load(), nch, n/nch)
	fmt.Printf("deliveries: expected %d, received %d (%.0f/s), lost %d, duplicate %d, out of order %d\n", expected, len(st.latency), float64(len(st.latency))/took.Seconds(), lost, st.dup, st.order)
	fmt.Printf("delivery latency (request sent to frame read): %s\n", percentiles(st.latency))
	fmt.Printf("POST round trip:                              %s\n", percentiles(st.post))
	fmt.Printf("reconnects %d (resumed %d, not resumable %d), drain notices %d, refetch %d\n", st.reconnects.Load(), st.resume.Load(), st.resync.Load(), st.drains.Load(), st.refetch.Load())
	var broken error
	if files {
		reportFiles()
		broken = verify(hc)
	}
	for why, n := range st.closes {
		fmt.Printf("  socket closed %d times: %s\n", n, why)
	}
	if lost > 0 || st.dup > 0 || st.order > 0 {
		return fmt.Errorf("delivery was not clean")
	}
	return broken
}

type channel struct {
	id      core.ID
	members []*client
}

func seed(ctx context.Context, db *pgx.Conn, n, nch int) ([]*client, []*channel, func(), error) {
	run := core.NewID().String()[28:]
	team := core.NewID()
	clients := make([]*client, n)
	chans := make([]*channel, nch)
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO teams(id,slug,name) VALUES($1,$2,$2)`, team, "loadgen-"+run); err != nil {
			return err
		}
		for i := range chans {
			chans[i] = &channel{id: core.NewID()}
			if _, err := tx.Exec(ctx, `INSERT INTO channels(id,team_id,kind,slug,name) VALUES($1,$2,'private',$3,$3)`, chans[i].id, team, "load-"+strconv.Itoa(i)); err != nil {
				return err
			}
		}
		b := &pgx.Batch{}
		for i := range clients {
			secret, hash := core.Token("mst_")
			c := &client{n: i, channel: i % nch, user: core.NewID(), token: secret, base: i % len(urls), got: map[int]bool{}}
			clients[i] = c
			chans[c.channel].members = append(chans[c.channel].members, c)
			name := "lg-" + run + "-" + strconv.Itoa(i)
			b.Queue(`INSERT INTO users(id,username,email,display_name,auth_source) VALUES($1,$2,$3,$2,'local')`, c.user, name, name+"@loadgen.invalid")
			b.Queue(`INSERT INTO team_members(team_id,user_id) VALUES($1,$2)`, team, c.user)
			b.Queue(`INSERT INTO channel_members(channel_id,user_id) VALUES($1,$2)`, chans[c.channel].id, c.user)
			b.Queue(`INSERT INTO access_tokens(id,user_id,token_hash,name,expires_at) VALUES($1,$2,$3,'loadgen',now()+interval '1 hour')`, core.NewID(), c.user, hash)
		}
		return tx.SendBatch(ctx, b).Close()
	})
	cleanup := func() {
		ids := make([]core.ID, len(clients))
		for i, c := range clients {
			ids[i] = c.user
		}
		for _, q := range []string{`DELETE FROM access_tokens WHERE user_id=ANY($1)`, `UPDATE users SET deactivated_at=now() WHERE id=ANY($1)`} {
			if _, err := db.Exec(context.Background(), q, ids); err != nil {
				fmt.Fprintln(os.Stderr, "loadgen: cleanup:", err)
			}
		}
	}
	return clients, chans, cleanup, err
}

func (c *client) dial(ctx context.Context, compress bool) (*websocket.Conn, error) {
	mode := websocket.CompressionDisabled
	if compress {
		mode = websocket.CompressionContextTakeover
	}
	u := "ws" + strings.TrimPrefix(urls[c.base], "http") + "/api/v1/ws?since=" + strconv.FormatInt(c.lastID, 10)
	dctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(dctx, u, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + c.token}}, CompressionMode: mode})
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(4 << 20)
	// Connected means hello has arrived: only then does the server owe this socket anything.
	_, b, err := ws.Read(dctx)
	var f struct {
		T string `json:"t"`
		D struct {
			LastID  int64 `json:"lastId"`
			Resumed bool  `json:"resumed"`
		} `json:"d"`
	}
	if err == nil {
		err = json.Unmarshal(b, &f)
	}
	if err != nil || f.T != "hello" {
		ws.CloseNow()
		return nil, fmt.Errorf("no hello: %q %w", f.T, err)
	}
	switch {
	case c.lastID == 0:
		c.lastID = f.D.LastID
	case f.D.Resumed:
		st.resume.Add(1)
	default:
		st.resync.Add(1)
	}
	return ws, nil
}

// read handles frames until ctx ends, reconnecting and resuming the way the browser client does.
func (c *client) read(ctx context.Context, ws *websocket.Conn, compress bool) {
	for {
		_, b, err := ws.Read(ctx)
		now := time.Now()
		if err != nil {
			ws.CloseNow()
			if stopping.Load() || ctx.Err() != nil {
				return
			}
			st.closed(fmt.Sprintf("status %d", websocket.CloseStatus(err)))
			c.base = (c.base + 1) % len(urls)
			for {
				time.Sleep(200*time.Millisecond + rand.N(800*time.Millisecond))
				if ws, err = c.dial(ctx, compress); err == nil {
					break
				}
				if stopping.Load() || ctx.Err() != nil {
					return
				}
				c.base = (c.base + 1) % len(urls)
			}
			st.reconnects.Add(1)
			continue
		}
		var f struct {
			ID int64  `json:"id"`
			T  string `json:"t"`
			D  struct {
				Message struct {
					Seq  int64  `json:"seq"`
					Body string `json:"body"`
				} `json:"message"`
				DelayMs int64 `json:"delayMs"`
			} `json:"d"`
		}
		json.Unmarshal(b, &f) // fields of other frame types may not fit; the ones used here do
		if f.ID > 0 {
			if f.ID <= c.lastID {
				st.Lock()
				st.order++
				st.Unlock()
			}
			c.lastID = max(c.lastID, f.ID)
		}
		switch f.T {
		case "refetch":
			st.refetch.Add(1)
		case "drain":
			st.drains.Add(1)
			go func(ws *websocket.Conn) {
				time.Sleep(time.Duration(f.D.DelayMs) * time.Millisecond)
				ws.Close(websocket.StatusNormalClosure, "moving")
			}(ws)
		case "message.new":
			parts := strings.Fields(f.D.Message.Body)
			if len(parts) != 3 || parts[0] != "lg" {
				continue
			}
			i, _ := strconv.Atoi(parts[1])
			sent, _ := strconv.ParseInt(parts[2], 10, 64)
			st.Lock()
			if c.got[i] {
				st.dup++
			} else {
				c.got[i] = true
				st.latency = append(st.latency, now.Sub(time.Unix(0, sent)))
				if f.D.Message.Seq <= c.msgSeq {
					st.order++
				}
				c.msgSeq = max(c.msgSeq, f.D.Message.Seq)
			}
			st.Unlock()
		}
	}
}

func (s *stats) closed(why string) {
	s.Lock()
	defer s.Unlock()
	s.closes[core.Truncate(why, 160)]++
}

func percentiles(d []time.Duration) string {
	if len(d) == 0 {
		return "no samples"
	}
	slices.Sort(d)
	at := func(p float64) time.Duration { return d[int(p*float64(len(d)-1))].Round(100 * time.Microsecond) }
	return fmt.Sprintf("p50 %v, p90 %v, p99 %v, p99.9 %v, max %v", at(.5), at(.9), at(.99), at(.999), at(1))
}
