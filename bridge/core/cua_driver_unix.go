//go:build !windows

package core

import (
	"net"
	"syscall"
	"time"
)

func dialCuaEndpointReady(sockPath string) bool {
	c, err := net.DialTimeout("unix", sockPath, 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func cuaDriverStopSignal() syscall.Signal {
	return syscall.SIGTERM
}
