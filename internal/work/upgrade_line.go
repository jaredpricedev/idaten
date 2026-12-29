package work

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"muster/internal/core"
)

// The line of an upgrade, worked out from its events. The rules are QUIRK's (docs/design.md there, "Upgrades"):
// what a machine can read is filled in and shown, everything else is marked by a person, and nothing is assumed. A step
// that others went past stays open as "unsure" until somebody confirms it. Nothing here pauses or deploys anything.

type upgradeRole struct {
	Name    string    `json:"name"`
	UserIDs []core.ID `json:"userIds"`
}
type upgradeSignoff struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}
type upgradeStage struct {
	ID           string           `json:"id"` // stays the same when the stage is renamed, so marks keep their place
	Name         string           `json:"name"`
	Environments []string         `json:"environments"` // empty: nothing reports its version, so people mark it
	PauseName    string           `json:"pauseName"`
	PauseRole    string           `json:"pauseRole"`
	UpgradeRole  string           `json:"upgradeRole"`
	Signoffs     []upgradeSignoff `json:"signoffs"`   // before the pause
	PlaybookID   core.ID          `json:"playbookId"` // followed to upgrade this stage; optional
}
type upgradeFlow struct {
	ApprovedStatuses []string       `json:"approvedStatuses"`
	TicketRole       string         `json:"ticketRole"`
	ApprovedRole     string         `json:"approvedRole"`
	Stages           []upgradeStage `json:"stages"`
	Roles            []upgradeRole  `json:"roles"`
	ChannelID        core.ID        `json:"channelId"` // where each upgrade gets a thread; none: nothing is posted
	Version          int            `json:"version"`
}

func defaultUpgradeFlow() upgradeFlow {
	return upgradeFlow{ApprovedStatuses: []string{"Approved"}, Roles: []upgradeRole{}, Stages: []upgradeStage{
		{ID: "dev", Name: "dev", PauseName: "PAUSE", Environments: []string{}, Signoffs: []upgradeSignoff{}},
		{ID: "prod", Name: "prod", PauseName: "PAUSE", Environments: []string{}, Signoffs: []upgradeSignoff{}},
	}}
}
func (f *upgradeFlow) holders(role string) []core.ID {
	for _, r := range f.Roles {
		if role != "" && r.Name == role {
			return r.UserIDs
		}
	}
	return nil
}
func (f *upgradeFlow) approves(status string) bool {
	return status != "" && slices.ContainsFunc(f.ApprovedStatuses, func(s string) bool { return strings.EqualFold(s, status) })
}

type upgradeEvent struct {
	ID     int64       `json:"id"`
	Action string      `json:"action"`
	Step   string      `json:"step"`
	Text   string      `json:"text"`
	Data   upgradeData `json:"data"`
	UserID core.ID     `json:"userId"` // null: Muster read it
	At     time.Time   `json:"at"`
}
type upgradeData struct {
	Versions []string   `json:"versions,omitempty"`
	Ticket   string     `json:"ticket,omitempty"`
	From     *time.Time `json:"from,omitempty"`
	To       *time.Time `json:"to,omitempty"`
	For      string     `json:"for,omitempty"` // the role it was marked for, by somebody who does not hold it
	Run      *core.ID   `json:"run,omitempty"` // the run that was started, or whose offer was taken up
}

type upgradeMark struct {
	UserID core.ID    `json:"userId"`
	At     time.Time  `json:"at"`
	Text   string     `json:"text"`
	For    string     `json:"for"`
	From   *time.Time `json:"from"`
	To     *time.Time `json:"to"`
}

// upgradeFold is what the events add up to.
type upgradeFold struct {
	versions    []string
	ticket      string
	linked      time.Time
	tickets     map[string]string // by stage: a ticket in another Jira, shown and never looked up
	done        map[string]*upgradeMark
	saw         map[string]*upgradeMark
	lifted      map[string]*upgradeMark
	undone      map[string]bool      // taken back by a person since it was last seen
	marked      map[string]time.Time // when a step was last marked or taken back
	blocked     *upgradeMark
	blockedStep string
	ended       *upgradeMark
	how         string
	last        time.Time
}

