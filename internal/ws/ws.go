// Package ws delivers events to browsers. Every pod reads the same ordered event log, so any pod can serve any client
// and a client that drops resumes from its last event id on whichever pod it reaches next.
package ws

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"
	"idaten/internal/core"
	"idaten/internal/db"
)

type Hub struct {
	app      *core.App
	mu       sync.RWMutex
	users    map[core.ID]*member
	channels audiences // who is connected here, by channel and by team, so an event visits only the people it is for
	teams    audiences
	last     atomic.Int64 // newest event id this pod has started to deliver
	started  bool         // last has been initialised; only the listener touches it
	ready    atomic.Bool
	handlers map[string]core.SocketHandler
	wake     chan struct{}
}
type member struct {
	user            *core.User
	channels, teams map[core.ID]bool
	conns           map[*conn]bool
	load            sync.Mutex // one membership read at a time, so an older answer never replaces a newer one
}
type audiences map[core.ID]map[*member]struct{}

// change moves m from the audiences in was to those in now.
func (a audiences) change(m *member, was, now map[core.ID]bool) {
	for id := range was {
		if !now[id] {
			if delete(a[id], m); len(a[id]) == 0 {
				delete(a, id)
			}
		}
	}
	for id := range now {
		if !was[id] {
			if a[id] == nil {
				a[id] = map[*member]struct{}{}
			}
			a[id][m] = struct{}{}
		}
	}
}

type conn struct {
	id      string
	user    *core.User
	session core.ID // the browser session this socket was opened with, or
	token   core.ID // the access token
	ws      *websocket.Conn
	out     chan []byte
	cancel  context.CancelFunc
	slow    func() // counts a socket cut off because its queue filled
	active  atomic.Bool
	mu      sync.Mutex
	viewing core.ID
	hold    []frame // events that arrive while the resume backlog is being sent
	live    bool
	dead    bool  // revoked: nothing more may be queued
	floor   int64 // events up to here were already sent by resume
}
type frame struct {
	id int64
	b  []byte
}

// Frame is what goes over the socket: {"id":123,"t":"message.new","d":{…}}. Ephemeral frames have no id.
type Frame struct {
	ID int64  `json:"id,omitempty"`
	T  string `json:"t"`
	D  any    `json:"d,omitempty"`
}

func Register(app *core.App) *Hub {
	h := &Hub{app: app, users: map[core.ID]*member{}, channels: audiences{}, teams: audiences{}, handlers: map[string]core.SocketHandler{}, wake: make(chan struct{}, 1)}
	app.OnSocket = func(t string, fn core.SocketHandler) { h.handlers[t] = fn }
	app.ListenerReady = h.Ready
	app.Handle("GET /api/v1/ws", h.serve, core.Rate(60))
	app.Metrics.Collect(func(set func(string, float64, ...string)) {
		h.mu.RLock()
		n := 0
		for _, m := range h.users {
			n += len(m.conns)
		}
		u := len(h.users)
		h.mu.RUnlock()
		set("idaten_websocket_connections", float64(n))
		set("idaten_websocket_users", float64(u))
		set("idaten_event_last_id", float64(h.last.Load()))
	})
	app.Job("prune-events", time.Minute*10, func(ctx context.Context) error {
		if _, err := app.DB.Exec(ctx, `DELETE FROM events WHERE created_at < now() - interval '24 hours'`); err != nil {
			return err
		}
		_, err := app.DB.Exec(ctx, `DELETE FROM connections WHERE updated_at < now() - interval '5 minutes'`)
		return err
	})
	return h
}

// Ready reports whether the listener is attached; readiness fails without it.
func (h *Hub) Ready() bool { return h.ready.Load() }

// ToConn addresses one socket, on whichever pod holds it. Only Ephemeral accepts it.
func ToConn(id core.ID) core.Audience { return core.Audience{Kind: "conn", Target: id} }

const (
	maxSockets      = 50 // per person and pod
	frameBurst      = 400.0
	framesPerSecond = 100.0
)

const notifyMax, partSize, ephMax = 7800, 5400, 256 << 10

