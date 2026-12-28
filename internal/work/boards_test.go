package work

import (
	"strings"
	"sync"
	"testing"
)

type boardReply struct {
	Board board
	Cards []card
}

func TestBoardAccess(t *testing.T) {
	e := jiraSetup(t, "", false)
	mallory := e.User("mallory")
	private := e.Channel(e.team, "private", "leads", e.alice)
	var open, closed board
	e.Must(201, e.alice, "POST", "/teams/"+e.team.String()+"/boards", map[string]any{"name": "Ops"}, &open)
	e.Must(201, e.alice, "POST", "/teams/"+e.team.String()+"/boards", map[string]any{"name": "Leads", "channelId": private}, &closed)
	e.Must(404, e.bob, "POST", "/teams/"+e.team.String()+"/boards", map[string]any{"name": "x", "channelId": private}, nil)
	var k card
	e.Must(201, e.alice, "POST", "/boards/"+closed.ID.String()+"/cards", map[string]any{"title": "Review budget"}, &k)

	for _, c := range []struct{ method, path string }{
		{"GET", "/boards/" + closed.ID.String()}, {"PATCH", "/boards/" + closed.ID.String()}, {"DELETE", "/boards/" + closed.ID.String()},
		{"POST", "/boards/" + closed.ID.String() + "/cards"}, {"PATCH", "/cards/" + k.ID.String()}, {"POST", "/cards/" + k.ID.String() + "/move"}, {"DELETE", "/cards/" + k.ID.String()},
	} {
		e.Must(404, e.bob, c.method, c.path, map[string]any{"title": "x", "columnId": "done", "version": 1}, nil)
		e.Must(404, mallory, c.method, c.path, map[string]any{"title": "x", "columnId": "done", "version": 1}, nil)
	}
	e.Must(404, mallory, "GET", "/boards/"+open.ID.String(), nil, nil)
	e.Must(404, mallory, "GET", "/teams/"+e.team.String()+"/boards", nil, nil)
	var list struct{ Items []board }
	e.Must(200, e.bob, "GET", "/teams/"+e.team.String()+"/boards", nil, &list)
	if len(list.Items) != 1 || list.Items[0].Name != "Ops" {
		t.Fatalf("%+v", list.Items)
	}
	// Moving a board out of its channel would open it up, so a plain member may not.
	var shared board
	e.Must(201, e.alice, "POST", "/teams/"+e.team.String()+"/boards", map[string]any{"name": "Room", "channelId": e.room}, &shared)
	e.Must(403, e.bob, "PATCH", "/boards/"+shared.ID.String(), map[string]any{"channelId": nil}, nil)
	e.Must(403, e.bob, "DELETE", "/boards/"+shared.ID.String(), nil, nil)
}

func TestBoardOrderLimitsAndVersions(t *testing.T) {
	e := jiraSetup(t, "", false)
	var b board
	e.Must(201, e.alice, "POST", "/teams/"+e.team.String()+"/boards", map[string]any{"name": "Ops", "columns": []map[string]any{
		{"id": "todo", "name": "To do"}, {"id": "doing", "name": "Doing", "limit": 2}, {"id": "done", "name": "Done", "done": true}}}, &b)
	var cards []card
	for _, title := range []string{"a", "b", "c", "d", "e"} {
		var k card
		e.Must(201, e.alice, "POST", "/boards/"+b.ID.String()+"/cards", map[string]any{"title": title}, &k)
		cards = append(cards, k)
	}

	// Five people drag into a column that holds two.
	var wg sync.WaitGroup
	codes := make([]int, len(cards))
	for i, k := range cards {
		wg.Go(func() {
			codes[i] = e.Do(e.alice, "POST", "/cards/"+k.ID.String()+"/move", map[string]any{"columnId": "doing"}, nil)
		})
	}
	wg.Wait()
	ok := 0
	for _, c := range codes {
		switch c {
		case 200:
			ok++
		case 409:
		default:
			t.Fatalf("status %d", c)
		}
	}
	if ok != 2 {
		t.Fatalf("%d cards got past a limit of 2", ok)
	}

	var got boardReply
	e.Must(200, e.alice, "GET", "/boards/"+b.ID.String(), nil, &got)
	var todo []card
	for _, k := range got.Cards {
		if k.ColumnID == "todo" {
			todo = append(todo, k)
		}
	}
	// Dropping onto the same position again and again must not lose the order.
	last, first := todo[2], todo[0]
	var moved card
	e.Must(200, e.alice, "POST", "/cards/"+last.ID.String()+"/move", map[string]any{"columnId": "todo", "position": first.Position}, &moved)
	e.Must(200, e.alice, "GET", "/boards/"+b.ID.String(), nil, &got)
	var order []string
	for _, k := range got.Cards {
		if k.ColumnID == "todo" {
			order = append(order, k.Title)
		}
	}
	if strings.Join(order, "") != last.Title+first.Title+todo[1].Title {
		t.Fatalf("order %v", order)
	}

	e.Must(409, e.bob, "PATCH", "/cards/"+first.ID.String(), map[string]any{"title": "stale", "version": first.Version - 1}, nil)
	var fresh card
	for _, k := range got.Cards {
		if k.ID == first.ID {
			fresh = k
		}
	}
	var done card
	e.Must(200, e.bob, "PATCH", "/cards/"+first.ID.String(), map[string]any{"columnId": "done", "version": fresh.Version, "dueOn": "2026-03-01", "assigneeId": e.bob.ID}, &done)
	if done.DoneAt == nil || done.Version != fresh.Version+1 || done.DueOn == nil {
		t.Fatalf("%+v", done)
	}
	e.Must(409, e.alice, "PATCH", "/boards/"+b.ID.String(), map[string]any{"columns": []map[string]any{{"id": "todo", "name": "To do"}}}, nil)
}

