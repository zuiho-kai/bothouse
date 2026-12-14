//go:build !windows

package core

import (
	"io"
	"net"
	"os"
)

func listenFakeCuaEndpoint(sock string) (io.Closer, error) {
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return nil, err
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	return ln, nil
}
