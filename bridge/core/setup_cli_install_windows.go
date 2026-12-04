//go:build windows

package core

import (
	"os/exec"
	"syscall"
)

// setVerbatimCmdLine hands cmd.exe the command line as built (Go would re-quote the quotes around npm.cmd's path).
func setVerbatimCmdLine(cmd *exec.Cmd, line string) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line, HideWindow: true}
}
