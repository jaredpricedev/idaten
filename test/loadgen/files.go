package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"math/rand/v2"
	"mime/multipart"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"muster/internal/core"
)

// A sample is one attachment. The mix is what people post in an operations chat: mostly screenshots, some photos, logs
// and documents, and now and then something big.
type sample struct {
	kind, name string
	data       []byte
	sum        string
	picture    bool
}

type sentFile struct {
	id     string
	s      *sample
	token  string
	base   int
	posted bool
}

var fs struct {
	sync.Mutex
	upload map[string][]time.Duration
	files  []sentFile
	open   []time.Duration
}

func samples() []*sample {
	r := rand.New(rand.NewPCG(1, 2))
	var out []*sample
	add := func(weight int, kind, name string, data []byte, picture bool) {
		sum := sha256.Sum256(data)
		s := &sample{kind, name, data, hex.EncodeToString(sum[:]), picture}
		for range weight {
			out = append(out, s)
		}
	}
	encode := func(img image.Image, asPNG bool) []byte {
		var b bytes.Buffer
		if asPNG {
			png.Encode(&b, img)
		} else {
			jpeg.Encode(&b, img, &jpeg.Options{Quality: 85})
		}
		return b.Bytes()
	}
	for i := range 5 { // a terminal window: flat ground, many small bright marks
		img := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
		for p := range 1920 * 1080 {
			img.Set(p%1920, p/1920, color.RGBA{18, 24, 32, 255})
		}
		for y := 12; y < 1060; y += 18 {
			for x := 12; x < 200+r.IntN(1600); x += 9 {
				for q := range 60 {
					if r.IntN(3) == 0 {
						img.Set(x+q%6, y+q/6, color.RGBA{uint8(120 + r.IntN(130)), 220, uint8(160 + 10*i), 255})
					}
				}
			}
		}
		add(11, "screenshot", fmt.Sprintf("screenshot-%d.png", i+1), encode(img, true), true)
	}
	for i := range 3 { // a phone photo: smooth shapes with sensor noise
		img := image.NewRGBA(image.Rect(0, 0, 3024, 2016))
		for y := range 2016 {
			for x := range 3024 {
				n := r.IntN(22)
				img.Set(x, y, color.RGBA{uint8(60 + x/18 + n), uint8(70 + y/14 + n), uint8(90 + (x+y)/40 + n + 10*i), 255})
			}
		}
		add(5, "photo", fmt.Sprintf("rack-%d.jpg", i+1), encode(img, false), true)
	}
	for i, size := range []int{40 << 10, 400 << 10, 2 << 20} {
		var b bytes.Buffer
		for n := 0; b.Len() < size; n++ {
			fmt.Fprintf(&b, "2026-12-29T05:%02d:%02d.%03dZ level=info node=cp-%d msg=\"reconcile done\" took=%dms revision=%x\n", n/60%60, n%60, r.IntN(1000), r.IntN(9), r.IntN(900), r.Uint64())
		}
		add(6, "log", fmt.Sprintf("kubelet-%d.log", i+1), b.Bytes(), false)
	}
	noise := func(head string, size int) []byte {
		b := make([]byte, size)
		for i := range b {
			b[i] = byte(r.Uint32())
		}
		copy(b, head)
		return b
	}
	add(9, "document", "change-plan.pdf", noise("%PDF-1.7\n", 1500<<10), false)
	add(3, "bundle", "support-bundle.tar.gz", noise("\x1f\x8b\x08", 12<<20), false)
	return out
}

