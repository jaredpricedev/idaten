package admin

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"muster/internal/chat"
	"muster/internal/core"
)

// What retention and spillage removal take away is in the channel's list of changes, without a word of it.
func TestWhatIsErasedIsListedAsGone(t *testing.T) {
	e := setup(t)
	chat.Register(e.App)
	root, bob := e.User("root", "system_admin"), e.User("bob")
	ch := e.Channel(e.Team("eng", root, bob), "private", "ops", bob, root)
	old := e.msg(ch, bob, "zebra expires", 100, core.ID{})
	reply := e.msg(ch, bob, "zebra reply", 99, old)
	withFile := e.msg(ch, bob, "keeps its text", 1, core.ID{})
	e.file(ch, bob, withFile, "zebra.txt", "x")
	e.Exec(`UPDATE files SET created_at=now()-interval '100 days'`)
	spilled := e.msg(ch, bob, "zebra spilled", 0, core.ID{})
	forward := e.msg(ch, bob, "look", 0, core.ID{})
	e.Exec(`UPDATE messages SET props=jsonb_build_object('forwarded',jsonb_build_object('messageId',$2::text),'attachments',jsonb_build_array(jsonb_build_object('text','zebra spilled'))) WHERE id=$1`, forward, spilled.String())
	e.Exec(`UPDATE messages SET edited_at=now(),body=body||' (edited)' WHERE id=$1`, old)

	type list struct {
		Changes []struct {
			What    []string
			ID      core.ID
			Message *core.Message
		}
		Next int64
	}
	var at list
	e.Must(200, bob, "GET", "/channels/"+ch.String()+"/changes", nil, &at)
	since := func() map[core.ID]string {
		t.Helper()
		var raw json.RawMessage
		e.Must(200, bob, "GET", fmt.Sprintf("/channels/%s/changes?after=%d", ch, at.Next), nil, &raw)
		if strings.Contains(string(raw), "zebra") {
			t.Fatalf("the list still holds the text: %s", raw)
		}
		at = list{}
		if err := json.Unmarshal(raw, &at); err != nil {
			t.Fatal(err)
		}
		out := map[core.ID]string{}
		for _, c := range at.Changes {
			out[c.ID] = strings.Join(c.What, " ")
			if gone := slices.Contains(c.What, "left"); gone != (c.Message == nil) {
				t.Fatalf("%+v", c)
			}
		}
		return out
	}
	e.Must(200, root, "PUT", "/admin/settings", map[string]any{"retention": map[string]any{"messageDays": 30, "fileDays": 30}}, nil)
	if err := e.s.retention(bg); err != nil {
		t.Fatal(err)
	}
	if got := since(); len(got) != 3 || got[old] != "left" || got[reply] != "left" || got[withFile] != "edited" {
		t.Fatalf("after retention: %v", got)
	}
	if err := e.s.retention(bg); err != nil {
		t.Fatal(err)
	}
	if got := since(); len(got) != 0 {
		t.Fatalf("a second run changed nothing, but %v", got)
	}
	e.Must(204, root, "POST", "/admin/spillage/"+spilled.String()+"/remove", map[string]any{"reason": "INC-1"}, nil)
	if got := since(); len(got) != 2 || got[spilled] != "deleted" || got[forward] != "edited" {
		t.Fatalf("after spillage removal: %v", got)
	}
}
