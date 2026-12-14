package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// User 12-08: the dialogue goes to the new context word for word and in order, nothing cut inside a message.
func TestHandoffDialogueVerbatimInOrder(t *testing.T) {
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	long := "结论在第一行。\n" + strings.Repeat("细节", 2000) + "\n最后一行问你：做不做？"
	hist := []HistoryEntry{
		{Role: "user", Content: "第一句：先看日志", Timestamp: at},
		{Role: "assistant", Content: long, Timestamp: at.Add(time.Minute)},
		{Role: "user", Content: "第二句：做\n要带测试", Timestamp: at.Add(2 * time.Minute)},
		{Role: "assistant", Content: "好，开工", Timestamp: at.Add(3 * time.Minute)},
	}
	got := handoffDialogue(hist, time.Time{}, handoffDialogueTokens)
	if !strings.Contains(got, "## 对话原文") {
		t.Fatalf("no section:\n%s", got)
	}
	prev := -1
	for _, want := range []string{"消息] 第一句：先看日志", "你] " + long, "消息] 第二句：做\n要带测试", "你] 好，开工"} {
		i := strings.Index(got, want)
		if i < 0 {
			t.Fatalf("missing or changed %q", clipRunes(want, 40, false))
		}
		if i <= prev {
			t.Fatalf("out of order at %q", clipRunes(want, 40, false))
		}
		prev = i
	}
	if strings.Contains(got, "略去") || strings.Contains(got, "更早的") {
		t.Fatalf("within budget nothing is left out:\n%s", clipRunes(got, 300, false))
	}
}

// Timer turns, the bridge's blocks before a person's words, silent replies and anything after the cutoff
// (the message opening the new context) are not dialogue.
func TestHandoffDialogueDropsTimerAndInjected(t *testing.T) {
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	hist := []HistoryEntry{
		{Role: "user", Content: "回看 #2451 交回" + timerSourceNote, Timestamp: at},
		{Role: "user", Content: "（队友状态：龙娘在修 bug）\n\n用户的真话", Timestamp: at.Add(time.Minute)},
		{Role: "assistant", Content: "NO_REPLY", Timestamp: at.Add(2 * time.Minute)},
		{Role: "assistant", Content: "收到\nNO_REPLY", Timestamp: at.Add(3 * time.Minute)},
		{Role: "user", Content: "这一轮的新消息", Timestamp: at.Add(10 * time.Minute)},
	}
	got := handoffDialogue(hist, at.Add(5*time.Minute), handoffDialogueTokens)
	for _, bad := range []string{timerSourceMark, "回看 #2451", "队友状态", "NO_REPLY", "这一轮的新消息"} {
		if strings.Contains(got, bad) {
			t.Fatalf("dialogue has %q:\n%s", bad, got)
		}
	}
	for _, want := range []string{"消息] 用户的真话", "你] 收到"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q:\n%s", want, got)
		}
	}
	if handoffDialogue(hist[:1], time.Time{}, handoffDialogueTokens) != "" {
		t.Fatal("only a timer turn: no section")
	}
	if got := dropCurrentTurn(hist, "[context]\n\n这一轮的新消息"); len(got) != len(hist)-1 {
		t.Fatalf("dropCurrentTurn kept %d of %d", len(got), len(hist))
	}
}

