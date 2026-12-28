package integrations

import (
	"context"
	"regexp"
	"strings"
	"time"

	"muster/internal/core"

	"github.com/jackc/pgx/v5"
)

type accessToken struct {
	ID         core.ID    `json:"id"`
	Name       string     `json:"name"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
	ExpiresAt  *time.Time `json:"expiresAt"`
	CreatedAt  time.Time  `json:"createdAt"`
	Token      string     `json:"token,omitempty"`
}
type botAccount struct {
	User    core.WireUser `json:"user"`
	OwnerID core.ID       `json:"ownerId"`
	Tokens  []accessToken `json:"tokens"`
}

func (s *service) botRoutes() {
	a := s.app
	a.Handle("GET /api/v1/bots", s.listBots, core.NoGuests())
	a.Handle("POST /api/v1/bots", s.createBot, core.Perm("integrations.manage"))
	a.Handle("PATCH /api/v1/bots/{id}", s.updateBot, core.NoGuests())
	a.Handle("DELETE /api/v1/bots/{id}", s.deleteBot, core.NoGuests())
	a.Handle("POST /api/v1/bots/{id}/tokens", s.createBotToken, core.NoGuests())
	a.Handle("DELETE /api/v1/bots/{id}/tokens/{tid}", s.deleteBotToken, core.NoGuests())
}

// bots lists bots with an owner; the system accounts have none and are never shown here.
func (s *service) bots(ctx context.Context, id, owner core.ID) ([]botAccount, error) {
	rows, err := s.app.DB.Query(ctx, `SELECT `+core.WireUserCols+`,u.owner_id FROM users u WHERE u.kind='bot' AND u.owner_id IS NOT NULL
		AND ($1::uuid IS NULL OR u.id=$1) AND ($2::uuid IS NULL OR u.owner_id=$2) ORDER BY u.username`, id, owner)
	if err != nil {
		return nil, err
	}
	bots, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (b botAccount, err error) {
		b.Tokens = []accessToken{}
		err = r.Scan(append(b.User.Dest(), &b.OwnerID)...)
		return
	})
	if err != nil {
		return nil, err
	}
	index := map[core.ID]int{}
	ids := []core.ID{}
	for i, b := range bots {
		index[b.User.ID] = i
		ids = append(ids, b.User.ID)
	}
	rows, err = s.app.DB.Query(ctx, `SELECT user_id,id,name,last_used_at,expires_at,created_at FROM access_tokens WHERE user_id=ANY($1) ORDER BY created_at`, ids)
	if err != nil {
		return nil, err
	}
	var user core.ID
	var t accessToken
	_, err = pgx.ForEachRow(rows, []any{&user, &t.ID, &t.Name, &t.LastUsedAt, &t.ExpiresAt, &t.CreatedAt}, func() error {
		bots[index[user]].Tokens = append(bots[index[user]].Tokens, t)
		return nil
	})
	return bots, err
}

func (s *service) listBots(c *core.Ctx) error {
	owner := c.User.ID
	if c.User.Can("integrations.manage") {
		owner = core.ID{}
	}
	bots, err := s.bots(c.Context(), core.ID{}, owner)
	if err != nil {
		return err
	}
	if bots == nil {
		bots = []botAccount{}
	}
	return c.OK(map[string]any{"items": bots, "nextCursor": ""})
}

// loadBot returns a bot the caller owns or manages.
func (s *service) loadBot(c *core.Ctx) (*botAccount, error) {
	id, err := c.ParamID("id")
	if err != nil {
		return nil, err
	}
	bots, err := s.bots(c.Context(), id, core.ID{})
	if err != nil {
		return nil, err
	}
	if len(bots) == 0 || (bots[0].OwnerID != c.User.ID && !c.User.Can("integrations.manage")) {
		return nil, core.NotFound("That bot")
	}
	// A bot's token must not be able to mint more tokens or change bots.
	if c.User.Kind == "bot" {
		return nil, core.Forbidden("Bots cannot manage bots.")
	}
	return &bots[0], nil
}

var botName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

func (s *service) createBot(c *core.Ctx) error {
	if c.User.Kind == "bot" {
		return core.Forbidden("Bots cannot manage bots.")
	}
	var in struct {
		Username    string `json:"username"`
		DisplayName string `json:"displayName"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	in.Username = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(in.Username), "@"))
	switch {
	case !botName.MatchString(in.Username):
		return core.Invalid("username", "Use up to 64 letters, numbers, dots, hyphens or underscores, starting with a letter or number.")
	case systemBots[in.Username] != "" || in.Username == "channel" || in.Username == "here" || in.Username == "all":
		return core.Invalid("username", "That name is reserved.")
	}
	id := core.NewID()
	tag, err := s.app.DB.Exec(c.Context(), `INSERT INTO users(id,username,email,display_name,kind,auth_source,owner_id) VALUES($1,$2,$3,$4,'bot','bot',$5) ON CONFLICT DO NOTHING`,
		id, in.Username, in.Username+"@bots.invalid", clip(strings.TrimSpace(in.DisplayName), 64), c.User.ID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return core.Conflict("@%s is already taken.", in.Username)
	}
	s.app.Audit(c, "bot.create", "user", id.String(), map[string]any{"username": in.Username}, "")
	bots, err := s.bots(c.Context(), id, core.ID{})
	if err != nil {
		return err
	}
	return c.JSON(201, bots[0])
}

