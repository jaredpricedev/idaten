package chat

import (
	"testing"
	"time"

	"idaten/internal/core"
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

// Somebody follows, saved and was mentioned in a few hundred old messages, and today in a new one. Looking those up means
// a few hundred reads. PostgreSQL may prefer to walk through all messages in the order of their ids: by its statistics
// the last one it needs is old, so it expects to stop early, and then today's takes it to the very end. It does this in
// the first calls of a connection only, which makes it easy to miss.
func TestOldReferencesAreLookedUpOneByOne(t *testing.T) {
	w := newWorld(t)
	registerPeople(w.App)
	const id = `(lpad(to_hex(g),12,'0')||'70008000000000000000')::uuid` // ordered by age, as the ids of the server are
	add := `INSERT INTO messages(id,seq,channel_id,user_id,body,reply_count,last_reply_at) SELECT ` + id + `,nextval('message_seq'),$1,$2,'m '||g,$3,now() FROM generate_series($4::int,$5::int) g`
	w.Exec(add, w.town, w.alice.ID, 1, 1, 300)
	w.Exec(add, w.town, w.alice.ID, 0, 301, 15000)
	w.Exec(`UPDATE channels SET last_seq=(SELECT max(seq) FROM messages) WHERE id=$1`, w.town)
	w.Exec(`INSERT INTO threads_followed(root_id,user_id,following) SELECT `+id+`,$1,true FROM generate_series(1,300) g`, w.bob.ID)
	w.Exec(`UPDATE threads_followed SET last_reply_seq=1000000+(SELECT seq FROM messages WHERE id=root_id)`)
	w.Exec(`INSERT INTO saved_messages(message_id,user_id,remind_at) SELECT `+id+`,$1,now()-interval '1 hour' FROM generate_series(1,300) g`, w.bob.ID)
	w.Exec(`INSERT INTO mentions(message_id,user_id,seq,reason) SELECT id,$1,seq,'direct' FROM messages WHERE reply_count=1`, w.bob.ID)
	w.Exec(`ANALYZE`)
	w.Exec(`UPDATE messages SET reply_count=1, last_reply_at=now() WHERE id=(SELECT id FROM messages ORDER BY id DESC LIMIT 1)`)
	w.Exec(`INSERT INTO threads_followed(root_id,user_id,following) SELECT id,$1,true FROM messages ORDER BY id DESC LIMIT 1`, w.bob.ID)
	w.Exec(`UPDATE threads_followed SET last_reply_seq=2000000 WHERE root_id=(SELECT id FROM messages ORDER BY id DESC LIMIT 1)`)
	w.Exec(`INSERT INTO saved_messages(message_id,user_id,remind_at) SELECT id,$1,now()-interval '1 hour' FROM messages ORDER BY id DESC LIMIT 1`, w.bob.ID)
	w.Exec(`INSERT INTO mentions(message_id,user_id,seq,reason) SELECT id,$1,seq,'direct' FROM messages ORDER BY id DESC LIMIT 1`, w.bob.ID)
	read := func() int { // a connection reports what it read when it closes, and a new one plans everything afresh
		w.App.DB.Reset()
		time.Sleep(200 * time.Millisecond)
		return w.count(`SELECT (SELECT idx_tup_read FROM pg_stat_user_indexes WHERE indexrelname='messages_pkey')+(SELECT seq_tup_read FROM pg_stat_user_tables WHERE relname='messages')`)
	}
	before := read()
	for _, path := range []string{"/threads", "/threads?filter=unread", "/bootstrap", "/saved", "/catch-up"} {
		for range 4 {
			w.Must(200, w.bob, "GET", path, nil, nil)
		}
		if n := read(); n-before > 4*1500 {
			t.Errorf("GET %s read %d messages in 4 calls", path, n-before)
		}
		before = read()
	}
}
