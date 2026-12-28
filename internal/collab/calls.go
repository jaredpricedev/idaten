package collab

import (
	"context"
	"crypto/fips140"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"hash"
	"strconv"
	"time"

	"muster/internal/core"
	"muster/internal/ws"

	"github.com/jackc/pgx/v5"
)

const (
	silentAfter = "45 seconds" // a participant who sends no call.alive for this long has left
	turnTTL     = 12 * time.Hour
	maxSignal   = 200 << 10
)

// Call is the wire shape; keep in step with web/src/api/types.ts.
type Call struct {
	ID           core.ID       `json:"id"`
	ChannelID    core.ID       `json:"channelId"`
	StartedBy    core.ID       `json:"startedBy"`
	StartedAt    time.Time     `json:"startedAt"`
	EndedAt      *time.Time    `json:"endedAt"`
	Participants []Participant `json:"participants"`
}
type Participant struct {
	UserID     core.ID   `json:"userId"`
	ConnID     core.ID   `json:"connId"` // the socket to signal; null until that browser has sent call.alive
	JoinedAt   time.Time `json:"joinedAt"`
	Muted      bool      `json:"muted"`
	Sharing    bool      `json:"sharing"`
	HandRaised bool      `json:"handRaised"`
}
type iceServer struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

func (s *svc) callRoutes() {
	a := s.app
	a.Handle("GET /api/v1/channels/{id}/call", s.getCall)
	a.Handle("POST /api/v1/channels/{id}/call", s.joinCall, core.Rate(30))
	a.Handle("POST /api/v1/calls/{id}/leave", s.leaveCall)
	a.Handle("PATCH /api/v1/calls/{id}/me", s.patchMe, core.Rate(240))
	a.OnSocket("call.alive", s.alive)
	a.OnSocket("call.signal", s.signal)
	a.Job("calls-reap", 15*time.Second, s.reap)
}

func loadCall(ctx context.Context, q rowQuerier, id core.ID) (*Call, error) {
	x := &Call{}
	err := q.QueryRow(ctx, `SELECT c.id,c.channel_id,c.started_by,c.started_at,c.ended_at,
		COALESCE((SELECT jsonb_agg(jsonb_build_object('userId',p.user_id,'connId',p.conn_id,'joinedAt',p.joined_at,'muted',p.muted,'sharing',p.sharing,'handRaised',p.hand_raised) ORDER BY p.joined_at,p.user_id)
			FROM call_participants p WHERE p.call_id=c.id AND p.left_at IS NULL),'[]')
		FROM calls c WHERE c.id=$1`, id).Scan(&x.ID, &x.ChannelID, &x.StartedBy, &x.StartedAt, &x.EndedAt, &x.Participants)
	if core.IsNoRows(err) {
		return nil, core.NotFound("That call")
	}
	if err != nil {
		return nil, err
	}
	x.StartedAt = x.StartedAt.UTC()
	for i := range x.Participants {
		x.Participants[i].JoinedAt = x.Participants[i].JoinedAt.UTC()
	}
	return x, nil
}

// iceServers gives the caller STUN addresses and, for TURN, a password that expires (coturn's use-auth-secret scheme).
func (s *svc) iceServers(user core.ID, now time.Time) []iceServer {
	cfg := s.app.Cfg.Calls
	out := []iceServer{}
	if len(cfg.STUN) > 0 {
		out = append(out, iceServer{URLs: cfg.STUN})
	}
	if len(cfg.TURN) == 0 || cfg.TURNSecret == "" {
		return out
	}
	digest := func() hash.Hash { return sha1.New() }
	if cfg.TURNDigest == "sha256" {
		digest = sha256.New
	} else if fips140.Enforced() {
		s.app.Log.Error("TURN is off: FIPS-only mode forbids HMAC-SHA1. Use MUSTER_CALLS_TURN_DIGEST=sha256 with a TURN server that accepts it, or run GODEBUG=fips140=on")
		return out
	}
	name := strconv.FormatInt(now.Add(turnTTL).Unix(), 10) + ":" + user.String()
	m := hmac.New(digest, []byte(cfg.TURNSecret))
	m.Write([]byte(name))
	return append(out, iceServer{URLs: cfg.TURN, Username: name, Credential: base64.StdEncoding.EncodeToString(m.Sum(nil))})
}