// Ephemeral sends a frame that is not stored: typing, presence, cursors, call signalling.
// Frames too large for one NOTIFY are split and put back together by each listener.
func Ephemeral(ctx context.Context, app *core.App, to core.Audience, typ string, data any) error {
	d, err := json.Marshal(data)
	if err != nil {
		return err
	}
	b, err := json.Marshal(eph{to.Kind, to.Target, to.Except, typ, d})
	if err != nil {
		return err
	}
	if len(b) <= notifyMax {
		_, err = app.DB.Exec(ctx, `SELECT pg_notify('idaten_eph', $1)`, string(b))
		return err
	}
	if len(b) > ephMax {
		return fmt.Errorf("ephemeral payload too large (%d bytes)", len(b))
	}
	// Notifications of one transaction arrive together and in order, so the listener needs one buffer.
	id, n := core.NewID(), (len(b)+partSize-1)/partSize
	return pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		for i := range n {
			p, err := json.Marshal(part{id, i, n, b[i*partSize : min(len(b), (i+1)*partSize)]})
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `SELECT pg_notify('idaten_eph', $1)`, string(p)); err != nil {
				return err
			}
		}
		return nil
	})
}

type part struct {
	P core.ID `json:"p"`
	I int     `json:"i"`
	N int     `json:"n"`
	B []byte  `json:"b"`
}

type eph struct {
	K string          `json:"k"`
	G core.ID         `json:"g"`
	X core.ID         `json:"x"`
	T string          `json:"t"`
	D json.RawMessage `json:"d"`
}

// Run listens for events until ctx ends, reconnecting on failure.
func (h *Hub) Run(ctx context.Context) {
	go h.pump(ctx)
	go h.presence(ctx)
	for ctx.Err() == nil {
		if err := h.listen(ctx); err != nil && ctx.Err() == nil {
			h.ready.Store(false)
			h.app.Metrics.Inc("idaten_listener_reconnects_total")
			h.app.Log.Warn("event listener lost its connection; retrying", "err", err)
			select {
			case <-ctx.Done():
			case <-time.After(time.Second + rand.N(time.Second)):
			}
		}
	}
}
func (h *Hub) listen(ctx context.Context) error {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	c, err := db.Connect(cctx, h.app.Cfg.ListenDSN)
	cancel()
	if err != nil {
		return err
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		c.Close(cctx)
	}()
	if _, err = c.Exec(ctx, `LISTEN idaten_ev; LISTEN idaten_eph`); err != nil {
		return err
	}
	if !h.started {
		var n int64
		if err := c.QueryRow(ctx, `SELECT COALESCE(max(id),0) FROM events`).Scan(&n); err != nil {
			return err
		}
		h.last.Store(n)
		h.started = true
	}
	h.ready.Store(true)
	h.poke()
	var partID core.ID
	var parts []byte
	next := 0
	for {
		wctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		n, err := c.WaitForNotification(wctx)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if wctx.Err() != nil && !c.IsClosed() {
				ectx, cancel := context.WithTimeout(ctx, 5*time.Second) // a dead machine does not answer at all
				_, err := c.Exec(ectx, `SELECT 1`)
				cancel()
				if err != nil {
					return err
				}
				h.poke()
				continue
			} // idle: check the link and sweep
			return err
		}
		if n.Channel == "idaten_ev" {
			h.poke()
			continue
		}
		payload := []byte(n.Payload)
		var p part
		if json.Unmarshal(payload, &p) == nil && p.N > 0 {
			if p.I == 0 {
				partID, parts, next = p.P, parts[:0], 0
			}
			if p.P != partID || p.I != next {
				continue
			}
			parts, next = append(parts, p.B...), next+1
			if next < p.N {
				continue
			}
			payload = parts
		}
		var e eph
		if json.Unmarshal(payload, &e) == nil {
			b, _ := json.Marshal(Frame{T: e.T, D: e.D})
			to := core.Audience{Kind: e.K, Target: e.G, Except: e.X}
			h.fanout(to, frame{0, b}, h.hiddenFrom(ctx, to, e.T, e.D))
		}
	}
}
func (h *Hub) poke() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

