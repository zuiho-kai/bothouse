package scope

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// osShellFence reports whether this OS has a sandbox that holds the shell commands of cli inside
// the folders its adapter passes. Windows: not supported yet, so Level falls back to FenceHalf
// (the CLI's write tools are checked) or FenceRemind. The Windows work (#3204) returns true here
// for a CLI once its shell commands are really held on Windows: through the CLI's own Windows
// sandbox, fed by the same adapter flags, or through a sandbox this package starts for it.
func osShellFence(string) bool {
	return false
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
