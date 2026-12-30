package work

import (
	"context"
	"sync"
	"testing"
	"time"

	"idaten/internal/core"
	"idaten/internal/core/coretest"
	"idaten/test/fakejira/jirafake"

	"net/http/httptest"
)

type upEnv struct {
	*pbEnv
	up   *upgradeSvc
	bot  *core.User
	jira *jirafake.Server
}

func upSetup(t *testing.T) *upEnv {
	var s *upgradeSvc
	fake := jirafake.New()
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	e := coretest.New(t, func(a *core.App) {
		a.Cfg.Jira.URL, a.Cfg.Jira.Flavor = srv.URL, "datacenter"
		a.Messages = pbMessages{a}
		registerJira(a)
		registerUpgrades(a)
		s = &upgradeSvc{a}
	})
	p := &upEnv{pbEnv: &pbEnv{Env: e, alice: e.User("alice"), bob: e.User("bob"), carol: e.User("carol"), gus: e.User("gus")}, up: s, bot: e.User("reporter"), jira: fake}
	e.Exec(`UPDATE users SET is_guest=true WHERE id=$1`, p.gus.ID)
	e.Exec(`UPDATE users SET kind='bot' WHERE id=$1`, p.bot.ID)
	p.team = e.Team("ops", p.alice, p.bob, p.carol, p.gus, p.bot)
	return p
}

func (p *upEnv) flow(edit func(*upgradeFlow)) {
	p.T.Helper()
	f := defaultUpgradeFlow()
	f.ApprovedStatuses = []string{"In Review"}
	f.ApprovedRole = "Lead"
	f.Roles = []upgradeRole{{Name: "Lead", UserIDs: []core.ID{p.alice.ID}}, {Name: "Lab manager", UserIDs: []core.ID{p.bob.ID}}, {Name: "Kubernetes lead", UserIDs: []core.ID{p.carol.ID}}}
	f.Stages[0].Environments, f.Stages[0].PauseRole, f.Stages[0].UpgradeRole = []string{"dev1", "dev2"}, "Lab manager", "Kubernetes lead"
	f.Stages[1].PauseRole, f.Stages[1].UpgradeRole = "Lead", "Kubernetes lead"
	if edit != nil {
		edit(&f)
	}
	p.Must(200, p.alice, "PUT", "/teams/"+p.team.String()+"/upgrade-flow", f, nil)
}
func (p *upEnv) start(app string, versions ...string) *upgradeView {
	p.T.Helper()
	var u upgradeView
	p.Must(201, p.alice, "POST", "/teams/"+p.team.String()+"/upgrades", map[string]any{"app": app, "versions": versions}, &u)
	return &u
}
func (p *upEnv) act(want int, who *core.User, u *upgradeView, action, step string, more map[string]any) {
	p.T.Helper()
	b := map[string]any{"action": action, "step": step}
	for k, v := range more {
		b[k] = v
	}
	var out upgradeView
	if want != 200 {
		p.Must(want, who, "POST", "/upgrades/"+u.ID.String()+"/events", b, nil)
		return
	}
	p.Must(200, who, "POST", "/upgrades/"+u.ID.String()+"/events", b, &out)
	*u = out
}
func (p *upEnv) report(want int, who *core.User, items ...map[string]any) {
	p.T.Helper()
	p.Must(want, who, "PUT", "/teams/"+p.team.String()+"/running", map[string]any{"items": items}, nil)
}
func (p *upEnv) reload(u *upgradeView) {
	p.T.Helper()
	var out upgradeView
	p.Must(200, p.alice, "GET", "/upgrades/"+u.ID.String(), nil, &out)
	*u = out
}
func (p *upEnv) turn(u *upgradeView) string { // who, and for which step
	var out string
	p.App.DB.QueryRow(context.Background(), `SELECT COALESCE(string_agg(x.username||' '||t.step, ',' ORDER BY x.username),'') FROM upgrade_turns t JOIN users x ON x.id=t.user_id WHERE t.upgrade_id=$1`, u.ID).Scan(&out)
	return out
}
func want(t testing.TB, what, got, exp string) {
	t.Helper()
	if got != exp {
		t.Fatalf("%s: got %q, want %q", what, got, exp)
	}
}

