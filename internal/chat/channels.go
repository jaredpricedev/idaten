package chat

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"muster/internal/core"

	"github.com/jackc/pgx/v5"
)

func registerChannels(app *core.App) {
	registerTeams(app)          // channels_teams.go
	registerChannelCore(app)    // browse, create, update, archive, direct, read state
	registerChannelMembers(app) // channels_members.go
	registerChannelExtras(app)  // channels_extras.go: sections, bookmarks, files, export
	registerSharing(app)        // channels_share.go
	registerReceipts(app)       // receipts.go
	registerAudience(app)       // audience.go
}

var attrRE = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)

// checkPolicy validates an access rule; an empty rule list means no rule.
func checkPolicy(p *core.Policy) (*core.Policy, error) {
	if p == nil || len(p.All) == 0 {
		return nil, nil
	}
	if len(p.All) > 20 {
		return nil, core.Invalid("accessPolicy", "Use at most 20 rules.")
	}
	for _, r := range p.All {
		if !attrRE.MatchString(r.Attr) || (r.Op != "in" && r.Op != "not_in" && r.Op != "has_all") || len(r.Values) == 0 || len(r.Values) > 100 || slices.Contains(r.Values, "") {
			return nil, core.Invalid("accessPolicy", "Each rule needs an attribute, one of in, not_in or has_all, and at least one value.")
		}
	}
	return p, nil
}

var markingRE = regexp.MustCompile(`^[A-Za-z0-9_./-]{0,64}$`)

// checkMarking accepts a key from the classification setting, or any short key when no markings are saved.
func checkMarking(ctx context.Context, app *core.App, key string) error {
	s := struct {
		Enabled  bool   `json:"enabled"`
		System   string `json:"system"`
		Markings []struct {
			Key string `json:"key"`
		} `json:"markings"`
	}{System: "unclassified"}
	if err := app.Setting(ctx, "classification", &s); err != nil {
		return err
	}
	if key == "" {
		return nil
	}
	ok := markingRE.MatchString(key)
	if len(s.Markings) > 0 {
		ok = slices.ContainsFunc(s.Markings, func(m struct {
			Key string `json:"key"`
		}) bool {
			return m.Key == key
		})
	}
	if !ok {
		return core.Invalid("classification", "Choose one of the configured markings.")
	}
	if s.Enabled && aboveSystem(key, s.System) {
		return core.Invalid("classification", "This system is not marked for that level, so no channel on it can be. Choose a lower marking.")
	}
	return nil
}

// aboveSystem compares the built-in levels. CUI belongs on unclassified systems, so the check starts at CONFIDENTIAL.
// Markings an organisation adds itself have no known level and are not compared.
func aboveSystem(channel, system string) bool {
	level := map[string]int{"unclassified": 1, "cui": 1, "confidential": 2, "secret": 3, "top-secret": 4, "top-secret-sci": 5}
	c, s := level[channel], level[system]
	return c > 0 && s > 0 && c > s
}

// slugify makes the address of a channel from its name. Names without Latin letters or digits get a random one.
func slugify(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if r < unicode.MaxASCII && (unicode.IsLower(r) || unicode.IsDigit(r)) {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			dash = false
		} else {
			dash = true
		}
		if b.Len() >= 60 {
			break
		}
	}
	if b.Len() == 0 {
		id := core.NewID()
		return "channel-" + hex.EncodeToString(id[10:])
	}
	return b.String()
}

func emitChannel(ctx context.Context, tx *core.Tx, typ string, id core.ID) error {
	var ch core.Channel
	if err := tx.QueryRow(ctx, `SELECT `+core.ChannelCols+` FROM channels c WHERE c.id=$1`, id).Scan(ch.Dest()...); err != nil {
		return err
	}
	return tx.Emit(ctx, core.ToChannel(id), typ, map[string]any{"channel": ch})
}

