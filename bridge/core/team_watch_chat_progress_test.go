package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWatchChatProgressText(t *testing.T) {
	at := time.Date(2026, 12, 7, 17, 3, 0, 0, time.Local)
	now := at.Add(45 * time.Minute)
	h := TeamHandoff{Board: 2452, Name: "工作区5", Title: "昇腾真机合测", At: at}
	got := watchChatProgressText(h, "先把污染公共路径的改动抽回开关", now.Add(-2*time.Minute), watchProgressReal, false, now.Add(-10*time.Minute), now)
	for _, want := range []string{"#2452", "工作区5", "已做 45 分钟", "做到哪：先把污染公共路径的改动抽回开关（2 分钟前）", "卡在哪：没卡"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
	if got := watchChatProgressText(h, "", time.Time{}, watchProgressReal, true, now, now); !strings.Contains(got, "在等后台命令跑完") {
		t.Fatalf("background: %q", got)
	}
	if got := watchChatProgressText(h, "", time.Time{}, watchProgressBusy, false, now.Add(-10*time.Minute), now); !strings.Contains(got, "这 10 分钟没新动静") {
		t.Fatalf("busy: %q", got)
	}
}

func TestPlainToolStepAndLine(t *testing.T) {
	if got := plainToolStep("Bash cd ~/im-bridge && go test"); got != "在跑命令" {
		t.Fatal(got)
	}
	if got := firstPlainLine("\n\x1b[31m  先看  日志\x07\n第二行"); got != "先看 日志" {
		t.Fatalf("%q", got)
	}
}

func TestChatProgressSwitchAndStepOnly(t *testing.T) {
	dir := t.TempDir()
	if chatProgressOn(dir) {
		t.Fatal("progress posts must be off by default")
	}
	if err := os.WriteFile(filepath.Join(dir, "team-watch-progress.on"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !chatProgressOn(dir) {
		t.Fatal("the on file turns progress posts on")
	}
	if !isToolStepOnly("在读文件") || !isToolStepOnly("在用工具 Foo") || isToolStepOnly("先把改动抽回开关") {
		t.Fatal("isToolStepOnly")
	}
}

func TestProgressIgnoresSilentReply(t *testing.T) {
	if got := firstPlainLine(stripSilentReply("NO_REPLY")); got != "" {
		t.Fatalf("NO_REPLY read as progress: %q", got)
	}
	s := &lastWordsStore{path: filepath.Join(t.TempDir(), "last-words.json"), m: map[string]sessionWords{}}
	now := time.Now()
	s.remember("k", "改完开关，正在装线上", "", now)
	s.remember("k", "NO_REPLY", "Bash ls", now.Add(time.Second))
	if got := s.m["k"].Text; got != "改完开关，正在装线上" {
		t.Fatalf("NO_REPLY overwrote the last words: %q", got)
	}
}

func TestProgressNewWords(t *testing.T) {
	dir := t.TempDir()
	if !progressNewWords(dir, 2503, true, "新版已上线") {
		t.Fatal("first words are new")
	}
	if progressNewWords(dir, 2503, true, "新版已上线") {
		t.Fatal("the same words again must be skipped")
	}
	if !progressNewWords(dir, 2503, true, "在看日志") || !progressNewWords(dir, 2515, true, "新版已上线") {
		t.Fatal("changed words, or another board, are new")
	}
	if !progressNewWords(dir, 2503, false, "在看日志") {
		t.Fatal("held lines are tracked apart from posted ones")
	}
}

func TestHasCJK(t *testing.T) {
	if hasCJK("No failing checks. Merge (pinned to sha)") || !hasCJK("CI 绿了，正在合并") {
		t.Fatal("hasCJK")
	}
}