// The whole hand-off, with a required stop on the way and versions reported by the clusters.
func TestUpgradeWalksThePath(t *testing.T) {
	p := upSetup(t)
	p.flow(nil)
	u := p.start("GitLab", "18.2.0", "18.5.0")
	want(t, "first", u.CurrentID, "ticket")
	p.act(200, p.alice, u, "ticket", "", map[string]any{"ticket": "https://jira.prod.example/browse/OPS-1"})
	want(t, "a ticket elsewhere needs its approval marked", u.CurrentID, "approved")
	want(t, "turn", p.turn(u), "alice approved")
	p.act(200, p.alice, u, "done", "approved", nil)
	want(t, "turn", p.turn(u), "bob pause:dev")
	p.act(200, p.bob, u, "done", "pause:dev", nil)
	want(t, "turn", p.turn(u), "carol upgraded:dev:18.2.0")

	p.report(200, p.bot, map[string]any{"environment": "dev1", "app": "gitlab", "version": "v18.2.0-ee.0"})
	p.reload(u)
	want(t, "one environment is not the stage", u.CurrentID, "upgraded:dev:18.2.0")
	p.report(200, p.bot, map[string]any{"environment": "dev2", "app": "gitlab", "versions": []string{"17.11.4", "18.2.0"}})
	p.reload(u)
	want(t, "a rollout under way is not done", u.CurrentID, "upgraded:dev:18.2.0")
	p.report(200, p.bot, map[string]any{"environment": "dev2", "app": "gitlab", "version": "18.2.0"})
	p.reload(u)
	want(t, "both environments", u.CurrentID, "upgraded:dev:18.5.0")
	p.report(200, p.bot, map[string]any{"environment": "dev1", "app": "gitlab", "version": "18.5.0"}, map[string]any{"environment": "dev2", "app": "gitlab", "version": "18.5.0"})
	p.reload(u)
	want(t, "prod", u.CurrentID, "pause:prod")
	if len(u.Liftable) != 1 || u.Liftable[0] != "pause:dev" {
		t.Fatalf("dev is upgraded and its pause is still on: %v", u.Liftable)
	}
	want(t, "two people have something to do", p.turn(u), "alice pause:prod,bob pause:dev")
	p.act(200, p.bob, u, "lift", "pause:dev", nil)
	want(t, "turn", p.turn(u), "alice pause:prod")

	// A machine that later says otherwise does not take the step back; it is said beside it.
	p.report(200, p.bot, map[string]any{"environment": "dev2", "app": "gitlab", "version": "18.2.0"})
	p.reload(u)
	if s := u.step("upgraded:dev:18.5.0"); s.State != "done" || s.Differs == "" {
		t.Fatalf("a rollback is not shown: %+v", s)
	}
	p.act(409, p.alice, u, "finish", "", nil)
	for _, s := range []string{"pause:prod", "upgraded:prod:18.2.0", "upgraded:prod:18.5.0"} {
		p.act(200, p.alice, u, "done", s, nil)
	}
	p.act(200, p.alice, u, "lift", "pause:prod", nil)
	p.act(200, p.alice, u, "finish", "", nil)
	want(t, "nobody's turn", p.turn(u), "")
}

func TestUpgradeAssumesNothing(t *testing.T) {
	p := upSetup(t)
	p.flow(nil)
	u := p.start("Vault", "2.0.0")
	p.act(200, p.carol, u, "done", "upgraded:dev:2.0.0", map[string]any{"text": "went well"})
	want(t, "passed over", u.step("approved").State+" "+u.step("pause:dev").State, "unsure unsure")
	want(t, "next", u.CurrentID, "pause:prod")
	p.act(200, p.carol, u, "done", "approved", nil)
	want(t, "marked for the lead by somebody else", u.step("approved").Mark.For, "Lead")
	p.act(409, p.alice, u, "done", "approved", nil)

	// A pause agreed for next week: the upgrade is next, and its turn starts with the pause.
	from, to := time.Now().Add(72*time.Hour), time.Now().Add(80*time.Hour)
	p.act(200, p.alice, u, "done", "pause:prod", map[string]any{"from": from, "to": to})
	want(t, "next", u.CurrentID, "upgraded:prod:2.0.0")
	if u.StartsAt == nil || !u.StartsAt.Equal(from) {
		t.Fatal("the window is not on the next step")
	}
	if n := p.n(`SELECT count(*) FROM upgrade_turns WHERE upgrade_id=$1 AND starts_at>now()+interval '70 hours'`, u.ID); n != 1 {
		t.Fatal("told days too early")
	}
	p.act(422, p.alice, u, "done", "pause:prod", map[string]any{"from": to, "to": from})
	p.act(422, p.alice, u, "blocked", "upgraded:prod:2.0.0", nil)
	p.act(200, p.alice, u, "blocked", "upgraded:prod:2.0.0", map[string]any{"text": "a license key"})
	want(t, "nobody is asked while it waits", p.turn(u), "")
	p.act(200, p.alice, u, "unblocked", "", nil)
	want(t, "turn", p.turn(u), "carol upgraded:prod:2.0.0")
	// Taken back after a lift: the old pause is over.
	p.act(200, p.alice, u, "done", "pause:prod", map[string]any{})
	p.act(200, p.carol, u, "done", "upgraded:prod:2.0.0", nil)
	p.act(200, p.alice, u, "lift", "pause:prod", nil)
	p.act(200, p.carol, u, "undo", "upgraded:prod:2.0.0", nil)
	want(t, "it needs a new pause", u.CurrentID, "pause:prod")
}

