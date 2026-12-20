//go:build !windows

package core

import (
	"os"
	"syscall"
)

func nextProjectSingleLink(_ *os.File, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1
}
