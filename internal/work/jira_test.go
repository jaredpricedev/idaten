package work

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"muster/internal/chat"
	"muster/internal/core"
	"muster/internal/core/coretest"
	"muster/test/fakejira/jirafake"
)

type jiraEnv struct {
	*coretest.Env
	t                 *testing.T
	fake              *jirafake.Server
	jira              *httptest.Server
	svc               *jiraSvc
	alice, bob, carol *core.User
	team, room        core.ID
}

func jiraSetup(t *testing.T, service string, cloud bool) *jiraEnv {
	t.Helper()
	fake := jirafake.New()
	fake.Cloud = cloud
	js := httptest.NewServer(fake)
	t.Cleanup(js.Close)
	env := coretest.New(t, chat.Register, func(app *core.App) {
		app.Cfg.Jira.URL, app.Cfg.Jira.ServiceToken, app.Cfg.Jira.WebhookSecret = js.URL, service, "hook-secret"
		if cloud {
			app.Cfg.Jira.Flavor = "cloud"
		}
		Register(app)
	})
	e := &jiraEnv{Env: env, t: t, fake: fake, jira: js, svc: jiraFor(env.App)}
	fake.Webhook = env.Srv.URL + "/hooks/jira?secret=hook-secret"
	e.alice, e.bob, e.carol = env.User("alice"), env.User("bob"), env.User("carol")
	e.team = env.Team("platform", e.alice, e.bob, e.carol)
	e.room = env.Channel(e.team, "private", "upgrades", e.alice, e.bob, e.carol)
	return e
}

func (e *jiraEnv) linkUser(u *core.User, token string) {
	e.t.Helper()
	e.Must(200, u, "PUT", "/jira/account", map[string]any{"token": token}, nil)
}

func (e *jiraEnv) cards(u *core.User, keys string) map[string]JiraIssue {
	e.t.Helper()
	var out struct{ Items []JiraIssue }
	e.Must(200, u, "GET", "/jira/cards?keys="+keys, nil, &out)
	m := map[string]JiraIssue{}
	for _, i := range out.Items {
		m[i.Key] = i
	}
	return m
}

// inJira does something directly in Jira, as a person working there would.
func (e *jiraEnv) inJira(token, method, path string, body any) {
	e.t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, e.jira.URL+"/rest/api/2"+path, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		msg, _ := io.ReadAll(res.Body)
		e.t.Fatalf("jira %s %s: %d %s", method, path, res.StatusCode, msg)
	}
	e.fake.Flush()
}

func (e *jiraEnv) post(u *core.User, channel, root core.ID, body string) core.Message {
	e.t.Helper()
	var m core.Message
	in := map[string]any{"body": body}
	if !root.IsZero() {
		in["rootId"] = root
	}
	st := e.Do(u, "POST", "/channels/"+channel.String()+"/messages", in, &m)
	if st >= 300 {
		e.t.Fatalf("post: %d", st)
	}
	return m
}

func (e *jiraEnv) count(sql string, args ...any) (n int) {
	e.t.Helper()
	if err := e.App.DB.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *jiraEnv) age(d string) {
	e.Exec(`UPDATE jira_issues SET fetched_at=fetched_at-$1::text::interval`, d)
	e.Exec(`UPDATE jira_access SET checked_at=checked_at-$1::text::interval`, d)
}

