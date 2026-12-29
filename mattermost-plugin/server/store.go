package main

import (
	"encoding/json"
	"math/rand/v2"
	"slices"
	"strings"
	"time"
)

// What is kept, in Mattermost's own key-value store: one document per team and one per upgrade. Every change is a
// compare-and-set, so it holds on a cluster of Mattermost servers too.

type openRef struct {
	ID     string `json:"id"`
	App    string `json:"app"`
	Target string `json:"target"`
}
type pause struct {
	ID        string     `json:"id"` // of its own, or upgrade id and stage
	StageID   string     `json:"stageId"`
	Text      string     `json:"text"`
	From      time.Time  `json:"from"`
	To        *time.Time `json:"to"`
	UserID    string     `json:"userId"`
	UpgradeID string     `json:"upgradeId"` // "": it belongs to no upgrade
	LiftedAt  *time.Time `json:"liftedAt"`
}
type teamDoc struct {
	Flow    upgradeFlow      `json:"flow"`
	Open    []openRef        `json:"open"`
	Ended   []string         `json:"ended"` // newest first
	Pauses  []pause          `json:"pauses"`
	Running []runningVersion `json:"running"`
}
type turn struct {
	Step   string     `json:"step"`
	Label  string     `json:"label"`
	Starts *time.Time `json:"starts,omitempty"` // a pause that begins later; none: now
	Told   bool       `json:"told"`
}
type upgradeDoc struct {
	ID          string          `json:"id"`
	TeamID      string          `json:"teamId"`
	App         string          `json:"app"`
	FromVersion string          `json:"fromVersion"`
	Ticket      upgradeTicket   `json:"ticket"`
	TicketBy    string          `json:"ticketBy"` // whose account reads the ticket
	CreatorID   string          `json:"creatorId"`
	CreatedAt   time.Time       `json:"createdAt"`
	PostID      string          `json:"postId"`
	Events      []upgradeEvent  `json:"events"`
	Turns       map[string]turn `json:"turns"`
}

func teamKey(id string) string      { return "team:" + id }
func upgradeKVKey(id string) string { return "upgrade:" + id }

const teamsKey = "teams"

func load[T any](p *Plugin, key string) (*T, []byte, error) {
	raw, appErr := p.API.KVGet(key)
	if appErr != nil {
		return nil, nil, appErr
	}
	if raw == nil {
		return nil, nil, nil
	}
	v := new(T)
	return v, raw, json.Unmarshal(raw, v)
}

// change reads, changes and writes one document, and starts over when somebody else wrote it in between. fn may run
// more than once, so it changes nothing but the document. A nil fn result with the document unchanged writes nothing.
func change[T any](p *Plugin, key string, fresh func() *T, fn func(*T) error) (*T, error) {
	for try := range 12 {
		v, raw, err := load[T](p, key)
		if err != nil {
			return nil, err
		}
		if v == nil {
			if fresh == nil {
				return nil, notFound("That")
			}
			v = fresh()
		}
		if err := fn(v); err != nil {
			return nil, err
		}
		out, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		if raw != nil && string(raw) == string(out) {
			return v, nil
		}
		ok, appErr := p.API.KVCompareAndSet(key, raw, out)
		if appErr != nil {
			return nil, appErr
		}
		if ok {
			return v, nil
		}
		time.Sleep(time.Duration(rand.IntN(10*(try+1))+1) * time.Millisecond)
	}
	return nil, conflict("Several people changed this at the same moment. Try again.")
}

func newTeamDoc() *teamDoc { return &teamDoc{Flow: defaultUpgradeFlow()} }

func (p *Plugin) team(id string) (*teamDoc, error) {
	t, _, err := load[teamDoc](p, teamKey(id))
	if t == nil && err == nil {
		t = newTeamDoc()
	}
	return t, err
}

// changeTeam also remembers that the team uses the plugin, for the background jobs.
func (p *Plugin) changeTeam(id string, fn func(*teamDoc) error) (*teamDoc, error) {
	t, err := change(p, teamKey(id), newTeamDoc, fn)
	if err != nil {
		return nil, err
	}
	_, err = change(p, teamsKey, func() *[]string { return &[]string{} }, func(l *[]string) error {
		if !slices.Contains(*l, id) {
			*l = append(*l, id)
		}
		return nil
	})
	return t, err
}