// manageChannel is CanManage with NotFound for channels the caller cannot see, and no direct messages.
func manageChannel(c *core.Ctx) (*core.ChannelAccess, error) {
	id, err := c.ParamID("id")
	if err != nil {
		return nil, err
	}
	return c.App.CanManage(c.Context(), c.User, id)
}

func readChannel(c *core.Ctx) (*core.ChannelAccess, error) {
	id, err := c.ParamID("id")
	if err != nil {
		return nil, err
	}
	return c.App.CanRead(c.Context(), c.User, id)
}

func replyChannel(c *core.Ctx, status int, id core.ID) error {
	m, err := oneChannel(c.Context(), c.App, c.User, id)
	if err != nil {
		return err
	}
	return c.JSON(status, m)
}

func registerChannelCore(app *core.App) {
	app.Handle("GET /api/v1/teams/{id}/channels", func(c *core.Ctx) error {
		ctx, u := c.Context(), c.User
		id, err := c.ParamID("id")
		if err != nil {
			return err
		}
		if _, err := app.TeamRole(ctx, u, id); err != nil {
			return err
		}
		limit := max(c.QueryInt("limit", 50, 200), 1)
		type row struct {
			Channel     core.Channel `json:"channel"`
			MemberCount int          `json:"memberCount"`
			Joined      bool         `json:"joined"`
		}
		sql := `SELECT ` + core.ChannelCols + `, 0,
			EXISTS(SELECT 1 FROM channel_members m WHERE m.channel_id=c.id AND m.user_id=$2)
			FROM channels c WHERE (c.team_id=$1 OR c.shared_team_ids<>'{}' AND $1=ANY(c.shared_team_ids)) AND c.kind='public' AND (c.archived_at IS NOT NULL)=$3 AND (c.slug,c.id::text)>($4,$7)
			AND (c.name || ' ' || c.slug || ' ' || c.purpose) ILIKE $5`
		if u.IsGuest {
			sql += ` AND EXISTS(SELECT 1 FROM channel_members m WHERE m.channel_id=c.id AND m.user_id=$2)`
		}
		archived := c.Query("archived") == "true" || c.Query("archived") == "1"
		// Shared channels keep their address, so two in one list may have the same one: the id settles the order.
		slug, after, _ := strings.Cut(c.Query("cursor"), " ")
		rows, err := collect(ctx, app, func(r *row) []any { return append(r.Channel.Dest(), &r.MemberCount, &r.Joined) },
			sql+` ORDER BY c.slug,c.id::text LIMIT $6`, id, u.ID, archived, slug, likeContains(c.Query("q")), limit+1, after)
		if err != nil {
			return err
		}
		p := items[row]{}
		if len(rows) > limit {
			rows = rows[:limit]
			p.NextCursor = rows[limit-1].Channel.Slug + " " + rows[limit-1].Channel.ID.String()
		}
		p.Items = slices.DeleteFunc(rows, func(r row) bool { return !r.Channel.Policy.Allows(u.Attributes) })
		at, ids := map[core.ID]*row{}, make([]core.ID, len(p.Items))
		for i := range p.Items {
			ids[i] = p.Items[i].Channel.ID
			at[ids[i]] = &p.Items[i]
		}
		counts, err := app.DB.Query(ctx, `SELECT m.channel_id,count(*) FROM channel_members m JOIN users x ON x.id=m.user_id AND x.deactivated_at IS NULL WHERE m.channel_id=ANY($1) GROUP BY 1`, ids)
		if err != nil {
			return err
		}
		var ch core.ID
		var n int
		if _, err := pgx.ForEachRow(counts, []any{&ch, &n}, func() error { at[ch].MemberCount = n; return nil }); err != nil {
			return err
		}
		return c.OK(p)
	})

	app.Handle("POST /api/v1/teams/{id}/channels", func(c *core.Ctx) error {
		ctx, u := c.Context(), c.User
		teamID, err := c.ParamID("id")
		if err != nil {
			return err
		}
		role, err := app.TeamRole(ctx, u, teamID)
		if err != nil {
			return err
		}
		var in struct {
			Name, Kind, Purpose, Posting, Classification string
			MemberIDs                                    []core.ID
			AccessPolicy                                 *core.Policy
		}
		if err := c.Bind(&in); err != nil {
			return err
		}
		if in.Kind != "public" && in.Kind != "private" {
			return core.Invalid("kind", "A channel is public or private.")
		}
		s, err := siteSetting(ctx, app)
		if err != nil {
			return err
		}
		rule := s.PublicChannelCreation
		if in.Kind == "private" {
			rule = s.PrivateChannelCreation
		}
		if rule == "admins" && role != "admin" && !u.Can("teams.manage") {
			return core.Forbidden("Only a team admin can create %s channels here.", in.Kind)
		}
		if in.Name, err = text("name", in.Name, 1, 64); err != nil {
			return err
		}
		if in.Purpose, err = text("purpose", in.Purpose, 0, 250); err != nil {
			return err
		}
		if in.Posting == "" {
			in.Posting = "everyone"
		}
		if in.Posting != "everyone" && in.Posting != "admins" {
			return core.Invalid("posting", `Posting is "everyone" or "admins".`)
		}
		if err := checkMarking(ctx, app, in.Classification); err != nil {
			return err
		}
		policy, err := checkPolicy(in.AccessPolicy)
		if err != nil {
			return err
		}
		if !policy.Allows(u.Attributes) {
			return core.Invalid("accessPolicy", "This rule would lock you out of the channel. Change it so that you meet it.")
		}
		if len(in.MemberIDs) > 200 {
			return core.Invalid("memberIds", "Add at most 200 people at once.")
		}
		id, slug := core.NewID(), slugify(in.Name)
		err = lockedTx(ctx, app, func(tx *core.Tx) error {
			if _, err := tx.Exec(ctx, `INSERT INTO channels(id,team_id,kind,slug,name,purpose,posting,classification,access_policy,creator_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
				id, teamID, in.Kind, slug, in.Name, in.Purpose, in.Posting, in.Classification, policy, u.ID); err != nil {
				return err
			}
			if err := tx.AddChannelMember(ctx, id, u.ID, "admin", "manual"); err != nil {
				return err
			}
			for _, m := range in.MemberIDs {
				if err := tx.AddChannelMember(ctx, id, m, "member", "manual"); err != nil {
					return err
				}
			}
			return emitChannel(ctx, tx, "channel.created", id)
		})
		if isUnique(err) {
			return core.Conflict("A channel with the address %q already exists in this team, possibly archived. Choose another name.", slug)
		}
		if err != nil {
			return err
		}
		app.Audit(c, "channel.create", "channel", id.String(), map[string]any{"kind": in.Kind, "accessPolicy": policy, "classification": in.Classification}, "")
		return replyChannel(c, 201, id)
	}, core.NoGuests(), core.Rate(60))

	app.Handle("GET /api/v1/channels/{id}", func(c *core.Ctx) error {
		id, err := c.ParamID("id")
		if err != nil {
			return err
		}
		return replyChannel(c, 200, id)
	})
	app.Handle("PATCH /api/v1/channels/{id}", patchChannel)

	archive := func(on bool) func(*core.Ctx) error {
		return func(c *core.Ctx) error {
			ctx := c.Context()
			x, err := manageChannel(c)
			if err != nil {
				return err
			}
			ch := x.Channel
			if ch.Slug == "general" {
				return core.BadRequest("Every team keeps its General channel. It cannot be archived.")
			}
			changed := false
			err = lockedTx(ctx, app, func(tx *core.Tx) error {
				tag, err := tx.Exec(ctx, `UPDATE channels SET archived_at=CASE WHEN $2 THEN now() END, updated_at=now() WHERE id=$1 AND (archived_at IS NULL)=$2`, ch.ID, on)
				if err != nil || tag.RowsAffected() == 0 {
					return err
				}
				changed = true
				typ := "channel.updated"
				if on {
					typ = "channel.archived"
				}
				return emitChannel(ctx, tx, typ, ch.ID)
			})
			if err != nil {
				return err
			}
			if changed {
				typ, body := "unarchived", "@"+c.User.Username+" unarchived the channel."
				if on {
					typ, body = "archived", "@"+c.User.Username+" archived the channel."
				}
				app.Audit(c, "channel."+strings.TrimSuffix(typ, "d"), "channel", ch.ID.String(), nil, "")
				system(ctx, app, c.User, ch.ID, typ, body, nil)
			}
			return c.NoContent()
		}
	}
	app.Handle("POST /api/v1/channels/{id}/archive", archive(true))
	app.Handle("POST /api/v1/channels/{id}/unarchive", archive(false))

	app.Handle("POST /api/v1/direct", openDirect, core.Rate(60))
	app.Handle("POST /api/v1/channels/{id}/read", markRead)
	app.Handle("PUT /api/v1/me/muted", muteMany, core.Rate(60))

	app.Handle("PATCH /api/v1/channels/{id}/me", func(c *core.Ctx) error {
		ctx := c.Context()
		x, err := readChannel(c)
		if err != nil {
			return err
		}
		if !x.Member {
			return core.Forbidden("Join the channel before changing your settings for it.")
		}
		var in struct {
			Notify        *string
			Muted, Hidden *bool
		}
		if err := c.Bind(&in); err != nil {
			return err
		}
		if in.Notify != nil && !slices.Contains([]string{"default", "all", "mentions", "none"}, *in.Notify) {
			return core.Invalid("notify", "Choose default, all, mentions or none.")
		}
		err = lockedTx(ctx, app, func(tx *core.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE channel_members SET notify=COALESCE($3,notify), hidden=COALESCE($4,hidden) WHERE channel_id=$1 AND user_id=$2`,
				x.Channel.ID, c.User.ID, in.Notify, in.Hidden); err != nil {
				return err
			}
			if in.Muted != nil {
				n, err := setMuted(ctx, tx, c.User.ID, []core.ID{x.Channel.ID}, *in.Muted)
				if err != nil {
					return err
				}
				if n > 0 && in.Notify == nil && in.Hidden == nil {
					return nil // already announced
				}
			}
			return tx.Emit(ctx, core.ToUser(c.User.ID), "membership.changed", map[string]any{"channelId": x.Channel.ID, "joined": true})
		})
		if err != nil {
			return err
		}
		return c.NoContent()
	})
}

