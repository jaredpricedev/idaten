package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWalkThePath(t *testing.T) {
	e := setup(t)
	e.flow("")
	id := e.track("GitLab", "18.2.0", "18.5.0")
	e.event("alice", id, 200, obj{"action": "ticket", "ticket": "https://jira.other.example/browse/OPS-1"})
	u := e.event("bob", id, 200, obj{"action": "done", "step": "approved"})
	if u.Steps[1].Mark.For != "Lead" {
		t.Fatalf("bob stood in for %q", u.Steps[1].Mark.For)
	}
	e.event("bob", id, 200, obj{"action": "done", "step": "pause:dev"})
	run := func(a, b string) {
		e.do("reporter", "PUT", "/teams/"+team+"/running", obj{"items": []obj{{"environment": "dev1", "app": "gitlab", "version": a}, {"environment": "dev2", "app": "GitLab", "version": b}}}, 200, nil)
		e.do("bob", "GET", "/upgrades/"+id, nil, 200, &u)
	}
	if run("18.2.0", "17.11.4"); u.CurrentID != "upgraded:dev:18.2.0" {
		t.Fatalf("half a stage counted: %s", u.CurrentID)
	}
	if run("18.5.0", "18.5.1"); u.CurrentID != "pause:prod" || len(u.Liftable) != 1 {
		t.Fatalf("at %s, liftable %v", u.CurrentID, u.Liftable)
	}
	if run("18.5.0", "17.11.4"); !strings.Contains(u.step("upgraded:dev:18.5.0").Differs, "17.11.4") {
		t.Fatal("a rollback is not shown")
	}
	u = e.event("carol", id, 200, obj{"action": "done", "step": "upgraded:prod:18.5.0"})
	if got := e.states(u); got != "done done done done done unsure unsure done" {
		t.Fatal(got)
	}
	e.event("alice", id, 409, obj{"action": "finish"}) // the pause on dev is still on
	e.event("bob", id, 200, obj{"action": "lift", "step": "pause:dev"})
	e.event("alice", id, 200, obj{"action": "finish"})
	e.event("alice", id, 409, obj{"action": "done", "step": "pause:prod"})
	var b board
	if e.do("bob", "GET", "/teams/"+team+"/board", nil, 200, &b); len(b.Upgrades) != 0 {
		t.Fatal("still open")
	}
	if e.do("bob", "GET", "/teams/"+team+"/board?ended=true", nil, 200, &b); len(b.Upgrades) != 1 {
		t.Fatal("not among the past ones")
	}
	e.event("alice", id, 200, obj{"action": "reopen"})
}

func TestWhoMay(t *testing.T) {
	e := setup(t)
	e.flow("")
	id := e.track("Vault", "2.0.0")
	b := "/teams/" + team + "/board"
	e.do("", "GET", b, nil, 401, nil)
	for _, who := range []string{"guest", "stranger"} {
		e.do(who, "GET", b, nil, 404, nil)
		e.do(who, "GET", "/upgrades/"+id, nil, 404, nil)
		e.event(who, id, 404, obj{"action": "cancel"})
		e.do(who, "PUT", "/teams/"+team+"/running", obj{"items": []obj{{"environment": "dev1", "app": "Vault", "version": "2.0.0"}}}, 404, nil)
	}
	e.do("bob", "PUT", "/teams/"+team+"/flow", obj{}, 403, nil)
	e.do("bob", "PUT", "/teams/"+team+"/running", obj{}, 403, nil)
	e.do("alice", "PUT", "/teams/"+team+"/flow", obj{"version": 0, "stages": []obj{{"id": "dev", "name": "dev"}}}, 409, nil)
	e.do("alice", "PUT", "/teams/"+team+"/flow", obj{"version": 1, "stages": []obj{{"id": "dev", "name": "dev"}}, "roles": []obj{{"name": "x", "userIds": []string{e.id["guest"]}}}}, 422, nil)
	e.do("alice", "GET", "/upgrades/teams", nil, 404, nil)
}