// pump reads new events in order and fans them out. One goroutine per pod keeps order.
func (h *Hub) pump(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-h.wake:
		}
		for ctx.Err() == nil {
			n, err := h.batch(ctx)
			if err != nil {
				if ctx.Err() == nil {
					h.app.Log.Error("event read failed", "err", err)
					time.Sleep(500 * time.Millisecond)
					h.poke()
				}
				break
			}
			if n < 500 {
				break
			}
		}
	}
}
func (h *Hub) batch(ctx context.Context) (int, error) {
	rows, err := h.app.DB.Query(ctx, `SELECT id,type,audience,target,except_user,data,created_at FROM events WHERE id>$1 ORDER BY id LIMIT 500`, h.last.Load())
	if err != nil {
		return 0, err
	}
	type ev struct {
		id int64
		t  string
		to core.Audience
		d  json.RawMessage
		at time.Time
	}
	evs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (e ev, err error) {
		err = r.Scan(&e.id, &e.t, &e.to.Kind, &e.to.Target, &e.to.Except, &e.d, &e.at)
		return
	})
	if err != nil {
		return 0, err
	}
	for _, e := range evs {
		switch e.t {
		case "membership.changed":
			if err := h.reload(ctx, e.to.Target); err != nil {
				return 0, err
			}
		case "settings.changed":
			h.app.DropSettings()
		case "session.revoked": // data: {"sessionId": id|null}: a session or access token; null closes every socket of the user
			var d struct {
				SessionID core.ID `json:"sessionId"`
			}
			json.Unmarshal(e.d, &d)
			h.revoke(e.to.Target, d.SessionID)
		}
		b, _ := json.Marshal(Frame{ID: e.id, T: e.t, D: e.d})
		// Store before fanning out: a socket that registers in between then replays this event instead of missing it.
		h.last.Store(e.id)
		h.fanout(e.to, frame{e.id, b}, h.hiddenFrom(ctx, e.to, e.t, e.d))
		h.app.Metrics.Observe("idaten_event_delivery_seconds", max(0, time.Since(e.at).Seconds()))
	}
	return len(evs), nil
}

// hiddenFrom names the connected guests who must not get an event. Guests see only people they share a channel with
// and only channels they are in, so news about others stops here, as does news of what runs where, which names apps. It costs nothing while no guest is connected.
func (h *Hub) hiddenFrom(ctx context.Context, to core.Audience, typ string, data []byte) map[core.ID]bool {
	if typ != "user.updated" && typ != "presence" && typ != "running.changed" && !(typ == "channel.created" && to.Kind == "team") {
		return nil
	}
	var d struct {
		UserID core.ID `json:"userId"`
		User   struct {
			ID      core.ID `json:"id"`
			IsGuest bool    `json:"isGuest"`
		} `json:"user"`
	}
	json.Unmarshal(data, &d)
	about := d.UserID
	h.mu.Lock()
	if typ == "user.updated" {
		about = d.User.ID
		if m := h.users[about]; m != nil && m.user.IsGuest != d.User.IsGuest { // applies to sockets already open
			u := *m.user
			u.IsGuest = d.User.IsGuest
			m.user = &u
		}
	}
	hidden := map[core.ID]bool{}
	ids := []core.ID{}
	for id, m := range h.users {
		if m.user.IsGuest && id != about {
			hidden[id] = true
			ids = append(ids, id)
		}
	}
	h.mu.Unlock()
	if len(ids) == 0 || about.IsZero() {
		return hidden
	}
	rows, err := h.app.DB.Query(ctx, `SELECT DISTINCT a.user_id FROM channel_members a JOIN channel_members b ON b.channel_id=a.channel_id WHERE a.user_id=ANY($1) AND b.user_id=$2`, ids, about)
	if err != nil {
		return hidden
	}
	var id core.ID
	pgx.ForEachRow(rows, []any{&id}, func() error { delete(hidden, id); return nil })
	return hidden
}

func (h *Hub) fanout(to core.Audience, f frame, hidden map[core.ID]bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	each := func(m *member) {
		if m.user.ID == to.Except || hidden[m.user.ID] {
			return
		}
		for c := range m.conns {
			c.send(f)
		}
	}
	switch to.Kind {
	case "user":
		if m := h.users[to.Target]; m != nil {
			each(m)
		}
	case "all":
		for _, m := range h.users {
			each(m)
		}
	case "channel":
		for m := range h.channels[to.Target] {
			each(m)
		}
	case "team":
		for m := range h.teams[to.Target] {
			each(m)
		}
	case "conn":
		id := to.Target.String()
		for _, m := range h.users {
			for c := range m.conns {
				if c.id == id {
					c.send(f)
				}
			}
		}
	}
}

