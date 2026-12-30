// Command crowd is a TEST TOOL: a few dozen people who use a running Idaten like people do, for as long as you like.
// They hold the conversations in talk.txt at a readable pace, fill feed channels, answer in threads, react, edit,
// delete, search, open channels and send files from a few KB to the upload limit. Now and then they break off an upload,
// send a file that is too large, or upload one and never post it, because people do that too.
//
//	go run ./test/crowd -people people.json -url http://127.0.0.1:8080 -minutes 40
//
// people.json holds {"channels": {name: id}, "people": {username: {"id", "token", "group": "lead"|"crowd"|other}}}.
// People of another group are not played: what they write in the talk channels goes to the inbox file, and lines put in
// the outbox file ({"user", "channel", "root", "body", "react"}) are said by the people played here.
package main

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

//go:embed talk.txt
var talk string

type person struct {
	ID, Token, Group string
	user             string
	ws               *websocket.Conn
	mu               sync.Mutex
}

var (
	base     string
	people   = map[string]*person{}
	byID     = map[string]*person{}
	channels map[string]string
	names    = map[string]string{} // channel id → name
	played   []*person
	hc       = &http.Client{Timeout: 5 * time.Minute, Transport: &http.Transport{MaxIdleConnsPerHost: 200}}
	inbox    *os.File
)

// ───────── what happened

type period struct {
	posted, failed, delivered, read, uploads int
	megabytes                                float64
	post, arrive, open, upload               []time.Duration
	errors                                   map[string]int
}

var (
	pmu      sync.Mutex
	now, all period
	sent     = map[string]time.Time{} // clientId → when it was sent
	waiting  = map[string]int{}       // clientId → how many of us still have to see it
	twice    int
	seen     = map[string]map[string]bool{}
)

func count(f func(*period)) {
	pmu.Lock()
	f(&now)
	f(&all)
	pmu.Unlock()
}

func problem(what string) {
	count(func(p *period) {
		p.failed++
		if p.errors == nil {
			p.errors = map[string]int{}
		}
		p.errors[what]++
	})
}

func at(d []time.Duration, q float64) float64 {
	if len(d) == 0 {
		return 0
	}
	slices.Sort(d)
	return float64(d[int(q*float64(len(d)-1))].Microseconds()) / 1000
}

func (p *period) line() map[string]any {
	return map[string]any{"posted": p.posted, "failed": p.failed, "delivered": p.delivered, "opened": p.read, "uploads": p.uploads, "uploadMB": int(p.megabytes), "postMs": []float64{at(p.post, .5), at(p.post, .99), at(p.post, 1)},
		"arriveMs": []float64{at(p.arrive, .5), at(p.arrive, .99), at(p.arrive, 1)}, "openMs": []float64{at(p.open, .5), at(p.open, .99), at(p.open, 1)}, "uploadMs": []float64{at(p.upload, .5), at(p.upload, 1)}, "errors": p.errors}
}

// ───────── requests

func (p *person) do(method, path string, body, out any) (int, error) {
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, base+"/api/v1"+path, r)
	req.Header.Set("Authorization", "Bearer "+p.Token)
	req.Header.Set("Content-Type", "application/json")
	res, err := hc.Do(req)
	if err != nil {
		problem(method + " " + shape(path) + ": no answer")
		return 0, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if res.StatusCode >= 300 {
		problem(fmt.Sprintf("%s %s: %d", method, shape(path), res.StatusCode))
		return res.StatusCode, fmt.Errorf("%d %s", res.StatusCode, b)
	}
	if out != nil && err == nil {
		err = json.Unmarshal(b, out)
	}
	return res.StatusCode, err
}

