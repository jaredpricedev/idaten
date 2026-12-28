package chat

import (
	"testing"

	"muster/internal/core"
)

// Undo puts back exactly what one call cleared: not earlier clears, and nothing of anybody else's.
func TestCatchUpUndo(t *testing.T) {
	w := newMsgWorld(t)
	list := func(u *core.User) (ids []core.ID) {
		var cu struct {
			Items []struct{ Message core.Message }
		}
		w.Must(200, u, "GET", "/catch-up", nil, &cu)
		for _, i := range cu.Items {
			ids = append(ids, i.Message.ID)
		}
		return ids
	}
	earlier := w.send(w.alice, w.town, "@carol @bob one")
	w.Must(204, w.carol, "POST", "/catch-up/done", m{"messageIds": []core.ID{earlier.ID}}, nil)
	a, b := w.send(w.alice, w.town, "@carol @bob two"), w.send(w.alice, w.town, "@carol @bob three")
	w.Must(204, w.carol, "POST", "/catch-up/done", m{"messageIds": []core.ID{a.ID, b.ID}}, nil)
	w.Must(204, w.bob, "POST", "/catch-up/done", m{"messageIds": []core.ID{a.ID}}, nil)
	if got := list(w.carol); len(got) != 0 {
		t.Fatalf("after clearing: %v", got)
	}
	w.Must(204, w.carol, "POST", "/catch-up/done", m{"messageIds": []core.ID{a.ID, b.ID}, "undo": true}, nil)
	if got := list(w.carol); len(got) != 2 || got[0] != b.ID || got[1] != a.ID {
		t.Fatalf("after undo: %v, want the two cleared last", got)
	}
	if got := list(w.bob); len(got) != 2 {
		t.Fatalf("someone else's list changed: %v", got)
	}
	if n := w.count(`SELECT mention_count FROM channel_members WHERE channel_id=$1 AND user_id=$2`, w.town, w.carol.ID); n != 2 {
		t.Fatalf("badge after undo: %d", n)
	}
}
