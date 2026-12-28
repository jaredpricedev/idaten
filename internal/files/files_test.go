package files

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"muster/internal/core"
	"muster/internal/core/coretest"
)

func setup(t *testing.T) (*coretest.Env, *service) {
	var s *service
	e := coretest.New(t, func(a *core.App) {
		a.Cfg.MaxUploadBytes = 2 << 20
		b, err := newDisk(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		a.Blobs = b
		Register(a)
		s = &service{a}
	})
	return e, s
}

func post(e *coretest.Env, u *core.User, path, filename string, data []byte, fields map[string]string, out any) int {
	e.T.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	p, _ := w.CreateFormFile("file", filename)
	p.Write(data)
	for k, v := range fields {
		w.WriteField(k, v)
	}
	w.Close()
	req, _ := http.NewRequest("POST", e.Srv.URL+"/api/v1"+path, &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("X-Test-User", u.ID.String())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.T.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if out != nil && res.StatusCode == 200 {
		if err := json.Unmarshal(b, out); err != nil {
			e.T.Fatal(err)
		}
	}
	return res.StatusCode
}

func get(e *coretest.Env, u *core.User, path string, hdr ...string) (*http.Response, []byte) {
	e.T.Helper()
	req, _ := http.NewRequest("GET", e.Srv.URL+"/api/v1"+path, nil)
	req.Header.Set("X-Test-User", u.ID.String())
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.T.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, b
}

func pngBytes(w, h int) []byte {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range m.Pix {
		m.Pix[i] = 200
	}
	var b bytes.Buffer
	png.Encode(&b, m)
	return b.Bytes()
}

// gpsJPEG is a 60×40 photo tagged "rotate 90°" with a marker standing in for its location.
func gpsJPEG() []byte {
	m := image.NewRGBA(image.Rect(0, 0, 60, 40))
	for x := range 30 {
		for y := range 40 {
			m.Set(x, y, color.RGBA{255, 0, 0, 255})
		}
	}
	var b bytes.Buffer
	jpeg.Encode(&b, m, nil)
	tiff := []byte("MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x06\x00\x00\x00\x00\x00\x00GPS-SECRET")
	seg := append([]byte("Exif\x00\x00"), tiff...)
	out := []byte{0xff, 0xd8, 0xff, 0xe1}
	out = binary.BigEndian.AppendUint16(out, uint16(len(seg)+2))
	out = append(out, seg...)
	return append(out, b.Bytes()[2:]...)
}

func TestUploadAndAccess(t *testing.T) {
	e, s := setup(t)
	alice, bob, eve := e.User("alice"), e.User("bob"), e.User("eve")
	team := e.Team("ops", alice, bob, eve)
	ch := e.Channel(team, "private", "secret", alice, bob)
	up := "/files?channelId=" + ch.String()

	if st := post(e, eve, up, "a.txt", []byte("hi"), nil, nil); st != 404 {
		t.Fatalf("outsider upload: %d", st)
	}
	if st := post(e, alice, up, "big.bin", make([]byte, 2<<20+1), nil, nil); st != 413 {
		t.Fatalf("too large: %d", st)
	}
	var f core.File
	if st := post(e, alice, up, "../../x/pic.png", pngBytes(900, 300), nil, &f); st != 200 {
		t.Fatal(st)
	}
	if f.Name != "pic.png" || f.Mime != "image/png" || *f.Width != 900 || !f.HasThumb {
		t.Fatalf("%+v", f)
	}
	path := "/files/" + f.ID.String()

	// Unattached: only the uploader.
	if res, _ := get(e, bob, path); res.StatusCode != 404 {
		t.Fatalf("member read unattached file: %d", res.StatusCode)
	}
	res, body := get(e, alice, path)
	if res.StatusCode != 200 || !bytes.Equal(body, pngBytes(900, 300)) || !strings.HasPrefix(res.Header.Get("Content-Disposition"), "inline") ||
		res.Header.Get("Content-Security-Policy") != "sandbox; default-src 'none'" || res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("%d %v", res.StatusCode, res.Header)
	}
	res, body = get(e, alice, path+"/thumb")
	if m, _, err := image.Decode(bytes.NewReader(body)); err != nil || m.Bounds().Dx() != 480 || m.Bounds().Dy() != 160 {
		t.Fatalf("thumb %d %v", res.StatusCode, err)
	}
	if res, body = get(e, alice, path, "Range", "bytes=1-3"); res.StatusCode != 206 || string(body) != "PNG" {
		t.Fatalf("range: %d %q", res.StatusCode, body)
	}

	// Attached: follows the channel.
	msg := core.NewID()
	e.Exec(`INSERT INTO messages(id,seq,channel_id,user_id,body) VALUES($1,nextval('message_seq'),$2,$3,'x')`, msg, ch, alice.ID)
	e.Exec(`UPDATE files SET message_id=$1 WHERE id=$2`, msg, f.ID)
	status := func(u *core.User) int { r, _ := get(e, u, path); return r.StatusCode }
	if status(bob) != 200 || status(eve) != 404 {
		t.Fatal("channel access not followed")
	}
	e.Exec(`UPDATE messages SET burn_seconds=60 WHERE id=$1`, msg)
	if status(bob) != 404 || status(alice) != 200 {
		t.Fatal("burn-on-read file shown before reveal")
	}
	e.Exec(`INSERT INTO burn_reveals(message_id,user_id) VALUES($1,$2)`, msg, bob.ID)
	if status(bob) != 200 {
		t.Fatal("revealed reader refused")
	}
	e.Exec(`UPDATE burn_reveals SET revealed_at=now()-interval '2 minutes'`)
	if status(bob) != 404 {
		t.Fatal("burned file still served")
	}
	e.Exec(`UPDATE messages SET burn_seconds=NULL, deleted_at=now() WHERE id=$1`, msg)
	if status(alice) != 404 {
		t.Fatal("file of a deleted message served")
	}

	// Types that could run script always download, whatever they are named.
	for name, data := range map[string]string{
		"a.png":  `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`,
		"b.txt":  `<!DOCTYPE html><script>alert(1)</script>`,
		"c.html": `plain words`,
		"d.svg":  `<?xml version="1.0"?><!-- ` + strings.Repeat("x", 600) + ` --><svg/>`,
	} {
		var g core.File
		if st := post(e, alice, up, name, []byte(data), nil, &g); st != 200 {
			t.Fatal(name, st)
		}
		res, _ := get(e, alice, "/files/"+g.ID.String())
		if !strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment") {
			t.Errorf("%s served inline as %s", name, res.Header.Get("Content-Type"))
		}
	}

	// Cleanup: old unattached uploads go, referenced ones stay.
	var lost, kept core.File
	post(e, alice, up, "lost.txt", []byte("lost"), nil, &lost)
	post(e, alice, up, "kept.txt", []byte("kept"), nil, &kept)
	e.Exec(`INSERT INTO scheduled_messages(id,user_id,channel_id,body,file_ids,send_at) VALUES($1,$2,$3,'later',ARRAY[$4::uuid],now()+interval '3 days')`, core.NewID(), alice.ID, ch, kept.ID)
	e.Exec(`UPDATE files SET created_at=now()-interval '25 hours'`)
	var key string
	e.App.DB.QueryRow(context.Background(), `SELECT storage_key FROM files WHERE id=$1`, lost.ID).Scan(&key)
	if err := s.cleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := e.App.Blobs.Get(context.Background(), key, ""); err == nil {
		t.Error("orphan blob kept")
	}
	if r, _ := get(e, alice, "/files/"+kept.ID.String()); r.StatusCode != 200 {
		t.Error("a scheduled message's file was removed")
	}
	if r, _ := get(e, alice, path+"/thumb"); r.StatusCode != 404 {
		t.Error("deleted message thumb")
	}
}

