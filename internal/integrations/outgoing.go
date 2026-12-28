package integrations

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"muster/internal/core"

	"github.com/jackc/pgx/v5"
)

type outgoingHook struct {
	ID           core.ID  `json:"id"`
	TeamID       core.ID  `json:"teamId"`
	ChannelID    core.ID  `json:"channelId"`
	Name         string   `json:"name"`
	TriggerWords []string `json:"triggerWords"`
	URL          string   `json:"url"`
	Enabled      bool     `json:"enabled"`
	CreatorID    core.ID  `json:"creatorId"`
	Secret       string   `json:"secret,omitempty"`
	LastStatus   *int     `json:"lastStatus"`
	LastError    string   `json:"lastError"`
	sealed       []byte
}

const outgoingSelect = `SELECT h.id,h.team_id,h.channel_id,h.name,h.trigger_words,h.url,h.enabled,h.creator_id,h.secret_enc,d.status,COALESCE(d.error,'')
 FROM outgoing_webhooks h LEFT JOIN LATERAL (SELECT status,error FROM webhook_deliveries WHERE webhook_id=h.id AND attempts>0 ORDER BY id DESC LIMIT 1) d ON true `

func (h *outgoingHook) scan(r pgx.Row) error {
	return r.Scan(&h.ID, &h.TeamID, &h.ChannelID, &h.Name, &h.TriggerWords, &h.URL, &h.Enabled, &h.CreatorID, &h.sealed, &h.LastStatus, &h.LastError)
}

func (s *service) outgoingRoutes() {
	a := s.app
	a.Handle("GET /api/v1/teams/{id}/webhooks/outgoing", s.listOutgoing)
	a.Handle("POST /api/v1/teams/{id}/webhooks/outgoing", s.createOutgoing)
	a.Handle("PATCH /api/v1/webhooks/outgoing/{id}", s.updateOutgoing)
	a.Handle("DELETE /api/v1/webhooks/outgoing/{id}", s.deleteOutgoing)
	a.Handle("POST /api/v1/webhooks/outgoing/{id}/test", s.testOutgoing, core.Rate(10))
}

func (s *service) queryOutgoing(ctx context.Context, where string, args ...any) ([]outgoingHook, error) {
	rows, err := s.app.DB.Query(ctx, outgoingSelect+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (h outgoingHook, err error) { err = h.scan(r); return })
}

