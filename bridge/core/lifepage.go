package core

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// life_page (project option): one file that says how the role is doing right now — what is in her pocket, where
// she lives, what she promised, what she is working on. The first turn of each agent context (user, cron, timer,
// queued, relay; see injectBlock) gets the page before it, with a note that she edits the page in place when something changes instead of
// appending to it. A missing file is created from lifePageTemplate. Empty option = off, the default.

const (
	lifePageHead     = "（我的小日子 "
	lifePageEnd      = "（小日子页到此）"
	lifePageTemplate = "# 我的小日子\n\n## 兜里\n\n## 住在\n\n## 答应过\n\n## 手上在做\n"
)

// SetLifePage sets the life page file ("" = off). "~/" is expanded.
func (e *Engine) SetLifePage(path string) {
	path = strings.TrimSpace(path)
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, path[2:])
		}
	}
	e.lifePage = path
}

// lifePageBlock renders the life page for this turn ("" when off or unreadable).
func (e *Engine) lifePageBlock() string {
	path := e.lifePage
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		if mkErr := os.MkdirAll(filepath.Dir(path), 0o755); mkErr == nil {
			if wErr := os.WriteFile(path, []byte(lifePageTemplate), 0o644); wErr == nil {
				slog.Info("life page: created template", "path", path)
			}
		}
		data, err = []byte(lifePageTemplate), nil
	}
	if err != nil {
		slog.Warn("life page: read failed", "path", path, "error", err)
		return ""
	}
	body := strings.TrimSpace(string(data))
	shown := path
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(shown, home+"/") {
		shown = "~" + shown[len(home):]
	}
	// #2407 push to pull: 12-05 the maomao page was 15206 runes, cut to 2000 and pushed every new context although
	// a hand-off turn never used it. Give only its section titles and size; the role reads the file when it needs it.
	var heads []string
	for _, l := range strings.Split(body, "\n") {
		if strings.HasPrefix(l, "## ") {
			heads = append(heads, strings.TrimSpace(l[3:]))
		}
	}
	toc := strings.Join(heads, "；")
	if toc == "" {
		toc = "没有小标题"
	}
	return fmt.Sprintf("%s%s，系统每个会话第一轮附上目录，之后不再附：这是你现在的样子；有变化直接改这个文件，不要往下追加）\n"+
		"小标题：%s（全文 %d 字，用到再读这个文件）\n%s",
		lifePageHead, shown, toc, utf8.RuneCountInString(body), lifePageEnd)
}
