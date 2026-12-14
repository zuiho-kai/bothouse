package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// #2408: a report's most common test evidence is a bgrun log (#2406: 130 of the last 200 reports),
// but a log did not say which code it tested; a test run before the last change passed as 「单测已跑」.
// bgrun now writes <run>/git (repo root, HEAD, uncommitted tracked changes) when it starts inside a
// git repository (contrib/lead/bgrun _git_state). A report naming such a run whose HEAD is no longer
// the repository's head, or that ran over uncommitted changes, gets one line for the acceptor.
// It never bounces or blocks the report (user 12-05 「做」 on #2408).

const staleTestLogLine = "这份测试日志测的不是最后交的代码"

// bgrun run names: <mmdd>-<HHMMSS>-<name>-<pid> (contrib/lead/bgrun main)
var bgrunRunID = regexp.MustCompile(`\b\d{4}-\d{6}-[A-Za-z0-9._-]*[A-Za-z0-9_]`)

type bgrunGitState struct {
	Dir   string `json:"dir"`
	Head  string `json:"head"`
	Dirty bool   `json:"dirty"`
}

// staleTestLogNote returns the acceptor's note for the bgrun runs a report names, "" when every
// named run with a git record tested the repository's current head with no uncommitted changes.
func staleTestLogNote(runsDir, body string) string {
	if runsDir == "" {
		return ""
	}
	var lines []string
	seen := map[string]bool{}
	for _, id := range bgrunRunID.FindAllString(body, -1) {
		if seen[id] {
			continue
		}
		seen[id] = true
		raw, err := os.ReadFile(filepath.Join(runsDir, id, "git"))
		if err != nil {
			continue
		}
		var st bgrunGitState
		if json.Unmarshal(raw, &st) != nil || st.Dir == "" || st.Head == "" {
			continue
		}
		now := gitHead(st.Dir)
		switch {
		case now == "":
			continue // the repository or worktree is gone: nothing to compare with
		case now != st.Head:
			lines = append(lines, fmt.Sprintf("运行 %s 测的是提交 %s，交回时 %s 的头是 %s", id, shortSHA(st.Head), st.Dir, shortSHA(now)))
		case st.Dirty:
			lines = append(lines, fmt.Sprintf("运行 %s 测的时候 %s 有未提交的改动", id, st.Dir))
		}
	}
	if lines == nil {
		return ""
	}
	return staleTestLogLine + "：" + strings.Join(lines, "；") + "。系统没退回，你判这份测试还算不算数。"
}

func gitHead(dir string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
