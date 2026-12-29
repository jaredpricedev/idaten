package work

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"muster/internal/core"
)

type runList struct {
	Items     []runningVersion            `json:"items"`
	Users     []core.WireUser             `json:"users"`
	Decisions map[string]*runningDecision `json:"decisions"`
}

func (p *upEnv) path(more string) string { return "/teams/" + p.team.String() + "/running" + more }
func (p *upEnv) list(who *core.User, query string) runList {
	p.T.Helper()
	var l runList
	p.Must(200, who, "GET", p.path(query), nil, &l)
	return l
}
func (p *upEnv) one(env, app string) runningVersion {
	p.T.Helper()
	for _, r := range p.list(p.alice, "").Items {
		if r.Environment == env && r.App == app {
			return r
		}
	}
	p.T.Fatalf("no entry for %s %s", env, app)
	return runningVersion{}
}
func (p *upEnv) history(env, app, cursor string) ([]runningHistoryItem, string) {
	p.T.Helper()
	var out struct {
		Items      []runningHistoryItem
		NextCursor string
	}
	p.Must(200, p.alice, "GET", p.path("/history?"+url.Values{"environment": {env}, "app": {app}, "cursor": {cursor}}.Encode()), nil, &out)
	return out.Items, out.NextCursor
}
func (p *upEnv) count(sql string, a ...any) (n int) {
	p.T.Helper()
	if err := p.App.DB.QueryRow(context.Background(), sql, a...).Scan(&n); err != nil {
		p.T.Fatal(err)
	}
	return n
}
func (p *upEnv) events() int {
	return p.count(`SELECT count(*) FROM events WHERE type='running.changed'`)
}
func digest(c string) string { return "sha256:" + strings.Repeat(c, 64) }

type item = map[string]any

func gitlab(more ...any) item {
	i := item{"environment": "dev1", "app": "GitLab", "version": "18.2.0"}
	for n := 0; n+1 < len(more); n += 2 {
		i[more[n].(string)] = more[n+1]
	}
	return i
}

func TestRunningOldReportersUnchanged(t *testing.T) {
	p := upSetup(t)
	var out map[string]int
	send := func(items ...item) int {
		p.Must(200, p.bot, "PUT", p.path(""), item{"items": items}, &out)
		return out["changed"]
	}
	if n := send(gitlab(), item{"environment": "dev2", "app": "GitLab", "version": "18.2.0"}); n != 1 {
		t.Fatalf("changed counts apps: %d", n)
	}
	r := p.one("dev1", "GitLab")
	if r.State != "unknown" || r.StateSince != nil || r.HealthySince != nil || len(r.Digests) != 0 || r.ReporterID != p.bot.ID || !r.OwnerID.IsZero() {
		t.Fatalf("a versions-only report: %+v", r)
	}
	var board struct{ Running []runningVersion }
	p.Must(200, p.alice, "GET", "/teams/"+p.team.String()+"/upgrades", nil, &board)
	if len(board.Running) != 2 || board.Running[0].Versions[0] != "18.2.0" {
		t.Fatalf("the upgrade screen still reads them: %+v", board.Running)
	}
	if n := send(gitlab()); n != 0 {
		t.Fatalf("the same again changes nothing: %d", n)
	}
	if n := send(gitlab("version", "18.5.0")); n != 1 {
		t.Fatalf("a new version: %d", n)
	}
	p.report(400, p.bot, item{"environment": "dev1", "app": "GitLab"})
	p.report(400, p.bot, gitlab("version", "18 5"))
}

func TestRunningReportRefusesBadInput(t *testing.T) {
	p := upSetup(t)
	p.report(400, p.bot, gitlab("digest", "sha256:abc"))
	p.report(400, p.bot, gitlab("digest", "sha512:"+strings.Repeat("a", 64)))
	p.report(400, p.bot, gitlab("state", "Healthy"))
	many := []string{}
	for i := range 11 {
		many = append(many, digest(fmt.Sprintf("%x", i)))
	}
	p.report(400, p.bot, gitlab("digests", many))
	p.report(200, p.bot, gitlab("digests", many[:10]))
	p.report(200, p.bot, gitlab("digest", "SHA256:"+strings.Repeat("A", 64)))
	if d := p.one("dev1", "GitLab").Digests; !slices.Equal(d, []string{digest("a")}) {
		t.Fatalf("kept as written in lower case: %v", d)
	}
}

