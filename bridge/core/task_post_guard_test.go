package core

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// #2133 (user 11-29 「统一抽象出来……同一个拦截位」): only taskPoster sends into a task's post.
// A message there from anywhere else is a call of these outside task_post.go.
func TestTaskPostOnlyThroughPoster(t *testing.T) {
	direct := regexp.MustCompile(`\.sendTaskForumNode\(|\.TaskThreadReplyCtx\(`)
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "task_post.go" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if !direct.MatchString(line) {
				continue
			}
			// The thread's progress card is the card itself, edited in place, not a message.
			if f == "task_thread_progress.go" && strings.Contains(line, "rc, ok := target.TaskThreadReplyCtx(t)") {
				continue
			}
			t.Errorf("%s:%d sends into a task post directly; go through taskPoster: %s", f, i+1, strings.TrimSpace(line))
		}
	}
}
