package chat

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/jackc/pgx/v5"
	"idaten/internal/core"
)

// myChannel is the wire shape MyChannel: a channel plus the caller's own state.
type myChannel struct {
	core.Channel
	Role         string    `json:"role"`
	LastReadSeq  int64     `json:"lastReadSeq"`
	Unread       int       `json:"unread"`
	MentionCount int       `json:"mentionCount"`
	Notify       string    `json:"notify"`
	Muted        bool      `json:"muted"`
	Hidden       bool      `json:"hidden"`
	CanPost      bool      `json:"canPost"`
	CanManage    bool      `json:"canManage"`
	MemberIDs    []core.ID `json:"memberIds"`
	LiveCallID   core.ID   `json:"liveCallId"`
	Edited       int       `json:"edited"`
}

// unreadSQL counts what other people posted in the channel since the membership row cm was read, stopping at 100.
// Joins, renames and other system messages do not make a channel unread. The channel and the place are compared and ordered
// as a pair: otherwise PostgreSQL may read all messages of the server, expecting to find 100 of this channel soon.
const unreadSQL = `(SELECT count(*) FROM (SELECT 1 FROM messages m WHERE (m.channel_id,m.seq)>(cm.channel_id,cm.last_read_seq) AND (m.channel_id,m.seq)<=(cm.channel_id,9223372036854775807)
 AND (m.root_id IS NULL OR m.props ? 'broadcast') AND m.deleted_at IS NULL AND m.kind<>'system' AND m.user_id<>cm.user_id ORDER BY m.channel_id, m.seq LIMIT 100) q)`

const liveCallSQL = `(SELECT id FROM calls WHERE channel_id=c.id AND ended_at IS NULL)`

