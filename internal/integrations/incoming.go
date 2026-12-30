package integrations

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"time"

	"idaten/internal/core"

	"github.com/jackc/pgx/v5"
)

type incomingHook struct {
	ID            string     `json:"id"`
	TeamID        core.ID    `json:"teamId"`
	ChannelID     core.ID    `json:"channelId"`
	Name          string     `json:"name"`
	IconURL       string     `json:"iconUrl"`
	LockedChannel bool       `json:"lockedChannel"`
	URL           string     `json:"url"`
	CreatorID     core.ID    `json:"creatorId"`
	LastUsedAt    *time.Time `json:"lastUsedAt"`
	botID         core.ID
}

const incomingCols = `id,team_id,channel_id,name,icon_url,locked_channel,creator_id,last_used_at,bot_id`

func (h *incomingHook) scan(r pgx.Row) error {
	return r.Scan(&h.ID, &h.TeamID, &h.ChannelID, &h.Name, &h.IconURL, &h.LockedChannel, &h.CreatorID, &h.LastUsedAt, &h.botID)
}

// ref names a hook in the audit log without revealing the secret id.
func ref(id string) string {
	s := sha256.Sum256([]byte(id))
	return hex.EncodeToString(s[:6])
}

func (s *service) incomingRoutes() {
	a := s.app
	// The route pattern, never the URL, is what gets logged and measured.
	a.Handle("POST /hooks/{id}", s.receive, core.Public(), core.CrossOrigin(), core.Rate(600))
	a.Handle("GET /api/v1/teams/{id}/webhooks/incoming", s.listIncoming)
	a.Handle("POST /api/v1/teams/{id}/webhooks/incoming", s.createIncoming)
	a.Handle("PATCH /api/v1/webhooks/incoming/{id}", s.updateIncoming)
	a.Handle("DELETE /api/v1/webhooks/incoming/{id}", s.deleteIncoming)
}

// canHook allows team admins, integration managers and admins of the channel. Everyone must be able to read
// the channel, so nobody can attach a hook to a private channel they are not in.
func (s *service) canHook(ctx context.Context, u *core.User, team, channel core.ID) (*core.ChannelAccess, error) {
	x, err := s.app.CanRead(ctx, u, channel)
	if err != nil {
		return nil, err
	}
	if x.Channel.Direct() || x.Channel.TeamID != team {
		return nil, core.Invalid("channelId", "Choose a channel in this team.")
	}
	if !x.CanManage && !s.manages(ctx, u, team) {
		return nil, core.Forbidden("Only a channel or team admin can manage webhooks for this channel.")
	}
	return x, nil
}

func (s *service) listIncoming(c *core.Ctx) error {
	ctx := c.Context()
	team, err := c.ParamID("id")
	if err != nil {
		return err
	}
	if err := s.teamMember(ctx, c.User, team); err != nil {
		return err
	}
	rows, err := s.app.DB.Query(ctx, `SELECT `+incomingCols+` FROM incoming_webhooks WHERE team_id=$1 ORDER BY name,id`, team)
	if err != nil {
		return err
	}
	hooks, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (h incomingHook, err error) { err = h.scan(r); return })
	if err != nil {
		return err
	}
	all := s.manages(ctx, c.User, team)
	items := []incomingHook{}
	for _, h := range hooks {
		x, err := s.app.CanRead(ctx, c.User, h.ChannelID)
		readable := err == nil
		if !all && h.CreatorID != c.User.ID && !(readable && x.CanManage) {
			continue
		}
		if readable {
			h.URL = s.hookURL(h.ID)
		}
		items = append(items, h)
	}
	return c.OK(map[string]any{"items": items, "nextCursor": ""})
}

func (s *service) hookURL(id string) string { return s.app.Cfg.PublicURL.String() + "/hooks/" + id }

type incomingInput struct {
	ChannelID     *core.ID `json:"channelId"`
	Name          *string  `json:"name"`
	IconURL       *string  `json:"iconUrl"`
	LockedChannel *bool    `json:"lockedChannel"`
}

