package ws_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"idaten/internal/core"
	"idaten/internal/ws"

	"github.com/coder/websocket"
)

func TestGuestsHearOnlyAboutPeopleTheyShareAChannelWith(t *testing.T) {
	c := newCluster(t)
	ann, bob, gus := c.User("ann"), c.User("bob"), c.User("gus")
	c.Exec(`UPDATE users SET is_guest=true WHERE id=$1`, gus.ID)
	team := c.Team("ops", ann, bob, gus)
	c.Channel(team, "public", "shared", ann, gus)
	news := func() {
		for _, u := range []*core.User{bob, ann, gus} {
			emit(t, c.a.app, core.ToAll(), "user.updated", map[string]any{"user": map[string]any{"id": u.ID, "isGuest": u == gus}})
		}
		emit(t, c.a.app, core.ToTeam(team), "channel.created", map[string]any{"channel": map[string]any{"name": "plans"}})
	}
	about := func(g *client, last string) (heard string) {
		for {
			f := g.next()
			for name, u := range map[string]*core.User{"ann ": ann, "bob ": bob, "gus ": gus} {
				own := f.T == "presence" && u == gus // sent when the socket opens
				if strings.Contains(string(f.D), u.ID.String()) && !own {
					heard += f.T + " " + name
				}
			}
			if f.T == "channel.created" {
				heard += "channel "
			}
			if f.T == last {
				return
			}
		}
	}
	const want = "user.updated ann user.updated gus "
	g := dial(t, c.b, gus, 0)
	since := g.hello.LastID
	news()
	if err := ws.Ephemeral(context.Background(), c.a.app, core.ToAll(), "presence", map[string]any{"userId": bob.ID, "presence": "online"}); err != nil {
		t.Fatal(err)
	}
	emit(t, c.a.app, core.ToAll(), "test.end", nil)
	if got := about(g, "test.end"); got != want {
		t.Errorf("live: %s", got)
	}
	if got := about(dial(t, c.b, gus, since), "test.end"); got != want {
		t.Errorf("resumed: %s", got)
	}
}

func TestSocketEndsWithItsToken(t *testing.T) {
	c := newCluster(t)
	ann := c.User("ann")
	tokens := []core.ID{core.NewID(), core.NewID()}
	for _, id := range tokens {
		c.Exec(`INSERT INTO access_tokens(id,user_id,token_hash,name) VALUES($1,$2,$3,'x')`, id, ann.ID, core.HashToken(id.String()))
	}
	plain := c.b.app.Authenticate
	c.b.app.Authenticate = func(r *http.Request) (*core.User, *core.Session, error) {
		u, _, err := plain(r)
		if err == nil { // the session header carries the token here
			u.TokenID, _ = core.ParseID(r.Header.Get("X-Test-Session"))
		}
		return u, nil, err
	}
	gone, kept := dial(t, c.b, ann, 0, tokens[0]), dial(t, c.b, ann, 0, tokens[1])
	c.Exec(`DELETE FROM access_tokens WHERE id=$1`, tokens[0])
	emit(t, c.a.app, core.ToUser(ann.ID), "session.revoked", map[string]any{"sessionId": tokens[0]})
	if err := <-gone.err; websocket.CloseStatus(err) != 4401 {
		t.Fatal(err)
	}
	emit(t, c.a.app, core.ToUser(ann.ID), "test.end", nil)
	kept.upTo("test.end")
	// An ending nobody announced, such as an expiry date, is found by the regular check.
	c.b.app.LiveCredentials = func(context.Context, []core.ID, []core.ID) (map[core.ID]bool, error) { return nil, nil }
	c.b.hub.Recheck(context.Background())
	if err := <-kept.err; websocket.CloseStatus(err) != 4401 {
		t.Fatal(err)
	}
}

func TestFrameFloodIsCutOff(t *testing.T) {
	c := newCluster(t)
	a := dial(t, c.a, c.User("ann"), 0)
	for range 5000 {
		if a.ws.Write(context.Background(), websocket.MessageText, []byte(`{"t":"ping"}`)) != nil {
			break
		}
	}
	if err := <-a.err; websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatal(err)
	}
}
