// Package auth — see docs/API.md for its routes.
package auth

import (
	"context"
	"io"

	"muster/internal/core"
)

func Register(app *core.App)                                                            {}
func CreateAdmin(ctx context.Context, app *core.App, args []string, in io.Reader) error { return nil }
