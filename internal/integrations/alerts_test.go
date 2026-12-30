package integrations

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"idaten/internal/core"
)

func (e *env) alert(h incomingHook, body string) core.ID {
	e.T.Helper()
	if code, reply := e.send(h, "application/json", body); code != 200 {
		e.T.Fatal(code, reply)
	}
	var id core.ID
	if err := e.App.DB.QueryRow(context.Background(), `SELECT id FROM messages WHERE props->'attachments' IS NOT NULL ORDER BY seq DESC LIMIT 1`).Scan(&id); err != nil {
		e.T.Fatal(err)
	}
	return id
}

type shown struct {
	Props struct {
		Alert *alert `json:"alert"`
	} `json:"props"`
}

func (e *env) state(msg core.ID) alert {
	e.T.Helper()
	var m shown
	e.Must(200, e.admin, "GET", "/messages/"+msg.String(), nil, &m)
	if m.Props.Alert == nil {
		e.T.Fatal("the message carries no alert")
	}
	return *m.Props.Alert
}

func (e *env) give(want int, by *core.User, msg core.ID, to, expect *core.User) {
	e.T.Helper()
	body := map[string]any{}
	if to != nil {
		body["userId"] = to.ID
	}
	if expect != nil {
		body["expect"] = expect.ID
	}
	e.Must(want, by, "PUT", "/messages/"+msg.String()+"/alert/owner", body, nil)
}

func (e *env) pending(u *core.User, msg core.ID) int {
	return e.count(`SELECT count(*) FROM mentions WHERE message_id=$1 AND user_id=$2 AND done_at IS NULL`, msg, u.ID)
}
func (e *env) queued(u *core.User, msg core.ID, reason string) int {
	return e.count(`SELECT count(*) FROM notification_queue WHERE message_id=$1 AND user_id=$2 AND payload->>'reason'=$3 AND done_at IS NULL`, msg, u.ID, reason)
}

func TestTwoPeopleTakeAndOneWins(t *testing.T) {
	e := setup(t)
	msg := e.alert(e.hook(e.admin, e.open, true), alertmanagerFiring)
	for range 8 {
		var wg sync.WaitGroup
		codes := make([]int, 2)
		for i, u := range []*core.User{e.sam, e.pat} {
			wg.Go(func() {
				codes[i] = e.Do(u, "PUT", "/messages/"+msg.String()+"/alert/owner", map[string]any{"userId": u.ID, "expect": nil}, nil)
			})
		}
		wg.Wait()
		if codes[0]+codes[1] != 200+409 {
			t.Fatal("both or neither got it:", codes)
		}
		owner := e.state(msg).Owner
		winner := e.sam
		if owner == e.pat.ID {
			winner = e.pat
		}
		e.give(200, winner, msg, nil, winner)
	}
}

func TestOwnershipRules(t *testing.T) {
	e := setup(t)
	guest, outsider := e.User("guest"), e.User("outsider")
	e.Exec(`UPDATE users SET is_guest=true WHERE id=$1`, guest.ID)
	e.Team("other", outsider)
	e.Exec(`INSERT INTO team_members(team_id,user_id) VALUES($1,$2)`, e.team, guest.ID)
	e.Exec(`INSERT INTO channel_members(channel_id,user_id) VALUES($1,$2)`, e.open, guest.ID)
	guest, _ = e.App.UserByID(context.Background(), guest.ID)
	msg := e.alert(e.hook(e.admin, e.open, true), alertmanagerFiring)
	lazy := e.User("lazy") // in the team, not in the channel
	e.Exec(`INSERT INTO team_members(team_id,user_id) VALUES($1,$2)`, e.team, lazy.ID)

	e.give(403, guest, msg, guest, nil)
	e.give(403, lazy, msg, lazy, nil)
	e.give(404, outsider, msg, outsider, nil)
	e.give(422, e.sam, msg, guest, nil)
	e.give(422, e.sam, msg, lazy, nil)
	e.give(200, e.sam, msg, e.sam, nil)
	first := e.state(msg)
	e.give(200, e.sam, msg, e.sam, nil) // a second press changes nothing

	// Somebody who had not seen that sam has it cannot take it, and is told who does.
	var refusal struct{ Error core.Error }
	if code := e.Do(e.pat, "PUT", "/messages/"+msg.String()+"/alert/owner", map[string]any{"userId": e.pat.ID}, &refusal); code != 409 ||
		refusal.Error.Msg != "sam has this alert now." || refusal.Error.Fields["owner"] != e.sam.ID.String() {
		t.Fatal(code, refusal.Error)
	}
	e.give(200, e.pat, msg, e.pat, e.sam) // having seen it, they may
	if a := e.state(msg); a.Owner != e.pat.ID || !a.FirstTakenAt.Equal(*first.TakenAt) {
		t.Fatalf("%+v", a)
	}
	var got struct {
		History []alertEvent `json:"history"`
	}
	e.Must(200, guest, "GET", "/messages/"+msg.String()+"/alert", nil, &got)
	if len(got.History) != 2 || got.History[0].ActorID != e.pat.ID || got.History[0].Action != "took" {
		t.Fatalf("%+v", got.History)
	}
	e.Must(404, outsider, "GET", "/messages/"+msg.String()+"/alert", nil, nil)
	e.Must(404, outsider, "GET", "/channels/"+e.open.String()+"/alerts?state=open", nil, nil)
	if e.count(`SELECT count(*) FROM messages WHERE channel_id=$1`, e.open) != 1 {
		t.Fatal("taking must not post anything")
	}
}