func foldUpgrade(events []upgradeEvent) *upgradeFold {
	f := &upgradeFold{tickets: map[string]string{}, done: map[string]*upgradeMark{}, saw: map[string]*upgradeMark{}, lifted: map[string]*upgradeMark{}, undone: map[string]bool{}, marked: map[string]time.Time{}}
	for _, e := range events {
		m := &upgradeMark{UserID: e.UserID, At: e.At, Text: e.Text, For: e.Data.For, From: e.Data.From, To: e.Data.To}
		f.last = e.At
		switch e.Action {
		case "start":
			f.versions, f.ticket, f.linked = e.Data.Versions, e.Data.Ticket, e.At
		case "path":
			f.versions = e.Data.Versions
		case "done":
			f.marked[e.Step] = e.At
			if had := f.done[e.Step]; had != nil && f.lifted[e.Step] == nil && m.From == nil && strings.HasPrefix(e.Step, "pause:") {
				m.From = cmp.Or(had.From, &had.At) // new times for a pause that is on: it goes on from when it began
			}
			f.done[e.Step] = m
			delete(f.lifted, e.Step)
			delete(f.undone, e.Step)
			if f.blockedStep == e.Step {
				f.blocked, f.blockedStep = nil, ""
			}
		case "saw":
			f.saw[e.Step] = m
			if f.blockedStep == e.Step {
				f.blocked, f.blockedStep = nil, ""
			}
		case "undo":
			f.marked[e.Step] = e.At
			delete(f.done, e.Step)
			delete(f.saw, e.Step)
			delete(f.lifted, e.Step)
			f.undone[e.Step] = true
		case "lift":
			f.lifted[e.Step] = m
		case "blocked":
			f.blocked, f.blockedStep = m, e.Step
		case "unblocked":
			f.blocked, f.blockedStep = nil, ""
		case "ticket":
			if stage, ok := strings.CutPrefix(e.Step, "ticket:"); ok {
				if f.tickets[stage] = e.Data.Ticket; e.Data.Ticket == "" {
					delete(f.tickets, stage)
				}
			} else if e.Data.Ticket != f.ticket {
				if f.ticket != "" { // an approval is for one ticket; another one needs its own
					delete(f.done, "approved")
					delete(f.saw, "approved")
				}
				delete(f.undone, "approved")
				f.ticket, f.linked = e.Data.Ticket, e.At
			}
		case "finish", "cancel":
			f.ended, f.how = m, e.Action
		case "reopen":
			f.ended, f.how = nil, ""
		}
	}
	return f
}

type upgradeStep struct {
	ID       string       `json:"id"`
	Kind     string       `json:"kind"` // ticket | approved | signoff | pause | upgraded
	Label    string       `json:"label"`
	Role     string       `json:"role"`
	StageID  string       `json:"stageId"`
	Version  string       `json:"version"`
	State    string       `json:"state"` // done | now | blocked | unsure | later
	Mark     *upgradeMark `json:"mark"`  // a person said so
	Seen     *upgradeMark `json:"seen"`  // Muster read so
	LiftedAt *time.Time   `json:"liftedAt"`
	Differs  string       `json:"differs"` // done, and what is read now says otherwise
	Detail   string       `json:"detail"`
	// Filled by withRuns, for steps that upgrade a stage.
	Playbook *stepPlaybook `json:"playbook"`
	Run      *stepRun      `json:"run"`
	Offer    string        `json:"offer"` // "" | start | confirm
}
type upgradeTicket struct {
	Key      string `json:"key"` // a Jira key, or an address in another Jira
	Title    string `json:"title"`
	Status   string `json:"status"`
	Category string `json:"category"`
}
type upgradeView struct {
	ID           core.ID           `json:"id"`
	TeamID       core.ID           `json:"teamId"`
	App          string            `json:"app"`
	FromVersion  string            `json:"fromVersion"`
	Versions     []string          `json:"versions"`
	Ticket       *upgradeTicket    `json:"ticket"`
	StageTickets map[string]string `json:"stageTickets"`
	Steps        []upgradeStep     `json:"steps"`
	CurrentID    string            `json:"currentId"` // "" when no step is left
	Blocked      *upgradeMark      `json:"blocked"`
	Liftable     []string          `json:"liftable"` // pauses that are still on after their stage is upgraded
	Since        time.Time         `json:"since"`    // how long the next step has waited
	StartsAt     *time.Time        `json:"startsAt"` // the next upgrade waits for its pause to begin
	EndsAt       *time.Time        `json:"endsAt"`   // and has to happen before this
	Ended        *upgradeMark      `json:"ended"`
	How          string            `json:"how"` // finish | cancel
	CreatorID    core.ID           `json:"creatorId"`
	CreatedAt    time.Time         `json:"createdAt"`
	MessageID    core.ID           `json:"messageId"`
	Events       []upgradeEvent    `json:"events,omitempty"`
}

