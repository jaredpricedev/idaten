package db

import (
	"syscall"
	"time"
)

// giveUpAfter sets TCP_USER_TIMEOUT. Keep-alives alone do not help while something sent is still waiting for its answer.
func giveUpAfter(d time.Duration) func(network, address string, c syscall.RawConn) error {
	return func(network, _ string, c syscall.RawConn) (err error) {
		if network == "unix" {
			return nil
		}
		const tcpUserTimeout = 18
		if e := c.Control(func(fd uintptr) {
			err = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_TCP, tcpUserTimeout, int(d.Milliseconds()))
		}); e != nil {
			return e
		}
		return err
	}
}
