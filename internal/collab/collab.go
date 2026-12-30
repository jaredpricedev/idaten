// Package collab holds pages (Markdown documents co-edited with Yjs) and calls (a WebRTC mesh signalled
// over the socket). See docs/API.md for the routes.
package collab

import (
	"context"
	"sync"
	"time"

	"idaten/internal/core"
)

type svc struct {
	app *core.App

	mu    sync.Mutex
	aware map[awareKey]awareEntry // short-lived access answers for cursor frames
}

// Register adds the page and call routes. Register ws first: it provides app.OnSocket.
func Register(app *core.App) {
	s := &svc{app: app, aware: map[awareKey]awareEntry{}}
	s.pageRoutes()
	s.callRoutes()
}

// lock serialises writers of one thing (a channel's page tree or its call) until the transaction ends.
// Take it before the first Emit.
func lock(ctx context.Context, tx *core.Tx, kind string, id core.ID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, kind+":"+id.String())
	return err
}

const awareTTL = 5 * time.Second
