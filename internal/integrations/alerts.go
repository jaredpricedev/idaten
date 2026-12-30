// Who has an alert. The alerts table is the truth; props.alert on the message is a copy written in the same
// transaction, so that every later update of the alert and every screen keep the owner without another query.
package integrations

import (
	"context"
	"time"

	"idaten/internal/core"

	"github.com/jackc/pgx/v5"
)

type alert struct {
	State        string     `json:"state"` // firing | resolved
	Owner        core.ID    `json:"owner"`
	TakenAt      *time.Time `json:"takenAt"`
	FirstTakenAt *time.Time `json:"firstTakenAt"`
	FiredAt      time.Time  `json:"firedAt"`
	ResolvedAt   *time.Time `json:"resolvedAt"`
	onCall       core.ID
}

const alertCols = `a.state,a.owner_id,a.taken_at,a.first_taken_at,a.fired_at,a.resolved_at,a.oncall_id`

func (a *alert) dest() []any {
	return []any{&a.State, &a.Owner, &a.TakenAt, &a.FirstTakenAt, &a.FiredAt, &a.ResolvedAt, &a.onCall}
}

func (s *service) alertRoutes() {
	a := s.app
	a.Handle("PUT /api/v1/messages/{id}/alert/owner", s.setOwner)
	a.Handle("GET /api/v1/messages/{id}/alert", s.getAlert)
	a.Handle("GET /api/v1/channels/{id}/alerts", s.listAlerts)
	a.Handle("GET /api/v1/channels/{id}/shift", s.shift)
}

func (s *service) messages() core.TxMessages { return s.app.Messages.(core.TxMessages) }

func (s *service) loadAlert(ctx context.Context, tx pgx.Tx, msg core.ID) (*alert, error) {
	a := &alert{}
	err := tx.QueryRow(ctx, `SELECT `+alertCols+` FROM alerts a WHERE a.message_id=$1 FOR UPDATE`, msg).Scan(a.dest()...)
	if core.IsNoRows(err) {
		return nil, nil
	}
	return a, err
}

// showAlert writes the row's current form into the message.
func (s *service) showAlert(ctx context.Context, tx *core.Tx, msg core.ID) (*alert, error) {
	a, err := s.loadAlert(ctx, tx, msg)
	if err != nil || a == nil {
		return a, err
	}
	return a, s.messages().UpdatePropsTx(ctx, tx, msg, map[string]any{"alert": a})
}

// startAlert makes a firing message one that can be taken, once, and tells whoever is on call. Later notifications of
// the same alert find the row and leave it alone.
func (s *service) startAlert(ctx context.Context, tx *core.Tx, msg, channel core.ID) error {
	if err := tx.LockOrder(ctx); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO alerts(message_id,channel_id,fired_at) SELECT id,$2,created_at FROM messages WHERE id=$1 ON CONFLICT DO NOTHING`, msg, channel)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	if _, err := s.showAlert(ctx, tx, msg); err != nil {
		return err
	}
	on, err := s.onCallNow(ctx, tx, channel)
	if err != nil || on == nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE alerts SET oncall_id=$2 WHERE message_id=$1`, msg, on.UserID); err != nil {
		return err
	}
	return s.messages().Address(ctx, tx, msg, on.UserID, "oncall")
}

func (s *service) resolveAlert(ctx context.Context, tx *core.Tx, msg core.ID) error {
	tag, err := tx.Exec(ctx, `UPDATE alerts SET state='resolved',resolved_at=now() WHERE message_id=$1 AND state='firing'`, msg)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	_, err = s.showAlert(ctx, tx, msg)
	return err
}