func TestUpdatesKeepTheOwner(t *testing.T) {
	e := setup(t)
	h := e.hook(e.admin, e.open, true)
	msg := e.alert(h, alertmanagerFiring)
	e.give(200, e.sam, msg, e.sam, nil)
	taken := e.state(msg)

	e.send(h, "application/json", alertmanagerFiring)
	e.send(h, "application/json", strings.ReplaceAll(alertmanagerFiring, `"severity":"critical"`, `"severity":"warning"`))
	if a := e.state(msg); a.Owner != e.sam.ID || a.State != "firing" || !a.TakenAt.Equal(*taken.TakenAt) || !a.FiredAt.Equal(taken.FiredAt) {
		t.Fatalf("an update lost the owner: %+v", a)
	}
	var list struct {
		Items           []alertRow `json:"items"`
		Firing, Unowned int
	}
	e.Must(200, e.pat, "GET", "/channels/"+e.open.String()+"/alerts?state=taken", nil, &list)
	if len(list.Items) != 1 || list.Firing != 1 || list.Unowned != 0 {
		t.Fatalf("%+v", list)
	}

	e.send(h, "application/json", strings.ReplaceAll(alertmanagerFiring, `"status":"firing"`, `"status":"resolved"`))
	a := e.state(msg)
	if a.State != "resolved" || a.Owner != e.sam.ID || a.ResolvedAt == nil || a.FirstTakenAt == nil {
		t.Fatalf("%+v", a)
	}
	e.give(409, e.pat, msg, e.pat, e.sam)

	next := e.alert(h, alertmanagerFiring)
	if next == msg || !e.state(next).Owner.IsZero() {
		t.Fatal("firing again must be a new alert with no owner")
	}
}

func TestFluxProgressingIsNotAnAlert(t *testing.T) {
	e := setup(t)
	h := e.hook(e.admin, e.open, true)
	msg := e.alert(h, strings.NewReplacer(`"error"`, `"info"`, "ArtifactFailed", "Progressing").Replace(fluxError))
	if e.count(`SELECT count(*) FROM alerts`) != 0 {
		t.Fatal("progressing is not something to take")
	}
	e.send(h, "application/json", fluxError)
	if e.state(msg).State != "firing" {
		t.Fatal("the failure that followed is an alert")
	}
}

func TestAlertsFromBeforeCanBeTaken(t *testing.T) {
	e := setup(t)
	msg := e.alert(e.hook(e.admin, e.open, true), alertmanagerFiring)
	e.Exec(`DELETE FROM alerts`)
	e.Exec(`UPDATE messages SET props=props-'alert'`)
	e.give(200, e.sam, msg, e.sam, nil)
	if e.state(msg).Owner != e.sam.ID {
		t.Fatal("not taken")
	}
	e.Exec(`DELETE FROM alerts`)
	e.Exec(`DELETE FROM webhook_alerts`) // resolved before the upgrade: nothing to take
	e.give(404, e.sam, msg, e.sam, nil)
}

func TestHandOverTellsTheNewOwner(t *testing.T) {
	e := setup(t)
	msg := e.alert(e.hook(e.admin, e.open, true), alertmanagerFiring)
	e.give(200, e.sam, msg, e.sam, nil)
	if e.pending(e.sam, msg)+e.queued(e.sam, msg, "handover") != 0 {
		t.Fatal("taking it yourself notifies nobody")
	}
	e.give(200, e.sam, msg, e.pat, e.sam)
	if e.pending(e.pat, msg) != 1 || e.queued(e.pat, msg, "handover") != 1 {
		t.Fatal("pat was not told")
	}
	e.give(200, e.pat, msg, e.sam, e.pat) // and back again before anything was sent
	if e.pending(e.pat, msg)+e.queued(e.pat, msg, "handover") != 0 || e.pending(e.sam, msg) != 1 {
		t.Fatal("the hand-back did not move the entry")
	}
}

