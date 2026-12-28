package auth

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"

	"muster/internal/core"

	"github.com/jackc/pgx/v5"
)

// identity is what the provider says about a person.
type identity struct {
	issuer, subject, username, email, name string
	emailVerified                          bool
	groups, roles                          []string
	attrs                                  map[string][]string
	managed                                []string // attribute keys the provider owns; others are left alone
}

type change struct {
	action string
	detail map[string]any
}

// provision creates or updates the account for an identity and brings its groups, roles and memberships in step.
// Accounts are keyed on issuer and subject, never on email.
func (s *service) provision(ctx context.Context, who *identity) (core.ID, error) {
	var uid core.ID
	var log []change
	err := s.app.Tx(ctx, func(tx *core.Tx) error {
		log = nil
		// Taken first: everything below may emit, and renaming a user must not deadlock with someone posting.
		if err := tx.LockOrder(ctx); err != nil {
			return err
		}
		var username, email, name string
		var guest, gone, created bool
		var attrs map[string][]string
		load := func() error {
			return tx.QueryRow(ctx, `SELECT id,username,email,display_name,is_guest,attributes,deactivated_at IS NOT NULL FROM users WHERE oidc_issuer=$1 AND oidc_subject=$2 FOR UPDATE`,
				who.issuer, who.subject).Scan(&uid, &username, &email, &name, &guest, &attrs, &gone)
		}
		err := load()
		if core.IsNoRows(err) {
			linked, lerr := s.linkImported(ctx, tx, who)
			if lerr != nil {
				return lerr
			}
			if linked {
				log = append(log, change{"user.link_import", nil})
			} else {
				if err := s.createUser(ctx, tx, who); err != nil {
					return err
				}
				created = true
				log = append(log, change{"user.provision", map[string]any{"subject": who.subject}})
			}
			err = load()
		}
		if err != nil {
			return err
		}
		if gone {
			return core.Forbidden("Your account is deactivated. Ask your admin to reactivate it.")
		}

		// Profile. A username or email held by someone else is never taken over.
		newName, err := freeUsername(ctx, tx, cleanUsername(who.username), uid, username)
		if err != nil {
			return err
		}
		newEmail := email
		if who.email != "" && who.email != email {
			var taken bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE lower(email)=$1 AND id<>$2)`, who.email, uid).Scan(&taken); err != nil {
				return err
			}
			if !taken {
				newEmail = who.email
			}
		}
		newDisplay := who.name
		if newDisplay == "" {
			newDisplay = name
		}
		newAttrs := maps.Clone(attrs)
		if newAttrs == nil {
			newAttrs = map[string][]string{}
		}
		for _, k := range who.managed {
			delete(newAttrs, k)
		}
		maps.Copy(newAttrs, who.attrs)
		attrsChanged := !maps.EqualFunc(attrs, newAttrs, slices.Equal)

		// Guest status: only undo what the provider itself set.
		newGuest := guest
		if slices.Contains(who.roles, s.app.Cfg.OIDC.GuestRole) {
			newGuest = true
			if _, err := tx.Exec(ctx, `INSERT INTO auth_grants(user_id,kind,target) VALUES($1,'claim_guest','') ON CONFLICT DO NOTHING`, uid); err != nil {
				return err
			}
		} else {
			tag, err := tx.Exec(ctx, `DELETE FROM auth_grants WHERE user_id=$1 AND kind='claim_guest'`, uid)
			if err != nil {
				return err
			}
			if tag.RowsAffected() > 0 {
				newGuest = false
			}
		}
		profileChanged := newName != username || newEmail != email || newDisplay != name || newGuest != guest
		if profileChanged || attrsChanged {
			if _, err := tx.Exec(ctx, `UPDATE users SET username=$2,email=$3,display_name=$4,is_guest=$5,attributes=$6,updated_at=now() WHERE id=$1`,
				uid, newName, newEmail, newDisplay, newGuest, newAttrs); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET idp_checked_at=now() WHERE id=$1`, uid); err != nil {
			return err
		}
		if attrsChanged && !created {
			log = append(log, change{"user.attributes", map[string]any{"attributes": newAttrs}})
		}
		if newGuest != guest {
			log = append(log, change{"user.guest", map[string]any{"guest": newGuest}})
		}

		if err := syncGroupClaim(ctx, tx, uid, who.groups); err != nil {
			return err
		}
		want := []string{}
		for _, r := range who.roles {
			switch r {
			case s.app.Cfg.OIDC.AdminRole:
				want = append(want, "system_admin")
			case s.app.Cfg.OIDC.GuestRole:
			default:
				want = append(want, r)
			}
		}
		roleLog, rolesChanged, err := syncAccess(ctx, tx, uid, want)
		if err != nil {
			return err
		}
		log = append(log, roleLog...)
		if attrsChanged {
			if _, err := tx.EnforcePolicy(ctx, uid, core.ID{}); err != nil {
				return err
			}
		}
		if created || profileChanged || rolesChanged {
			return emitUser(ctx, tx, uid)
		}
		return nil
	})
	if err != nil {
		return uid, err
	}
	s.audit(uid, log)
	return uid, nil
}

