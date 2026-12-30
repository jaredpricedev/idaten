package chat_test

import (
	"net/http"
	"testing"

	"idaten/internal/core"
)

// "Mark read" on a notification has only the message id to go on.
func TestMarkReadFromANotification(t *testing.T) {
	w := newWorld(t)
	w.Must(200, w.mate, "POST", path("/channels/", w.pub, "/join"), nil, nil)
	one, s1 := w.message(w.pub, w.owner, core.ID{}, "one", w.mate)
	two, s2 := w.message(w.pub, w.owner, core.ID{}, "two", w.mate)
	reply, rs := w.message(w.pub, w.owner, one, "only in the thread", w.mate)
	asked, _ := w.message(w.pub, w.owner, core.ID{}, "confirm this", w.mate)
	w.Exec(`UPDATE messages SET ack_requested=true WHERE id=$1`, asked)

	position := func() int {
		return w.count(`SELECT last_read_seq::int FROM channel_members WHERE channel_id=$1 AND user_id=$2`, w.pub, w.mate.ID)
	}
	open := func(m core.ID) bool {
		return w.count(`SELECT count(*) FROM mentions WHERE message_id=$1 AND user_id=$2 AND done_at IS NULL`, m, w.mate.ID) == 1
	}
	events := func(typ string) int {
		return w.count(`SELECT count(*) FROM events WHERE type=$1 AND target=$2`, typ, w.mate.ID)
	}
	read := func(m core.ID) { w.Must(204, w.mate, "POST", path("/messages/", m, "/read"), nil, nil) }

	read(two)
	if position() != int(s2) || open(one) || open(two) || !open(reply) || !open(asked) || events("channel.read") != 1 || events("catchup.changed") != 1 {
		t.Fatalf("read up to two: at %d", position())
	}
	read(one) // an older notification pressed afterwards
	if position() != int(s2) || s1 >= s2 {
		t.Fatalf("moved back to %d", position())
	}
	read(reply)
	if open(reply) || position() != int(s2) || events("thread.read") != 1 ||
		w.count(`SELECT last_read_seq::int FROM threads_followed WHERE root_id=$1 AND user_id=$2`, one, w.mate.ID) != int(rs) {
		t.Fatal("a reply only in the thread marks the thread")
	}

	// An acknowledgement that is owed stays in Catch up even after the message is read.
	read(asked)
	var list struct{ Items []struct{ Type string } }
	w.Must(200, w.mate, "GET", "/catch-up", nil, &list)
	if len(list.Items) != 1 || list.Items[0].Type != "ack" || w.count(`SELECT count(*) FROM acknowledgements`) != 0 {
		t.Fatalf("%+v", list.Items)
	}

	secret, _ := w.message(w.priv, w.owner, core.ID{}, "private")
	w.Must(404, w.mate, "POST", path("/messages/", secret, "/read"), nil, nil)
	w.Must(401, nil, "POST", path("/messages/", two, "/read"), nil, nil)

	// The service worker's request is same-origin and passes; the same request from another site does not.
	for site, want := range map[string]int{"same-origin": 204, "cross-site": 403, "same-site": 403} {
		req, _ := http.NewRequest("POST", w.Srv.URL+"/api/v1/messages/"+two.String()+"/read", nil)
		req.Header.Set("X-Test-User", w.mate.ID.String())
		req.Header.Set("Sec-Fetch-Site", site)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("%s: %d, want %d", site, res.StatusCode, want)
		}
	}
}