type runningVersion struct {
	Environment string    `json:"environment"`
	App         string    `json:"app"`
	Versions    []string  `json:"versions"`
	ReportedAt  time.Time `json:"reportedAt"`
	ReporterID  core.ID   `json:"reporterId"`
}

func upgradeSteps(f *upgradeFlow, versions []string) []upgradeStep {
	out := []upgradeStep{{ID: "ticket", Kind: "ticket", Label: "Ticket filed", Role: f.TicketRole}, {ID: "approved", Kind: "approved", Label: "Approved", Role: f.ApprovedRole}}
	for _, st := range f.Stages {
		for _, s := range st.Signoffs {
			out = append(out, upgradeStep{ID: "signoff:" + st.ID + ":" + s.ID, Kind: "signoff", Label: s.Name, Role: s.Role, StageID: st.ID})
		}
		out = append(out, upgradeStep{ID: "pause:" + st.ID, Kind: "pause", Label: st.PauseName + " on " + st.Name, Role: st.PauseRole, StageID: st.ID})
		for _, v := range versions {
			label := st.Name + " upgraded"
			if len(versions) > 1 {
				label = st.Name + " on " + v
			}
			out = append(out, upgradeStep{ID: "upgraded:" + st.ID + ":" + v, Kind: "upgraded", Label: label, Role: st.UpgradeRole, StageID: st.ID, Version: v})
		}
	}
	return out
}

// seeStep says whether what is read now shows the step as done, and what was read.
func seeStep(s *upgradeStep, flow *upgradeFlow, t *upgradeTicket, app string, running []runningVersion) (done bool, text string) {
	switch s.Kind {
	case "ticket":
		if t != nil {
			return true, t.Key
		}
	case "approved":
		if t != nil && t.Status != "" {
			return flow.approves(t.Status), "Jira says " + t.Status
		}
	case "upgraded":
		var stage *upgradeStage
		for i := range flow.Stages {
			if flow.Stages[i].ID == s.StageID {
				stage = &flow.Stages[i]
			}
		}
		if stage == nil || len(stage.Environments) == 0 {
			return false, ""
		}
		done = true
		any := false
		var said []string
		for _, env := range stage.Environments {
			i := slices.IndexFunc(running, func(r runningVersion) bool { return r.Environment == env && strings.EqualFold(r.App, app) })
			if i < 0 { // unknown is never upgraded
				done = false
				said = append(said, env+": no version reported")
				continue
			}
			any = true
			said = append(said, env+": "+strings.Join(running[i].Versions, " and "))
			for _, v := range running[i].Versions {
				done = done && (sameVersion(v, s.Version) || pastVersion(v, s.Version))
			}
		}
		if !any {
			return false, ""
		}
		return done, strings.Join(said, ", ")
	}
	return false, ""
}

// lineOf works out every step. u carries the row; flow, running and now are what is known at this moment.
func lineOf(u *upgradeView, fold *upgradeFold, flow *upgradeFlow, running []runningVersion, now time.Time) {
	u.Versions, u.StageTickets, u.Ended, u.How = fold.versions, fold.tickets, fold.ended, fold.how
	u.Steps, u.Liftable, u.CurrentID, u.Blocked, u.StartsAt, u.EndsAt = upgradeSteps(flow, fold.versions), []string{}, "", nil, nil, nil
	passed := false
	for i := len(u.Steps) - 1; i >= 0; i-- { // backwards, because a step reads whether a later one is done
		s := &u.Steps[i]
		s.Mark, s.Seen = fold.done[s.ID], fold.saw[s.ID]
		if s.Kind == "ticket" {
			s.Mark = nil
			if s.Seen = nil; u.Ticket != nil {
				s.Seen = &upgradeMark{At: fold.linked, Text: u.Ticket.Key}
			}
		}
		if l := fold.lifted[s.ID]; s.Kind == "pause" && l != nil && s.Mark != nil {
			if !passed { // lifted, and its upgrade was taken back: it needs a new pause
				s.Mark = nil
			} else {
				s.LiftedAt = &l.At
			}
		}
		sees, text := seeStep(s, flow, u.Ticket, u.App, running)
		done := s.Mark != nil || s.Seen != nil
		if done && !sees && text != "" && !(s.Kind == "approved" && u.Ticket.Category != "todo") { // a ticket moves on after its approval; back to the start is another matter
			s.Differs = text
		} else if !done {
			s.Detail = text
		}
		switch {
		case done:
			s.State = "done"
			// A pause can be agreed days ahead, while the approval is still under way.
			if !(s.Kind == "pause" && s.Mark.From != nil && s.Mark.From.After(now)) {
				passed = true
			}
		case passed:
			s.State = "unsure"
		default:
			s.State = "later"
		}
	}
	u.Since = u.CreatedAt
	for i := range u.Steps {
		s := &u.Steps[i]
		for _, m := range []*upgradeMark{s.Mark, s.Seen, fold.lifted[s.ID]} {
			if m != nil && m.At.After(u.Since) {
				u.Since = m.At
			}
		}
		if s.State == "later" && u.CurrentID == "" {
			u.CurrentID, s.State = s.ID, "now"
			if fold.blocked != nil && fold.blockedStep == s.ID {
				u.Blocked, s.State = fold.blocked, "blocked"
			}
			for j := i - 1; j >= 0 && s.Kind == "upgraded" && u.Steps[j].StageID == s.StageID; j-- {
				if p := &u.Steps[j]; p.Kind == "pause" && p.State == "done" && p.Mark != nil {
					u.StartsAt, u.EndsAt = p.Mark.From, p.Mark.To
				}
			}
		}
		if s.Kind == "pause" && s.State == "done" && s.LiftedAt == nil && (s.Mark.To == nil || s.Mark.To.After(now)) {
			upgraded := true
			for _, o := range u.Steps {
				upgraded = upgraded && (o.Kind != "upgraded" || o.StageID != s.StageID || o.State == "done")
			}
			if upgraded {
				u.Liftable = append(u.Liftable, s.ID)
			}
		}
	}
}