// Over budget the oldest go first, and in the older part a person's words are kept before the agent's.
func TestHandoffDialogueBudgetOldestFirstUserFirst(t *testing.T) {
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	var hist []HistoryEntry
	for i := 0; i < 20; i++ {
		hist = append(hist,
			HistoryEntry{Role: "user", Content: fmt.Sprintf("人话%02d", i), Timestamp: at.Add(time.Duration(2*i) * time.Minute)},
			HistoryEntry{Role: "assistant", Content: fmt.Sprintf("回复%02d %s", i, strings.Repeat("长", 300)), Timestamp: at.Add(time.Duration(2*i+1) * time.Minute)})
	}
	budget := 1200
	got := handoffDialogue(hist, time.Time{}, budget)
	if n := sealTokens(got); n > budget+200 {
		t.Fatalf("dialogue %d tokens over budget %d", n, budget)
	}
	if !strings.Contains(got, "回复19") || !strings.Contains(got, "人话19") {
		t.Fatalf("newest left out:\n%s", got)
	}
	if strings.Contains(got, "回复00") {
		t.Fatalf("oldest reply kept over newer ones:\n%s", got)
	}
	// every person's line fits (short); the agent's older replies do not
	for i := 0; i < 20; i++ {
		if !strings.Contains(got, fmt.Sprintf("人话%02d", i)) {
			t.Fatalf("person's line %d dropped before agent replies:\n%s", i, got)
		}
	}
	if !strings.Contains(got, "在旧记录里") {
		t.Fatalf("no mark where lines were left out:\n%s", got)
	}
	if strings.Index(got, "人话00") > strings.Index(got, "人话19") {
		t.Fatal("order broken")
	}
}

