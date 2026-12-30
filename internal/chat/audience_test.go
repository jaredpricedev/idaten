package chat_test

import (
	"fmt"
	"slices"
	"testing"

	"idaten/internal/core"
)

type audienceReply struct {
	People  int `json:"people"`
	Members int `json:"members"`
	Teams   []struct {
		ID     core.ID `json:"id"`
		Name   string  `json:"name"`
		People int     `json:"people"`
		Home   bool    `json:"home"`
		Open   bool    `json:"open"`
	} `json:"teams"`
	Guests     []core.ID `json:"guests"`
	GuestCount int       `json:"guestCount"`
	Users      []struct {
		ID core.ID `json:"id"`
	} `json:"users"`
	Auditors bool `json:"auditors"`
}

func (w *world) audience(u *core.User, ch core.ID) (a audienceReply) {
	w.T.Helper()
	w.Must(200, u, "GET", path("/channels/", ch, "/audience"), nil, &a)
	return a
}

// teams reads "name:people" for each team, with a star on the home team.
func (a audienceReply) teams() (out []string) {
	for _, t := range a.Teams {
		s := fmt.Sprintf("%s:%d", t.Name, t.People)
		if t.Home {
			s += "*"
		}
		out = append(out, s)
	}
	return out
}

func (w *world) expect(ch core.ID, people, members, guests int, teams ...string) audienceReply {
	w.T.Helper()
	a := w.audience(w.owner, ch)
	if a.People != people || a.Members != members || a.GuestCount != guests || !slices.Equal(a.teams(), teams) {
		w.T.Errorf("audience = %d people, %d members, %d guests, teams %v; want %d, %d, %d, %v", a.People, a.Members, a.GuestCount, a.teams(), people, members, guests, teams)
	}
	if len(a.Guests) != min(guests, 50) || len(a.Users) != len(a.Guests) {
		w.T.Errorf("guests = %d ids and %d users for %d guests", len(a.Guests), len(a.Users), guests)
	}
	return a
}

func (w *world) join(ch core.ID, users ...*core.User) {
	w.T.Helper()
	for _, u := range users {
		w.Exec(`INSERT INTO channel_members(channel_id,user_id) VALUES($1,$2)`, ch, u.ID)
	}
}

func TestAudienceOfPublicAndPrivate(t *testing.T) {
	w := newWorld(t)
	// The team has five people. The guest is not in the channel, so cannot open it; root is in no team.
	w.expect(w.pub, 4, 1, 0, "ops:4*")
	w.expect(w.priv, 1, 1, 0)
	w.join(w.pub, w.guest, w.mate)
	a := w.expect(w.pub, 5, 3, 1, "ops:4*") // a guest reads it, but the team row counts who needs no invitation
	if a.Guests[0] != w.guest.ID || a.Users[0].ID != w.guest.ID {
		t.Errorf("guests = %v", a.Guests)
	}
	w.join(w.priv, w.guest, w.mate)
	w.expect(w.priv, 3, 3, 1)

	// Neither bots nor deactivated accounts are counted, in the channel or in the team.
	bot, gone := w.User("bot"), w.User("gone")
	w.Exec(`UPDATE users SET kind='bot' WHERE id=$1`, bot.ID)
	w.Exec(`INSERT INTO team_members(team_id,user_id) VALUES($1,$2),($1,$3)`, w.team, bot.ID, gone.ID)
	w.join(w.priv, bot, gone)
	w.join(w.pub, bot, gone)
	w.expect(w.priv, 4, 4, 1)
	w.expect(w.pub, 6, 4, 1, "ops:5*")
	w.Exec(`UPDATE users SET deactivated_at=now() WHERE id=$1`, gone.ID)
	w.expect(w.priv, 3, 3, 1)
	w.expect(w.pub, 5, 3, 1, "ops:4*")

	// A membership left behind by somebody outside the team gives no access, so it is not counted.
	w.join(w.priv, w.outsider)
	w.expect(w.priv, 3, 3, 1)
}