// send never blocks: a client that cannot keep up is cut off and resumes from its last id.
func (c *conn) send(f frame) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dead || (f.id > 0 && f.id <= c.floor) {
		return
	}
	if !c.live {
		if f.id > 0 {
			if len(c.hold) >= 4096 {
				c.cancel()
				return
			}
			c.hold = append(c.hold, f)
		}
		return
	}
	select {
	case c.out <- f.b:
	default:
		c.dead = true // count it once; the socket is going away
		c.slow()
		c.cancel()
	}
}

func (h *Hub) memberships(ctx context.Context, u core.ID) (ch, tm map[core.ID]bool, err error) {
	ch, tm = map[core.ID]bool{}, map[core.ID]bool{}
	rows, err := h.app.DB.Query(ctx, `SELECT 'c',channel_id FROM channel_members WHERE user_id=$1 UNION ALL SELECT 't',team_id FROM team_members WHERE user_id=$1`, u)
	if err != nil {
		return
	}
	var k string
	var id core.ID
	_, err = pgx.ForEachRow(rows, []any{&k, &id}, func() error {
		if k == "c" {
			ch[id] = true
		} else {
			tm[id] = true
		}
		return nil
	})
	return
}
func (h *Hub) reload(ctx context.Context, u core.ID) error {
	h.mu.RLock()
	m := h.users[u]
	h.mu.RUnlock()
	if m == nil {
		return nil
	}
	m.load.Lock()
	defer m.load.Unlock()
	ch, tm, err := h.memberships(ctx, u)
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.users[u] == m { // otherwise the last socket has gone, and nobody would take the entries out again
		h.channels.change(m, m.channels, ch)
		h.teams.change(m, m.teams, tm)
		m.channels, m.teams = ch, tm
	}
	return nil
}
func (h *Hub) revoke(u, sid core.ID) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if m := h.users[u]; m != nil {
		for c := range m.conns {
			if sid.IsZero() || c.session == sid || c.token == sid {
				c.revoke()
			}
		}
	}
}

func (c *conn) revoke() {
	c.mu.Lock()
	c.dead = true
	c.mu.Unlock()
	go c.ws.Close(4401, "signed out")
}

// recheck closes sockets whose session or token no longer works. Most endings publish session.revoked; this catches
// the quiet ones, such as a token reaching its expiry date.
func (h *Hub) recheck(ctx context.Context) {
	if h.app.LiveCredentials == nil {
		return
	}
	var all []*conn
	var sessions, tokens []core.ID
	h.mu.RLock()
	for _, m := range h.users {
		for c := range m.conns {
			switch {
			case !c.token.IsZero():
				all, tokens = append(all, c), append(tokens, c.token)
			case !c.session.IsZero():
				all, sessions = append(all, c), append(sessions, c.session)
			}
		}
	}
	h.mu.RUnlock()
	if len(all) == 0 {
		return
	}
	live, err := h.app.LiveCredentials(ctx, sessions, tokens)
	if err != nil { // a struggling database signs nobody out
		h.app.Log.Warn("could not recheck sockets", "err", err)
		return
	}
	for _, c := range all {
		if !live[c.session] && !live[c.token] {
			c.revoke()
		}
	}
}

