package collab_test

import (
	"encoding/base64"
	"testing"
)

func TestPageUpdatesAreBounded(t *testing.T) {
	f := setup(t)
	p := f.page(f.ann, f.private, map[string]any{"title": "big"})
	body := map[string]any{"update": base64.StdEncoding.EncodeToString(make([]byte, 512<<10))}
	got := 0
	for range 40 {
		if got = f.Do(f.ann, "POST", "/pages/"+p.ID+"/updates", body, nil); got != 200 {
			break
		}
	}
	if got != 409 {
		t.Fatalf("20 MB of updates ended with %d", got)
	}
	s, _ := f.state(p.ID, 0)
	f.Must(204, f.ann, "POST", "/pages/"+p.ID+"/compact", map[string]any{"state": "eA==", "upTo": s.LastID}, nil)
	f.Must(200, f.ann, "POST", "/pages/"+p.ID+"/updates", body, nil)
}