func (s *service) audit(uid core.ID, log []change) { auditChanges(s.app, uid, log) }

func auditChanges(app *core.App, uid core.ID, log []change) {
	for _, l := range log {
		app.Audit(nil, l.action, "user", uid.String(), l.detail, "success")
	}
}

// linkImported attaches a first sign-in to an account created by an import, when the provider has verified the email.
func (s *service) linkImported(ctx context.Context, tx *core.Tx, who *identity) (bool, error) {
	if !who.emailVerified {
		return false, nil
	}
	// A name counts only when it is the imported one exactly. cleanUsername would make "alice@other.example" match "alice".
	name := cleanUsername(who.username)
	if !strings.EqualFold(name, who.username) {
		name = ""
	}
	tag, err := tx.Exec(ctx, `UPDATE users SET oidc_issuer=$1,oidc_subject=$2,auth_source='oidc',updated_at=now() WHERE id=(
		SELECT id FROM users WHERE auth_source='import' AND oidc_subject IS NULL AND kind='person' AND (($3<>'' AND lower(email)=$3) OR username=$4)
		ORDER BY (lower(email)=$3) DESC LIMIT 1 FOR UPDATE)`, who.issuer, who.subject, who.email, name)
	return err == nil && tag.RowsAffected() == 1, err
}

func (s *service) createUser(ctx context.Context, tx *core.Tx, who *identity) error {
	id := core.NewID()
	username, err := freeUsername(ctx, tx, cleanUsername(who.username), id, "")
	if err != nil {
		return err
	}
	email := who.email
	if email != "" {
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE lower(email)=$1)`, email).Scan(&taken); err != nil {
			return err
		}
		if taken {
			email = ""
		}
	}
	if email == "" { // the column is unique and required
		email = id.String() + "@no-email.invalid"
	}
	_, err = tx.Exec(ctx, `INSERT INTO users(id,username,email,display_name,auth_source,oidc_issuer,oidc_subject) VALUES($1,$2,$3,$4,'oidc',$5,$6)`,
		id, username, email, who.name, who.issuer, who.subject)
	return err
}

// cleanUsername fits a claim into the username rules.
func cleanUsername(s string) string {
	s, _, _ = strings.Cut(strings.ToLower(s), "@")
	s = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			return r
		}
		return '-'
	}, s)
	s = strings.TrimLeft(s, "._-")
	if len(s) > 56 { // room for a suffix
		s = s[:56]
	}
	if s == "" {
		return "user"
	}
	return s
}

// freeUsername returns want, or want-2, want-3… when others hold it. current is kept if it is already such a name.
func freeUsername(ctx context.Context, tx *core.Tx, want string, uid core.ID, current string) (string, error) {
	for i := 1; ; i++ {
		name := want
		if i > 1 {
			name += "-" + strconv.Itoa(i)
		}
		if i > 50 {
			name = want + "-" + uid.String()[24:]
		}
		if name == "all" || name == "here" || name == "channel" {
			continue
		}
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE username=$1 AND id<>$2)`, name, uid).Scan(&taken); err != nil {
			return "", err
		}
		if !taken {
			return name, nil
		}
		if rest, ok := strings.CutPrefix(current, want+"-"); ok {
			if _, err := strconv.Atoi(rest); err == nil {
				return current, nil
			}
		}
	}
}

