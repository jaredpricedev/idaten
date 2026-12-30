// On call. A channel's rota is a list of people and when turns change; who is on call is worked out from that each
// time it is asked, so there is no scheduled job that could be missed.
package integrations

import (
	"context"
	"slices"
	"time"

	"idaten/internal/core"

	"github.com/jackc/pgx/v5"
)

type rota struct {
	UserIDs  []core.ID `json:"userIds"`
	TurnDays int       `json:"turnDays"`
	StartsOn string    `json:"startsOn"` // 2026-01-05, the day the first turn begins
	ChangeAt string    `json:"changeAt"` // 09:00
	Timezone string    `json:"timezone"`
}

type swap struct {
	ID       core.ID   `json:"id"`
	UserID   core.ID   `json:"userId"`
	StartsAt time.Time `json:"startsAt"`
	EndsAt   time.Time `json:"endsAt"`
}

type onCall struct {
	UserID core.ID   `json:"userId"`
	Until  time.Time `json:"until"` // when to ask again
	Swap   bool      `json:"swap"`
}

// turn returns which turn covers now, counted from 0, and when the next one begins. Days are counted on the calendar
// and turns change at the same wall clock time, so a daylight-saving change makes a turn an hour longer or shorter
// and never moves the change. Before the first day, the first turn covers.
func (r *rota) turn(now time.Time) (int, time.Time, error) {
	loc, err := time.LoadLocation(r.Timezone)
	if err != nil {
		return 0, time.Time{}, err
	}
	first, err := time.Parse("2006-01-02 15:04", r.StartsOn+" "+r.ChangeAt)
	if err != nil {
		return 0, time.Time{}, err
	}
	begins := func(k int) time.Time {
		d := first.AddDate(0, 0, k*r.TurnDays)
		return time.Date(d.Year(), d.Month(), d.Day(), d.Hour(), d.Minute(), 0, 0, loc)
	}
	y, m, d := now.In(loc).Date()
	days := int(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Sub(first.Truncate(24*time.Hour)) / (24 * time.Hour))
	k := max(0, days/r.TurnDays)
	if k > 0 && now.Before(begins(k)) {
		k--
	}
	return k, begins(k + 1), nil
}

// who works out who is on call. A swap covering now wins, the newest first; swaps must be in the order they were made.
// Somebody who has left the channel is passed over, and the next in order covers. nil: nobody can be.
func (r *rota) who(now time.Time, swaps []swap, eligible map[core.ID]bool) (*onCall, error) {
	k, until, err := r.turn(now)
	if err != nil {
		return nil, err
	}
	var covering *swap
	for i := range swaps {
		if w := &swaps[i]; eligible[w.UserID] && !now.Before(w.StartsAt) && now.Before(w.EndsAt) {
			covering = w
		}
	}
	var out *onCall
	if covering != nil {
		out = &onCall{covering.UserID, covering.EndsAt, true}
	} else {
		for i := range r.UserIDs {
			if id := r.UserIDs[(k+i)%len(r.UserIDs)]; eligible[id] {
				out = &onCall{UserID: id, Until: until}
				break
			}
		}
	}
	if out != nil {
		for _, w := range swaps {
			if w.StartsAt.After(now) && w.StartsAt.Before(out.Until) {
				out.Until = w.StartsAt
			}
		}
	}
	return out, nil
}

type querier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

// eligible says which of these accounts can have an alert or a turn here: people in the channel who are not guests.
func (s *service) eligible(ctx context.Context, q querier, channel core.ID, ids []core.ID) (map[core.ID]bool, error) {
	rows, err := q.Query(ctx, `SELECT u.id FROM users u JOIN channel_members m ON m.user_id=u.id AND m.channel_id=$1
		WHERE u.id=ANY($2) AND u.kind='person' AND NOT u.is_guest AND u.deactivated_at IS NULL`, channel, ids)
	if err != nil {
		return nil, err
	}
	out := map[core.ID]bool{}
	var id core.ID
	_, err = pgx.ForEachRow(rows, []any{&id}, func() error { out[id] = true; return nil })
	return out, err
}

