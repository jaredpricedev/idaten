// Posting, editing and deleting: the one path every message takes, whoever sends it.
package chat

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"idaten/internal/core"

	"github.com/jackc/pgx/v5"
)

const (
	maxBody    = 16000
	maxFiles   = 20
	persistGap = 5 * time.Minute
)

type siteSettings struct {
	EditWindowSeconds   int  `json:"editWindowSeconds"`
	AllowBurnOnRead     bool `json:"allowBurnOnRead"`
	ChannelMentionLimit int  `json:"channelMentionLimit"`
}

type messages struct{ app *core.App }

func (s *messages) site(ctx context.Context) (siteSettings, error) {
	v := siteSettings{EditWindowSeconds: -1, AllowBurnOnRead: true, ChannelMentionLimit: 250}
	err := s.app.Setting(ctx, "site", &v)
	if v.ChannelMentionLimit <= 0 {
		v.ChannelMentionLimit = 250
	}
	return v, err
}

// recipient is a channel member a new message concerns.
type recipient struct {
	id          core.ID
	reason      string // "" = not addressed to them; they asked to hear everything
	push, email bool
	held        string // why nobody was alerted, in words for the notification log
	muted       bool
	follows     bool // already counts as a follower of the thread
}

type audience struct {
	list       []recipient
	suppressed map[string]any // set when @channel or @here reached more people than allowed
}

var reasonRank = map[string]int{"direct": 6, "dm": 5, "group": 4, "thread": 3, "keyword": 2, "here": 1, "channel": 1}

