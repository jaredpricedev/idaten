package core

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// Access rules, in one place:
//   - Private channels, DMs and group messages: members only. System admins get no silent read access; a compliance
//     officer with messages.read_any goes through the export and review endpoints, which are audited.
//   - Public channels: any member of the team who is not a guest may read; posting requires joining.
//   - A channel belongs to one team and may be shared with others (shared_team_ids). People of those teams count as team
//     members there, never as team admins: the channel is run by the team it belongs to.
//   - Attribute rules (access_policy) apply on top of both. A user who stops matching is removed by EnforcePolicy,
//     and every check here re-evaluates the rule, so a stale membership never grants access.

type Policy struct {
	All []Rule `json:"all"`
}
type Rule struct {
	Attr   string   `json:"attr"`
	Op     string   `json:"op"`
	Values []string `json:"values"`
} // op: in | has_all | not_in

func (p *Policy) Allows(attrs map[string][]string) bool {
	if p == nil {
		return true
	}
	for _, r := range p.All {
		have := attrs[r.Attr]
		any := slices.ContainsFunc(have, func(v string) bool { return slices.Contains(r.Values, v) })
		switch r.Op {
		case "in":
			if !any {
				return false
			}
		case "not_in":
			if any {
				return false
			}
		case "has_all":
			for _, v := range r.Values {
				if !slices.Contains(have, v) {
					return false
				}
			}
		default:
			return false // unknown rule: fail closed
		}
	}
	return true
}

type Channel struct {
	ID             ID         `json:"id"`
	TeamID         ID         `json:"teamId"`
	Kind           string     `json:"kind"`
	Slug           string     `json:"slug"`
	Name           string     `json:"name"`
	Purpose        string     `json:"purpose"`
	Header         string     `json:"header"`
	Posting        string     `json:"posting"`
	Classification string     `json:"classification"`
	Policy         *Policy    `json:"accessPolicy"`
	RetentionDays  *int       `json:"retentionDays"`
	CreatorID      ID         `json:"creatorId"`
	ArchivedAt     *time.Time `json:"archivedAt"`
	CreatedAt      time.Time  `json:"createdAt"`
	LastSeq        int64      `json:"lastSeq"`
	LastMessageAt  *time.Time `json:"lastMessageAt"`
	SharedWith     []ID       `json:"sharedTeamIds"` // teams it is shared with, beside TeamID
	ReceiptsSince  *int64     `json:"receiptsSince"` // read receipts cover messages after this seq; nil when off
}

const ChannelCols = `c.id,c.team_id,c.kind,c.slug,c.name,c.purpose,c.header,c.posting,c.classification,c.access_policy,c.retention_days,c.creator_id,c.archived_at,c.created_at,c.last_seq,c.last_message_at,c.shared_team_ids,c.receipts_since`

func (c *Channel) Dest() []any {
	return []any{&c.ID, &c.TeamID, &c.Kind, &c.Slug, &c.Name, &c.Purpose, &c.Header, &c.Posting, &c.Classification, &c.Policy, &c.RetentionDays, &c.CreatorID, &c.ArchivedAt, &c.CreatedAt, &c.LastSeq, &c.LastMessageAt, &c.SharedWith, &c.ReceiptsSince}
}
func (c *Channel) Direct() bool { return c.Kind == "dm" || c.Kind == "group" }

// InTeam reports whether the channel belongs to the team or is shared with it.
func (c *Channel) InTeam(team ID) bool {
	return !team.IsZero() && (c.TeamID == team || slices.Contains(c.SharedWith, team))
}

// TeamHas is the SQL form of InTeam for a channel c and a row t with a team_id.
const TeamHas = `(t.team_id=c.team_id OR t.team_id=ANY(c.shared_team_ids))`

// TeamRoleSQL is the role of $2 in channel c's own team, or "member" for someone from a team it is shared with. The
// second lookup runs only for shared channels.
const TeamRoleSQL = `COALESCE((SELECT t.role FROM team_members t WHERE t.team_id=c.team_id AND t.user_id=$2),
	CASE WHEN c.shared_team_ids<>'{}' AND EXISTS(SELECT 1 FROM team_members t WHERE t.team_id=ANY(c.shared_team_ids) AND t.user_id=$2) THEN 'member' END)`

type ChannelAccess struct {
	Channel                     Channel
	Member                      bool
	Role                        string // channel role when a member
	TeamRole                    string
	CanRead, CanPost, CanManage bool
}
type querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// Decide fills CanRead, CanPost and CanManage from Channel, Member, Role and TeamRole. Callers that load many
// channels in one query use it so that lists and single checks cannot disagree.
func (x *ChannelAccess) Decide(u *User) {
	c := &x.Channel
	inTeam := c.Direct() || x.TeamRole != ""
	allowed := c.Policy.Allows(u.Attributes)
	x.CanRead = allowed && inTeam && (x.Member || (c.Kind == "public" && !u.IsGuest))
	x.CanManage = x.CanRead && !c.Direct() && ((x.Member && x.Role == "admin") || (x.TeamRole == "admin" && (x.Member || c.Kind == "public")))
	x.CanPost = x.CanRead && x.Member && c.ArchivedAt == nil && (c.Posting == "everyone" || x.CanManage)
}