func (h *Hub) serve(c *core.Ctx) error {
	if h.app.Draining.Load() {
		return core.Unavailable("This server is restarting. Reconnect in a moment.")
	}
	h.mu.RLock()
	open := 0
	if m := h.users[c.User.ID]; m != nil {
		open = len(m.conns)
	}
	h.mu.RUnlock()
	if open >= maxSockets {
		return &core.Error{Status: 429, Code: "rate_limited", Msg: "You have too many connections open. Close some tabs and try again."}
	}
	// No context takeover: keeping a compressor per socket costs about 800 KB each, over 1 GB at 1,500 sockets.
	// Small frames go as they are. One message to a busy channel is about 1 KB for each reader, and compressing it once
	// per reader was half of all the work this server did under load.
	ws, err := websocket.Accept(c.W, c.R, &websocket.AcceptOptions{OriginPatterns: []string{h.app.Cfg.PublicURL.Host}, CompressionMode: websocket.CompressionNoContextTakeover, CompressionThreshold: 4096})
	if err != nil {
		return nil
	}
	ws.SetReadLimit(256 << 10)
	ctx, cancel := context.WithCancel(context.WithoutCancel(c.Context()))
	defer cancel()
	cn := &conn{id: core.NewID().String(), user: c.User, ws: ws, out: make(chan []byte, 512), cancel: cancel,
		slow: func() { h.app.Metrics.Inc("idaten_websocket_dropped_total", "reason", "slow") }}
	if c.Session != nil {
		cn.session = c.Session.ID
	}
	cn.token = c.User.TokenID
	cn.active.Store(true)

	// Register before reading memberships and backlog. Events that land meanwhile are held and de-duplicated by id.
	h.mu.Lock()
	m := h.users[c.User.ID]
	if m == nil {
		m = &member{user: c.User, channels: map[core.ID]bool{}, teams: map[core.ID]bool{}, conns: map[*conn]bool{}}
		h.users[c.User.ID] = m
	}
	m.conns[cn] = true
	m.user = c.User
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(m.conns, cn)
		if len(m.conns) == 0 && h.users[c.User.ID] == m {
			delete(h.users, c.User.ID)
			h.channels.change(m, m.channels, nil)
			h.teams.change(m, m.teams, nil)
			m.channels, m.teams = nil, nil
		}
		h.mu.Unlock()
		// A draining pod's clients are only moving. Keep their presence rows until Drain deletes them, so a
		// rolling restart does not tell everyone that everyone went offline and came back.
		if !h.app.Draining.Load() {
			h.touch(context.WithoutCancel(ctx), c.User.ID)
		}
		ws.CloseNow()
	}()
	// A revocation committed before this socket registered has no event left to close it, so look once.
	var ok bool
	err = h.app.DB.QueryRow(ctx, `SELECT deactivated_at IS NULL AND ($2::uuid IS NULL OR EXISTS(SELECT 1 FROM sessions WHERE id=$2))
		AND ($3::uuid IS NULL OR EXISTS(SELECT 1 FROM access_tokens WHERE id=$3)) FROM users WHERE id=$1`, c.User.ID, cn.session, cn.token).Scan(&ok)
	if err == nil && !ok {
		ws.Close(4401, "signed out")
		return nil
	}
	if err == nil {
		err = h.reload(ctx, c.User.ID)
	}
	if err != nil { // the database is struggling, which says nothing about the sign-in: the client should retry
		h.app.Log.Warn("socket setup failed", "err", err)
		ws.Close(1013, "try again")
		return nil
	}
	h.touch(ctx, c.User.ID)
	since, _ := strconv.ParseInt(c.Query("since"), 10, 64)
	if err := h.resume(ctx, cn, since); err != nil {
		h.app.Log.Warn("resume failed", "err", err)
		ws.Close(1011, "resume failed")
		return nil
	}

	budget, refilled := frameBurst, time.Now()
	go h.write(ctx, cn)
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			return nil
		}
		var f struct {
			T string          `json:"t"`
			D json.RawMessage `json:"d"`
		}
		// Every frame is a query or a notification to all pods. The budget is far above what the interface sends.
		now := time.Now()
		budget = min(frameBurst, budget+now.Sub(refilled).Seconds()*framesPerSecond) - 1 - float64(len(data)>>12)
		if refilled = now; budget < 0 {
			ws.Close(websocket.StatusPolicyViolation, "too many frames")
			return nil
		}
		if json.Unmarshal(data, &f) != nil {
			continue
		}
		switch f.T {
		case "ping":
			cn.send(frame{0, []byte(`{"t":"pong"}`)})
		case "active":
			var a bool
			if json.Unmarshal(f.D, &a) == nil && cn.active.Swap(a) != a {
				h.touch(ctx, c.User.ID)
			}
		case "view":
			var v struct {
				ChannelID core.ID `json:"channelId"`
			}
			json.Unmarshal(f.D, &v)
			cn.mu.Lock()
			cn.viewing = v.ChannelID
			cn.mu.Unlock()
		default:
			if fn := h.handlers[f.T]; fn != nil {
				fn(ctx, c.User, cn.id, f.D)
			}
		}
	}
}