func TestOnCallIsToldOnceAndCleared(t *testing.T) {
	e := setup(t)
	h := e.hook(e.admin, e.open, true)
	path := "/channels/" + e.open.String() + "/rota"
	body := map[string]any{"userIds": []core.ID{e.pat.ID}, "turnDays": 7, "startsOn": "2026-01-05", "changeAt": "09:00", "timezone": "Europe/London"}
	e.Must(403, e.sam, "PUT", path, body, nil)
	outsider := e.User("outsider")
	e.Must(422, e.admin, "PUT", path, map[string]any{"userIds": []core.ID{outsider.ID}, "turnDays": 7, "startsOn": "2026-01-05", "changeAt": "09:00", "timezone": "UTC"}, nil)
	var view struct {
		OnCall *onCall `json:"onCall"`
	}
	e.Must(200, e.admin, "PUT", path, body, &view)
	if view.OnCall == nil || view.OnCall.UserID != e.pat.ID {
		t.Fatalf("%+v", view.OnCall)
	}

	msg := e.alert(h, alertmanagerFiring)
	e.send(h, "application/json", alertmanagerFiring) // a repeat
	if e.pending(e.pat, msg) != 1 || e.queued(e.pat, msg, "oncall") != 1 || e.count(`SELECT count(*) FROM notification_queue WHERE message_id=$1`, msg) != 1 {
		t.Fatal("on call must be told once")
	}
	if e.count(`SELECT mention_count FROM channel_members WHERE channel_id=$1 AND user_id=$2`, e.open, e.pat.ID) != 1 {
		t.Fatal("no badge")
	}
	e.give(200, e.sam, msg, e.sam, nil)
	if e.pending(e.pat, msg)+e.queued(e.pat, msg, "oncall") != 0 || e.count(`SELECT mention_count FROM channel_members WHERE channel_id=$1 AND user_id=$2`, e.open, e.pat.ID) != 0 {
		t.Fatal("somebody has it; the entry must clear")
	}

	// Somebody who already hears everything in the channel is not told a second time.
	e.send(h, "application/json", strings.ReplaceAll(alertmanagerFiring, `"status":"firing"`, `"status":"resolved"`))
	e.Exec(`UPDATE channel_members SET notify='all' WHERE channel_id=$1 AND user_id=$2`, e.open, e.pat.ID)
	next := e.alert(h, alertmanagerFiring)
	if e.pending(e.pat, next) != 1 || e.count(`SELECT count(*) FROM notification_queue WHERE message_id=$1 AND user_id=$2 AND kind='push'`, next, e.pat.ID) != 1 {
		t.Fatal("told twice, or not at all")
	}

	// A swap puts somebody else on call for a while.
	e.Must(200, e.admin, "POST", path+"/swaps", map[string]any{"userId": e.sam.ID, "startsAt": time.Now().Add(-time.Minute), "endsAt": time.Now().Add(time.Hour)}, &view)
	if view.OnCall.UserID != e.sam.ID || !view.OnCall.Swap {
		t.Fatalf("%+v", view.OnCall)
	}
}

func TestRotaTurns(t *testing.T) {
	a, b, c := core.NewID(), core.NewID(), core.NewID()
	all := map[core.ID]bool{a: true, b: true, c: true}
	r := &rota{UserIDs: []core.ID{a, b, c}, TurnDays: 7, StartsOn: "2026-03-02", ChangeAt: "09:00", Timezone: "America/New_York"}
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	on := func(when string, want core.ID, until string, swaps ...swap) {
		t.Helper()
		got, err := r.who(at(when), swaps, all)
		if err != nil || got == nil || got.UserID != want || !got.Until.Equal(at(until)) {
			t.Errorf("at %s: %+v %v, want %v until %s", when, got, err, want, until)
		}
	}
	on("2026-02-01T00:00:00Z", a, "2026-03-09T13:00:00Z") // before the first day, the first turn covers
	// Clocks go forward on 8 March: the change stays at 09:00 local, which is now 13:00 UTC and no longer 14:00.
	on("2026-03-09T12:59:59Z", a, "2026-03-09T13:00:00Z")
	on("2026-03-09T13:00:00Z", b, "2026-03-16T13:00:00Z")
	on("2026-03-23T13:00:00Z", a, "2026-03-30T13:00:00Z")
	// And back on 1 November.
	on("2026-11-02T13:59:59Z", b, "2026-11-02T14:00:00Z")
	on("2026-11-02T14:00:00Z", c, "2026-11-09T14:00:00Z")

	// A swap covers its period and no more; the newest of two wins; the rota is unmoved afterwards.
	one := swap{UserID: c, StartsAt: at("2026-03-10T00:00:00Z"), EndsAt: at("2026-03-12T00:00:00Z")}
	two := swap{UserID: a, StartsAt: at("2026-03-11T00:00:00Z"), EndsAt: at("2026-03-11T12:00:00Z")}
	on("2026-03-09T14:00:00Z", b, "2026-03-10T00:00:00Z", one, two)
	on("2026-03-10T00:00:00Z", c, "2026-03-11T00:00:00Z", one, two)
	on("2026-03-11T06:00:00Z", a, "2026-03-11T12:00:00Z", one, two)
	on("2026-03-12T00:00:00Z", b, "2026-03-16T13:00:00Z", one, two)

	// Somebody who has left is passed over.
	delete(all, b)
	on("2026-03-09T13:00:00Z", c, "2026-03-16T13:00:00Z")
	if got, _ := r.who(at("2026-03-09T13:00:00Z"), nil, nil); got != nil {
		t.Error("nobody is left to be on call")
	}
}
