package main

import (
	"fmt"
	"os"

	"github.com/chenhg5/cc-connect/scope"
)

// runFenceCheck is `bothouse fence-check <path>...`: the folder fence's path check for the
// pre-tool hook fence-guard (contrib/hooks/fence-guard.py), which is Python and so asks here
// instead of judging paths itself. The fence comes from the BOTHOUSE_FENCE_* variables the bridge
// put in the session's env (scope.FenceEnv). Exit 0: every path may be written, or the session is
// not fenced. Exit 1: a path is refused (named on stderr). Exit 2: wrong usage.
func runFenceCheck(args []string) {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprintln(os.Stderr, "Usage: bothouse fence-check <path>...   (used by the fence-guard hook; reads BOTHOUSE_FENCE_* from the environment)")
		if len(args) == 0 {
			os.Exit(2)
		}
		return
	}
	refused := 0
	for _, p := range args {
		if _, ok := scope.FenceCheckEnv(os.Getenv, p); !ok {
			fmt.Fprintln(os.Stderr, p)
			refused++
		}
	}
	if refused > 0 {
		os.Exit(1)
	}
}