// myChannels returns the caller's memberships, or only one of them when only is set. Channels an access rule
// now excludes are left out even if the membership row is still there.
func myChannels(ctx context.Context, app *core.App, u *core.User, only core.ID) ([]myChannel, error) {
	rows, err := app.DB.Query(ctx, `SELECT `+core.ChannelCols+`, cm.role, COALESCE(`+strings.ReplaceAll(core.TeamRoleSQL, "$2", "cm.user_id")+`,''), cm.last_read_seq, cm.mention_count, cm.notify, cm.muted, cm.hidden, `+
		unreadSQL+`, CASE WHEN c.team_id IS NULL THEN ARRAY(SELECT x.user_id FROM channel_members x WHERE x.channel_id=c.id ORDER BY x.user_id) ELSE '{}'::uuid[] END, `+liveCallSQL+`, `+editedSQL+`
		FROM channel_members cm JOIN channels c ON c.id=cm.channel_id
		LEFT JOIN teams t ON t.id=c.team_id
		WHERE cm.user_id=$1 AND ($2::uuid IS NULL OR cm.channel_id=$2) AND t.archived_at IS NULL
		ORDER BY c.name, c.id`, u.ID, only)
	if err != nil {
		return nil, err
	}
	out := []myChannel{}
	for rows.Next() {
		m := myChannel{}
		x := core.ChannelAccess{Member: true}
		if err := rows.Scan(append(x.Channel.Dest(), &x.Role, &x.TeamRole, &m.LastReadSeq, &m.MentionCount, &m.Notify, &m.Muted, &m.Hidden, &m.Unread, &m.MemberIDs, &m.LiveCallID, &m.Edited)...); err != nil {
			rows.Close()
			return nil, err
		}
		x.Decide(u)
		if !x.CanRead {
			continue
		}
		m.Channel, m.Role, m.CanPost, m.CanManage = x.Channel, x.Role, x.CanPost, x.CanManage
		if m.MemberIDs == nil {
			m.MemberIDs = []core.ID{}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// oneChannel is MyChannel for one id. A public channel the caller has not joined comes back with no unread state
// and canPost false. It returns NotFound when the caller may not read the channel.
func oneChannel(ctx context.Context, app *core.App, u *core.User, id core.ID) (*myChannel, error) {
	x, err := app.CanRead(ctx, u, id)
	if err != nil {
		return nil, err
	}
	if x.Member {
		list, err := myChannels(ctx, app, u, id)
		if err != nil {
			return nil, err
		}
		if len(list) == 1 {
			return &list[0], nil
		}
		return nil, core.NotFound("That channel")
	}
	m := &myChannel{Channel: x.Channel, LastReadSeq: x.Channel.LastSeq, Notify: "default", CanManage: x.CanManage, MemberIDs: []core.ID{}}
	err = app.DB.QueryRow(ctx, `SELECT `+liveCallSQL+` FROM channels c WHERE c.id=$1`, id).Scan(&m.LiveCallID)
	return m, err
}

type me struct {
	core.WireUser
	Permissions   []string        `json:"permissions"`
	Prefs         json.RawMessage `json:"prefs"`
	TermsRequired *terms          `json:"termsRequired"`
	AuthSource    string          `json:"authSource"`
	JiraLinked    bool            `json:"jiraLinked"`
}
type terms struct {
	ID   core.ID `json:"id"`
	Body string  `json:"body"`
}

type emoji struct {
	Name   string  `json:"name"`
	FileID core.ID `json:"fileId"`
}

type bootstrap struct {
	Me           me                    `json:"me"`
	Teams        []team                `json:"teams"`
	Channels     []myChannel           `json:"channels"`
	Sections     map[core.ID][]section `json:"sections"`
	Users        []core.WireUser       `json:"users"`
	Drafts       []draft               `json:"drafts"`
	Groups       []group               `json:"groups"`
	Emoji        []emoji               `json:"emoji"`
	EventID      int64                 `json:"eventId"`
	ThreadUnread int                   `json:"threadUnread"`
	CatchUpCount int                   `json:"catchUpCount"`
}

// rows collects a query into a non-nil slice using dest to name the scan targets.
func collect[T any](ctx context.Context, app *core.App, dest func(*T) []any, sql string, args ...any) ([]T, error) {
	rows, err := app.DB.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (v T, err error) { err = r.Scan(dest(&v)...); return })
	if out == nil {
		out = []T{}
	}
	return out, err
}

func registerBootstrap(app *core.App) {
	app.Handle("GET /api/v1/bootstrap", func(c *core.Ctx) error {
		ctx, u := c.Context(), c.User
		b := bootstrap{Sections: map[core.ID][]section{}}
		// Read the resume point first: anything that changes while the rest loads is replayed by the socket.
		if err := app.DB.QueryRow(ctx, `SELECT COALESCE(max(id),0) FROM events`).Scan(&b.EventID); err != nil {
			return err
		}
		if err := loadMe(ctx, app, u, &b.Me); err != nil {
			return err
		}
		var err error
		if b.Teams, err = teams(ctx, app, u, `t.archived_at IS NULL AND EXISTS(SELECT 1 FROM team_members x WHERE x.team_id=t.id AND x.user_id=$1)`); err != nil {
			return err
		}
		if b.Channels, err = myChannels(ctx, app, u, core.ID{}); err != nil {
			return err
		}
		people := []core.ID{u.ID}
		for _, ch := range b.Channels {
			people = append(people, ch.MemberIDs...)
		}
		if b.Users, err = collect(ctx, app, (*core.WireUser).Dest, `SELECT `+core.WireUserCols+` FROM users u WHERE u.id=ANY($1) ORDER BY u.username`, people); err != nil {
			return err
		}
		secs, err := sections(ctx, app, u.ID, core.ID{})
		if err != nil {
			return err
		}
		for _, s := range secs {
			b.Sections[s.teamID] = append(b.Sections[s.teamID], s)
		}
		if b.Drafts, err = draftsFor(ctx, app, u); err != nil {
			return err
		}
		if b.Drafts == nil {
			b.Drafts = []draft{}
		}
		b.Groups = []group{}
		if !u.IsGuest {
			if b.Groups, err = groups(ctx, app, `g.mentionable`); err != nil {
				return err
			}
		}
		if b.Emoji, err = collect(ctx, app, func(e *emoji) []any { return []any{&e.Name, &e.FileID} }, `SELECT name,file_id FROM custom_emoji ORDER BY name`); err != nil {
			return err
		}
		_, ids, err := readable(ctx, app.DB, u)
		if err != nil {
			return err
		}
		if b.ThreadUnread, err = threadUnreadCount(ctx, app, u, ids); err != nil {
			return err
		}
		if b.CatchUpCount, err = catchUpCount(ctx, app, u, ids); err != nil {
			return err
		}
		return c.OK(b)
	})
}

func loadMe(ctx context.Context, app *core.App, u *core.User, m *me) error {
	var tid *core.ID
	var body *string
	err := app.DB.QueryRow(ctx, `SELECT `+core.WireUserCols+`, u.prefs, u.auth_source,
		EXISTS(SELECT 1 FROM jira_accounts j WHERE j.user_id=u.id), tos.id, tos.body
		FROM users u LEFT JOIN LATERAL (SELECT id,body FROM terms_of_service ORDER BY created_at DESC, id DESC LIMIT 1) tos
		  ON u.kind='person' AND u.terms_accepted_id IS DISTINCT FROM tos.id
		WHERE u.id=$1`, u.ID).Scan(append(m.WireUser.Dest(), &m.Prefs, &m.AuthSource, &m.JiraLinked, &tid, &body)...)
	if tid != nil && body != nil {
		m.TermsRequired = &terms{*tid, *body}
	}
	m.Permissions = u.Permissions
	if m.Permissions == nil {
		m.Permissions = []string{}
	}
	return err
}
