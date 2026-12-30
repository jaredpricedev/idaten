package files

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"idaten/internal/core"
)

func serverTiming(t *testing.T, h string) map[string]float64 {
	t.Helper()
	out := map[string]float64{}
	for _, part := range strings.Split(h, ", ") {
		name, dur, ok := strings.Cut(part, ";dur=")
		v, err := strconv.ParseFloat(dur, 64)
		if !ok || err != nil || len(dur)-strings.IndexByte(dur, '.') != 2 {
			t.Fatalf("Server-Timing = %q", h)
		}
		out[name] = v
	}
	for _, name := range []string{"receive", "store", "preview", "total"} {
		if _, ok := out[name]; !ok {
			t.Fatalf("Server-Timing lacks %s: %q", name, h)
		}
	}
	return out
}

// slowUpload sends a multipart body in two halves with a pause between them, as a slow network does.
func slowUpload(t *testing.T, url string, u *core.User, fields map[string]string, data []byte, pause time.Duration) map[string]float64 {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		w.WriteField(k, v)
	}
	p, _ := w.CreateFormFile("file", "a.png")
	p.Write(data)
	w.Close()
	body := buf.Bytes()
	r, send := io.Pipe()
	go func() {
		send.Write(body[:len(body)/2])
		time.Sleep(pause)
		send.Write(body[len(body)/2:])
		send.Close()
	}()
	req, _ := http.NewRequest("POST", url, r)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("X-Test-User", u.ID.String())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("%d %s", res.StatusCode, b)
	}
	return serverTiming(t, res.Header.Get("Server-Timing"))
}

func TestASlowClientShowsUnderReceive(t *testing.T) {
	e, _ := setup(t)
	alice := e.User("alice")
	ch := e.Channel(e.Team("ops", alice), "public", "c", alice)
	const pause = 1500 * time.Millisecond
	for _, c := range []struct {
		path   string
		fields map[string]string
		drawn  bool
	}{
		{"/files?channelId=" + ch.String(), nil, true},
		{"/me/avatar", nil, true},
		{"/emoji", map[string]string{"name": "slow"}, false},
	} {
		got := slowUpload(t, e.Srv.URL+"/api/v1"+c.path, alice, c.fields, pngBytes(300, 200), pause)
		// The server waited through the pause, and none of that wait is counted as its own work.
		ms := float64(pause / time.Millisecond)
		if got["receive"] < ms*0.9 || got["store"] > ms/2 || got["preview"] > ms/2 {
			t.Errorf("%s: %v", c.path, got)
		}
		if got["store"] <= 0 || (c.drawn && got["preview"] <= 0) || got["total"] < got["receive"]+got["store"]+got["preview"]-0.2 {
			t.Errorf("%s: the parts do not add up: %v", c.path, got)
		}
	}
}
