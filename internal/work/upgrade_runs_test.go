package work

import (
	"strings"
	"sync"
	"testing"
	"time"

	"muster/internal/chat"
	"muster/internal/core"
	"muster/internal/core/coretest"
)

type prEnv struct {
	*upEnv
	book core.ID
}

// prSetup is a team whose dev and prod stages follow a playbook, with chat so that Catch up can be read.
func prSetup(t *testing.T, edit func(*upgradeFlow)) *prEnv {
	e := coretest.New(t, func(a *core.App) {
		chat.Register(a)
		registerPlaybooks(a)
		registerUpgrades(a)
	})
	p := &prEnv{upEnv: &upEnv{pbEnv: &pbEnv{Env: e, alice: e.User("alice"), bob: e.User("bob"), carol: e.User("carol"), gus: e.User("gus")}, up: &upgradeSvc{e.App}}}
	e.Exec(`UPDATE users SET is_guest=true WHERE id=$1`, p.gus.ID)
	p.gus.IsGuest = true
	p.team = e.Team("ops", p.alice, p.bob, p.carol, p.gus)
	p.book = p.playbook(map[string]any{"channel": map[string]any{"mode": "new", "private": true},
		"checklists": []map[string]any{{"name": "Upgrade", "tasks": []map[string]any{{"title": "Back up"}, {"title": "Upgrade"}}}}})
	p.flow(func(f *upgradeFlow) {
		f.Stages[0].PlaybookID, f.Stages[1].PlaybookID = p.book, p.book
		if edit != nil {
			edit(f)
		}
	})
	return p
}

// toDev walks an upgrade to "dev upgraded": approved, then the pause set.
func (p *prEnv) toDev() *upgradeView {
	p.T.Helper()
	u := p.start("GitLab", "18.2.0")
	p.act(200, p.alice, u, "done", "approved", nil)
	p.act(200, p.bob, u, "done", "pause:dev", nil)
	want(p.T, "at dev", u.CurrentID, devStep)
	return u
}

const devStep = "upgraded:dev:18.2.0"

func (p *prEnv) run(code int, who *core.User, u *upgradeView) runDetail {
	p.T.Helper()
	var out runDetail
	path := "/upgrades/" + u.ID.String() + "/runs"
	if code != 200 {
		p.Must(code, who, "POST", path, map[string]any{"step": devStep}, nil)
		return out
	}
	p.Must(200, who, "POST", path, map[string]any{"step": devStep}, &out)
	return out
}
func (p *prEnv) finish(who *core.User, r runDetail) {
	p.T.Helper()
	p.Must(200, who, "POST", "/runs/"+r.ID.String()+"/finish", nil, nil)
}
func (p *prEnv) at(who *core.User, u *upgradeView, step string) *upgradeStep {
	p.T.Helper()
	var out upgradeView
	p.Must(200, who, "GET", "/upgrades/"+u.ID.String(), nil, &out)
	return out.step(step)
}
func (p *prEnv) confirm(code int, who *core.User, u *upgradeView, run core.ID) {
	p.T.Helper()
	p.act(code, who, u, "done", devStep, map[string]any{"run": run})
}

type cuItem struct {
	Type, Offer string
	RunID       core.ID
	OpenTasks   int
}

func (p *prEnv) catchUp(who *core.User) (out []cuItem) {
	p.T.Helper()
	var got struct{ Items []cuItem }
	p.Must(200, who, "GET", "/catch-up", nil, &got)
	for _, i := range got.Items {
		if i.Type == "upgrade" {
			out = append(out, i)
		}
	}
	return out
}