func TestJiraBoardUsesTheViewersToken(t *testing.T) {
	e := jiraSetup(t, "service-pat", false)
	e.linkUser(e.alice, "alice-pat")
	var b board
	e.Must(422, e.alice, "POST", "/teams/"+e.team.String()+"/boards", map[string]any{"name": "x", "kind": "jira", "jql": "nonsense ="}, nil)
	e.Must(201, e.alice, "POST", "/teams/"+e.team.String()+"/boards", map[string]any{"name": "Findings", "kind": "jira", "jql": "project in (SEC, PLAT) AND labels in (cve, cilium)"}, &b)
	find := func(r boardReply, key string) *card {
		for i := range r.Cards {
			if *r.Cards[i].JiraKey == key {
				return &r.Cards[i]
			}
		}
		return nil
	}
	var alice, bob boardReply
	e.Must(200, e.alice, "GET", "/boards/"+b.ID.String(), nil, &alice)
	if find(alice, "SEC-1") == nil || find(alice, "PLAT-7") == nil || find(alice, "PLAT-7").ColumnID != "doing" {
		t.Fatalf("%+v", alice.Cards)
	}
	// The service token must not stand in for bob on a board.
	e.Must(403, e.bob, "GET", "/boards/"+b.ID.String(), nil, nil)
	e.linkUser(e.bob, "bob-pat")
	e.Must(200, e.bob, "GET", "/boards/"+b.ID.String(), nil, &bob)
	if find(bob, "SEC-1") != nil || find(bob, "PLAT-7") == nil || find(bob, "PLAT-7").ID != find(alice, "PLAT-7").ID {
		t.Fatalf("%+v", bob.Cards)
	}
	e.Must(404, e.bob, "POST", "/cards/"+find(alice, "SEC-1").ID.String()+"/move", map[string]any{"columnId": "done"}, nil)

	k := find(alice, "PLAT-7")
	var need apiErr
	e.Must(409, e.alice, "POST", "/cards/"+k.ID.String()+"/move", map[string]any{"columnId": "done"}, &need)
	if need.Error.Code != "needs_fields" || need.Error.Fields["resolution"] == "" || need.Transition.ID != "41" || len(need.Transition.RequiredFields[0].Options) == 0 {
		t.Fatalf("%+v", need)
	}
	var moved card
	e.Must(200, e.alice, "POST", "/cards/"+k.ID.String()+"/move", map[string]any{"columnId": "todo"}, &moved)
	if moved.ColumnID != "todo" || moved.Jira.Status != "To Do" {
		t.Fatalf("%+v", moved)
	}
	// Jira down: the last answer, marked stale.
	e.fake.Down.Store(true)
	e.age("20 minutes")
	e.Exec(`UPDATE jira_board_cache SET fetched_at=fetched_at-interval '20 minutes'`)
	e.Must(200, e.alice, "GET", "/boards/"+b.ID.String(), nil, &alice)
	if c := find(alice, "SEC-1"); c == nil || !c.Jira.Stale {
		t.Fatalf("%+v", alice.Cards)
	}
}
