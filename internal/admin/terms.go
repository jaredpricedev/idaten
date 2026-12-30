package admin

import (
	"strings"
	"time"

	"idaten/internal/core"
)

type terms struct {
	ID        core.ID   `json:"id"`
	Body      string    `json:"body"`
	CreatorID core.ID   `json:"creatorId"`
	CreatedAt time.Time `json:"createdAt"`
	Accepted  int       `json:"accepted"` // active people who accepted this version
}

func (t *terms) dest() []any {
	return []any{&t.ID, &t.Body, &t.CreatorID, &t.CreatedAt, &t.Accepted}
}

func (s *service) listTerms(c *core.Ctx) error {
	list, err := collect(c.Context(), s.app.DB, (*terms).dest, `SELECT t.id,t.body,t.creator_id,t.created_at,
		(SELECT count(*) FROM users u WHERE u.terms_accepted_id=t.id AND u.deactivated_at IS NULL) FROM terms_of_service t ORDER BY t.created_at DESC, t.id DESC LIMIT 100`)
	if err != nil {
		return err
	}
	return c.OK(items(list))
}

// createTerms publishes a new version that everyone must accept. An empty body stops requiring acceptance.
func (s *service) createTerms(c *core.Ctx) error {
	var in struct {
		Body string `json:"body"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	in.Body = strings.TrimSpace(in.Body)
	if len(in.Body) > 100_000 {
		return core.Invalid("body", "Keep the terms under 100,000 characters.")
	}
	t := terms{ID: core.NewID(), Body: in.Body, CreatorID: c.User.ID}
	if err := s.app.DB.QueryRow(c.Context(), `INSERT INTO terms_of_service(id,body,creator_id) VALUES($1,$2,$3) RETURNING created_at`, t.ID, t.Body, t.CreatorID).Scan(&t.CreatedAt); err != nil {
		return err
	}
	s.app.Audit(c, "terms.published", "terms", t.ID.String(), map[string]any{"required": t.Body != ""}, "")
	return c.JSON(201, t)
}
