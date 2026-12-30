//go:build !linux

package db

import (
	"syscall"
	"time"
)

func giveUpAfter(time.Duration) func(network, address string, c syscall.RawConn) error { return nil }