func (in *incomingInput) apply(h *incomingHook) error {
	if in.ChannelID != nil {
		h.ChannelID = *in.ChannelID
	}
	if in.Name != nil {
		h.Name = strings.TrimSpace(*in.Name)
	}
	if in.IconURL != nil {
		h.IconURL = strings.TrimSpace(*in.IconURL)
	}
	if in.LockedChannel != nil {
		h.LockedChannel = *in.LockedChannel
	}
	if h.Name == "" || len(h.Name) > 64 {
		return core.Invalid("name", "Enter a name of up to 64 characters.")
	}
	if h.IconURL != "" && webURL(h.IconURL) == "" && !strings.HasPrefix(h.IconURL, "/") {
		return core.Invalid("iconUrl", "Enter an http or https address, or leave it empty.")
	}
	return nil
}

func (s *service) createIncoming(c *core.Ctx) error {
	ctx := c.Context()
	team, err := c.ParamID("id")
	if err != nil {
		return err
	}
	var in incomingInput
	if err := c.Bind(&in); err != nil {
		return err
	}
	h := incomingHook{TeamID: team, LockedChannel: true, CreatorID: c.User.ID}
	if err := in.apply(&h); err != nil {
		return err
	}
	if _, err := s.canHook(ctx, c.User, team, h.ChannelID); err != nil {
		return err
	}
	bot, err := s.systemBot(ctx, "webhooks")
	if err != nil {
		return err
	}
	b := make([]byte, 16) // 128 bits; every id has the same length, so none is a prefix of another
	rand.Read(b)
	h.ID, h.botID = base64.RawURLEncoding.EncodeToString(b), bot.ID
	if _, err := s.app.DB.Exec(ctx, `INSERT INTO incoming_webhooks(id,team_id,channel_id,name,icon_url,locked_channel,creator_id,bot_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`,
		h.ID, h.TeamID, h.ChannelID, h.Name, h.IconURL, h.LockedChannel, h.CreatorID, h.botID); err != nil {
		return err
	}
	s.app.Audit(c, "webhook.incoming.create", "webhook", ref(h.ID), map[string]any{"name": h.Name, "channel": h.ChannelID}, "")
	h.URL = s.hookURL(h.ID)
	return c.JSON(201, h)
}

// loadIncoming finds a hook the caller may manage.
func (s *service) loadIncoming(c *core.Ctx) (*incomingHook, error) {
	h := &incomingHook{}
	err := h.scan(s.app.DB.QueryRow(c.Context(), `SELECT `+incomingCols+` FROM incoming_webhooks WHERE id=$1`, c.Param("id")))
	if core.IsNoRows(err) {
		return nil, core.NotFound("That webhook")
	}
	if err != nil {
		return nil, err
	}
	if h.CreatorID == c.User.ID || s.manages(c.Context(), c.User, h.TeamID) {
		return h, nil
	}
	if x, err := s.app.CanRead(c.Context(), c.User, h.ChannelID); err == nil && x.CanManage {
		return h, nil
	}
	return nil, core.NotFound("That webhook")
}

func (s *service) updateIncoming(c *core.Ctx) error {
	h, err := s.loadIncoming(c)
	if err != nil {
		return err
	}
	var in incomingInput
	if err := c.Bind(&in); err != nil {
		return err
	}
	if err := in.apply(h); err != nil {
		return err
	}
	// Checked even when the channel is unchanged: a creator who lost access keeps no control.
	if _, err := s.canHook(c.Context(), c.User, h.TeamID, h.ChannelID); err != nil {
		return err
	}
	if _, err := s.app.DB.Exec(c.Context(), `UPDATE incoming_webhooks SET channel_id=$2,name=$3,icon_url=$4,locked_channel=$5 WHERE id=$1`, h.ID, h.ChannelID, h.Name, h.IconURL, h.LockedChannel); err != nil {
		return err
	}
	s.app.Audit(c, "webhook.incoming.update", "webhook", ref(h.ID), map[string]any{"name": h.Name, "channel": h.ChannelID}, "")
	h.URL = s.hookURL(h.ID)
	return c.OK(h)
}

func (s *service) deleteIncoming(c *core.Ctx) error {
	h, err := s.loadIncoming(c)
	if err != nil {
		return err
	}
	if _, err := s.app.DB.Exec(c.Context(), `WITH a AS (DELETE FROM webhook_alerts WHERE webhook_id=$1) DELETE FROM incoming_webhooks WHERE id=$1`, h.ID); err != nil {
		return err
	}
	s.app.Audit(c, "webhook.incoming.delete", "webhook", ref(h.ID), map[string]any{"name": h.Name}, "")
	return c.NoContent()
}

