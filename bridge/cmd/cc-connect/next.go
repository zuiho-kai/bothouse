//go:build !nextmac

package main

import "github.com/chenhg5/cc-connect/core"

// Standard installations never discover executable code in adjacent files.
func bundledNext(string) (*core.EmbeddedNext, *core.NextClock, error) {
	return nil, nil, nil
}

func runNextSelfCheck() bool { return false }
