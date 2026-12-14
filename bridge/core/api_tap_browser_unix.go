//go:build !windows

package core

import (
	"os"
	"syscall"
)

func signalBrowserGraceful(p *os.Process) error {
	return p.Signal(syscall.SIGTERM)
}
