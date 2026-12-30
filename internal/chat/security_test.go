package chat

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"idaten/internal/core"
)

func TestCallersCannotForgeProperties(t *testing.T) {
	w := newMsgWorld(t)
	got := w.send(w.alice, w.town, "hello", m{"burnSeconds": 30, "props": m{"cleared": true, "system": m{"type": "x"}, "suggestPlaybookId": "p", "attachments": []m{{"text": "a"}}, "x-ticket": "7"}})
	var stored string
	if err := w.App.DB.QueryRow(context.Background(), `SELECT props::text FROM messages WHERE id=$1`, got.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != `{"x-ticket": "7"}` {
		t.Errorf("stored %s", stored)
	}
	w.Exec(`UPDATE users SET kind='bot' WHERE id=$1`, w.bob.ID)
	bot := w.send(w.bob, w.town, "", m{"props": m{"attachments": []m{{"text": "a", "title_link": "javascript:alert(1)", "color": "red;x:url(y)", "image_url": "https://ok.test/a.png"}}}})
	if p := string(bot.Props); strings.Contains(p, "javascript") || strings.Contains(p, "url(y)") || !strings.Contains(p, "ok.test") {
		t.Errorf("bot attachment kept as %s", p)
	}
	if st, _ := w.raw(w.alice, "POST", "/channels/"+w.town.String()+"/messages", m{"body": "x", "props": m{"x-a": strings.Repeat("a", maxProps)}}); st != 422 {
		t.Errorf("huge properties: %d", st)
	}
}

// Every request used to hold one connection while waiting for a second, so this many at once stopped the pod for good.
func TestSendingScheduledMessagesCannotDrainThePool(t *testing.T) {
	w := newMsgWorld(t)
	var ids []core.ID
	for range 30 {
		var s scheduled
		w.Must(200, w.alice, "POST", "/scheduled", m{"channelId": w.town, "body": "x", "sendAt": time.Now().Add(time.Hour)}, &s)
		ids = append(ids, s.ID, s.ID) // each twice: it must still be sent once
	}
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Go(func() { w.Do(w.alice, "POST", "/scheduled/"+id.String()+"/send", nil, nil) })
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the connection pool is stuck")
	}
	if n := w.count(`SELECT count(*) FROM messages WHERE body='x'`); n != 30 {
		t.Fatalf("%d messages for 30 scheduled ones", n)
	}
}

func TestHighlightTimeIsLinear(t *testing.T) {
	body, terms := strings.Repeat("a ", 400_000), strings.Fields(strings.Repeat("a ", 16))
	start := time.Now()
	out := highlight(body, terms)
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("one snippet took %s", d)
	}
	if !strings.HasPrefix(out, "<mark>a</mark>") {
		t.Fatal(out[:40])
	}
	if got := highlight("é x é target é", []string{"target"}); got != "é x é <mark>target</mark> é" {
		t.Fatal(got)
	}
}

// A hold on a person covers what others wrote to them in a direct message, burn-on-read included.
func TestHeldBurnMessageKeepsItsText(t *testing.T) {
	w := newMsgWorld(t)
	dm := core.NewID()
	w.Exec(`INSERT INTO channels(id,kind,slug) VALUES($1,'dm','x')`, dm)
	w.Exec(`INSERT INTO channel_members(channel_id,user_id) VALUES($1,$2),($1,$3)`, dm, w.alice.ID, w.bob.ID)
	w.Exec(`INSERT INTO legal_holds(id,name,user_ids) VALUES($1,'case',$2)`, core.NewID(), []core.ID{w.bob.ID})
	msg := w.send(w.alice, dm, "evidence", m{"burnSeconds": 30})
	w.Exec(`UPDATE messages SET expires_at=now() WHERE id=$1`, msg.ID)
	if err := w.s.burnExpired(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := w.count(`SELECT count(*) FROM message_revisions WHERE message_id=$1 AND body='evidence'`, msg.ID); n != 1 {
		t.Fatal("the held text was destroyed")
	}
	var raw json.RawMessage
	w.Must(200, w.bob, "GET", "/messages/"+msg.ID.String(), nil, &raw)
	if strings.Contains(string(raw), "evidence") {
		t.Fatal("the held text is still readable")
	}
}
