package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTaskCheckpointSwitch3038(t *testing.T) {
	const chat, workspace = "discord:200", "discord:201"
	notes := filepath.Join(t.TempDir(), "task.md")
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(notes, "## 用户原话\n保留原版\n## 转交结果\n补一张图\n## 决定\n用横版\n## 产物\n/tmp/first.png\n## 未完成项\n待校色")
	state := teamWorkspaceState{Tasks: map[int]TeamTask{
		3038: {ID: 3038, Chat: chat, WS: workspace, State: TeamTaskWorking},
		3039: {ID: 3039, Chat: chat, State: TeamTaskPaused},
		3040: {ID: 3040, Chat: chat, State: TeamTaskClosed},
	}}
	engine := workspaceCheckFixture2986(t, state, []map[string]any{
		{"id": 3038, "chat": chat, "ws": workspace, "where": notes, "status": "完成初稿一份", "wait_kind": "", "what": "排版"},
		{"id": 3039, "chat": chat, "what": "暂停事项"},
		{"id": 3040, "chat": chat, "what": "完成事项"},
	}, nil)
	usage := &SessionHandoff{ContextTokens: 849, LastActivity: time.Now().Add(-25 * time.Hour)}
	engine.agent = &sealAheadAgent{h: usage}
	engine.SetColdCacheFresh(true, time.Hour, 100, 1000)
	engine.workspaceChatForTest = func(key string) bool { return key == workspace }
	old := &Session{AgentSessionID: "old"}
	path := checkpointPath(engine, teamTaskBoardItem{ID: 3038, Chat: chat})
	engine.sealAheadAfterTurn(workspace, workspace, old)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("early checkpoint: %v", err)
	}
	usage.ContextTokens++
	engine.sealAheadAfterTurn(workspace, workspace, old)
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	write(path, "{")
	fresh := &Session{AgentSessionID: "new"}
	turn := func() string {
		return engine.withTurnBlocksRef(fresh, chat, "继续 #3038", "", "user", "继续 #3038", false, nil)
	}
	for attempt, expected := range []bool{true, true, false} {
		prompt := turn()
		for _, want := range []string{taskCheckpointHead, "保留原版", "补一张图", "用横版", "/tmp/first.png", "待校色"} {
			if strings.Contains(prompt, want) != expected {
				t.Fatalf("want %q present=%t in %s", want, expected, prompt)
			}
		}
		fresh.SettleHandoff(attempt != 0)
	}
	fresh.ResetTurnCtx()
	if !strings.Contains(turn(), taskCheckpointHead) {
		t.Fatal("missing after context reset")
	}
	for _, query := range []string{"#3039", "#3040"} {
		if got := taskCheckpointBlock(engine, &Session{}, chat, query, nil); got != "" {
			t.Fatalf("inactive checkpoint: %s", got)
		}
	}
	if got := taskCheckpointBlock(engine, &Session{}, "discord:999", "#3038", nil); got != "" {
		t.Fatal("cross-chat checkpoint")
	}
}

func TestTaskCheckpointSlowDigest3038(t *testing.T) {
	engine := &Engine{dataDir: t.TempDir(), name: "p"}
	writeSealEvents(t, engine.dataDir, "discord:1", time.Now().Add(-time.Hour), 3)
	original := sealDigestFn
	defer func() { sealDigestFn = original }()
	release := make(chan struct{})
	sealDigestFn = func(context.Context, string) (string, error) {
		<-release
		return "", context.DeadlineExceeded
	}
	result := sealContextForTurn(engine, "discord:1", &SessionHandoff{}, true)
	close(release)
	if result.Late == nil || result.Rules == "" {
		t.Fatal("expected immediate rule fallback")
	}
	if late := <-result.Late; late.Err == nil {
		t.Fatal("missing asynchronous failure")
	}
}