func patchChannel(c *core.Ctx) error {
	ctx, app, u := c.Context(), c.App, c.User
	x, err := readChannel(c)
	if err != nil {
		return err
	}
	old := x.Channel
	var in map[string]json.RawMessage
	if err := c.Bind(&in); err != nil {
		return err
	}
	sysAdmin := slices.Contains(u.Roles, "system_admin")
	// A system admin who is a member may change a channel's privacy without being its channel admin.
	onlyKind := len(in) == 1 && in["kind"] != nil && sysAdmin && x.Member
	switch {
	case old.Direct():
		for k := range in {
			if k != "header" && k != "receipts" && !(k == "name" && old.Kind == "group") {
				return core.BadRequest("In a direct or group message you can change only the header, read receipts, and the name of a group.")
			}
		}
	case !x.CanManage && !onlyKind:
		return core.Forbidden("Only a channel or team admin can change this.")
	}
	if old.ArchivedAt != nil {
		return core.Conflict("This channel is archived. Unarchive it before changing it.")
	}
	next, receipts := old, old.ReceiptsSince != nil
	for k, raw := range in {
		var s string
		switch k {
		case "name", "purpose", "header", "posting", "classification", "kind":
			if json.Unmarshal(raw, &s) != nil {
				return core.Invalid(k, "Send text.")
			}
		}
		var err error
		switch k {
		case "name":
			minLen := 1
			if old.Direct() {
				minLen = 0
			}
			next.Name, err = text(k, s, minLen, 64)
		case "purpose":
			next.Purpose, err = text(k, s, 0, 250)
		case "header":
			next.Header, err = text(k, s, 0, 1024)
		case "posting":
			if s != "everyone" && s != "admins" {
				return core.Invalid(k, `Posting is "everyone" or "admins".`)
			}
			next.Posting = s
		case "classification":
			next.Classification, err = s, checkMarking(ctx, app, s)
		case "kind":
			if s != "public" && s != "private" {
				return core.Invalid(k, "A channel is public or private.")
			}
			next.Kind = s
		case "accessPolicy":
			var p *core.Policy
			if json.Unmarshal(raw, &p) != nil {
				return core.Invalid(k, "The access rule is not valid.")
			}
			next.Policy, err = checkPolicy(p)
		case "retentionDays":
			if !u.Can("compliance.manage") {
				return core.Forbidden("Only a compliance officer can change how long messages are kept.")
			}
			var d *int
			if json.Unmarshal(raw, &d) != nil || (d != nil && *d < 1) {
				return core.Invalid(k, "Send a number of days, or null to use the default.")
			}
			next.RetentionDays = d
		case "receipts":
			if json.Unmarshal(raw, &receipts) != nil {
				return core.Invalid(k, "Send true or false.")
			}
			if receipts && old.ReceiptsSince == nil {
				err = receiptsAllowed(ctx, app, &old)
			}
		}
		if err != nil {
			return err
		}
	}
	oldPolicy, _ := json.Marshal(old.Policy)
	newPolicy, _ := json.Marshal(next.Policy)
	policyChanged := string(oldPolicy) != string(newPolicy)
	if !old.Direct() && next.Name != old.Name && old.Slug != "general" {
		next.Slug = slugify(next.Name)
	}
	if old.Slug == "general" && (next.Kind != "public" || next.Policy != nil) {
		return core.BadRequest("Everyone in the team belongs to General, so it stays public with no access rule.")
	}
	if next.Kind != old.Kind {
		if next.Kind == "public" && !sysAdmin {
			return core.Forbidden("Only a system admin can make a private channel public, because it opens the history to the whole team.")
		}
		if next.Kind == "private" && !x.Member {
			return core.Conflict("Join the channel first. Otherwise you would lose access when it becomes private.")
		}
	}
	if policyChanged && !next.Policy.Allows(u.Attributes) {
		return core.Invalid("accessPolicy", "This rule would lock you out of the channel. Change it so that you meet it.")
	}
	removed := 0
	err = lockedTx(ctx, app, func(tx *core.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE channels SET name=$2,slug=$3,purpose=$4,header=$5,posting=$6,classification=$7,kind=$8,access_policy=$9,retention_days=$10,
			receipts_since=CASE WHEN $11 THEN COALESCE(receipts_since,last_seq) END,updated_at=now() WHERE id=$1`,
			old.ID, next.Name, next.Slug, next.Purpose, next.Header, next.Posting, next.Classification, next.Kind, next.Policy, next.RetentionDays, receipts); err != nil {
			return err
		}
		if policyChanged {
			var err error
			if removed, err = tx.EnforcePolicy(ctx, core.ID{}, old.ID); err != nil {
				return err
			}
		}
		return emitChannel(ctx, tx, "channel.updated", old.ID)
	})
	if isUnique(err) {
		return core.Conflict("A channel with the address %q already exists in this team. Choose another name.", next.Slug)
	}
	if err != nil {
		return err
	}
	detail := map[string]any{}
	if next.Kind != old.Kind {
		detail["kind"] = next.Kind
	}
	if policyChanged {
		detail["accessPolicy"], detail["previousAccessPolicy"], detail["removed"] = next.Policy, old.Policy, removed
	}
	if next.Classification != old.Classification {
		detail["classification"], detail["previousClassification"] = next.Classification, old.Classification
	}
	if next.Posting != old.Posting {
		detail["posting"] = next.Posting
	}
	if _, ok := in["retentionDays"]; ok {
		detail["retentionDays"] = next.RetentionDays
	}
	if len(detail) > 0 {
		app.Audit(c, "channel.update", "channel", old.ID.String(), detail, "")
	}
	by := "@" + u.Username
	if next.Name != old.Name {
		system(ctx, app, u, old.ID, "rename", by+" renamed the channel to "+next.Name+".", map[string]any{"from": old.Name, "to": next.Name})
	}
	if next.Header != old.Header {
		system(ctx, app, u, old.ID, "header", by+" changed the channel header.", map[string]any{"header": next.Header})
	}
	if next.Purpose != old.Purpose {
		system(ctx, app, u, old.ID, "purpose", by+" changed the channel purpose.", map[string]any{"purpose": next.Purpose})
	}
	if next.Kind != old.Kind {
		system(ctx, app, u, old.ID, "privacy", by+" made the channel "+next.Kind+".", map[string]any{"kind": next.Kind})
	}
	if receipts != (old.ReceiptsSince != nil) {
		body := by + " turned off read receipts."
		if receipts {
			body = by + " turned on read receipts. From here on, people in this conversation can see who has read each message."
		}
		app.Audit(c, "channel.receipts", "channel", old.ID.String(), map[string]any{"on": receipts}, "")
		system(ctx, app, u, old.ID, "receipts", body, map[string]any{"on": receipts})
	}
	return replyChannel(c, 200, old.ID)
}

// openDirect returns the direct or group message for a set of people, creating it once.
func openDirect(c *core.Ctx) error {
	ctx, app, u := c.Context(), c.App, c.User
	var in struct{ UserIDs []core.ID }
	if err := c.Bind(&in); err != nil {
		return err
	}
	if len(in.UserIDs) == 0 {
		return core.Invalid("userIds", "Choose at least one person.")
	}
	ids, err := userIDs(append(in.UserIDs, u.ID))
	if err != nil {
		return err
	}
	if len(ids) > 8 {
		return core.Invalid("userIds", "A group message holds you and up to 7 others. For more people, create a private channel.")
	}
	sql, args := `SELECT count(*) FROM users u WHERE u.id=ANY($1)`, []any{ids}
	if u.IsGuest {
		sql, args = sql+" AND "+visibleTo(2), append(args, u.ID)
	}
	var found int
	if err := app.DB.QueryRow(ctx, sql, args...).Scan(&found); err != nil {
		return err
	}
	if found != len(ids) {
		return core.NotFound("One of those people")
	}
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = id.String()
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, ",")))
	slug, kind := hex.EncodeToString(sum[:]), "dm"
	if len(ids) > 2 {
		kind = "group"
	}
	var id core.ID
	err = app.Tx(ctx, func(tx *core.Tx) error {
		// The unique slug settles concurrent creation: the loser waits here, then finds the winner's row.
		// Nothing may take the event lock before this insert, or the two would deadlock.
		tag, err := tx.Exec(ctx, `INSERT INTO channels(id,kind,slug,creator_id) VALUES($1,$2,$3,$4) ON CONFLICT (slug) WHERE team_id IS NULL DO NOTHING`, core.NewID(), kind, slug, u.ID)
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT id FROM channels WHERE team_id IS NULL AND slug=$1`, slug).Scan(&id); err != nil {
			return err
		}
		if err := tx.LockOrder(ctx); err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			for _, m := range ids {
				if err := tx.AddChannelMember(ctx, id, m, "member", "manual"); err != nil {
					return err
				}
			}
			return emitChannel(ctx, tx, "channel.created", id)
		}
		tag, err = tx.Exec(ctx, `UPDATE channel_members SET hidden=false WHERE channel_id=$1 AND user_id=$2 AND hidden`, id, u.ID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return tx.Emit(ctx, core.ToUser(u.ID), "membership.changed", map[string]any{"channelId": id, "joined": true})
	})
	if err != nil {
		return err
	}
	return replyChannel(c, 200, id)
}