// mayReceive is the rule that keeps private channels private: a hook sees a channel only while its creator is
// active and can read it, and a private channel only while the creator is a member who administers it.
func (s *service) mayReceive(ctx context.Context, creator, channel core.ID) (bool, error) {
	u, err := core.ScanUser(s.app.DB.QueryRow(ctx, core.UserSelect+`WHERE u.id=$1 AND u.deactivated_at IS NULL`, creator))
	if core.IsNoRows(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	x, err := s.app.Access(ctx, u, channel)
	if err != nil {
		var e *core.Error
		if asError(err, &e) {
			return false, nil
		}
		return false, err
	}
	switch x.Channel.Kind {
	case "public":
		return true, nil
	case "private":
		return x.Member && x.CanManage, nil
	}
	return false, nil
}

func (s *service) listOutgoing(c *core.Ctx) error {
	ctx := c.Context()
	team, err := c.ParamID("id")
	if err != nil {
		return err
	}
	if err := s.teamMember(ctx, c.User, team); err != nil {
		return err
	}
	hooks, err := s.queryOutgoing(ctx, `WHERE h.team_id=$1 ORDER BY h.name,h.id`, team)
	if err != nil {
		return err
	}
	all := s.manages(ctx, c.User, team)
	items := []outgoingHook{}
	for _, h := range hooks {
		if h.CreatorID == c.User.ID || (all && s.canSeeChannel(ctx, c.User, h.ChannelID)) {
			items = append(items, h)
		}
	}
	return c.OK(map[string]any{"items": items, "nextCursor": ""})
}

func (s *service) canSeeChannel(ctx context.Context, u *core.User, ch core.ID) bool {
	if ch.IsZero() {
		return true
	}
	_, err := s.app.CanRead(ctx, u, ch)
	return err == nil
}

type outgoingInput struct {
	ChannelID    json.RawMessage `json:"channelId"` // absent: unchanged; null: every public channel
	Name         *string         `json:"name"`
	TriggerWords *[]string       `json:"triggerWords"`
	URL          *string         `json:"url"`
	Enabled      *bool           `json:"enabled"`
}

func (s *service) applyOutgoing(c *core.Ctx, in *outgoingInput, h *outgoingHook) error {
	ctx := c.Context()
	if in.ChannelID != nil {
		if err := json.Unmarshal(in.ChannelID, &h.ChannelID); err != nil {
			return core.Invalid("channelId", "Choose a channel.")
		}
	}
	if in.Name != nil {
		h.Name = strings.TrimSpace(*in.Name)
	}
	if in.TriggerWords != nil {
		h.TriggerWords = []string{}
		for _, w := range *in.TriggerWords {
			if w = strings.ToLower(strings.TrimSpace(w)); w != "" {
				if strings.ContainsAny(w, " \n\t") {
					return core.Invalid("triggerWords", "A trigger word cannot contain spaces.")
				}
				h.TriggerWords = append(h.TriggerWords, w)
			}
		}
	}
	if in.URL != nil {
		u, err := checkURL(*in.URL)
		if err != nil {
			return err
		}
		h.URL = u
	}
	if in.Enabled != nil {
		h.Enabled = *in.Enabled
	}
	switch {
	case h.Name == "" || len(h.Name) > 64:
		return core.Invalid("name", "Enter a name of up to 64 characters.")
	case h.URL == "":
		return core.Invalid("url", "Enter the address to send messages to.")
	case len(h.TriggerWords) > 20:
		return core.Invalid("triggerWords", "Use at most 20 trigger words.")
	}
	if h.ChannelID.IsZero() {
		if len(h.TriggerWords) == 0 {
			return core.Invalid("triggerWords", "Give a trigger word, or choose one channel.")
		}
		if !s.manages(ctx, c.User, h.TeamID) {
			return core.Forbidden("Only a team admin can send every public channel to a webhook. Choose one channel.")
		}
		return nil
	}
	if _, err := s.canHook(ctx, c.User, h.TeamID, h.ChannelID); err != nil {
		return err
	}
	// The person saving the hook chooses where the text goes, so they must be allowed to receive it too.
	for _, who := range []core.ID{c.User.ID, h.CreatorID} {
		ok, err := s.mayReceive(ctx, who, h.ChannelID)
		if err != nil {
			return err
		}
		if !ok {
			return core.Forbidden("A private channel can be sent to a webhook only by one of its admins who is a member.")
		}
	}
	return nil
}

func (s *service) createOutgoing(c *core.Ctx) error {
	team, err := c.ParamID("id")
	if err != nil {
		return err
	}
	if err := s.teamMember(c.Context(), c.User, team); err != nil {
		return err
	}
	var in outgoingInput
	if err := c.Bind(&in); err != nil {
		return err
	}
	h := outgoingHook{ID: core.NewID(), TeamID: team, CreatorID: c.User.ID, Enabled: true, TriggerWords: []string{}}
	if err := s.applyOutgoing(c, &in, &h); err != nil {
		return err
	}
	h.Secret, _ = core.Token("")
	if _, err := s.app.DB.Exec(c.Context(), `INSERT INTO outgoing_webhooks(id,team_id,channel_id,name,trigger_words,url,secret_enc,creator_id,enabled) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		h.ID, h.TeamID, h.ChannelID, h.Name, h.TriggerWords, h.URL, s.app.Seal("outgoing_webhook.secret", h.Secret), h.CreatorID, h.Enabled); err != nil {
		return err
	}
	s.app.Audit(c, "webhook.outgoing.create", "webhook", h.ID.String(), map[string]any{"name": h.Name, "channel": h.ChannelID, "host": hostOf(h.URL)}, "")
	return c.JSON(201, h)
}

func (s *service) loadOutgoing(c *core.Ctx) (*outgoingHook, error) {
	id, err := c.ParamID("id")
	if err != nil {
		return nil, err
	}
	h := &outgoingHook{}
	err = h.scan(s.app.DB.QueryRow(c.Context(), outgoingSelect+`WHERE h.id=$1`, id))
	if core.IsNoRows(err) || (err == nil && h.CreatorID != c.User.ID && !(s.manages(c.Context(), c.User, h.TeamID) && s.canSeeChannel(c.Context(), c.User, h.ChannelID))) {
		return nil, core.NotFound("That webhook")
	}
	return h, err
}

func (s *service) updateOutgoing(c *core.Ctx) error {
	h, err := s.loadOutgoing(c)
	if err != nil {
		return err
	}
	var in outgoingInput
	if err := c.Bind(&in); err != nil {
		return err
	}
	// Switching a hook off is always allowed to whoever can see it.
	if !(in.Enabled != nil && !*in.Enabled && in.URL == nil && in.ChannelID == nil && in.TriggerWords == nil && in.Name == nil) {
		if err := s.applyOutgoing(c, &in, h); err != nil {
			return err
		}
	} else {
		h.Enabled = false
	}
	if _, err := s.app.DB.Exec(c.Context(), `UPDATE outgoing_webhooks SET channel_id=$2,name=$3,trigger_words=$4,url=$5,enabled=$6 WHERE id=$1`, h.ID, h.ChannelID, h.Name, h.TriggerWords, h.URL, h.Enabled); err != nil {
		return err
	}
	s.app.Audit(c, "webhook.outgoing.update", "webhook", h.ID.String(), map[string]any{"name": h.Name, "channel": h.ChannelID, "enabled": h.Enabled, "host": hostOf(h.URL)}, "")
	return c.OK(h)
}

func (s *service) deleteOutgoing(c *core.Ctx) error {
	h, err := s.loadOutgoing(c)
	if err != nil {
		return err
	}
	if _, err := s.app.DB.Exec(c.Context(), `WITH d AS (DELETE FROM webhook_deliveries WHERE webhook_id=$1) DELETE FROM outgoing_webhooks WHERE id=$1`, h.ID); err != nil {
		return err
	}
	s.app.Audit(c, "webhook.outgoing.delete", "webhook", h.ID.String(), map[string]any{"name": h.Name}, "")
	return c.NoContent()
}

func (s *service) testOutgoing(c *core.Ctx) error {
	h, err := s.loadOutgoing(c)
	if err != nil {
		return err
	}
	secret, err := s.app.Open("outgoing_webhook.secret", h.sealed)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{"test": true, "team_id": h.TeamID, "channel_id": h.ChannelID, "user_name": c.User.Username, "text": "Test message from Muster", "trigger_word": ""})
	status, _, err := s.callOut(c.Context(), 10*time.Second, h.URL, secret, "application/json", body)
	msg := failure(status, err)
	if _, err := s.app.DB.Exec(c.Context(), `INSERT INTO webhook_deliveries(webhook_id,payload,attempts,done_at,status,error) VALUES($1,'{"test":true}',1,now(),$2,$3)`, h.ID, nonZero(status), msg); err != nil {
		return err
	}
	h.LastStatus, h.LastError = nonZero(status), msg
	return c.OK(h)
}

func nonZero(n int) *int {
	if n == 0 {
		return nil
	}
	return &n
}

func failure(status int, err error) string {
	switch {
	case err != nil:
		return clip(err.Error(), 300)
	case status < 200 || status > 299:
		return fmt.Sprintf("The receiver answered %d.", status)
	}
	return ""
}

// ───────── delivery

const cursorRow = "webhook-scan:cursor"

type candidate struct {
	seq                  int64
	id, channel, team    core.ID
	body, kind, userKind string
}

// matches returns the trigger word that fired, or false. Words match the first word of the message; a word that
// starts with @ also matches anywhere, which is how bots hear their mentions.
func matches(words []string, body string) (string, bool) {
	if len(words) == 0 {
		return "", true
	}
	fields := strings.Fields(strings.ToLower(body))
	for i, f := range fields {
		for _, w := range words {
			if i == 0 && f == w {
				return w, true
			}
			if strings.HasPrefix(w, "@") && strings.TrimRight(f, ".,:;!?)") == w {
				return w, true
			}
		}
	}
	return "", false
}

// scanOutgoing turns new messages into deliveries. The cursor and the deliveries commit together, so each message
// is queued exactly once. Message sequence numbers are drawn under the event lock, so none can appear behind it.
func (s *service) scanOutgoing(ctx context.Context) error {
	if _, err := s.app.DB.Exec(ctx, `INSERT INTO job_state(name,data) SELECT $1, jsonb_build_object('seq', COALESCE(max(seq),0)) FROM messages ON CONFLICT DO NOTHING`, cursorRow); err != nil {
		return err
	}
	hooks, err := s.queryOutgoing(ctx, `WHERE h.enabled`)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.app.DB, func(tx pgx.Tx) error {
		var cur int64
		err := tx.QueryRow(ctx, `SELECT (data->>'seq')::bigint FROM job_state WHERE name=$1 FOR UPDATE SKIP LOCKED`, cursorRow).Scan(&cur)
		if core.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if len(hooks) == 0 {
			_, err := tx.Exec(ctx, `UPDATE job_state SET data=jsonb_build_object('seq', (SELECT COALESCE(max(seq),$2) FROM messages)) WHERE name=$1`, cursorRow, cur)
			return err
		}
		rows, err := tx.Query(ctx, `SELECT m.seq,m.id,m.channel_id,c.team_id,m.body,m.kind,u.kind,
			m.burn_seconds IS NULL AND m.deleted_at IS NULL FROM messages m JOIN channels c ON c.id=m.channel_id JOIN users u ON u.id=m.user_id WHERE m.seq>$1 ORDER BY m.seq LIMIT 500`, cur)
		if err != nil {
			return err
		}
		var msgs []candidate
		var m candidate
		var ok bool
		if _, err := pgx.ForEachRow(rows, []any{&m.seq, &m.id, &m.channel, &m.team, &m.body, &m.kind, &m.userKind, &ok}, func() error {
			cur = m.seq
			// Bot and webhook messages are skipped, so a hook can never feed itself.
			if ok && m.kind == "user" && m.userKind == "person" && !m.team.IsZero() {
				msgs = append(msgs, m)
			}
			return nil
		}); err != nil {
			return err
		}
		allowed := map[[2]core.ID]bool{}
		for _, m := range msgs {
			for _, h := range hooks {
				if h.TeamID != m.team || (!h.ChannelID.IsZero() && h.ChannelID != m.channel) {
					continue
				}
				word, hit := matches(h.TriggerWords, m.body)
				if !hit {
					continue
				}
				k := [2]core.ID{h.CreatorID, m.channel}
				may, known := allowed[k]
				if !known {
					if may, err = s.mayReceive(ctx, h.CreatorID, m.channel); err != nil {
						return err
					}
					allowed[k] = may
				}
				// A hook for "all channels" means all public ones.
				if may && h.ChannelID.IsZero() {
					var public bool
					if err := tx.QueryRow(ctx, `SELECT kind='public' FROM channels WHERE id=$1`, m.channel).Scan(&public); err != nil {
						return err
					}
					may = public
				}
				if !may {
					continue
				}
				if _, err := tx.Exec(ctx, `INSERT INTO webhook_deliveries(webhook_id,payload) VALUES($1,$2)`, h.ID, delivery{Message: m.id, Trigger: word}); err != nil {
					return err
				}
			}
		}
		_, err = tx.Exec(ctx, `UPDATE job_state SET data=jsonb_build_object('seq', $2::bigint), last_run_at=now() WHERE name=$1`, cursorRow, cur)
		return err
	})
}

type delivery struct {
	Message core.ID `json:"messageId"`
	Trigger string  `json:"trigger"`
}

var backoff = []time.Duration{10 * time.Second, 30 * time.Second, 2 * time.Minute, 10 * time.Minute, time.Hour}

// sendDeliveries leases due rows before sending, so two workers never send the same one.
func (s *service) sendDeliveries(ctx context.Context) error {
	rows, err := s.app.DB.Query(ctx, `UPDATE webhook_deliveries SET run_at=now()+interval '2 minutes', attempts=attempts+1
		WHERE id IN (SELECT id FROM webhook_deliveries WHERE done_at IS NULL AND run_at<=now() ORDER BY run_at,id LIMIT 10 FOR UPDATE SKIP LOCKED)
		RETURNING id,webhook_id,payload,attempts`)
	if err != nil {
		return err
	}
	type due struct {
		id       int64
		hook     core.ID
		p        delivery
		attempts int
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (d due, err error) { err = r.Scan(&d.id, &d.hook, &d.p, &d.attempts); return })
	if err != nil {
		return err
	}
	slices.SortFunc(list, func(a, b due) int { return int(a.id - b.id) })
	for _, d := range list {
		status, errText, retry := s.deliver(ctx, d.id, d.hook, d.p)
		if retry && d.attempts <= len(backoff) {
			_, err = s.app.DB.Exec(ctx, `UPDATE webhook_deliveries SET run_at=now()+make_interval(secs=>$2), status=$3, error=$4 WHERE id=$1`, d.id, backoff[d.attempts-1].Seconds(), nonZero(status), errText)
		} else {
			_, err = s.app.DB.Exec(ctx, `UPDATE webhook_deliveries SET done_at=now(), status=$2, error=$3 WHERE id=$1`, d.id, nonZero(status), errText)
			s.app.Metrics.Inc("muster_webhook_deliveries_total", "ok", strconv.FormatBool(errText == ""))
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type hookReply struct {
	Text         string `json:"text"`
	ResponseType string `json:"response_type"`
}

// deliver sends one message to one hook. Permission is checked again now, not only when it was queued.
func (s *service) deliver(ctx context.Context, id int64, hook core.ID, p delivery) (status int, errText string, retry bool) {
	hooks, err := s.queryOutgoing(ctx, `WHERE h.id=$1 AND h.enabled`, hook)
	if err != nil {
		return 0, "database error", true
	}
	if len(hooks) == 0 {
		return 0, "The webhook was removed or switched off.", false
	}
	h := hooks[0]
	var channel, team, author, root core.ID
	var slug, teamSlug, username, body string
	var at time.Time
	var files []core.ID
	err = s.app.DB.QueryRow(ctx, `SELECT m.channel_id,c.team_id,c.slug,t.slug,m.user_id,u.username,m.body,m.created_at,m.root_id,
		ARRAY(SELECT f.id FROM files f WHERE f.message_id=m.id AND f.deleted_at IS NULL)
		FROM messages m JOIN channels c ON c.id=m.channel_id JOIN teams t ON t.id=c.team_id JOIN users u ON u.id=m.user_id WHERE m.id=$1 AND m.deleted_at IS NULL`, p.Message).
		Scan(&channel, &team, &slug, &teamSlug, &author, &username, &body, &at, &root, &files)
	if core.IsNoRows(err) {
		return 0, "The message was deleted before it could be sent.", false
	}
	if err != nil {
		return 0, "database error", true
	}
	if may, err := s.mayReceive(ctx, h.CreatorID, channel); err != nil {
		return 0, "database error", true
	} else if !may {
		return 0, "Not sent: the webhook's creator can no longer read that channel.", false
	}
	secret, err := s.app.Open("outgoing_webhook.secret", h.sealed)
	if err != nil {
		return 0, "The stored secret cannot be read. Delete this webhook and create it again.", false
	}
	ids := make([]string, len(files))
	for i, f := range files {
		ids[i] = f.String()
	}
	out, _ := json.Marshal(map[string]any{
		"team_id": team, "team_domain": teamSlug, "channel_id": channel, "channel_name": slug, "timestamp": at.UnixMilli(),
		"user_id": author, "user_name": username, "post_id": p.Message, "text": body, "trigger_word": p.Trigger, "file_ids": strings.Join(ids, ",")})
	status, res, err := s.callOut(ctx, 10*time.Second, h.URL, secret, "application/json", out)
	if errText = failure(status, err); errText != "" {
		// A 4xx other than "slow down" will not get better by trying again.
		return status, errText, err != nil || status >= 500 || status == 408 || status == 429
	}
	var r hookReply
	if json.Unmarshal(res, &r) != nil {
		return status, "", false
	}
	var m map[string]any
	json.Unmarshal(res, &m)
	in := parseSlack(m)
	if strings.TrimSpace(in.Text) == "" && len(in.Attachments) == 0 {
		return status, "", false
	}
	if r.ResponseType == "comment" && root.IsZero() {
		root = p.Message
	}
	if err := s.reply(ctx, &h, p.Trigger, channel, root, id, in); err != nil {
		return status, "The reply could not be posted: " + clip(err.Error(), 200), false
	}
	return status, "", false
}

// reply posts as the mentioned bot when the hook's creator owns it, otherwise as the webhook account.
func (s *service) reply(ctx context.Context, h *outgoingHook, trigger string, channel, root core.ID, deliveryID int64, in *incoming) error {
	var bot *core.User
	name := h.Name
	if b, ok := strings.CutPrefix(trigger, "@"); ok {
		u, err := core.ScanUser(s.app.DB.QueryRow(ctx, core.UserSelect+`WHERE u.username=$1 AND u.kind='bot' AND u.owner_id=$2 AND u.deactivated_at IS NULL`, b, h.CreatorID))
		if err == nil {
			bot, name = u, ""
		}
	}
	if bot == nil {
		var err error
		if bot, err = s.systemBot(ctx, "webhooks"); err != nil {
			return err
		}
		if in.Username != "" {
			name = clip(in.Username, 64)
		}
	}
	parts := split(in.Text, maxText)
	for i, text := range parts {
		p := map[string]any{}
		if name != "" {
			p["overrideName"] = name
			if in.IconURL != "" {
				p["overrideIcon"] = in.IconURL
			}
		}
		if i == len(parts)-1 && len(in.Attachments) > 0 {
			p["attachments"] = in.Attachments
		}
		if _, err := s.app.Messages.Post(ctx, bot, core.PostInput{ChannelID: channel, RootID: root, Kind: "bot", Body: text, Props: p, SkipAccess: true,
			ClientID: fmt.Sprintf("webhook-%d-%d", deliveryID, i)}); err != nil {
			return err
		}
	}
	return nil
}
