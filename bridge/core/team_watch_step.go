package core

import (
	"regexp"
	"strings"
	"time"
)

// workingNews: 做到哪 for a workspace that is at work but has said nothing in this window (a long
// remote command, a background wait): its latest tool step in plain words, else what keeps it busy.
// Never empty: a renewal means the workspace is alive, and the chat is told so.
func (w *handoffWatch) workingNews(key string, h TeamHandoff, background bool, since time.Time) (string, time.Time) {
	if !teamTurnOfOtherTask(key, h.Board) {
		if step, at := w.workspaceLastStepAt(key, since); step != "" {
			return plainStep(step), at
		}
	}
	switch {
	case background:
		return "后台任务还在跑", time.Time{}
	case w.workspaceBusy(key):
		return "这一轮还在跑", time.Time{}
	}
	return "刚做完一轮，还没交回", time.Time{}
}

// stepCommand: the command in a tool step whose input is JSON (possibly cut off at the end).
var stepCommand = regexp.MustCompile(`"(?:CommandLine|command|cmd)"\s*:\s*"((?:[^"\\]|\\.)*)`)

var (
	plainTools = []struct {
		re   *regexp.Regexp
		says string
	}{
		{regexp.MustCompile(`(?i)todo|update_steps|plan`), "在排步骤"},
		{regexp.MustCompile(`(?i)web|fetch|browser|url`), "在网上查资料"},
		{regexp.MustCompile(`(?i)edit|write|replace|patch`), "在改文件"},
		{regexp.MustCompile(`(?i)read|view|grep|glob|search|list|find`), "在看代码和资料"},
		{regexp.MustCompile(`(?i)agent|^task`), "子任务在做"},
	}
	plainCommands = []struct {
		re   *regexp.Regexp
		says string
	}{
		{regexp.MustCompile(`\b(rsync|scp)\b`), "在和远端机器传文件"},
		{regexp.MustCompile(`\bssh\b|a3_ssh`), "在远端机器上跑命令"},
		{regexp.MustCompile(`\b(go test|pytest|testrun|npm test|unittest)\b`), "在跑测试"},
		{regexp.MustCompile(`\b(go build|make|cargo build|npm run build|docker build)\b`), "在编译"},
		{regexp.MustCompile(`\bgit push\b|\bgh pr\b`), "在提交代码"},
		{regexp.MustCompile(`\bsleep\b|\bbgrun\b`), "在等命令跑完"},
	}
	shellTool = regexp.MustCompile(`(?i)^(bash|sh|shell|terminal|exec.*|run_.*)$`)
)

// plainStep: a turn journal step ("<tool> <input>") in words for the chat; the raw command is not
// shown.
func plainStep(step string) string {
	tool, input, _ := strings.Cut(strings.TrimSpace(step), " ")
	if !shellTool.MatchString(tool) {
		for _, t := range plainTools {
			if t.re.MatchString(tool) {
				return t.says
			}
		}
		return "在用工具 " + truncateRunes(tool, 30)
	}
	cmd := input
	if m := stepCommand.FindStringSubmatch(input); m != nil {
		cmd = strings.NewReplacer(`\n`, "\n", `\"`, `"`, `\\`, `\`).Replace(m[1])
	}
	// A command that opens with a comment says itself what it is for.
	if first := firstPlainLine(cmd); strings.HasPrefix(first, "# ") {
		return truncateRunes("在做："+strings.TrimPrefix(first, "# "), progressLineLen)
	}
	for _, c := range plainCommands {
		if c.re.MatchString(cmd) {
			return c.says
		}
	}
	return "在跑命令"
}
