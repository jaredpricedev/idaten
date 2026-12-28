package core

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// WireUser is how a person appears to other people. Never add attributes, roles' permissions or auth details here.
type WireUser struct {
	ID            ID         `json:"id"`
	Username      string     `json:"username"`
	DisplayName   string     `json:"displayName"`
	Email         string     `json:"email"`
	Title         string     `json:"title"`
	Kind          string     `json:"kind"`
	IsGuest       bool       `json:"isGuest"`
	Roles         []string   `json:"roles"`
	AvatarFileID  ID         `json:"avatarFileId"`
	Presence      string     `json:"presence"`
	StatusEmoji   string     `json:"statusEmoji"`
	StatusText    string     `json:"statusText"`
	StatusUntil   *time.Time `json:"statusUntil"`
	Timezone      string     `json:"timezone"`
	DeactivatedAt *time.Time `json:"deactivatedAt"`
}

// PresenceCase yields online, away, dnd or offline for users u.
const PresenceCase = `CASE WHEN u.manual_status<>'' AND (u.status_until IS NULL OR u.status_until>now()) THEN u.manual_status
 WHEN EXISTS(SELECT 1 FROM connections x WHERE x.user_id=u.id AND x.active AND x.updated_at>now()-interval '75 seconds') THEN 'online'
 WHEN EXISTS(SELECT 1 FROM connections x WHERE x.user_id=u.id AND x.updated_at>now()-interval '75 seconds') THEN 'away' ELSE 'offline' END`

// WireUserCols selects from users u, in the order of Dest.
const WireUserCols = `u.id,u.username,u.display_name,u.email,u.title,u.kind,u.is_guest,u.roles,u.avatar_file,` + PresenceCase + `,
 CASE WHEN u.status_until IS NULL OR u.status_until>now() THEN u.status_emoji ELSE '' END, CASE WHEN u.status_until IS NULL OR u.status_until>now() THEN u.status_text ELSE '' END,u.status_until,u.timezone,u.deactivated_at`

func (u *WireUser) Dest() []any {
	return []any{&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Title, &u.Kind, &u.IsGuest, &u.Roles, &u.AvatarFileID, &u.Presence, &u.StatusEmoji, &u.StatusText, &u.StatusUntil, &u.Timezone, &u.DeactivatedAt}
}

// WireUsers loads people by id; order is not kept, unknown ids are skipped.
func (a *App) WireUsers(ctx context.Context, ids ...ID) ([]WireUser, error) {
	rows, err := a.DB.Query(ctx, `SELECT `+WireUserCols+` FROM users u WHERE u.id=ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (u WireUser, err error) { err = r.Scan(u.Dest()...); return })
}