func TestAudienceOfASharedChannel(t *testing.T) {
	w := newWorld(t)
	both, net, visitor := w.User("both"), w.User("net"), w.User("visitor")
	w.Exec(`UPDATE users SET is_guest=true WHERE id=$1`, visitor.ID)
	other := w.Team("net", net, both, visitor)
	w.Team("unrelated", w.outsider)
	w.Exec(`INSERT INTO team_members(team_id,user_id) VALUES($1,$2)`, w.team, both.ID)
	w.Exec(`UPDATE channels SET shared_team_ids=ARRAY[$2::uuid] WHERE id=$1`, w.pub, other)
	// ops: owner, mate, excluded, removed, both. net: net, both. Six people, because both is one.
	w.expect(w.pub, 6, 1, 0, "ops:5*", "net:2")
	w.join(w.pub, visitor, both)
	w.expect(w.pub, 7, 3, 1, "ops:5*", "net:2")
	// Seen from the other team it is the same answer.
	if a := w.audience(net, w.pub); a.People != 7 || !slices.Equal(a.teams(), []string{"ops:5*", "net:2"}) {
		t.Errorf("from the shared team: %d %v", a.People, a.teams())
	}
	// A private shared channel has members only, from either team.
	w.Exec(`UPDATE channels SET shared_team_ids=ARRAY[$2::uuid] WHERE id=$1`, w.priv, other)
	w.join(w.priv, net, visitor)
	w.expect(w.priv, 3, 3, 1)
	// Ending the sharing takes their people out of the count, even before their memberships are cleared.
	w.Exec(`UPDATE channels SET shared_team_ids='{}' WHERE id IN ($1,$2)`, w.pub, w.priv)
	w.expect(w.pub, 5, 2, 0, "ops:5*") // both is still in ops
	w.expect(w.priv, 1, 1, 0)
}

func TestAudienceUnderAnAccessRule(t *testing.T) {
	w := newWorld(t)
	// owner and mate hold the clearance; excluded has a stale membership of the ruled channel.
	w.expect(w.ruled, 1, 1, 0)
	w.Exec(`UPDATE channels SET access_policy=$2 WHERE id=$1`, w.pub, needSecret)
	w.join(w.pub, w.guest, w.excluded)
	w.expect(w.pub, 2, 1, 0, "ops:2*")
	w.Exec(`UPDATE users SET attributes='{"clearance":["secret"],"nation":["x"]}' WHERE id=$1`, w.guest.ID)
	w.expect(w.pub, 3, 2, 1, "ops:2*")
	w.Exec(`UPDATE channels SET access_policy='{"all":[{"attr":"nation","op":"not_in","values":["x"]}]}' WHERE id=$1`, w.pub)
	w.expect(w.pub, 4, 2, 0, "ops:4*")
}

func TestAudienceSaysWhichTeamsAreOpen(t *testing.T) {
	w := newWorld(t)
	other := w.Team("net", w.User("n1"))
	w.Exec(`UPDATE channels SET shared_team_ids=ARRAY[$2::uuid] WHERE id=$1`, w.pub, other)
	open := func() (out []bool) {
		for _, t := range w.audience(w.owner, w.pub).Teams {
			out = append(out, t.Open)
		}
		return out
	}
	if got := open(); !slices.Equal(got, []bool{false, false}) {
		t.Errorf("closed teams read as %v", got)
	}
	w.Exec(`UPDATE teams SET open=true WHERE id=$1`, other)
	if got := open(); !slices.Equal(got, []bool{false, true}) {
		t.Errorf("open = %v, want only net", got)
	}
	// Nobody can join an archived team, open or not.
	w.Exec(`UPDATE teams SET archived_at=now() WHERE id=$1`, other)
	if got := open(); !slices.Equal(got, []bool{false, false}) {
		t.Errorf("an archived team reads as %v", got)
	}
}

