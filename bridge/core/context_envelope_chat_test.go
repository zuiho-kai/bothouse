package core

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestContextEnvelopeChatAndTask(t *testing.T) {
	var calls atomic.Int32
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/context") {
			calls.Add(1)
			fmt.Fprint(w, `{"wiki":[{"path":"~/wiki/recall.md","desc":"recall-line"},{"path":"【主角色工作手册：","desc":"manual"}]}`)
			return
		}
		fmt.Fprint(w, `{"action":"reply"}`)
	}))
	defer gate.Close()
	e, a, p := exitFixture(t, nil)
	e.SetGate(gate.URL+"/decide", 1000, "reply")
	e.SetGateBurstWindow(1)
	addTeamPeer(t, e, "橘", false)
	writeHouseRules(t, e.dataDir, "自定义守则")
	e.SetLifePage(filepath.Join(e.dataDir, "life.md"))
	e.SetMemoryIndex(filepath.Join(e.dataDir, "MEMORY.md"))
	if err := os.WriteFile(e.memoryIndex, []byte("- 记忆目录示例"), 0600); err != nil {
		t.Fatal(err)
	}
	writeReleaseBoard(t, e, map[string]any{"id": 42, "chat": "discord:chat1", "what": "task", "status": "旧任务停点"},
		map[string]any{"id": 43, "chat": "discord:other", "what": "other"},
		map[string]any{"id": 123456, "chat": "discord:chat1", "what": "color collision"})
	turn := func(text string) string {
		t.Helper()
		exitSay(e, p, exitChatKey, "chat1", text)
		got := inputPrompt(t, a)
		inputDone(a, "ok")
		inputWait(t, func() bool { return !e.sessions.GetOrCreateActive(exitChatKey).Busy() })
		if !strings.Contains(got, text) {
			t.Fatalf("missing current message %q: %s", text, got)
		}
		return got
	}
	checkChat := func(got string) {
		t.Helper()
		for _, bad := range []string{rulesHead, memoryIndexHead, lifePageHead, "Bridge tools", "recall-line", taskStateHead, "旧任务停点", "队友状态"} {
			if strings.Contains(got, bad) {
				t.Fatalf("ordinary chat got %q: %s", bad, got)
			}
		}
	}
	first := turn("去 <#123456789> 看看")
	checkChat(first)
	for _, want := range []string{agentIdentityHead, "自定义守则", "bothouse rules show member mixed", "bridge-tools.md"} {
		if !strings.Contains(first, want) {
			t.Fatalf("chat lost %q: %s", want, first)
		}
	}
	for _, text := range []string{"用配色 #123456", "看 PR #42", "接着做 #43", "昨天吃什么", "上次聊了什么", "记忆力怎么样"} {
		checkChat(turn(text))
	}
	if calls.Load() != 0 {
		t.Fatal("ordinary chat queried wiki")
	}
	if got := turn("接着做 #42"); !strings.Contains(got, rulesHead) || !strings.Contains(got, "旧任务停点") {
		t.Fatalf("task missing rules or state: %s", got)
	}
	if got := turn("任务 #123456"); !strings.Contains(got, taskStateHead) {
		t.Fatalf("explicit six-digit task treated as a color: %s", got)
	}
	before := calls.Load()
	checkChat(turn("今天吃什么"))
	if calls.Load() != before {
		t.Fatal("task caused a later ordinary chat to query wiki")
	}
	for _, text := range []string{"查一下 Wiki 上的记录", "read memory", "search my long-term memory"} {
		if got := turn(text); !strings.Contains(got, "recall-line") || strings.Contains(got, taskStateHead) || strings.Contains(got, "manual") {
			t.Fatalf("explicit recall missing wiki or got unrelated tasks: %s", got)
		}
	}
}

func TestContextEnvelopeScheduled(t *testing.T) {
	for _, kind := range []string{"cron", "timer", "board reminder"} {
		t.Run(kind, func(t *testing.T) {
			p := &stubCronReplyTargetPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}}
			as := newResultAgentSession("done")
			e := NewEngine("test", &resultAgent{session: as}, []Platform{p}, "", LangChinese)
			defer e.Stop()
			e.SetDataDir(t.TempDir())
			addTeamPeer(t, e, "橘", false)
			const key = "discord:chat1"
			writeReleaseBoard(t, e, map[string]any{"id": 42, "chat": key, "what": "task", "status": "旧任务停点"})
			const text = "发布昨日简报 #17"
			var err error
			if kind == "cron" {
				err = e.ExecuteCronJob(&CronJob{ID: "daily", SessionKey: key, Prompt: text, Mute: true})
			} else {
				job := &TimerJob{ID: "alarm", SessionKey: key, Prompt: text, Mute: true}
				if kind == "board reminder" {
					job.ReplyBoard = 42
				}
				err = e.ExecuteTimerJob(job)
			}
			if err != nil || len(as.sentPrompts) != 1 {
				t.Fatalf("scheduled turn: %v, %v", err, as.sentPrompts)
			}
			got := as.sentPrompts[0]
			want := kind == "board reminder"
			if !strings.Contains(got, text) || strings.Contains(got, rulesHead) != want ||
				strings.Contains(got, taskStateHead) != want || strings.Contains(got, "旧任务停点") != want {
				t.Fatalf("wrong scheduled context: %s", got)
			}
		})
	}
}

func TestContextEnvelopeChatExpiresProfile(t *testing.T) {
	var calls atomic.Int32
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/context") {
			calls.Add(1)
			fmt.Fprint(w, `{"wiki":[{"path":"【懂你 alice】","desc":"Alice 的画像"}]}`)
			return
		}
		fmt.Fprint(w, `{"action":"reply"}`)
	}))
	defer gate.Close()
	e, a, p := exitFixture(t, nil)
	e.SetGate(gate.URL+"/decide", 1000, "reply")
	e.SetGateBurstWindow(1)
	const key = "discord:chat1"
	turn := func(who, text string) string {
		t.Helper()
		e.ReceiveMessage(p, &Message{SessionKey: key, Platform: "discord", ChannelID: "chat1", MessageID: text, UserID: who, UserName: who, Content: text, Mentioned: true, ReplyCtx: key})
		got := inputPrompt(t, a)
		inputDone(a, "ok")
		inputWait(t, func() bool { return !e.sessions.GetOrCreateActive(key).Busy() })
		return got
	}
	if got := turn("alice", "查一下记忆"); !strings.Contains(got, "Alice 的画像") {
		t.Fatalf("missing requested profile: %s", got)
	}
	const expired = "【个人资料已失效】"
	if got := turn("alice", "今天好热"); strings.Contains(got, expired) {
		t.Fatalf("same sender lost profile: %s", got)
	}
	if got := turn("bob", "你好"); !strings.Contains(got, expired) || strings.Contains(got, "Alice 的画像") {
		t.Fatalf("different sender still has previous profile: %s", got)
	}
	if got := turn("bob", "再说一句"); strings.Contains(got, expired) || calls.Load() != 1 {
		t.Fatalf("repeated expiry or unexpected lookup (%d): %s", calls.Load(), got)
	}
}
