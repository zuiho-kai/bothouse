package core

import (
	"strings"
	"testing"
	"time"
)

// #2186 审稿 P0-1/P0-3：主人邀请进来的朋友（Message.Guest）发「!命令」「/命令」只当普通话交给角色，
// 即使 admin_from 是 "*" 也不执行；同样的话主人发会执行（对照）。
func TestGuestRunsNoShellOrCommand(t *testing.T) {
	run := func(guest bool, text string) []string {
		p := &stubPlatformEngine{n: "test"}
		e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
		e.SetAdminFrom("*")
		e.handleMessage(p, &Message{SessionKey: "test:ch:x", Platform: "test", UserID: "guest-1", UserName: "f", Content: text, ReplyCtx: "ctx", Guest: guest})
		time.Sleep(300 * time.Millisecond)
		return p.getSent()
	}
	if got := strings.Join(run(false, "!echo shell-ran-2186"), "\n"); !strings.Contains(got, "shell-ran-2186") {
		t.Fatalf("control: owner shell should run, got %q", got)
	}
	if got := strings.Join(run(true, "!echo shell-ran-2186"), "\n"); strings.Contains(got, "shell-ran-2186") {
		t.Fatalf("guest ran a shell command: %q", got)
	}
	if got := strings.Join(run(false, "/help"), "\n"); got == "" {
		t.Fatal("control: owner /help should answer")
	}
	for _, s := range run(true, "/help") {
		if strings.Contains(strings.ToLower(s), "/new") {
			t.Fatalf("guest got command help: %q", s)
		}
	}
}

// #2186 二审 P1-2 ①：朋友发「/stop all」或光秃秃的「停」，不能停主人频道里正在跑的活；主人发照停（对照）。
func TestGuestStopAllStopsNothing(t *testing.T) {
	run := func(guest bool, text string) bool {
		f := &stopAllFixture{sess: map[string]*abortTurnSession{}, pending: map[string]*pendingPermission{}}
		p := &stubPlatformEngine{n: "test"}
		e := NewEngine("bot-a", &stubAgent{}, []Platform{p}, "", LangEnglish)
		defer e.Stop()
		e.SetAdminFrom("*")
		addBusyState(e, f, "test:room1:owner")
		e.handleMessage(p, &Message{SessionKey: "test:room1:guest-1", Platform: "test", MessageID: "m1",
			UserID: "guest-1", UserName: "f", Content: text, StopAll: true, Guest: guest, ReplyCtx: "ctx"})
		return f.stopped(t, "bot-a|test:room1:owner")
	}
	if !run(false, "/stop all") {
		t.Fatal("control: owner /stop all should stop the running turn")
	}
	if run(true, "/stop all") {
		t.Fatal("guest /stop all stopped the owner's turn")
	}
	if run(true, "停") {
		t.Fatal("guest bare stop word stopped the owner's turn")
	}
}

// #2186 二审 P1-2 ②③④：朋友的话不能回主人工作区的 [ask]、不能插进主人工作区、不能填主人进行到一半的配置，
// 本地门闸的停词也不归朋友。这些路径都看 steersWork。
func TestGuestSteersNoWork(t *testing.T) {
	guest := &Message{UserID: "guest-1", Guest: true, Content: "停", Mentioned: true}
	if guest.steersWork() {
		t.Fatal("guest steersWork = true")
	}
	if !(&Message{UserID: "owner"}).steersWork() {
		t.Fatal("owner steersWork = false")
	}
	if (&Message{UserID: "bot", FromBot: true}).steersWork() {
		t.Fatal("bot steersWork = true")
	}
	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("bot-a", &stubAgent{}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	if e.routeWorkspaceAnswer(p, &Message{UserID: "guest-1", Guest: true, ChannelID: "c", Content: "ask-0123abcd 同意"}) {
		t.Fatal("guest answered a workspace [ask]")
	}
	if e.handlePendingProviderAdd(p, guest, "sk-guest", "test:room1:owner") {
		t.Fatal("guest filled a pending provider add")
	}
	e.gateLocal = true
	if e.applyLocalStop(p, guest, &Session{}, "test:room1:owner") {
		t.Fatal("guest stop word handled by the local gate")
	}
}
