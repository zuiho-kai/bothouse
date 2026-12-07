package core

import (
	"bytes"
	"context"
	"io/fs"
	"log/slog"
	"os/exec"
	"strings"
	"time"
)

func desktopWikiReply(ctx context.Context, dataDir, query string, chinese bool) string {
	text := func(english, translated string) string {
		if chinese {
			return translated
		}
		return english
	}
	if query == "" {
		return text("Search the shared wiki with /wiki <keywords>.", "用 /wiki <关键词> 搜索共享 wiki。")
	}
	wiki, ok := FindWiki()
	if !ok {
		return text("The shared wiki is not set up on this bothouse instance.", "当前 bothouse 实例尚未设置共享 wiki。")
	}
	unavailable := text("Wiki search is unavailable. Check the local bothouse logs.", "暂时无法搜索 wiki，请查看本机 bothouse 日志。")
	python, err := FindPython()
	if err != nil {
		python, err = ProductPythonReady(dataDir)
	}
	if err != nil {
		slog.Warn("desktop wiki search: Python unavailable", "error", err)
		return unavailable
	}
	if AgentHookFS == nil {
		return unavailable
	}
	script, err := fs.ReadFile(AgentHookFS, "contrib/gate/wiki_search.py")
	if err != nil {
		slog.Warn("desktop wiki search: bundled script unavailable", "error", err)
		return unavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-I", "-X", "utf8", "-", "--desktop", wiki, query)
	cmd.Stdin = bytes.NewReader(script)
	hideWindow(cmd)
	output, err := cmd.Output()
	if err != nil {
		slog.Warn("desktop wiki search failed", "error", err)
		return unavailable
	}
	if matches := strings.TrimSpace(strings.ReplaceAll(string(output), "\r\n", "\n")); matches != "" {
		return matches
	}
	return text("No matching pages in the shared wiki.", "共享 wiki 里没有匹配的页面。")
}