// setOwner takes, hands over and lets go. The caller says who they expect to have it now, so that nobody's claim is
// replaced by somebody who had not seen it.
func (s *service) setOwner(c *core.Ctx) error {
	ctx, u := c.Context(), c.User
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	var in struct {
		UserID core.ID `json:"userId"` // null lets go
		Expect core.ID `json:"expect"` // who has it now; null for nobody
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	m, err := s.app.Messages.Get(ctx, u, id)
	if err != nil {
		return err
	}
	if _, err := s.app.CanPost(ctx, u, m.ChannelID); err != nil {
		return err
	}
	if u.IsGuest {
		return core.Forbidden("Guests cannot take or hand over alerts.")
	}
	if !in.UserID.IsZero() && in.UserID != u.ID {
		ok, err := s.eligible(ctx, s.app.DB, m.ChannelID, []core.ID{in.UserID})
		if err != nil {
			return err
		}
		if !ok[in.UserID] {
			return core.Invalid("userId", "Choose a member of this channel. Guests and bots cannot have an alert.")
		}
	}
	var out *alert
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		if err := tx.LockOrder(ctx); err != nil {
			return err
		}
		a, err := s.loadAlert(ctx, tx, id)
		if err != nil {
			return err
		}
		if a == nil { // posted by a server from before alerts could be taken, and still being tracked
			var tracked bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM webhook_alerts w JOIN messages m ON m.id=w.message_id AND m.deleted_at IS NULL
				WHERE w.message_id=$1 AND (w.key NOT LIKE 'flux:%' OR m.props->'attachments'->0->>'color'='#d32f2f'))`, id).Scan(&tracked); err != nil {
				return err
			}
			if !tracked {
				return core.NotFound("That alert")
			}
			if _, err := tx.Exec(ctx, `INSERT INTO alerts(message_id,channel_id,fired_at) VALUES($1,$2,$3)`, id, m.ChannelID, m.CreatedAt); err != nil {
				return err
			}
			a = &alert{State: "firing", FiredAt: m.CreatedAt}
		}
		switch {
		case a.State == "resolved":
			return core.Conflict("This alert has resolved.")
		case a.Owner == in.UserID: // already so: a second press, or a retry
			out = a
			return nil
		case a.Owner != in.Expect:
			return s.changed(ctx, a.Owner)
		}
		action := "handed"
		switch {
		case in.UserID.IsZero():
			action = "released"
		case in.UserID == u.ID:
			action = "took"
		}
		var owner any
		if !in.UserID.IsZero() {
			owner = in.UserID
		}
		if _, err := tx.Exec(ctx, `UPDATE alerts SET owner_id=$2, taken_at=CASE WHEN $2::uuid IS NULL THEN NULL ELSE now() END,
			first_taken_at=CASE WHEN $2::uuid IS NULL THEN first_taken_at ELSE COALESCE(first_taken_at,now()) END WHERE message_id=$1`, id, owner); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO alert_events(message_id,actor_id,action,user_id) VALUES($1,$2,$3,$4)`, id, u.ID, action, owner); err != nil {
			return err
		}
		if out, err = s.showAlert(ctx, tx, id); err != nil {
			return err
		}
		// Whoever had it before can stop looking, and once somebody has it so can whoever was told as on call.
		was := []core.ID{a.Owner}
		if !in.UserID.IsZero() {
			was = append(was, a.onCall)
		}
		for _, w := range was {
			if !w.IsZero() {
				if err := s.messages().Unaddress(ctx, tx, id, w); err != nil {
					return err
				}
			}
		}
		if action == "handed" {
			return s.messages().Address(ctx, tx, id, in.UserID, "handover")
		}
		return nil
	})
	if err != nil {
		return err
	}
	return c.OK(out)
}

// changed is the refusal when somebody else got there first. It names who has the alert now.
func (s *service) changed(ctx context.Context, owner core.ID) error {
	e := core.Conflict("Nobody has this alert any more. Press again if you still want to change that.")
	if !owner.IsZero() {
		u, err := s.app.UserByID(ctx, owner)
		if err != nil {
			return err
		}
		e = core.Conflict("%s has this alert now.", u.Name())
		e.Fields = map[string]string{"owner": owner.String()}
	}
	return e
}

type alertEvent struct {
	At      time.Time `json:"at"`
	ActorID core.ID   `json:"actorId"`
	Action  string    `json:"action"`
	UserID  core.ID   `json:"userId"`
}

