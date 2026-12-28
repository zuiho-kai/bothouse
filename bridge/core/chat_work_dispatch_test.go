package core

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestChatWorkDispatchReceipt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a shell script")
	}
	for _, tc := range []struct{ name, script, want string }{
		{"ok", `printf '{"id":7,"where":"%s","chat":"discord:chat1","ws":"discord:ws1","bound":"now"}\n' "$3" > "$BOARD_DIR/board.jsonl"`, "#7"},
		{"other chat", `printf '{"id":7,"where":"%s","chat":"discord:other","ws":"discord:ws1","bound":"now"}\n' "$3" > "$BOARD_DIR/board.jsonl"`, "未确认"},
		{"no board", `echo 'th: #7 已交给工作区'`, "未确认"},
		{"failed", `echo 'private error'; exit 3`, "未确认"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _, p := exitFixture(t, nil)
			e.SetTeam(t.TempDir(), "lead", false)
			words := "修复登录并且验证 $(touch unintended)"
			msg := &Message{Content: "backlog", userTextSet: true, userText: words, SessionKey: "discord:chat1", ChannelID: "chat1", MessageID: "m1", ReplyCtx: "chat1"}
			bin := filepath.Join(e.dataDir, "collaboration", "runtime", "lead", "th")
			if err := os.MkdirAll(filepath.Dir(bin), 0700); err != nil {
				t.Fatal(err)
			}
			body := `#!/bin/sh
set -eu
[ "$CC_PROJECT" = orange ]
[ "$CC_SESSION_KEY" = discord:chat1 ]
[ "$1 $2 $4 $5 $6 $7" = 'give --notes --tier normal --chat-message m1' ]
grep -Fx "$8" "$3" >> "$BOARD_DIR/calls"
` + tc.script + "\n"
			if err := os.WriteFile(bin, []byte(body), 0700); err != nil {
				t.Fatal(err)
			}
			if !dispatchChatWork(e, p, msg) || !dispatchChatWork(e, p, msg) {
				t.Fatal("returned to chat")
			}
			got := p.sentTo("chat1")
			if len(got) != 1 || !strings.Contains(got[0], tc.want) || strings.Contains(got[0], "private error") {
				t.Fatalf("feedback: %v", got)
			}
			if calls, err := os.ReadFile(filepath.Join(e.team.dir, "calls")); err != nil || string(calls) != words+"\n" {
				t.Fatalf("unexpected calls %q: %v", calls, err)
			}
			if _, err := os.Stat(filepath.Join(e.dataDir, "unintended")); !os.IsNotExist(err) {
				t.Fatal("shell expansion")
			}
		})
	}
}
