//go:build darwin

package daemon

import (
	"bytes"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// RegularFilePathOfFD returns the filesystem path of f when it points to a
// regular file (such as a LaunchAgent-redirected log file), or "" for ttys,
// pipes, sockets, or unresolvable descriptors.
func RegularFilePathOfFD(f *os.File) string {
	if f == nil {
		return ""
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	buf := make([]byte, unix.PathMax)
	_, _, errno := syscall.Syscall(
		syscall.SYS_FCNTL,
		f.Fd(),
		uintptr(syscall.F_GETPATH),
		uintptr(unsafe.Pointer(&buf[0])),
	)
	if errno != 0 {
		return ""
	}
	if n := bytes.IndexByte(buf, 0); n >= 0 {
		buf = buf[:n]
	}
	return string(buf)
}
