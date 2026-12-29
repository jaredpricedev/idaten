// Read receipts: who has read up to where, in the channels that turned them on.
//
// Nothing is stored per message. The read positions that already exist answer the question, a channel shows them only
// for messages sent after it turned receipts on, and no times are kept or shown.
package chat

import (
	"context"
	"sync"
	"time"

	"muster/internal/core"
	"muster/internal/ws"
)

const maxReceiptMembers = 200

func registerReceipts(app *core.App) {
	app.Handle("GET /api/v1/channels/{id}/receipts", receipts)
}

func receiptsAllowed(ctx context.Context, app *core.App, ch *core.Channel) error {
	site, err := siteSetting(ctx, app)
	if err != nil {
		return err
	}
	if !site.AllowReceipts {
		return core.Forbidden("Read receipts are turned off on this server.")
	}
	var n int
	if err := app.DB.QueryRow(ctx, `SELECT count(*) FROM channel_members WHERE channel_id=$1`, ch.ID).Scan(&n); err != nil {
		return err
	}
	if n > maxReceiptMembers {
		return core.BadRequest("Read receipts work in channels of up to %d people. This one has %d. Ask for an acknowledgement on the messages that matter instead.", maxReceiptMembers, n)
	}
	return nil
}

type readTo struct {
	UserID core.ID `json:"userId"`
	Seq    int64   `json:"seq"`
}

// receipts answers how far each member has read, in the channel or in one thread. A position from before receipts were
// turned on is given as that moment, so what people did earlier stays private.
func receipts(c *core.Ctx) error {
	ctx, app := c.Context(), c.App
	x, err := readChannel(c)
	if err != nil {
		return err
	}
	out := struct {
		Since *int64   `json:"since"`
		Items []readTo `json:"items"`
	}{x.Channel.ReceiptsSince, []readTo{}}
	site, err := siteSetting(ctx, app)
	if err != nil {
		return err
	}
	if out.Since == nil || !x.Member || !site.AllowReceipts {
		out.Since = nil
		return c.OK(out)
	}
	sql, args := `SELECT m.user_id, GREATEST(m.last_read_seq,$2) FROM channel_members m JOIN users u ON u.id=m.user_id
		WHERE m.channel_id=$1 AND u.deactivated_at IS NULL AND u.kind='person' ORDER BY 1 LIMIT 1000`, []any{x.Channel.ID, *out.Since}
	if root := c.QueryID("root"); !root.IsZero() {
		sql, args = `SELECT m.user_id, GREATEST(COALESCE(f.last_read_seq,0),$2) FROM channel_members m JOIN users u ON u.id=m.user_id
			JOIN messages r ON r.id=$3 AND r.channel_id=m.channel_id LEFT JOIN threads_followed f ON f.root_id=r.id AND f.user_id=m.user_id
			WHERE m.channel_id=$1 AND u.deactivated_at IS NULL AND u.kind='person' ORDER BY 1 LIMIT 1000`, append(args, root)
	}
	if out.Items, err = collect(ctx, app, func(r *readTo) []any { return []any{&r.UserID, &r.Seq} }, sql, args...); err != nil {
		return err
	}
	return c.OK(out)
}

// Everyone in a channel reads a new message within a second or two of each other. Telling everyone about each reader at
// once would be members squared, so each pod gathers what it hears for a moment and sends it as one frame. The frame is
// not stored: a client that missed it asks again when it opens the channel.
type readKey struct{ channel, root core.ID }

var pendingReads = struct {
	sync.Mutex
	apps map[*core.App]map[readKey]map[core.ID]int64
}{apps: map[*core.App]map[readKey]map[core.ID]int64{}}

const receiptGather = 700 * time.Millisecond

func noteRead(app *core.App, channel, root, user core.ID, seq int64) {
	p := &pendingReads
	p.Lock()
	defer p.Unlock()
	keys := p.apps[app]
	if keys == nil {
		keys = map[readKey]map[core.ID]int64{}
		p.apps[app] = keys
		time.AfterFunc(receiptGather, func() { sendReads(app) })
	}
	k := readKey{channel, root}
	if keys[k] == nil {
		keys[k] = map[core.ID]int64{}
	}
	keys[k][user] = seq
}

func sendReads(app *core.App) {
	pendingReads.Lock()
	keys := pendingReads.apps[app]
	delete(pendingReads.apps, app)
	pendingReads.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if site, err := siteSetting(ctx, app); err != nil || !site.AllowReceipts {
		return
	}
	for k, users := range keys {
		reads := make([]readTo, 0, len(users))
		for id, seq := range users {
			reads = append(reads, readTo{id, seq})
		}
		if err := ws.Ephemeral(ctx, app, core.ToChannel(k.channel), "receipts", map[string]any{"channelId": k.channel, "rootId": k.root, "reads": reads}); err != nil {
			app.Log.Debug("read receipts not sent", "err", err)
		}
	}
}
