//go:build !unix

package daemon

func dup2FD(_, _ int) error {
	return nil
}
