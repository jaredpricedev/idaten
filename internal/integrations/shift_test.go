package integrations

import (
	"strings"
	"testing"

	"idaten/internal/core"
)

func TestShiftSnapshot(t *testing.T) {
	e := setup(t)
	path := "/channels/" + e.secret.String() + "/shift"
	e.Must(404, e.pat, "GET", path, nil, nil)
	e.Must(200, e.sam, "GET", path, nil, &shiftSnapshot{})
	h := e.hook(e.admin, e.secret, true)
	alertID := e.alert(h, alertmanagerFiring)
	e.give(200, e.sam, alertID, e.sam, nil)
	e.give(200, e.sam, alertID, e.admin, e.sam)
	var decision core.Message
	e.Must(200, e.admin, "POST", "/channels/"+e.secret.String()+"/messages", map[string]any{"body": "Hold the upgrade."}, &decision)
	mark := "/messages/" + decision.ID.String() + "/mark"
	e.Must(200, e.sam, "PUT", mark, map[string]any{"kind": "decision"}, nil)
	run, board := core.NewID(), core.NewID()
	e.Exec(`INSERT INTO runs(id,channel_id,team_id,name) VALUES ($1,$2,$3,'Recovery')`, run, e.secret, e.team)
	e.Exec(`INSERT INTO run_tasks(id,run_id,checklist,position,title,state) VALUES ($1,$2,'Test',1,'Verify backups','in_progress'),($3,$2,'Test',2,'Already done','done')`, core.NewID(), run, core.NewID())
	e.Exec(`INSERT INTO boards(id,team_id,channel_id,name) VALUES ($1,$2,$3,'Platform')`, board, e.team, e.secret)
	e.Exec(`INSERT INTO cards(id,board_id,column_id,position,title,due_on) VALUES ($1,$2,'next',1,'Review','2027-01-02')`, core.NewID(), board)
	var snap shiftSnapshot
	e.Must(200, e.sam, "GET", path, nil, &snap)
	if len(snap.Alerts) != 1 || snap.Alerts[0].Owner != e.admin.ID || snap.Alerts[0].ResolvedAt != nil || len(snap.Changes) != 2 || snap.Changes[0].Action != "handed" || snap.Names[e.admin.ID.String()] == "" {
		t.Fatalf("ownership chain: %+v", snap)
	}
	if len(snap.Decisions) != 1 || snap.Decisions[0].Text != "Hold the upgrade." || snap.Decisions[0].By != e.sam.ID || snap.Decisions[0].Ended != nil {
		t.Fatalf("decision: %+v", snap.Decisions)
	}
	if len(snap.Work) != 2 || snap.Work[0].DueOn == nil || *snap.Work[0].DueOn != "2027-01-02" || snap.Work[1].Title != "Verify backups" {
		t.Fatalf("work: %+v", snap.Work)
	}
	e.Must(200, e.sam, "PUT", mark, map[string]any{"kind": "decision", "ended": true}, nil)
	e.send(h, "application/json", strings.ReplaceAll(alertmanagerFiring, `"status":"firing"`, `"status":"resolved"`))
	e.Exec(`UPDATE runs SET status='finished' WHERE id=$1`, run)
	e.Exec(`UPDATE boards SET archived_at=now() WHERE id=$1`, board)
	e.Must(200, e.sam, "GET", path, nil, &snap)
	if len(snap.Alerts) != 1 || snap.Alerts[0].ResolvedAt == nil || snap.Decisions[0].Ended == nil || len(snap.Work) != 0 {
		t.Fatalf("final state: %+v", snap)
	}
	// A scrubbed alert still has event rows. A deleted decision can still
	// have its body and mark. Neither may appear in the snapshot.
	e.Exec(`UPDATE messages SET props='{"dataRemoved": true}' WHERE id=$1`, alertID)
	e.Exec(`UPDATE messages SET deleted_at=now() WHERE id=$1`, decision.ID)
	var empty shiftSnapshot
	e.Must(200, e.sam, "GET", path, nil, &empty)
	if len(empty.Alerts)+len(empty.Changes)+len(empty.Decisions)+len(empty.Names) != 0 {
		t.Fatalf("deleted data: %+v", empty)
	}
}

func TestShiftLimitsAndBoardVisibility(t *testing.T) {
	e := setup(t)
	// The owning team can link its board to a channel it shares. Reading the
	// channel alone does not grant access to that board.
	other := e.Team("other", e.admin)
	e.Exec(`UPDATE channels SET shared_team_ids=ARRAY[$2::uuid] WHERE id=$1`, e.open, other)
	board := core.NewID()
	e.Exec(`INSERT INTO boards(id,team_id,channel_id,name) VALUES ($1,$2,$3,'Operations')`, board, other, e.open)
	e.Exec(`INSERT INTO cards(id,board_id,column_id,position,title,assignee_id)
		SELECT gen_random_uuid(),$1,'next',n,'Private details',$2 FROM generate_series(1,101) n`, board, e.admin.ID)
	path := "/channels/" + e.open.String() + "/shift"
	var member, viewer shiftSnapshot
	e.Must(200, e.admin, "GET", path, nil, &member)
	if !member.Limited || len(member.Work) != 100 {
		t.Fatalf("limited=%t, work=%d", member.Limited, len(member.Work))
	}
	e.Must(200, e.sam, "GET", path, nil, &viewer)
	if viewer.Limited || len(viewer.Work)+len(viewer.Names) != 0 {
		t.Fatal("exposed another team's board")
	}
}
