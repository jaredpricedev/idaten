package chat

import (
	"testing"

	"idaten/internal/core"
	"idaten/internal/core/coretest"
)

func newMuteWorld(t *testing.T) *msgWorld {
	e := coretest.New(t, Register)
	w := &msgWorld{Env: e, s: &messages{e.App}}
	w.alice, w.bob, w.carol, w.eve = e.User("alice"), e.User("bob"), e.User("carol"), e.User("eve")
	w.team = e.Team("plat", w.alice, w.bob, w.carol)
	w.town = e.Channel(w.team, "public", "town", w.alice, w.bob)
	w.secret = e.Channel(w.team, "private", "secret", w.alice, w.bob)
	w.other = e.Channel(w.team, "private", "other", w.carol)
	w.announced = e.Channel(w.team, "public", "announced", w.alice)
	return w
}

func (w *msgWorld) muteAll(want int, u *core.User, muted bool, ids ...core.ID) int {
	w.T.Helper()
	var out struct{ Changed int }
	w.Must(want, u, "PUT", "/me/muted", m{"channelIds": ids, "muted": muted}, &out)
	return out.Changed
}

func (w *msgWorld) badge(u *core.User, ch core.ID) (n int) {
	w.T.Helper()
	var out struct {
		MentionCount int  `json:"mentionCount"`
		Muted        bool `json:"muted"`
	}
	w.Must(200, u, "GET", "/channels/"+ch.String(), nil, &out)
	return out.MentionCount
}

func TestMuteSeveralChannels(t *testing.T) {
	w := newMuteWorld(t)
	events := func(u *core.User, typ string) int {
		return w.count(`SELECT count(*) FROM events WHERE target=$1 AND type=$2`, u.ID, typ)
	}
	before := events(w.bob, "membership.changed")

	// A private channel of others, a public one I only see and an id that is nothing are passed over without a word.
	if n := w.muteAll(200, w.bob, true, w.town, w.secret, w.other, w.announced, core.NewID(), w.town); n != 2 {
		t.Fatalf("changed %d, want 2", n)
	}
	if n := w.count(`SELECT count(*) FROM channel_members WHERE muted AND user_id<>$1`, w.bob.ID); n != 0 {
		t.Fatalf("%d memberships of others muted", n)
	}
	if n := w.count(`SELECT count(*) FROM channel_members WHERE muted AND user_id=$1`, w.bob.ID); n != 2 {
		t.Fatalf("%d muted, want town and secret", n)
	}
	if n := events(w.bob, "membership.changed") - before; n != 2 {
		t.Fatalf("%d membership.changed, want one for each channel that changed", n)
	}
	// Twice changes nothing and says nothing.
	seen, catchUps := events(w.bob, "membership.changed"), events(w.bob, "catchup.changed")
	if n := w.muteAll(200, w.bob, true, w.town, w.secret); n != 0 {
		t.Fatalf("muting again changed %d", n)
	}
	if events(w.bob, "membership.changed") != seen || events(w.bob, "catchup.changed") != catchUps {
		t.Fatal("muting again published events")
	}
	if n := w.muteAll(200, w.bob, false, w.town); n != 1 {
		t.Fatalf("unmuted %d, want 1", n)
	}
	if n := w.count(`SELECT count(*) FROM channel_members WHERE muted AND user_id=$1`, w.bob.ID); n != 1 {
		t.Fatalf("%d still muted, want secret only", n)
	}
}

func TestMuteLimits(t *testing.T) {
	w := newMuteWorld(t)
	ids := make([]core.ID, maxMuteAtOnce)
	for i := range ids {
		ids[i] = core.NewID()
	}
	ids[0] = w.town
	if n := w.muteAll(200, w.bob, true, ids...); n != 1 {
		t.Fatalf("changed %d at the limit, want 1", n)
	}
	w.muteAll(422, w.bob, false, append(ids, w.secret)...)
	w.Must(422, w.bob, "PUT", "/me/muted", m{"channelIds": []core.ID{w.town}}, nil)
	w.Must(401, nil, "PUT", "/me/muted", m{"channelIds": []core.ID{w.town}, "muted": false}, nil)
	if n := w.count(`SELECT count(*) FROM channel_members WHERE muted AND user_id=$1`, w.bob.ID); n != 1 {
		t.Fatalf("%d muted after refused calls", n)
	}
	if n := w.muteAll(200, w.bob, true); n != 0 {
		t.Fatalf("an empty list changed %d", n)
	}
}

// A muted channel does not count messages to everyone. The badge is right as soon as the call returns, by either route.
func TestMuteRecountsBadges(t *testing.T) {
	w := newMuteWorld(t)
	w.send(w.alice, w.town, "@channel the window moved")
	w.send(w.alice, w.town, "@bob can you look")
	w.send(w.alice, w.secret, "@channel rebooting")
	want := func(step string, town, secret int) {
		t.Helper()
		if a, b := w.badge(w.bob, w.town), w.badge(w.bob, w.secret); a != town || b != secret {
			t.Fatalf("%s: town %d secret %d, want %d and %d", step, a, b, town, secret)
		}
	}
	want("at first", 2, 1)
	w.muteAll(200, w.bob, true, w.town, w.secret)
	want("muted", 1, 0)
	w.muteAll(200, w.bob, false, w.town, w.secret)
	want("unmuted", 2, 1)
	w.Must(204, w.bob, "PATCH", "/channels/"+w.town.String()+"/me", m{"muted": true}, nil)
	want("muted one", 1, 1)
	w.Must(204, w.bob, "PATCH", "/channels/"+w.town.String()+"/me", m{"muted": false}, nil)
	want("unmuted one", 2, 1)
}

// Clearing an entry counts the badge again, and must leave out what muting leaves out.
func TestDoneInMutedChannelKeepsEveryoneOut(t *testing.T) {
	w := newMuteWorld(t)
	w.send(w.alice, w.town, "@channel the window moved")
	direct := w.send(w.alice, w.town, "@bob can you look")
	w.muteAll(200, w.bob, true, w.town)
	w.Must(204, w.bob, "POST", "/catch-up/done", m{"messageIds": []core.ID{direct.ID}}, nil)
	if n := w.badge(w.bob, w.town); n != 0 {
		t.Fatalf("badge %d after done in a muted channel", n)
	}
}
