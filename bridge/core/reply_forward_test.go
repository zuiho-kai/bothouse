package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	teampkg "github.com/chenhg5/cc-connect/core/team"
)

// A user's reply in a chat channel to a report of work still running in a workspace is handed to
// that workspace at once, marked as an interrupt (user 10-30 复盘: a changed acceptance criterion
// stayed in the chat channel and the workspace built the old version).
func TestReplyToRunningWorkHandedToWorkspace(t *testing.T) {
	p := &exitTestPlatform{inputTestPlatform: inputTestPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}}}
	e := NewEngine("orange", &inputTestAgent{}, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { e.cancel(); _ = e.Stop() })
	e.dataDir = t.TempDir()
	e.SetWorkspaceParentResolver(mapParent{"ws1": "chat1"})
	team := t.TempDir()
	e.SetTeam(team, "橘", true)
	where := writeReplyTaskHandoff(t, team)
	writeReplyTaskBoard(t, team, where, "discord:ws1")
	st := map[string]any{"version": teamWorkspaceStateVersion, "parents": map[string]any{}, "handoffs": map[string]any{"discord:ws1": []map[string]any{{"chat": "discord:chat1", "at": time.Now().Add(-time.Hour)}}}}
	b, _ := json.Marshal(st)
	if err := os.WriteFile(teamWorkspacePath(e.dataDir), b, 0o600); err != nil {
		t.Fatal(err)
	}
	lead := filepath.Join(e.dataDir, "collaboration", "runtime", "lead")
	if err := os.MkdirAll(lead, 0o700); err != nil {
		t.Fatal(err)
	}
	args := filepath.Join(t.TempDir(), "args")
	script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\" >> " + args + "; done\n"
	if err := os.WriteFile(filepath.Join(lead, "th"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	full := "[replying to 橘: 📬 #7「修登录」：改完待验]\n"
	msg := func(ch string) *Message {
		return &Message{Platform: "discord", ChannelID: ch, UserName: "瑞凤", Content: full + "验收改成：选免费模型就不显示按钮",
			Reference: &MessageReference{ID: "sent-1", Full: full, task: &replyTask{board: 7}}}
	}
	m := msg("chat1")
	e.forwardReplyToWorkspace(p, m)
	raw, _ := os.ReadFile(args)
	got := strings.Split(strings.TrimSpace(string(raw)), "\n")
	want := []string{"say", "--user", "7", "验收改成：选免费模型就不显示按钮"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("th args = %q, want %q", got, want)
	}
	if !m.Reference.task.forwarded {
		t.Fatal("reply not marked as handed over")
	}
	if text := e.replyTaskText(m.Reference.task, ""); !strings.Contains(text, "已由系统原样转过去") || strings.Contains(text, "追加要求用 th say") {
		t.Fatalf("lead background = %q", text)
	}

	// The answer to a question the work paused on resumes it (th again); a th that fails leaves the
	// reply to the lead (fwdFailed).
	it, _ := json.Marshal(map[string]any{"id": 7, "what": "修登录掉线", "where": where, "chat": "discord:chat1", "paused": "10-29 11:00", "wait_kind": "user"})
	writeTaskBoard(t, team, teampkg.TaskBoardFile, string(it)+"\n")
	_ = os.Remove(args)
	e.forwardReplyToWorkspace(p, msg("chat1"))
	raw, _ = os.ReadFile(args)
	if got, want := strings.TrimSpace(string(raw)), "again\n--user\n7\n验收改成：选免费模型就不显示按钮"; got != want {
		t.Fatalf("th args = %q, want %q", got, want)
	}
	if err := os.WriteFile(filepath.Join(lead, "th"), []byte("#!/bin/sh\necho 'th: 没空的工作区' >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	failed := msg("chat1")
	e.forwardReplyToWorkspace(p, failed)
	if tk := failed.Reference.task; tk.forwarded || !tk.fwdFailed {
		t.Fatalf("failed hand-over: forwarded=%v fwdFailed=%v", tk.forwarded, tk.fwdFailed)
	}
	if err := os.WriteFile(filepath.Join(lead, "th"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	// A reply made inside the workspace itself is not forwarded again.
	writeReplyTaskBoard(t, team, where, "discord:ws1")
	_ = os.Remove(args)
	e.forwardReplyToWorkspace(p, msg("ws1"))
	if _, err := os.Stat(args); err == nil {
		t.Fatal("reply in the workspace was forwarded")
	}
}

// The user messages of the lead turn that handed work to a workspace belong to that work: a later
// reply to one of them (user 10-30 11:05 replied to their own request) finds the task.
func TestHandoffTurnMessagesBelongToTask(t *testing.T) {
	team := t.TempDir()
	e := &Engine{dataDir: t.TempDir(), team: &teamState{dir: team, inject: true}}
	start := time.Now().Add(-time.Minute)
	it := map[string]any{"id": 7, "what": "修登录", "who": "橘", "where": "/n/a.md", "at": time.Now().Format("01-02 15:04"),
		"sk": "discord:ws1", "ws": "discord:ws1", "bound": time.Now().UTC().Format(time.RFC3339), "chat": "discord:chat1"}
	old := map[string]any{"id": 6, "what": "旧活", "who": "橘", "where": "/n/b.md", "at": time.Now().Add(-2 * time.Hour).Format("01-02 15:04"),
		"sk": "discord:ws2", "ws": "discord:ws2", "bound": time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339), "chat": "discord:chat1"}
	a, _ := json.Marshal(old)
	b, _ := json.Marshal(it)
	writeTaskBoard(t, team, teampkg.TaskBoardFile, string(a)+"\n"+string(b)+"\n")
	e.noteTurnHandoffs("discord:chat1:u1", []string{"m-request", "m-followup"}, start)
	for _, id := range []string{"m-request", "m-followup"} {
		if got := e.replyTaskBoard(id); got != 7 {
			t.Fatalf("%s → board %d, want 7", id, got)
		}
	}
	e.noteTurnHandoffs("discord:chat9:u1", []string{"m-other"}, start)
	if got := e.replyTaskBoard("m-other"); got != 0 {
		t.Fatalf("message of another chat tied to board %d", got)
	}
}

// #2386 (12-05 16:15): 彩虹猫, not the lead, handed #2346 to a workspace from her channel. The user
// asked 「什么进度」 in reply to the task's message, she answered, and the user replied to her answer
// with a new request. That answer belongs to the work (chain: her turn's message was already about
// it and the turn handed nothing else over), and her engine — the dispatcher, not the lead — hands
// the reply to the workspace. The lead's engine does not forward it twice.
func TestReplyChainToDispatchedWorkHandedToWorkspace(t *testing.T) {
	newEngine := func(name string, isLead bool) (*Engine, *replyRecPlatform, string, string) {
		p := &replyRecPlatform{exitTestPlatform: &exitTestPlatform{inputTestPlatform: inputTestPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}}}}
		e := NewEngine(name, &inputTestAgent{}, []Platform{p}, "", LangEnglish)
		t.Cleanup(func() { e.cancel(); _ = e.Stop() })
		e.dataDir = t.TempDir()
		e.SetWorkspaceParentResolver(mapParent{"ws1": "chat1"})
		team := t.TempDir()
		e.SetTeam(team, name, isLead)
		where := writeReplyTaskHandoff(t, team)
		it := map[string]any{"id": 7, "what": "修登录掉线", "short": "修登录", "status": "在做", "who": "工作区1彩虹猫", "where": where, "at": "10-29 10:00",
			"sk": "discord:ws1", "ws": "discord:ws1", "bound": "2026-10-29T02:00:00Z", "chat": "discord:chat1", "dispatcher": "caihongmao"}
		b, _ := json.Marshal(it)
		writeTaskBoard(t, team, teampkg.TaskBoardFile, string(b)+"\n")
		st := map[string]any{"version": teamWorkspaceStateVersion, "parents": map[string]any{}, "handoffs": map[string]any{"discord:ws1": []map[string]any{{"chat": "discord:chat1", "board": 7, "at": time.Now().Add(-time.Hour)}}}}
		raw, _ := json.Marshal(st)
		if err := os.WriteFile(teamWorkspacePath(e.dataDir), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		lead := filepath.Join(e.dataDir, "collaboration", "runtime", "lead")
		if err := os.MkdirAll(lead, 0o700); err != nil {
			t.Fatal(err)
		}
		args := filepath.Join(t.TempDir(), "args")
		script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\" >> " + args + "; done\n"
		if err := os.WriteFile(filepath.Join(lead, "th"), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		return e, p, where, args
	}
	e, p, _, args := newEngine("caihongmao", false)
	e.noteReplyTask("task-msg", 7) // the message that handed the work over

	// 「什么进度」 replies to the task's message: tied to the work, and her answer is too.
	ask := &Message{Platform: "discord", ChannelID: "chat1", MessageID: "u-progress", UserName: "瑞凤", Content: "什么进度",
		Reference: &MessageReference{ID: "task-msg"}}
	e.noteReplyTaskOf(ask)
	if ask.Reference.task == nil || ask.Reference.task.board != 7 {
		t.Fatalf("reply to the task message not tied: %+v", ask.Reference.task)
	}
	rc := recordTurnReplyTask(e, p, "chat1", ask.MessageID, e.replyTaskBoard(ask.MessageID))
	if err := p.Send(context.Background(), rc, "正在真机上跑着"); err != nil {
		t.Fatal(err)
	}
	if got := e.replyTaskBoard("sent-1"); got != 7 {
		t.Fatalf("her progress answer tied to board %d, want 7", got)
	}

	// The user replies to her answer: handed to the workspace by her engine.
	_ = os.Remove(args)
	m := &Message{Platform: "discord", ChannelID: "chat1", MessageID: "u-new", UserName: "瑞凤", Content: "第二十题特征是什么，sub定位一下",
		Reference: &MessageReference{ID: "sent-1"}}
	e.noteReplyTaskOf(m)
	e.forwardReplyToWorkspace(p, m)
	raw, _ := os.ReadFile(args)
	want := []string{"say", "--user", "7", "第二十题特征是什么，sub定位一下"}
	if got := strings.Split(strings.TrimSpace(string(raw)), "\n"); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("th args = %q, want %q", got, want)
	}

	// The lead's engine sees the same message but the work is not its own: no second forward.
	l, lp, _, largs := newEngine("jingyu", true)
	l.noteReplyTask("sent-1", 7)
	lm := &Message{Platform: "discord", ChannelID: "chat1", MessageID: "u-new", UserName: "瑞凤", Content: m.Content,
		Reference: &MessageReference{ID: "sent-1"}}
	l.noteReplyTaskOf(lm)
	l.forwardReplyToWorkspace(lp, lm)
	if _, err := os.Stat(largs); err == nil {
		t.Fatal("the lead forwarded work another bot handed over")
	}
}

// #2513 现场重放 (12-07): the user's 17:53 message made 橘's turn hand #2505 to a workspace; her
// answer reported that and ended by asking the user to confirm the #2479 plan. The user replied
// 17:59 「对的，就是你最后总结的那样」 to that answer. It was handed to #2505's workspace marked
// 「打断：按新要求做」. Now the answer is a free chat reply: the reply is not handed over, not tied
// further, and the lead is told it may be about other work.
func TestReplyToMixedLeadAnswerNotForwarded(t *testing.T) {
	p := &replyRecPlatform{exitTestPlatform: &exitTestPlatform{inputTestPlatform: inputTestPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}}}}
	e := NewEngine("maomao", &inputTestAgent{}, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { e.cancel(); _ = e.Stop() })
	e.dataDir = t.TempDir()
	e.SetWorkspaceParentResolver(mapParent{"1579350638549139578": "1566735536247537724"})
	team := t.TempDir()
	e.SetTeam(team, "橘", true)
	where := writeReplyTaskHandoff(t, team)
	it := map[string]any{"id": 2505, "what": "修根因：用户的话传到工作区后还是做偏", "short": "原话传偏", "status": "在做", "who": "工作区6maomao", "where": where,
		"at": time.Now().Add(-6 * time.Minute).Format("01-02 15:04"), "sk": "discord:1579350638549139578", "ws": "discord:1579350638549139578",
		"bound": time.Now().Add(-6 * time.Minute).UTC().Format(time.RFC3339), "chat": "discord:1566735536247537724"}
	b, _ := json.Marshal(it)
	writeTaskBoard(t, team, teampkg.TaskBoardFile, string(b)+"\n")
	st := map[string]any{"version": teamWorkspaceStateVersion, "parents": map[string]any{}, "handoffs": map[string]any{"discord:1579350638549139578": []map[string]any{{"chat": "discord:1566735536247537724", "board": 2505, "at": time.Now().Add(-6 * time.Minute)}}}}
	raw, _ := json.Marshal(st)
	if err := os.WriteFile(teamWorkspacePath(e.dataDir), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	lead := filepath.Join(e.dataDir, "collaboration", "runtime", "lead")
	if err := os.MkdirAll(lead, 0o700); err != nil {
		t.Fatal(err)
	}
	args := filepath.Join(t.TempDir(), "args")
	script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\" >> " + args + "; done\n"
	if err := os.WriteFile(filepath.Join(lead, "th"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	// 17:53 turn: the user's message handed #2505 over (noteTurnHandoffs), then the turn's answer
	// is recorded the way composeTurnResult does it.
	before := e.replyTaskBoard("1579420636546203720") // 0: a new message, not a reply to any work
	e.noteTurnHandoffs("discord:1566735536247537724:727153614614822942", []string{"1579420636546203720"}, time.Now().Add(-7*time.Minute))
	if got := e.replyTaskBoard("1579420636546203720"); got != 2505 {
		t.Fatalf("17:53 message tied to %d", got)
	}
	rc := recordTurnReplyTask(e, p, "1566735536247537724", "1579420636546203720", before)
	if err := p.Send(context.Background(), rc, "**现象**：你的话明明会传给工作区…**要你做的**：方案这头…你回个「对」或者改一句，我马上派。"); err != nil {
		t.Fatal(err)
	}

	// 17:59 reply.
	full := "[replying to Claude橘: **现象**：你的话明明会传给工作区…你回个「对」或者改一句，我马上派。]\n"
	m := &Message{Platform: "discord", ChannelID: "1566735536247537724", MessageID: "1579422226501865537", UserName: "zuiho_kai",
		Content: full + "对的，就是你最后总结的那样", Reference: &MessageReference{ID: "sent-1", Full: full}}
	e.noteReplyTaskOf(m)
	e.forwardReplyToWorkspace(p, m)
	if _, err := os.Stat(args); err == nil {
		got, _ := os.ReadFile(args)
		t.Fatalf("17:59 reply handed to #2505's workspace: %q", got)
	}
	if m.Reference.task == nil || !m.Reference.task.unsure || m.Reference.task.forwarded {
		t.Fatalf("17:59 reply task = %+v", m.Reference.task)
	}
	if got := e.replyTaskBoard(m.MessageID); got != 0 {
		t.Fatalf("17:59 reply itself tied to #%d", got)
	}
	text := e.replyTaskText(m.Reference.task, replyTaskQuote(m.Reference))
	if strings.Contains(text, "已由系统原样转过去") || !strings.Contains(text, "可能讲了不止一件活") {
		t.Fatalf("lead background = %q", text)
	}

	// A workspace report about #2505 is still about that work alone: a reply to it is handed over.
	e.noteReplyTask("report-2505", 2505)
	r := &Message{Platform: "discord", ChannelID: "1566735536247537724", MessageID: "u-r", UserName: "zuiho_kai", Content: "验收改成重放三条",
		Reference: &MessageReference{ID: "report-2505"}}
	e.noteReplyTaskOf(r)
	e.forwardReplyToWorkspace(p, r)
	got, _ := os.ReadFile(args)
	if !strings.Contains(string(got), "say\n--user\n2505\n验收改成重放三条") {
		t.Fatalf("reply to the report not handed over: %q", got)
	}

	// A message recorded under two works is unsure too.
	e.noteReplyTask("two", 2505)
	e.noteReplyTask("two", 2479)
	if _, unsure := replyTaskLookup(e, "two"); !unsure {
		t.Fatal("message of two works not unsure")
	}
}
