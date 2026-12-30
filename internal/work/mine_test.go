package work

import (
	"testing"

	"idaten/internal/core"
)

func TestMyWorkListsOnlyWhatIMayStillSee(t *testing.T) {
	p := prSetup(t, nil)
	registerBoards(p.App)
	p.App.Handle("GET /api/v1/me/work", mine(p.App))
	type out struct {
		Tasks []myTask
		Cards []myCard
	}
	read := func(u *core.User) (o out) {
		t.Helper()
		p.Must(200, u, "GET", "/me/work", nil, &o)
		return
	}
	if o := read(p.bob); o.Tasks == nil || o.Cards == nil || len(o.Tasks)+len(o.Cards) != 0 {
		t.Fatalf("nothing assigned yet: %+v", o)
	}
	r := p.pbEnv.start(p.book, "Backup drill") // its channel is private
	p.Exec(`INSERT INTO channel_members(channel_id,user_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, r.ChannelID, p.bob.ID)
	p.Must(200, p.alice, "PATCH", "/run-tasks/"+r.Tasks[0].ID.String(), map[string]any{"assigneeId": p.bob.ID}, nil)
	var b board
	p.Must(201, p.alice, "POST", "/teams/"+p.team.String()+"/boards", map[string]any{"name": "Plan", "kind": "local"}, &b)
	var k card
	p.Must(201, p.alice, "POST", "/boards/"+b.ID.String()+"/cards", map[string]any{"title": "Order disks", "columnId": b.Columns[0].ID, "assigneeId": p.bob.ID}, &k)

	o := read(p.bob)
	if len(o.Tasks) != 1 || o.Tasks[0].RunName != "Backup drill" || o.Tasks[0].Task.Title != "Back up" {
		t.Errorf("tasks: %+v", o.Tasks)
	}
	if len(o.Cards) != 1 || o.Cards[0].BoardName != "Plan" || o.Cards[0].Column != b.Columns[0].Name || o.Cards[0].Card.Title != "Order disks" {
		t.Errorf("cards: %+v", o.Cards)
	}
	if o := read(p.carol); len(o.Tasks)+len(o.Cards) != 0 {
		t.Errorf("someone else's work: %+v", o)
	}
	// Out of the private channel, the task is out of sight; out of the team, so is the card.
	p.Exec(`DELETE FROM channel_members WHERE channel_id=$1 AND user_id=$2`, r.ChannelID, p.bob.ID)
	if o := read(p.bob); len(o.Tasks) != 0 || len(o.Cards) != 1 {
		t.Errorf("after leaving the channel: %+v", o)
	}
	p.Exec(`DELETE FROM team_members WHERE team_id=$1 AND user_id=$2`, p.team, p.bob.ID)
	if o := read(p.bob); len(o.Cards) != 0 {
		t.Errorf("after leaving the team: %+v", o)
	}
}
