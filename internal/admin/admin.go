// Package admin is system administration and compliance: settings, people, roles, groups, audit, legal holds,
// retention, exports, spillage removal, the overview, and `idaten import`. See docs/API.md for its routes.
package admin

import (
	"context"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"idaten/internal/core"

	"github.com/jackc/pgx/v5"
)

type service struct {
	app       *core.App
	exporting atomic.Bool // one export at a time per pod
}

// holdLock is the advisory lock that keeps a new legal hold and a purge from passing each other: purges take it shared.
const holdLock = 727276

const maxPage = 200

// Register adds the admin routes and jobs.
func Register(app *core.App) {
	s := &service{app: app}
	h := func(pattern, perm string, fn func(*core.Ctx) error) {
		app.Handle(pattern, fn, core.Perm(perm))
	}
	app.Handle("GET /api/v1/public", s.public, core.Public())

	h("GET /api/v1/admin/overview", "settings.read", s.overview)
	h("GET /api/v1/admin/settings", "settings.read", s.getSettings)
	h("PUT /api/v1/admin/settings", "settings.manage", s.putSettings)

	h("GET /api/v1/admin/users", "users.read", s.listUsers)
	h("PATCH /api/v1/admin/users/{id}", "users.manage", s.patchUser)
	h("POST /api/v1/admin/users/{id}/sign-out", "users.manage", s.signOutUser)

	h("GET /api/v1/admin/roles", "roles.manage", s.listRoles)
	h("POST /api/v1/admin/roles", "roles.manage", s.createRole)
	h("PUT /api/v1/admin/roles/{name}", "roles.manage", s.updateRole)
	h("DELETE /api/v1/admin/roles/{name}", "roles.manage", s.deleteRole)
	h("GET /api/v1/admin/permissions", "roles.manage", s.listPermissions)

	h("GET /api/v1/admin/groups", "groups.manage", s.listGroups)
	h("POST /api/v1/admin/groups", "groups.manage", s.createGroup)
	h("PATCH /api/v1/admin/groups/{id}", "groups.manage", s.updateGroup)
	h("DELETE /api/v1/admin/groups/{id}", "groups.manage", s.deleteGroup)
	h("PUT /api/v1/admin/groups/{id}/members", "groups.manage", s.setGroupMembers)
	h("GET /api/v1/admin/groups/{id}/links", "groups.manage", s.listLinks)
	h("POST /api/v1/admin/groups/{id}/links", "groups.manage", s.createLink)
	h("DELETE /api/v1/admin/group-links/{id}", "groups.manage", s.deleteLink)

	h("GET /api/v1/admin/teams", "teams.manage", s.listTeams)
	app.Handle("GET /api/v1/admin/channels", s.listChannels) // team managers and compliance officers; checked inside

	h("GET /api/v1/admin/audit", "audit.read", s.searchAudit)
	h("GET /api/v1/admin/audit/export", "audit.read", s.exportAudit)

	h("GET /api/v1/admin/legal-holds", "compliance.manage", s.listHolds)
	h("POST /api/v1/admin/legal-holds", "compliance.manage", s.createHold)
	h("POST /api/v1/admin/legal-holds/{id}/release", "compliance.manage", s.releaseHold)
	// Reading what people wrote takes messages.read_any as well.
	reading := func(fn func(*core.Ctx) error) func(*core.Ctx) error {
		return func(c *core.Ctx) error {
			if !c.User.Can("messages.read_any") {
				app.Audit(c, "permission.denied", "route", c.R.Pattern, map[string]any{"permission": "messages.read_any"}, "denied")
				return core.Forbidden("You need the %q permission to do this.", "messages.read_any")
			}
			return fn(c)
		}
	}
	h("GET /api/v1/admin/exports", "compliance.manage", s.listExports)
	h("POST /api/v1/admin/exports", "compliance.manage", reading(s.createExport))
	h("GET /api/v1/admin/exports/{id}/download", "compliance.manage", reading(s.downloadExport))
	h("GET /api/v1/admin/review/channels/{id}/messages", "compliance.manage", reading(s.reviewMessages))
	h("POST /api/v1/admin/spillage/{messageId}/remove", "compliance.manage", s.removeSpillage)
	h("GET /api/v1/admin/retention/preview", "compliance.manage", s.retentionPreview)

	h("GET /api/v1/admin/terms", "settings.manage", s.listTerms)
	h("POST /api/v1/admin/terms", "settings.manage", s.createTerms)

	app.Job("retention", 5*time.Minute, s.retention)
	app.Job("compliance-exports", 5*time.Second, s.startExport)
}

// list is the reply shape for lists.
type list[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"nextCursor"`
}

func items[T any](v []T) list[T] {
	if v == nil {
		v = []T{}
	}
	return list[T]{Items: v}
}

// page trims a result fetched with limit+1 rows and sets the cursor from the last row kept.
func page[T any](v []T, limit int, cursor func(T) string) list[T] {
	out := items(v)
	if len(out.Items) > limit {
		out.Items = out.Items[:limit]
		out.NextCursor = cursor(out.Items[limit-1])
	}
	return out
}

// collect runs a query and scans every row with dest.
func collect[T any](ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, dest func(*T) []any, sql string, args ...any) ([]T, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (v T, err error) { err = r.Scan(dest(&v)...); return })
	if out == nil {
		out = []T{}
	}
	return out, err
}

func scalar[T any](v *T) []any { return []any{v} }

func limitOf(c *core.Ctx) int {
	n := c.QueryInt("limit", 50, maxPage)
	if n == 0 {
		n = 50
	}
	return n
}

// likeArg turns a search box value into an ILIKE pattern that matches it literally.
func likeArg(q string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.TrimSpace(q)) + "%"
}

// csvSafe stops a spreadsheet from running a cell as a formula.
func csvSafe(s string) string {
	t := strings.TrimLeft(s, " ")
	if t != "" && (strings.ContainsRune("=+-@\t\r\n", rune(t[0])) || strings.HasPrefix(t, "＝") || strings.HasPrefix(t, "＋") || strings.HasPrefix(t, "－") || strings.HasPrefix(t, "＠")) {
		return "'" + s
	}
	return s
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
