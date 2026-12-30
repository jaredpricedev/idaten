package chat

import (
	"testing"
	"time"

	"muster/internal/core"
)

// A quiet channel beside a busy one: whatever is asked about the quiet one reads its own messages and not everybody's.
// PostgreSQL would rather walk through all messages by their number, newest first, and stop at the first that fits. In
// a quiet channel nothing fits, and the walk is as long as the history of the server.
func TestQuietChannelsReadOnlyTheirOwnMessages(t *testing.T) {
	w := newWorld(t)
	registerPeople(w.App)
	q := w.send(w.bob, w.town, "a question nobody was in a hurry about")
	w.send(w.alice, w.town, "an answer", m{"rootId": q.ID})
	d := w.send(w.bob, w.town, "we keep it")
	w.Must(200, w.bob, "PUT", "/messages/"+d.ID.String()+"/mark", m{"kind": "decision"}, nil)
	w.Exec(`INSERT INTO messages(id,seq,channel_id,user_id,body) SELECT gen_random_uuid(),nextval('message_seq'),$1,$2,'busy '||g FROM generate_series(1,20000) g`, w.secret, w.alice.ID)
	w.Exec(`UPDATE channels SET last_seq=(SELECT max(seq) FROM messages) WHERE id=$1`, w.secret)
	w.Exec(`ANALYZE messages`)
	w.Exec(`ANALYZE message_changes`)

	read := func() int { // rows found through the index on seq alone, and rows of whole-table scans
		return w.count(`SELECT (SELECT idx_tup_read FROM pg_stat_user_indexes WHERE indexrelname='messages_seq_key')+(SELECT seq_tup_read FROM pg_stat_user_tables WHERE relname='messages')`)
	}
	settled := func() (n int) { // sessions report what they read when they have been idle for a moment
		for last := -1; n != last; time.Sleep(1200 * time.Millisecond) {
			last, n = n, read()
		}
		return
	}
	town, seq := "/channels/"+w.town.String(), itoa(q.Seq)
	paths := map[string]*core.User{"/catch-up": w.carol, "/bootstrap": w.carol, "/threads?filter=all": w.bob, "/messages/" + q.ID.String() + "/thread": w.carol}
	for _, p := range []string{"/messages", "/messages?after=" + seq, "/messages?before=" + itoa(d.Seq), "/messages?around=" + seq, "/changes?after=" + itoa(q.Seq-1), "/marks", "/edits"} {
		paths[town+p] = w.carol
	}
	reads := func(path string, who *core.User) {
		for range 8 { // after the fifth, PostgreSQL may keep one plan for every channel
			w.Must(200, who, "GET", path, nil, nil)
		}
	}
	before := settled()
	for path, who := range paths {
		reads(path, who)
	}
	if settled()-before < 2000 {
		return
	}
	for path, who := range paths { // which one was it?
		before := settled()
		reads(path, who)
		t.Errorf("GET %s read %d rows it did not need, in 8 calls", path, settled()-before)
	}
}