// resume writes hello, the missed events and anything that arrived meanwhile straight to the socket, then
// switches the connection to live delivery. Writing directly means a long backlog cannot overflow the queue.
func (h *Hub) resume(ctx context.Context, c *conn, since int64) error {
	upto := h.last.Load()
	sent, resumed := upto, false
	if since > 0 {
		var oldest, newest *int64
		if err := h.app.DB.QueryRow(ctx, `SELECT min(id),max(id) FROM events`).Scan(&oldest, &newest); err != nil {
			return err
		}
		switch {
		case since == upto:
			resumed = true
		case since < upto:
			resumed = oldest != nil && since >= *oldest-1
		case newest != nil && since <= *newest: // the client came from a pod that is a little ahead of this one
			resumed, sent = true, since
		}
	}
	write := func(b []byte) error {
		wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return c.ws.Write(wctx, websocket.MessageText, b)
	}
	hello, _ := json.Marshal(Frame{T: "hello", D: map[string]any{"lastId": sent, "resumed": resumed, "connId": c.id, "pod": h.app.Cfg.PodName}})
	if err := write(hello); err != nil {
		return err
	}
	if resumed && since < upto {
		// Cap the replay: a client this far behind is better served by refetching.
		rows, err := h.app.DB.Query(ctx, `SELECT e.id,e.type,e.data FROM events e WHERE e.id>$1 AND e.id<=$2 AND e.except_user IS DISTINCT FROM $3 AND (
			(e.audience='user' AND e.target=$3) OR e.audience='all'
			OR (e.audience='channel' AND e.target IN (SELECT channel_id FROM channel_members WHERE user_id=$3))
			OR (e.audience='team' AND e.target IN (SELECT team_id FROM team_members WHERE user_id=$3)))
			AND NOT ($4 AND (e.audience='team' AND e.type IN ('channel.created','running.changed') OR e.type='user.updated' AND e.data->'user'->>'id'<>$3::text AND NOT EXISTS(
				SELECT 1 FROM channel_members a JOIN channel_members b ON b.channel_id=a.channel_id WHERE a.user_id=$3 AND b.user_id::text=e.data->'user'->>'id')))
			ORDER BY e.id LIMIT 501`, since, upto, c.user.ID, c.user.IsGuest)
		if err != nil {
			return err
		}
		var id int64
		var t string
		var d json.RawMessage
		var fs [][]byte
		if _, err := pgx.ForEachRow(rows, []any{&id, &t, &d}, func() error { b, err := json.Marshal(Frame{ID: id, T: t, D: d}); fs = append(fs, b); return err }); err != nil {
			return err
		}
		if len(fs) > 500 {
			b, _ := json.Marshal(Frame{T: "refetch"})
			fs = [][]byte{b}
		}
		for _, b := range fs {
			if err := write(b); err != nil {
				return err
			}
		}
		h.app.Metrics.Inc("idaten_websocket_resumes_total")
	}
	for {
		c.mu.Lock()
		held := c.hold
		c.hold = nil
		if len(held) == 0 {
			c.live, c.floor = true, sent
			c.mu.Unlock()
			return nil
		}
		c.mu.Unlock()
		for _, f := range held {
			if f.id > sent {
				if err := write(f.b); err != nil {
					return err
				}
				sent = f.id
			}
		}
	}
}
func (h *Hub) write(ctx context.Context, c *conn) {
	defer c.cancel()
	go h.ping(ctx, c)
	for {
		select {
		case <-ctx.Done():
			return
		case b := <-c.out:
			wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := c.ws.Write(wctx, websocket.MessageText, b)
			late := wctx.Err() == context.DeadlineExceeded
			cancel()
			if err != nil {
				if late { // a client that hung up is not a drop
					h.app.Metrics.Inc("idaten_websocket_dropped_total", "reason", "write")
				}
				return
			}
		}
	}
}

