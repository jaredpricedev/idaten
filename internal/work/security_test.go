package work

import (
	"testing"

	"idaten/internal/core"
)

// Runs invite people. That must not be a way around "only admins add people to a private channel, or guests to any".
func TestRunsDoNotLetMembersAddPeople(t *testing.T) {
	p := pbSetup(t)
	secret := p.Channel(p.team, "private", "secret", p.alice, p.bob)
	open := p.Channel(p.team, "public", "open", p.alice, p.bob)
	in := func(ch core.ID, u *core.User) bool {
		return p.n(`SELECT count(*) FROM channel_members WHERE channel_id=$1 AND user_id=$2`, ch, u.ID) == 1
	}
	list := func(want int, by *core.User, ch core.ID, owner *core.User) (r runDetail) {
		t.Helper()
		body := map[string]any{"name": "list", "tasks": []map[string]any{{"title": "t"}}}
		if owner != nil {
			body["ownerId"] = owner.ID
		}
		var out any = &r
		if want != 200 {
			out = nil
		}
		p.Must(want, by, "POST", "/channels/"+ch.String()+"/checklist", body, out)
		return
	}
	list(422, p.bob, secret, p.carol)
	r := list(200, p.bob, secret, nil)
	p.Must(422, p.bob, "PATCH", "/runs/"+r.ID.String(), map[string]any{"ownerId": p.carol.ID}, nil)
	p.Must(422, p.bob, "PATCH", "/run-tasks/"+r.Tasks[0].ID.String(), map[string]any{"assigneeId": p.carol.ID}, nil)
	p.Must(422, p.bob, "POST", "/runs/"+r.ID.String()+"/tasks", map[string]any{"title": "x", "assigneeId": p.carol.ID}, nil)
	var pb playbook
	p.Must(200, p.bob, "POST", "/teams/"+p.team.String()+"/playbooks", map[string]any{"name": "pb",
		"definition": map[string]any{"channel": map[string]any{"mode": "existing", "channelId": secret, "inviteUserIds": []core.ID{p.carol.ID}}}}, &pb)
	p.Must(200, p.bob, "POST", "/playbooks/"+pb.ID.String()+"/runs", map[string]any{"name": "go"}, nil)
	if in(secret, p.carol) {
		t.Fatal("a member added someone to a private channel")
	}
	list(422, p.bob, open, p.gus)
	list(200, p.bob, open, p.carol)
	if in(open, p.gus) || !in(open, p.carol) {
		t.Fatal("in a public channel a member may add people, but no guests")
	}
	list(200, p.alice, secret, p.carol)
	if !in(secret, p.carol) || p.n(`SELECT count(*) FROM audit_log WHERE action='channel.member_add' AND target_id=$1`, secret.String()) != 1 {
		t.Fatal("the admin could not, or it was not audited")
	}
}

func TestJiraGuestsAndDepartedPeopleVouchForNothing(t *testing.T) {
	e := jiraSetup(t, "service-pat", false)
	e.linkUser(e.alice, "alice-pat")
	s := jiraFor(e.App)
	if !s.canSee(t.Context(), e.carol.ID, "PLAT-1") || !s.canSee(t.Context(), e.alice.ID, "SEC-1") {
		t.Fatal("setup: both should see their issues")
	}
	e.Exec(`UPDATE users SET is_guest=true WHERE id=$1`, e.carol.ID)
	e.Exec(`UPDATE users SET deactivated_at=now() WHERE id=$1`, e.alice.ID)
	if s.canSee(t.Context(), e.carol.ID, "PLAT-1") {
		t.Error("a guest's mention is backed by the service token")
	}
	if s.canSee(t.Context(), e.alice.ID, "SEC-1") {
		t.Error("a deactivated person's Jira token is still used")
	}
}