// The whole of one stage: offered, started once, finished, offered again, confirmed by a person.
func TestRunForAnUpgradeStep(t *testing.T) {
	p := prSetup(t, nil)
	u := p.start("GitLab", "18.2.0")
	p.run(409, p.carol, u) // the line is not there yet
	p.act(200, p.alice, u, "done", "approved", nil)
	p.act(200, p.bob, u, "done", "pause:dev", nil)
	want(t, "offered", u.step(devStep).Offer+" "+u.step(devStep).Playbook.Name, "start Incident")
	if c := p.catchUp(p.carol); len(c) != 1 || c[0].Offer != "start" {
		t.Fatalf("catch up: %+v", c)
	}
	if n := p.n(`SELECT count(*) FROM runs`); n != 0 {
		t.Fatal("a run started by itself")
	}
	p.run(403, p.gus, u)

	r := p.run(200, p.carol, u)
	want(t, "name", r.Name, "GitLab 18.2.0 on dev")
	if r.OwnerID != p.carol.ID || r.Upgrade == nil || r.Upgrade.ID != u.ID || r.Upgrade.StepID != devStep || r.Upgrade.Offer {
		t.Fatalf("%+v %+v", r.run, r.Upgrade)
	}
	// Somebody outside the run's private channel learns that there is a run and whose it is, and nothing else.
	st := p.at(p.bob, u, devStep)
	if st.Run == nil || st.Run.CanOpen || st.Run.Name != "" || st.Run.Total != 0 || st.Run.OwnerID != p.carol.ID || st.Offer != "" {
		t.Fatalf("%+v", st.Run)
	}
	var e struct {
		Error core.Error `json:"error"`
	}
	p.Must(409, p.bob, "POST", "/upgrades/"+u.ID.String()+"/runs", map[string]any{"step": devStep}, &e)
	if !strings.Contains(e.Error.Msg, "carol already has a run") {
		t.Fatal(e.Error.Msg)
	}
	p.Must(200, p.carol, "PATCH", "/run-tasks/"+r.Tasks[0].ID.String(), map[string]any{"state": "done"}, nil)
	st = p.at(p.carol, u, devStep)
	if st.Run.Done != 1 || st.Run.Total != 2 || !st.Run.CanOpen {
		t.Fatalf("progress: %+v", st.Run)
	}
	if c := p.catchUp(p.carol); c[0].Offer != "running" || c[0].RunID != r.ID {
		t.Fatalf("catch up: %+v", c)
	}
	p.confirm(409, p.carol, u, r.ID) // not finished

	p.finish(p.carol, r)
	p.reload(u)
	want(t, "finishing marks nothing", u.CurrentID, devStep)
	want(t, "it offers", u.step(devStep).Offer, "confirm")
	if c := p.catchUp(p.carol); c[0].Offer != "confirm" || c[0].OpenTasks != 1 {
		t.Fatalf("catch up: %+v", c)
	}
	var d runDetail
	p.Must(200, p.carol, "GET", "/runs/"+r.ID.String(), nil, &d)
	if !d.Upgrade.Offer {
		t.Fatalf("no offer in the run: %+v", d.Upgrade)
	}
	p.confirm(409, p.carol, u, core.NewID())
	p.confirm(403, p.gus, u, r.ID)
	p.confirm(404, p.User("outsider"), u, r.ID)
	p.confirm(200, p.bob, u, r.ID) // roles are no lock: bob may mark it, and the line says for whom
	st = u.step(devStep)
	want(t, "marked", st.State+" "+st.Mark.For+" "+st.Offer, "done Kubernetes lead ")
	want(t, "on", u.CurrentID, "pause:prod")
	p.confirm(409, p.carol, u, r.ID)

	// Taken back: the old run stays in the history and offers nothing; a new one may be started.
	p.act(200, p.carol, u, "undo", devStep, nil)
	st = u.step(devStep)
	want(t, "after undo", st.Offer+" "+st.Run.Status, "start finished")
	p.confirm(409, p.carol, u, r.ID)
	r2 := p.run(200, p.carol, u)
	if r2.ID == r.ID {
		t.Fatal("the finished run was handed back")
	}
	p.Must(409, p.carol, "POST", "/runs/"+r.ID.String()+"/restore", nil, nil) // two under way to one step
	if n := p.n(`SELECT count(*) FROM upgrade_events WHERE upgrade_id=$1 AND action='run'`, u.ID); n != 2 {
		t.Fatal("runs in the history", n)
	}
}

func TestTwoPeopleStartARunAtOnce(t *testing.T) {
	p := prSetup(t, func(f *upgradeFlow) { f.Stages[0].UpgradeRole = "" })
	p.Exec(`UPDATE playbooks SET definition=jsonb_set(definition,'{channel,private}','false') WHERE id=$1`, p.book)
	u := p.toDev()
	var wg sync.WaitGroup
	var mu sync.Mutex
	got := map[core.ID]int{}
	for _, who := range []*core.User{p.alice, p.bob, p.carol, p.alice, p.bob, p.carol} {
		wg.Go(func() {
			var r runDetail
			c := p.Do(who, "POST", "/upgrades/"+u.ID.String()+"/runs", map[string]any{"step": devStep}, &r)
			mu.Lock()
			defer mu.Unlock()
			if c != 200 {
				t.Errorf("status %d", c)
			}
			got[r.ID]++
		})
	}
	wg.Wait()
	if len(got) != 1 || p.n(`SELECT count(*) FROM runs`) != 1 || p.n(`SELECT count(*) FROM channels WHERE kind='public' AND slug LIKE 'gitlab%'`) != 1 {
		t.Fatalf("everybody should be in the one run: %v", got)
	}
}

