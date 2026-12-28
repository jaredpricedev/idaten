// Package files stores and serves attachments, avatars and emoji.
package files

import (
	"errors"

	"muster/internal/config"
	"muster/internal/core"
)

func Register(app *core.App) {}

func NewBlobs(c config.Storage) (core.Blobs, error) { return nil, errors.New("not implemented") }