func TestRunningStateAndHealthySince(t *testing.T) {
	p := upSetup(t)
	p.report(200, p.bot, gitlab("digest", digest("a"), "state", "progressing"))
	r := p.one("dev1", "GitLab")
	if r.State != "progressing" || r.StateSince == nil || r.HealthySince != nil {
		t.Fatalf("%+v", r)
	}
	p.report(200, p.bot, gitlab("digest", digest("a"), "state", "healthy"))
	first := p.one("dev1", "GitLab")
	if first.HealthySince == nil || !first.ChangedAt.Equal(r.ChangedAt) {
		t.Fatalf("healthy starts now, the image is as old as before: %+v", first)
	}
	// Reports that say the same, with and without the parts that may be left out.
	p.report(200, p.bot, gitlab("digest", digest("a"), "state", "healthy"))
	p.report(200, p.bot, gitlab())
	again := p.one("dev1", "GitLab")
	if again.State != "healthy" || !again.HealthySince.Equal(*first.HealthySince) || !slices.Equal(again.Digests, []string{digest("a")}) || !again.ReportedAt.Equal(first.ReportedAt) {
		t.Fatalf("a report that changes nothing: %+v then %+v", first, again)
	}
	if p.events() != 2 || p.count(`SELECT count(*) FROM running_events`) != 2 {
		t.Fatalf("one event and one history row per real change: %d events", p.events())
	}
	// The time of the last report moves at most once a minute.
	p.Exec(`UPDATE running_versions SET reported_at=now()-interval '2 minutes'`)
	p.report(200, p.bot, gitlab())
	if at := p.one("dev1", "GitLab").ReportedAt; time.Since(at) > 30*time.Second {
		t.Fatalf("the report time stayed at %v", at)
	}
	if p.events() != 2 {
		t.Fatal("a later report of the same is no change")
	}
	// A new digest under the same tag is a new image.
	p.report(200, p.bot, gitlab("digest", digest("b")))
	r = p.one("dev1", "GitLab")
	if r.State != "unknown" || r.HealthySince != nil || !r.ChangedAt.After(first.ChangedAt) || !slices.Equal(r.Digests, []string{digest("b")}) {
		t.Fatalf("new digest: %+v", r)
	}
	// A new version without a digest drops the old digest.
	p.report(200, p.bot, gitlab("state", "healthy"))
	healthy := p.one("dev1", "GitLab")
	p.report(200, p.bot, gitlab("version", "18.5.0", "state", "healthy"))
	r = p.one("dev1", "GitLab")
	if len(r.Digests) != 0 || r.HealthySince == nil || !r.HealthySince.After(*healthy.HealthySince) {
		t.Fatalf("healthy since restarts for a new version: %+v", r)
	}
	p.report(200, p.bot, gitlab("version", "18.5.0", "state", "failing"))
	p.report(200, p.bot, gitlab("version", "18.5.0", "state", "healthy"))
	if after := p.one("dev1", "GitLab"); !after.HealthySince.After(*r.HealthySince) {
		t.Fatal("healthy since starts again after failing")
	}
}

func TestRunningSameEntryTwiceInOneReport(t *testing.T) {
	p := upSetup(t)
	p.report(200, p.bot, gitlab(), gitlab("version", "18.5.0", "state", "healthy"))
	r := p.one("dev1", "GitLab")
	if r.State != "healthy" || !slices.Equal(r.Versions, []string{"18.5.0"}) || p.events() != 1 {
		t.Fatalf("the last one counts, once: %+v, %d events", r, p.events())
	}
}