// resolve works out who a message is for. Only members of the channel who still satisfy its access rule are ever
// returned, never the author. It runs before the event lock is taken and uses a fixed number of queries.
func (s *messages) resolve(ctx context.Context, ch *core.Channel, author core.ID, root *core.Message, body string) (*audience, error) {
	text := stripCode(body)
	p := parseMentions(text)
	lower := strings.ToLower(text)
	out := &audience{}
	wide, here := p.channel || p.all, p.hereOnly
	if (wide || here) && !ch.Direct() {
		cfg, err := s.site(ctx)
		if err != nil {
			return nil, err
		}
		var n int
		if err := s.app.DB.QueryRow(ctx, `SELECT count(*) FROM channel_members WHERE channel_id=$1`, ch.ID).Scan(&n); err != nil {
			return nil, err
		}
		if n > cfg.ChannelMentionLimit {
			out.suppressed = map[string]any{"limit": cfg.ChannelMentionLimit, "members": n}
			wide, here = false, false
		}
	}
	groupHit := map[core.ID]bool{}
	if len(p.names) > 0 && !ch.Direct() {
		rows, err := s.app.DB.Query(ctx, `SELECT DISTINCT gm.user_id FROM groups g JOIN group_members gm ON gm.group_id=g.id
			JOIN channel_members cm ON cm.user_id=gm.user_id AND cm.channel_id=$2 WHERE g.mentionable AND g.name=ANY($1)`, p.names, ch.ID)
		if err != nil {
			return nil, err
		}
		var id core.ID
		if _, err := pgx.ForEachRow(rows, []any{&id}, func() error { groupHit[id] = true; return nil }); err != nil {
			return nil, err
		}
	}
	// Followers of a thread: the rows, plus (before anyone has a row) the root's author and the people it mentioned.
	followers := map[core.ID]bool{}
	if root != nil {
		rows, err := s.app.DB.Query(ctx, `SELECT user_id,following FROM threads_followed WHERE root_id=$1
			UNION ALL SELECT u, true FROM (SELECT $2::uuid u UNION SELECT user_id FROM mentions WHERE message_id=$1 AND reason IN ('direct','group','dm')) x
			WHERE NOT EXISTS(SELECT 1 FROM threads_followed f WHERE f.root_id=$1 AND f.user_id=x.u)`, root.ID, root.UserID)
		if err != nil {
			return nil, err
		}
		var id core.ID
		var following bool
		if _, err := pgx.ForEachRow(rows, []any{&id, &following}, func() error {
			if following {
				followers[id] = true
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	groupIDs := slices.Collect(maps.Keys(groupHit))
	followIDs := slices.Collect(maps.Keys(followers))
	rows, err := s.app.DB.Query(ctx, `SELECT u.id,u.username,u.attributes,cm.notify,cm.muted,u.prefs->'keywords',COALESCE(u.prefs->>'notifyPush',''),COALESCE(u.prefs->>'notifyEmail',''),
		u.manual_status='dnd' AND (u.status_until IS NULL OR u.status_until>now()), CASE WHEN $3 THEN (`+core.PresenceCase+`)<>'offline' ELSE false END
		FROM channel_members cm JOIN users u ON u.id=cm.user_id
		WHERE cm.channel_id=$1 AND cm.user_id<>$2 AND u.deactivated_at IS NULL AND ($4 OR u.username=ANY($5) OR u.id=ANY($6) OR u.id=ANY($7)
			OR cm.notify='all' OR (cm.notify='default' AND u.prefs->>'notifyPush'='all') OR (jsonb_typeof(u.prefs->'keywords')='array' AND u.prefs->'keywords'<>'[]'))`,
		ch.ID, author, here, ch.Direct() || wide || here, p.names, groupIDs, followIDs)
	if err != nil {
		return nil, err
	}
	var (
		id                                    core.ID
		username, notify, pushPref, emailPref string
		attrs                                 map[string][]string
		muted, dnd, present                   bool
		rawKeywords                           json.RawMessage
	)
	_, err = pgx.ForEachRow(rows, []any{&id, &username, &attrs, &notify, &muted, &rawKeywords, &pushPref, &emailPref, &dnd, &present}, func() error {
		defer func() { attrs, rawKeywords = nil, nil }()
		if !ch.Policy.Allows(attrs) {
			return nil
		}
		r := recipient{id: id, muted: muted, follows: followers[id]}
		set := func(reason string) {
			if reasonRank[reason] > reasonRank[r.reason] {
				r.reason = reason
			}
		}
		if slices.Contains(p.names, username) {
			set("direct")
		}
		if ch.Direct() {
			set("dm")
		}
		if groupHit[id] {
			set("group")
		}
		if followers[id] {
			set("thread")
		}
		var words []string
		json.Unmarshal(rawKeywords, &words)  // a malformed preference matches nothing
		words = words[:min(len(words), 100)] // the author pays for every reader's list
		if slices.ContainsFunc(words, func(w string) bool { return hasWord(lower, w) }) {
			set("keyword")
		}
		if !ch.Direct() {
			if here && present {
				set("here")
			}
			if wide {
				set("channel")
			}
		}
		if pushPref == "" {
			pushPref = "mentions"
		}
		level := notify
		if level == "default" {
			level = pushPref
		}
		if !muted && !dnd && level != "none" {
			r.push = pushPref != "none" && (r.reason != "" || level == "all" && root == nil)
			r.email = r.reason != "" && (emailPref == "immediate" || emailPref == "hourly")
		}
		if r.reason != "" && !r.push {
			switch {
			case muted:
				r.held = "Not sent: you muted this channel"
			case dnd:
				r.held = "Not sent: your status was Do not disturb"
			case level == "none" && notify != "default":
				r.held = "Not sent: notifications are off for this channel"
			default:
				r.held = "Not sent: push notifications are off in your settings"
			}
		}
		if r.reason != "" || r.push {
			out.list = append(out.list, r)
		}
		return nil
	})
	return out, err
}

// byClientID finds what a retried send already created.
func byClientID(ctx context.Context, q msgQuerier, user core.ID, clientID string) (*core.Message, error) {
	ms, err := queryMsgs(ctx, q, `SELECT `+msgCols+` FROM messages m WHERE m.user_id=$1 AND m.client_id=$2`, user, clientID)
	if err != nil || len(ms) == 0 {
		return nil, err
	}
	return ms[0], hydrate(ctx, q, user, ms)
}

func checkBody(body string) error {
	if utf8.RuneCountInString(body) > maxBody {
		return core.Invalid("body", "A message can be at most 16,000 characters. Split it, or attach it as a file.")
	}
	if strings.ContainsRune(body, 0) || !utf8.ValidString(body) {
		return core.Invalid("body", "The message contains bytes that are not text. Attach it as a file instead.")
	}
	return nil
}

var errDuplicate = errors.New("duplicate client id")

// Post validates, stores and announces a message.
func (s *messages) Post(ctx context.Context, author *core.User, in core.PostInput) (*core.Message, error) {
	if !in.SkipAccess {
		x, err := s.app.CanPost(ctx, author, in.ChannelID)
		if err != nil {
			return nil, err
		}
		return s.postTo(ctx, author, &x.Channel, in)
	}
	ch := &core.Channel{}
	err := s.app.DB.QueryRow(ctx, `SELECT `+core.ChannelCols+` FROM channels c WHERE c.id=$1`, in.ChannelID).Scan(ch.Dest()...)
	if core.IsNoRows(err) {
		return nil, core.NotFound("That channel")
	}
	if err != nil {
		return nil, err
	}
	return s.postTo(ctx, author, ch, in)
}

// postTo is Post for a channel the caller has already checked.
func (s *messages) postTo(ctx context.Context, author *core.User, ch *core.Channel, in core.PostInput) (*core.Message, error) {
	app := s.app
	if in.Kind == "" {
		in.Kind = "user"
		if author.Kind == "bot" {
			in.Kind = "bot"
		}
	}
	if len(in.ClientID) > 200 {
		return nil, core.Invalid("clientId", "The client id is longer than 200 characters.")
	}
	if err := checkBody(in.Body); err != nil {
		return nil, err
	}
	var files []core.ID
	for _, f := range in.FileIDs {
		if !slices.Contains(files, f) {
			files = append(files, f)
		}
	}
	if len(files) > maxFiles {
		return nil, core.Invalid("fileIds", "A message can carry at most 20 files.")
	}
	person, note := in.Kind == "user" || in.Kind == "bot", in.Kind == "system"
	if person && strings.TrimSpace(in.Body) == "" && len(files) == 0 && in.Props["attachments"] == nil {
		return nil, core.Invalid("body", "Write a message or attach a file.")
	}
	if in.Priority != "" && in.Priority != "important" && in.Priority != "urgent" {
		return nil, core.Invalid("priority", `Priority is "important", "urgent" or empty.`)
	}
	if in.Persistent {
		if in.Priority != "urgent" {
			return nil, core.Invalid("persistent", "Only urgent messages can keep notifying. Set the priority to urgent.")
		}
		in.AckRequested = true
	}
	if in.BurnSeconds != nil {
		cfg, err := s.site(ctx)
		if err != nil {
			return nil, err
		}
		if !cfg.AllowBurnOnRead {
			return nil, core.Forbidden("Messages that disappear after reading are turned off on this server.")
		}
		if *in.BurnSeconds < 5 || *in.BurnSeconds > 86400 {
			return nil, core.Invalid("burnSeconds", "Choose a burn timer between 5 seconds and 24 hours.")
		}
		if in.Props["attachments"] != nil {
			return nil, core.Invalid("burnSeconds", "A message that disappears after reading cannot carry attachments in its properties.")
		}
	}

	var root *core.Message
	if !in.RootID.IsZero() {
		ms, err := queryMsgs(ctx, app.DB, `SELECT `+msgCols+` FROM messages m WHERE m.id=$1 AND m.channel_id=$2 AND m.root_id IS NULL`, in.RootID, ch.ID)
		if err != nil {
			return nil, err
		}
		if len(ms) == 0 {
			return nil, core.Invalid("rootId", "The thread you are replying to is not in this channel.")
		}
		root = ms[0]
	} else {
		in.Broadcast = false
	}

	who := &audience{}
	if !in.Silent {
		var err error
		if who, err = s.resolve(ctx, ch, author.ID, root, in.Body); err != nil {
			return nil, err
		}
	}
	if in.Persistent && !slices.ContainsFunc(who.list, func(r recipient) bool { return r.reason == "direct" || r.reason == "dm" }) {
		return nil, core.Invalid("persistent", "Mention at least one person in this channel to keep notifying them.")
	}

	props := maps.Clone(in.Props)
	if props == nil {
		props = map[string]any{}
	}
	delete(props, "jiraKeys")
	var keys []string
	if app.Cfg.Jira.URL != "" && in.BurnSeconds == nil && in.Kind != "system" {
		if keys = jiraKeys(stripCode(in.Body)); len(keys) > 0 {
			props["jiraKeys"] = keys
		}
	}
	if in.Broadcast {
		props["broadcast"] = true
	} else {
		delete(props, "broadcast")
	}
	if who.suppressed != nil {
		props["mentionsSuppressed"] = who.suppressed
	}

	if err := checkProps(props); err != nil {
		return nil, err
	}

	wire, err := app.WireUsers(ctx, author.ID)
	if err != nil {
		return nil, err
	}
	if len(wire) == 0 {
		return nil, core.NotFound("That person")
	}
	attached := []core.File{}
	if len(files) > 0 {
		rows, err := app.DB.Query(ctx, `SELECT id,name,mime,size,width,height,has_thumb FROM files WHERE id=ANY($1) ORDER BY created_at,id`, files)
		if err != nil {
			return nil, err
		}
		if attached, err = pgx.CollectRows(rows, pgx.RowToStructByPos[core.File]); err != nil {
			return nil, err
		}
	}
	rawProps, err := json.Marshal(props)
	if err != nil {
		return nil, err
	}
	channelName := ch.Name
	if ch.Direct() {
		channelName = ""
	}

	msg := &core.Message{ID: core.NewID(), ChannelID: ch.ID, UserID: author.ID, RootID: in.RootID, Kind: in.Kind, Body: in.Body, Props: rawProps, Priority: in.Priority,
		AckRequested: in.AckRequested, Persistent: in.Persistent, BurnSeconds: in.BurnSeconds, Files: attached}
	if in.ClientID != "" {
		msg.ClientID = &in.ClientID
	}
	*msg = msg.WithSlices()
	err = app.Tx(ctx, func(tx *core.Tx) error {
		// Two trips to the database while everyone else who posts is waiting: one takes the lock and the message's place in
		// the order, the other writes everything. Publishes are serial under the lock, so a concurrent retry sees the first
		// send here.
		var exists bool
		if err := tx.LockOrderThen(ctx, `SELECT $2::text IS NOT NULL AND EXISTS(SELECT 1 FROM messages WHERE user_id=$1 AND client_id=$2), nextval('message_seq'), clock_timestamp()`,
			[]any{author.ID, msg.ClientID}, &exists, &msg.Seq, &msg.CreatedAt); err != nil {
			return err
		}
		if exists {
			return errDuplicate
		}
		id, w := msg.ID, tx.Writes()
		if in.BurnSeconds != nil {
			until := msg.CreatedAt.Add(7 * 24 * time.Hour)
			msg.ExpiresAt = &until
		}
		w.Exec(ctx, `INSERT INTO messages(id,seq,channel_id,user_id,root_id,kind,body,props,priority,ack_requested,persistent,burn_seconds,expires_at,client_id,created_at)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`,
			id, msg.Seq, ch.ID, author.ID, in.RootID, in.Kind, in.Body, msg.Props, in.Priority, in.AckRequested, in.Persistent, in.BurnSeconds, msg.ExpiresAt, msg.ClientID, msg.CreatedAt)
		if len(files) > 0 {
			w.Need(int64(len(files)), core.Invalid("fileIds", "One of the files cannot be attached. Upload it again."),
				`UPDATE files SET message_id=$1,channel_id=$2 WHERE id=ANY($3) AND user_id=$4 AND message_id IS NULL AND purpose='message' AND deleted_at IS NULL`, id, ch.ID, files, author.ID)
		}
		top := root == nil || in.Broadcast
		w.Exec(ctx, `UPDATE channels SET last_seq=$2,last_message_at=$3 WHERE id=$1`, ch.ID, msg.Seq, msg.CreatedAt)
		if root != nil {
			// The conversation may have been moved since it was looked up. A note Idaten leaves is not a reply.
			sql, args := `UPDATE messages SET reply_count=reply_count+1,last_reply_at=$3,last_reply_seq=$4 WHERE id=$1 AND channel_id=$2 AND root_id IS NULL`, []any{root.ID, ch.ID, msg.CreatedAt, msg.Seq}
			if note {
				sql, args = `SELECT 1 FROM messages WHERE id=$1 AND channel_id=$2 AND root_id IS NULL`, args[:2]
			}
			w.Need(1, core.Conflict("This conversation was moved while you were writing. Open it in its new place and send it there."), sql, args...)
		}

		var ids, badge, followers []core.ID
		var reasons []string
		for _, r := range who.list {
			if r.reason == "" {
				continue
			}
			ids, reasons = append(ids, r.id), append(reasons, r.reason)
			if top && r.reason != "thread" && !(r.muted && (r.reason == "channel" || r.reason == "here")) {
				badge = append(badge, r.id)
			}
			switch r.reason {
			case "direct", "group", "dm", "keyword":
				followers = append(followers, r.id)
			}
		}
		if len(ids) > 0 {
			w.Exec(ctx, `INSERT INTO mentions(message_id,user_id,reason,seq) SELECT $1,u,r,$2 FROM unnest($3::uuid[],$4::text[]) x(u,r) ON CONFLICT DO NOTHING`, id, msg.Seq, ids, reasons)
		}
		if len(badge) > 0 {
			w.Exec(ctx, `UPDATE channel_members SET mention_count=mention_count+1 WHERE channel_id=$1 AND user_id=ANY($2)`, ch.ID, badge)
		}
		if root != nil && !note {
			if err := followThread(ctx, w, root, msg, author.ID, followers); err != nil {
				return err
			}
		}
		// Cancel only future follow-ups, keeping the underlying bookmarks. A DM
		// can also be answered inline. The normal message.new event is enough
		// to refresh Saved for viewers who still have access to the conversation.
		if person && (root != nil || ch.Kind == "dm") {
			target := in.RootID
			if root == nil {
				target = ch.ID
			}
			w.Exec(ctx, `UPDATE saved_messages SET remind_at=NULL,reply_target=NULL
				WHERE (reply_target=$1 OR (reply_target=$2 AND message_id=$1)) AND user_id<>$3 AND remind_at>$4`,
				target, ch.ID, author.ID, msg.CreatedAt)
		}
		// Posting marks the channel (or, for a reply, the thread) read for the author.
		if top && person {
			w.Exec(ctx, `UPDATE channel_members SET last_read_seq=$3,mention_count=0,hidden=false WHERE channel_id=$1 AND user_id=$2`, ch.ID, author.ID, msg.Seq)
			w.Exec(ctx, `UPDATE mentions n SET done_at=now() FROM messages m WHERE n.user_id=$1 AND n.done_at IS NULL AND m.id=n.message_id AND m.channel_id=$2 AND (m.root_id IS NULL OR m.props ? 'broadcast')`, author.ID, ch.ID)
		} else if root != nil {
			w.Exec(ctx, `UPDATE mentions n SET done_at=now() FROM messages m WHERE n.user_id=$1 AND n.done_at IS NULL AND m.id=n.message_id AND (m.id=$2 OR m.root_id=$2)`, author.ID, root.ID)
		}
		if len(keys) > 0 {
			w.Exec(ctx, `INSERT INTO jira_links(issue_key,message_id,channel_id) SELECT k,$2,$3 FROM unnest($1::text[]) k ON CONFLICT DO NOTHING`, keys, id, ch.ID)
		}
		// A new message reopens a closed direct message.
		if ch.Direct() {
			w.Exec(ctx, `WITH o AS (UPDATE channel_members SET hidden=false WHERE channel_id=$1 AND hidden RETURNING user_id)
				INSERT INTO events(type,audience,target,data) SELECT 'membership.changed','user',user_id,jsonb_build_object('channelId',$1::uuid,'joined',true) FROM o`, ch.ID)
		}
		public := []core.ID{} // keyword matches and followers are private to each person
		for i, r := range reasons {
			if r != "keyword" && r != "thread" {
				public = append(public, ids[i])
			}
		}
		w.Emit(core.ToChannel(ch.ID), "message.new", map[string]any{"message": msg.Redacted().WithSlices(), "mentions": public, "user": wire[0]})
		if len(ids) > 0 {
			w.Exec(ctx, `INSERT INTO events(type,audience,target,data)
				SELECT t.type,'user',x.u, CASE WHEN t.type='mention' THEN jsonb_build_object('messageId',$3::uuid,'channelId',$4::uuid,'reason',x.r) ELSE '{}'::jsonb END
				FROM unnest($1::uuid[],$2::text[]) x(u,r), (VALUES ('mention'),('catchup.changed')) t(type)`, ids, reasons, id, ch.ID)
		}
		if root != nil && !note {
			if err := emitThreadUpdated(ctx, w, ch.ID, root.ID); err != nil {
				return err
			}
		}
		if err := queueNotifications(ctx, w, msg, channelName, author.Name(), who.list); err != nil {
			return err
		}
		return w.Send(ctx)
	})
	if errors.Is(err, errDuplicate) {
		return byClientID(ctx, app.DB, author.ID, in.ClientID)
	}
	if err != nil {
		return nil, err
	}
	app.Metrics.Inc("idaten_messages_posted_total")
	return msg, nil
}

// followThread keeps threads_followed in step with a new reply.
func followThread(ctx context.Context, tx core.Execer, root, reply *core.Message, author core.ID, mentioned []core.ID) error {
	// First reply: the root's author and the people it mentioned start following, with every reply unread.
	if _, err := tx.Exec(ctx, `INSERT INTO threads_followed(root_id,user_id,last_read_seq)
		SELECT $1::uuid,x.u,$3::bigint FROM (SELECT $4::uuid u UNION SELECT user_id FROM mentions WHERE message_id=$1 AND reason IN ('direct','group','dm')) x
		JOIN channel_members cm ON cm.channel_id=$2 AND cm.user_id=x.u ON CONFLICT DO NOTHING`, root.ID, root.ChannelID, root.Seq, root.UserID); err != nil {
		return err
	}
	if len(mentioned) > 0 {
		if _, err := tx.Exec(ctx, `INSERT INTO threads_followed AS f(root_id,user_id,last_read_seq,mention_count) SELECT $1,u,$2,1 FROM unnest($3::uuid[]) u
			ON CONFLICT (root_id,user_id) DO UPDATE SET following=true, mention_count=f.mention_count+1`, root.ID, reply.Seq-1, mentioned); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `INSERT INTO threads_followed AS f(root_id,user_id,last_read_seq,following)
		SELECT $1,u.id,$3,COALESCE(u.prefs->>'threadFollowOnReply','true')<>'false' FROM users u JOIN channel_members cm ON cm.user_id=u.id AND cm.channel_id=$4 WHERE u.id=$2
		ON CONFLICT (root_id,user_id) DO UPDATE SET last_read_seq=$3, mention_count=0, following=f.following OR EXCLUDED.following`, root.ID, author, reply.Seq, root.ChannelID)
	return err
}

func emitThreadUpdated(ctx context.Context, tx core.Execer, channel, root core.ID) error {
	_, err := tx.Exec(ctx, `WITH e AS (INSERT INTO events(type,audience,target,data) SELECT 'thread.updated','channel',$1::uuid,
		jsonb_build_object('rootId',m.id,'channelId',$1::uuid,'replyCount',m.reply_count,'lastReplyAt',m.last_reply_at,'repliers',
			(SELECT COALESCE(jsonb_agg(user_id ORDER BY s DESC),'[]') FROM (SELECT user_id,max(seq) s FROM messages WHERE root_id=m.id AND deleted_at IS NULL AND kind<>'system' GROUP BY user_id ORDER BY s DESC LIMIT 4) x))
		FROM messages m WHERE m.id=$2 RETURNING id) SELECT pg_notify('idaten_ev','') FROM e`, channel, root)
	return err
}

// queueNotifications writes rows for the notify package, which checks presence and quiet hours when it sends.
func queueNotifications(ctx context.Context, tx core.Execer, msg *core.Message, channelName, author string, list []recipient) error {
	var users []core.ID
	var kinds, reasons []string
	var delays []float64
	add := func(r recipient, kind string, after time.Duration) {
		reason := r.reason
		if reason == "" {
			reason = "all"
		}
		users, kinds, reasons, delays = append(users, r.id), append(kinds, kind), append(reasons, reason), append(delays, after.Seconds())
	}
	for _, r := range list {
		if r.push {
			add(r, "push", 0)
		}
		if r.email {
			add(r, "email", 0)
		}
		if msg.Persistent && (r.reason == "direct" || r.reason == "dm") {
			add(r, "persistent", persistGap)
		}
	}
	var heldFor []core.ID
	var held []string
	for _, r := range list {
		if r.held != "" {
			heldFor, held = append(heldFor, r.id), append(held, r.held)
		}
	}
	if len(heldFor) > 0 { // finished rows, so the log can answer "why was I not notified?"
		if _, err := tx.Exec(ctx, `INSERT INTO notification_queue(user_id,message_id,kind,done_at,outcome) SELECT u,$3,'push',now(),o FROM unnest($1::uuid[],$2::text[]) x(u,o)`, heldFor, held, msg.ID); err != nil {
			return err
		}
	}
	if len(users) == 0 {
		return nil
	}
	payload := map[string]any{"channelId": msg.ChannelID, "channelName": channelName, "author": author}
	if msg.BurnSeconds == nil {
		s := snippet(msg.Body, 180)
		if s == "" && len(msg.Files) > 0 {
			s = "Attached " + msg.Files[0].Name
		}
		payload["snippet"] = s
	}
	_, err := tx.Exec(ctx, `INSERT INTO notification_queue(user_id,message_id,kind,payload,run_at)
		SELECT u,$5,k,$6::jsonb || jsonb_build_object('reason',r), now()+make_interval(secs=>d)
		FROM unnest($1::uuid[],$2::text[],$3::text[],$4::float8[]) x(u,k,r,d)`, users, kinds, reasons, delays, msg.ID, payload)
	return err
}

// load fetches a message and checks the caller can read its channel. Both failures look the same.
func (s *messages) load(ctx context.Context, u *core.User, id core.ID) (*core.Message, *core.ChannelAccess, error) {
	ms, err := queryMsgs(ctx, s.app.DB, `SELECT `+msgCols+` FROM messages m WHERE m.id=$1`, id)
	if err != nil {
		return nil, nil, err
	}
	if len(ms) == 0 {
		return nil, nil, core.NotFound("That message")
	}
	x, err := s.app.CanRead(ctx, u, ms[0].ChannelID)
	var e *core.Error
	if errors.As(err, &e) {
		return nil, nil, core.NotFound("That message")
	}
	return ms[0], x, err
}

// Get returns a message as viewer may see it.
func (s *messages) Get(ctx context.Context, viewer *core.User, id core.ID) (*core.Message, error) {
	m, _, err := s.load(ctx, viewer, id)
	if err != nil {
		return nil, err
	}
	return m, hydrate(ctx, s.app.DB, viewer.ID, []*core.Message{m})
}

// emitUpdated broadcasts the current form of a message.
func emitUpdated(ctx context.Context, tx *core.Tx, id core.ID) error {
	ms, err := queryMsgs(ctx, tx, `SELECT `+msgCols+` FROM messages m WHERE m.id=$1`, id)
	if err != nil || len(ms) == 0 {
		return err
	}
	if err := hydrate(ctx, tx, core.ID{}, ms); err != nil {
		return err
	}
	return tx.Emit(ctx, core.ToChannel(ms[0].ChannelID), "message.updated", map[string]any{"message": ms[0]})
}

// UpdateProps merges keys into a message's properties; a nil value removes the key.
func (s *messages) UpdateProps(ctx context.Context, id core.ID, props map[string]any) error {
	return s.app.Tx(ctx, func(tx *core.Tx) error { return s.UpdatePropsTx(ctx, tx, id, props) })
}

// UpdatePropsTx is UpdateProps inside the caller's transaction.
func (s *messages) UpdatePropsTx(ctx context.Context, tx *core.Tx, id core.ID, props map[string]any) error {
	set, drop := map[string]any{}, []string{}
	for k, v := range props {
		if v == nil {
			drop = append(drop, k)
		} else {
			set[k] = v
		}
	}
	if err := checkProps(set); err != nil {
		return err
	}
	if err := tx.LockOrder(ctx); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE messages SET props=(props || $2::jsonb) - $3::text[] WHERE id=$1 AND deleted_at IS NULL`, id, set, drop)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return core.NotFound("That message")
	}
	return emitUpdated(ctx, tx, id)
}

// edit replaces the body of the caller's own message.
func (s *messages) edit(ctx context.Context, u *core.User, id core.ID, body string) (*core.Message, error) {
	m, _, err := s.load(ctx, u, id)
	if err != nil {
		return nil, err
	}
	if m.UserID != u.ID || (m.Kind != "user" && m.Kind != "bot") {
		return nil, core.Forbidden("You can only edit your own messages.")
	}
	if m.DeletedAt != nil {
		return nil, core.Conflict("That message was deleted.")
	}
	if m.BurnSeconds != nil {
		return nil, core.Forbidden("Messages that disappear after reading cannot be edited. Delete it and send it again.")
	}
	x, err := s.app.CanPost(ctx, u, m.ChannelID)
	if err != nil {
		return nil, err
	}
	cfg, err := s.site(ctx)
	if err != nil {
		return nil, err
	}
	if cfg.EditWindowSeconds >= 0 && time.Since(m.CreatedAt) > time.Duration(cfg.EditWindowSeconds)*time.Second {
		return nil, core.Forbidden("The time for editing this message has passed.")
	}
	if err := checkBody(body); err != nil {
		return nil, err
	}
	if strings.TrimSpace(body) == "" {
		var files int
		if err := s.app.DB.QueryRow(ctx, `SELECT count(*) FROM files WHERE message_id=$1 AND deleted_at IS NULL`, id).Scan(&files); err != nil {
			return nil, err
		}
		if files == 0 {
			return nil, core.Invalid("body", "A message cannot be empty. Delete it instead.")
		}
	}
	if body == m.Body {
		return m, hydrate(ctx, s.app.DB, u.ID, []*core.Message{m})
	}
	var root *core.Message
	if !m.RootID.IsZero() {
		ms, err := queryMsgs(ctx, s.app.DB, `SELECT `+msgCols+` FROM messages m WHERE m.id=$1`, m.RootID)
		if err != nil || len(ms) == 0 {
			return nil, errors.Join(err, core.NotFound("That thread"))
		}
		root = ms[0]
	}
	who, err := s.resolve(ctx, &x.Channel, u.ID, root, body)
	if err != nil {
		return nil, err
	}
	var keys []string
	if s.app.Cfg.Jira.URL != "" {
		keys = jiraKeys(stripCode(body))
	}
	var channelName string
	if !x.Channel.Direct() {
		channelName = x.Channel.Name
	}
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		if err := tx.LockOrder(ctx); err != nil {
			return err
		}
		var old string
		var oldProps json.RawMessage
		var broadcast bool
		var ch, thread core.ID
		err := tx.QueryRow(ctx, `SELECT body,props,props ? 'broadcast',channel_id,root_id FROM messages WHERE id=$1 AND deleted_at IS NULL FOR UPDATE`, id).Scan(&old, &oldProps, &broadcast, &ch, &thread)
		if core.IsNoRows(err) {
			return core.Conflict("That message was deleted.")
		}
		if err != nil {
			return err
		}
		if ch != m.ChannelID || thread != m.RootID {
			return errMoved
		}
		if _, err := tx.Exec(ctx, `INSERT INTO message_revisions(id,message_id,body,props,action,actor_id) VALUES($1,$2,$3,$4,'edit',$5)`, core.NewID(), id, old, oldProps, u.ID); err != nil {
			return err
		}
		set, drop := map[string]any{}, []string{"jiraKeys", "mentionsSuppressed", "previews"}
		if len(keys) > 0 {
			set["jiraKeys"] = keys
		}
		if who.suppressed != nil {
			set["mentionsSuppressed"] = who.suppressed
		}
		if _, err := tx.Exec(ctx, `UPDATE messages SET body=$2,props=(props - $4::text[]) || $3::jsonb,edited_at=now() WHERE id=$1`, id, body, set, drop); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM jira_links WHERE message_id=$1 AND relation='mention' AND NOT issue_key=ANY($2)`, id, keys); err != nil {
			return err
		}
		if len(keys) > 0 {
			if _, err := tx.Exec(ctx, `INSERT INTO jira_links(issue_key,message_id,channel_id) SELECT k,$2,$3 FROM unnest($1::text[]) k ON CONFLICT DO NOTHING`, keys, id, m.ChannelID); err != nil {
				return err
			}
		}
		// Recompute who the text addresses. Thread followers and dm readers keep their rows: the edit does not change that.
		var ids []core.ID
		var reasons []string
		for _, r := range who.list {
			if r.reason != "" {
				ids, reasons = append(ids, r.id), append(reasons, r.reason)
			}
		}
		top := m.RootID.IsZero() || broadcast
		gone, err := collectIDs(ctx, tx, `DELETE FROM mentions WHERE message_id=$1 AND reason IN ('direct','group','channel','here','keyword') AND NOT user_id=ANY($2) RETURNING user_id`, id, ids)
		if err != nil {
			return err
		}
		if top && len(gone) > 0 {
			if _, err := tx.Exec(ctx, `UPDATE channel_members SET mention_count=GREATEST(mention_count-1,0) WHERE channel_id=$1 AND user_id=ANY($2) AND last_read_seq<$3`, m.ChannelID, gone, m.Seq); err != nil {
				return err
			}
		}
		added, err := collectIDs(ctx, tx, `INSERT INTO mentions(message_id,user_id,reason,seq) SELECT $1,u,r,$2 FROM unnest($3::uuid[],$4::text[]) x(u,r) ON CONFLICT DO NOTHING RETURNING user_id`, id, m.Seq, ids, reasons)
		if err != nil {
			return err
		}
		var notify []recipient
		var badge []core.ID
		for _, r := range who.list {
			if r.reason == "" || !slices.Contains(added, r.id) {
				continue
			}
			notify = append(notify, r)
			if top && r.reason != "thread" && !(r.muted && (r.reason == "channel" || r.reason == "here")) {
				badge = append(badge, r.id)
			}
			if err := tx.Emit(ctx, core.ToUser(r.id), "mention", map[string]any{"messageId": id, "channelId": m.ChannelID, "reason": r.reason}); err != nil {
				return err
			}
		}
		if len(badge) > 0 {
			if _, err := tx.Exec(ctx, `UPDATE channel_members SET mention_count=mention_count+1 WHERE channel_id=$1 AND user_id=ANY($2) AND last_read_seq<$3`, m.ChannelID, badge, m.Seq); err != nil {
				return err
			}
		}
		for _, uid := range append(gone, added...) {
			if err := tx.Emit(ctx, core.ToUser(uid), "catchup.changed", nil); err != nil {
				return err
			}
		}
		if err := emitUpdated(ctx, tx, id); err != nil {
			return err
		}
		// Only people newly mentioned are notified; anyone already told is left alone.
		done, err := collectIDs(ctx, tx, `SELECT DISTINCT user_id FROM notification_queue WHERE message_id=$1`, id)
		if err != nil {
			return err
		}
		notify = slices.DeleteFunc(notify, func(r recipient) bool { return slices.Contains(done, r.id) })
		cur := *m
		cur.Body = body
		return queueNotifications(ctx, tx, &cur, channelName, u.Name(), notify)
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, u, id)
}

// errMoved: what was looked up before the publication lock was taken is no longer where it was. Going on would count it
// in the conversation it came from, or act in a channel nobody checked.
var errMoved = core.Conflict("That message was moved meanwhile. Open it in its new place and try again.")

func collectIDs(ctx context.Context, q msgQuerier, sql string, args ...any) ([]core.ID, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[core.ID])
}

// blankEvents takes the text and files of messages out of the events kept for windows that reconnect. After a move, keep
// names the new channel: only what people outside it could still be sent is blanked. The index events_message finds them.
func blankEvents(ctx context.Context, tx *core.Tx, ids []core.ID, keep core.ID) error {
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = id.String()
	}
	_, err := tx.Exec(ctx, `UPDATE events e SET data=jsonb_set(data,'{message}', data->'message' || '{"body":"","props":{},"files":[]}'::jsonb || jsonb_build_object('deletedAt',now()))
		WHERE data->'message'->>'id'=ANY($1) AND type IN ('message.new','message.updated','reminder')
		AND ($2::uuid IS NULL OR audience<>'user' AND target<>$2 OR audience='user' AND NOT EXISTS(SELECT 1 FROM channel_members m WHERE m.channel_id=$2 AND m.user_id=e.target))`, names, keep)
	return err
}