func TestUpgradeReadsJira(t *testing.T) {
	p := upSetup(t)
	p.flow(nil)
	var st jiraStatusOut
	p.Must(200, p.alice, "PUT", "/jira/account", map[string]any{"token": "alice-pat"}, &st)
	key := ""
	var found struct{ Items []JiraIssue }
	p.Must(200, p.alice, "GET", "/jira/issues?jql="+"project%3DPLAT%20AND%20status%3D%22In%20Progress%22", nil, &found)
	key = found.Items[0].Key
	u := p.start("Kubernetes", "1.34.1")
	p.act(200, p.alice, u, "ticket", "", map[string]any{"ticket": key})
	if u.Ticket.Title == "" || u.CurrentID != "approved" {
		t.Fatalf("ticket not read: %+v at %s", u.Ticket, u.CurrentID)
	}
	i := found.Items[0]
	i.Status, i.Updated = "In Review", i.Updated.Add(time.Hour)
	ticketChanged(context.Background(), p.App, i)
	p.reload(u)
	want(t, "the approval moved the line", u.CurrentID, "pause:dev")
	i.Status, i.StatusCategory, i.Updated = "Done", "done", i.Updated.Add(time.Hour)
	ticketChanged(context.Background(), p.App, i)
	p.reload(u)
	want(t, "a ticket moves on after its approval", u.step("approved").State+u.step("approved").Differs, "done")
	i.Status, i.StatusCategory, i.Updated = "To Do", "todo", i.Updated.Add(time.Hour)
	ticketChanged(context.Background(), p.App, i)
	p.reload(u)
	want(t, "back to the start is said", u.step("approved").Differs, "Jira says To Do")
	p.act(200, p.alice, u, "ticket", "", map[string]any{"ticket": "PLAT-9999"})
	want(t, "another ticket needs its own approval", u.CurrentID, "approved")
	// Bob has no Jira account here: he can link a key and learns nothing about it.
	p.act(200, p.bob, u, "ticket", "", map[string]any{"ticket": key})
	want(t, "no title through the back door", u.Ticket.Title+u.Ticket.Status, "")
}

type jiraStatusOut struct {
	Linked bool `json:"linked"`
}

func TestUpgradeAccess(t *testing.T) {
	p := upSetup(t)
	out := p.User("outsider")
	u := p.start("Cilium", "1.18.0")
	team, id := "/teams/"+p.team.String(), "/upgrades/"+u.ID.String()
	for who, code := range map[*core.User]int{out: 404, p.gus: 403} {
		p.Must(code, who, "GET", team+"/upgrades", nil, nil)
		p.Must(code, who, "GET", id, nil, nil)
		p.Must(code, who, "POST", id+"/events", map[string]any{"action": "cancel"}, nil)
		p.Must(code, who, "POST", team+"/pauses", map[string]any{"stageId": "dev", "text": "x"}, nil)
		p.Must(code, who, "PUT", team+"/running", map[string]any{"items": []any{}}, nil)
	}
	p.Must(403, p.bob, "PUT", team+"/upgrade-flow", defaultUpgradeFlow(), nil)
	p.report(403, p.bob, map[string]any{"environment": "dev1", "app": "Cilium", "version": "1.18.0"})
	f := defaultUpgradeFlow()
	f.Roles = []upgradeRole{{Name: "Lead", UserIDs: []core.ID{out.ID}}}
	p.Must(422, p.alice, "PUT", team+"/upgrade-flow", f, nil)
	p.Must(422, p.alice, "POST", team+"/upgrades", map[string]any{"app": "x", "versions": []string{"2.0", "1.0"}}, nil)

	var ps pauseView
	p.Must(201, p.bob, "POST", team+"/pauses", map[string]any{"stageId": "dev", "text": "demo"}, &ps)
	p.Must(404, out, "POST", "/pauses/"+ps.ID+"/lift", nil, nil)
	p.Must(204, p.carol, "POST", "/pauses/"+ps.ID+"/lift", nil, nil)
	p.Must(409, p.carol, "POST", "/pauses/"+ps.ID+"/lift", nil, nil)
}