// An older server changes only the versions; the digest and state of the old version must not stay with the new one.
func TestRunningOldServerBesideNewSchema(t *testing.T) {
	p := upSetup(t)
	p.report(200, p.bot, gitlab("digest", digest("a"), "state", "healthy"))
	p.Exec(`INSERT INTO running_versions(team_id,environment,app,versions,reporter_id) VALUES($1,'dev1','GitLab','{18.2.0}',$2)
		ON CONFLICT(team_id,environment,app) DO UPDATE SET versions='{18.2.0}',reported_at=now()`, p.team, p.bot.ID)
	if r := p.one("dev1", "GitLab"); r.State != "healthy" || len(r.Digests) != 1 {
		t.Fatalf("the same version: %+v", r)
	}
	p.Exec(`UPDATE running_versions SET versions='{18.5.0}',reported_at=now()`)
	if r := p.one("dev1", "GitLab"); r.State != "unknown" || r.HealthySince != nil || len(r.Digests) != 0 {
		t.Fatalf("another version: %+v", r)
	}
}

func TestRunningFlappingKeepsVersionHistory(t *testing.T) {
	p := upSetup(t)
	for _, v := range []string{"18.0.0", "18.1.0", "18.2.0"} {
		p.report(200, p.bot, gitlab("version", v))
	}
	for i := range 90 {
		p.report(200, p.bot, gitlab("version", "18.2.0", "state", []string{"healthy", "failing"}[i%2]))
	}
	kind := func(w string) int { return p.count(`SELECT count(*) FROM running_events WHERE what=$1`, w) }
	if kind("version") != 3 || kind("state") != 60 {
		t.Fatalf("versions %d, states %d", kind("version"), kind("state"))
	}
	first, next := p.history("dev1", "GitLab", "")
	rest, end := p.history("dev1", "GitLab", next)
	all := append(first, rest...)
	if len(first) != 50 || next == "" || end != "" || len(all) != 63 || all[62].What != "version" || all[62].Versions[0] != "18.0.0" || all[0].State != "failing" || all[0].UserID != p.bot.ID {
		t.Fatalf("pages of the history: %d then %d, %q %q", len(first), len(rest), next, end)
	}
}

func TestRunningHistoryLimits(t *testing.T) {
	p := upSetup(t)
	p.report(200, p.bot, gitlab())
	p.report(200, p.bot, item{"environment": "dev2", "app": "GitLab", "version": "18.2.0"})
	for i := range 105 {
		p.report(200, p.bot, gitlab("version", "19.0."+strconv.Itoa(i)))
	}
	if n := p.count(`SELECT count(*) FROM running_events WHERE environment='dev1'`); n != 100 {
		t.Fatalf("version rows kept: %d", n)
	}
	if n := p.count(`SELECT count(*) FROM running_events WHERE environment='dev2'`); n != 1 {
		t.Fatalf("the other environment has its own: %d", n)
	}
	total := 0
	for _, n := range runningKeep {
		total += n
	}
	if total != 200 {
		t.Fatalf("the shares add up to %d, not 200", total)
	}
	p.Exec(`UPDATE running_events SET at=now()-interval '401 days' WHERE environment='dev2'`)
	if items, _ := p.history("dev2", "GitLab", ""); len(items) != 0 {
		t.Fatal("nothing older than 400 days is shown")
	}
	p.Exec(`UPDATE running_versions SET reported_at=now()`)
	items := []item{}
	for i := range 500 {
		items = append(items, item{"environment": "e", "app": "a" + strconv.Itoa(i), "version": "1.0"})
	}
	p.report(200, p.bot, items...)
	p.Exec(`INSERT INTO running_versions(team_id,environment,app,versions) SELECT $1,'f','a'||n,'{1}' FROM generate_series(1,4498) n`, p.team)
	p.report(409, p.bot, item{"environment": "g", "app": "one-more", "version": "1.0"})
	p.report(200, p.bot, gitlab("version", "20.0")) // a full record still takes changes
}

