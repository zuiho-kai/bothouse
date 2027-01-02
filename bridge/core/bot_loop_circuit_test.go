package core

import (
	"strings"
	"testing"
	"time"
)

func TestBotLoopCircuit_TripsOnRapidBotTurnsEvenWithToolsAndRecoversOnHuman(t *testing.T) {
	origCfg := BotLoopProtectionStateConfig()
	origNow := botLoopNow
	t.Cleanup(func() {
		ConfigureBotLoopProtection(origCfg.Enabled, origCfg.MaxRounds, origCfg.Window)
		botLoopNow = origNow
	})

	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	botLoopNow = func() time.Time { return now }
	ConfigureBotLoopProtection(true, 4, 60*time.Second)

	bp := newBotLoopPair(t, "circuit-rapid")
	for i := 0; i < 4; i++ {
		e, p := bp.a, bp.pa
		if i%2 == 1 {
			e, p = bp.b, bp.pb
		}
		if got := bp.botCall(e, p); got != AddrSelf {
			t.Fatalf("round %d: botCall = %s, want self before threshold", i+1, got)
		}
		now = now.Add(5 * time.Second)
		bp.turn(e, p, true, 1, "still checking")
	}

	// 5th bot trigger within the 60s window must trip circuit breaker even though tools were called.
	if got := bp.botCall(bp.a, bp.pa); got != AddrOther {
		t.Fatalf("after 4 rapid bot rounds in window: botCall = %s, want other (circuit tripped)", got)
	}
	if got := bp.botCall(bp.b, bp.pb); got != AddrOther {
		t.Fatalf("second held botCall while tripped = %s, want other", got)
	}

	// Exactly one readable circuit breaker notice should have been posted.
	allSent := append(append([]string{}, bp.pa.getSent()...), bp.pb.getSent()...)
	alerts := 0
	for _, s := range allSent {
		if strings.Contains(s, "熔断") || strings.Contains(strings.ToLower(s), "circuit breaker") {
			alerts++
		}
	}
	if alerts != 1 {
		t.Fatalf("circuit breaker alerts = %d, want 1; sent=%q", alerts, allSent)
	}

	// Snapshot should report the channel as circuit_open.
	snaps := BotLoopCircuitSnapshot()
	found := false
	for _, st := range snaps {
		if st.Channel == bp.sk && st.CircuitOpen {
			found = true
			if st.WindowRounds < 4 {
				t.Fatalf("WindowRounds = %d, want >= 4", st.WindowRounds)
			}
		}
	}
	if !found {
		t.Fatalf("expected %q in BotLoopCircuitSnapshot with CircuitOpen=true, got %+v", bp.sk, snaps)
	}

	// Human message in the channel must automatically reset the circuit breaker.
	bp.humanSays(bp.a, bp.pa)
	if got := bp.botCall(bp.a, bp.pa); got != AddrSelf {
		t.Fatalf("after human intervention: botCall = %s, want self", got)
	}
}

func TestBotLoopCircuit_SlidingWindowAgesOutAndExplicitResetWorks(t *testing.T) {
	origCfg := BotLoopProtectionStateConfig()
	origNow := botLoopNow
	t.Cleanup(func() {
		ConfigureBotLoopProtection(origCfg.Enabled, origCfg.MaxRounds, origCfg.Window)
		botLoopNow = origNow
	})

	now := time.Date(2027, 1, 2, 13, 0, 0, 0, time.UTC)
	botLoopNow = func() time.Time { return now }
	ConfigureBotLoopProtection(true, 3, 30*time.Second)

	bp := newBotLoopPair(t, "circuit-window")
	bp.turn(bp.a, bp.pa, true, 1, "r1")
	now = now.Add(10 * time.Second)
	bp.turn(bp.b, bp.pb, true, 1, "r2")

	// Advance past the 30s window so r1 expires -> adding r3 keeps only 2 in window -> no trip.
	now = now.Add(25 * time.Second)
	bp.turn(bp.a, bp.pa, true, 1, "r3")
	if got := bp.botCall(bp.b, bp.pb); got != AddrSelf {
		t.Fatalf("expected aged-out turns not to trip circuit, got %s", got)
	}

	// One more within 30s brings active window to 3 (r2 aged out? Wait: r2 was at t+10, now is t+35 -> r2 at t+10 is 25s old, so r2+r3+r4 = 3 -> trips!).
	now = now.Add(2 * time.Second)
	bp.turn(bp.b, bp.pb, true, 1, "r4")
	if got := bp.botCall(bp.a, bp.pa); got != AddrOther {
		t.Fatalf("expected 3 turns within 30s window to trip circuit, got %s", got)
	}

	// Explicit reset should clear the breaker and resume forwarding.
	if !ResetBotLoopCircuit(bp.sk) {
		t.Fatal("expected ResetBotLoopCircuit to return true for tripped channel")
	}
	if got := bp.botCall(bp.a, bp.pa); got != AddrSelf {
		t.Fatalf("after explicit reset: botCall = %s, want self", got)
	}
}

func TestBotLoopCircuit_ScheduledTurnDoesNotClearTrippedCircuit(t *testing.T) {
	origCfg := BotLoopProtectionStateConfig()
	origNow := botLoopNow
	t.Cleanup(func() {
		ConfigureBotLoopProtection(origCfg.Enabled, origCfg.MaxRounds, origCfg.Window)
		botLoopNow = origNow
	})

	now := time.Date(2027, 1, 2, 14, 0, 0, 0, time.UTC)
	botLoopNow = func() time.Time { return now }
	ConfigureBotLoopProtection(true, 2, 60*time.Second)

	bp := newBotLoopPair(t, "circuit-sched")
	bp.turn(bp.a, bp.pa, true, 1, "r1")
	bp.turn(bp.b, bp.pb, true, 1, "r2")

	// Circuit is now open; bot call must be blocked.
	if got := bp.botCall(bp.a, bp.pa); got != AddrOther {
		t.Fatalf("before scheduled turn: botCall = %s, want other", got)
	}

	// Simulate a scheduled/cron turn finishing on the channel: must NOT clear the tripped circuit.
	bp.a.noteCallerTurn(bp.sk, "discord", "cron", "cron", bp.sk, false, true, false, false)
	noteBotLoopTurn(bp.a, bp.sk, 1)

	if got := bp.botCall(bp.b, bp.pb); got != AddrOther {
		t.Fatalf("scheduled turn unexpectedly cleared tripped circuit: botCall = %s, want other", got)
	}

	// Human intervention still recovers it.
	bp.humanSays(bp.a, bp.pa)
	if got := bp.botCall(bp.b, bp.pb); got != AddrSelf {
		t.Fatalf("after human message: botCall = %s, want self", got)
	}
}
