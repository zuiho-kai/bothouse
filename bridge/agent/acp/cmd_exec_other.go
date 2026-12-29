//go:build !windows

package acp

import (
	"context"
	"os/exec"
)

func newACPExecCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, name, args...)
}
