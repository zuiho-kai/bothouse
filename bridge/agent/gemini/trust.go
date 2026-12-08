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

// cliNotices start the lines Gemini CLI prints on stderr on every run in that mode; they are not errors.
var cliNotices = []string{"YOLO mode is enabled", "Approval mode overridden"}

// stderrError is stderr without cliNotices, so its first line is the error. Nothing but notices
// is returned as it is.
func stderrError(stderr string) string {
	var kept []string
	for _, line := range strings.Split(stderr, "\n") {
		if !slices.ContainsFunc(cliNotices, func(n string) bool { return strings.HasPrefix(strings.TrimSpace(line), n) }) {
			kept = append(kept, line)
		}
	}
	if msg := strings.TrimSpace(strings.Join(kept, "\n")); msg != "" {
		return msg
	}
	return strings.TrimSpace(stderr)
}