func TestRunningWhoMayDoWhat(t *testing.T) {
	p := upSetup(t)
	outsider := p.User("mallory")
	p.Team("other", outsider)
	p.report(403, p.bob, gitlab())
	p.report(404, outsider, gitlab())
	p.report(403, p.gus, gitlab())
	p.report(200, p.alice, gitlab()) // a team admin
	p.report(200, p.bot, gitlab())
	edit := item{"environment": "dev1", "app": "GitLab", "ownerId": p.bob.ID}
	for _, x := range []struct {
		who  *core.User
		want int
	}{{p.gus, 403}, {outsider, 404}, {p.carol, 200}} {
		p.Must(x.want, x.who, "PATCH", p.path(""), edit, nil)
		p.Must(x.want, x.who, "GET", p.path(""), nil, nil)
		p.Must(x.want, x.who, "GET", p.path("/history?environment=dev1&app=GitLab"), nil, nil)
	}
	for _, who := range []core.ID{p.gus.ID, outsider.ID, p.bot.ID, core.NewID()} {
		p.Must(422, p.alice, "PATCH", p.path(""), item{"environment": "dev1", "app": "GitLab", "ownerId": who}, nil)
	}
	p.Must(404, p.alice, "PATCH", p.path(""), item{"environment": "prod", "app": "GitLab", "ownerId": p.bob.ID}, nil)
	p.Must(404, p.alice, "GET", p.path("/history?environment=prod&app=GitLab"), nil, nil)
	p.Must(400, p.alice, "PATCH", p.path(""), item{"environment": "dev1", "app": "GitLab"}, nil)
}

func TestRunningOwner(t *testing.T) {
	p := upSetup(t)
	p.report(200, p.bot, gitlab("state", "healthy"))
	set := func(owner any) runningVersion {
		var r runningVersion
		p.Must(200, p.alice, "PATCH", p.path(""), item{"environment": "dev1", "app": "GitLab", "ownerId": owner}, &r)
		return r
	}
	before := p.events()
	if r := set(p.bob.ID); r.OwnerID != p.bob.ID || r.HealthySince == nil {
		t.Fatalf("%+v", r)
	}
	set(p.bob.ID)
	if p.events() != before+1 {
		t.Fatal("setting the same owner again is no change")
	}
	// Reports keep the owner.
	p.report(200, p.bot, gitlab("version", "18.5.0"))
	if p.one("dev1", "GitLab").OwnerID != p.bob.ID {
		t.Fatal("a report took the owner away")
	}
	l := p.list(p.alice, "")
	if len(l.Users) != 2 {
		t.Fatalf("the owner and the reporter: %d", len(l.Users))
	}
	if r := set(nil); !r.OwnerID.IsZero() {
		t.Fatal("null clears")
	}
	h, _ := p.history("dev1", "GitLab", "")
	if h[0].What != "owner" || !h[0].OwnerID.IsZero() || h[0].UserID != p.alice.ID || h[2].OwnerID != p.bob.ID {
		t.Fatalf("%+v", h)
	}
	if n := p.count(`SELECT count(*) FROM audit_log WHERE action='running.owner'`); n != 2 {
		t.Fatalf("audit rows: %d", n)
	}
}

func (p *upEnv) message(ch core.ID, by *core.User, body, mark string) core.ID {
	p.T.Helper()
	id := core.NewID()
	props := "{}"
	if mark != "" {
		props = `{"mark":{"kind":"` + mark + `"}}`
	}
	p.Exec(`INSERT INTO messages(id,seq,channel_id,user_id,body,props) VALUES($1,nextval('message_seq'),$2,$3,$4,$5::jsonb)`, id, ch, by.ID, body, props)
	return id
}

