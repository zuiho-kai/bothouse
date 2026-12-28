//go:build windows

package acp

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// newACPExecCommand builds the child command for an ACP agent.
//
// On Windows a .cmd / .bat script launched through Go's exec.CommandContext is run as
// `cmd.exe /c <script> <args>` with Go-style backslash quoting. When the script path and a
// `--patch` argument (e.g. ...\Agent Workspace\...\model-patch.yml) both contain spaces,
// cmd.exe strips quotes incorrectly and the batch file's %* splits the path at the space
// ("'D:\Agent\Agent' is not recognized"). Wrap batch scripts explicitly with
// `cmd.exe /d /s /c "<script>" "<arg>" ...` via SysProcAttr.CmdLine (same technique as
// core/runCLILoginCmd) so each argument stays intact inside %*.
func newACPExecCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	ext := strings.ToLower(filepath.Ext(name))
	if ext != ".cmd" && ext != ".bat" {
		return exec.CommandContext(ctx, name, args...)
	}
	quote := func(s string) string {
		return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
	}
	var b strings.Builder
	b.WriteString(quote(name))
	for _, a := range args {
		b.WriteByte(' ')
		b.WriteString(quote(a))
	}
	outer := `"` + b.String() + `"`
	cmd := exec.CommandContext(ctx, "cmd.exe", "/d", "/s", "/c", outer)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /d /s /c ` + outer, HideWindow: true}
	return cmd
}
