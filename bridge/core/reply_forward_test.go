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
	if err := os.WriteFile(filepath.Join(lead, "ws-forward"), []byte(script), 0o700); err != nil {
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
	want := []string{"--interrupt", "--notes", where, replyForwardPrefix + "验收改成：选免费模型就不显示按钮"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("ws-forward args = %q, want %q", got, want)
	}
	if !m.Reference.task.forwarded {
		t.Fatal("reply not marked as handed over")
	}
	if text := e.replyTaskText(m.Reference.task, ""); !strings.Contains(text, "已由系统原样转过去") || strings.Contains(text, "追加要求用 ws-forward") {
		t.Fatalf("lead background = %q", text)
	}

	// A reply made inside the workspace itself is not forwarded again.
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
// with a new request. That answer belongs to the work (chain), and her engine — the dispatcher,
// not the lead — hands the reply to the workspace. The lead's engine does not forward it twice.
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
		if err := os.WriteFile(filepath.Join(lead, "ws-forward"), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		return e, p, where, args
	}
	e, p, where, args := newEngine("caihongmao", false)
	e.noteReplyTask("task-msg", 7) // the message that handed the work over

	// 「什么进度」 replies to the task's message: tied to the work, and her answer is too.
	ask := &Message{Platform: "discord", ChannelID: "chat1", MessageID: "u-progress", UserName: "瑞凤", Content: "什么进度",
		Reference: &MessageReference{ID: "task-msg"}}
	e.noteReplyTaskOf(ask)
	if ask.Reference.task == nil || ask.Reference.task.board != 7 {
		t.Fatalf("reply to the task message not tied: %+v", ask.Reference.task)
	}
	rc := e.recordReplyTask(p, "chat1", e.replyTaskBoard(ask.MessageID))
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
	want := []string{"--interrupt", "--notes", where, replyForwardPrefix + "第二十题特征是什么，sub定位一下"}
	if got := strings.Split(strings.TrimSpace(string(raw)), "\n"); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("ws-forward args = %q, want %q", got, want)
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
