package ws

import "context"

// Recheck runs the periodic credential check at once.
func (h *Hub) Recheck(ctx context.Context) { h.recheck(ctx) }