func (s *svc) enabled() error {
	if !s.app.Cfg.Calls.Enabled {
		return core.Forbidden("Calls are turned off on this server.")
	}
	return nil
}

// getCall returns the channel's live call, or 204 when there is none.
func (s *svc) getCall(c *core.Ctx) error {
	ch, err := c.ParamID("id")
	if err != nil {
		return err
	}
	if _, err := s.app.CanRead(c.Context(), c.User, ch); err != nil {
		return err
	}
	var id core.ID
	err = s.app.DB.QueryRow(c.Context(), `SELECT id FROM calls WHERE channel_id=$1 AND ended_at IS NULL`, ch).Scan(&id)
	if core.IsNoRows(err) {
		return c.NoContent()
	}
	if err != nil {
		return err
	}
	call, err := loadCall(c.Context(), s.app.DB, id)
	if err != nil {
		return err
	}
	return c.OK(call)
}

// joinCall starts the channel's call or joins the one already running.
func (s *svc) joinCall(c *core.Ctx) error {
	if err := s.enabled(); err != nil {
		return err
	}
	ch, err := c.ParamID("id")
	if err != nil {
		return err
	}
	ctx := c.Context()
	x, err := s.app.CanRead(ctx, c.User, ch)
	if err != nil {
		return err
	}
	switch {
	case x.Channel.ArchivedAt != nil:
		return core.Forbidden("This channel is archived. Unarchive it to call.")
	case !x.Member:
		return core.Forbidden("Join the channel before joining its call.")
	}
	max := s.app.Cfg.Calls.MaxParticipants
	var call *Call
	var started bool
	var ended *endedCall
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		if err := lock(ctx, tx, "call", ch); err != nil {
			return err
		}
		var id core.ID
		err := tx.QueryRow(ctx, `SELECT id FROM calls WHERE channel_id=$1 AND ended_at IS NULL`, ch).Scan(&id)
		if err != nil && !core.IsNoRows(err) {
			return err
		}
		if !id.IsZero() {
			// Drop people who have gone quiet first, so they do not hold a place.
			if _, ended, err = settle(ctx, tx, id); err != nil {
				return err
			}
			if ended != nil {
				id = core.ID{}
			}
		}
		if id.IsZero() {
			if !x.CanPost {
				return core.Forbidden("Only people who can post here can start a call.")
			}
			id, started = core.NewID(), true
			if _, err := tx.Exec(ctx, `INSERT INTO calls(id,channel_id,started_by) VALUES($1,$2,$3)`, id, ch, c.User.ID); err != nil {
				return err
			}
		}
		var others int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM call_participants WHERE call_id=$1 AND left_at IS NULL AND user_id<>$2`, id, c.User.ID).Scan(&others); err != nil {
			return err
		}
		if others >= max {
			return core.Conflict("This call is full (%d people). Try again when someone leaves.", max)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO call_participants AS p(call_id,user_id) VALUES($1,$2)
			ON CONFLICT(call_id,user_id) DO UPDATE SET joined_at=CASE WHEN p.left_at IS NULL THEN p.joined_at ELSE now() END,
			left_at=NULL, last_seen_at=now(), conn_id=NULL, muted=true, sharing=false, hand_raised=false`, id, c.User.ID); err != nil {
			return err
		}
		if call, err = loadCall(ctx, tx, id); err != nil {
			return err
		}
		if err := tx.Emit(ctx, core.ToChannel(ch), "call.updated", map[string]any{"call": call}); err != nil {
			return err
		}
		if !started || !x.Channel.Direct() {
			return nil
		}
		rows, err := tx.Query(ctx, `SELECT user_id FROM channel_members WHERE channel_id=$1 AND user_id<>$2`, ch, c.User.ID)
		if err != nil {
			return err
		}
		others2, err := pgx.CollectRows(rows, pgx.RowTo[core.ID])
		if err != nil {
			return err
		}
		for _, u := range others2 {
			if err := tx.Emit(ctx, core.ToUser(u), "call.ringing", map[string]any{"callId": id, "channelId": ch, "userId": c.User.ID}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.finish(ctx, ended)
	if started {
		s.announce(ctx, c.User, call)
	}
	return c.OK(map[string]any{"call": call, "iceServers": s.iceServers(c.User.ID, time.Now()), "maxParticipants": max})
}

// announce posts the call message. A call that is running matters more than its message, so failures are only logged.
func (s *svc) announce(ctx context.Context, u *core.User, call *Call) {
	if s.app.Messages == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	m, err := s.app.Messages.Post(ctx, u, core.PostInput{ChannelID: call.ChannelID, Kind: "call", Body: "Started a call", Props: map[string]any{"callId": call.ID}, SkipAccess: true})
	if err != nil {
		s.app.Log.Error("call message not posted", "call", call.ID, "err", err)
		return
	}
	e := endedCall{message: m.ID}
	var end *time.Time
	if err := s.app.DB.QueryRow(ctx, `UPDATE calls SET message_id=$2 WHERE id=$1 RETURNING started_at,ended_at`, call.ID, m.ID).Scan(&e.from, &end); err != nil {
		s.app.Log.Error("call message not linked", "call", call.ID, "err", err)
		return
	}
	if end != nil { // the call ended while the message was being posted
		e.to = *end
		s.finish(ctx, &e)
	}
}

type endedCall struct {
	message  core.ID
	from, to time.Time
}

// finish writes the duration onto the call message, after the transaction that ended the call.
func (s *svc) finish(ctx context.Context, e *endedCall) {
	if e == nil || e.message.IsZero() || s.app.Messages == nil {
		return
	}
	err := s.app.Messages.UpdateProps(context.WithoutCancel(ctx), e.message, map[string]any{"endedAt": e.to.UTC(), "durationSeconds": int(e.to.Sub(e.from).Seconds())})
	if err != nil {
		s.app.Log.Error("call message not updated", "message", e.message, "err", err)
	}
}

// settle removes participants who are silent or no longer allowed in, and ends the call when nobody is left.
// changed reports whether anyone was removed or the call ended. The caller holds the call lock.
func settle(ctx context.Context, tx *core.Tx, id core.ID) (changed bool, ended *endedCall, err error) {
	tag, err := tx.Exec(ctx, `UPDATE call_participants p SET left_at=now() FROM calls c JOIN channels ch ON ch.id=c.channel_id
		WHERE c.id=$1 AND p.call_id=c.id AND p.left_at IS NULL AND (p.last_seen_at < now() - $2::interval OR ch.archived_at IS NOT NULL
		OR NOT EXISTS(SELECT 1 FROM channel_members m JOIN users u ON u.id=m.user_id WHERE m.channel_id=ch.id AND m.user_id=p.user_id AND u.deactivated_at IS NULL))`, id, silentAfter)
	if err != nil {
		return false, nil, err
	}
	e := &endedCall{}
	err = tx.QueryRow(ctx, `UPDATE calls SET ended_at=now() WHERE id=$1 AND ended_at IS NULL
		AND NOT EXISTS(SELECT 1 FROM call_participants WHERE call_id=$1 AND left_at IS NULL) RETURNING message_id,started_at,ended_at`, id).Scan(&e.message, &e.from, &e.to)
	if core.IsNoRows(err) {
		return tag.RowsAffected() > 0, nil, nil
	}
	return true, e, err
}

// update runs change under the call's lock, settles the call and tells the channel if anything moved.
func (s *svc) update(ctx context.Context, id, channel core.ID, change func(*core.Tx) (bool, error)) error {
	var ended *endedCall
	err := s.app.Tx(ctx, func(tx *core.Tx) error {
		if err := lock(ctx, tx, "call", channel); err != nil {
			return err
		}
		mine, err := change(tx)
		if err != nil {
			return err
		}
		other, e, err := settle(ctx, tx, id)
		if err != nil || (!mine && !other) {
			return err
		}
		ended = e
		call, err := loadCall(ctx, tx, id)
		if err != nil {
			return err
		}
		call.EndedAt = nil
		if e != nil {
			t := e.to.UTC()
			call.EndedAt = &t
		}
		return tx.Emit(ctx, core.ToChannel(channel), "call.updated", map[string]any{"call": call})
	})
	if err == nil {
		s.finish(ctx, ended)
	}
	return err
}

func (s *svc) reap(ctx context.Context) error {
	rows, err := s.app.DB.Query(ctx, `SELECT c.id,c.channel_id FROM calls c JOIN channels ch ON ch.id=c.channel_id WHERE c.ended_at IS NULL AND (
		NOT EXISTS(SELECT 1 FROM call_participants p WHERE p.call_id=c.id AND p.left_at IS NULL)
		OR EXISTS(SELECT 1 FROM call_participants p WHERE p.call_id=c.id AND p.left_at IS NULL AND (p.last_seen_at < now() - $1::interval OR ch.archived_at IS NOT NULL
			OR NOT EXISTS(SELECT 1 FROM channel_members m JOIN users u ON u.id=m.user_id WHERE m.channel_id=c.channel_id AND m.user_id=p.user_id AND u.deactivated_at IS NULL))))`, silentAfter)
	if err != nil {
		return err
	}
	type pair struct{ ID, Channel core.ID }
	calls, err := pgx.CollectRows(rows, pgx.RowToStructByPos[pair])
	if err != nil {
		return err
	}
	for _, p := range calls {
		if err := s.update(ctx, p.ID, p.Channel, func(*core.Tx) (bool, error) { return false, nil }); err != nil {
			return err
		}
	}
	return nil
}

func (s *svc) leaveCall(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	ctx := c.Context()
	// Someone removed from the channel may still hang up, so being a participant is enough.
	var ch core.ID
	var mine bool
	err = s.app.DB.QueryRow(ctx, `SELECT channel_id, EXISTS(SELECT 1 FROM call_participants WHERE call_id=$1 AND user_id=$2) FROM calls WHERE id=$1`, id, c.User.ID).Scan(&ch, &mine)
	if core.IsNoRows(err) {
		return core.NotFound("That call")
	}
	if err != nil {
		return err
	}
	if !mine {
		if _, err := s.app.CanRead(ctx, c.User, ch); err != nil {
			return core.NotFound("That call")
		}
		return c.NoContent()
	}
	err = s.update(ctx, id, ch, func(tx *core.Tx) (bool, error) {
		tag, err := tx.Exec(ctx, `UPDATE call_participants SET left_at=now() WHERE call_id=$1 AND user_id=$2 AND left_at IS NULL`, id, c.User.ID)
		return tag.RowsAffected() > 0, err
	})
	if err != nil {
		return err
	}
	return c.NoContent()
}

func (s *svc) patchMe(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	var in struct {
		Muted      *bool `json:"muted"`
		Sharing    *bool `json:"sharing"`
		HandRaised *bool `json:"handRaised"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	ctx := c.Context()
	var ch core.ID
	if err := s.app.DB.QueryRow(ctx, `SELECT channel_id FROM calls WHERE id=$1 AND ended_at IS NULL`, id).Scan(&ch); core.IsNoRows(err) {
		return core.NotFound("That call")
	} else if err != nil {
		return err
	}
	if _, err := s.app.CanRead(ctx, c.User, ch); err != nil {
		return core.NotFound("That call")
	}
	err = s.update(ctx, id, ch, func(tx *core.Tx) (bool, error) {
		tag, err := tx.Exec(ctx, `UPDATE call_participants SET muted=COALESCE($3,muted), sharing=COALESCE($4,sharing), hand_raised=COALESCE($5,hand_raised)
			WHERE call_id=$1 AND user_id=$2 AND left_at IS NULL`, id, c.User.ID, in.Muted, in.Sharing, in.HandRaised)
		if err == nil && tag.RowsAffected() == 0 {
			err = core.Conflict("You are not in this call. Join it again.")
		}
		return true, err
	})
	if err != nil {
		return err
	}
	return c.NoContent()
}

// alive keeps a participant in the call and records which socket to signal them on.
func (s *svc) alive(ctx context.Context, u *core.User, connID string, data []byte) {
	var in struct {
		CallID core.ID `json:"callId"`
	}
	conn, err := core.ParseID(connID)
	if json.Unmarshal(data, &in) != nil || in.CallID.IsZero() || err != nil {
		return
	}
	var ch core.ID
	var moved bool
	err = s.app.DB.QueryRow(ctx, `UPDATE call_participants p SET last_seen_at=now()
		FROM calls c JOIN channel_members m ON m.channel_id=c.channel_id
		WHERE c.id=$1 AND c.ended_at IS NULL AND p.call_id=c.id AND p.user_id=$2 AND m.user_id=$2 AND p.left_at IS NULL
		RETURNING c.channel_id, p.conn_id IS DISTINCT FROM $3::uuid`, in.CallID, u.ID, conn).Scan(&ch, &moved)
	if err != nil {
		if !core.IsNoRows(err) {
			s.app.Log.Warn("call heartbeat failed", "err", err)
		}
		return
	}
	if !moved {
		return
	}
	err = s.update(ctx, in.CallID, ch, func(tx *core.Tx) (bool, error) {
		tag, err := tx.Exec(ctx, `UPDATE call_participants SET conn_id=$3 WHERE call_id=$1 AND user_id=$2 AND left_at IS NULL`, in.CallID, u.ID, conn)
		return tag.RowsAffected() > 0, err
	})
	if err != nil {
		s.app.Log.Warn("call heartbeat failed", "err", err)
	}
}

// signal passes an offer, answer or ICE candidate to one socket of the same call, on any pod.
// Both ends must be current participants, signalling from the sockets they registered with call.alive.
func (s *svc) signal(ctx context.Context, u *core.User, connID string, data []byte) {
	var in struct {
		CallID core.ID         `json:"callId"`
		To     core.ID         `json:"to"`
		Data   json.RawMessage `json:"data"`
	}
	from, err := core.ParseID(connID)
	if json.Unmarshal(data, &in) != nil || in.CallID.IsZero() || in.To.IsZero() || len(in.Data) == 0 || len(in.Data) > maxSignal || err != nil {
		return
	}
	var ok bool
	err = s.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM calls c
		JOIN call_participants a ON a.call_id=c.id AND a.user_id=$2 AND a.conn_id=$3 AND a.left_at IS NULL
		JOIN call_participants b ON b.call_id=c.id AND b.conn_id=$4 AND b.left_at IS NULL
		JOIN channel_members am ON am.channel_id=c.channel_id AND am.user_id=a.user_id
		JOIN channel_members bm ON bm.channel_id=c.channel_id AND bm.user_id=b.user_id
		WHERE c.id=$1 AND c.ended_at IS NULL)`, in.CallID, u.ID, from, in.To).Scan(&ok)
	if err != nil || !ok {
		return
	}
	if err := ws.Ephemeral(ctx, s.app, ws.ToConn(in.To), "call.signal", map[string]any{"callId": in.CallID, "from": connID, "fromUser": u.ID, "data": in.Data}); err != nil {
		s.app.Log.Warn("call signal not sent", "err", err)
	}
}