// Access returns what u may do in a channel. It returns NotFound when u may not even know the channel exists.
func (a *App) Access(ctx context.Context, u *User, channelID ID) (*ChannelAccess, error) {
	return AccessVia(ctx, a.DB, u, channelID)
}

func AccessVia(ctx context.Context, q querier, u *User, channelID ID) (*ChannelAccess, error) {
	x := &ChannelAccess{}
	var role, teamRole *string
	err := q.QueryRow(ctx, `SELECT `+ChannelCols+`, cm.role, `+TeamRoleSQL+` FROM channels c
		LEFT JOIN channel_members cm ON cm.channel_id=c.id AND cm.user_id=$2
		WHERE c.id=$1`, channelID, u.ID).Scan(append(x.Channel.Dest(), &role, &teamRole)...)
	if IsNoRows(err) {
		return nil, NotFound("That channel")
	}
	if err != nil {
		return nil, err
	}
	if role != nil {
		x.Member, x.Role = true, *role
	}
	if teamRole != nil {
		x.TeamRole = *teamRole
	}
	x.Decide(u)
	if !x.CanRead {
		return nil, NotFound("That channel")
	}
	return x, nil
}

// CanRead, CanPost and CanManage are Access plus the matching refusal.
func (a *App) CanRead(ctx context.Context, u *User, ch ID) (*ChannelAccess, error) {
	return a.Access(ctx, u, ch)
}
func (a *App) CanPost(ctx context.Context, u *User, ch ID) (*ChannelAccess, error) {
	x, err := a.Access(ctx, u, ch)
	if err != nil {
		return nil, err
	}
	switch {
	case x.Channel.ArchivedAt != nil:
		return nil, Forbidden("This channel is archived. Unarchive it to post.")
	case !x.Member:
		return nil, Forbidden("Join the channel before posting.")
	case !x.CanPost:
		return nil, Forbidden("Only channel admins can post here.")
	}
	return x, nil
}
func (a *App) CanManage(ctx context.Context, u *User, ch ID) (*ChannelAccess, error) {
	x, err := a.Access(ctx, u, ch)
	if err != nil {
		return nil, err
	}
	if !x.CanManage {
		return nil, Forbidden("Only a channel or team admin can change this.")
	}
	return x, nil
}

// TeamRole returns "member", "admin", or NotFound when u is not in the team.
func (a *App) TeamRole(ctx context.Context, u *User, team ID) (string, error) {
	var r string
	err := a.DB.QueryRow(ctx, `SELECT role FROM team_members m JOIN teams t ON t.id=m.team_id WHERE m.team_id=$1 AND m.user_id=$2 AND t.archived_at IS NULL`, team, u.ID).Scan(&r)
	if IsNoRows(err) {
		return "", NotFound("That team")
	}
	return r, err
}
func (a *App) RequireTeamAdmin(ctx context.Context, u *User, team ID) error {
	if u.Can("teams.manage") {
		return nil
	}
	r, err := a.TeamRole(ctx, u, team)
	if err != nil {
		return err
	}
	if r != "admin" {
		return Forbidden("Only a team admin can do this.")
	}
	return nil
}

// ───────── membership. Always use these: they keep sockets, sidebars and access rules in step.

// AddTeamMember also joins the team's default channel (slug "general").
func (t *Tx) AddTeamMember(ctx context.Context, team, user ID, role, source string) error {
	tag, err := t.Exec(ctx, `INSERT INTO team_members(team_id,user_id,role,source) VALUES($1,$2,$3,$4) ON CONFLICT (team_id,user_id) DO UPDATE SET role=CASE WHEN EXCLUDED.role='admin' THEN 'admin' ELSE team_members.role END`, team, user, role, source)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	var guest bool
	var general ID
	if err := t.QueryRow(ctx, `SELECT is_guest FROM users WHERE id=$1`, user).Scan(&guest); err != nil {
		return err
	}
	if err := t.QueryRow(ctx, `SELECT id FROM channels WHERE team_id=$1 AND slug='general'`, team).Scan(&general); err == nil && !guest {
		// An access rule on general keeps the person out of that channel, not out of the team.
		var refused *Error
		if err := t.AddChannelMember(ctx, general, user, "member", source); err != nil && !errors.As(err, &refused) {
			return err
		}
	} else if err != nil && !IsNoRows(err) {
		return err
	}
	if err := t.Emit(ctx, ToUser(user), "membership.changed", map[string]any{"teamId": team, "joined": true}); err != nil {
		return err
	}
	return t.Emit(ctx, ToTeam(team), "team.member_added", map[string]any{"teamId": team, "userId": user})
}