// loadRota returns the channel's rota, nil when it has none, and the swaps that have not ended.
func (s *service) loadRota(ctx context.Context, q interface {
	querier
	QueryRow(context.Context, string, ...any) pgx.Row
}, channel core.ID) (*rota, []swap, error) {
	r := &rota{}
	err := q.QueryRow(ctx, `SELECT user_ids,turn_days,starts_on::text,change_at,timezone FROM channel_rotas WHERE channel_id=$1`, channel).
		Scan(&r.UserIDs, &r.TurnDays, &r.StartsOn, &r.ChangeAt, &r.Timezone)
	if core.IsNoRows(err) {
		return nil, []swap{}, nil
	}
	if err != nil {
		return nil, nil, err
	}
	rows, err := q.Query(ctx, `SELECT id,user_id,starts_at,ends_at FROM channel_rota_swaps WHERE channel_id=$1 AND ends_at>now() ORDER BY created_at,id`, channel)
	if err != nil {
		return nil, nil, err
	}
	swaps, err := pgx.CollectRows(rows, pgx.RowToStructByPos[swap])
	return r, append([]swap{}, swaps...), err
}

func (s *service) onCallFor(ctx context.Context, q interface {
	querier
	QueryRow(context.Context, string, ...any) pgx.Row
}, channel core.ID, r *rota, swaps []swap) (*onCall, error) {
	ids := slices.Clone(r.UserIDs)
	for _, w := range swaps {
		ids = append(ids, w.UserID)
	}
	eligible, err := s.eligible(ctx, q, channel, ids)
	if err != nil {
		return nil, err
	}
	return r.who(time.Now(), swaps, eligible)
}

func (s *service) onCallNow(ctx context.Context, tx *core.Tx, channel core.ID) (*onCall, error) {
	r, swaps, err := s.loadRota(ctx, tx, channel)
	if err != nil || r == nil {
		return nil, err
	}
	return s.onCallFor(ctx, tx, channel, r, swaps)
}

func (s *service) rotaRoutes() {
	a := s.app
	a.Handle("GET /api/v1/channels/{id}/rota", s.getRota)
	a.Handle("PUT /api/v1/channels/{id}/rota", s.putRota)
	a.Handle("DELETE /api/v1/channels/{id}/rota", s.deleteRota)
	a.Handle("POST /api/v1/channels/{id}/rota/swaps", s.addSwap)
	a.Handle("DELETE /api/v1/channels/{id}/rota/swaps/{swapId}", s.deleteSwap)
}

// replyRota answers with the rota as it stands: {rota, onCall, swaps, users}.
func (s *service) replyRota(c *core.Ctx, channel core.ID) error {
	ctx := c.Context()
	r, swaps, err := s.loadRota(ctx, s.app.DB, channel)
	if err != nil {
		return err
	}
	var on *onCall
	ids := []core.ID{}
	if r != nil {
		if on, err = s.onCallFor(ctx, s.app.DB, channel, r, swaps); err != nil {
			return err
		}
		ids = slices.Clone(r.UserIDs)
		for _, w := range swaps {
			ids = append(ids, w.UserID)
		}
	}
	users, err := s.people(ctx, ids)
	if err != nil {
		return err
	}
	return c.OK(map[string]any{"rota": r, "onCall": on, "swaps": swaps, "users": users})
}

func (s *service) getRota(c *core.Ctx) error {
	ch, err := c.ParamID("id")
	if err != nil {
		return err
	}
	if _, err := s.app.CanRead(c.Context(), c.User, ch); err != nil {
		return err
	}
	return s.replyRota(c, ch)
}

// manageRota resolves the channel and refuses anyone who may not change its rota.
func (s *service) manageRota(c *core.Ctx) (core.ID, error) {
	ch, err := c.ParamID("id")
	if err != nil {
		return ch, err
	}
	_, err = s.app.CanManage(c.Context(), c.User, ch)
	return ch, err
}

// changeRota runs a change and tells open screens.
func (s *service) changeRota(c *core.Ctx, ch core.ID, action string, detail map[string]any, fn func(tx *core.Tx) error) error {
	ctx := c.Context()
	if err := s.app.Tx(ctx, func(tx *core.Tx) error {
		if err := fn(tx); err != nil {
			return err
		}
		return tx.Emit(ctx, core.ToChannel(ch), "rota.changed", map[string]any{"channelId": ch})
	}); err != nil {
		return err
	}
	s.app.Audit(c, action, "channel", ch.String(), detail, "")
	return s.replyRota(c, ch)
}

