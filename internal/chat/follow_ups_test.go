package chat

import (
	"context"
	"testing"
	"time"

	"idaten/internal/core"
)

func TestFollowUpCancelsOnSomeoneElsesReply(t *testing.T) {
	w := newMsgWorld(t)
	root := w.send(w.alice, w.secret, "Is it ready?")
	old := w.send(w.bob, w.secret, "Checking", m{"rootId": root.ID})
	path := "/messages/" + old.ID.String() + "/saved"
	w.Must(422, w.alice, "PUT", path, m{"ifNoReply": true}, nil)
	w.Must(422, w.alice, "PUT", path, m{"ifNoReply": true, "remindAt": time.Now().Add(-time.Second)}, nil)
	future := time.Now().Add(time.Hour)
	conditional := m{"ifNoReply": true, "remindAt": future}
	w.Must(404, w.carol, "PUT", path, conditional, nil)
	w.Must(204, w.alice, "PUT", path, conditional, nil)
	w.Must(204, w.bob, "PUT", path, m{"remindAt": future}, nil)
	var listing struct{ Items []savedItem }
	check := func(expect int) {
		t.Helper()
		w.Must(200, w.alice, "GET", "/saved?followUps=true", nil, &listing)
		if len(listing.Items) != expect || (expect > 0 && (!listing.Items[0].IfNoReply || listing.Items[0].Message.ID != old.ID)) {
			t.Fatalf("expected %d follow-ups, got %+v", expect, listing.Items)
		}
	}
	w.send(w.alice, w.secret, "Any news?", m{"rootId": root.ID})
	w.send(w.bob, w.secret, "Unrelated discussion")
	check(1)
	w.send(w.bob, w.secret, "Ready!", m{"rootId": root.ID})
	check(0)
	w.Must(200, w.alice, "GET", "/saved", nil, &listing)
	if len(listing.Items) != 1 || listing.Items[0].IfNoReply || listing.Items[0].RemindAt != nil {
		t.Fatalf("expected the bookmark to remain after cancellation, got %+v", listing.Items)
	}
	w.send(w.alice, w.secret, "Thanks", m{"rootId": root.ID})
	if w.count("SELECT count(*) FROM saved_messages WHERE remind_at IS NOT NULL AND user_id=$1", w.bob.ID) != 1 {
		t.Fatal("reply incorrectly canceled ordinary reminder")
	}
	w.Must(204, w.alice, "PUT", path, conditional, nil)
	check(1)
	w.Exec("DELETE FROM channel_members WHERE user_id=$1 AND channel_id=$2", w.alice.ID, w.secret)
	check(0)
}

func TestFollowUpInDirectMessage(t *testing.T) {
	w := newMsgWorld(t)
	dm := w.Channel(core.ID{}, "dm", "direct", w.alice, w.bob)
	q := w.send(w.alice, dm, "Backup finished?")
	path := "/messages/" + q.ID.String() + "/saved"
	active := func() bool {
		return w.count("SELECT count(*) FROM saved_messages WHERE message_id=$1 AND remind_at IS NOT NULL", q.ID) == 1
	}
	watch := func() {
		w.Must(204, w.alice, "PUT", path, m{"ifNoReply": true, "remindAt": time.Now().Add(time.Hour)}, nil)
	}
	watch()
	w.send(w.alice, dm, "Checking before the update")
	if !active() {
		t.Fatal("the sender's own message canceled the reminder")
	}
	w.send(w.bob, dm, "Yes")
	if active() {
		t.Fatal("inline reply left the reminder pending")
	}
	watch()
	w.send(w.bob, dm, "Verified in the logs too", m{"rootId": q.ID})
	if active() {
		t.Fatal("threaded reply left the reminder pending")
	}
}

func TestFollowUpDeadlineWinsOverLaterReply(t *testing.T) {
	w := newMsgWorld(t)
	q := w.send(w.alice, w.town, "Did it finish?")
	w.Must(204, w.alice, "PUT", "/messages/"+q.ID.String()+"/saved", m{"ifNoReply": true, "remindAt": time.Now().Add(time.Hour)}, nil)
	w.Exec("UPDATE saved_messages SET remind_at=now()-interval '10 seconds' WHERE message_id=$1", q.ID)
	w.send(w.bob, w.town, "Yes", m{"rootId": q.ID})
	for range 2 {
		if err := w.s.remindDue(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if w.count("SELECT count(*) FROM events WHERE type='reminder' AND target=$1", w.alice.ID) != 1 {
		t.Fatal("expected exactly one reminder")
	}
}

func TestFollowUpTracksSplitConversation(t *testing.T) {
	w := newWorld(t)
	root := w.send(w.alice, w.town, "Deploy status?")
	lunch := w.send(w.bob, w.town, "Shall we order lunch?", m{"rootId": root.ID})
	which := w.send(w.bob, w.town, "Any preferences?", m{"rootId": root.ID})
	w.Must(204, w.alice, "PUT", "/messages/"+which.ID.String()+"/saved", m{"ifNoReply": true, "remindAt": time.Now().Add(time.Hour)}, nil)
	w.move(200, w.bob, m{"messageIds": []core.ID{which.ID, lunch.ID}})
	w.send(w.bob, w.town, "Deploy finished", m{"rootId": root.ID})
	if w.count("SELECT count(*) FROM saved_messages WHERE message_id=$1 AND reply_target=$2", which.ID, lunch.ID) != 1 {
		t.Fatal("follow-up did not move to the new thread")
	}
	w.send(w.carol, w.town, "Pizza", m{"rootId": lunch.ID})
	if w.count("SELECT count(*) FROM saved_messages WHERE message_id=$1 AND remind_at IS NULL", which.ID) != 1 {
		t.Fatal("reply to the new thread did not cancel the follow-up")
	}
}