// A workspace context with no dialogue still gets its task's 用户原话 word for word.
func TestHandoffBlockWorkspaceTaskWords(t *testing.T) {
	dir := t.TempDir()
	notes := filepath.Join(t.TempDir(), "task.md")
	words := "把首轮改成对话原文\n不要模型改写"
	if err := os.WriteFile(notes, []byte("# 活\n\n## 用户原话\n"+words+"\n\n## 验收标准\n- 测试过\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeTaskBoard(t, dir, team.TaskBoardFile,
		`{"id":2900,"what":"首轮改对话原文","short":"对话原文","sk":"discord:chat1","status":"在做","ws":"discord:ws1","where":"`+notes+`"}`+"\n")
	a := &handoffStubAgent{handoffs: map[string]*SessionHandoff{"old": {Path: "/x/old.jsonl"}}}
	e := NewEngine("cj", a, []Platform{&stubPlatformEngine{n: "discord"}}, "", LangEnglish)
	defer e.Stop()
	e.dataDir = t.TempDir()
	e.SetTeam(dir, "橘", false)
	e.workspaceChatForTest = func(s string) bool { return teamChatKey(s) == "discord:ws1" }

	s := &Session{}
	s.SetHandoffFrom("old", "上下文太大")
	b := e.handoffBlock(s, "discord:ws1")
	for _, want := range []string{"## 这个工作区的活 #2900", notes, "### 用户原话\n" + words} {
		if !strings.Contains(b, want) {
			t.Fatalf("handoff lacks %q:\n%s", want, b)
		}
	}
	if strings.Contains(b, "## 对话原文") {
		t.Fatalf("no dialogue, no section:\n%s", b)
	}
	// a chat channel gets no workspace section
	s.SetHandoffFrom("old", "上下文太大")
	if b := e.handoffBlock(s, "discord:chat1"); strings.Contains(b, "这个工作区的活") {
		t.Fatalf("chat channel got the workspace task:\n%s", b)
	}
}

// Every agent takes the same path: the dialogue comes from the bridge's own history whether the agent reads
// its transcript, only reports usage, or neither.
func TestHandoffBlockSameForAllAgents(t *testing.T) {
	at := time.Now().Add(-time.Hour)
	for name, a := range map[string]Agent{
		"transcript": &handoffStubAgent{handoffs: map[string]*SessionHandoff{"old": {Path: "/x/old.jsonl", LastActivity: at.Add(time.Minute),
			Tail: []HistoryEntry{{Role: "user", Content: "transcript 里的另一份"}}}}},
		"none": &stubAgent{},
	} {
		t.Run(name, func(t *testing.T) {
			e := NewEngine("cj", a, []Platform{&stubPlatformEngine{n: "discord"}}, "", LangEnglish)
			defer e.Stop()
			s := &Session{}
			s.AddHistory("user", "帮我查一下 PR")
			s.AddHistory("assistant", "查了，#2870 还没合")
			s.AddHistory("user", "这一轮的新消息")
			s.SetHandoffFrom("old", "上下文太大")
			b := e.handoffBlock(s, "discord:chat1", "这一轮的新消息")
			for _, want := range []string{handoffHead + " old", "## 对话原文", "消息] 帮我查一下 PR", "你] 查了，#2870 还没合", handoffEnd} {
				if !strings.Contains(b, want) {
					t.Fatalf("handoff lacks %q:\n%s", want, b)
				}
			}
			for _, bad := range []string{"这一轮的新消息", "transcript 里的另一份"} {
				if strings.Contains(b, bad) {
					t.Fatalf("handoff has %q:\n%s", bad, b)
				}
			}
		})
	}
}

// A background run still running is listed from its run record; a finished one is not.
func TestHandoffRunningLines(t *testing.T) {
	e := NewEngine("cj", &stubAgent{}, []Platform{&stubPlatformEngine{n: "discord"}}, "", LangEnglish)
	defer e.Stop()
	e.dataDir = t.TempDir()
	mk := func(name, session string, exited bool) {
		d := filepath.Join(e.backgroundRunsDir(), name)
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		files := map[string]string{"session": session, "cmd": "go test ./core/\nsecond line", "pid": strconv.Itoa(os.Getpid())}
		if exited {
			files["exit"] = "0"
		}
		for f, v := range files {
			if err := os.WriteFile(filepath.Join(d, f), []byte(v), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	mk("run-a", "discord:chat1:u1", false)
	mk("run-b", "discord:chat1:u1", true)
	mk("run-c", "discord:chat2:u1", false)
	got := handoffRunningLines(e.dataDir, "discord:chat1:u1")
	if !strings.Contains(got, "run-a：go test ./core/") || strings.Contains(got, "second line") || strings.Contains(got, "run-b") || strings.Contains(got, "run-c") {
		t.Fatalf("running lines:\n%s", got)
	}
}

// Verify 12-08: messages this bot account posted outside the session (cron failures, progress posts,
// handbacks, task links) came back in the channel backfill and their later lines stayed in the dialogue,
// under a person's message. Such a message goes whole; a person's lines and the agent's own replies stay.
func TestHandoffDialogueDropsOwnAccountBackfillWhole(t *testing.T) {
	at := time.Date(2026, 12, 8, 14, 57, 0, 0, time.Local)
	self := "橘（你这个账号，但不是你在会话里写的，如定时任务输出）"
	turn := strings.Join([]string{
		"（频道里你上次看到之后的消息，按时间顺序，都是本条消息之前的旧消息；这是真实记录，先读它再回答）",
		"[14:50，7 分钟前] 瑞凤: 真人第一行",
		"真人第二行",
		"[14:51，6 分钟前] " + self + ": ❌ cron 失败",
		"/usr/bin/python3: can't open file '/tmp/reflector.py'",
		"",
		"做到哪：long.sh 已写好",
		"卡在哪：在等后台命令",
		"[14:53，4 分钟前] 瑞凤: 紧跟其后的真人消息",
		"[14:55，2 分钟前] " + self + ": # 交回：长程目标 #8 第二步",
		"📌 [out2-step2](https://discord.com/channels/1/2)",
		latestMark,
		"瑞凤：现在这条",
		"它的第二行",
	}, "\n")
	hist := []HistoryEntry{
		{Role: "user", Content: turn, Timestamp: at},
		{Role: "assistant", Content: "我在会话里回的\n第二行也留", Timestamp: at.Add(time.Minute)},
	}
	got := handoffDialogue(hist, time.Time{}, handoffDialogueTokens)
	for _, want := range []string{"真人第一行\n真人第二行", "紧跟其后的真人消息", "现在这条\n它的第二行", "我在会话里回的\n第二行也留", "含更早会话的对话"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q:\n%s", want, got)
		}
	}
	for _, bad := range []string{"你这个账号", "cron 失败", "can't open", "做到哪", "卡在哪", "交回", "out2-step2"} {
		if strings.Contains(got, bad) {
			t.Fatalf("own-account backfill line %q kept:\n%s", bad, got)
		}
	}
}