func TestRunningDecision(t *testing.T) {
	p := upSetup(t)
	open := p.Channel(p.team, "public", "platform", p.alice, p.bob)
	closed := p.Channel(p.team, "private", "leads", p.alice)
	p.report(200, p.bot, gitlab())
	set := func(want int, who *core.User, id any) {
		t.Helper()
		p.Must(want, who, "PATCH", p.path(""), item{"environment": "dev1", "app": "GitLab", "decisionId": id}, nil)
	}
	secret := p.message(closed, p.alice, "## We go to **18.5** next week\nBecause of the fix.", "decision")
	set(422, p.alice, p.message(open, p.alice, "just talk", ""))
	set(422, p.alice, p.message(open, p.alice, "an answer", "answer"))
	set(404, p.bob, secret) // bob cannot read it
	set(404, p.alice, core.NewID())
	set(200, p.alice, secret)

	l := p.list(p.alice, "")
	d := l.Decisions[secret.String()]
	if l.Items[0].DecisionID != secret || d == nil || d.Text != "We go to 18.5 next week" || d.ChannelID != closed || d.Ended {
		t.Fatalf("%+v %+v", l.Items[0], d)
	}
	l = p.list(p.bob, "")
	if !l.Items[0].DecisionID.IsZero() || len(l.Decisions) != 0 {
		t.Fatalf("bob sees it: %+v", l)
	}
	var board struct{ Running []runningVersion }
	p.Must(200, p.bob, "GET", "/teams/"+p.team.String()+"/upgrades", nil, &board)
	if !board.Running[0].DecisionID.IsZero() {
		t.Fatal("the upgrade board gives the id away")
	}
	var raw json.RawMessage
	p.Must(200, p.bob, "GET", p.path("/history?environment=dev1&app=GitLab"), nil, &raw)
	if strings.Contains(string(raw), secret.String()) {
		t.Fatalf("the history gives the id away: %s", raw)
	}
	// Changing only the owner does not touch a decision the caller cannot see, and does not return it.
	var r runningVersion
	p.Must(200, p.bob, "PATCH", p.path(""), item{"environment": "dev1", "app": "GitLab", "ownerId": p.bob.ID}, &r)
	if !r.DecisionID.IsZero() || p.one("dev1", "GitLab").DecisionID != secret {
		t.Fatalf("%+v", r)
	}
	p.Exec(`UPDATE messages SET props=jsonb_set(props,'{mark,ended}',to_jsonb(now())) WHERE id=$1`, secret)
	if d := p.list(p.alice, "").Decisions[secret.String()]; d == nil || !d.Ended {
		t.Fatalf("ended: %+v", d)
	}
	p.Exec(`UPDATE messages SET props='{}' WHERE id=$1`, secret)
	if d := p.list(p.alice, "").Decisions[secret.String()]; d == nil || !d.Ended {
		t.Fatalf("a mark that was removed no longer stands: %+v", d)
	}
	p.Exec(`UPDATE messages SET deleted_at=now() WHERE id=$1`, secret)
	if l := p.list(p.alice, ""); !l.Items[0].DecisionID.IsZero() {
		t.Fatal("a deleted message")
	}
	set(200, p.alice, nil)
}

func TestRunningFilters(t *testing.T) {
	p := upSetup(t)
	p.report(200, p.bot,
		gitlab("state", "healthy", "digest", digest("c")),
		item{"environment": "dev2", "app": "GitLab", "version": "18.5.0", "state": "failing"},
		item{"environment": "prod", "app": "Vault", "version": "1.17.2", "state": "healthy"})
	p.Must(200, p.alice, "PATCH", p.path(""), item{"environment": "dev1", "app": "GitLab", "ownerId": p.alice.ID}, nil)
	p.Must(200, p.alice, "PATCH", p.path(""), item{"environment": "dev2", "app": "GitLab", "ownerId": p.bob.ID}, nil)
	for query, want := range map[string]string{
		"":                            "dev1 GitLab, dev2 GitLab, prod Vault",
		"?owner=me":                   "dev1 GitLab",
		"?owner=" + p.bob.ID.String(): "dev2 GitLab",
		"?owner=none":                 "prod Vault",
		"?state=healthy":              "dev1 GitLab, prod Vault",
		"?state=healthy&owner=none":   "prod Vault",
		"?q=vault":                    "prod Vault",
		"?q=18.5":                     "dev2 GitLab",
		"?q=ccccccc":                  "dev1 GitLab",
		"?q=bob":                      "dev2 GitLab",
		"?q=nothing":                  "",
	} {
		l := p.list(p.alice, query)
		got := []string{}
		for _, r := range l.Items {
			got = append(got, r.Environment+" "+r.App)
		}
		slices.Sort(got)
		if strings.Join(got, ", ") != want {
			t.Errorf("%q: got %q, want %q", query, strings.Join(got, ", "), want)
		}
	}
	p.Must(422, p.alice, "GET", p.path("?state=ok"), nil, nil)
	p.Must(422, p.alice, "GET", p.path("?owner=somebody"), nil, nil)
	var raw json.RawMessage
	p.Must(200, p.alice, "GET", p.path("?q=nothing"), nil, &raw)
	if strings.Contains(string(raw), "null") {
		t.Fatalf("lists are never null: %s", raw)
	}
}

