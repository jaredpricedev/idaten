package auth

import (
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"idaten/internal/core"

	"github.com/jackc/pgx/v5"
)

type terms struct {
	ID   core.ID `json:"id"`
	Body string  `json:"body"`
}

// me is the Me type in web/src/api/types.ts.
type me struct {
	core.WireUser
	Permissions   []string        `json:"permissions"`
	Prefs         json.RawMessage `json:"prefs"`
	TermsRequired *terms          `json:"termsRequired"`
	AuthSource    string          `json:"authSource"`
	JiraLinked    bool            `json:"jiraLinked"`
}

func (s *service) loadMe(c *core.Ctx) (*me, error) {
	ctx := c.Context()
	m := &me{Permissions: c.User.Permissions}
	err := s.app.DB.QueryRow(ctx, `SELECT `+core.WireUserCols+`, u.prefs, u.auth_source, EXISTS(SELECT 1 FROM jira_accounts j WHERE j.user_id=u.id) FROM users u WHERE u.id=$1`, c.User.ID).
		Scan(append(m.Dest(), &m.Prefs, &m.AuthSource, &m.JiraLinked)...)
	if err != nil {
		return nil, err
	}
	if m.Permissions == nil {
		m.Permissions = []string{}
	}
	if m.Roles == nil {
		m.Roles = []string{}
	}
	if c.User.Kind == "person" {
		t := &terms{}
		err = s.app.DB.QueryRow(ctx, `SELECT id,body FROM terms_of_service ORDER BY created_at DESC, id DESC LIMIT 1`).Scan(&t.ID, &t.Body)
		if err == nil && t.ID != c.User.TermsID && strings.TrimSpace(t.Body) != "" {
			m.TermsRequired = t
		} else if err != nil && !core.IsNoRows(err) {
			return nil, err
		}
	}
	return m, nil
}

func (s *service) me(c *core.Ctx) error {
	m, err := s.loadMe(c)
	if err != nil {
		return err
	}
	return c.OK(m)
}

