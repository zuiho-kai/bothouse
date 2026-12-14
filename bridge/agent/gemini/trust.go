package gemini

import (
	"context"
	"log/slog"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

// Gemini CLI refuses to run headless in a folder nobody marked as trusted, and takes YOLO mode back
// there; --skip-trust trusts the work dir for the one run. Older CLIs exit on the unknown flag, so
// `--help` is asked once per command whether it is there.
var skipTrustKnown sync.Map // command line → bool

func supportsSkipTrust(parent context.Context, cmd string, extraArgs, env []string) bool {
	key := strings.Join(append([]string{cmd}, extraArgs...), "\x00")
	if known, ok := skipTrustKnown.Load(key); ok {
		return known.(bool)
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second) // 来源：同 agent/kimi 的 --help 探测
	defer cancel()
	c := exec.CommandContext(ctx, cmd, append(slices.Clone(extraArgs), "--help")...)
	c.WaitDelay = time.Second
	c.Env = env
	out, err := c.CombinedOutput()
	if err != nil {
		slog.Debug("gemini: --help failed, not passing --skip-trust", "cmd", cmd, "error", err)
		return false
	}
	has := strings.Contains(string(out), "--skip-trust")
	skipTrustKnown.Store(key, has)
	return has
}