// The offer asks for everything that marking by hand along the line does, and goes away by itself.
func TestRunOfferRespectsTheLine(t *testing.T) {
	p := prSetup(t, nil)
	u := p.toDev()
	r := p.run(200, p.carol, u)
	p.finish(p.carol, r)

	p.act(200, p.alice, u, "blocked", devStep, map[string]any{"text": "a license"})
	want(t, "blocked", u.step(devStep).Offer, "")
	p.confirm(409, p.carol, u, r.ID)
	p.act(200, p.alice, u, "unblocked", "", nil)
	want(t, "unblocked", u.step(devStep).Offer, "confirm")

	// A new time for the pause, still to come.
	p.act(200, p.bob, u, "done", "pause:dev", map[string]any{"from": time.Now().Add(48 * time.Hour), "to": time.Now().Add(50 * time.Hour)})
	p.act(200, p.alice, u, "lift", "pause:dev", nil)
	want(t, "lifted before the upgrade: the line is back at the pause", u.CurrentID, "pause:dev")
	p.confirm(409, p.carol, u, r.ID)
	p.act(200, p.bob, u, "done", "pause:dev", map[string]any{"from": time.Now().Add(48 * time.Hour), "to": time.Now().Add(50 * time.Hour)})
	want(t, "the pause has not begun", u.step(devStep).Offer, "")
	p.confirm(409, p.carol, u, r.ID)
	p.act(200, p.bob, u, "undo", "pause:dev", nil)
	p.confirm(409, p.carol, u, r.ID) // no skipping the order
	p.act(200, p.bob, u, "done", "pause:dev", nil)
	want(t, "back", u.step(devStep).Offer, "confirm")

	// A run offers only the step it was for, and nothing once somebody marked that by hand.
	p.act(409, p.carol, u, "done", "upgraded:prod:18.2.0", map[string]any{"run": r.ID})
	p.act(200, p.carol, u, "done", devStep, nil)
	want(t, "marked by hand", u.step(devStep).Offer, "")
	p.confirm(409, p.carol, u, r.ID)
}

func TestRunForAStepWhosePlaybookWasRemoved(t *testing.T) {
	p := prSetup(t, nil)
	other := p.Team("other", p.alice)
	var theirs playbook
	p.Must(200, p.alice, "POST", "/teams/"+other.String()+"/playbooks", map[string]any{"name": "Theirs", "definition": map[string]any{}}, &theirs)
	f := defaultUpgradeFlow()
	f.Version = 1
	f.Stages[0].PlaybookID = theirs.ID
	p.Must(422, p.alice, "PUT", "/teams/"+p.team.String()+"/upgrade-flow", f, nil)

	u := p.toDev()
	p.Must(204, p.alice, "DELETE", "/playbooks/"+p.book.String(), nil, nil)
	st := p.at(p.carol, u, devStep)
	if st.Playbook == nil || !st.Playbook.Removed || st.Playbook.Name != "" || st.Offer != "" || st.State != "now" {
		t.Fatalf("%+v %+v", st, st.Playbook)
	}
	p.run(409, p.carol, u)
	if c := p.catchUp(p.carol); len(c) != 1 || c[0].Offer != "" {
		t.Fatalf("%+v", c)
	}
	// The stages can still be saved as they are, and the step is marked as before.
	f.Stages[0].PlaybookID = p.book
	p.Must(200, p.alice, "PUT", "/teams/"+p.team.String()+"/upgrade-flow", f, nil)
	p.act(200, p.carol, u, "done", devStep, nil)
}

func TestRunInTheUpgradeChannel(t *testing.T) {
	p := prSetup(t, nil)
	ch := p.Channel(p.team, "public", "upgrades", p.alice, p.bob, p.carol)
	named := p.Channel(p.team, "public", "runbooks", p.alice, p.carol)
	p.Exec(`UPDATE playbooks SET definition=jsonb_set(definition,'{channel}',jsonb_build_object('mode','existing','channelId',$2::text)) WHERE id=$1`, p.book, named.String())
	f := defaultUpgradeFlow()
	f.Version, f.ChannelID, f.Stages[0].PlaybookID = 1, ch, p.book
	p.Must(200, p.alice, "PUT", "/teams/"+p.team.String()+"/upgrade-flow", f, nil)
	u := p.toDev()
	if n := p.n(`SELECT count(*) FROM messages WHERE channel_id=$1 AND props->>'upgradeStep'=$2`, ch, devStep); n != 1 {
		t.Fatal("offers in the thread:", n)
	}
	if r := p.run(200, p.carol, u); r.ChannelID != ch {
		t.Fatal("not in the upgrade's channel")
	}
}

// An upgrade cannot be ended while its pause is on: the pause would vanish with it and nobody could lift it.
func TestUpgradeEndsOnlyWithItsPauseLifted(t *testing.T) {
	p := prSetup(t, nil)
	u := p.toDev()
	p.act(409, p.alice, u, "cancel", "", nil)
	var e struct {
		Error core.Error `json:"error"`
	}
	p.Must(409, p.alice, "POST", "/upgrades/"+u.ID.String()+"/events", map[string]any{"action": "cancel"}, &e)
	want(t, "said", e.Error.Msg, "The PAUSE on dev is still on. Lift it, then stop tracking it.")
	p.act(200, p.alice, u, "lift", "pause:dev", nil)
	p.act(200, p.alice, u, "cancel", "", nil)

	v := p.start("Vault", "2.0.0")
	for _, step := range []string{"approved", "pause:dev", "upgraded:dev:2.0.0", "upgraded:prod:2.0.0"} {
		p.act(200, p.alice, v, "done", step, nil)
	}
	p.act(200, p.alice, v, "done", "pause:prod", nil)
	p.act(200, p.alice, v, "lift", "pause:dev", nil)
	p.act(409, p.alice, v, "finish", "", nil)
	p.act(200, p.alice, v, "lift", "pause:prod", nil)
	p.act(200, p.alice, v, "finish", "", nil)
}
