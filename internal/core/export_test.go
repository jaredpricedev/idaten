package core

import "net/netip"

// InternalAddress lets the external tests reach the check that SafeClient runs when it dials.
func (a *App) InternalAddress(ip netip.Addr) bool { return a.internalAddress(ip) }
