//go:build unix

package daemon

import "golang.org/x/sys/unix"

func dup2FD(oldfd, newfd int) error {
	if oldfd == newfd {
		return nil
	}
	return unix.Dup2(oldfd, newfd)
}
