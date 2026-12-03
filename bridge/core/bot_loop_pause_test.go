package core

import (
	"strings"
	"testing"
	"time"
)

// botLoopPair is two roles (each its own engine, as in a real team) sharing one channel.
type botLoopPair struct {
	t    *testing.T
	sk   string
	a, b *Engine
	pa   *stubPlatformEngine
	pb   *stubPlatformEngine
}

func newBotLoopPair(t *testing.T, channel string) *botLoopPair {
	t.Helper()
	pa := &stubPlatformEngine{n: "discord"}
	pb := &stubPlatformEngine{n: "discord"}
	a := NewEngine("subA", &stubAgent{}, []Platform{pa}, "", LangChinese)
	b := NewEngine("subB", &stubAgent{}, []Platform{pb}, "", LangChinese)
	sk := "discord:" + channel
	resetBotLoop(sk)
	t.Cleanup(func() { resetBotLoop(sk) })
	return &botLoopPair{t: t, sk: sk, a: a, b: b, pa: pa, pb: pb}
}

// turn runs one full turn of e in the channel through processInteractiveEvents: the turn is
// recorded as started by a bot (or a person), and the agent calls `tools` tools before replying.
func (bp *botLoopPair) turn(e *Engine, p Platform, fromBot bool, tools int, reply string) {
	bp.t.Helper()
	user := "bot-peer"
	if !fromBot {
		user = "human-1"
	}
	e.noteCallerTurn(bp.sk, "discord", user, user, "", fromBot, false, false, false)
	session := e.sessions.GetOrCreateActive(bp.sk)
	as := newControllableSession("s-" + e.name)
	state := &interactiveState{agentSession: as, platform: p, replyCtx: "ctx"}
	e.interactiveMu.Lock()
	e.interactiveStates[bp.sk] = state
	e.interactiveMu.Unlock()
	for i := 0; i < tools; i++ {
		as.events <- Event{Type: EventToolUse, ToolName: "Bash", ToolInput: "ls"}
		as.events <- Event{Type: EventToolResult, ToolName: "Bash", ToolResult: "ok"}
	}
	as.events <- Event{Type: EventText, Content: reply}
	as.events <- Event{Type: EventResult, Content: reply, Done: true}
	e.processInteractiveEvents(state, session, e.sessions, bp.sk, "m", time.Now(), nil, nil, nil)
}

// botCall is a teammate's @ of e in the channel; it reports what routing decided.
func (bp *botLoopPair) botCall(e *Engine, p Platform) Addressee {
	msg := &Message{SessionKey: bp.sk, ChannelID: strings.TrimPrefix(bp.sk, "discord:"), Platform: "discord",
		UserID: "bot-peer", UserName: "peer", Content: "<@me> 收到", Mentioned: true, FromBot: true, ReplyCtx: "ctx"}
	return e.addresseeOf(p, msg)
}

func (bp *botLoopPair) humanSays(e *Engine, p Platform) {
	msg := &Message{SessionKey: bp.sk, ChannelID: strings.TrimPrefix(bp.sk, "discord:"), Platform: "discord",
		UserID: "human-1", UserName: "human", Content: "你们继续", ReplyCtx: "ctx"}
	e.addresseeOf(p, msg)
}

func pauseNotices(p *stubPlatformEngine) int {
	n := 0
	for _, s := range p.getSent() {
		if strings.Contains(s, "【系统】") && strings.Contains(s, "没用工具") {
			n++
		}
	}
	return n
}

// Two bots only say "收到" to each other with no tool: three bot-started turns run, the call
// after them does not start a turn, and one system notice is posted (only once).
func TestBotLoopPause_IdleConfirmationsHeldAfterThreeRounds(t *testing.T) {
	bp := newBotLoopPair(t, "loop-idle")
	bp.turn(bp.a, bp.pa, false, 0, "好的，我来") // a person started this one: not counted
	for i, side := range []struct {
		e *Engine
		p *stubPlatformEngine
	}{{bp.b, bp.pb}, {bp.a, bp.pa}, {bp.b, bp.pb}} {
		target := []*Engine{bp.b, bp.a, bp.b}[i]
		tp := []Platform{bp.pb, bp.pa, bp.pb}[i]
		if got := bp.botCall(target, tp); got != AddrSelf {
			t.Fatalf("round %d: bot call = %s, want self (not yet capped)", i+1, got)
		}
		bp.turn(side.e, side.p, true, 0, "收到")
	}
	if got := bp.botCall(bp.a, bp.pa); got != AddrOther {
		t.Fatalf("after 3 idle bot rounds: bot call = %s, want other (held for the lead)", got)
	}
	if got := bp.botCall(bp.b, bp.pb); got != AddrOther {
		t.Fatalf("second held call = %s, want other", got)
	}
	if n := pauseNotices(bp.pa) + pauseNotices(bp.pb); n != 1 {
		t.Fatalf("pause notices = %d, want exactly 1; sent a=%q b=%q", n, bp.pa.getSent(), bp.pb.getSent())
	}
}

