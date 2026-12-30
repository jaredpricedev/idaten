// Package notify delivers the notification queue by web push and email, and says what it did and why.
// Routes are listed in docs/API.md and the rules in docs/INTEGRATIONS.md.
package notify

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"idaten/internal/core"

	"github.com/jackc/pgx/v5"
)

const (
	batch       = 10
	maxRepeats  = 12
	repeatEvery = 5 * time.Minute
	maxDefers   = 5 // one minute each while the person is using Idaten
)

type service struct {
	app    *core.App
	vapid  *vapidKey // nil: push is not set up
	client *http.Client
	now    func() time.Time
}

func Register(app *core.App) { register(app) }

func register(app *core.App) *service {
	s := &service{app: app, client: app.SafeClient(10 * time.Second), now: time.Now}
	s.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if p := app.Cfg.Push; p.VAPIDPrivate != "" {
		subject := p.Subject
		if subject == "" {
			subject = app.Cfg.PublicURL.String()
		}
		v, err := loadVAPID(p.VAPIDPrivate, subject)
		// RFC 8291 needs a derived GCM nonce, which GODEBUG=fips140=only refuses.
		block, _ := aes.NewCipher(make([]byte, 16))
		_, gcm := cipher.NewGCM(block)
		switch {
		case gcm != nil:
			app.Log.Error("browser push is off: it cannot run with GODEBUG=fips140=only", "err", gcm)
		case err != nil:
			app.Log.Error("browser push is off", "err", err)
		case p.VAPIDPublic != "" && strings.TrimRight(p.VAPIDPublic, "=") != v.public:
			app.Log.Error("browser push is off: IDATEN_VAPID_PUBLIC_KEY does not match the private key")
		default:
			s.vapid = v
		}
	}
	app.Handle("POST /api/v1/push", s.subscribe, core.Rate(20))
	app.Handle("DELETE /api/v1/push", s.unsubscribe)
	app.Handle("POST /api/v1/push/test", s.test, core.Rate(5))
	app.Handle("GET /api/v1/notifications/log", s.log)
	// A job runs on one pod at a time; naming it after the pod makes every pod a worker. Rows are leased with SKIP LOCKED.
	app.Job("notify:"+app.Cfg.PodName, time.Second, s.work)
	app.Job("email-digest", time.Minute, s.digests)
	app.Job("notify-cleanup", time.Hour, s.cleanup)
	return s
}