func (e *jiraEnv) hook(body []byte, query, signature string) int {
	e.t.Helper()
	req, _ := http.NewRequest("POST", e.Srv.URL+"/hooks/jira"+query, bytes.NewReader(body))
	if signature != "" {
		req.Header.Set("X-Hub-Signature", signature)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

type apiErr struct {
	Error struct {
		Code, Message string
		Fields        map[string]string
	}
	Transition jiraTransition
}

func TestJiraRestrictedProjectStaysRestricted(t *testing.T) {
	e := jiraSetup(t, "", false)
	e.Must(422, e.alice, "PUT", "/jira/account", map[string]any{"token": "wrong"}, nil)
	e.linkUser(e.alice, "alice-pat")
	e.linkUser(e.bob, "bob-pat")
	if n := e.count(`SELECT count(*) FROM jira_accounts WHERE position('alice-pat'::bytea in token_enc)>0`); n != 0 {
		t.Fatal("the token is stored in the clear")
	}

	got := e.cards(e.alice, "SEC-1,PLAT-1,PLAT-404")
	if got["SEC-1"].Summary == "" || got["PLAT-1"].Status != "In Progress" || len(got) != 2 {
		t.Fatalf("alice: %+v", got)
	}
	// SEC-1 is cached now; that must not show it to bob, whose own token cannot read it.
	for range 2 {
		if got := e.cards(e.bob, "SEC-1,PLAT-1"); len(got) != 1 || got["PLAT-1"].Key == "" {
			t.Fatalf("bob sees %+v", got)
		}
	}
	e.Must(404, e.bob, "GET", "/jira/issues/SEC-1", nil, nil)
	var list struct{ Items []JiraIssue }
	e.Must(200, e.bob, "GET", "/jira/issues?q=CVE", nil, &list)
	if len(list.Items) != 0 {
		t.Fatalf("bob's search found %+v", list.Items)
	}
	// No account and no service token: nothing, without an error.
	if got := e.cards(e.carol, "PLAT-1"); len(got) != 0 {
		t.Fatalf("carol sees %+v", got)
	}
	e.Must(403, e.carol, "GET", "/jira/issues/PLAT-1", nil, nil)
}

func TestJiraServiceTokenForUnlinked(t *testing.T) {
	e := jiraSetup(t, "service-pat", false)
	e.linkUser(e.alice, "alice-pat")
	e.cards(e.alice, "SEC-1")
	got := e.cards(e.carol, "PLAT-2,SEC-1")
	if got["PLAT-2"].Key == "" || got["SEC-1"].Key != "" {
		t.Fatalf("carol through the service token: %+v", got)
	}
	// Cards only: it does not let carol search or write.
	e.Must(403, e.carol, "GET", "/jira/issues?q=upgrade", nil, nil)
	e.Must(403, e.carol, "POST", "/jira/issues/PLAT-2/comments", map[string]any{"body": "hi"}, nil)
	e.Exec(`UPDATE users SET is_guest=true WHERE id=$1`, e.carol.ID)
	if got := e.cards(e.carol, "PLAT-2"); len(got) != 0 {
		t.Fatalf("a guest sees %+v", got)
	}
}

func TestJiraDownServesStaleAndStopsCalling(t *testing.T) {
	e := jiraSetup(t, "", false)
	e.linkUser(e.alice, "alice-pat")
	e.cards(e.alice, "PLAT-1,PLAT-2")
	e.fake.Down.Store(true)
	before := e.fake.Requests.Load()
	if got := e.cards(e.alice, "PLAT-1"); got["PLAT-1"].Stale || e.fake.Requests.Load() != before {
		t.Fatal("a fresh card should come from the cache without a call")
	}
	e.age("20 minutes")
	for range 8 {
		got := e.cards(e.alice, "PLAT-1,PLAT-2")
		if !got["PLAT-1"].Stale || !got["PLAT-2"].Stale {
			t.Fatalf("want stale cards, got %+v", got)
		}
	}
	if n := e.fake.Requests.Load() - before; n > 4 {
		t.Fatalf("the breaker let %d calls through", n)
	}
	var ae apiErr
	e.Must(503, e.alice, "POST", "/jira/issues/PLAT-2/comments", map[string]any{"body": "hi"}, &ae)
	var d JiraIssueDetail
	e.Must(200, e.alice, "GET", "/jira/issues/PLAT-2", nil, &d)
	if !d.Stale || d.Summary == "" {
		t.Fatalf("detail during an outage: %+v", d)
	}
	// The proof of access runs out: after a day the cache stops answering.
	e.age("25 hours")
	if got := e.cards(e.alice, "PLAT-1"); len(got) != 0 {
		t.Fatalf("an old proof of access still serves %+v", got)
	}
}

func TestJiraRevokedTokenUnlinks(t *testing.T) {
	e := jiraSetup(t, "", false)
	e.linkUser(e.bob, "bob-pat")
	e.cards(e.bob, "PLAT-1")
	e.fake.Revoke("bob-pat")
	var ae apiErr
	e.Must(409, e.bob, "GET", "/jira/issues/PLAT-1", nil, &ae)
	if ae.Error.Code != "jira_unlinked" || !strings.Contains(ae.Error.Message, "link it again") {
		t.Fatalf("%+v", ae)
	}
	var st jiraStatus
	e.Must(200, e.bob, "GET", "/jira/status", nil, &st)
	if st.Linked || e.count(`SELECT count(*) FROM jira_access`) != 0 {
		t.Fatal("still linked, or old proofs of access remain")
	}
	if e.count(`SELECT count(*) FROM audit_log WHERE action='jira.unlink'`) != 1 {
		t.Fatal("not audited")
	}
}

func TestJiraThreadBecomesIssueAndStaysInStep(t *testing.T) {
	e := jiraSetup(t, "", false)
	ctx := context.Background()
	e.linkUser(e.alice, "alice-pat")
	root := e.post(e.alice, e.room, core.ID{}, "The ingress pods crash after the upgrade")
	e.post(e.bob, e.room, root.ID, "Same on staging, OOMKilled")

	var ae apiErr
	e.Must(422, e.alice, "POST", "/jira/issues", map[string]any{"project": "PLAT", "type": "Bug", "summary": "Ingress crash", "messageId": root.ID}, &ae)
	if ae.Error.Fields["customfield_10200"] == "" {
		t.Fatalf("the required field is not named: %+v", ae)
	}
	var made JiraIssueDetail
	e.Must(200, e.alice, "POST", "/jira/issues", map[string]any{"project": "PLAT", "type": "Bug", "summary": "Ingress crash",
		"fields": map[string]any{"customfield_10200": "2"}, "messageId": root.ID, "linkThread": true}, &made)
	for _, want := range []string{"ingress pods crash", "OOMKilled", "*alice*", "*bob*", "http://muster.test/m/" + root.ID.String()} {
		if !strings.Contains(made.Description, want) {
			t.Fatalf("description lacks %q:\n%s", want, made.Description)
		}
	}
	if len(e.fake.RemoteLinks(made.Key)) != 1 || len(made.Messages) == 0 {
		t.Fatalf("no link back: %v %+v", e.fake.RemoteLinks(made.Key), made.Messages)
	}
	var m core.Message
	e.Must(200, e.alice, "GET", "/messages/"+root.ID.String(), nil, &m)
	if !strings.Contains(string(m.Props), made.Key) {
		t.Fatalf("root props %s", m.Props)
	}
	if e.count(`SELECT count(*) FROM messages WHERE root_id=$1 AND kind='jira' AND user_id=$2`, root.ID, e.alice.ID) != 1 {
		t.Fatal("no reply in the thread")
	}
	e.fake.Flush()

	// Replies go to Jira once, even when two pods run the job at once. Bob has no account: the thread is told once.
	e.post(e.alice, e.room, root.ID, "Raising the memory limit now")
	e.post(e.bob, e.room, root.ID, "thanks")
	e.post(e.bob, e.room, root.ID, "still crashing")
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			if err := e.svc.syncComments(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if err := e.svc.syncComments(ctx); err != nil {
		t.Fatal(err)
	}
	e.fake.Flush()
	com := e.fake.Comments(made.Key)
	if len(com) != 1 || !strings.HasPrefix(com[0], "alice: Raising the memory limit now") {
		t.Fatalf("comments in Jira: %q", com)
	}
	if n := e.count(`SELECT count(*) FROM messages WHERE root_id=$1 AND body LIKE '%no Jira account is linked%'`, root.ID); n != 1 {
		t.Fatalf("%d notices", n)
	}
	// The webhook for our own comment must not come back into the thread.
	if n := e.count(`SELECT count(*) FROM messages WHERE body LIKE '%commented in Jira%'`); n != 0 {
		t.Fatalf("echo: %d", n)
	}

	e.inJira("alice-pat", "POST", "/issue/"+made.Key+"/comment", map[string]any{"body": "Reproduced in the lab"})
	posted := func() int {
		return e.count(`SELECT count(*) FROM messages WHERE root_id=$1 AND body LIKE '%Reproduced in the lab%'`, root.ID)
	}
	if posted() != 1 {
		t.Fatalf("Jira comment posted %d times", posted())
	}
	// Replay every delivery, signed rather than with the query secret.
	msgs := e.count(`SELECT count(*) FROM messages`)
	for _, d := range e.fake.Deliveries() {
		mac := hmac.New(sha256.New, []byte("hook-secret"))
		mac.Write(d.Body)
		if st := e.hook(d.Body, "", "sha256="+hex.EncodeToString(mac.Sum(nil))); st != 204 {
			t.Fatalf("signed replay: %d", st)
		}
		if st := e.hook(d.Body, "?secret=wrong", "sha256=00"); st != 401 {
			t.Fatalf("bad secret: %d", st)
		}
	}
	if len(e.fake.Deliveries()) == 0 || e.count(`SELECT count(*) FROM messages`) != msgs {
		t.Fatal("a replay posted again")
	}
}

func TestJiraSubscriptionsCollapseAndRespectAccess(t *testing.T) {
	e := jiraSetup(t, "", false)
	e.linkUser(e.alice, "alice-pat")
	e.linkUser(e.bob, "bob-pat")
	path := "/channels/" + e.room.String() + "/jira/subscriptions"
	e.Must(422, e.bob, "POST", path, map[string]any{"project": "SEC"}, nil)
	outsider := e.User("mallory")
	e.Must(404, outsider, "POST", path, map[string]any{"project": "PLAT"}, nil)
	e.Must(404, outsider, "GET", path, nil, nil)
	var sub jiraSubscription
	e.Must(201, e.bob, "POST", path, map[string]any{"project": "PLAT", "events": []string{"transitioned", "assigned"}, "filter": map[string]any{"labels": []string{"vault"}}}, &sub)

	// PLAT-10 is labelled vault and PLAT-2 is not.
	e.inJira("alice-pat", "POST", "/issue/PLAT-9/transitions", map[string]any{"transition": map[string]any{"id": "11"}})
	e.inJira("alice-pat", "PUT", "/issue/PLAT-9", map[string]any{"fields": map[string]any{"assignee": map[string]any{"name": "bob"}}})
	e.inJira("alice-pat", "PUT", "/issue/PLAT-2", map[string]any{"fields": map[string]any{"assignee": map[string]any{"name": "bob"}}})
	var props []byte
	if err := e.App.DB.QueryRow(context.Background(), `SELECT props FROM messages WHERE channel_id=$1 AND kind='jira'`, e.room).Scan(&props); err != nil {
		t.Fatal(err)
	}
	if s := string(props); !strings.Contains(s, "PLAT-9") || !strings.Contains(s, "to In Progress") || !strings.Contains(s, "assigned it to Bob") {
		t.Fatalf("%s", s)
	}
	if n := e.count(`SELECT count(*) FROM messages WHERE kind='jira'`); n != 1 {
		t.Fatalf("two changes within a minute gave %d messages", n)
	}
	if e.count(`SELECT count(*) FROM events WHERE type='jira.updated' AND target=$1`, e.room) == 0 {
		t.Fatal("no jira.updated for the subscribed channel")
	}
	// A minute later it is a new message.
	e.Exec(`UPDATE jira_sub_posts SET posted_at=posted_at-interval '2 minutes'`)
	e.inJira("alice-pat", "POST", "/issue/PLAT-9/transitions", map[string]any{"transition": map[string]any{"id": "21"}})
	if n := e.count(`SELECT count(*) FROM messages WHERE kind='jira'`); n != 2 {
		t.Fatalf("%d messages", n)
	}
	e.Must(403, e.carol, "DELETE", "/jira/subscriptions/"+sub.ID.String(), nil, nil)
	e.Must(204, e.bob, "DELETE", "/jira/subscriptions/"+sub.ID.String(), nil, nil)
}

func TestJiraMentionDoesNotLeak(t *testing.T) {
	e := jiraSetup(t, "", false)
	e.linkUser(e.alice, "alice-pat")
	// carol, who cannot see SEC, types a restricted key; a later change must not be pushed to the channel.
	e.post(e.carol, e.room, core.ID{}, "what is SEC-1?")
	e.inJira("alice-pat", "PUT", "/issue/SEC-1", map[string]any{"fields": map[string]any{"summary": "Top secret finding"}})
	if n := e.count(`SELECT count(*) FROM events WHERE type='jira.updated'`); n != 0 {
		t.Fatalf("restricted issue sent to the channel %d times", n)
	}
	// alice sharing it herself is different.
	e.post(e.alice, e.room, core.ID{}, "see SEC-1")
	e.inJira("alice-pat", "PUT", "/issue/SEC-1", map[string]any{"fields": map[string]any{"summary": "Patched finding"}})
	if n := e.count(`SELECT count(*) FROM events WHERE type='jira.updated' AND target=$1`, e.room); n != 1 {
		t.Fatalf("jira.updated %d times", n)
	}
}

func TestJiraPollWhenNoWebhook(t *testing.T) {
	e := jiraSetup(t, "service-pat", false)
	ctx := context.Background()
	e.linkUser(e.alice, "alice-pat")
	e.Must(201, e.alice, "POST", "/channels/"+e.room.String()+"/jira/subscriptions", map[string]any{"project": "PLAT"}, nil)
	real := e.fake.Webhook
	e.fake.Webhook = ""
	e.inJira("alice-pat", "POST", "/issue/PLAT-6/transitions", map[string]any{"transition": map[string]any{"id": "11"}})
	e.inJira("alice-pat", "POST", "/issue/PLAT-6/comment", map[string]any{"body": "picked this up"})
	for range 3 {
		if err := e.svc.poll(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var props []byte
	if err := e.App.DB.QueryRow(ctx, `SELECT props FROM messages WHERE kind='jira'`).Scan(&props); err != nil {
		t.Fatal(err)
	}
	s := string(props)
	if strings.Count(s, "to In Progress") != 1 || strings.Count(s, "picked this up") != 1 {
		t.Fatalf("%s", s)
	}
	// A webhook arriving for what the poll already saw changes nothing.
	e.fake.Webhook = real
	e.inJira("alice-pat", "PUT", "/issue/PLAT-6", map[string]any{"fields": map[string]any{"priority": map[string]any{"name": "Low"}}})
	if err := e.svc.poll(ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM messages WHERE kind='jira'`); n != 1 {
		t.Fatalf("%d messages", n)
	}
}

func TestJiraWritesAsThePerson(t *testing.T) {
	e := jiraSetup(t, "", false)
	e.linkUser(e.alice, "alice-pat")
	e.linkUser(e.bob, "bob-pat")
	var d JiraIssueDetail
	e.Must(200, e.alice, "GET", "/jira/issues/PLAT-9", nil, &d)
	if d.EpicName != "Hardening" || len(d.Comments) != 1 || len(d.Transitions) != 2 {
		t.Fatalf("%+v", d)
	}
	var ae apiErr
	e.Must(422, e.alice, "POST", "/jira/issues/PLAT-9/transition", map[string]any{"id": "41"}, &ae)
	if ae.Error.Fields["resolution"] == "" {
		t.Fatalf("%+v", ae)
	}
	e.Must(409, e.alice, "POST", "/jira/issues/PLAT-9/transition", map[string]any{"id": "999"}, nil)
	e.Must(200, e.alice, "POST", "/jira/issues/PLAT-9/transition", map[string]any{"id": "41", "fields": map[string]any{"resolution": "1"}, "comment": "rotated"}, &d)
	if d.Status != "Done" || d.StatusCategory != "done" {
		t.Fatalf("%+v", d.JiraIssue)
	}
	// Jira's own refusal reaches the person.
	e.Must(422, e.bob, "PATCH", "/jira/issues/PLAT-9", map[string]any{"assignee": "nobody"}, &ae)
	if !strings.Contains(ae.Error.Message, "cannot be assigned") {
		t.Fatalf("%+v", ae)
	}
	e.Must(404, e.bob, "POST", "/jira/issues/SEC-1/comments", map[string]any{"body": "x"}, nil)
	e.Must(200, e.bob, "PATCH", "/jira/issues/PLAT-9", map[string]any{"dueDate": nil, "labels": []string{"vault"}, "assignee": ""}, &d)
	if d.Assignee != "" || d.DueDate != nil {
		t.Fatalf("%+v", d.JiraIssue)
	}
	if e.count(`SELECT count(*) FROM audit_log WHERE action LIKE 'jira.issue.%' AND detail->>'key'='PLAT-9'`) != 2 {
		t.Fatal("writes are not audited")
	}
	var types struct{ Items []jiraType }
	e.Must(200, e.alice, "GET", "/jira/projects/PLAT/types", nil, &types)
	if len(types.Items) != 4 || !types.Items[2].Fields[0].Required {
		t.Fatalf("%+v", types.Items)
	}
}

func TestJiraCloudFlavour(t *testing.T) {
	e := jiraSetup(t, "", true)
	e.Must(422, e.alice, "PUT", "/jira/account", map[string]any{"token": "alice-pat"}, nil)
	e.linkUser(e.alice, "alice@example.test:alice-pat")
	got := e.cards(e.alice, "PLAT-2,PLAT-404,SEC-1")
	if len(got) != 2 || got["SEC-1"].Summary == "" {
		t.Fatalf("%+v", got)
	}
	if got := e.cards(e.alice, "PLAT-3"); got["PLAT-3"].EpicName != "Kubernetes 1.34 upgrade across all clusters" || got["PLAT-3"].Assignee == "alice" {
		t.Fatalf("%+v", got)
	}
	var made JiraIssueDetail
	e.Must(200, e.alice, "POST", "/jira/issues", map[string]any{"project": "PLAT", "type": "10001", "summary": "Cloud task"}, &made)
	var list struct{ Items []JiraIssue }
	e.Must(200, e.alice, "GET", "/jira/issues?q=Cloud+task", nil, &list)
	if len(list.Items) != 1 || list.Items[0].Key != made.Key {
		t.Fatalf("%+v", list.Items)
	}
}

func TestJiraOffIsHarmless(t *testing.T) {
	e := coretest.New(t, chat.Register, Register)
	u := e.User("alice")
	var st jiraStatus
	e.Must(200, u, "GET", "/jira/status", nil, &st)
	if st.Configured {
		t.Fatal(st)
	}
	var out struct{ Items []JiraIssue }
	e.Must(200, u, "GET", "/jira/cards?keys=PLAT-1", nil, &out)
	e.Must(404, u, "PUT", "/jira/account", map[string]any{"token": "x"}, nil)
}