func TestUpgradeRaces(t *testing.T) {
	p := upSetup(t)
	p.flow(nil)
	var wg sync.WaitGroup
	var mu sync.Mutex
	count := map[int]int{}
	for range 6 {
		wg.Go(func() {
			c := p.Do(p.alice, "POST", "/teams/"+p.team.String()+"/upgrades", map[string]any{"app": "Vault", "versions": []string{"2.0.0"}}, nil)
			mu.Lock()
			count[c]++
			mu.Unlock()
		})
	}
	wg.Wait()
	if count[201] != 1 || count[409] != 5 {
		t.Fatalf("started more than once: %v", count)
	}
	u := p.start("GitLab", "18.5.0")
	count = map[int]int{}
	for _, who := range []*core.User{p.alice, p.bob, p.carol, p.alice, p.bob} {
		wg.Go(func() {
			c := p.Do(who, "POST", "/upgrades/"+u.ID.String()+"/events", map[string]any{"action": "done", "step": "approved"}, nil)
			mu.Lock()
			count[c]++
			mu.Unlock()
		})
	}
	wg.Wait()
	if count[200] != 1 || count[409] != 4 {
		t.Fatalf("one step, many marks: %v", count)
	}
	// Two admins edit the stages; the second is told.
	f := defaultUpgradeFlow()
	f.Version = 1
	p.Must(200, p.alice, "PUT", "/teams/"+p.team.String()+"/upgrade-flow", f, nil)
	p.Must(409, p.alice, "PUT", "/teams/"+p.team.String()+"/upgrade-flow", f, nil)
}

func TestUpgradeTellsOnceInItsThread(t *testing.T) {
	p := upSetup(t)
	ch := p.Channel(p.team, "public", "upgrades", p.alice, p.bob, p.carol)
	p.flow(func(f *upgradeFlow) { f.ChannelID = ch })
	u := p.start("Vault", "2.0.0")
	p.act(200, p.carol, u, "done", "approved", nil) // the ticket is skipped, and bob is next
	for range 3 {
		if err := p.up.tellTurns(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n := p.n(`SELECT count(*) FROM messages WHERE channel_id=$1 AND body LIKE '%@bob your turn: **PAUSE on dev**%'`, ch); n != 1 {
		t.Fatalf("told %d times", n)
	}
	if n := p.n(`SELECT count(DISTINCT COALESCE(root_id,id)) FROM messages WHERE channel_id=$1 AND props ? 'upgradeId'`, ch); n != 1 {
		t.Fatalf("%d threads for one upgrade", n)
	}
}

func TestVersions(t *testing.T) {
	for _, c := range []struct {
		running, wanted string
		same, past      bool
	}{
		{"v18.5.0-ee.0", "18.5.0", true, false}, {"18.5.0.112764-community", "18.5.0", true, true}, {"18.5.0-rc1", "18.5.0", false, false}, {"18.5.0-ee.0", "18.5.0-ee.1", false, false}, {"18.5.0-ee.10", "18.5.0-ee.2", false, true},
		{"18.10.0", "18.9.1", false, true}, {"18.2", "18.2.0", true, false}, {"1.33.5+k3s1", "1.33.5", true, false}, {"18.50.0", "18.5", false, true}, {"latest", "1.0.0", false, false},
	} {
		if s, n := sameVersion(c.running, c.wanted), pastVersion(c.running, c.wanted); s != c.same || n != c.past {
			t.Errorf("%s against %s: same %v past %v", c.running, c.wanted, s, n)
		}
	}
}
