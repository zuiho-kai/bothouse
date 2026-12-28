package core

import (
	"os"
	"strings"
	"testing"
)

func TestExplicitChatWork(t *testing.T) {
	for text, want := range map[string]bool{
		"服务断了，修一下": true,
		"现在换默认项，旧的会话问题也修一下，能不能通用点": true,
		"请用代码模式检查项目，修复代码并编译验证":     true,
		"用电脑工具打开设置然后修改编码并验证":       true,
		"请跑单元测试":     true,
		"现在能聊天吗？":    false,
		"看看怎么修复":     false,
		"编译失败了":      false,
		"编译通过了吗？":    false,
		"不要改代码，只看日志": false,
		"他说，修一下":     false,
		"[replying to dev: 修复代码并编译]\n现在怎么样": false,
		"暂停，先别编译": false,
		"修复方案是什么": false,
	} {
		if explicitChatWork(text) != want {
			t.Errorf("unexpected routing for %q", text)
		}
	}
}

func TestChatWorkBeforeAgent(t *testing.T) {
	for _, mode := range []string{"local", "reply", "busy"} {
		t.Run(mode, func(t *testing.T) {
			p := newWorkspaceGuild()
			dir := t.TempDir()
			e := newWorkspaceLead(t, p, dir)
			e.SetTeamWorkspaces(true)
			writeTaskBoard(t, dir, setupStateFile, `{"platform":"discord","channel_id":"100"}`)
			if mode != "local" {
				e.SetGate(replyWhenMentioned(t).URL, 2000, "reply")
			}
			msg := &Message{SessionKey: "discord:100", ChannelID: "100", UserID: "human", MessageID: "123", Mentioned: true, Content: "请修复代码并编译", burstDone: true}
			s := e.sessions.GetOrCreateActive(msg.SessionKey)
			if mode == "busy" {
				s.TryLock()
				defer s.UnlockWithoutUpdate()
			}
			// A missing th executable must consume the request even on failure.
			if !e.applyGate(p, msg, s, msg.SessionKey) || s.GetLastSeenMsgID() != msg.MessageID {
				t.Fatal("work reached chat or was not accepted")
			}
			b, err := os.ReadFile(EventStreamPath(dir))
			if err != nil || !strings.Contains(string(b), msg.Content) || !strings.Contains(string(b), `"msg_id":"123"`) {
				t.Fatalf("missing source event: %s %v", b, err)
			}
			for _, change := range []func(*Message){
				func(m *Message) { m.Guest = true }, func(m *Message) { m.FromBot = true },
				func(m *Message) { m.cronJobID = "job" }, func(m *Message) { m.timerJobID = "timer" },
				func(m *Message) { m.Reference = &MessageReference{task: &replyTask{}} },
				func(m *Message) { m.Content = "可以" },
			} {
				other := *msg
				change(&other)
				if routeChatWork(e, p, &other, s, other.SessionKey) {
					t.Fatal("not a fresh human work request")
				}
			}
			e.workspaceChatForTest = func(string) bool { return true }
			if routeChatWork(e, p, msg, s, msg.SessionKey) {
				t.Fatal("recursive workspace handoff")
			}
		})
	}
}