// The number must be the number of people the server would actually let in, whatever the mix.
func TestAudienceAgreesWithAccess(t *testing.T) {
	w := newWorld(t)
	other := w.Team("net", w.User("n1"), w.mate)
	w.Exec(`UPDATE channels SET shared_team_ids=ARRAY[$2::uuid] WHERE id=$1`, w.pub, other)
	w.join(w.pub, w.guest, w.outsider)
	shared := w.Channel(w.team, "public", "ruled-open", w.owner)
	w.Exec(`UPDATE channels SET access_policy=$2, shared_team_ids=ARRAY[$3::uuid] WHERE id=$1`, shared, needSecret, other)
	rows, err := w.App.DB.Query(t.Context(), `SELECT id FROM users WHERE kind='person' AND deactivated_at IS NULL`)
	if err != nil {
		t.Fatal(err)
	}
	var everyone []core.ID
	for rows.Next() {
		var id core.ID
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		everyone = append(everyone, id)
	}
	for _, ch := range []core.ID{w.pub, w.priv, w.ruled, shared} {
		in := 0
		for _, id := range everyone {
			u, err := w.App.UserByID(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.App.CanRead(t.Context(), u, ch); err == nil {
				in++
			}
		}
		if a := w.audience(w.owner, ch); a.People != in {
			t.Errorf("channel %s: counted %d, %d can read it", ch, a.People, in)
		}
	}
}

func TestWhoMayAskForTheAudience(t *testing.T) {
	w := newWorld(t)
	for _, c := range []struct {
		who  string
		u    *core.User
		ch   core.ID
		want int
	}{
		{"member", w.owner, w.priv, 200}, {"team member on public", w.mate, w.pub, 200},
		{"non-member on private", w.mate, w.priv, 404}, {"removed member", w.removed, w.priv, 404},
		{"guest not in the channel", w.guest, w.pub, 404}, {"outside the team", w.outsider, w.pub, 404},
		{"system admin without membership", w.root, w.priv, 404}, {"stale member under a rule", w.excluded, w.ruled, 404},
		{"no such channel", w.owner, core.NewID(), 404}, {"signed out", nil, w.pub, 401},
	} {
		if got := w.Do(c.u, "GET", path("/channels/", c.ch, "/audience"), nil, nil); got != c.want {
			t.Errorf("%s: got %d, want %d", c.who, got, c.want)
		}
	}
	w.join(w.priv, w.guest)
	if a := w.audience(w.guest, w.priv); a.People != 2 || a.GuestCount != 1 {
		t.Errorf("guest member sees %+v", a)
	}
}

func TestAudienceOfADirectMessage(t *testing.T) {
	w := newWorld(t)
	var ch struct {
		ID core.ID `json:"id"`
	}
	w.Must(200, w.owner, "POST", "/direct", map[string]any{"userIds": []core.ID{w.mate.ID}}, &ch)
	w.expect(ch.ID, 2, 2, 0)
}

func TestAudienceNamesAtMostFiftyGuests(t *testing.T) {
	w := newWorld(t)
	for i := range 53 {
		g := w.User(fmt.Sprintf("g%02d", i))
		w.Exec(`UPDATE users SET is_guest=true WHERE id=$1`, g.ID)
		w.Exec(`INSERT INTO team_members(team_id,user_id) VALUES($1,$2)`, w.team, g.ID)
		w.join(w.priv, g)
	}
	a := w.expect(w.priv, 54, 54, 53)
	if a.Users[0].ID != a.Guests[0] {
		t.Errorf("users and guests are in different orders")
	}
}

func TestAudienceSaysWhetherAnybodyCanExport(t *testing.T) {
	w := newWorld(t)
	auditors := func() bool { return w.audience(w.owner, w.priv).Auditors }
	if !auditors() {
		t.Error("a system admin can export")
	}
	w.Exec(`UPDATE users SET deactivated_at=now() WHERE id=$1`, w.root.ID)
	if auditors() {
		t.Error("nobody active holds the permissions")
	}
	// Export and review take both permissions; either alone reads nothing.
	w.Exec(`INSERT INTO roles(name,display_name,permissions) VALUES('holds','Holds','{compliance.manage}'),('reader','Reader','{messages.read_any}')`)
	a, b := w.User("a", "holds"), w.User("b", "reader")
	if auditors() {
		t.Errorf("one permission each for %s and %s", a.Username, b.Username)
	}
	w.Exec(`UPDATE users SET roles='{holds,reader}' WHERE id=$1`, a.ID)
	if !auditors() {
		t.Error("two roles together can export")
	}
	w.Exec(`UPDATE users SET roles='{compliance_officer}' WHERE id=$1`, a.ID)
	if !auditors() {
		t.Error("a compliance officer can export")
	}
}