// LosesChannel is true for a channel c that user $2 can only be in because of team $1.
const LosesChannel = `(c.team_id=$1 OR $1=ANY(c.shared_team_ids)) AND NOT EXISTS(SELECT 1 FROM team_members t WHERE t.user_id=$2 AND t.team_id<>$1 AND ` + TeamHas + `)`

// RemoveTeamMember also ends the channel memberships the person had through that team.
func (t *Tx) RemoveTeamMember(ctx context.Context, team, user ID) error {
	if _, err := t.Exec(ctx, `DELETE FROM channel_members m USING channels c WHERE c.id=m.channel_id AND m.user_id=$2 AND `+LosesChannel, team, user); err != nil {
		return err
	}
	tag, err := t.Exec(ctx, `DELETE FROM team_members WHERE team_id=$1 AND user_id=$2`, team, user)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	if err := t.Emit(ctx, ToUser(user), "membership.changed", map[string]any{"teamId": team, "joined": false}); err != nil {
		return err
	}
	return t.Emit(ctx, ToTeam(team), "team.member_removed", map[string]any{"teamId": team, "userId": user})
}

// AddChannelMember refuses anyone outside the channel's teams or outside the channel's access rule.
func (t *Tx) AddChannelMember(ctx context.Context, ch, user ID, role, source string) error {
	var pol *Policy
	var attrs map[string][]string
	var inTeam bool
	var last int64
	var name string
	err := t.QueryRow(ctx, `SELECT c.access_policy,u.attributes,u.username,c.last_seq, c.team_id IS NULL OR EXISTS(SELECT 1 FROM team_members t WHERE t.user_id=u.id AND `+TeamHas+`) FROM channels c, users u WHERE c.id=$1 AND u.id=$2 AND u.deactivated_at IS NULL`, ch, user).Scan(&pol, &attrs, &name, &last, &inTeam)
	if IsNoRows(err) {
		return NotFound("That channel or person")
	}
	if err != nil {
		return err
	}
	if !inTeam {
		return BadRequest("@%s is not in a team that has this channel. Add them to the team first.", name)
	}
	if !pol.Allows(attrs) {
		return Forbidden("@%s does not meet this channel's access rule.", name)
	}
	tag, err := t.Exec(ctx, `INSERT INTO channel_members(channel_id,user_id,role,source,last_read_seq) VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, ch, user, role, source, last)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	if err := t.Emit(ctx, ToUser(user), "membership.changed", map[string]any{"channelId": ch, "joined": true}); err != nil {
		return err
	}
	return t.Emit(ctx, ToChannel(ch), "channel.member_added", map[string]any{"channelId": ch, "userId": user})
}
func (t *Tx) RemoveChannelMember(ctx context.Context, ch, user ID) error {
	tag, err := t.Exec(ctx, `DELETE FROM channel_members WHERE channel_id=$1 AND user_id=$2`, ch, user)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	if err := t.Emit(ctx, ToUser(user), "membership.changed", map[string]any{"channelId": ch, "joined": false}); err != nil {
		return err
	}
	return t.Emit(ctx, ToChannel(ch), "channel.member_removed", map[string]any{"channelId": ch, "userId": user})
}

// EnforcePolicy removes members who no longer satisfy access rules. Pass a user (attributes changed) or a channel (rule changed).
func (t *Tx) EnforcePolicy(ctx context.Context, user, channel ID) (removed int, err error) {
	rows, err := t.Query(ctx, `SELECT m.channel_id,m.user_id,c.access_policy,u.attributes FROM channel_members m JOIN channels c ON c.id=m.channel_id JOIN users u ON u.id=m.user_id
		WHERE c.access_policy IS NOT NULL AND ($1::uuid IS NULL OR m.user_id=$1) AND ($2::uuid IS NULL OR m.channel_id=$2)`, nullID(user), nullID(channel))
	if err != nil {
		return 0, err
	}
	type pair struct{ c, u ID }
	var out []pair
	var p pair
	var pol *Policy
	var attrs map[string][]string
	for rows.Next() {
		pol, attrs = nil, nil
		if err := rows.Scan(&p.c, &p.u, &pol, &attrs); err != nil {
			rows.Close()
			return 0, err
		}
		if !pol.Allows(attrs) {
			out = append(out, p)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, p := range out {
		if err := t.RemoveChannelMember(ctx, p.c, p.u); err != nil {
			return 0, err
		}
	}
	return len(out), nil
}
