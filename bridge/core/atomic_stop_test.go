package core

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAtomicStop_CancelsTurnRetryIdleWakeAndBlocksWatchdogs(t *testing.T) {
	dir := t.TempDir()
	sk := "discord:stop-chan-1"
	t.Cleanup(func() { ClearWatchdogPause(sk) })

	p := &stubPlatformEngine{n: "discord"}
	e := NewEngine("demo", &stubAgent{}, []Platform{p}, "", LangEnglish)
	e.dataDir = dir
	e.platformLifecycleMu.Lock()
	e.platformReady[p] = true
	e.platformLifecycleMu.Unlock()
	t.Cleanup(func() { _ = e.Stop() })

	// 1. Live non-ACP turn with an active retryCancel func (normalCleanup path).
	retryCancelled := false
	as := newControllableSession("s-stop")
	state := &interactiveState{
		agentSession: as,
		platform:     p,
		replyCtx:     "ctx",
		retryCancel:  func() { retryCancelled = true },
	}
	e.interactiveMu.Lock()
	e.interactiveStates[sk] = state
	e.interactiveMu.Unlock()

	// 2. Pending capacity retry entry for the same session.
	redelivered := false
	e.capMu.Lock()
	e.capPending = append(e.capPending, capPendingEntry{
		key:      sk,
		platform: "discord",
		redeliver: func() {
			redelivered = true
		},
	})
	e.capMu.Unlock()

	// 3. Armed idle-wake timer for the same workspace/channel.
	handoff := TeamHandoff{
		Chat:  "discord:parent-chat",
		Title: "sample task",
		Owner: "demo",
		At:    time.Now().Add(-2 * time.Minute),
		Due:   time.Now().Add(-time.Second),
	}
	scheduleIdleWake(e, 5*time.Second, idleAssignment{key: sk, h: handoff})

	// Execute atomic stop.
	res := AtomicStopSession([]*Engine{e}, AtomicStopRequest{
		Project:    "demo",
		SessionKey: sk,
		Reason:     "user_stop",
	})

	if !res.WatchdogPaused {
		t.Fatalf("expected WatchdogPaused = true, got %+v", res)
	}
	if !IsWatchdogPaused(sk) {
		t.Fatalf("expected IsWatchdogPaused(%q) = true", sk)
	}
	if !retryCancelled {
		t.Fatal("expected state.retryCancel to be invoked during normalCleanup")
	}
	if res.CancelledRetries < 1 {
		t.Fatalf("expected CancelledRetries >= 1, got %d", res.CancelledRetries)
	}
	if res.CancelledIdleWakes < 1 {
		t.Fatalf("expected CancelledIdleWakes >= 1, got %d", res.CancelledIdleWakes)
	}

	// Flush capacity retries -> must NOT re-deliver.
	e.flushCapacityPending()
	if redelivered {
		t.Fatal("capacity retry re-delivered despite atomic stop")
	}

	// Outer watchdog autoResume & check must NOT wake/resume or park while paused.
	parked := false
	w := newHandoffWatch(e)
	w.park = func(key, chat string, at time.Time) (bool, error) {
		parked = true
		return true, nil
	}
	w.progress = func(key string, h TeamHandoff, since time.Time) (watchProgress, error) {
		return watchProgressNone, nil
	}
	nextDue := w.check(watchDue{key: sk, h: handoff}, time.Now())
	if parked {
		t.Fatal("handoffWatch.check parked a watchdog-paused workspace")
	}
	if nextDue.IsZero() {
		t.Fatal("expected handoffWatch.check to defer check rather than dropping handoff")
	}

	sentBefore := len(p.getSent())
	w.autoResume(p, sk, handoff)
	if len(p.getSent()) != sentBefore {
		t.Fatalf("handoffWatch.autoResume sent messages while watchdog paused: %q", p.getSent())
	}

	// rearmIdleWakes must skip paused workspaces.
	_ = w.rearmIdleWakes([]idleAssignment{{key: sk, h: handoff}})
	if got := cancelIdleWakesForKey(e, sk); got != 0 {
		t.Fatalf("rearmIdleWakes armed %d timers for watchdog-paused workspace", got)
	}
}

