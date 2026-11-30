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
