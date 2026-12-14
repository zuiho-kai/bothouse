//go:build windows

package core

import "os"

func signalBrowserGraceful(p *os.Process) error {
	return p.Kill()
}
