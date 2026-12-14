package core

import (
	"strings"
	"testing"
	"time"
)

func TestResultDigestSharedOutcome(t *testing.T) {
	engine, platform := reportFixture(t)
	dest := resultDestination{engine: engine, chat: "discord:chat1"}
	for _, fail := range []bool{true, false} {
		first := resultNotice{46, "first", make(chan error, 1)}
		second := resultNotice{47, "second", make(chan error, 1)}
		window := resultWindow{pending: map[resultDestination][]resultNotice{dest: {first, second}}, interval: time.Second}
		if fail {
			platform.failSends = 1
		}
		window.flush(engine.ctx, platform, dest.chat, dest)
		for _, entry := range []resultNotice{first, second} {
			if err := <-entry.finished; (err != nil) != fail {
				t.Fatalf("board %d received %v, fail=%v", entry.board, err, fail)
			}
		}
	}
	if got := platform.sentTo(dest.chat); len(got) != 1 || !strings.Contains(got[0], "first\n\nsecond") {
		t.Fatalf("unexpected results: %v", got)
	}
}

func TestOnlyInternalRecoveryIsMuted(t *testing.T) {
	if !internalRecoveryWake("[停摆唤醒] 原事项 #4 的内部暂停") || internalRecoveryWake("[停摆唤醒] 本频道任务板 #4 停了") || internalRecoveryWake("用户追问") {
		t.Fatal("internal recovery must stay separate from questions and decisions")
	}
}
