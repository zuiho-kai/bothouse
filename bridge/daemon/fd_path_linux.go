//go:build linux

package daemon

import (
	"fmt"
	"os"
	"strings"
)

// RegularFilePathOfFD returns the filesystem path of f when it points to a
// regular file (such as a redirected daemon log), or "" for ttys, pipes,
// sockets, or deleted files.
func RegularFilePathOfFD(f *os.File) string {
	if f == nil {
		return ""
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	p, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", f.Fd()))
	if err != nil || p == "" || strings.HasSuffix(p, " (deleted)") {
		return ""
	}
	return p
}