// ───────── receiving

func (s *service) receive(c *core.Ctx) error {
	ctx := c.Context()
	h := &incomingHook{}
	err := h.scan(s.app.DB.QueryRow(ctx, `SELECT `+incomingCols+` FROM incoming_webhooks WHERE id=$1`, c.Param("id")))
	if core.IsNoRows(err) {
		return core.NotFound("That webhook")
	}
	if err != nil {
		return err
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.W, c.R.Body, 4<<20))
	if err != nil {
		return &core.Error{Status: 413, Code: "too_large", Msg: "The payload is larger than 4 MB."}
	}
	ct := c.R.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		c.R.Body = io.NopCloser(strings.NewReader(string(body)))
		if err := c.R.ParseMultipartForm(4 << 20); err != nil {
			return core.BadRequest("The form could not be read.")
		}
		body = []byte(c.R.PostFormValue("payload"))
	}
	in, err := parsePayload(ct, body)
	if err != nil {
		return core.BadRequest("%s", err.Error())
	}
	in.Text = clip(in.Text, 10*maxText) // ten messages from one request is plenty
	channel, err := s.target(ctx, h, in.Channel)
	if err != nil {
		return err
	}
	bot, err := s.app.UserByID(ctx, h.botID)
	if err != nil {
		return err
	}
	select {
	case s.hook <- struct{}{}:
		defer func() { <-s.hook }()
	case <-ctx.Done():
		return ctx.Err()
	}
	// Finish posting even if the sender gives up, so a retry does not find half a message.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if in.Key == "" {
		_, err = s.postHook(ctx, bot, h, channel, in)
	} else {
		err = s.postAlert(ctx, bot, h, channel, in)
	}
	if err != nil {
		return err
	}
	if _, err := s.app.DB.Exec(ctx, `UPDATE incoming_webhooks SET last_used_at=now() WHERE id=$1 AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute')`, h.ID); err != nil {
		return err
	}
	c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, err = io.WriteString(c.W, "ok")
	return err
}

// target resolves where a payload goes. An override works only on an unlocked hook, and only to a public channel
// of the team or a private channel the hook's creator is in.
func (s *service) target(ctx context.Context, h *incomingHook, override string) (core.ID, error) {
	id := h.ChannelID
	override = strings.TrimSpace(override)
	if override != "" && !h.LockedChannel {
		if strings.HasPrefix(override, "@") {
			return id, core.BadRequest("Webhooks cannot send direct messages. Give a channel name.")
		}
		var err error
		if id, err = core.ParseID(override); err != nil {
			err = s.app.DB.QueryRow(ctx, `SELECT id FROM channels WHERE team_id=$1 AND slug=lower($2)`, h.TeamID, strings.TrimPrefix(override, "#")).Scan(&id)
			if core.IsNoRows(err) {
				return id, core.NotFound("That channel")
			}
			if err != nil {
				return id, err
			}
		}
	}
	var kind string
	var archived, member, active bool
	var team core.ID
	err := s.app.DB.QueryRow(ctx, `SELECT c.kind, c.team_id, c.archived_at IS NOT NULL,
		EXISTS(SELECT 1 FROM channel_members m WHERE m.channel_id=c.id AND m.user_id=$2),
		EXISTS(SELECT 1 FROM users u WHERE u.id=$2 AND u.deactivated_at IS NULL) FROM channels c WHERE c.id=$1`, id, h.CreatorID).Scan(&kind, &team, &archived, &member, &active)
	if core.IsNoRows(err) || (err == nil && team != h.TeamID) {
		return id, core.NotFound("That channel")
	}
	if err != nil {
		return id, err
	}
	// In its own channel a hook outlives its creator's membership: it only writes, and alerts must not stop because
	// somebody changed teams. Channel admins can see and delete it. Any other private channel needs the creator inside.
	if kind == "private" && !member && id != h.ChannelID {
		return id, core.Forbidden("The person who set up this webhook is no longer in that private channel. Create a new webhook.")
	}
	if id != h.ChannelID && kind != "public" && !(member && active) {
		return id, core.NotFound("That channel")
	}
	if archived {
		return id, core.Forbidden("That channel is archived.")
	}
	return id, nil
}

