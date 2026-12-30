package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"muster/internal/admin"
	"muster/internal/auth"
	"muster/internal/chat"
	"muster/internal/collab"
	"muster/internal/config"
	"muster/internal/core"
	"muster/internal/core/coretest"
	"muster/internal/files"
	"muster/internal/integrations"
	"muster/internal/notify"
	"muster/internal/work"
	"muster/internal/ws"
)

// The secret stands in every private thing alice makes. No answer to anybody else may contain it.
const secret = "zebrafinch"

type house struct {
	*coretest.Env
	alice, bob, mallory, eve, gus, root *core.User
	team, other                         core.ID           // alice's team, and the one eve runs
	private, open, lobby, eves          core.ID           // open: everyone of the team but gus; lobby: gus as well; eves: eve's own private channel
	things                              map[string]string // what stands for {id} below a path, e.g. "pages" → the page's id
	params                              map[string]string // the other parts of a path
}

type thing struct{ ID string }

func (h *house) raw(u *core.User, method, path string, body []byte, contentType string) (int, string) {
	h.T.Helper()
	req, _ := http.NewRequest(method, h.Srv.URL+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	if u != nil {
		req.Header.Set("X-Test-User", u.ID.String())
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		h.T.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func newHouse(t *testing.T) *house {
	h := &house{things: map[string]string{}, params: map[string]string{}}
	h.Env = coretest.New(t, func(a *core.App) {
		testAuth := a.Authenticate
		a.Cfg.Storage = config.Storage{Driver: "disk", Path: t.TempDir()}
		a.Cfg.LocalLogin = true
		b, err := files.NewBlobs(a.Cfg.Storage)
		if err != nil {
			t.Fatal(err)
		}
		a.Blobs = b
		ws.Register(a)
		auth.Register(a)
		chat.Register(a)
		files.Register(a)
		work.Register(a)
		collab.Register(a)
		admin.Register(a)
		integrations.Register(a)
		notify.Register(a)
		a.Authenticate = testAuth
	})
	h.alice, h.bob, h.mallory, h.eve, h.gus = h.User("alice"), h.User("bob"), h.User("mallory"), h.User("eve"), h.User("gus")
	h.root = h.User("root", "admin")
	h.Exec(`UPDATE users SET is_guest=true WHERE id=$1`, h.gus.ID)
	h.team, h.other = h.Team("ops", h.alice, h.bob, h.mallory, h.gus), h.Team("theirs", h.eve)
	h.private = h.Channel(h.team, "private", "vault", h.alice, h.bob)
	h.open = h.Channel(h.team, "public", "town", h.alice, h.bob, h.mallory)
	h.lobby = h.Channel(h.team, "public", "lobby", h.alice, h.gus, h.mallory)
	h.eves = h.Channel(h.other, "private", "eves", h.eve)
	h.Exec(`UPDATE channels SET purpose=$2 WHERE id=$1`, h.private, secret+" purpose")

	id := func(want int, path string, body any) string {
		t.Helper()
		var out map[string]any
		h.Must(want, h.alice, "POST", path, body, &out)
		for _, k := range []string{"id", "run", "user", "hook"} {
			switch v := out[k].(type) {
			case string:
				return v
			case map[string]any:
				return v["id"].(string)
			}
		}
		t.Fatalf("%s: no id in %v", path, out)
		return ""
	}
	ch, tm := "/channels/"+h.private.String(), "/teams/"+h.team.String()
	h.things["channels"], h.things["teams"] = h.private.String(), h.team.String()

	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	p, _ := w.CreateFormFile("file", secret+".txt")
	io.WriteString(p, secret)
	w.Close()
	st, body := h.raw(h.alice, "POST", "/api/v1/files?channelId="+h.private.String(), buf.Bytes(), w.FormDataContentType())
	var f struct{ ID string }
	if json.Unmarshal([]byte(body), &f); f.ID == "" {
		t.Fatalf("upload: %d %s", st, body)
	}
	h.things["files"] = f.ID
	h.things["messages"] = id(200, ch+"/messages", map[string]any{"body": secret + " plans", "fileIds": []string{f.ID}})
	id(200, ch+"/messages", map[string]any{"body": secret + " reply", "rootId": h.things["messages"]})
	h.things["pages"] = id(200, ch+"/pages", map[string]any{"title": secret + " page"})
	h.Must(200, h.alice, "POST", "/pages/"+h.things["pages"]+"/updates", map[string]any{"update": []byte(secret), "text": secret}, nil)
	h.Must(200, h.alice, "POST", "/pages/"+h.things["pages"]+"/versions", map[string]any{}, nil)
	var versions struct{ Items []struct{ ID string } }
	h.Must(200, h.alice, "GET", "/pages/"+h.things["pages"]+"/versions", nil, &versions)
	h.params["vid"] = versions.Items[0].ID
	h.things["boards"] = id(201, tm+"/boards", map[string]any{"name": secret + " board", "channelId": h.private})
	h.things["cards"] = id(201, "/boards/"+h.things["boards"]+"/cards", map[string]any{"title": secret + " card"})
	h.things["bookmarks"] = id(201, ch+"/bookmarks", map[string]any{"title": secret, "url": "https://example.test/r"})
	var run struct {
		ID    string
		Tasks []struct{ ID string }
	}
	h.Must(200, h.alice, "POST", ch+"/checklist", map[string]any{"name": secret + " run", "tasks": []map[string]any{{"title": secret + " task"}}}, &run)
	h.things["runs"], h.things["run-tasks"] = run.ID, run.Tasks[0].ID
	h.things["scheduled"] = id(200, "/scheduled", map[string]any{"channelId": h.private, "body": secret, "sendAt": time.Now().Add(time.Hour)})
	h.things["webhooks/incoming"] = id(201, tm+"/webhooks/incoming", map[string]any{"channelId": h.private, "name": secret, "lockedChannel": true})
	h.things["webhooks/outgoing"] = id(201, tm+"/webhooks/outgoing", map[string]any{"channelId": h.private, "name": secret, "url": "https://example.test/hook"})
	h.things["commands"] = id(201, tm+"/commands", map[string]any{"trigger": "deploy", "url": "https://example.test/c"})
	var call struct{ Call struct{ ID string } }
	h.Must(200, h.alice, "POST", ch+"/call", nil, &call)
	h.things["calls"] = call.Call.ID
	h.Must(200, h.alice, "PUT", ch+"/rota", map[string]any{"userIds": []core.ID{h.alice.ID, h.bob.ID}, "turnDays": 7, "startsOn": "2026-01-05", "changeAt": "09:00", "timezone": "UTC"}, nil)
	h.things["me/tokens"] = core.NewID().String()
	h.Exec(`INSERT INTO access_tokens(id,user_id,name,token_hash) VALUES($1,$2,$3,$4)`, h.things["me/tokens"], h.alice.ID, secret, []byte(secret))
	h.Must(204, h.alice, "PUT", "/drafts", map[string]any{"channelId": h.private, "body": secret + " draft"}, nil)
	h.params["userId"], h.params["teamId"], h.params["emoji"] = h.bob.ID.String(), h.other.String(), "+1"
	h.params["swapId"], h.params["tid"], h.params["messageId"] = core.NewID().String(), core.NewID().String(), h.things["messages"]
	return h
}

var param = regexp.MustCompile(`\{(\w+)\}`)

// path fills a pattern with alice's things. named reports whether it now points at something in the private channel or
// at something that is alice's alone.
func (h *house) path(pattern string) (method, path string, named bool) {
	method, path, _ = strings.Cut(pattern, " ")
	path = param.ReplaceAllStringFunc(path, func(p string) string {
		if p != "{id}" {
			if v := h.params[p[1:len(p)-1]]; v != "" {
				return v
			}
			return "x"
		}
		before, _, _ := strings.Cut(strings.TrimPrefix(path, "/api/v1/"), "/{id}")
		if v := h.things[before]; v != "" {
			named = before != "teams"
			return v
		}
		return core.NewID().String()
	})
	return
}

// anything satisfies most requests, so that a refusal is about the person and not about the form.
func (h *house) anything() []byte {
	b, _ := json.Marshal(map[string]any{
		"name": "intruder", "title": "intruder", "text": "intruder", "body": "intruder", "comment": "intruder", "topic": "intruder",
		"channelId": h.things["channels"], "messageId": h.things["messages"], "fileIds": []string{h.things["files"]}, "userIds": []core.ID{h.mallory.ID},
		"url": "https://example.test/intruder", "tasks": []map[string]any{{"title": "intruder"}}, "seq": 1, "kind": "decision", "muted": true,
		"update": []byte("intruder"), "columnId": "todo", "role": "admin", "emoji": "", "project": "PLAT", "sendAt": time.Now().Add(time.Hour),
		"turnDays": 7, "startsOn": "2026-01-05", "changeAt": "09:00", "timezone": "UTC", "startsAt": time.Now(), "endsAt": time.Now().Add(time.Hour),
	})
	return b
}

// fingerprint covers what is in the private channel, what is alice's, the team, and everybody's rights.
func (h *house) fingerprint() map[string]string {
	h.T.Helper()
	const (
		channel = "channel_id=$1"
		message = "message_id IN (SELECT id FROM messages WHERE channel_id=$1)"
		page    = "page_id IN (SELECT id FROM pages WHERE channel_id=$1)"
		run     = "run_id IN (SELECT id FROM runs WHERE channel_id=$1)"
		alices  = "user_id=$2"
		team    = "team_id=$3"
	)
	out := map[string]string{}
	for table, where := range map[string]string{
		"channels": "id=$1", "channel_members": channel, "messages": channel, "message_revisions": message, "reactions": message, "acknowledgements": message,
		"files": channel, "pages": channel, "page_updates": page, "page_versions": page, "boards": channel, "cards": "board_id IN (SELECT id FROM boards WHERE channel_id=$1)",
		"channel_bookmarks": channel, "runs": channel, "run_tasks": run, "run_events": run, "scheduled_messages": channel + " OR " + alices, "drafts": alices,
		"incoming_webhooks": team, "outgoing_webhooks": team, "slash_commands": team, "calls": channel, "call_participants": alices, "channel_rotas": channel,
		"access_tokens": alices, "jira_subscriptions": channel, "saved_messages": message, "threads_followed": alices, "teams": "id=$3", "team_members": team,
		"(SELECT id,username,roles,is_guest,deactivated_at FROM users)": "true",
	} {
		var sum string
		if err := h.App.DB.QueryRow(h.T.Context(), `SELECT count(*)||' rows '||coalesce(md5(string_agg(t::text,'|' ORDER BY t::text)),'') FROM `+table+` t
			WHERE ($1::uuid IS NOT NULL AND $2::uuid IS NOT NULL AND $3::uuid IS NOT NULL) AND (`+where+`)`, h.private, h.alice.ID, h.team).Scan(&sum); err != nil {
			h.T.Fatal(table, err)
		}
		out[table] = sum
	}
	return out
}

func (h *house) unchanged(before map[string]string, what string) {
	h.T.Helper()
	for table, sum := range h.fingerprint() {
		if before[table] != sum {
			h.T.Errorf("%s changed %s: %s became %s", what, table, before[table], sum)
			before[table] = sum
		}
	}
}

// Every route there is, called with the ids of somebody else's private things, by everyone who should not get in.
func TestIntrudersGetNothingFromAnyRoute(t *testing.T) {
	h := newHouse(t)
	before := h.fingerprint()
	if len(h.App.Routes) < 200 {
		t.Fatalf("only %d routes registered", len(h.App.Routes))
	}
	people := map[string]*core.User{"nobody": nil, "a guest": h.gus, "another team's admin": h.eve, "a teammate": h.mallory, "the system admin": h.root}
	tried, loose := 0, map[string]bool{}
	for _, pattern := range h.App.Routes {
		if strings.Contains(pattern, "/auth/") || strings.HasSuffix(pattern, "/ws") || strings.HasSuffix(pattern, "/stream") {
			continue // sign-in and the live connection have tests of their own
		}
		method, path, named := h.path(pattern)
		for who, u := range people {
			if !named && method != "GET" && u != nil {
				continue // it names nothing of alice's: covered by TestIntrudersCannotBorrow
			}
			st, body := h.raw(u, method, path, h.anything(), "application/json")
			tried++
			switch {
			case strings.Contains(body, secret):
				t.Errorf("%s got the secret from %s: %d %.300s", who, pattern, st, body)
			case st >= 500 && st != 503:
				t.Errorf("%s broke %s: %d %.300s", who, pattern, st, body)
			case u == nil && st != 401 && !strings.HasSuffix(pattern, "/public") && !strings.HasPrefix(path, "/hooks/"):
				t.Errorf("nobody signed in, yet %s answered %d %.200s", pattern, st, body)
			case named && st < 400 && pattern != "DELETE /api/v1/messages/{id}/saved": // forgets one's own bookmark, and there is none
				t.Errorf("%s may call %s: %d %.300s", who, pattern, st, body)
			case named && (st == 400 || st == 422):
				loose[fmt.Sprintf("%s %d", pattern, st)] = true
			}
			if method != "GET" && named {
				h.unchanged(before, who+" with "+pattern)
			}
		}
	}
	h.unchanged(before, "all of it")
	t.Logf("%d routes, %d attempts", len(h.App.Routes), tried)
	for p := range loose {
		t.Logf("refused for its form, not for the person: %s", p)
	}
	// The same requests by the owner show that the refusals were about the person.
	works := []string{}
	for _, pattern := range h.App.Routes {
		if method, path, named := h.path(pattern); named && method == "GET" && !strings.Contains(pattern, "/thumb") {
			if st, body := h.raw(h.alice, method, path, nil, ""); st >= 400 {
				t.Logf("the owner cannot either: %s %d %.120s", pattern, st, body)
			} else {
				works = append(works, pattern)
			}
		}
	}
	if len(works) < 15 {
		t.Errorf("only %d of the reads work for the owner: %v", len(works), works)
	}
	slices.Sort(works)
}

// The other way in: a request about one's own channel that names somebody else's private thing.
func TestIntrudersCannotBorrow(t *testing.T) {
	h := newHouse(t)
	before := h.fingerprint()
	id := h.things
	for _, x := range []struct {
		who       string
		u         *core.User
		own, team core.ID
	}{{"another team's admin", h.eve, h.eves, h.other}, {"a teammate", h.mallory, h.open, h.team}, {"a guest", h.gus, h.lobby, h.team}, {"the system admin", h.root, h.open, h.team}} {
		ch, tm := "/channels/"+x.own.String(), "/teams/"+x.team.String()
		// Things of the intruder's own to hang the borrowed ids on. A guest cannot make all of them, which is fine.
		none := core.NewID().String()
		msg, board, card, page, bookmark := thing{none}, thing{none}, thing{none}, thing{none}, thing{none}
		run := struct {
			ID    string
			Tasks []thing
		}{ID: none}
		h.Do(x.u, "POST", ch+"/messages", map[string]any{"body": "mine"}, &msg)
		h.Do(x.u, "POST", tm+"/boards", map[string]any{"name": "mine", "channelId": x.own}, &board)
		h.Do(x.u, "POST", "/boards/"+board.ID+"/cards", map[string]any{"title": "mine"}, &card)
		h.Do(x.u, "POST", ch+"/pages", map[string]any{"title": "mine"}, &page)
		h.Do(x.u, "POST", ch+"/bookmarks", map[string]any{"title": "mine", "url": "https://example.test/"}, &bookmark)
		h.Do(x.u, "POST", ch+"/checklist", map[string]any{"name": "mine", "tasks": []map[string]any{{"title": "mine"}}}, &run)
		if len(run.Tasks) == 0 {
			run.Tasks = append(run.Tasks, thing{none})
		}
		type m = map[string]any
		seq := 1
		for _, a := range []struct {
			method, path string
			body         any
		}{
			{"POST", ch + "/messages", m{"body": "x", "fileIds": []string{id["files"]}}},
			{"POST", ch + "/messages", m{"body": "x", "rootId": id["messages"]}},
			{"POST", ch + "/messages", m{"body": "x", "rootId": id["messages"], "broadcast": true}},
			{"POST", ch + "/messages", m{"body": "http://muster.test/m/" + id["messages"] + " and http://muster.test/pages/" + id["pages"]}},
			{"POST", ch + "/messages", m{"body": "x", "props": m{"forward": m{"messageId": id["messages"]}, "card": id["cards"], "run": id["runs"]}}},
			{"PATCH", "/messages/" + msg.ID, m{"body": "x", "fileIds": []string{id["files"]}}},
			{"POST", "/messages/" + id["messages"] + "/forward", m{"channelId": x.own}},
			{"POST", "/messages/" + msg.ID + "/forward", m{"channelId": h.private}},
			{"POST", "/messages/move", m{"messageIds": []string{id["messages"]}, "channelId": x.own}},
			{"POST", "/messages/move", m{"messageIds": []string{msg.ID}, "channelId": h.private}},
			{"POST", "/messages/move", m{"messageIds": []string{msg.ID}, "rootId": id["messages"]}},
			{"POST", "/scheduled", m{"channelId": h.private, "body": "x", "sendAt": time.Now().Add(time.Hour)}},
			{"POST", "/scheduled", m{"channelId": x.own, "rootId": id["messages"], "body": "x", "sendAt": time.Now().Add(time.Hour)}},
			{"POST", "/scheduled", m{"channelId": x.own, "fileIds": []string{id["files"]}, "body": "x", "sendAt": time.Now().Add(time.Hour)}},
			{"PUT", "/drafts", m{"channelId": h.private, "body": "x"}},
			{"PUT", "/drafts", m{"channelId": x.own, "rootId": id["messages"], "body": "x"}},
			{"PUT", "/me/muted", m{"channelIds": []core.ID{h.private}, "muted": true}},
			{"POST", "/catch-up/done", m{"items": []m{{"kind": "channel", "channelId": h.private, "seq": seq}}, "channelId": h.private, "seq": seq}},
			{"PUT", "/teams/" + x.team.String() + "/sections", m{"sections": []m{{"id": core.NewID(), "name": "x", "kind": "custom", "channelIds": []core.ID{h.private}}}}},
			{"POST", tm + "/boards", m{"name": "x", "channelId": h.private}},
			{"PATCH", "/boards/" + board.ID, m{"name": "x", "channelId": h.private}},
			{"POST", "/boards/" + board.ID + "/cards", m{"title": "x", "messageId": id["messages"]}},
			{"PATCH", "/cards/" + card.ID, m{"title": "x", "messageId": id["messages"], "boardId": id["boards"], "version": 1}},
			{"POST", "/cards/" + card.ID + "/move", m{"columnId": "todo", "boardId": id["boards"]}},
			{"POST", ch + "/pages", m{"title": "x", "parentId": id["pages"]}},
			{"PATCH", "/pages/" + page.ID, m{"parentId": id["pages"]}},
			{"GET", "/pages/" + page.ID + "/versions/" + h.params["vid"], nil},
			{"PATCH", "/bookmarks/" + bookmark.ID, m{"title": "x", "url": "https://example.test/", "channelId": h.private}},
			{"POST", "/runs/" + run.ID + "/timeline", m{"messageId": id["messages"]}},
			{"POST", "/runs/" + run.ID + "/tasks", m{"title": "x", "messageId": id["messages"]}},
			{"PATCH", "/run-tasks/" + run.Tasks[0].ID, m{"runId": id["runs"], "assigneeId": h.alice.ID}},
			{"PATCH", "/runs/" + run.ID, m{"channelId": h.private}},
			{"POST", tm + "/webhooks/incoming", m{"channelId": h.private, "name": "x"}},
			{"POST", tm + "/webhooks/outgoing", m{"channelId": h.private, "name": "x", "url": "https://example.test/x"}},
			{"PATCH", "/webhooks/incoming/" + id["webhooks/incoming"], m{"channelId": x.own}},
			{"POST", ch + "/commands", m{"text": "/msg @alice x", "rootId": id["messages"]}},
			{"POST", ch + "/commands", m{"text": "/invite @mallory ~vault"}},
			{"POST", ch + "/commands", m{"text": "/join ~vault"}},
			{"POST", "/ai/summarize", m{"channelId": h.private}},
			{"POST", "/ai/summarize", m{"rootId": id["messages"]}},
			{"POST", "/ai/ask", m{"question": secret, "channelId": h.private}},
			{"POST", "/jira/issues", m{"project": "PLAT", "type": "Bug", "summary": "x", "messageId": id["messages"], "linkThread": true}},
			{"POST", "/jira/issues/PLAT-1/attach-thread", m{"messageId": id["messages"]}},
			{"PATCH", "/channels/" + h.eves.String(), m{"teamId": h.team}},
			{"PUT", "/channels/" + h.private.String() + "/teams/" + x.team.String(), nil},
			{"PATCH", "/me", m{"roles": []string{"admin"}, "isGuest": false, "username": "alice"}},
			{"PATCH", "/teams/" + h.team.String(), m{"name": "x"}},
			{"POST", "/teams/" + h.team.String() + "/members", m{"userIds": []core.ID{h.eve.ID}, "role": "admin"}},
			{"PATCH", "/teams/" + h.team.String() + "/members/" + x.u.ID.String(), m{"role": "admin"}},
			{"DELETE", "/teams/" + h.team.String() + "/members/" + h.bob.ID.String(), nil},
			{"GET", "/channels/" + x.own.String() + "/messages?around=" + id["messages"], nil},
			{"GET", "/channels/" + x.own.String() + "/files?q=" + secret, nil},
			{"GET", "/search?q=" + secret, nil},
			{"GET", "/search?q=" + secret + "&channelId=" + h.private.String(), nil},
			{"GET", "/search?q=" + secret + "%20in:vault", nil},
			{"GET", "/search?q=" + secret + "%20from:alice", nil},
			{"GET", ch + "/receipts?root=" + id["messages"], nil},
			{"GET", "/search?q=" + secret + "&teamId=" + h.team.String(), nil},
			{"GET", "/users?q=ali&channelId=" + h.private.String(), nil},
			{"GET", "/users?q=mal&notInChannelId=" + h.private.String(), nil},
			{"GET", "/changes?after=0", nil},
			{"GET", "/saved", nil},
			{"GET", "/scheduled", nil},
			{"GET", "/catch-up", nil},
			{"GET", "/threads", nil},
			{"GET", "/bootstrap", nil},
			{"GET", "/me/work", nil},
			{"GET", "/notifications/log", nil},
			{"GET", tm + "/boards", nil},
			{"GET", tm + "/runs", nil},
			{"GET", tm + "/webhooks/incoming", nil},
			{"GET", tm + "/webhooks/outgoing", nil},
			{"GET", ch + "/files", nil},
			{"GET", ch + "/messages", nil},
			{"GET", "/pages/" + page.ID, nil},
			{"GET", "/boards/" + board.ID, nil},
			{"GET", "/runs/" + run.ID, nil},
		} {
			b, _ := json.Marshal(a.body)
			st, body := h.raw(x.u, a.method, "/api/v1"+a.path, b, "application/json")
			if strings.Contains(strings.ReplaceAll(body, "q="+secret, ""), secret) {
				t.Errorf("%s got the secret from %s %s %s: %d %.400s", x.who, a.method, a.path, b, st, body)
			}
			if st >= 500 && st != 503 {
				t.Errorf("%s broke %s %s %s: %d %.300s", x.who, a.method, a.path, b, st, body)
			}
			if st < 400 && a.method != "GET" {
				t.Logf("%s: %d %s %s %.200s → %.300s", x.who, st, a.method, a.path, b, body)
			}
			h.unchanged(before, x.who+" with "+a.method+" "+a.path)
		}
	}
}
