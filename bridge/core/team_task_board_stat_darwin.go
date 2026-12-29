//go:build darwin || freebsd || openbsd || netbsd

package core

import (
	"os"
	"syscall"
)

func fillPlatformFileStamp(stamp *boardFileStamp, fi os.FileInfo) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return
	}
	stamp.dev = uint64(st.Dev)
	stamp.ino = uint64(st.Ino)
	stamp.ctimeNano = st.Ctimespec.Nano()
}