func (h *incomingHook) props(in *incoming) map[string]any {
	name, icon := h.Name, h.IconURL
	if in.Username != "" {
		name = clip(in.Username, 64)
	}
	if in.IconURL != "" {
		icon = in.IconURL
	}
	p := map[string]any{"overrideName": name}
	if icon != "" {
		p["overrideIcon"] = icon
	}
	return p
}

// postHook writes a payload as one message, or several when the text is long, and returns the last.
func (s *service) postHook(ctx context.Context, bot *core.User, h *incomingHook, channel core.ID, in *incoming) (*core.Message, error) {
	parts := split(in.Text, maxText)
	var m *core.Message
	for i, text := range parts {
		p := h.props(in)
		post := core.PostInput{ChannelID: channel, Kind: "bot", Body: text, Props: p, SkipAccess: true}
		if i == 0 {
			post.Priority, post.AckRequested, post.Persistent = in.Priority, in.RequestedAck, in.Persistent
		}
		post.Body = strings.ToValidUTF8(strings.ReplaceAll(post.Body, "\x00", ""), "?")
		if i == len(parts)-1 && len(in.Attachments) > 0 {
			p["attachments"] = in.Attachments
		}
		var err error
		m, err = s.app.Messages.Post(ctx, bot, post)
		var refused *core.Error
		if post.Persistent && asError(err, &refused) && refused.Fields["persistent"] != "" {
			// Nobody in the channel is named, so there is no one to keep reminding. Deliver it anyway.
			post.Persistent = false
			m, err = s.app.Messages.Post(ctx, bot, post)
		}
		if err != nil {
			return nil, err
		}
	}
	return m, nil
}

// postAlert edits the message already posted for this alert group, or posts one. The advisory lock makes two pods
// receiving the same group take turns.
func (s *service) postAlert(ctx context.Context, bot *core.User, h *incomingHook, channel core.ID, in *incoming) error {
	return pgx.BeginFunc(ctx, s.app.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(727276, hashtext($1))`, h.ID+channel.String()+in.Key); err != nil {
			return err
		}
		var msg core.ID
		var count int
		err := tx.QueryRow(ctx, `SELECT w.message_id,w.count FROM webhook_alerts w JOIN messages m ON m.id=w.message_id AND m.deleted_at IS NULL
			WHERE w.webhook_id=$1 AND w.channel_id=$2 AND w.key=$3`, h.ID, channel, in.Key).Scan(&msg, &count)
		switch {
		case core.IsNoRows(err):
			m, err := s.postHook(ctx, bot, h, channel, in)
			if err != nil || in.Resolved {
				return err
			}
			if _, err = tx.Exec(ctx, `INSERT INTO webhook_alerts(webhook_id,channel_id,key,message_id) VALUES($1,$2,$3,$4)
				ON CONFLICT (webhook_id,channel_id,key) DO UPDATE SET message_id=$4,count=1,updated_at=now()`, h.ID, channel, in.Key, m.ID); err != nil || !in.Firing {
				return err
			}
			return s.startAlert(ctx, &core.Tx{Tx: tx}, m.ID, channel)
		case err != nil:
			return err
		}
		at := in.Attachments
		if strings.HasPrefix(in.Key, "flux:") {
			if in.Resolved {
				at[0].Title = "Recovered: " + at[0].Title
			} else {
				count++
				at[0].Fields = append(at[0].Fields, field{"Failures", itoa(count), true})
			}
		}
		// The message, the alert's state and what is tracked change together. The publication lock comes first, as it
		// does when somebody takes the alert, so the two cannot deadlock.
		t := &core.Tx{Tx: tx}
		if err := t.LockOrder(ctx); err != nil {
			return err
		}
		if err := s.messages().UpdatePropsTx(ctx, t, msg, map[string]any{"attachments": at}); err != nil {
			return err
		}
		if in.Resolved {
			if err := s.resolveAlert(ctx, t, msg); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `DELETE FROM webhook_alerts WHERE webhook_id=$1 AND channel_id=$2 AND key=$3`, h.ID, channel, in.Key)
			return err
		}
		if in.Firing {
			if err := s.startAlert(ctx, t, msg, channel); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE webhook_alerts SET count=$4,updated_at=now() WHERE webhook_id=$1 AND channel_id=$2 AND key=$3`, h.ID, channel, in.Key, count)
		return err
	})
}