func TestAvatarAndEmoji(t *testing.T) {
	e, _ := setup(t)
	alice, bob := e.User("alice"), e.User("bob")
	if r, _ := get(e, bob, "/users/"+alice.ID.String()+"/avatar"); r.StatusCode != 404 {
		t.Fatal(r.StatusCode)
	}
	if st := post(e, alice, "/me/avatar", "a.txt", []byte("no"), nil, nil); st != 422 {
		t.Fatal("text accepted as avatar", st)
	}
	// A header claiming 100000×100000 must be refused before decoding.
	bomb := pngBytes(1, 1)
	binary.BigEndian.PutUint32(bomb[16:], 100000)
	binary.BigEndian.PutUint32(bomb[20:], 100000)
	binary.BigEndian.PutUint32(bomb[29:], crc32.ChecksumIEEE(bomb[12:29]))
	if st := post(e, alice, "/me/avatar", "b.png", bomb, nil, nil); st != 422 {
		t.Fatal("decompression bomb", st)
	}
	var first, second core.File
	post(e, alice, "/me/avatar", "me.jpg", gpsJPEG(), nil, &first)
	res, body := get(e, bob, "/users/"+alice.ID.String()+"/avatar?v="+first.ID.String())
	if res.StatusCode != 200 || bytes.Contains(body, []byte("GPS-SECRET")) || !strings.Contains(res.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("%d %v", res.StatusCode, res.Header)
	}
	m, _, err := image.Decode(bytes.NewReader(body))
	if err != nil || m.Bounds().Dx() != 256 || m.Bounds().Dy() != 256 {
		t.Fatal(err)
	}
	// Orientation 6 turns the red left half into the top half.
	if r, _, b, _ := m.At(128, 20).RGBA(); r < 0x8000 || b > 0x8000 {
		t.Error("top should be red after rotation")
	}
	if _, _, b, _ := m.At(128, 235).RGBA(); b > 0x4000 {
		t.Error("bottom should be black after rotation")
	}
	if st := post(e, alice, "/me/avatar", "me.png", pngBytes(50, 50), nil, &second); st != 200 {
		t.Fatal(st)
	}
	var live, events int
	e.App.DB.QueryRow(context.Background(), `SELECT count(*) FROM files WHERE purpose='avatar' AND deleted_at IS NULL`).Scan(&live)
	e.App.DB.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE type='user.updated'`).Scan(&events)
	if live != 1 || events != 2 {
		t.Fatal(live, events)
	}

	png := pngBytes(20, 20)
	if st := post(e, alice, "/emoji", "p.png", png, map[string]string{"name": "Bad Name"}, nil); st != 422 {
		t.Fatal(st)
	}
	if st := post(e, alice, "/emoji", "p.png", png, map[string]string{"name": "party"}, nil); st != 200 {
		t.Fatal(st)
	}
	if st := post(e, bob, "/emoji", "p.png", png, map[string]string{"name": "party"}, nil); st != 409 {
		t.Fatal("duplicate", st)
	}
	if st := post(e, alice, "/emoji", "p.png", make([]byte, maxEmojiBytes+1), map[string]string{"name": "huge"}, nil); st != 413 {
		t.Fatal("size", st)
	}
	if r, b := get(e, bob, "/emoji/party"); r.StatusCode != 200 || !bytes.Equal(b, png) {
		t.Fatal(r.StatusCode)
	}
	e.Must(403, bob, "DELETE", "/emoji/party", nil, nil)
	e.Must(204, alice, "DELETE", "/emoji/party", nil, nil)
	e.Must(404, alice, "DELETE", "/emoji/party", nil, nil)
}