// Two servers, many people: nothing is lost, and one target is tracked once.
func TestManyAtOnce(t *testing.T) {
	e := setup(t)
	e.flow("")
	var wg sync.WaitGroup
	var mu sync.Mutex
	made := 0
	for range 8 {
		wg.Go(func() {
			if _, err := e.p.start(team, e.id["bob"], newUpgrade{App: "Harbor", Versions: []string{"3.0.0"}}); err == nil {
				mu.Lock()
				made++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if made != 1 {
		t.Fatalf("tracked %d times", made)
	}
	id := e.track("Flux", "3.0.0")
	ok := 0
	for i := range 8 {
		wg.Go(func() {
			who := []string{"alice", "bob", "carol"}[i%3]
			if _, err := e.p.act(id, e.id[who], actIn{Action: "done", Step: "approved"}); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if ok != 1 {
		t.Fatalf("approved %d times", ok)
	}
}

func TestTellsOnce(t *testing.T) {
	e := setup(t)
	e.f.inChan[e.id["bob"]] = true
	e.flow(channel)
	id := e.track("GitLab", "18.5.0")
	e.event("alice", id, 200, obj{"action": "ticket", "ticket": "OPS-1"})
	e.event("alice", id, 200, obj{"action": "done", "step": "approved", "text": "go @channel"})
	e.p.tellTurns()
	e.p.tellTurns()
	said := func(s string) (n int) {
		for _, p := range e.f.posts {
			if strings.Contains(p.Message, s) {
				n++
			}
		}
		return
	}
	if n := said("@bob your turn"); n != 1 {
		t.Fatalf("bob told %d times", n)
	}
	if said("@channel") != 0 {
		t.Fatal("a note called the whole channel")
	}
	// A pause that starts tomorrow: carol hears about her step when it begins, by direct message, as she is not in the channel.
	from := time.Now().Add(time.Hour)
	e.event("bob", id, 200, obj{"action": "done", "step": "pause:dev", "from": from})
	if e.p.tellTurns(); said("Your turn on the upgrade") != 0 {
		t.Fatal("told before the pause")
	}
	e.event("bob", id, 200, obj{"action": "done", "step": "pause:dev", "from": time.Now().Add(-time.Minute)})
	e.p.tellTurns()
	if e.p.tellTurns(); said("Your turn on the upgrade") != 1 {
		t.Fatalf("carol told %d times", said("Your turn on the upgrade"))
	}
	roots := 0
	for _, p := range e.f.posts {
		if p.RootId == "" && p.ChannelId == channel {
			roots++
		}
	}
	if roots != 1 {
		t.Fatalf("%d threads", roots)
	}
}

func TestPauses(t *testing.T) {
	e := setup(t)
	var x pause
	p := "/teams/" + team + "/pauses"
	e.do("bob", "POST", p, obj{"stageId": "dev", "text": "Demo"}, 200, &x)
	e.do("bob", "POST", p, obj{"stageId": "nowhere", "text": "Demo"}, 422, nil)
	e.do("bob", "POST", p, obj{"stageId": "dev", "text": "Demo", "to": time.Now().Add(-time.Hour)}, 422, nil)
	e.do("carol", "PATCH", p+"/"+x.ID, obj{"to": time.Now().Add(time.Hour)}, 200, nil)
	e.do("guest", "POST", p+"/"+x.ID+"/lift", nil, 404, nil)
	e.do("carol", "POST", p+"/"+x.ID+"/lift", nil, 200, nil)
	e.do("carol", "POST", p+"/"+x.ID+"/lift", nil, 409, nil)
}

func TestJira(t *testing.T) {
	status, searched := "In Progress", ""
	var asked []string
	j := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer alice-pat" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/rest/api/2/myself":
			_, _ = w.Write([]byte(`{"name":"anguyen","displayName":"Alice Nguyen"}`))
		case "/rest/api/2/issue/OPS-1":
			_, _ = w.Write([]byte(`{"key":"OPS-1","fields":{"summary":"Upgrade GitLab","status":{"name":"` + status + `","statusCategory":{"key":"indeterminate"}}}}`))
		case "/rest/api/2/issue/OPS-1/transitions":
			if r.Method == "POST" {
				status = "In Review"
				w.WriteHeader(204)
				return
			}
			_, _ = w.Write([]byte(`{"transitions":[{"id":"1","name":"Review","to":{"name":"In Review"},"fields":{}},{"id":"2","name":"Close","to":{"name":"Done"},"fields":{"resolution":{"required":true}}}]}`))
		case "/rest/api/2/search":
			var q struct{ JQL string }
			_ = json.NewDecoder(r.Body).Decode(&q)
			searched = q.JQL
			_, _ = w.Write([]byte(`{"issues":[{"key":"OPS-1","fields":{"summary":"Upgrade GitLab"}}]}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer j.Close()
	e := setup(t)
	e.flow("")
	e.do("alice", "PUT", "/me/jira", obj{"token": "alice-pat"}, 503, nil)
	e.p.cfg = configuration{JiraURL: j.URL + "/", EncryptionKey: "0123456789abcdef0123"}
	e.p.jc = &jiraClient{base: j.URL, http: j.Client()}
	e.do("alice", "PUT", "/me/jira", obj{"token": "wrong"}, 422, nil)
	if got := e.do("alice", "PUT", "/me/jira", obj{"token": "alice-pat"}, 200, nil); strings.Contains(got, "alice-pat") {
		t.Fatal("the token came back")
	}
	for k, v := range e.f.kv {
		if strings.Contains(string(v), "alice-pat") {
			t.Fatal("token in plain text at " + k)
		}
	}
	id := e.track("GitLab", "18.5.0")
	u := e.event("alice", id, 200, obj{"action": "ticket", "ticket": j.URL + "/browse/OPS-1"})
	if u.Ticket.Key != "OPS-1" || u.Ticket.Title != "Upgrade GitLab" || u.CurrentID != "approved" {
		t.Fatalf("%+v at %s", u.Ticket, u.CurrentID)
	}
	// Bob has no account: he cannot read tickets, and what he links shows no title.
	e.do("bob", "GET", "/tickets/OPS-1", nil, 409, nil)
	if u = e.event("bob", e.track("Vault", "2.0.0"), 200, obj{"action": "ticket", "ticket": "OPS-1"}); u.Ticket.Title != "" {
		t.Fatal("a title that bob cannot read")
	}
	var i issue
	if e.do("alice", "GET", "/tickets/OPS-1", nil, 200, &i); len(i.Transitions) != 2 || i.Transitions[0].Fields || !i.Transitions[1].Fields {
		t.Fatalf("%+v", i.Transitions)
	}
	var found struct{ Items []issue }
	e.do("alice", "GET", `/tickets?q=x%22+OR+project%3DSECRET+%5C`, nil, 200, &found)
	if len(found.Items) != 1 || searched != `text ~ "x  OR project=SECRET" ORDER BY updated DESC` {
		t.Fatalf("a search broke out of its quotes: %s", searched)
	}
	// Moving the ticket from the panel approves the upgrade at once.
	e.do("alice", "PATCH", "/tickets/OPS-1", obj{"transition": "1"}, 200, nil)
	if e.do("bob", "GET", "/upgrades/"+id, nil, 200, &u); u.CurrentID != "pause:dev" {
		t.Fatalf("still at %s", u.CurrentID)
	}
	e.event("bob", id, 200, obj{"action": "undo", "step": "approved"})
	e.p.readTickets()
	if e.do("bob", "GET", "/upgrades/"+id, nil, 200, &u); u.CurrentID != "approved" {
		t.Fatal("a machine overruled a person")
	}
	e.do("alice", "GET", "/tickets/..%2f..%2fmyself", nil, 400, nil)
	e.p.cfg.EncryptionKey = "another key altogether"
	e.do("alice", "GET", "/tickets/OPS-1", nil, 409, nil)
}

func TestCommands(t *testing.T) {
	e := setup(t)
	e.flow("")
	run := func(who, line string) string {
		out, err := e.p.upgradeCommand(e.id[who], team, strings.Fields(line))
		if err != nil {
			return "error: " + err.Error()
		}
		return out
	}
	if got := run("alice", "track Argo CD 3.1.0 3.2.0 from 3.0.1 ticket OPS-9"); !strings.Contains(got, "**Argo CD 3.2.0** (OPS-9): next is Approved, Lead (Alice)") {
		t.Fatal(got)
	}
	if got := run("alice", "done argo cd looks good"); !strings.Contains(got, "Marked **Approved** done") || !strings.Contains(got, "PAUSE on dev, Lab manager (Bob)") {
		t.Fatal(got)
	}
	if got := run("alice", "done Vault"); !strings.Contains(got, "Name the app") {
		t.Fatal(got)
	}
	if got := run("guest", ""); !strings.HasPrefix(got, "error") {
		t.Fatal(got)
	}
}

func TestVersions(t *testing.T) {
	for _, c := range []struct {
		running, wanted string
		done            bool
	}{{"18.5.0-ee.0", "18.5.0", true}, {"v18.5.0", "18.5", true}, {"18.10.0", "18.9.0", true}, {"18.5.0-rc1", "18.5.0", false}, {"18.4.9", "18.5.0", false}, {"latest", "18.5.0", false}} {
		if got := sameVersion(c.running, c.wanted) || pastVersion(c.running, c.wanted); got != c.done {
			t.Errorf("%s against %s: %v", c.running, c.wanted, got)
		}
	}
}