func (u *upgradeView) step(id string) *upgradeStep {
	for i := range u.Steps {
		if u.Steps[i].ID == id {
			return &u.Steps[i]
		}
	}
	return nil
}

// ───────── versions

func bareVersion(v string) string {
	v = strings.TrimSpace(v)
	if len(v) > 1 && (v[0] == 'v' || v[0] == 'V') && v[1] >= '0' && v[1] <= '9' {
		v = v[1:]
	}
	return v
}

var (
	buildRest  = regexp.MustCompile(`^[-+_]`)
	moreParts  = regexp.MustCompile(`^\.\d`)
	preRelease = regexp.MustCompile(`(?i)^[-+_.]*(rc|alpha|beta|pre|dev|snapshot)`)
	parts      = regexp.MustCompile(`^([^-+_]*)[-+_]?(.*)$`)
	firstDigit = regexp.MustCompile(`\d.*$`)
)

// sameVersion: a ticket says 18.5.0 and the image may be tagged v18.5.0-ee.0. A pre-release is another version.
func sameVersion(running, wanted string) bool {
	a, b := bareVersion(running), bareVersion(wanted)
	if b == "" || a == b {
		return b != ""
	}
	if n, ok := compareNumbers(a, b); ok && n == 0 { // 18.2 and 18.2.0
		return true
	}
	rest, ok := strings.CutPrefix(a, b)
	return ok && (buildRest.MatchString(rest) || (moreParts.MatchString(rest) && strings.Count(b, ".") >= 2)) && !preRelease.MatchString(rest)
}

// pastVersion: the numbers decide. With the same numbers only a later build of the same kind is past it.
func pastVersion(running, wanted string) bool {
	r, w := parts.FindStringSubmatch(bareVersion(running)), parts.FindStringSubmatch(bareVersion(wanted))
	n, ok := compareNumbers(r[1], w[1])
	if !ok || n != 0 {
		return ok && n > 0 && !preRelease.MatchString(r[2]) // a release candidate of a later version is not past this one for certain
	}
	kind := func(s string) string { return firstDigit.ReplaceAllString(s, "") }
	if r[2] == "" || w[2] == "" || kind(r[2]) != kind(w[2]) {
		return false
	}
	split := func(s string) []string { return strings.FieldsFunc(s, func(c rune) bool { return c < '0' || c > '9' }) }
	x, y := split(r[2]), split(w[2])
	for i := range min(len(x), len(y)) {
		p, _ := strconv.Atoi(x[i])
		q, _ := strconv.Atoi(y[i])
		if p != q {
			return p > q
		}
	}
	return len(x) > len(y)
}

func compareNumbers(a, b string) (int, bool) {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range max(len(x), len(y)) {
		var p, q int
		var err error
		if i < len(x) {
			if p, err = strconv.Atoi(x[i]); err != nil {
				return 0, false
			}
		}
		if i < len(y) {
			if q, err = strconv.Atoi(y[i]); err != nil {
				return 0, false
			}
		}
		if p != q {
			return cmp.Compare(p, q), true
		}
	}
	return 0, true
}
