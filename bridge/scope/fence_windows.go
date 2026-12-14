package scope

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

// osShellFence reports whether this OS has a sandbox that holds the shell commands of cli inside
// the folders its adapter passes. Windows: remains false after real-machine probes (#3204):
// Codex unelevated does not block `rmdir /s /q` outside the workspace, elevated requires admin
// setup and timed out on pipe-in, and mxc/built-in workspace profiles do not grant extra folders
// while breaking PowerShell/Python DLL init; Claude Code has no native Windows shell sandbox;
// DSH's dsh-sandbox-windows-acl accepts only a single workspace dir.
func osShellFence(string) bool {
	return false
}

// evalSymlinks resolves both symbolic links and NTFS junctions (mount points) on Windows.
// Go's filepath.EvalSymlinks reports junctions as ModeIrregular rather than ModeSymlink and
// leaves them unresolved; GetFinalPathNameByHandle resolves every reparse point in the chain
// and fails on dangling links/junctions.
func evalSymlinks(path string) (string, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(
		p,
		0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)

	buf := make([]uint16, windows.MAX_PATH+1)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0) // FILE_NAME_NORMALIZED | VOLUME_NAME_DOS
		if err != nil {
			return "", err
		}
		if n < uint32(len(buf)) {
			s := windows.UTF16ToString(buf[:n])
			if strings.HasPrefix(s, `\\?\UNC\`) {
				s = `\\` + strings.TrimPrefix(s, `\\?\UNC\`)
			} else if strings.HasPrefix(s, `\\?\`) {
				s = strings.TrimPrefix(s, `\\?\`)
			}
			return filepath.Clean(s), nil
		}
		buf = make([]uint16, n+1)
	}
}

// Claude Code 2.1.314 is the first version that honours
// permissions.blockWritesOutsideWorkingDirectories; older CLIs ignore the key. Windows has no
// OS sandbox, so without this setting a fenced Claude Code session is only a reminder there.
// Source: https://code.claude.com/docs/en/settings-reference#permissions-blockwritesoutsideworkingdirectories
const (
	claudeBlockWritesMajor = 2
	claudeBlockWritesMinor = 1
	claudeBlockWritesPatch = 314
)

// claudeToolCheck reports whether the Claude Code on PATH can really hold its file-writing tools
// outside the working directories. A missing or unreadable CLI answers false: claim no more than
// "remind" rather than a half-fence that does not hold.
func claudeToolCheck() bool {
	return claudeVersionOnce()
}

var claudeVersionOnce = sync.OnceValue(func() bool {
	path, err := exec.LookPath("claude")
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second) // 来源：沿用 setup_detect.go --version 探测的 5 秒
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "--version").Output()
	if err != nil {
		return false
	}
	var major, minor, patch int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(out)), "%d.%d.%d", &major, &minor, &patch); err != nil {
		return false
	}
	if major != claudeBlockWritesMajor {
		return major > claudeBlockWritesMajor
	}
	if minor != claudeBlockWritesMinor {
		return minor > claudeBlockWritesMinor
	}
	return patch >= claudeBlockWritesPatch
})