// The script in docs/INTEGRATIONS.md turns what kubectl prints into a report. Its jq part runs here on a small sample.
func TestRunningReportScript(t *testing.T) {
	jq, err := exec.LookPath("jq")
	if err != nil {
		t.Skip("no jq")
	}
	doc, err := os.ReadFile("../../docs/INTEGRATIONS.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(doc), "<<'JQ'\n")
	prog, _, ok2 := strings.Cut(rest, "\nJQ\n")
	if !ok || !ok2 {
		t.Fatal("no jq program in the script")
	}
	cmd := exec.Command(jq, "-cs", "--arg", "env", "dev1", "-f", "/dev/stdin", "testdata/running-workloads.json", "testdata/running-pods.json")
	cmd.Stdin = strings.NewReader(prog)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("jq: %v %s", err, out)
	}
	var got struct{ Items []runningItem }
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	said := []string{}
	for _, i := range got.Items {
		if err := i.check(); err != nil {
			t.Fatalf("Muster would refuse %+v: %v", i, err)
		}
		short := []string{}
		for _, d := range i.Digests {
			short = append(short, d[7:8])
		}
		said = append(said, fmt.Sprintf("%s %s %s %s %s", i.Environment, i.App, strings.Join(i.Versions, "+"), strings.Join(short, "+"), i.State))
	}
	want := []string{
		"dev1 GitLab 18.2.0+18.5.0 a+b progressing", // a rollout under way: both versions and both digests
		"dev1 Ingress 1.11.3 c healthy",
		"dev1 Runner 18.2.0 d failing", // a pod that cannot start
		"dev1 Vault 1.17.2 e healthy",  // the image is named by digest; the version comes from the label
	}
	if !slices.Equal(said, want) {
		t.Fatalf("got\n%s", strings.Join(said, "\n"))
	}
}

// Events name apps, which guests may not see.
func TestRunningNewsNotForGuests(t *testing.T) {
	p := upSetup(t)
	p.report(200, p.bot, gitlab())
	var audience, data string
	if err := p.App.DB.QueryRow(context.Background(), `SELECT audience,data::text FROM events WHERE type='running.changed'`).Scan(&audience, &data); err != nil {
		t.Fatal(err)
	}
	if audience != "team" || !strings.Contains(data, `"GitLab"`) || !strings.Contains(data, `"dev1"`) || !strings.Contains(data, p.team.String()) {
		t.Fatal(audience, data)
	}
}

func TestRunningRemove(t *testing.T) {
	p := upSetup(t)
	p.report(200, p.bot, gitlab("state", "healthy"), item{"environment": "dev2", "app": "GitLab", "version": "18.2.0"})
	p.Must(200, p.alice, "PATCH", p.path(""), item{"environment": "dev1", "app": "GitLab", "ownerId": p.bob.ID}, nil)
	at := p.path("?environment=dev1&app=GitLab")
	outsider := p.User("mallory")
	p.Team("other", outsider)
	p.Must(403, p.bob, "DELETE", at, nil, nil)
	p.Must(403, p.gus, "DELETE", at, nil, nil)
	p.Must(404, outsider, "DELETE", at, nil, nil)
	before := p.events()
	p.Must(204, p.alice, "DELETE", at, nil, nil) // a team admin
	p.Must(404, p.alice, "DELETE", at, nil, nil)
	if p.events() != before+1 {
		t.Fatalf("one event for one removal: %d", p.events()-before)
	}
	if l := p.list(p.alice, ""); len(l.Items) != 1 || l.Items[0].Environment != "dev2" {
		t.Fatalf("only that entry goes: %+v", l.Items)
	}
	if n := p.count(`SELECT count(*) FROM running_events WHERE environment='dev1'`); n != 0 {
		t.Fatalf("history rows left: %d", n)
	}
	if n := p.count(`SELECT count(*) FROM audit_log WHERE action='running.remove'`); n != 1 {
		t.Fatalf("audit rows: %d", n)
	}
	// Reported again, it is new: no owner, one history row.
	p.report(200, p.bot, gitlab())
	r := p.one("dev1", "GitLab")
	if h, _ := p.history("dev1", "GitLab", ""); !r.OwnerID.IsZero() || r.State != "unknown" || len(h) != 1 {
		t.Fatalf("%+v %+v", r, h)
	}
	p.Must(204, p.bot, "DELETE", at, nil, nil)
}
