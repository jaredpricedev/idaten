package work

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"muster/internal/core"
	"muster/internal/core/coretest"
)

// pbMessages stands in for chat: it stores what runs post.
type pbMessages struct{ app *core.App }

func (p pbMessages) Post(ctx context.Context, author *core.User, in core.PostInput) (*core.Message, error) {
	m := &core.Message{ID: core.NewID(), ChannelID: in.ChannelID, UserID: author.ID, RootID: in.RootID, Kind: in.Kind, Body: in.Body}
	props := in.Props
	if props == nil {
		props = map[string]any{}
	}
	err := p.app.Tx(ctx, func(tx *core.Tx) error {
		if err := tx.LockOrder(ctx); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO messages(id,seq,channel_id,user_id,root_id,kind,body,props) VALUES($1,nextval('message_seq'),$2,$3,$4,$5,$6,$7) RETURNING seq`,
			m.ID, m.ChannelID, m.UserID, m.RootID, m.Kind, m.Body, props).Scan(&m.Seq)
	})
	return m, err
}
func (p pbMessages) UpdateProps(ctx context.Context, id core.ID, props map[string]any) error {
	_, err := p.app.DB.Exec(ctx, `UPDATE messages SET props=props||$2 WHERE id=$1`, id, props)
	return err
}
func (p pbMessages) Get(context.Context, *core.User, core.ID) (*core.Message, error) {
	return nil, core.NotFound("x")
}

type pbEnv struct {
	*coretest.Env
	s                      *runs
	team                   core.ID
	alice, bob, carol, gus *core.User
}

func pbSetup(t *testing.T) *pbEnv {
	var s *runs
	e := coretest.New(t, func(a *core.App) {
		a.Messages = pbMessages{a}
		registerPlaybooks(a)
		s = &runs{a}
	})
	p := &pbEnv{Env: e, s: s, alice: e.User("alice"), bob: e.User("bob"), carol: e.User("carol"), gus: e.User("gus")}
	e.Exec(`UPDATE users SET is_guest=true WHERE id=$1`, p.gus.ID)
	p.gus.IsGuest = true
	p.team = e.Team("ops", p.alice, p.bob, p.carol, p.gus)
	return p
}

func (p *pbEnv) n(sql string, a ...any) (n int) {
	p.T.Helper()
	if err := p.App.DB.QueryRow(context.Background(), sql, a...).Scan(&n); err != nil {
		p.T.Fatal(err)
	}
	return
}

func (p *pbEnv) playbook(def map[string]any) core.ID {
	p.T.Helper()
	var out playbook
	p.Must(200, p.alice, "POST", "/teams/"+p.team.String()+"/playbooks", map[string]any{"name": "Incident", "definition": def}, &out)
	return out.ID
}

func (p *pbEnv) start(pb core.ID, name string) runDetail {
	p.T.Helper()
	var out runDetail
	p.Must(200, p.alice, "POST", "/playbooks/"+pb.String()+"/runs", map[string]any{"name": name}, &out)
	return out
}

func TestRunLifecycleAndAccess(t *testing.T) {
	p := pbSetup(t)
	bob := p.bob.ID.String()
	pb := p.playbook(map[string]any{
		"channel":    map[string]any{"mode": "new", "private": true, "inviteUserIds": []string{}, "inviteGroupIds": []string{}},
		"severities": []string{"SEV1", "SEV2"}, "welcome": "Welcome", "retrospectiveTemplate": "## What happened", "updateEveryMinutes": 30,
		"checklists": []map[string]any{{"name": "Triage", "tasks": []map[string]any{
			{"title": "Page", "assignee": "owner", "dueMinutes": 10}, {"title": "Check", "assignee": bob}, {"title": "Note"}}}},
	})
	p.Must(403, p.gus, "GET", "/playbooks/"+pb.String(), nil, nil)
	p.Must(403, p.bob, "PUT", "/playbooks/"+pb.String(), map[string]any{"name": "x", "definition": map[string]any{}}, nil)

	r := p.start(pb, "Database down!")
	if r.Severity != "SEV1" || len(r.Tasks) != 3 || r.TaskCounts.Total != 3 || r.NextUpdateAt == nil {
		t.Fatalf("%+v", r)
	}
	if r.Tasks[0].AssigneeID != p.alice.ID || r.Tasks[0].DueAt == nil || r.Tasks[1].AssigneeID != p.bob.ID || !r.Tasks[2].AssigneeID.IsZero() {
		t.Fatalf("assignment: %+v", r.Tasks)
	}
	if n := p.n(`SELECT count(*) FROM channel_members WHERE channel_id=$1`, r.ChannelID); n != 2 {
		t.Fatal("members", n)
	}
	if n := p.n(`SELECT count(*) FROM messages WHERE channel_id=$1 AND props->>'runId'=$2`, r.ChannelID, r.ID.String()); n != 2 {
		t.Fatal("welcome and card", n)
	}
	if n := p.n(`SELECT count(*) FROM messages WHERE channel_id=$1 AND pinned_at IS NOT NULL AND body LIKE 'Run started%'`, r.ChannelID); n != 1 {
		t.Fatal("pinned card", n)
	}
	path := "/runs/" + r.ID.String()
	task := "/run-tasks/" + r.Tasks[0].ID.String()

	// A private run is invisible to everyone outside its channel, team admins included.
	p.Must(404, p.carol, "GET", path, nil, nil)
	p.Must(404, p.carol, "PATCH", task, map[string]any{"state": "done"}, nil)
	p.Must(404, p.carol, "POST", path+"/finish", nil, nil)
	var list struct{ Items []run }
	p.Must(200, p.carol, "GET", "/teams/"+p.team.String()+"/runs", nil, &list)
	if len(list.Items) != 0 {
		t.Fatal("private run listed")
	}
	p.Must(200, p.bob, "GET", "/teams/"+p.team.String()+"/runs?status=active", nil, &list)
	if len(list.Items) != 1 {
		t.Fatal("member list", list.Items)
	}

	// Public channel: team members read, only channel members write, guests see nothing.
	p.Exec(`UPDATE channels SET kind='public' WHERE id=$1`, r.ChannelID)
	p.Must(200, p.carol, "GET", path, nil, nil)
	p.Must(403, p.carol, "PATCH", task, map[string]any{"state": "done"}, nil)
	p.Must(404, p.gus, "GET", path, nil, nil)

	// A message from another channel cannot be pulled onto the timeline.
	other := p.Channel(p.team, "private", "other", p.carol)
	secret, _ := p.App.Messages.Post(context.Background(), p.carol, core.PostInput{ChannelID: other, Kind: "user", Body: "secret"})
	p.Must(422, p.bob, "POST", path+"/timeline", map[string]any{"messageId": secret.ID}, nil)

	mine, _ := p.App.Messages.Post(context.Background(), p.bob, core.PostInput{ChannelID: r.ChannelID, Kind: "user", Body: "restarted it"})
	p.Exec(`UPDATE messages SET pinned_at=now(), pinned_by=$2 WHERE id=$1`, mine.ID, p.bob.ID)
	var d runDetail
	p.Must(200, p.bob, "GET", path, nil, &d)
	p.Must(200, p.bob, "GET", path, nil, &d)
	pinned := 0
	for _, ev := range d.Timeline {
		if ev.Kind == "pinned" && ev.Text == "restarted it" {
			pinned++
		}
	}
	if pinned != 1 {
		t.Fatal("pinned entries", pinned, d.Timeline)
	}
	p.Exec(`UPDATE messages SET deleted_at=now() WHERE id=$1`, mine.ID)
	p.Must(200, p.bob, "GET", path, nil, &d)
	for _, ev := range d.Timeline {
		if strings.Contains(ev.Text, "restarted it") {
			t.Fatal("deleted message text survives in the timeline")
		}
	}

	p.Must(422, p.bob, "PATCH", path, map[string]any{"severity": "SEV9"}, nil)
	p.Must(200, p.bob, "PATCH", path, map[string]any{"severity": "SEV2", "ownerId": p.bob.ID, "updateEveryMinutes": nil}, &d)
	if d.Severity != "SEV2" || d.OwnerID != p.bob.ID || d.UpdateEveryMinutes != nil || d.NextUpdateAt != nil {
		t.Fatalf("%+v", d.run)
	}

	p.Must(200, p.bob, "POST", path+"/finish", nil, &d)
	p.Must(200, p.bob, "POST", path+"/finish", nil, &d)
	if d.Status != "finished" || d.Retrospective != "## What happened" || d.RetrospectiveDoneAt != nil {
		t.Fatalf("%+v", d.run)
	}
	if n := p.n(`SELECT count(*) FROM run_events WHERE run_id=$1 AND kind='finished'`, r.ID); n != 1 {
		t.Fatal("finishing twice recorded twice")
	}
	p.Must(409, p.bob, "PATCH", task, map[string]any{"state": "done"}, nil)
	p.Must(200, p.bob, "PATCH", path, map[string]any{"retrospective": "Disk filled."}, &d)
	if d.RetrospectiveDoneAt == nil {
		t.Fatal("retrospective not marked done")
	}
	p.Must(200, p.bob, "POST", path+"/restore", nil, &d)
	p.Must(200, p.bob, "PATCH", task, map[string]any{"state": "done"}, nil)
}

func TestChecklistAndAccessRule(t *testing.T) {
	p := pbSetup(t)
	ch := p.Channel(p.team, "private", "release", p.alice, p.bob)
	path := "/channels/" + ch.String() + "/checklist"
	p.Must(404, p.carol, "POST", path, map[string]any{"name": "x"}, nil)
	var r runDetail
	p.Must(200, p.bob, "POST", path, map[string]any{"name": "Release", "tasks": []map[string]any{{"title": "Tag"}}}, &r)
	if r.ChannelID != ch || !r.PlaybookID.IsZero() || len(r.Tasks) != 1 || r.OwnerID != p.bob.ID {
		t.Fatalf("%+v", r)
	}
	// Someone barred by the channel's access rule cannot be assigned into it.
	p.Exec(`UPDATE channels SET access_policy='{"all":[{"attr":"clearance","op":"in","values":["secret"]}]}' WHERE id=$1`, ch)
	p.Exec(`UPDATE users SET attributes='{"clearance":["secret"]}' WHERE id=$1`, p.bob.ID)
	p.Must(422, p.bob, "PATCH", "/run-tasks/"+r.Tasks[0].ID.String(), map[string]any{"assigneeId": p.carol.ID}, nil)
	// And a member who stops matching loses the run.
	p.Must(404, p.alice, "GET", "/runs/"+r.ID.String(), nil, nil)
}

func TestConcurrentTaskChanges(t *testing.T) {
	p := pbSetup(t)
	ch := p.Channel(p.team, "private", "c", p.alice, p.bob)
	var r runDetail
	tasks := []map[string]any{}
	for i := range 6 {
		tasks = append(tasks, map[string]any{"title": fmt.Sprint("t", i)})
	}
	p.Must(200, p.alice, "POST", "/channels/"+ch.String()+"/checklist", map[string]any{"name": "n", "tasks": tasks}, &r)
	var wg sync.WaitGroup
	do := func(method, path string, body any) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if st := p.Do(p.bob, method, path, body, nil); st >= 300 {
				t.Error(method, path, st)
			}
		}()
	}
	// Different fields of the same task, moves of others and additions, all at once.
	first := "/run-tasks/" + r.Tasks[0].ID.String()
	do("PATCH", first, map[string]any{"title": "renamed"})
	do("PATCH", first, map[string]any{"state": "done"})
	do("PATCH", first, map[string]any{"description": "why"})
	for _, x := range r.Tasks[1:] {
		do("PATCH", "/run-tasks/"+x.ID.String(), map[string]any{"position": 0, "state": "in_progress"})
		do("POST", "/runs/"+r.ID.String()+"/tasks", map[string]any{"title": "extra"})
	}
	wg.Wait()
	var d runDetail
	p.Must(200, p.bob, "GET", "/runs/"+r.ID.String(), nil, &d)
	if len(d.Tasks) != 11 {
		t.Fatal(len(d.Tasks))
	}
	for i, x := range d.Tasks {
		if x.Position != i {
			t.Fatal("positions are not 0..n-1", d.Tasks)
		}
		if x.ID == r.Tasks[0].ID && (x.Title != "renamed" || x.State != "done" || x.Description != "why") {
			t.Fatalf("lost update: %+v", x)
		}
	}
}

func TestRemindersFireOnceAcrossPods(t *testing.T) {
	p := pbSetup(t)
	ch := p.Channel(p.team, "private", "c", p.alice, p.bob)
	var r runDetail
	p.Must(200, p.alice, "POST", "/channels/"+ch.String()+"/checklist", map[string]any{"name": "n", "tasks": []map[string]any{{"title": "Rotate keys"}}}, &r)
	p.Must(200, p.alice, "PATCH", "/run-tasks/"+r.Tasks[0].ID.String(), map[string]any{"assigneeId": p.bob.ID, "dueAt": "2020-01-01T00:00:00Z"}, nil)
	p.Must(200, p.alice, "PATCH", "/runs/"+r.ID.String(), map[string]any{"updateEveryMinutes": 60}, nil)
	p.Exec(`UPDATE runs SET next_update_at=now()-interval '1 minute'`)

	pod2, err := core.New(p.App.Cfg, p.App.DB, p.App.Log)
	if err != nil {
		t.Fatal(err)
	}
	pod2.Messages = pbMessages{pod2}
	pods := []*runs{p.s, {pod2}}
	both := func() {
		var wg sync.WaitGroup
		for i := range 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := pods[i%2].remind(context.Background()); err != nil {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
	}
	count := func() (int, int) {
		return p.n(`SELECT count(*) FROM messages WHERE body LIKE '@alice a status update%overdue.'`), p.n(`SELECT count(*) FROM messages WHERE body='@bob the task “Rotate keys” is due.'`)
	}
	both()
	both()
	if u, k := count(); u != 1 || k != 1 {
		t.Fatal("reminders", u, k)
	}
	// Posting the update starts a new period; the next lapse is reminded again.
	p.Must(200, p.alice, "POST", "/runs/"+r.ID.String()+"/updates", map[string]any{"text": "All good"}, nil)
	both()
	if u, _ := count(); u != 1 {
		t.Fatal("reminded before the next update was due")
	}
	p.Exec(`UPDATE runs SET next_update_at=now()-interval '1 minute'`)
	both()
	if u, k := count(); u != 2 || k != 1 {
		t.Fatal("second period", u, k)
	}
}

func TestTriggerPhrases(t *testing.T) {
	for _, c := range []struct {
		body string
		want bool
	}{{"We have an OUTAGE, folks", true}, {"outages everywhere", false}, {"pre-outage", true}, {"routage", false}, {"routage then outage.", true}} {
		if hasPhrase(c.body, "outage") != c.want {
			t.Error(c.body)
		}
	}
	p := pbSetup(t)
	ctx := context.Background()
	ch := p.Channel(p.team, "private", "c", p.alice, p.bob)
	say := func(body string) *core.Message {
		m, err := p.App.Messages.Post(ctx, p.bob, core.PostInput{ChannelID: ch, Kind: "user", Body: body})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	scan := func() {
		if err := p.s.scanTriggers(ctx); err != nil {
			t.Fatal(err)
		}
	}
	suggestions := func() int { return p.n(`SELECT count(*) FROM messages WHERE props ? 'suggestPlaybookId'`) }
	say("prod is down (history)")
	pb := p.playbook(map[string]any{"triggerPhrases": []string{"prod is down"}})
	scan()
	if suggestions() != 0 {
		t.Fatal("history was scanned")
	}
	m := say("Heads up: prod is down")
	scan()
	scan()
	say("prod is down again")
	scan()
	if suggestions() != 1 {
		t.Fatal(suggestions())
	}
	var root core.ID
	var props json.RawMessage
	p.App.DB.QueryRow(ctx, `SELECT root_id,props FROM messages WHERE props ? 'suggestPlaybookId'`).Scan(&root, &props)
	if root != m.ID || !strings.Contains(string(props), pb.String()) {
		t.Fatal(root, string(props))
	}
}