func (p *Plugin) upgrade(id string) (*upgradeDoc, error) {
	if len(id) != 26 {
		return nil, notFound("That upgrade")
	}
	u, _, err := load[upgradeDoc](p, upgradeKVKey(id))
	if u == nil && err == nil {
		err = notFound("That upgrade")
	}
	return u, err
}

// index puts an upgrade in the list it belongs to.
func (p *Plugin) index(u *upgradeDoc) error {
	fold := foldUpgrade(u.Events)
	_, err := p.changeTeam(u.TeamID, func(t *teamDoc) error {
		if i := slices.IndexFunc(t.Open, func(r openRef) bool { return r.ID == u.ID }); fold.ended != nil {
			if i >= 0 {
				t.Open = slices.Delete(t.Open, i, i+1)
			}
			if !slices.Contains(t.Ended, u.ID) {
				t.Ended = slices.Insert(t.Ended, 0, u.ID)
			}
		} else {
			ref := openRef{u.ID, u.App, fold.versions[len(fold.versions)-1]}
			if i >= 0 {
				t.Open[i] = ref
			} else {
				t.Open = append(t.Open, ref)
			}
			t.Ended = slices.DeleteFunc(t.Ended, func(id string) bool { return id == u.ID })
		}
		return nil
	})
	return err
}

// view works the line out of the document.
func (u *upgradeDoc) view(t *teamDoc, now time.Time) (*upgradeView, *upgradeFold) {
	v := &upgradeView{ID: u.ID, TeamID: u.TeamID, App: u.App, FromVersion: u.FromVersion, CreatorID: u.CreatorID, CreatedAt: u.CreatedAt, MessageID: u.PostID}
	if u.Ticket.Key != "" {
		k := u.Ticket
		v.Ticket = &k
	}
	fold := foldUpgrade(u.Events)
	lineOf(v, fold, &t.Flow, t.Running, now)
	return v, fold
}

func (u *upgradeDoc) add(e upgradeEvent) {
	e.ID = 1
	if n := len(u.Events); n > 0 {
		e.ID = u.Events[n-1].ID + 1
	}
	e.At = time.Now().UTC().Truncate(time.Millisecond)
	u.Events = append(u.Events, e)
}

// settle writes down what can be read now and was not yet, then works out whose turn it is. member says who can have one.
func (u *upgradeDoc) settle(t *teamDoc, member func(string) bool) *upgradeView {
	now := time.Now()
	v, fold := u.view(t, now)
	if fold.ended == nil {
		saw := false
		for i := range v.Steps {
			st := &v.Steps[i]
			// Taken back by a person: a machine does not overrule that.
			if st.Kind == "ticket" || st.Mark != nil || st.Seen != nil || fold.undone[st.ID] {
				continue
			}
			if ok, text := seeStep(st, &t.Flow, v.Ticket, u.App, t.Running); ok {
				saw = true
				u.add(upgradeEvent{Action: "saw", Step: st.ID, Text: cut(text, maxText)})
			}
		}
		if saw {
			v, fold = u.view(t, now)
		}
	}
	turns := map[string]turn{}
	give := func(st *upgradeStep, label string, starts *time.Time) {
		for _, h := range t.Flow.holders(st.Role) {
			if _, ok := turns[h]; ok || !member(h) {
				continue
			}
			n := turn{Step: st.ID, Label: label, Starts: starts}
			if had, ok := u.Turns[h]; ok && had.Step == st.ID && starts == nil { // the same step again: nobody is told twice
				n.Told = had.Told
			}
			turns[h] = n
		}
	}
	if fold.ended == nil {
		if st := v.step(v.CurrentID); st != nil && v.Blocked == nil {
			var starts *time.Time
			if v.StartsAt != nil && v.StartsAt.After(now) {
				starts = v.StartsAt
			}
			give(st, st.Label, starts)
		}
		for _, l := range v.Liftable {
			st := v.step(l)
			give(st, "Lift the "+st.Label, nil)
		}
	}
	u.Turns = turns
	return v
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n-1])) + "…"
	}
	return s
}
