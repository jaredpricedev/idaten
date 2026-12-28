package ws

import "context"

// Recheck runs the periodic credential check at once.
func (h *Hub) Recheck(ctx context.Context) { h.recheck(ctx) }

// LoseListener makes the hub look as it does while its database connection is gone.
func (h *Hub) LoseListener() { h.ready.Store(false) }