// ping finds dead connections. It has its own goroutine because Ping waits for the answer, and events must
// keep flowing meanwhile.
func (h *Hub) ping(ctx context.Context, c *conn) {
	t := time.NewTicker(25 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		err := c.ws.Ping(pctx)
		late := pctx.Err() == context.DeadlineExceeded
		cancel()
		if err != nil {
			if late {
				h.app.Metrics.Inc("idaten_websocket_dropped_total", "reason", "ping")
			}
			c.cancel()
			return
		}
	}
}

// Drain asks clients to reconnect elsewhere at staggered times, then returns when they have gone or ctx ends.
func (h *Hub) Drain(ctx context.Context) {
	window := h.app.Cfg.DrainTimeout * 6 / 10
	h.mu.RLock()
	for _, m := range h.users {
		for c := range m.conns {
			b, _ := json.Marshal(Frame{T: "drain", D: map[string]any{"delayMs": rand.N(window).Milliseconds()}})
			c.send(frame{0, b})
		}
	}
	h.mu.RUnlock()
	for ctx.Err() == nil {
		h.mu.RLock()
		n := len(h.users)
		h.mu.RUnlock()
		if n == 0 {
			break
		}
		// Without its database a dying pod has nothing to deliver, and it may not be allowed to reconnect: some network
		// policy engines cut terminating pods off. Hand everyone over now instead of waiting for their turn.
		if !h.Ready() {
			h.app.Log.Warn("lost the event listener while draining; moving clients at once", "users", n)
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	h.mu.RLock()
	for _, m := range h.users {
		for c := range m.conns {
			go c.ws.Close(1012, "restarting")
		}
	}
	h.mu.RUnlock()
	h.app.DB.Exec(context.WithoutCancel(ctx), `DELETE FROM connections WHERE pod=$1`, h.app.Cfg.PodName)
}

// ───────── presence: each pod keeps rows for its own users. Online = a fresh row on any pod.

func (h *Hub) presence(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		h.mu.RLock()
		var ids []core.ID
		for id := range h.users {
			ids = append(ids, id)
		}
		h.mu.RUnlock()
		h.app.DB.Exec(ctx, `UPDATE connections SET updated_at=now() WHERE pod=$1 AND user_id=ANY($2)`, h.app.Cfg.PodName, ids)
		h.recheck(ctx)
	}
}
func (h *Hub) touch(ctx context.Context, u core.ID) {
	h.mu.RLock()
	n, active := 0, false
	if m := h.users[u]; m != nil {
		for c := range m.conns {
			n++
			active = active || c.active.Load()
		}
	}
	h.mu.RUnlock()
	var before, after string
	h.app.DB.QueryRow(ctx, PresenceSQL, u).Scan(&before)
	if n == 0 {
		h.app.DB.Exec(ctx, `DELETE FROM connections WHERE pod=$1 AND user_id=$2`, h.app.Cfg.PodName, u)
	} else {
		h.app.DB.Exec(ctx, `INSERT INTO connections(pod,user_id,count,active) VALUES($1,$2,$3,$4) ON CONFLICT(pod,user_id) DO UPDATE SET count=$3,active=$4,updated_at=now()`, h.app.Cfg.PodName, u, n, active)
	}
	h.app.DB.Exec(ctx, `UPDATE users SET last_active_at=now() WHERE id=$1`, u)
	h.app.DB.QueryRow(ctx, PresenceSQL, u).Scan(&after)
	if before != after {
		Ephemeral(ctx, h.app, core.ToAll(), "presence", map[string]any{"userId": u, "presence": after})
	}
}

// PresenceSQL yields online, away, dnd or offline for user $1.
const PresenceSQL = `SELECT ` + core.PresenceCase + ` FROM users u WHERE u.id=$1`

// Viewing reports whether the user has the channel open and focused on this pod.
func (h *Hub) Viewing(u, ch core.ID) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if m := h.users[u]; m != nil {
		for c := range m.conns {
			c.mu.Lock()
			v := c.viewing == ch && c.active.Load()
			c.mu.Unlock()
			if v {
				return true
			}
		}
	}
	return false
}

var _ http.Handler = (*http.ServeMux)(nil)