// markRead moves the caller's read position, forwards or backwards.
func markRead(c *core.Ctx) error {
	ctx, app, u := c.Context(), c.App, c.User
	x, err := readChannel(c)
	if err != nil {
		return err
	}
	var in struct {
		Seq         *int64
		KeepCleared bool // leave mentions already dealt with as they are; undoing a read uses this
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	if in.Seq == nil || *in.Seq < 0 {
		return core.Invalid("seq", "Send the sequence number you have read up to.")
	}
	if !x.Member {
		return c.NoContent() // a previewed public channel has no read position
	}
	if err := readChannelTo(ctx, app, u.ID, &x.Channel, *in.Seq, false, in.KeepCleared); err != nil {
		return err
	}
	return c.NoContent()
}

// readChannelTo records that a member has read a channel up to seq and clears the mentions that covers. With forward
// the position never moves back and nothing cleared comes back.
func readChannelTo(ctx context.Context, app *core.App, user core.ID, channel *core.Channel, to int64, forward, keepCleared bool) error {
	ch, seq := channel.ID, int64(0)
	err := lockedTx(ctx, app, func(tx *core.Tx) error {
		var mentions, unread int
		// Marking unread from an older message puts its mentions back, so the badge and the catch-up list agree.
		if !forward && !keepCleared {
			if _, err := tx.Exec(ctx, `UPDATE mentions n SET done_at=NULL FROM messages g, channel_members m WHERE g.id=n.message_id AND n.user_id=$2 AND n.done_at IS NOT NULL
				AND m.channel_id=$1 AND m.user_id=$2 AND n.seq>$3 AND n.seq<=m.last_read_seq AND g.channel_id=$1 AND g.deleted_at IS NULL AND (g.root_id IS NULL OR g.props ? 'broadcast')`, ch, user, to); err != nil {
				return err
			}
		}
		const position = `GREATEST(LEAST($3, c.last_seq), CASE WHEN $4 THEN m.last_read_seq ELSE 0 END)`
		err := tx.QueryRow(ctx, `UPDATE channel_members m SET last_read_seq=`+position+`,
			mention_count=(SELECT count(*) FROM mentions n JOIN messages g ON g.id=n.message_id
			  WHERE n.user_id=$2 AND n.done_at IS NULL AND n.seq>`+position+` AND g.channel_id=$1 AND g.deleted_at IS NULL AND (g.root_id IS NULL OR g.props ? 'broadcast')
			  AND n.reason<>'thread' AND NOT (m.muted AND n.reason IN ('channel','here')))
			FROM channels c WHERE c.id=m.channel_id AND m.channel_id=$1 AND m.user_id=$2 RETURNING m.last_read_seq, m.mention_count`, ch, user, to, forward).Scan(&seq, &mentions)
		if core.IsNoRows(err) {
			return nil // removed meanwhile
		}
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT `+unreadSQL+` FROM channel_members cm WHERE cm.channel_id=$1 AND cm.user_id=$2`, ch, user).Scan(&unread); err != nil {
			return err
		}
		// Going forward, clear only up to the message that was named, even if the position was already further on.
		if _, err := tx.Exec(ctx, `UPDATE mentions n SET done_at=now() FROM messages g JOIN channels c ON c.id=g.channel_id
			WHERE g.id=n.message_id AND n.user_id=$2 AND n.done_at IS NULL AND n.seq<=$3 AND g.channel_id=$1 AND (g.root_id IS NULL OR g.props ? 'broadcast' OR c.kind='dm')`, ch, user, min(seq, to)); err != nil {
			return err
		}
		if err := tx.Emit(ctx, core.ToUser(user), "channel.read", map[string]any{"channelId": ch, "seq": seq, "unread": unread, "mentionCount": mentions}); err != nil {
			return err
		}
		return tx.Emit(ctx, core.ToUser(user), "catchup.changed", nil)
	})
	if err == nil && channel.ReceiptsSince != nil && seq > 0 {
		noteRead(app, ch, core.ID{}, user, seq)
	}
	return err
}