func (s *service) putRota(c *core.Ctx) error {
	ch, err := s.manageRota(c)
	if err != nil {
		return err
	}
	var in rota
	if err := c.Bind(&in); err != nil {
		return err
	}
	if len(in.UserIDs) == 0 || len(in.UserIDs) > 50 {
		return core.Invalid("userIds", "Put between 1 and 50 people in the rota.")
	}
	if in.TurnDays < 1 || in.TurnDays > 28 {
		return core.Invalid("turnDays", "A turn lasts from 1 to 28 days.")
	}
	if d, err := time.Parse("2006-01-02", in.StartsOn); err != nil || d.Year() < 2000 || d.Year() > 2100 {
		return core.Invalid("startsOn", "Choose the day the first turn begins.")
	}
	if _, err := time.Parse("15:04", in.ChangeAt); err != nil || len(in.ChangeAt) != 5 {
		return core.Invalid("changeAt", "Give the time turns change, as HH:MM.")
	}
	if _, err := time.LoadLocation(in.Timezone); err != nil || in.Timezone == "" || in.Timezone == "Local" {
		return core.Invalid("timezone", "Choose a time zone such as Europe/London or America/New_York.")
	}
	ok, err := s.eligible(c.Context(), s.app.DB, ch, in.UserIDs)
	if err != nil {
		return err
	}
	for _, id := range in.UserIDs {
		if !ok[id] {
			return core.Invalid("userIds", "Everyone in the rota must be a member of this channel. Guests and bots cannot be on call.")
		}
	}
	return s.changeRota(c, ch, "channel.rota.update", map[string]any{"people": len(in.UserIDs), "turnDays": in.TurnDays}, func(tx *core.Tx) error {
		_, err := tx.Exec(c.Context(), `INSERT INTO channel_rotas(channel_id,user_ids,turn_days,starts_on,change_at,timezone) VALUES($1,$2,$3,$4::text::date,$5,$6)
			ON CONFLICT (channel_id) DO UPDATE SET user_ids=$2,turn_days=$3,starts_on=$4::text::date,change_at=$5,timezone=$6`, ch, in.UserIDs, in.TurnDays, in.StartsOn, in.ChangeAt, in.Timezone)
		return err
	})
}

func (s *service) deleteRota(c *core.Ctx) error {
	ch, err := s.manageRota(c)
	if err != nil {
		return err
	}
	return s.changeRota(c, ch, "channel.rota.delete", nil, func(tx *core.Tx) error {
		_, err := tx.Exec(c.Context(), `DELETE FROM channel_rotas WHERE channel_id=$1`, ch)
		return err
	})
}

func (s *service) addSwap(c *core.Ctx) error {
	ch, err := s.manageRota(c)
	if err != nil {
		return err
	}
	var in swap
	if err := c.Bind(&in); err != nil {
		return err
	}
	if !in.EndsAt.After(in.StartsAt) || !in.EndsAt.After(time.Now()) || in.EndsAt.Sub(in.StartsAt) > 366*24*time.Hour {
		return core.Invalid("endsAt", "The period must end after it starts and after now, and last no more than a year.")
	}
	ok, err := s.eligible(c.Context(), s.app.DB, ch, []core.ID{in.UserID})
	if err != nil {
		return err
	}
	if !ok[in.UserID] {
		return core.Invalid("userId", "Choose a member of this channel. Guests and bots cannot be on call.")
	}
	return s.changeRota(c, ch, "channel.rota.swap", map[string]any{"user": in.UserID, "from": in.StartsAt, "to": in.EndsAt}, func(tx *core.Tx) error {
		tag, err := tx.Exec(c.Context(), `INSERT INTO channel_rota_swaps(id,channel_id,user_id,starts_at,ends_at) SELECT $1,channel_id,$3,$4,$5 FROM channel_rotas WHERE channel_id=$2`,
			core.NewID(), ch, in.UserID, in.StartsAt, in.EndsAt)
		if err == nil && tag.RowsAffected() == 0 {
			return core.Conflict("Set up the rota before adding a swap.")
		}
		return err
	})
}

func (s *service) deleteSwap(c *core.Ctx) error {
	ch, err := s.manageRota(c)
	if err != nil {
		return err
	}
	id, err := c.ParamID("swapId")
	if err != nil {
		return err
	}
	return s.changeRota(c, ch, "channel.rota.swap.delete", nil, func(tx *core.Tx) error {
		_, err := tx.Exec(c.Context(), `DELETE FROM channel_rota_swaps WHERE id=$1 AND channel_id=$2`, id, ch)
		return err
	})
}
