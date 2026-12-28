// Package admin — see docs/API.md for its routes.
package admin

import (
	"context"

	"muster/internal/core"
)

func Register(app *core.App)                                                   {}
func ImportMattermost(ctx context.Context, app *core.App, args []string) error { return nil }