// syncGroupClaim makes the person's membership of provider groups match the claim.
func syncGroupClaim(ctx context.Context, tx *core.Tx, uid core.ID, paths []string) error {
	if paths == nil {
		paths = []string{}
	}
	slices.Sort(paths)
	paths = slices.Compact(paths)
	for _, path := range paths {
		var gid core.ID
		err := tx.QueryRow(ctx, `SELECT id FROM groups WHERE external_id=$1`, path).Scan(&gid)
		if core.IsNoRows(err) {
			display := strings.Trim(path, "/")
			handle := cleanUsername(strings.ReplaceAll(display, "/", "-"))
			for i := 1; ; i++ {
				name := handle
				if i > 1 {
					name += "-" + strconv.Itoa(i)
				}
				var taken bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM groups WHERE name=$1) OR EXISTS(SELECT 1 FROM users WHERE username=$1) OR $1 IN ('all','here','channel')`, name).Scan(&taken); err != nil {
					return err
				}
				if !taken {
					handle = name
					break
				}
			}
			gid = core.NewID()
			_, err = tx.Exec(ctx, `INSERT INTO groups(id,name,display_name,source,external_id) VALUES($1,$2,$3,'oidc',$4)`, gid, handle, display, path)
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO group_members(group_id,user_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, gid, uid); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `DELETE FROM group_members m USING groups g WHERE g.id=m.group_id AND g.source='oidc' AND m.user_id=$1 AND NOT (g.external_id = ANY($2))`, uid, paths)
	return err
}

type wanted struct {
	id    core.ID
	admin bool
}

func collect(ctx context.Context, tx *core.Tx, sql string, args ...any) ([]wanted, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (w wanted, err error) { err = r.Scan(&w.id, &w.admin); return })
}

func stringsOf(ctx context.Context, tx *core.Tx, sql string, args ...any) ([]string, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// ignoreRefusal drops errors such as "does not meet this channel's access rule": sync adds what it may.
func ignoreRefusal(err error) error {
	if _, ok := err.(*core.Error); ok {
		return nil
	}
	return err
}

// syncAccess applies roles and group links to one person. claimRoles is nil to keep what the provider last said.
// It only ever removes roles, memberships and admin rights that an earlier sync added.
func syncAccess(ctx context.Context, tx *core.Tx, uid core.ID, claimRoles []string) (log []change, rolesChanged bool, err error) {
	// ── system roles
	var current []string
	if err = tx.QueryRow(ctx, `SELECT roles FROM users WHERE id=$1 FOR NO KEY UPDATE`, uid).Scan(&current); err != nil {
		return
	}
	prev, err := stringsOf(ctx, tx, `SELECT target FROM auth_grants WHERE user_id=$1 AND kind IN ('claim_role','group_role')`, uid)
	if err != nil {
		return
	}
	if claimRoles == nil {
		claimRoles, err = stringsOf(ctx, tx, `SELECT target FROM auth_grants WHERE user_id=$1 AND kind='claim_role'`, uid)
	} else {
		claimRoles, err = stringsOf(ctx, tx, `SELECT name FROM roles WHERE name = ANY($1)`, claimRoles)
	}
	if err != nil {
		return
	}
	linked, err := stringsOf(ctx, tx, `SELECT DISTINCT r.name FROM group_links l JOIN group_members m ON m.group_id=l.group_id JOIN roles r ON r.name=l.target WHERE l.kind='role' AND m.user_id=$1`, uid)
	if err != nil {
		return
	}
	manual := slices.DeleteFunc(slices.Clone(current), func(r string) bool { return slices.Contains(prev, r) })
	linked = slices.DeleteFunc(linked, func(r string) bool { return slices.Contains(manual, r) })
	next := slices.Concat(manual, claimRoles, linked)
	slices.Sort(next)
	next = slices.Compact(next)
	if next == nil {
		next = []string{}
	}
	sorted := slices.Sorted(slices.Values(current))
	if !slices.Equal(sorted, next) {
		rolesChanged = true
		if _, err = tx.Exec(ctx, `UPDATE users SET roles=$2,updated_at=now() WHERE id=$1`, uid, next); err != nil {
			return
		}
		for _, r := range next {
			if !slices.Contains(current, r) {
				log = append(log, change{"role.grant", map[string]any{"role": r, "by": "sign-in sync"}})
			}
		}
		for _, r := range current {
			if !slices.Contains(next, r) {
				log = append(log, change{"role.revoke", map[string]any{"role": r, "by": "sign-in sync"}})
			}
		}
	}
	if _, err = tx.Exec(ctx, `DELETE FROM auth_grants WHERE user_id=$1 AND kind IN ('claim_role','group_role')`, uid); err != nil {
		return
	}
	if _, err = tx.Exec(ctx, `INSERT INTO auth_grants(user_id,kind,target) SELECT $1::uuid,'claim_role',unnest($2::text[]) UNION SELECT $1::uuid,'group_role',unnest($3::text[])`, uid, claimRoles, linked); err != nil {
		return
	}

	// ── teams: linked directly, or needed by a linked channel
	teams, err := collect(ctx, tx, `WITH l AS (SELECT l.* FROM group_links l JOIN group_members m ON m.group_id=l.group_id WHERE m.user_id=$1)
		SELECT id, bool_or(admin) FROM (
			SELECT t.id, l.as_admin AS admin FROM l JOIN teams t ON t.id::text=l.target WHERE l.kind='team'
			UNION ALL SELECT c.team_id, false FROM l JOIN channels c ON c.id::text=l.target WHERE l.kind='channel' AND c.team_id IS NOT NULL) x GROUP BY id`, uid)
	if err != nil {
		return
	}
	teamIDs := []core.ID{}
	for _, w := range teams {
		teamIDs = append(teamIDs, w.id)
		var role string
		var archived bool
		if err = tx.QueryRow(ctx, `SELECT COALESCE((SELECT role FROM team_members WHERE team_id=t.id AND user_id=$2),''), t.archived_at IS NOT NULL FROM teams t WHERE t.id=$1`, w.id, uid).Scan(&role, &archived); err != nil {
			return
		}
		if role == "" && !archived {
			want := "member"
			if w.admin {
				want = "admin"
				if err = grant(ctx, tx, uid, "team_admin", w.id); err != nil {
					return
				}
			}
			if err = ignoreRefusal(tx.AddTeamMember(ctx, w.id, uid, want, "group")); err != nil {
				return
			}
			continue
		}
		if err = syncAdmin(ctx, tx, uid, "team_admin", w, role, `UPDATE team_members SET role=$3 WHERE team_id=$1 AND user_id=$2`, "teamId"); err != nil {
			return
		}
	}
	stale, err := collect(ctx, tx, `SELECT team_id, false FROM team_members WHERE user_id=$1 AND source='group' AND NOT (team_id = ANY($2))`, uid, teamIDs)
	if err != nil {
		return
	}
	for _, w := range stale {
		if err = tx.RemoveTeamMember(ctx, w.id, uid); err != nil {
			return
		}
	}
	// Admin rights that sync gave in teams no longer linked.
	if err = demote(ctx, tx, uid, "team_admin", teamIDs, `UPDATE team_members SET role='member' WHERE team_id=$1 AND user_id=$2 AND role='admin'`, "teamId"); err != nil {
		return
	}

	// ── channels
	channels, err := collect(ctx, tx, `SELECT c.id, bool_or(l.as_admin) FROM group_links l JOIN group_members m ON m.group_id=l.group_id JOIN channels c ON c.id::text=l.target
		WHERE l.kind='channel' AND m.user_id=$1 AND c.team_id IS NOT NULL GROUP BY c.id`, uid)
	if err != nil {
		return
	}
	channelIDs := []core.ID{}
	for _, w := range channels {
		channelIDs = append(channelIDs, w.id)
		var role string
		var archived bool
		if err = tx.QueryRow(ctx, `SELECT COALESCE((SELECT role FROM channel_members WHERE channel_id=c.id AND user_id=$2),''), c.archived_at IS NOT NULL FROM channels c WHERE c.id=$1`, w.id, uid).Scan(&role, &archived); err != nil {
			return
		}
		if role == "" && !archived {
			want := "member"
			if w.admin {
				want = "admin"
				if err = grant(ctx, tx, uid, "channel_admin", w.id); err != nil {
					return
				}
			}
			if err = ignoreRefusal(tx.AddChannelMember(ctx, w.id, uid, want, "group")); err != nil {
				return
			}
			continue
		}
		if err = syncAdmin(ctx, tx, uid, "channel_admin", w, role, `UPDATE channel_members SET role=$3 WHERE channel_id=$1 AND user_id=$2`, "channelId"); err != nil {
			return
		}
	}
	// A team's general channel is kept while the person stays in the team.
	stale, err = collect(ctx, tx, `SELECT m.channel_id, false FROM channel_members m JOIN channels c ON c.id=m.channel_id WHERE m.user_id=$1 AND m.source='group' AND NOT (m.channel_id = ANY($2))
		AND NOT (c.slug='general' AND EXISTS(SELECT 1 FROM team_members t WHERE t.team_id=c.team_id AND t.user_id=$1))`, uid, channelIDs)
	if err != nil {
		return
	}
	for _, w := range stale {
		if err = tx.RemoveChannelMember(ctx, w.id, uid); err != nil {
			return
		}
	}
	err = demote(ctx, tx, uid, "channel_admin", channelIDs, `UPDATE channel_members SET role='member' WHERE channel_id=$1 AND user_id=$2 AND role='admin'`, "channelId")
	return
}

func grant(ctx context.Context, tx *core.Tx, uid core.ID, kind string, target core.ID) error {
	_, err := tx.Exec(ctx, `INSERT INTO auth_grants(user_id,kind,target) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, uid, kind, target.String())
	return err
}

// syncAdmin promotes an existing member when the link says so, and demotes only someone sync promoted.
func syncAdmin(ctx context.Context, tx *core.Tx, uid core.ID, kind string, w wanted, role, update, idKey string) error {
	next := ""
	switch {
	case w.admin && role == "member":
		next = "admin"
		if err := grant(ctx, tx, uid, kind, w.id); err != nil {
			return err
		}
	case !w.admin:
		tag, err := tx.Exec(ctx, `DELETE FROM auth_grants WHERE user_id=$1 AND kind=$2 AND target=$3`, uid, kind, w.id.String())
		if err != nil {
			return err
		}
		if tag.RowsAffected() > 0 && role == "admin" {
			next = "member"
		}
	}
	if next == "" {
		return nil
	}
	if _, err := tx.Exec(ctx, update, w.id, uid, next); err != nil {
		return err
	}
	return tx.Emit(ctx, core.ToUser(uid), "membership.changed", map[string]any{idKey: w.id, "joined": true})
}

func demote(ctx context.Context, tx *core.Tx, uid core.ID, kind string, keep []core.ID, update, idKey string) error {
	keepStr := []string{}
	for _, k := range keep {
		keepStr = append(keepStr, k.String())
	}
	gone, err := stringsOf(ctx, tx, `DELETE FROM auth_grants WHERE user_id=$1 AND kind=$2 AND NOT (target = ANY($3)) RETURNING target`, uid, kind, keepStr)
	if err != nil {
		return err
	}
	for _, t := range gone {
		id, err := core.ParseID(t)
		if err != nil {
			continue
		}
		tag, err := tx.Exec(ctx, update, id, uid)
		if err != nil {
			return err
		}
		if tag.RowsAffected() > 0 {
			if err := tx.Emit(ctx, core.ToUser(uid), "membership.changed", map[string]any{idKey: id, "joined": true}); err != nil {
				return err
			}
		}
	}
	return nil
}

func emitUser(ctx context.Context, tx *core.Tx, uid core.ID) error {
	var u core.WireUser
	if err := tx.QueryRow(ctx, `SELECT `+core.WireUserCols+` FROM users u WHERE u.id=$1`, uid).Scan(u.Dest()...); err != nil {
		return err
	}
	return tx.Emit(ctx, core.ToAll(), "user.updated", map[string]any{"user": u})
}

// SyncGroups applies group links to one person, or to everyone when userID is zero. Call it after changing
// group links or the members of a group.
func SyncGroups(ctx context.Context, app *core.App, userID core.ID) error {
	ids := []core.ID{userID}
	if userID.IsZero() {
		rows, err := app.DB.Query(ctx, `SELECT id FROM users WHERE kind='person' AND deactivated_at IS NULL ORDER BY id`)
		if err != nil {
			return err
		}
		if ids, err = pgx.CollectRows(rows, pgx.RowTo[core.ID]); err != nil {
			return err
		}
	}
	for _, id := range ids {
		var log []change
		err := app.Tx(ctx, func(tx *core.Tx) error {
			if err := tx.LockOrder(ctx); err != nil {
				return err
			}
			var ok bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND kind='person' AND deactivated_at IS NULL)`, id).Scan(&ok); err != nil || !ok {
				return err
			}
			var changed bool
			var err error
			if log, changed, err = syncAccess(ctx, tx, id, nil); err != nil || !changed {
				return err
			}
			return emitUser(ctx, tx, id)
		})
		if err != nil {
			return err
		}
		auditChanges(app, id, log)
	}
	return nil
}
