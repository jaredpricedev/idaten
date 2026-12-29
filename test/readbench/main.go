// Command readbench is a TEST TOOL. It signs in to a running server as one person and times the requests the interface
// makes most: opening the app, a channel, a thread, Catch up and search. Use it before and after a change, on the same
// machine and the same data.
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
		{"list of threads", func(int) string { return "/threads?filter=all&limit=30" }},
		{"search", func(i int) string {
			return "/search?q=" + url.QueryEscape(words[i%len(words)])
		}},
		{"browse channels", func(int) string { return "/teams/" + boot.Channels[len(boot.Channels)/2].TeamID + "/channels?limit=50" }},
	} {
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
		slices.Sort(took)
		at := func(p float64) float64 { return float64(took[int(p*float64(len(took)-1))].Microseconds()) / 1000 }
		fmt.Printf("%-16s p50 %7.1f ms   p95 %7.1f ms   p99 %7.1f ms   %4d KB\n", t.name, at(.5), at(.95), at(.99), size / *n / 1024)
	}
}
