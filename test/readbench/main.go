// Command readbench is a TEST TOOL. It signs in to a running server as one person and times the requests the interface
// makes most: opening the app, a channel, a thread, Catch up and search. With -write it also posts, replies, reacts and
// edits, so use a throwaway database for that. Use it before and after a change, on the same machine and the same data.
//
//	READBENCH_PASSWORD=… go run ./test/readbench -url http://127.0.0.1:8080 -user alice
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"slices"
	"time"
)

var (
	base = flag.String("url", "http://127.0.0.1:8080", "server under test")
	user = flag.String("user", "", "who to sign in as (local login)")
	n    = flag.Int("n", 200, "requests of each kind")
	wr   = flag.Bool("write", false, "also time posting, replying, reacting and editing (leaves its messages behind)")
	chg  = flag.Bool("changes", true, "also time the list of changes (a server from before it has none)")
	hc   = &http.Client{}
)

func call(method, path string, body, out any) (time.Duration, int) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, *base+"/api/v1"+path, rd)
	check(err)
	req.Header.Set("Content-Type", "application/json")
	t := time.Now()
	res, err := hc.Do(req)
	check(err)
	b, err := io.ReadAll(res.Body)
	took := time.Since(t)
	check(err)
	res.Body.Close()
	if res.StatusCode == 429 { // the server limits how much one person does in a minute
		time.Sleep(2 * time.Second)
		return call(method, path, body, out)
	}
	if res.StatusCode >= 300 {
		check(fmt.Errorf("%s %s: %d %.200s", method, path, res.StatusCode, b))
	}
	if out != nil {
		check(json.Unmarshal(b, out))
	}
	return took, len(b)
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "readbench:", err)
		os.Exit(1)
	}
}

func main() {
	flag.Parse()
	hc.Jar, _ = cookiejar.New(nil)
	call("POST", "/auth/local", map[string]string{"username": *user, "password": os.Getenv("READBENCH_PASSWORD")}, nil)
	var boot struct {
		Channels []struct {
			ID      string `json:"id"`
			LastSeq int64  `json:"lastSeq"`
			TeamID  string `json:"teamId"`
		} `json:"channels"`
	}
	call("GET", "/bootstrap", nil, &boot)
	var threads struct {
		Items []struct {
			Root struct {
				ID string `json:"id"`
			} `json:"root"`
		} `json:"items"`
	}
	call("GET", "/threads?filter=all&limit=30", nil, &threads)
	if len(boot.Channels) == 0 || len(threads.Items) == 0 {
		check(fmt.Errorf("this person needs channels and followed threads"))
	}
	var now struct {
		Next int64 `json:"next"`
	}
	if *chg {
		call("GET", "/channels/"+boot.Channels[0].ID+"/changes", nil, &now)
	}
	ch := func(i int) string { return boot.Channels[i%len(boot.Channels)].ID }
	words := []string{"certificate", "etcd compaction", `"pull secret"`, "quota in:chan-7", "snapshot from:user12", "upgrade"}
	for _, t := range []struct {
		name string
		path func(i int) string
	}{
		{"open the app", func(int) string { return "/bootstrap" }},
		{"open a channel", func(i int) string { return "/channels/" + ch(i) + "/messages?limit=50" }},
		{"scroll back", func(i int) string {
			return fmt.Sprintf("/channels/%s/messages?limit=50&before=%d", ch(i), boot.Channels[i%len(boot.Channels)].LastSeq*3/4)
		}},
		{"open a thread", func(i int) string {
			return "/messages/" + threads.Items[i%len(threads.Items)].Root.ID + "/thread?limit=200"
		}},
		{"catch up", func(int) string { return "/catch-up" }},
		{"what changed", func(i int) string {
			return fmt.Sprintf("/channels/%s/changes?after=%d", ch(i), now.Next-2000)
		}},
		{"list of threads", func(int) string { return "/threads?filter=all&limit=30" }},
		{"search", func(i int) string {
			return "/search?q=" + url.QueryEscape(words[i%len(words)])
		}},
		{"browse channels", func(int) string { return "/teams/" + boot.Channels[len(boot.Channels)/2].TeamID + "/channels?limit=50" }},
	} {
		if t.name == "what changed" && !*chg {
			continue
		}
		var took []time.Duration
		size := 0
		for i := range *n + 10 {
			if t.name == "search" { // the server limits how often one person may search
				time.Sleep(600 * time.Millisecond)
			}
			d, b := call("GET", t.path(i), nil, nil)
			if i >= 10 { // the first few fill caches
				took, size = append(took, d), size+b
			}
		}
		report(t.name, took, size)
	}
	if !*wr {
		return
	}
	var post, reply, react, edit []time.Duration
	for i := range *n + 10 {
		var m struct {
			ID string `json:"id"`
		}
		p, _ := call("POST", "/channels/"+ch(i)+"/messages", map[string]any{"body": fmt.Sprintf("A message of ordinary length, number %d, about a node that is not ready.", i)}, &m)
		r, _ := call("POST", "/channels/"+ch(i)+"/messages", map[string]any{"body": "And a reply to it.", "rootId": m.ID}, nil)
		k, _ := call("PUT", "/messages/"+m.ID+"/reactions/eyes", nil, nil)
		e, _ := call("PATCH", "/messages/"+m.ID, map[string]any{"body": "The same message with another text."}, nil)
		if i >= 10 {
			post, reply, react, edit = append(post, p), append(reply, r), append(react, k), append(edit, e)
		}
	}
	report("post", post, 0)
	report("reply", reply, 0)
	report("react", react, 0)
	report("edit", edit, 0)
}

func report(name string, took []time.Duration, size int) {
	slices.Sort(took)
	at := func(p float64) float64 { return float64(took[int(p*float64(len(took)-1))].Microseconds()) / 1000 }
	fmt.Printf("%-16s p50 %7.2f ms   p95 %7.2f ms   p99 %7.2f ms   %4d KB\n", name, at(.5), at(.95), at(.99), size/len(took)/1024)
}