func (s *service) updateBot(c *core.Ctx) error {
	b, err := s.loadBot(c)
	if err != nil {
		return err
	}
	var in struct {
		DisplayName *string  `json:"displayName"`
		Deactivated *bool    `json:"deactivated"`
		OwnerID     *core.ID `json:"ownerId"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	ctx := c.Context()
	// Whoever switched the bot off may have been an admin, so its owner cannot switch it on again.
	if in.Deactivated != nil && !*in.Deactivated && b.User.DeactivatedAt != nil && !c.User.Can("integrations.manage") {
		return core.Forbidden("Only an integration manager can switch a bot back on.")
	}
	if in.DisplayName != nil {
		*in.DisplayName = clip(strings.TrimSpace(*in.DisplayName), 64)
	}
	if in.OwnerID != nil {
		if !c.User.Can("integrations.manage") {
			return core.Forbidden("Only an integration manager can change a bot's owner.")
		}
		var person bool
		if err := s.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND kind='person' AND deactivated_at IS NULL)`, *in.OwnerID).Scan(&person); err != nil {
			return err
		}
		if !person {
			return core.Invalid("ownerId", "Choose an active person.")
		}
	}
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE users SET display_name=COALESCE($2,display_name), owner_id=COALESCE($3,owner_id),
			deactivated_at=CASE WHEN $4::boolean IS NULL THEN deactivated_at WHEN $4 THEN COALESCE(deactivated_at,now()) END, updated_at=now() WHERE id=$1`,
			b.User.ID, in.DisplayName, in.OwnerID, in.Deactivated); err != nil {
			return err
		}
		if in.Deactivated != nil && *in.Deactivated {
			if err := signOut(ctx, tx, b.User.ID); err != nil {
				return err
			}
		}
		var u core.WireUser
		if err := tx.QueryRow(ctx, `SELECT `+core.WireUserCols+` FROM users u WHERE u.id=$1`, b.User.ID).Scan(u.Dest()...); err != nil {
			return err
		}
		return tx.Emit(ctx, core.ToAll(), "user.updated", map[string]any{"user": u})
	})
	if err != nil {
		return err
	}
	s.app.Audit(c, "bot.update", "user", b.User.ID.String(), map[string]any{"deactivated": in.Deactivated, "owner": in.OwnerID}, "")
	bots, err := s.bots(ctx, b.User.ID, core.ID{})
	if err != nil {
		return err
	}
	return c.OK(bots[0])
}

// signOut deletes a bot's tokens and closes the sockets opened with them.
func signOut(ctx context.Context, tx *core.Tx, bot core.ID) error {
	if _, err := tx.Exec(ctx, `DELETE FROM access_tokens WHERE user_id=$1`, bot); err != nil {
		return err
	}
	return tx.Emit(ctx, core.ToUser(bot), "session.revoked", map[string]any{"sessionId": nil})
}

// deleteBot switches the bot off and revokes its tokens. Its messages stay, so the account is kept.
func (s *service) deleteBot(c *core.Ctx) error {
	b, err := s.loadBot(c)
	if err != nil {
		return err
	}
	ctx := c.Context()
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE users SET deactivated_at=COALESCE(deactivated_at,now()), updated_at=now() WHERE id=$1`, b.User.ID); err != nil {
			return err
		}
		return signOut(ctx, tx, b.User.ID)
	})
	if err != nil {
		return err
	}
	s.app.Audit(c, "bot.delete", "user", b.User.ID.String(), map[string]any{"username": b.User.Username}, "")
	return c.NoContent()
}

func (s *service) createBotToken(c *core.Ctx) error {
	b, err := s.loadBot(c)
	if err != nil {
		return err
	}
	if b.User.DeactivatedAt != nil {
		return core.Conflict("This bot is switched off. Turn it on before creating a token.")
	}
	var in struct {
		Name      string     `json:"name"`
		ExpiresAt *time.Time `json:"expiresAt"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	if in.Name = strings.TrimSpace(in.Name); in.Name == "" || len(in.Name) > 64 {
		return core.Invalid("name", "Enter a name of up to 64 characters.")
	}
	if in.ExpiresAt != nil && in.ExpiresAt.Before(time.Now()) {
		return core.Invalid("expiresAt", "Choose a time in the future.")
	}
	secret, hash := core.Token("mst_") // auth accepts only this prefix
	t := accessToken{ID: core.NewID(), Name: in.Name, ExpiresAt: in.ExpiresAt, CreatedAt: time.Now().UTC(), Token: secret}
	if _, err := s.app.DB.Exec(c.Context(), `INSERT INTO access_tokens(id,user_id,token_hash,name,expires_at) VALUES($1,$2,$3,$4,$5)`, t.ID, b.User.ID, hash, t.Name, t.ExpiresAt); err != nil {
		return err
	}
	s.app.Audit(c, "bot.token.create", "user", b.User.ID.String(), map[string]any{"token": t.ID, "name": t.Name}, "")
	return c.JSON(201, t)
}

func (s *service) deleteBotToken(c *core.Ctx) error {
	b, err := s.loadBot(c)
	if err != nil {
		return err
	}
	tid, err := c.ParamID("tid")
	if err != nil {
		return err
	}
	ctx := c.Context()
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM access_tokens WHERE id=$1 AND user_id=$2`, tid, b.User.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return core.NotFound("That token")
		}
		return tx.Emit(ctx, core.ToUser(b.User.ID), "session.revoked", map[string]any{"sessionId": tid})
	})
	if err != nil {
		return err
	}
	s.app.Audit(c, "bot.token.delete", "user", b.User.ID.String(), map[string]any{"token": tid}, "")
	return c.NoContent()
}
