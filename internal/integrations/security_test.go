package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"strings"
	"testing"

	"muster/internal/core"
)

func TestBotOwnerCannotUndoAnAdmin(t *testing.T) {
	e := setup(t)
	mgr := e.User("mgr", "integration_manager")
	var b botAccount
	e.Must(201, mgr, "POST", "/bots", map[string]any{"username": "deploybot"}, &b)
	path := "/bots/" + b.User.ID.String()
	e.Must(200, mgr, "PATCH", path, map[string]any{"ownerId": e.sam.ID}, nil)
	e.Must(200, e.sam, "PATCH", path, map[string]any{"displayName": strings.Repeat("a", 5000)}, &b)
	if len([]rune(b.User.DisplayName)) > 64 {
		t.Error("the name was not cut")
	}
	e.Exec(`UPDATE users SET deactivated_at=now() WHERE id=$1`, b.User.ID) // an admin under Users
	e.Must(403, e.sam, "PATCH", path, map[string]any{"deactivated": false}, nil)
	e.Must(200, mgr, "PATCH", path, map[string]any{"deactivated": false}, nil)
	e.Must(204, e.sam, "DELETE", path, nil, nil)
	if e.count(`SELECT count(*) FROM events WHERE type='session.revoked' AND target=$1`, b.User.ID) != 1 {
		t.Error("switching a bot off leaves its sockets open")
	}
}

func TestOneHookCallCannotFloodAChannel(t *testing.T) {
	e := setup(t)
	h := e.hook(e.admin, e.open, true)
	long, _ := json.Marshal(map[string]any{"text": strings.Repeat("word ", 700_000)})
	if st, out := e.send(h, "application/json", string(long)); st != 200 {
		t.Fatal(st, out)
	}
	if n := e.count(`SELECT count(*) FROM messages WHERE kind='bot'`); n > 11 {
		t.Errorf("one request posted %d messages", n)
	}
	big, _ := json.Marshal(map[string]any{"text": "x", "attachments": []any{map[string]any{"text": strings.Repeat("z", 3<<20)}}})
	if st, _ := e.send(h, "application/json", string(big)); st != 422 {
		t.Errorf("a 3 MB attachment: %d", st)
	}
	e.send(h, "application/json", `{"attachments":[{"text":"x","color":"red;background:url(//evil)"}]}`)
	if e.count(`SELECT count(*) FROM messages WHERE props::text LIKE '%evil%'`) != 0 {
		t.Error("a colour carried CSS")
	}
}

func TestCallErrorsDoNotDescribeTheNetwork(t *testing.T) {
	dial := &net.OpError{Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.IPv4(10, 9, 8, 7), Port: 80}, Err: errors.New("connection refused")}
	dns := &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: "db.corp", Server: "10.0.0.53:53"}}
	for _, err := range []error{dial, dns} {
		if s := plainly(&url.Error{Op: "Post", URL: "https://x.test/?token=abc", Err: err}).Error(); strings.Contains(s, "10.") || strings.Contains(s, "abc") {
			t.Error(s)
		}
	}
}

func TestGuestCannotProbeNamesWithCommands(t *testing.T) {
	e := setup(t)
	gus, stranger := e.User("gus"), e.User("stranger")
	e.Exec(`UPDATE users SET is_guest=true WHERE id=$1`, gus.ID)
	gus.IsGuest = true
	if err := e.App.Tx(context.Background(), func(tx *core.Tx) error {
		if err := tx.AddTeamMember(context.Background(), e.team, gus.ID, "member", "manual"); err != nil {
			return err
		}
		return tx.AddChannelMember(context.Background(), e.open, gus.ID, "member", "manual")
	}); err != nil {
		t.Fatal(err)
	}
	ask := func(name string) string {
		var out json.RawMessage
		e.Do(gus, "POST", "/channels/"+e.open.String()+"/commands", map[string]any{"text": "/msg @" + name}, &out)
		return strings.ReplaceAll(string(out), name, "NAME")
	}
	if a, b := ask(stranger.Username), ask("nobody"); a != b {
		t.Fatalf("%s / %s", a, b)
	}
	if !strings.Contains(ask("sam"), "channel:") {
		t.Fatal("a guest cannot message someone in the same channel")
	}
}