// remove soft-deletes a message. The text moves to the revision log, kept for compliance, and nowhere else.
func (s *messages) remove(ctx context.Context, c *core.Ctx, id core.ID) error {
	u := c.User
	m, x, err := s.load(ctx, u, id)
	if err != nil {
		return err
	}
	if m.UserID != u.ID && !x.CanManage {
		return core.Forbidden("Only the author or a channel admin can delete this message.")
	}
	if x.Channel.ArchivedAt != nil {
		return core.Forbidden("This channel is archived. Unarchive it to change its messages.")
	}
	if m.DeletedAt != nil {
		return nil
	}
	deleted := false
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		if err := tx.LockOrder(ctx); err != nil {
			return err
		}
		var body string
		var props json.RawMessage
		var broadcast bool
		var ch, root core.ID
		err := tx.QueryRow(ctx, `SELECT body,props,props ? 'broadcast',channel_id,root_id FROM messages WHERE id=$1 AND deleted_at IS NULL FOR UPDATE`, id).Scan(&body, &props, &broadcast, &ch, &root)
		if core.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if ch != m.ChannelID || root != m.RootID {
			return errMoved
		}
		deleted = true
		if _, err := tx.Exec(ctx, `INSERT INTO message_revisions(id,message_id,body,props,action,actor_id) VALUES($1,$2,$3,$4,'delete',$5)`, core.NewID(), id, body, props, u.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE messages SET deleted_at=now(),deleted_by=$2,body='',props=CASE WHEN props ? 'broadcast' THEN '{"broadcast":true}'::jsonb ELSE '{}' END,pinned_at=NULL,pinned_by=NULL WHERE id=$1`, id, u.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM jira_links WHERE message_id=$1`, id); err != nil {
			return err
		}
		// Take the text out of the replayable event log and out of notifications not yet sent.
		if err := blankEvents(ctx, tx, []core.ID{id}, core.ID{}); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE notification_queue SET done_at=COALESCE(done_at,now()), outcome=CASE WHEN done_at IS NULL THEN 'message deleted' ELSE outcome END, payload=payload-'snippet' WHERE message_id=$1`, id); err != nil {
			return err
		}
		unread, err := collectIDs(ctx, tx, `DELETE FROM mentions WHERE message_id=$1 RETURNING CASE WHEN reason='thread' THEN NULL ELSE user_id END`, id)
		if err != nil {
			return err
		}
		unread = slices.DeleteFunc(unread, core.ID.IsZero)
		if (m.RootID.IsZero() || broadcast) && len(unread) > 0 {
			if _, err := tx.Exec(ctx, `UPDATE channel_members SET mention_count=GREATEST(mention_count-1,0) WHERE channel_id=$1 AND user_id=ANY($2) AND last_read_seq<$3`, m.ChannelID, unread, m.Seq); err != nil {
				return err
			}
		}
		if !m.RootID.IsZero() {
			if _, err := tx.Exec(ctx, `UPDATE threads_followed SET mention_count=GREATEST(mention_count-1,0) WHERE root_id=$1 AND user_id=ANY($2) AND last_read_seq<$3`, m.RootID, unread, m.Seq); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE messages r SET reply_count=x.n, last_reply_at=x.at, last_reply_seq=x.seq
				FROM (SELECT count(*) n, max(created_at) at, max(seq) seq FROM messages WHERE root_id=$1 AND deleted_at IS NULL AND kind<>'system') x WHERE r.id=$1`, m.RootID); err != nil {
				return err
			}
		}
		if err := tx.Emit(ctx, core.ToChannel(m.ChannelID), "message.deleted", map[string]any{"id": id, "channelId": m.ChannelID, "rootId": m.RootID}); err != nil {
			return err
		}
		for _, uid := range unread {
			if err := tx.Emit(ctx, core.ToUser(uid), "catchup.changed", nil); err != nil {
				return err
			}
		}
		if !m.RootID.IsZero() {
			if err := dropAnswers(ctx, tx, []core.ID{m.RootID}); err != nil {
				return err
			}
			return emitThreadUpdated(ctx, tx, m.ChannelID, m.RootID)
		}
		return nil
	})
	if err == nil && deleted && m.UserID != u.ID {
		s.app.Audit(c, "message.delete", "message", id.String(), map[string]any{"channelId": m.ChannelID, "authorId": m.UserID}, "")
	}
	return err
}
