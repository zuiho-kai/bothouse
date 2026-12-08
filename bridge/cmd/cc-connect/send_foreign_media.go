package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	ccconnect "github.com/chenhg5/cc-connect"
	"github.com/chenhg5/cc-connect/core/team"
)

// foreignMediaProblem refuses attachments that are another channel's real deliverables.
// Source: #1152 self-tests (11-25 15:23, 15:55) posted #1148's finished videos from the promo
// channel into the test channel; the user took them for a real delivery ("串频道呢").
// A file belongs to a workspace task when it sits in that task's work folder: the handoff file
// without its ".handoff.md" (or ".md") suffix, e.g. notes/code-art-metaphor-video-20261125/deliver/…
// for notes/code-art-metaphor-video-20261125.handoff.md (the task board, open and done rows, records
// each task's handoff file and chat).
// Sending it to a conversation other than that task's chat, its workspace, or a workspace now
// holding another task of the same chat is refused.
func foreignMediaProblem(dataDir, target string, paths []string) string {
	target = chatOf(target)
	if target == "" || len(paths) == 0 {
		return ""
	}
	tasks := boardTasks(dataDir)
	if len(tasks) == 0 {
		return ""
	}
	holds := workspaceTaskChat(sendDataDir(dataDir), target)
	for _, p := range paths {
		abs, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		if real, err := filepath.EvalSymlinks(abs); err == nil {
			abs = real
		}
		owners, allowed := map[string]bool{}, false
		for _, t := range tasks {
			handoff := team.ExpandHome(t.Where)
			dir := strings.TrimSuffix(handoff, ".handoff.md")
			if dir == handoff {
				dir = strings.TrimSuffix(handoff, ".md")
			}
			if dir == handoff || !filepath.IsAbs(dir) || t.Chat == "" {
				continue
			}
			if real, err := filepath.EvalSymlinks(dir); err == nil {
				dir = real
			}
			if !strings.HasPrefix(abs, dir+string(filepath.Separator)) {
				continue
			}
			if chatOf(t.Chat) == target || chatOf(t.WS) == target || chatOf(t.WSWas) == target || (holds != "" && chatOf(t.Chat) == holds) {
				allowed = true
				break
			}
			owners[fmt.Sprintf("#%d（%s）", t.ID, t.Chat)] = true
		}
		if allowed || len(owners) == 0 {
			continue
		}
		list := make([]string, 0, len(owners))
		for o := range owners {
			list = append(list, o)
		}
		sort.Strings(list)
		return fmt.Sprintf("附件 %s 是别的频道那件活 %s 的成品，不能发到 %s；自测、探针请用自己做的测试素材", p, strings.Join(list, "、"), target)
	}
	return ""
}

// boardTask is what foreignMediaProblem reads of a task-board row (contrib/gate/board.py).
type boardTask struct {
	ID    int    `json:"id"`
	Where string `json:"where"` // the handoff file
	Chat  string `json:"chat"`
	WS    string `json:"ws"`
	WSWas string `json:"ws_was"` // the workspace it was in before a pause or hand-back
}

// boardTasks reads the task board's open and done rows. The board is BOARD_DIR, which the bridge
// gives every role's session, else <data dir>/team.
func boardTasks(dataDir string) []boardTask {
	dir := os.Getenv("BOARD_DIR")
	if dir == "" {
		dir = filepath.Join(sendDataDir(dataDir), "team")
	}
	var out []boardTask
	for _, name := range []string{team.TaskBoardFile, team.TaskBoardDoneFile} {
		raw, err := os.ReadFile(filepath.Join(team.ExpandHome(dir), name))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(raw), "\n") {
			var t boardTask
			if json.Unmarshal([]byte(line), &t) == nil && t.ID > 0 {
				out = append(out, t)
			}
		}
	}
	return out
}

// workspaceTaskChat is the chat of the task the workspace session holds now, "" when target is not
// a workspace or holds nothing. A task continuing an earlier one of the same chat often writes into
// that task's folder; the workspace's own record decides, not the folder's first owner.
func workspaceTaskChat(dataDir, target string) string {
	raw, err := os.ReadFile(filepath.Join(dataDir, "team_workspaces.json"))
	if err != nil {
		return ""
	}
	var st struct {
		Handoffs map[string][]struct {
			Chat   string    `json:"chat"`
			Closed time.Time `json:"closed"`
			Parked time.Time `json:"parked"`
		} `json:"handoffs"`
	}
	if json.Unmarshal(raw, &st) != nil {
		return ""
	}
	hs := st.Handoffs[target]
	if len(hs) == 0 {
		return ""
	}
	if last := hs[len(hs)-1]; last.Closed.IsZero() && last.Parked.IsZero() {
		return chatOf(last.Chat)
	}
	return ""
}

// chatOf keeps "platform:channel" of a session key ("discord:123:user" → "discord:123").
func chatOf(key string) string {
	parts := strings.SplitN(strings.TrimSpace(key), ":", 3)
	if len(parts) < 2 {
		return strings.TrimSpace(key)
	}
	return parts[0] + ":" + parts[1]
}

// sendDataDir is the data dir whose run/api.sock this send talks to (same order as resolveSocketPath).
func sendDataDir(dataDir string) string {
	if dataDir != "" {
		return dataDir
	}
	if env := ccconnect.GuardTestDataDir(strings.TrimSpace(os.Getenv("CC_DATA_DIR"))); env != "" {
		return env
	}
	if home, err := os.UserHomeDir(); err == nil {
		return ccconnect.DataDir(home)
	}
	return ".bothouse"
}