// attach uploads one file as the sender and returns its id, or "" when it failed for good.
func attach(hc *http.Client, from *client, ch core.ID, s *sample) string {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	p, _ := w.CreateFormFile("file", s.name)
	p.Write(s.data)
	w.Close()
	t0 := time.Now()
	for attempt := range 5 {
		req, _ := http.NewRequest("POST", urls[(from.base+attempt)%len(urls)]+"/api/v1/files?channelId="+ch.String(), bytes.NewReader(body.Bytes()))
		req.Header.Set("Authorization", "Bearer "+from.token)
		req.Header.Set("Content-Type", w.FormDataContentType())
		res, err := hc.Do(req)
		if err != nil {
			time.Sleep(300 * time.Millisecond)
			continue
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		var f struct{ ID string }
		if res.StatusCode < 300 && json.Unmarshal(b, &f) == nil && f.ID != "" {
			fs.Lock()
			fs.upload[s.kind] = append(fs.upload[s.kind], time.Since(t0))
			fs.Unlock()
			return f.ID
		}
		if st.postFail.Load() == 0 {
			fmt.Println("first failed upload:", res.Status, string(b))
		}
		if res.StatusCode < 500 {
			break
		}
	}
	return ""
}

// browse opens channels the way a person would while the load runs, until stop closes.
func browse(hc *http.Client, clients []*client, chans []*channel, stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case <-time.After(200 * time.Millisecond):
		}
		c := clients[rand.IntN(len(clients))]
		t0 := time.Now()
		if code, _, err := get(hc, c.token, urls[c.base%len(urls)]+"/api/v1/channels/"+chans[c.channel].id.String()+"/messages", nil); err == nil && code == 200 {
			fs.Lock()
			fs.open = append(fs.open, time.Since(t0))
			fs.Unlock()
		}
	}
}

func get(hc *http.Client, token, url string, into io.Writer) (int, int64, error) {
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := hc.Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer res.Body.Close()
	if into == nil {
		into = io.Discard
	}
	n, err := io.Copy(into, res.Body)
	return res.StatusCode, n, err
}

// verify downloads every posted file and compares it with what was sent, and opens every picture's preview.
func verify(hc *http.Client) error {
	var bad, noThumb, bytes atomic.Int64
	var full, small []time.Duration
	var mu sync.Mutex
	var wg sync.WaitGroup
	gate := make(chan struct{}, 32)
	t0 := time.Now()
	for _, f := range fs.files {
		if !f.posted {
			continue
		}
		wg.Add(1)
		gate <- struct{}{}
		go func() {
			defer func() { <-gate; wg.Done() }()
			h := sha256.New()
			t := time.Now()
			code, n, err := get(hc, f.token, urls[f.base%len(urls)]+"/api/v1/files/"+f.id, h)
			d := time.Since(t)
			bytes.Add(n)
			if err != nil || code != 200 || hex.EncodeToString(h.Sum(nil)) != f.s.sum {
				if bad.Add(1) == 1 {
					fmt.Println("first file that came back different:", f.s.name, code, n, "bytes, sent", len(f.s.data), err)
				}
			}
			var dt time.Duration
			if f.s.picture {
				t = time.Now()
				if code, _, err := get(hc, f.token, urls[f.base%len(urls)]+"/api/v1/files/"+f.id+"/thumb", nil); err != nil || code != 200 {
					noThumb.Add(1)
				}
				dt = time.Since(t)
			}
			mu.Lock()
			full = append(full, d)
			if dt > 0 {
				small = append(small, dt)
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	took := time.Since(t0)
	fmt.Printf("checked %d files in %v (%.0f MB/s): %d came back different, %d pictures without a preview\n", len(full), took.Round(time.Millisecond), float64(bytes.Load())/1e6/took.Seconds(), bad.Load(), noThumb.Load())
	fmt.Printf("download:                                     %s\n", percentiles(full))
	fmt.Printf("preview:                                      %s\n", percentiles(small))
	if bad.Load()+noThumb.Load() > 0 {
		return fmt.Errorf("files were not clean")
	}
	return nil
}

func reportFiles() {
	var all int64
	n := 0
	for _, f := range fs.files {
		if f.posted {
			all += int64(len(f.s.data))
			n++
		}
	}
	fmt.Printf("attachments: %d files, %.1f GB\n", n, float64(all)/1e9)
	for _, k := range []string{"screenshot", "photo", "log", "document", "bundle"} {
		fmt.Printf("  upload %-11s %5d  %s\n", k, len(fs.upload[k]), percentiles(fs.upload[k]))
	}
	fmt.Printf("opening a channel meanwhile (%d times): %s\n", len(fs.open), percentiles(fs.open))
}