var idRe = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f-]{27}|\?.*`)

func shape(path string) string { return idRe.ReplaceAllString(path, "…") }

func (p *person) say(channel, root, body string, files ...string) string {
	cid := fmt.Sprintf("%08x-%04x-4%03x-8%03x-%012x", rand.Uint32(), rand.IntN(1<<16), rand.IntN(1<<12), rand.IntN(1<<12), rand.Uint64()&(1<<48-1))
	in := map[string]any{"body": body, "clientId": cid, "fileIds": append([]string{}, files...)}
	if root != "" {
		in["rootId"] = root
	}
	t := time.Now()
	pmu.Lock()
	sent[cid], waiting[cid] = t, len(played)
	pmu.Unlock()
	var m struct{ ID string }
	if _, err := p.do("POST", "/channels/"+channel+"/messages", in, &m); err != nil {
		pmu.Lock()
		delete(sent, cid)
		delete(waiting, cid)
		pmu.Unlock()
		return ""
	}
	count(func(x *period) { x.posted++; x.post = append(x.post, time.Since(t)) })
	return m.ID
}

func (p *person) typing(channel, root string) {
	d := map[string]any{"channelId": channel, "rootId": nil}
	if root != "" {
		d["rootId"] = root
	}
	b, _ := json.Marshal(map[string]any{"t": "typing", "d": d})
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ws != nil {
		ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		p.ws.Write(ctx, websocket.MessageText, b)
		stop()
	}
}

// listen keeps a socket open, as an open window does, and counts what arrives.
func (p *person) listen(ctx context.Context) {
	since := int64(0)
	for ctx.Err() == nil {
		ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(base, "http")+"/api/v1/ws?since="+fmt.Sprint(since), &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + p.Token}}, CompressionMode: websocket.CompressionContextTakeover})
		if err != nil {
			if ctx.Err() == nil {
				problem("socket: could not connect")
			}
			time.Sleep(time.Second)
			continue
		}
		ws.SetReadLimit(4 << 20)
		p.mu.Lock()
		p.ws = ws
		p.mu.Unlock()
		for {
			_, b, err := ws.Read(ctx)
			if err != nil {
				if ctx.Err() == nil {
					problem("socket: closed")
				}
				break
			}
			var f struct {
				ID int64
				T  string
				D  struct {
					LastID  int64
					Message struct {
						ID, ChannelID, UserID, RootID, ClientID, Body string
						Files                                         []struct{ Name string }
					}
				}
			}
			json.Unmarshal(b, &f)
			since = max(since, f.ID, f.D.LastID)
			if f.T != "message.new" {
				continue
			}
			m := f.D.Message
			pmu.Lock()
			if t, ok := sent[m.ClientID]; ok {
				if seen[m.ClientID] == nil {
					seen[m.ClientID] = map[string]bool{}
				}
				if seen[m.ClientID][p.user] {
					twice++
				} else {
					seen[m.ClientID][p.user] = true
					waiting[m.ClientID]--
					for _, x := range []*period{&now, &all} {
						x.delivered++
						if len(x.arrive) < 3_000_000 {
							x.arrive = append(x.arrive, time.Since(t))
						}
					}
					if waiting[m.ClientID] == 0 {
						delete(waiting, m.ClientID)
						delete(sent, m.ClientID)
						delete(seen, m.ClientID)
					}
				}
			}
			if byID[m.UserID] == nil && p == played[0] && !strings.HasPrefix(names[m.ChannelID], "cluster-") && inbox != nil {
				who := m.UserID
				for n, x := range people {
					if x.ID == m.UserID {
						who = n
					}
				}
				b, _ := json.Marshal(map[string]any{"at": time.Now().Format("15:04:05"), "id": m.ID, "channel": names[m.ChannelID], "root": m.RootID, "from": who, "body": m.Body, "files": m.Files})
				inbox.Write(append(b, '\n'))
			}
			pmu.Unlock()
		}
		p.mu.Lock()
		p.ws = nil
		p.mu.Unlock()
		ws.CloseNow()
	}
}

// ───────── files

func randomBytes(head string, n int) []byte {
	b := make([]byte, n)
	r := rand.New(rand.NewPCG(uint64(n), rand.Uint64()))
	for i := 0; i+8 <= n; i += 8 {
		v := r.Uint64()
		for j := range 8 {
			b[i+j] = byte(v >> (8 * j))
		}
	}
	copy(b, head)
	return b
}

func form(name string, data []byte) ([]byte, string) {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	f, _ := w.CreateFormFile("file", name)
	f.Write(data)
	w.Close()
	return b.Bytes(), w.FormDataContentType()
}

func (p *person) upload(channel, name string, data []byte) string {
	b, kind := form(name, data)
	req, _ := http.NewRequest("POST", base+"/api/v1/files?channelId="+channel, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+p.Token)
	req.Header.Set("Content-Type", kind)
	t := time.Now()
	res, err := hc.Do(req)
	if err != nil {
		problem("upload: no answer")
		return ""
	}
	defer res.Body.Close()
	var f struct{ ID string }
	if json.NewDecoder(res.Body).Decode(&f); res.StatusCode >= 300 {
		problem(fmt.Sprintf("upload: %d", res.StatusCode))
		return ""
	}
	count(func(x *period) {
		x.uploads++
		x.megabytes += float64(len(data)) / 1e6
		x.upload = append(x.upload, time.Since(t))
	})
	return f.ID
}

// breakOff sends half of a file and hangs up.
func (p *person) breakOff(channel string, size int) {
	b, kind := form("cut-off.bin", randomBytes("\x1f\x8b", size))
	r, w := io.Pipe()
	ctx, stop := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", base+"/api/v1/files?channelId="+channel, r)
	req.Header.Set("Authorization", "Bearer "+p.Token)
	req.Header.Set("Content-Type", kind)
	req.ContentLength = int64(len(b))
	go func() {
		w.Write(b[:len(b)/2])
		stop()
		w.CloseWithError(io.ErrUnexpectedEOF)
	}()
	if res, err := hc.Do(req); err == nil {
		res.Body.Close()
	}
	stop()
}

// tooLarge must be refused, quickly and with the reason.
func (p *person) tooLarge(channel string, limit int) string {
	b, kind := form("too-large.bin", make([]byte, limit+2<<20))
	req, _ := http.NewRequest("POST", base+"/api/v1/files?channelId="+channel, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+p.Token)
	req.Header.Set("Content-Type", kind)
	t := time.Now()
	res, err := hc.Do(req)
	if err != nil {
		return "refused by hanging up: " + err.Error()
	}
	defer res.Body.Close()
	x, _ := io.ReadAll(res.Body)
	return fmt.Sprintf("%d in %v: %s", res.StatusCode, time.Since(t).Round(time.Millisecond), x)
}

// ───────── people

func pause(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func between(a, b time.Duration) time.Duration { return a + rand.N(b-a) }

var lineRe = regexp.MustCompile(`^(\+ )?([a-z.]+): (.*)`)

// converse plays one conversation: each person types for about as long as the message takes to write.
func converse(ctx context.Context, text string, pace float64) {
	name, rest, _ := strings.Cut(text, "\n")
	ch := channels[strings.TrimSpace(name)]
	type said struct {
		who          *person
		thread       bool
		body, attach string
		mark         string
	}
	var lines []said
	for _, l := range strings.Split(strings.TrimRight(rest, "\n"), "\n") {
		if m := lineRe.FindStringSubmatch(l); m != nil && people[m[2]] != nil {
			s := said{who: people[m[2]], thread: m[1] != "", body: m[3]}
			for _, t := range []string{"[file]", "[pic]", "[answer]", "[decision]"} {
				if strings.Contains(s.body, t) {
					s.body = strings.TrimSpace(strings.Replace(s.body, t, "", 1))
					if t == "[file]" || t == "[pic]" {
						s.attach = t
					} else {
						s.mark = strings.Trim(t, "[]")
					}
				}
			}
			lines = append(lines, s)
		} else if len(lines) > 0 {
			lines[len(lines)-1].body += "\n" + l
		}
	}
	first := ""
	for _, s := range lines {
		root := ""
		if s.thread {
			root = first
		}
		if !pause(ctx, time.Duration(float64(between(1500*time.Millisecond, 5*time.Second))*pace)) {
			return
		}
		s.who.typing(ch, root)
		if !pause(ctx, time.Duration(float64(min(9*time.Second, time.Duration(len(s.body))*55*time.Millisecond))*pace)) {
			return
		}
		var files []string
		switch s.attach {
		case "[file]":
			files = append(files, s.who.upload(ch, "report-"+time.Now().Format("150405")+".log", logText(200<<10+rand.IntN(3<<20))))
		case "[pic]":
			files = append(files, s.who.upload(ch, "graph-"+time.Now().Format("150405")+".png", graph()))
		}
		files = slices.DeleteFunc(files, func(f string) bool { return f == "" })
		id := s.who.say(ch, root, s.body, files...)
		if first == "" {
			first = id
		}
		if id == "" {
			continue
		}
		if s.mark != "" {
			go func() {
				if pause(ctx, 3*time.Second) {
					s.who.do("PUT", "/messages/"+id+"/mark", map[string]string{"kind": s.mark}, nil)
				}
			}()
		}
		for range rand.IntN(4) {
			go func() {
				who, e := played[rand.IntN(len(played))], []string{"thumbsup", "eyes", "white_check_mark", "tada", "joy"}[rand.IntN(5)]
				if pause(ctx, between(2*time.Second, 14*time.Second)) {
					who.do("PUT", "/messages/"+id+"/reactions/"+e, nil, nil)
				}
			}()
		}
	}
}

var (
	apps  = []string{"payments-api", "search", "checkout", "ingress", "mail-relay", "billing", "portal", "registry", "vault", "etcd", "cert-manager", "grafana"}
	facts = []func() string{
		func() string {
			return fmt.Sprintf("%s: %d of %d pods ready, %d restarts today", pick(apps), 3+rand.IntN(4), 6, rand.IntN(3))
		},
		func() string {
			return fmt.Sprintf("Rolled `%s` to %d.%d.%d. Errors %.2f%%, p99 %d ms.", pick(apps), 1+rand.IntN(8), rand.IntN(30), rand.IntN(9), rand.Float64()/2, 20+rand.IntN(400))
		},
		func() string {
			return fmt.Sprintf("Node worker-%d is at %d%% memory. Moving two pods off it.", 1+rand.IntN(12), 70+rand.IntN(25))
		},
		func() string {
			return fmt.Sprintf("| Check | Result |\n|---|---|\n| %s | %d ms |\n| %s | %d ms |\n| %s | %d ms |", pick(apps), rand.IntN(200), pick(apps), rand.IntN(200), pick(apps), rand.IntN(200))
		},
		func() string {
			return fmt.Sprintf("```\n$ kubectl -n %s get pods\nNAME                     READY   STATUS    RESTARTS   AGE\n%s-7d9f%02x-x2x%d   1/1     Running   %d          %dh\n%s-7d9f%02x-k8s%d   1/1     Running   0          %dh\n```", pick(apps), pick(apps), rand.IntN(256), rand.IntN(9), rand.IntN(4), rand.IntN(90), pick(apps), rand.IntN(256), rand.IntN(9), rand.IntN(90))
		},
		func() string { return "Nothing new here. Checking again in ten minutes." },
		func() string {
			return fmt.Sprintf("Is anyone else seeing slow pulls from the registry? %d seconds for a %d MB image.", 5+rand.IntN(40), 80+rand.IntN(900))
		},
		func() string {
			return fmt.Sprintf("Backup of `%s` finished, %d GB in %d minutes.", pick(apps), 1+rand.IntN(400), 1+rand.IntN(40))
		},
	}
	replies = []string{"On it.", "Same here.", "Looks fine from my side.", "Thanks, that explains it.", "Can you post the logs?", "Fixed.", "Which cluster?", "I'd wait for the next check before we do anything.", "Good catch.", "That one is mine, looking now."}
)

func pick(l []string) string { return l[rand.IntN(len(l))] }

// feed is one busy message with whatever people do around it.
func feed(ctx context.Context) {
	ch := channels[fmt.Sprintf("cluster-%02d", 1+rand.IntN(8))]
	p, body := played[rand.IntN(len(played))], facts[rand.IntN(len(facts))]()
	var files []string
	if n := rand.IntN(100); n < 4 {
		name, data := "node.log", logText(20<<10+rand.IntN(1<<20))
		if n < 2 {
			name, data = "screen.png", graph()
		}
		if id := p.upload(ch, name, data); id != "" {
			files = append(files, id)
		}
	}
	id := p.say(ch, "", body, files...)
	if id == "" {
		return
	}
	other := played[rand.IntN(len(played))]
	switch n := rand.IntN(100); {
	case n < 14:
		if pause(ctx, between(time.Second, 6*time.Second)) {
			other.say(ch, id, pick(replies))
		}
	case n < 26:
		other.do("PUT", "/messages/"+id+"/reactions/"+pick([]string{"thumbsup", "eyes", "white_check_mark"}), nil, nil)
	case n < 30:
		if pause(ctx, 2*time.Second) {
			p.do("PATCH", "/messages/"+id, map[string]string{"body": body + "\n\nUpdate: done."}, nil)
		}
	case n < 32:
		if pause(ctx, 2*time.Second) {
			p.do("DELETE", "/messages/"+id, nil, nil)
		}
	}
}

// wander is what people do between messages: open channels, search, look at threads and catch up.
func wander(ctx context.Context, p *person) {
	var ids []string
	for _, id := range channels {
		ids = append(ids, id)
	}
	for pause(ctx, between(4*time.Second, 14*time.Second)) {
		ch := pick(ids)
		path := "/channels/" + ch + "/messages"
		switch n := rand.IntN(10); {
		case n == 0:
			path = "/search?q=" + url.QueryEscape(pick([]string{"registry", "is:decision", "backup finished", "from:sam ingress", "has:file"}))
		case n == 1:
			path = "/catch-up"
		case n == 2:
			path = "/threads?filter=unread"
		}
		t := time.Now()
		var page struct{ Messages []struct{ Seq int64 } }
		if _, err := p.do("GET", path, nil, &page); err != nil {
			continue
		}
		count(func(x *period) { x.read++; x.open = append(x.open, time.Since(t)) })
		if n := len(page.Messages); n > 0 {
			p.do("POST", "/channels/"+ch+"/read", map[string]any{"seq": max(page.Messages[0].Seq, page.Messages[n-1].Seq)}, nil)
		}
	}
}

func main() {
	file := flag.String("people", "people.json", "who plays, and where")
	flag.StringVar(&base, "url", "http://127.0.0.1:8080", "address of the server")
	minutes := flag.Float64("minutes", 40, "how long")
	plan := flag.String("rates", "2,8,25,60,8,1", "messages a second in the feed channels, for equal parts of the time")
	in, out, stats := flag.String("inbox", "inbox.jsonl", "what others wrote"), flag.String("outbox", "outbox.jsonl", "lines to say"), flag.String("stats", "stats.jsonl", "numbers every 15 seconds")
	limit := flag.Int("limit", 100, "the server's upload limit in MB")
	flag.Parse()
	b, err := os.ReadFile(*file)
	var conf struct {
		Channels map[string]string
		People   map[string]*person
	}
	if err == nil {
		err = json.Unmarshal(b, &conf)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "crowd:", err)
		os.Exit(1)
	}
	people, channels = conf.People, conf.Channels
	for n, id := range channels {
		names[id] = n
	}
	for n, p := range people {
		if p.user = n; p.Group == "lead" || p.Group == "crowd" {
			played = append(played, p)
			byID[p.ID] = p
		}
	}
	inbox, _ = os.OpenFile(*in, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	log, _ := os.OpenFile(*stats, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)

	total := time.Duration(*minutes * float64(time.Minute))
	ctx, stop := context.WithTimeout(context.Background(), total)
	defer stop()
	lctx, hangUp := context.WithCancel(context.Background())
	defer hangUp()
	start := time.Now()
	for _, p := range played {
		go p.listen(lctx)
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(2 * time.Second)
	var wg sync.WaitGroup
	run := func(f func()) { wg.Add(1); go func() { defer wg.Done(); f() }() }
	for _, p := range played {
		run(func() { wander(ctx, p) })
	}

	// The conversations share the time; two or three are under way at any moment.
	talks := strings.Split(talk[strings.Index(talk, "\n= ")+3:], "\n= ")
	gap := (total - 3*time.Minute) / time.Duration(len(talks))
	run(func() {
		for _, t := range talks {
			go converse(ctx, t, 1)
			if !pause(ctx, gap) {
				return
			}
		}
	})

	// The feeds.
	var rates []float64
	for _, r := range strings.Split(*plan, ",") {
		var f float64
		fmt.Sscan(r, &f)
		rates = append(rates, f)
	}
	run(func() {
		gate := make(chan struct{}, 300)
		next := time.Now()
		for ctx.Err() == nil {
			r := rates[min(len(rates)-1, int(float64(time.Since(start))/float64(total)*float64(len(rates))))]
			next = next.Add(time.Duration(float64(time.Second) / r * (0.5 + rand.Float64())))
			if !pause(ctx, time.Until(next)) {
				return
			}
			select {
			case gate <- struct{}{}:
				go func() { feed(ctx); <-gate }()
			default:
				problem("feed: 300 already on their way")
			}
		}
	})

	// Large files, and the things that go wrong with them.
	run(func() {
		sizes, i := []int{10, 25, 50, 95, 25, 50}, 0
		for pause(ctx, between(50*time.Second, 80*time.Second)) {
			p, ch, mb := played[rand.IntN(len(played))], channels[pick([]string{"deployments", "war-room", "cluster-01", "cluster-02"})], sizes[i%len(sizes)]
			switch i++; i % 5 {
			case 2:
				p.breakOff(ch, mb<<20)
				continue
			case 4:
				p.upload(ch, "never-posted.tar.gz", randomBytes("\x1f\x8b\x08", 5<<20)) // chosen, then forgotten
				continue
			}
			t := time.Now()
			if id := p.upload(ch, fmt.Sprintf("support-bundle-%dMB.tar.gz", mb), randomBytes("\x1f\x8b\x08", mb<<20)); id != "" {
				fmt.Printf("%s  %d MB uploaded in %v\n", time.Now().Format("15:04:05"), mb, time.Since(t).Round(time.Millisecond))
				p.say(ch, "", fmt.Sprintf("Support bundle, %d MB. Tell me if it doesn't open.", mb), id)
			}
			if i == 3 {
				fmt.Println("over the limit:", p.tooLarge(ch, *limit<<20))
			}
		}
	})

	// What I am told to say.
	run(func() {
		done := 0
		for pause(ctx, 2*time.Second) {
			f, err := os.Open(*out)
			if err != nil {
				continue
			}
			sc := bufio.NewScanner(f)
			sc.Buffer(nil, 1<<20)
			for n := 0; sc.Scan(); n++ {
				if n < done {
					continue
				}
				done = n + 1
				var l struct{ User, Channel, Root, Body, React string }
				if json.Unmarshal(sc.Bytes(), &l) != nil || people[l.User] == nil {
					continue
				}
				run(func() {
					p, ch := people[l.User], channels[l.Channel]
					if l.React != "" {
						p.do("PUT", "/messages/"+l.Root+"/reactions/"+l.React, nil, nil)
						return
					}
					pause(ctx, between(500*time.Millisecond, 6*time.Second))
					p.typing(ch, l.Root)
					pause(ctx, min(8*time.Second, time.Duration(len(l.Body))*40*time.Millisecond))
					p.say(ch, l.Root, l.Body)
				})
			}
			f.Close()
		}
	})

	report := func(p *period) {
		l := p.line()
		l["at"], l["minute"], l["waiting"] = time.Now().Format("15:04:05"), int(time.Since(start).Minutes()), len(waiting)
		b, _ := json.Marshal(l)
		log.Write(append(b, '\n'))
	}
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-tick.C:
			pmu.Lock()
			report(&now)
			now = period{}
			pmu.Unlock()
		}
	}
	wg.Wait()
	time.Sleep(10 * time.Second)
	pmu.Lock()
	defer pmu.Unlock()
	missing := 0
	for _, n := range waiting {
		missing += n
	}
	l := all.line()
	l["missing"], l["twice"], l["people"], l["took"] = missing, twice, len(played), time.Since(start).Round(time.Second).String()
	b, _ = json.MarshalIndent(l, "", " ")
	fmt.Println(string(b))
}