func (s *service) patchMe(c *core.Ctx) error {
	var in struct {
		Title       *string                    `json:"title"`
		Timezone    *string                    `json:"timezone"`
		DisplayName *string                    `json:"displayName"`
		Prefs       map[string]json.RawMessage `json:"prefs"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	if in.Title != nil && utf8.RuneCountInString(*in.Title) > 128 {
		return core.Invalid("title", "Use 128 characters or fewer for your title.")
	}
	if in.Timezone != nil {
		if _, err := time.LoadLocation(*in.Timezone); err != nil || *in.Timezone == "" || *in.Timezone == "Local" {
			return core.Invalid("timezone", "Choose a time zone such as Europe/Berlin or America/Chicago.")
		}
	}
	if in.DisplayName != nil {
		var source string
		if err := s.app.DB.QueryRow(c.Context(), `SELECT auth_source FROM users WHERE id=$1`, c.User.ID).Scan(&source); err != nil {
			return err
		}
		if source != "local" {
			return core.Invalid("displayName", "Your name comes from your sign-in account. Change it there.")
		}
		*in.DisplayName = strings.TrimSpace(*in.DisplayName)
		if n := utf8.RuneCountInString(*in.DisplayName); n == 0 || n > 128 {
			return core.Invalid("displayName", "Enter a name of 1 to 128 characters.")
		}
	}
	// A preference set to null is removed, which returns it to the default.
	set, unset := map[string]json.RawMessage{}, []string{}
	for k, v := range in.Prefs {
		if string(v) == "null" {
			unset = append(unset, k)
		} else {
			set[k] = v
		}
	}
	ctx := c.Context()
	err := s.app.Tx(ctx, func(tx *core.Tx) error {
		var prefs json.RawMessage
		var size int
		if err := tx.QueryRow(ctx, `UPDATE users SET title=COALESCE($2,title), timezone=COALESCE($3,timezone), display_name=COALESCE($4,display_name), prefs=(prefs || $5::jsonb) - $6::text[], updated_at=now()
			WHERE id=$1 RETURNING prefs, octet_length(prefs::text)`, c.User.ID, in.Title, in.Timezone, in.DisplayName, set, unset).Scan(&prefs, &size); err != nil {
			return err
		}
		if size > 32<<10 {
			return core.Invalid("prefs", "Your preferences are too large. Remove some keywords.")
		}
		if in.Prefs != nil {
			if err := tx.Emit(ctx, core.ToUser(c.User.ID), "prefs.changed", map[string]any{"prefs": prefs}); err != nil {
				return err
			}
		}
		if in.Title != nil || in.Timezone != nil || in.DisplayName != nil {
			return emitUser(ctx, tx, c.User.ID)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return s.me(c)
}

func (s *service) putStatus(c *core.Ctx) error {
	var in struct {
		ManualStatus string     `json:"manualStatus"`
		Emoji        string     `json:"emoji"`
		Text         string     `json:"text"`
		Until        *time.Time `json:"until"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	switch in.ManualStatus {
	case "", "away", "dnd", "offline":
	default:
		return core.Invalid("manualStatus", "Choose away, do not disturb, offline or automatic.")
	}
	if utf8.RuneCountInString(in.Emoji) > 64 {
		return core.Invalid("emoji", "Choose one emoji.")
	}
	if utf8.RuneCountInString(in.Text) > 100 {
		return core.Invalid("text", "Use 100 characters or fewer for your status.")
	}
	if in.Until != nil && !in.Until.After(time.Now()) {
		return core.Invalid("until", "Choose a time in the future.")
	}
	ctx := c.Context()
	err := s.app.Tx(ctx, func(tx *core.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE users SET manual_status=$2,status_emoji=$3,status_text=$4,status_until=$5,updated_at=now() WHERE id=$1`,
			c.User.ID, in.ManualStatus, in.Emoji, strings.TrimSpace(in.Text), in.Until); err != nil {
			return err
		}
		return emitUser(ctx, tx, c.User.ID)
	})
	if err != nil {
		return err
	}
	return s.me(c)
}

func (s *service) acceptTerms(c *core.Ctx) error {
	var in struct {
		ID core.ID `json:"id"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	if c.Session == nil {
		return core.Forbidden("Sign in with a browser to accept the terms.")
	}
	tag, err := s.app.DB.Exec(c.Context(), `UPDATE users SET terms_accepted_id=$2, terms_accepted_at=now()
		WHERE id=$1 AND $2=(SELECT id FROM terms_of_service ORDER BY created_at DESC, id DESC LIMIT 1)`, c.User.ID, in.ID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return core.Conflict("The terms changed. Reload the page and read the new ones.")
	}
	s.app.Audit(c, "terms.accept", "terms", in.ID.String(), nil, "success")
	return c.NoContent()
}

type sessionInfo struct {
	ID         core.ID   `json:"id"`
	UserAgent  string    `json:"userAgent"`
	IP         string    `json:"ip"`
	CreatedAt  time.Time `json:"createdAt"`
	LastSeenAt time.Time `json:"lastSeenAt"`
	Current    bool      `json:"current"`
}

func list[T any](c *core.Ctx, items []T, err error) error {
	if err != nil {
		return err
	}
	if items == nil {
		items = []T{}
	}
	return c.OK(map[string]any{"items": items, "nextCursor": ""})
}

func (s *service) listSessions(c *core.Ctx) error {
	var current core.ID
	if c.Session != nil {
		current = c.Session.ID
	}
	rows, err := s.app.DB.Query(c.Context(), `SELECT id,user_agent,ip,created_at,last_seen_at,COALESCE(id=$2,false) FROM sessions WHERE user_id=$1 AND expires_at>now() ORDER BY last_seen_at DESC`, c.User.ID, current)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[sessionInfo])
	return list(c, items, err)
}

func (s *service) deleteSession(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	ctx := c.Context()
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM sessions WHERE id=$1 AND user_id=$2`, id, c.User.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return core.NotFound("That session")
		}
		return revoked(ctx, tx, c.User.ID, id)
	})
	if err != nil {
		return err
	}
	s.app.Audit(c, "session.delete", "session", id.String(), nil, "success")
	return c.NoContent()
}

type accessToken struct {
	ID         core.ID    `json:"id"`
	Name       string     `json:"name"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
	ExpiresAt  *time.Time `json:"expiresAt"`
	CreatedAt  time.Time  `json:"createdAt"`
	Token      string     `json:"token,omitempty"`
}

func (s *service) listTokens(c *core.Ctx) error {
	rows, err := s.app.DB.Query(c.Context(), `SELECT id,name,last_used_at,expires_at,created_at,'' FROM access_tokens WHERE user_id=$1 ORDER BY created_at DESC`, c.User.ID)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[accessToken])
	return list(c, items, err)
}

const maxTokens = 50

func (s *service) createToken(c *core.Ctx) error {
	// A leaked token must not be able to make itself permanent.
	if c.Session == nil {
		return core.Forbidden("Sign in with a browser to create access tokens.")
	}
	var in struct {
		Name      string     `json:"name"`
		ExpiresAt *time.Time `json:"expiresAt"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	in.Name = strings.TrimSpace(in.Name)
	if n := utf8.RuneCountInString(in.Name); n == 0 || n > 100 {
		return core.Invalid("name", "Name the token, so you know what to delete later (up to 100 characters).")
	}
	if in.ExpiresAt != nil && !in.ExpiresAt.After(time.Now()) {
		return core.Invalid("expiresAt", "Choose a time in the future.")
	}
	secret, hash := core.Token("mst_")
	t := accessToken{ID: core.NewID(), Name: in.Name, ExpiresAt: in.ExpiresAt, Token: secret}
	err := s.app.DB.QueryRow(c.Context(), `INSERT INTO access_tokens(id,user_id,token_hash,name,expires_at) SELECT $1,$2,$3,$4,$5
		WHERE (SELECT count(*) FROM access_tokens WHERE user_id=$2) < $6 RETURNING created_at`, t.ID, c.User.ID, hash, t.Name, t.ExpiresAt, maxTokens).Scan(&t.CreatedAt)
	if core.IsNoRows(err) {
		return core.Conflict("You already have %d tokens. Delete one you no longer use.", maxTokens)
	}
	if err != nil {
		return err
	}
	s.app.Audit(c, "token.create", "token", t.ID.String(), map[string]any{"name": t.Name, "expiresAt": t.ExpiresAt}, "success")
	return c.OK(t)
}

func (s *service) deleteToken(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	ctx := c.Context()
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM access_tokens WHERE id=$1 AND user_id=$2`, id, c.User.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return core.NotFound("That token")
		}
		return revoked(ctx, tx, c.User.ID, id) // closes sockets opened with it
	})
	if err != nil {
		return err
	}
	s.app.Audit(c, "token.delete", "token", id.String(), nil, "success")
	return c.NoContent()
}