func (s *service) getAlert(c *core.Ctx) error {
	ctx := c.Context()
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	if _, err := s.app.Messages.Get(ctx, c.User, id); err != nil {
		return err
	}
	a := &alert{}
	err = s.app.DB.QueryRow(ctx, `SELECT `+alertCols+` FROM alerts a WHERE a.message_id=$1`, id).Scan(a.dest()...)
	if core.IsNoRows(err) {
		return core.NotFound("That alert")
	}
	if err != nil {
		return err
	}
	rows, err := s.app.DB.Query(ctx, `SELECT at,actor_id,action,user_id FROM alert_events WHERE message_id=$1 ORDER BY id DESC LIMIT 100`, id)
	if err != nil {
		return err
	}
	history, err := pgx.CollectRows(rows, pgx.RowToStructByPos[alertEvent])
	if err != nil {
		return err
	}
	ids := []core.ID{a.Owner}
	for _, e := range history {
		ids = append(ids, e.ActorID, e.UserID)
	}
	users, err := s.people(ctx, ids)
	if err != nil {
		return err
	}
	return c.OK(map[string]any{"alert": a, "history": append([]alertEvent{}, history...), "users": users})
}

// people returns the public form of these accounts.
func (s *service) people(ctx context.Context, ids []core.ID) ([]any, error) {
	wire, err := s.app.WireUsers(ctx, ids...)
	if err != nil {
		return nil, err
	}
	out := []any{}
	for _, u := range wire {
		out = append(out, u)
	}
	return out, nil
}

// "Tracked" leaves out alerts that nothing will ever resolve: their webhook was deleted, or they went quiet for a month.
var alertStates = map[string]string{
	"open":     `a.state='firing' AND a.owner_id IS NULL AND EXISTS(SELECT 1 FROM webhook_alerts w WHERE w.message_id=a.message_id)`,
	"taken":    `a.state='firing' AND a.owner_id IS NOT NULL AND EXISTS(SELECT 1 FROM webhook_alerts w WHERE w.message_id=a.message_id)`,
	"resolved": `a.state='resolved'`,
}

type alertRow struct {
	MessageID core.ID `json:"messageId"`
	Title     string  `json:"title"`
	alert
}

func (s *service) listAlerts(c *core.Ctx) error {
	ctx := c.Context()
	ch, err := c.ParamID("id")
	if err != nil {
		return err
	}
	if _, err := s.app.CanRead(ctx, c.User, ch); err != nil {
		return err
	}
	where, ok := alertStates[c.Query("state")]
	if !ok {
		return core.Invalid("state", "State is open, taken or resolved.")
	}
	rows, err := s.app.DB.Query(ctx, `SELECT a.message_id,COALESCE(m.props->'attachments'->0->>'title',''),`+alertCols+`
		FROM alerts a JOIN messages m ON m.id=a.message_id AND m.deleted_at IS NULL WHERE a.channel_id=$1 AND `+where+` ORDER BY a.fired_at DESC LIMIT 50`, ch)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x alertRow, err error) {
		err = r.Scan(append([]any{&x.MessageID, &x.Title}, x.dest()...)...)
		return
	})
	if err != nil {
		return err
	}
	var firing, unowned int
	if err := s.app.DB.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE a.owner_id IS NULL) FROM alerts a JOIN messages m ON m.id=a.message_id AND m.deleted_at IS NULL
		WHERE a.channel_id=$1 AND a.state='firing' AND EXISTS(SELECT 1 FROM webhook_alerts w WHERE w.message_id=a.message_id)`, ch).Scan(&firing, &unowned); err != nil {
		return err
	}
	var ids []core.ID
	for _, x := range items {
		ids = append(ids, x.Owner)
	}
	users, err := s.people(ctx, ids)
	if err != nil {
		return err
	}
	return c.OK(map[string]any{"items": append([]alertRow{}, items...), "nextCursor": "", "firing": firing, "unowned": unowned, "users": users})
}