func (s *service) cleanup(ctx context.Context) error {
	for _, q := range []string{
		`DELETE FROM notification_queue WHERE done_at < now() - interval '30 days'`,
		`DELETE FROM email_digest WHERE sent_at < now() - interval '7 days'`,
		`DELETE FROM job_state WHERE name LIKE 'notify:%' AND last_run_at < now() - interval '1 day'`, // pods that are gone
	} {
		if _, err := s.app.DB.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// ───────── routes

func (s *service) subscribe(c *core.Ctx) error {
	var in struct {
		Endpoint string `json:"endpoint"`
		Keys     struct {
			P256dh string `json:"p256dh"`
			Auth   string `json:"auth"`
		} `json:"keys"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	if s.vapid == nil {
		return core.Unavailable("Browser notifications are not set up on this server.")
	}
	u, err := url.Parse(in.Endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" || len(in.Endpoint) > 2000 {
		return core.Invalid("endpoint", "The push address must be an https address.")
	}
	pub, err1 := decodeKey(in.Keys.P256dh)
	auth, err2 := decodeKey(in.Keys.Auth)
	if _, err3 := ecdh.P256().NewPublicKey(pub); errors.Join(err1, err2, err3) != nil || len(auth) != 16 {
		return core.Invalid("keys", "The browser sent keys that cannot be used. Turn notifications off and on again.")
	}
	ctx := c.Context()
	// An endpoint belongs to one browser: whoever is signed in there now owns it. Each person keeps the newest 20.
	if _, err := s.app.DB.Exec(ctx, `INSERT INTO push_subscriptions(id,user_id,endpoint,p256dh,auth,user_agent) VALUES($1,$2,$3,$4,$5,$6)
		ON CONFLICT (endpoint) DO UPDATE SET user_id=$2,p256dh=$4,auth=$5,user_agent=$6,failures=0`,
		core.NewID(), c.User.ID, in.Endpoint, in.Keys.P256dh, in.Keys.Auth, core.Truncate(c.R.UserAgent(), 200)); err != nil {
		return err
	}
	if _, err := s.app.DB.Exec(ctx, `DELETE FROM push_subscriptions WHERE id IN (SELECT id FROM push_subscriptions WHERE user_id=$1 ORDER BY created_at DESC, id DESC OFFSET 20)`, c.User.ID); err != nil {
		return err
	}
	return c.NoContent()
}

func (s *service) unsubscribe(c *core.Ctx) error {
	var in struct {
		Endpoint string `json:"endpoint"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	if _, err := s.app.DB.Exec(c.Context(), `DELETE FROM push_subscriptions WHERE endpoint=$1 AND user_id=$2`, in.Endpoint, c.User.ID); err != nil {
		return err
	}
	return c.NoContent()
}

func (s *service) test(c *core.Ctx) error {
	if s.vapid == nil {
		return core.Unavailable("Browser notifications are not set up on this server.")
	}
	payload, _ := json.Marshal(map[string]any{"title": "Idaten", "body": "Notifications work in this browser.", "url": s.app.Cfg.PublicURL.String() + "/", "tag": "test"})
	sent, total, temp, err := s.pushAll(c.Context(), c.User.ID, payload, false)
	if err != nil && total == 0 {
		return err
	}
	outcome := "Test: " + pushOutcome(sent, total, temp)
	s.record(c.Context(), c.User.ID, core.ID{}, "test", outcome)
	switch {
	case total == 0:
		return core.BadRequest("No browser has notifications turned on for you. Turn them on in this browser first.")
	case sent == 0:
		return core.Unavailable("%s. If this server cannot reach the internet, browser push cannot work; use email or keep Idaten open.", outcome)
	}
	return c.NoContent()
}

func (s *service) log(c *core.Ctx) error {
	rows, err := s.app.DB.Query(c.Context(), `SELECT COALESCE(done_at,created_at), kind, message_id,
		CASE WHEN outcome='' THEN 'Waiting to be sent' ELSE outcome END FROM notification_queue WHERE user_id=$1 ORDER BY id DESC LIMIT 100`, c.User.ID)
	if err != nil {
		return err
	}
	type entry struct {
		At        time.Time `json:"at"`
		Kind      string    `json:"kind"`
		MessageID core.ID   `json:"messageId"`
		Outcome   string    `json:"outcome"`
	}
	items, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (e entry, err error) {
		err = r.Scan(&e.At, &e.Kind, &e.MessageID, &e.Outcome)
		return
	})
	if err != nil {
		return err
	}
	if items == nil {
		items = []entry{}
	}
	return c.OK(map[string]any{"items": items, "nextCursor": ""})
}

// record adds a finished line to the person's log.
func (s *service) record(ctx context.Context, user, message core.ID, kind, outcome string) {
	var m any
	if !message.IsZero() {
		m = message
	}
	if _, err := s.app.DB.Exec(ctx, `INSERT INTO notification_queue(user_id,message_id,kind,done_at,outcome) VALUES($1,$2,$3,now(),$4)`, user, m, kind, outcome); err != nil {
		s.app.Log.Error("notification log write failed", "err", err)
	}
}

// ───────── worker

type state struct {
	Fails   int  `json:"fails,omitempty"`
	Defers  int  `json:"defers,omitempty"`
	Repeats int  `json:"repeats,omitempty"`
	Pushed  bool `json:"pushed,omitempty"`
}

type row struct {
	id            int64
	user, message core.ID
	kind          string
	payload       map[string]any
	created       time.Time
	state         state
}

// work leases due rows and handles them until none are left.
func (s *service) work(ctx context.Context) error {
	for ctx.Err() == nil {
		n, err := s.step(ctx)
		if err != nil || n < batch {
			return err
		}
	}
	return nil
}

func (s *service) step(ctx context.Context) (int, error) {
	rows, err := s.app.DB.Query(ctx, `UPDATE notification_queue SET run_at=now()+interval '3 minutes', attempts=attempts+1
		WHERE id IN (SELECT id FROM notification_queue WHERE done_at IS NULL AND run_at<=now() ORDER BY run_at,id LIMIT $1 FOR UPDATE SKIP LOCKED)
		RETURNING id,user_id,message_id,kind,payload,created_at`, batch)
	if err != nil {
		return 0, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (q row, err error) {
		var raw json.RawMessage
		if err = r.Scan(&q.id, &q.user, &q.message, &q.kind, &raw, &q.created); err != nil {
			return
		}
		json.Unmarshal(raw, &q.payload)
		json.Unmarshal(raw, &q.state)
		return
	})
	if err != nil {
		return 0, err
	}
	var wg sync.WaitGroup
	errs := make([]error, len(list))
	for i := range list {
		wg.Go(func() {
			q := &list[i]
			outcome, again, err := s.deliver(ctx, q)
			if err != nil {
				errs[i] = err // the lease runs out and another pass takes it
				return
			}
			errs[i] = s.finish(ctx, q, outcome, again)
		})
	}
	wg.Wait()
	return len(list), errors.Join(errs...)
}

func (s *service) finish(ctx context.Context, q *row, outcome string, again time.Time) error {
	if q.payload == nil {
		q.payload = map[string]any{}
	}
	b, _ := json.Marshal(q.state)
	json.Unmarshal(b, &q.payload) // keep whatever the sender stored, add our counters
	var at any
	if !again.IsZero() {
		at = again
	}
	_, err := s.app.DB.Exec(context.WithoutCancel(ctx), `UPDATE notification_queue SET payload=$2, outcome=$3,
		done_at=CASE WHEN $4::timestamptz IS NULL THEN now() END, run_at=COALESCE($4,run_at) WHERE id=$1`, q.id, q.payload, outcome, at)
	return err
}

// facts is everything the send-time rules look at, read fresh for each attempt.
type facts struct {
	message, channel, root      core.ID
	seq                         int64
	at                          time.Time
	text, author, channelName   string
	channelKind, classification string
	priority                    string
	persistent, burn            bool
	mentioned, read, acked      bool
	asks, broadcast             bool // asks this person for an acknowledgement; a reply also shown in the channel
	muted, active, canRead      bool
	deactivated                 bool
	notify, email, timezone     string
	manualStatus                string
	statusUntil                 *time.Time
	prefs                       prefs
}

type prefs struct {
	NotifyPush  string `json:"notifyPush"`
	NotifyEmail string `json:"notifyEmail"`
	QuietHours  struct {
		Enabled bool   `json:"enabled"`
		From    string `json:"from"`
		To      string `json:"to"`
		Days    []int  `json:"days"`
	} `json:"quietHours"`
}

// facts returns nil when the message no longer exists.
func (s *service) facts(ctx context.Context, user, message core.ID) (*facts, error) {
	f := &facts{message: message}
	err := s.app.DB.QueryRow(ctx, `SELECT m.channel_id, m.root_id, m.seq, m.created_at,
		m.body || CASE WHEN m.body='' THEN COALESCE(m.props->'attachments'->0->>'fallback', m.props->'attachments'->0->>'title', m.props->'attachments'->0->>'text', '') ELSE '' END,
		COALESCE(NULLIF(m.props->>'overrideName',''), NULLIF(a.display_name,''), a.username), c.name, c.kind, c.classification, m.priority, m.persistent, m.burn_seconds IS NOT NULL,
		EXISTS(SELECT 1 FROM mentions x WHERE x.message_id=m.id AND x.user_id=u.id),
		CASE WHEN m.root_id IS NULL THEN COALESCE(cm.last_read_seq,0) ELSE COALESCE((SELECT t.last_read_seq FROM threads_followed t WHERE t.root_id=m.root_id AND t.user_id=u.id),0) END >= m.seq,
		EXISTS(SELECT 1 FROM acknowledgements k WHERE k.message_id=m.id AND k.user_id=u.id),
		m.ack_requested AND m.user_id<>u.id AND EXISTS(SELECT 1 FROM mentions x WHERE x.message_id=m.id AND x.user_id=u.id AND x.reason<>'thread'), m.props ? 'broadcast',
		COALESCE(cm.muted,false), EXISTS(SELECT 1 FROM connections x WHERE x.user_id=u.id AND x.active AND x.updated_at>now()-interval '75 seconds'),
		u.deactivated_at IS NOT NULL, COALESCE(cm.notify,'default'), u.email, u.timezone, u.manual_status, u.status_until, u.prefs
		FROM messages m JOIN channels c ON c.id=m.channel_id JOIN users a ON a.id=m.user_id JOIN users u ON u.id=$2
		LEFT JOIN channel_members cm ON cm.channel_id=c.id AND cm.user_id=u.id
		WHERE m.id=$1 AND m.deleted_at IS NULL AND (m.expires_at IS NULL OR m.expires_at>now())`, message, user).
		Scan(&f.channel, &f.root, &f.seq, &f.at, &f.text, &f.author, &f.channelName, &f.channelKind, &f.classification, &f.priority, &f.persistent, &f.burn,
			&f.mentioned, &f.read, &f.acked, &f.asks, &f.broadcast, &f.muted, &f.active, &f.deactivated, &f.notify, &f.email, &f.timezone, &f.manualStatus, &f.statusUntil, &f.prefs)
	if core.IsNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	u, err := s.app.UserByID(ctx, user)
	if err != nil {
		return nil, err
	}
	switch _, err := s.app.Access(ctx, u, f.channel); {
	case err == nil:
		f.canRead = true
	default:
		var e *core.Error
		if !errors.As(err, &e) {
			return nil, err
		}
	}
	return f, nil
}

func (f *facts) location() *time.Location {
	if l, err := time.LoadLocation(f.timezone); err == nil {
		return l
	}
	return time.UTC
}

func (f *facts) dnd(now time.Time) bool {
	return f.manualStatus == "dnd" && (f.statusUntil == nil || f.statusUntil.After(now))
}

// quiet reports whether quiet hours cover now, and when they end. A window that runs past midnight belongs to
// the day it starts on.
func (f *facts) quiet(now time.Time) (time.Time, bool) {
	q := f.prefs.QuietHours
	if !q.Enabled {
		return time.Time{}, false
	}
	from, err1 := time.Parse("15:04", q.From)
	to, err2 := time.Parse("15:04", q.To)
	if err1 != nil || err2 != nil {
		return time.Time{}, false
	}
	loc := f.location()
	local := now.In(loc)
	for _, back := range []int{1, 0} {
		d := local.AddDate(0, 0, -back)
		if len(q.Days) > 0 && !slices.Contains(q.Days, int(d.Weekday())) {
			continue
		}
		start := time.Date(d.Year(), d.Month(), d.Day(), from.Hour(), from.Minute(), 0, 0, loc)
		end := time.Date(d.Year(), d.Month(), d.Day(), to.Hour(), to.Minute(), 0, 0, loc)
		if !end.After(start) {
			end = end.AddDate(0, 0, 1)
		}
		if !local.Before(start) && local.Before(end) {
			return end, true
		}
	}
	return time.Time{}, false
}

// deliver applies the send-time rules to one row. A non-zero again means: not finished, try at that time.
func (s *service) deliver(ctx context.Context, q *row) (outcome string, again time.Time, err error) {
	now := s.now()
	done := func(o string) (string, time.Time, error) { return o, time.Time{}, nil }
	if q.message.IsZero() {
		return done("Not sent: the message was deleted")
	}
	f, err := s.facts(ctx, q.user, q.message)
	if err != nil {
		return "", time.Time{}, err
	}
	if f == nil {
		return done("Not sent: the message was deleted")
	}
	// The chat package queues one row per way of telling someone: "push", "email", and for persistent urgent
	// messages a "persistent" row that repeats. A saved-message reminder is a push row about a message already read.
	reason, _ := q.payload["reason"].(string)
	reminder := reason == "reminder"
	// An alert that is theirs, handed over or on call, is addressed to them by name: muting the channel does not stop
	// it. A hand-over is news even about a message they have read.
	oncall, handed := reason == "oncall", reason == "handover"
	personal := reminder || oncall || handed
	byEmail, repeating := q.kind == "email", q.kind == "persistent"
	// A persistent urgent message keeps going until acknowledged, for the people it names.
	insist := f.persistent && f.priority == "urgent" && f.mentioned
	mode := f.notify
	switch {
	case f.deactivated:
		return done("Not sent: this account is deactivated")
	case !f.canRead:
		return done("Not sent: you can no longer read that channel")
	case insist && f.acked:
		return done("Stopped: you acknowledged it")
	case !insist && f.read && !reminder && !handed:
		return done("Not sent: you had already read it")
	case !insist && !personal && f.muted:
		return done("Not sent: you muted this channel")
	case !insist && !personal && mode == "none":
		return done("Not sent: notifications are off for this channel")
	case f.dnd(now):
		if now.Sub(q.created) > 24*time.Hour {
			return done("Not sent: do not disturb was on for more than a day")
		}
		next := now.Add(5 * time.Minute)
		if f.statusUntil != nil {
			next = *f.statusUntil
		}
		return "Held: do not disturb is on", next, nil
	}
	if !insist {
		if end, quiet := f.quiet(now); quiet {
			return "Held: quiet hours until " + end.Format("15:04"), end, nil
		}
		if f.active && q.state.Defers < maxDefers && !q.state.Pushed {
			q.state.Defers++
			return "Held: you were using Idaten; checking again in a minute", now.Add(time.Minute), nil
		}
	}

	var parts, retry []string
	if byEmail {
		switch mail := f.prefs.NotifyEmail; {
		case mail != "immediate" && mail != "hourly":
			parts = append(parts, "no email: email is off in your settings")
		case !s.mailConfigured():
			parts = append(parts, "no email: this server has no mail server set up")
		case mail == "hourly":
			if _, err := s.app.DB.Exec(ctx, `INSERT INTO email_digest(user_id,message_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, q.user, q.message); err != nil {
				return "", time.Time{}, err
			}
			parts = append(parts, "added to your hourly email")
		default:
			subject := "New message for you"
			if f.priority == "urgent" {
				subject = "Urgent message for you"
			}
			msg, err := s.compose(f.email, subject, []item{s.itemFor(f, f.location())}, now)
			if err == nil {
				err = s.sendMail(ctx, f.email, msg)
			}
			if err != nil {
				s.app.Log.Warn("email failed", "err", err)
				retry = append(retry, "email failed")
			} else {
				parts = append(parts, "emailed "+f.email)
			}
		}
	} else {
		if mode == "default" || oncall || handed {
			if mode = f.prefs.NotifyPush; mode == "" {
				mode = "mentions"
			}
		}
		wanted := insist || mode == "all" || (mode == "mentions" && (f.mentioned || reminder))
		switch {
		case !wanted && mode == "none":
			parts = append(parts, "no push: push is off in your settings")
		case !wanted:
			parts = append(parts, "no push: you only want mentions")
		case s.vapid == nil:
			parts = append(parts, "no push: browser push is not set up on this server")
		default:
			sent, total, temp, err := s.pushAll(ctx, q.user, s.payload(f, q), f.priority == "urgent")
			if err != nil && total == 0 {
				return "", time.Time{}, err
			}
			if o := pushOutcome(sent, total, temp); sent == 0 && temp > 0 {
				retry = append(retry, o)
			} else {
				parts = append(parts, o)
			}
			q.state.Pushed = q.state.Pushed || sent > 0
		}
	}
	if len(retry) > 0 && q.state.Fails < 5 {
		q.state.Fails++
		wait := []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute, 2 * time.Hour}[q.state.Fails-1]
		return sentence(append(parts, retry...)) + "; will try again", now.Add(wait), nil
	}
	parts = append(parts, retry...)
	// The persistent row first runs five minutes after the message, so each of its runs is one repeat.
	if repeating && insist {
		q.state.Repeats++
		o := fmt.Sprintf("%s; repeat %d of %d", sentence(parts), q.state.Repeats, maxRepeats)
		if q.state.Repeats < maxRepeats {
			return o + ", until you acknowledge", now.Add(repeatEvery), nil
		}
		return done(o + ", no more will follow")
	}
	return done(sentence(parts))
}

func sentence(parts []string) string {
	s := strings.Join(parts, "; ")
	if s == "" {
		return "Not sent"
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func pushOutcome(sent, total, temp int) string {
	switch {
	case total == 0:
		return "no push: no browser has notifications turned on"
	case sent == total && total == 1:
		return "Sent to 1 browser"
	case sent == total:
		return fmt.Sprintf("Sent to %d browsers", sent)
	case sent == 0 && temp > 0:
		return "the push service could not be reached"
	case sent == 0:
		return "no push: every browser refused it; turn notifications off and on again"
	}
	return fmt.Sprintf("Sent to %d of %d browsers", sent, total)
}

// payload is what the service worker receives. In ID-only mode, and for marked channels, no words or names leave.
func (s *service) payload(f *facts, q *row) []byte {
	// seq and threadOnly let an open app close the notification once that far has been read; ask offers "Acknowledge".
	p := map[string]any{"title": "Idaten", "body": "New message", "messageId": f.message, "channelId": f.channel, "rootId": f.root, "url": s.link(f.message), "tag": f.channel,
		"seq": f.seq, "threadOnly": !f.root.IsZero() && !f.broadcast}
	if f.asks && !f.acked {
		p["ask"] = true
	}
	if q.payload["reason"] == "reminder" {
		p["keep"] = true // about a message already read, so reading must not close it
	}
	if !s.app.Cfg.Push.IDOnly && f.classification == "" {
		title := f.author
		if f.channelKind == "public" || f.channelKind == "private" {
			title += " in ~" + f.channelName
		}
		p["title"] = title
		if !f.burn {
			p["body"] = core.Truncate(f.text, 200)
		}
	}
	b, _ := json.Marshal(p)
	return b
}

// pushAll sends to every browser of a person and tidies up subscriptions that no longer exist.
func (s *service) pushAll(ctx context.Context, user core.ID, payload []byte, urgent bool) (sent, total, temporary int, err error) {
	rows, err := s.app.DB.Query(ctx, `SELECT endpoint,p256dh,auth FROM push_subscriptions WHERE user_id=$1 ORDER BY created_at`, user)
	if err != nil {
		return 0, 0, 0, err
	}
	subs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x subscription, err error) {
		err = r.Scan(&x.endpoint, &x.p256dh, &x.auth)
		return
	})
	if err != nil {
		return 0, 0, 0, err
	}
	for _, sub := range subs {
		var perm permanent
		var sql string
		switch err := s.push(ctx, sub, payload, urgent); {
		case err == nil:
			sent++
			sql = `UPDATE push_subscriptions SET last_ok_at=now(), failures=0 WHERE endpoint=$1`
		case errors.Is(err, errGone):
			sql = `DELETE FROM push_subscriptions WHERE endpoint=$1`
		case errors.As(err, &perm):
			sql = `UPDATE push_subscriptions SET failures=failures+1 WHERE endpoint=$1`
		default:
			temporary++
			continue
		}
		if _, err := s.app.DB.Exec(ctx, sql, sub.endpoint); err != nil {
			return sent, len(subs), temporary, err
		}
	}
	return sent, len(subs), temporary, nil
}
