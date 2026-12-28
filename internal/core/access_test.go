package core_test

import (
	"context"
	"sync"
	"testing"

	"muster/internal/core"
	"muster/internal/core/coretest"
)

func TestAccessRules(t *testing.T) {
	e := coretest.New(t)
	ctx := context.Background()
	owner, mate, outsider, admin := e.User("owner"), e.User("mate"), e.User("outsider"), e.User("root", "system_admin")
	team := e.Team("ops", owner, mate)
	pub, priv := e.Channel(team, "public", "pub", owner), e.Channel(team, "private", "priv", owner)
	read := func(u *core.User, ch core.ID) bool { _, err := e.App.CanRead(ctx, u, ch); return err == nil }
	if !read(mate, pub) {
		t.Error("team member should read a public channel")
	}
	if read(mate, priv) {
		t.Error("non-member reads a private channel")
	}
	if read(outsider, pub) {
		t.Error("outsider reads a team's public channel")
	}
	if read(admin, priv) {
		t.Error("system admin silently reads a private channel")
	}
	if _, err := e.App.CanPost(ctx, mate, pub); err == nil {
		t.Error("posting without joining")
	}

	// An attribute rule shuts out a member at once, before EnforcePolicy even runs.
	e.Exec(`UPDATE channels SET access_policy='{"all":[{"attr":"clearance","op":"in","values":["secret"]}]}' WHERE id=$1`, priv)
	if read(owner, priv) {
		t.Error("stale membership beats the access rule")
	}
	var n int
	if err := e.App.Tx(ctx, func(tx *core.Tx) (err error) { n, err = tx.EnforcePolicy(ctx, core.ID{}, priv); return }); err != nil || n != 1 {
		t.Fatalf("removed %d, %v", n, err)
	}
	if err := e.App.Tx(ctx, func(tx *core.Tx) error { return tx.AddChannelMember(ctx, priv, mate.ID, "member", "manual") }); err == nil {
		t.Error("added someone the rule excludes")
	}
}

// Resume correctness rests on this: a committed event never has a lower id than one already visible.
func TestEventIDsCommitInOrder(t *testing.T) {
	e := coretest.New(t)
	ctx := context.Background()
	stop := make(chan struct{})
	var bad bool
	var seen int64
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			rows, _ := e.App.DB.Query(ctx, `SELECT id FROM events ORDER BY id`)
			var prev, n int64
			for rows.Next() {
				rows.Scan(&n)
				if n != prev+1 {
					bad = true
				}
				prev = n
			}
			rows.Close()
			if prev < seen {
				bad = true
			}
			seen = prev
		}
	}()
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 40 {
				if err := e.App.Emit(ctx, core.ToAll(), "x", nil); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	close(stop)
	<-done
	if bad {
		t.Fatal("events became visible out of order")
	}
}