// Bots that call tools while handing work back and forth are never held.
func TestBotLoopPause_ToolTurnsNotHeld(t *testing.T) {
	bp := newBotLoopPair(t, "loop-tools")
	for i := 0; i < 6; i++ {
		e, p := bp.a, bp.pa
		if i%2 == 1 {
			e, p = bp.b, bp.pb
		}
		if got := bp.botCall(e, p); got != AddrSelf {
			t.Fatalf("round %d: bot call = %s, want self", i+1, got)
		}
		bp.turn(e, p, true, 1, "改好了")
	}
	if got := bp.botCall(bp.a, bp.pa); got != AddrSelf {
		t.Fatalf("after 6 tool rounds: bot call = %s, want self", got)
	}
	if n := pauseNotices(bp.pa) + pauseNotices(bp.pb); n != 0 {
		t.Fatalf("pause notices = %d, want 0", n)
	}
}

// A tool turn in the middle of idle ones clears the count too.
func TestBotLoopPause_ToolTurnClearsCount(t *testing.T) {
	bp := newBotLoopPair(t, "loop-tool-reset")
	bp.turn(bp.a, bp.pa, true, 0, "收到")
	bp.turn(bp.b, bp.pb, true, 0, "收到")
	bp.turn(bp.a, bp.pa, true, 2, "跑完了")
	bp.turn(bp.b, bp.pb, true, 0, "收到")
	bp.turn(bp.a, bp.pa, true, 0, "收到")
	if got := bp.botCall(bp.b, bp.pb); got != AddrSelf {
		t.Fatalf("2 idle rounds after a tool turn: bot call = %s, want self", got)
	}
}

// A person speaking clears the count: two idle rounds, a person, two idle rounds is not held;
// one more idle round is.
func TestBotLoopPause_HumanResets(t *testing.T) {
	bp := newBotLoopPair(t, "loop-human")
	bp.turn(bp.a, bp.pa, true, 0, "收到")
	bp.turn(bp.b, bp.pb, true, 0, "收到")
	bp.humanSays(bp.a, bp.pa)
	bp.turn(bp.a, bp.pa, true, 0, "收到")
	bp.turn(bp.b, bp.pb, true, 0, "收到")
	if got := bp.botCall(bp.a, bp.pa); got != AddrSelf {
		t.Fatalf("after a person spoke and 2 idle rounds: bot call = %s, want self", got)
	}
	bp.turn(bp.a, bp.pa, true, 0, "收到")
	if got := bp.botCall(bp.b, bp.pb); got != AddrOther {
		t.Fatalf("3 idle rounds since the person: bot call = %s, want other", got)
	}
	// The person speaks again: the channel runs again.
	bp.humanSays(bp.b, bp.pb)
	if got := bp.botCall(bp.b, bp.pb); got != AddrSelf {
		t.Fatalf("after the person spoke again: bot call = %s, want self", got)
	}
}

// A turn a person started (or the lead's scheduled wake) clears the count.
func TestBotLoopPause_NonBotTurnResets(t *testing.T) {
	bp := newBotLoopPair(t, "loop-human-turn")
	bp.turn(bp.a, bp.pa, true, 0, "收到")
	bp.turn(bp.b, bp.pb, true, 0, "收到")
	bp.turn(bp.a, bp.pa, true, 0, "收到")
	bp.turn(bp.a, bp.pa, false, 0, "定了，按 A 做")
	if got := bp.botCall(bp.b, bp.pb); got != AddrSelf {
		t.Fatalf("after a person-started turn: bot call = %s, want self", got)
	}
}