func TestAtomicStop_HumanMessageAndManagementEndpoints(t *testing.T) {
	sk := "discord:stop-api-1"
	t.Cleanup(func() {
		ClearWatchdogPause(sk)
		ResetBotLoopCircuit(sk)
	})

	p := &stubPlatformEngine{n: "discord"}
	e := NewEngine("demo", &stubAgent{}, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })

	as := newControllableSession("s-api")
	state := &interactiveState{agentSession: as, platform: p, replyCtx: "ctx"}
	e.interactiveMu.Lock()
	e.interactiveStates[sk] = state
	e.interactiveMu.Unlock()

	m := NewManagementServer(0, "tok", nil)
	m.RegisterEngine("demo", e)

	// 1. POST /api/v1/stop
	body, _ := json.Marshal(map[string]any{
		"project":     "demo",
		"session_key": sk,
		"reason":      "ui_stop",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/stop", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	m.handleAtomicStop(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/stop status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !IsWatchdogPaused(sk) {
		t.Fatal("expected watchdog hold after POST /api/v1/stop")
	}

	// 2. GET /api/v1/stop/holds lists the hold
	reqHolds := httptest.NewRequest(http.MethodGet, "/api/v1/stop/holds", nil)
	recHolds := httptest.NewRecorder()
	m.handleStopHolds(recHolds, reqHolds)
	if recHolds.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/stop/holds status = %d", recHolds.Code)
	}
	var holdsEnv struct {
		Data struct {
			Holds []WatchdogPauseHold `json:"holds"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recHolds.Body.Bytes(), &holdsEnv); err != nil {
		t.Fatalf("decode holds: %v", err)
	}
	foundHold := false
	for _, h := range holdsEnv.Data.Holds {
		if h.Key == sk {
			foundHold = true
		}
	}
	if !foundHold {
		t.Fatalf("expected hold for %q in %+v", sk, holdsEnv.Data.Holds)
	}

	// 3. Human sending "/stop" must NOT clear the hold; regular message MUST clear it.
	noteBotLoopMessage(&Message{SessionKey: sk, Content: "/stop", FromBot: false})
	if !IsWatchdogPaused(sk) {
		t.Fatal("stop command message unexpectedly cleared watchdog pause")
	}
	noteBotLoopMessage(&Message{SessionKey: sk, Content: "please continue", FromBot: false})
	if IsWatchdogPaused(sk) {
		t.Fatal("regular human message failed to clear watchdog pause")
	}

	// 4. Re-pause via POST /api/v1/projects/demo/stop and clear via POST /api/v1/stop/resume.
	reqProjStop := httptest.NewRequest(http.MethodPost, "/api/v1/projects/demo/stop", bytes.NewReader([]byte(`{"session_key":"`+sk+`"}`)))
	recProjStop := httptest.NewRecorder()
	m.handleProjectStop(recProjStop, reqProjStop, "demo")
	if recProjStop.Code != http.StatusOK || !IsWatchdogPaused(sk) {
		t.Fatalf("project stop failed: code=%d paused=%v body=%s", recProjStop.Code, IsWatchdogPaused(sk), recProjStop.Body.String())
	}

	reqResume := httptest.NewRequest(http.MethodPost, "/api/v1/stop/resume", bytes.NewReader([]byte(`{"session_key":"`+sk+`"}`)))
	recResume := httptest.NewRecorder()
	m.handleStopResume(recResume, reqResume)
	if recResume.Code != http.StatusOK || IsWatchdogPaused(sk) {
		t.Fatalf("stop resume failed: code=%d paused=%v body=%s", recResume.Code, IsWatchdogPaused(sk), recResume.Body.String())
	}

	// 5. Bot-loop status & reset endpoints.
	origCfg := BotLoopProtectionStateConfig()
	t.Cleanup(func() { ConfigureBotLoopProtection(origCfg.Enabled, origCfg.MaxRounds, origCfg.Window) })
	ConfigureBotLoopProtection(true, 2, time.Minute)
	botLoops.mu.Lock()
	botLoops.m[sk] = &botLoopState{circuitOpen: true, window: []time.Time{time.Now(), time.Now()}, lastBot: "demo"}
	botLoops.mu.Unlock()

	reqBL := httptest.NewRequest(http.MethodGet, "/api/v1/bot-loop/status", nil)
	recBL := httptest.NewRecorder()
	m.handleBotLoopStatus(recBL, reqBL)
	if recBL.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/bot-loop/status = %d", recBL.Code)
	}

	reqBLReset := httptest.NewRequest(http.MethodPost, "/api/v1/bot-loop/reset", bytes.NewReader([]byte(`{"channel":"`+sk+`"}`)))
	recBLReset := httptest.NewRecorder()
	m.handleBotLoopReset(recBLReset, reqBLReset)
	if recBLReset.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/bot-loop/reset = %d, body=%s", recBLReset.Code, recBLReset.Body.String())
	}
	for _, st := range BotLoopCircuitSnapshot() {
		if st.Channel == sk && st.CircuitOpen {
			t.Fatalf("circuit still open after reset: %+v", st)
		}
	}
}

func TestAtomicStop_ProjectWidePausesIdleOnlyTargetsAndTracksPerEngineAffected(t *testing.T) {
	ClearWatchdogPause("*")
	t.Cleanup(func() { ClearWatchdogPause("*") })

	engA := &Engine{
		name:              "alpha",
		ctx:               context.Background(),
		interactiveStates: make(map[string]*interactiveState),
		i18n:              NewI18n(LangEnglish),
	}
	engB := &Engine{
		name:              "beta",
		ctx:               context.Background(),
		interactiveStates: make(map[string]*interactiveState),
		i18n:              NewI18n(LangEnglish),
	}
	t.Cleanup(func() {
		stopIdleWatches(engA)
		stopIdleWatches(engB)
	})

	idleKey := "discord:idle-only-chan"
	scheduleIdleWake(engA, 10*time.Second, idleAssignment{
		key: idleKey,
		h:   TeamHandoff{Title: "idle task", Owner: "alpha"},
	})

	// Project-wide stop across both engines (no session/channel filter):
	// must cancel idle-only timer on alpha, pause its key, and NOT blame beta.
	res := AtomicStopSession([]*Engine{engA, engB}, AtomicStopRequest{Reason: "project_stop"})
	if res.CancelledIdleWakes != 1 {
		t.Fatalf("CancelledIdleWakes = %d, want 1", res.CancelledIdleWakes)
	}
	if !IsWatchdogPaused(idleKey) {
		t.Fatalf("expected idle-only key %q to be paused after project-wide stop", idleKey)
	}
	if len(res.ProjectsAffected) != 1 || res.ProjectsAffected[0] != "alpha" {
		t.Fatalf("ProjectsAffected = %v, want [alpha] only", res.ProjectsAffected)
	}

	// Channel-targeted stop must accurately report CancelledRetries for capacity-pending entries.
	chanKey := "discord:retry-chan"
	engB.capMu.Lock()
	engB.capPending = append(engB.capPending, capPendingEntry{
		key:       chanKey,
		platform:  "discord",
		userID:    "u1",
		redeliver: func() {},
	})
	engB.capMu.Unlock()
	resChan := AtomicStopSession([]*Engine{engB}, AtomicStopRequest{Channel: chanKey})
	if resChan.CancelledRetries != 1 {
		t.Fatalf("channel stop CancelledRetries = %d, want 1", resChan.CancelledRetries)
	}
}

// A project-wide atomic stop must also cancel native compactions, which can run
// on a key that has no live interactive state.
func TestAtomicStop_ProjectWideCancelsNativeCompaction(t *testing.T) {
	e := NewEngine("demo", &stubAgent{}, nil, "", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })

	compactKey := "discord:compact-only"
	cancelled := false
	_, cancel := context.WithCancel(context.Background())
	op := &nativeCompaction{cancel: func() {
		cancelled = true
		cancel()
	}}
	e.interactiveMu.Lock()
	e.nativeCompactions = map[string]*nativeCompaction{compactKey: op}
	e.interactiveMu.Unlock()

	res := AtomicStopSession([]*Engine{e}, AtomicStopRequest{Project: "demo", Reason: "user_stop"})
	if !cancelled {
		t.Fatal("project-wide atomic stop did not cancel the native compaction")
	}
	found := false
	for _, s := range res.StoppedSessions {
		if s == compactKey {
			found = true
		}
	}
	if !found {
		t.Fatalf("compaction key %q missing from stopped_sessions: %v", compactKey, res.StoppedSessions)
	}
}
