package core

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type swapVerifyRig struct {
	dataDir  string
	boardDir string
	platform *reportTestPlatform
	relay    *RelayManager
	engines  map[string]*Engine
	stores   map[string]*TimerStore
	boardLog string
}

func newSwapVerifyRig(t *testing.T, roles ...struct {
	name      string
	display   string
	lead      bool
	defModel  string
	models    []ModelOption
	workModel string
	hardModel string
}) *swapVerifyRig {
	t.Helper()
	rig := &swapVerifyRig{
		dataDir:  t.TempDir(),
		boardDir: t.TempDir(),
		platform: &reportTestPlatform{exitTestPlatform: exitTestPlatform{
			inputTestPlatform: inputTestPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}},
		}},
		relay:    NewRelayManager(t.TempDir()),
		engines:  map[string]*Engine{},
		stores:   map[string]*TimerStore{},
		boardLog: filepath.Join(t.TempDir(), "board-calls.log"),
	}
	bin := filepath.Join(rig.dataDir, "collaboration", "runtime", "lead", "board")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho \"$CC_PROJECT|$*\" >> " + rig.boardLog + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, r := range roles {
		agent := &acceptRestoreAgent{defaultModel: r.defModel, models: r.models}
		e := NewEngine(r.name, agent, []Platform{rig.platform}, "", LangChinese)
		t.Cleanup(e.cancel)
		e.platformReady = map[Platform]bool{rig.platform: true}
		e.SetDataDir(rig.dataDir)
		e.SetTeam(rig.boardDir, r.display, r.lead)
		if r.workModel != "" || r.hardModel != "" {
			SetDispatchTiers(e, r.workModel, r.hardModel, "", r.workModel)
		}
		store, err := NewTimerStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		e.timerScheduler = NewTimerScheduler(store)
		t.Cleanup(e.timerScheduler.Stop)
		e.relayManager = rig.relay
		rig.relay.RegisterEngine(r.name, e)
		rig.engines[r.name] = e
		rig.stores[r.name] = store
	}
	return rig
}

func (r *swapVerifyRig) writeBoard(t *testing.T, items ...teamTaskBoardItem) {
	t.Helper()
	var buf bytes.Buffer
	for _, it := range items {
		raw, err := json.Marshal(it)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(raw)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(r.boardDir, "board.jsonl"), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (r *swapVerifyRig) writeBoardDone(t *testing.T, items ...teamTaskBoardItem) {
	t.Helper()
	var buf bytes.Buffer
	for _, it := range items {
		raw, err := json.Marshal(it)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(raw)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(r.boardDir, "board-done.jsonl"), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (r *swapVerifyRig) postVerdict(t *testing.T, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	srv := &APIServer{engines: r.engines}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	srv.handleTeamReportVerdict(w, httptest.NewRequest(http.MethodPost, "/team/report/verdict", bytes.NewReader(raw)))
	return w
}

func defaultSwapRoles() []struct {
	name      string
	display   string
	lead      bool
	defModel  string
	models    []ModelOption
	workModel string
	hardModel string
} {
	return []struct {
		name      string
		display   string
		lead      bool
		defModel  string
		models    []ModelOption
		workModel string
		hardModel string
	}{
		{
			name: "dispatcherA", display: "DispatcherA", lead: false,
			defModel: "model-alpha", models: []ModelOption{{Name: "model-alpha"}, {Name: "model-beta"}},
			workModel: "model-alpha", hardModel: "model-beta",
		},
		{
			name: "authorB", display: "AuthorB", lead: true,
			defModel: "model-beta", models: []ModelOption{{Name: "model-beta"}, {Name: "model-gamma"}},
			workModel: "model-beta", hardModel: "model-beta",
		},
		{
			name: "peerC", display: "PeerC", lead: false,
			defModel: "model-gamma", models: []ModelOption{{Name: "model-gamma"}},
			workModel: "model-gamma", hardModel: "model-gamma",
		},
	}
}

// Reproduces the awaiting_author_verify deadlock where dispatcher == fix_author and
// original_author == registered reviewer, for both fresh handbacks and previously held reports.
func TestSwapVerifyDispatcherIsFixAuthorRoutesToRegisteredReviewer(t *testing.T) {
	t.Run("fresh handback routes directly to registered reviewer and closes via official flow", func(t *testing.T) {
		rig := newSwapVerifyRig(t, defaultSwapRoles()...)
		dispatcher := rig.engines["dispatcherA"]
		reviewer := rig.engines["authorB"]
		bound := time.Now().Add(-2 * time.Minute).UTC().Format(time.RFC3339Nano)
		item := teamTaskBoardItem{
			ID: 801, What: "verify appended review fix", Short: "verify review fix",
			Status: "待核增量(7ce377f)", Who: "工作区1DispatcherA",
			Chat: "discord:chat1", SK: "discord:chat1", WS: exitWSKey, WSWas: exitWSKey,
			Bound: bound, Dispatcher: "dispatcherA",
			OriginalAuthor: "authorB", FixAuthor: "dispatcherA",
			FixCommit: "7ce377ffa", FixCommits: []string{"7ce377ffa"},
			SwapCount: 1, SwapLimit: 2, SwapState: "awaiting_author_verify",
			Reviewer: "authorB", GoalVersion: 1,
			ClosureOriginal: "## 验收标准\n增量修复已核实并测试通过",
			ReturnedAt:      time.Now().UTC(),
		}
		rig.writeBoard(t, item)

		if !dispatcher.holdReportForLead(dispatcher.ctx, rig.platform, "chat1", "ws1", "DispatcherA", acceptBody, exitWSKey, item.ID, "增量修复完成", "", "", &item) {
			t.Fatal("holdReportForLead did not retain swap report")
		}
		if rec := dispatcher.heldReportFor(item.ID); rec != nil {
			t.Fatalf("fix_author/dispatcher must not hold awaiting_author_verify report: %+v", rec)
		}
		if len(rig.stores["dispatcherA"].List()) != 0 {
			t.Fatalf("fix_author/dispatcher must not be woken for self-review: %+v", rig.stores["dispatcherA"].List())
		}
		rec := reviewer.heldReportFor(item.ID)
		if rec == nil || rec.Closure == nil || rec.JobID == "" {
			t.Fatalf("registered reviewer did not receive held report with closure: %+v", rec)
		}
		jobs := rig.stores["authorB"].List()
		if len(jobs) != 1 || jobs[0].ID != rec.JobID || !jobs[0].OwnerOnly || jobs[0].Model == "model-alpha" {
			t.Fatalf("registered reviewer missing independent acceptance job: %+v", jobs)
		}

		// Simulate registered reviewer executing its genuine OwnerOnly acceptance turn.
		reviewer.noteScheduledTurn(rec.JobID, "discord:chat1")
		reviewer.setTurnModel("discord:chat1", jobs[0].Model)
		decision := map[string]any{
			"result":    "final",
			"required":  []string{"R1"},
			"stages":    map[string]string{"R1": "增量提交 7ce377ffa 已核验通过"},
			"remaining": "",
		}
		w := rig.postVerdict(t, map[string]any{
			"board":      item.ID,
			"action":     "pass",
			"verdict":    "增量提交 7ce377ffa 逐条核实通过",
			"by":         "authorB",
			"session":    "discord:chat1",
			"fix_commit": "7ce377ffa",
			"closure":    decision,
		})
		if w.Code != http.StatusOK {
			t.Fatalf("registered reviewer pass failed: %d %s", w.Code, w.Body.String())
		}
		if got := rig.platform.sentTo("discord:chat1"); len(got) != 1 {
			t.Fatalf("expected 1 delivered post, got %d (%q)", len(got), got)
		}
		calls, err := os.ReadFile(rig.boardLog)
		if err != nil {
			t.Fatalf("board script was not invoked on pass: %v", err)
		}
		if !strings.Contains(string(calls), "authorB|accepted 801") {
			t.Fatalf("board accepted must run as registered reviewer authorB, got: %q", string(calls))
		}
	})

	t.Run("stuck held report on fix_author re-homes to registered reviewer on recovery", func(t *testing.T) {
		rig := newSwapVerifyRig(t, defaultSwapRoles()...)
		dispatcher := rig.engines["dispatcherA"]
		reviewer := rig.engines["authorB"]
		bound := time.Now().Add(-30 * time.Minute).UTC().Format(time.RFC3339Nano)
		// Also include an archived review_target card (same shape as a linked review card whose target already closed).
		rig.writeBoardDone(t, teamTaskBoardItem{
			ID: 800, What: "original implementation", Chat: "discord:chat1", DoneAt: "12-29 10:00",
		})
		item := teamTaskBoardItem{
			ID: 802, What: "review with appended fix", Short: "review fix",
			Status: "待核增量(fbae3d8)", Who: "工作区1DispatcherA",
			Chat: "discord:chat1", SK: "discord:chat1", WSWas: exitWSKey,
			Bound: bound, Dispatcher: "dispatcherA",
			TaskKind: "review", ReviewTarget: 800, SwapTarget: 800,
			OriginalAuthor: "authorB", FixAuthor: "dispatcherA",
			FixCommit: "fbae3d87530b6c214419dde7351eb9e1979a3dcb",
			FixCommits: []string{"fbae3d87530b6c214419dde7351eb9e1979a3dcb"},
			SwapCount: 1, SwapLimit: 2, SwapState: "awaiting_author_verify",
			Reviewer: "authorB", GoalVersion: 1,
			ClosureOriginal: "## 验收标准\n核对复审追加修复提交",
			ReturnedAt:      time.Now().Add(-20 * time.Minute).UTC(),
		}
		rig.writeBoard(t, item)

		// Seed the pre-fix persisted deadlock state: held on dispatcher/fix_author with acceptance_no_verdict and no SwapFixCommit.
		stuck := &pendingReport{
			Key: "stuck-deadlock-key", JobID: "old-stuck-job", Board: item.ID,
			Platform: "discord", Chat: "chat1", Workspace: "ws1", Bot: "DispatcherA",
			Kind: "report", Body: acceptBody, Headline: "修复补丁已交回",
			Session: exitWSKey, Held: true, HeldBound: bound,
			CreatedAt: time.Now().Add(-20 * time.Minute),
			Exception: "acceptance_no_verdict",
			Closure: &goalReceipt{
				Board: item.ID, Bound: bound, Version: 1,
				Original: item.ClosureOriginal, Worker: "model-alpha",
				Report: "stuck-deadlock-key",
			},
		}
		if ok, err := dispatcher.rememberReportErr(stuck); err != nil || !ok {
			t.Fatalf("seed stuck report: ok=%v err=%v", ok, err)
		}

		// Recovery on fix_author must transfer the held report to registered reviewer and schedule reviewer's independent turn.
		dispatcher.recoverPendingReports(true)

		if rec := dispatcher.heldReportFor(item.ID); rec != nil {
			t.Fatalf("old stuck copy on fix_author was not retired after re-home: %+v", rec)
		}
		if len(rig.stores["dispatcherA"].List()) != 0 {
			t.Fatalf("recovery must not re-wake fix_author: %+v", rig.stores["dispatcherA"].List())
		}
		moved := reviewer.heldReportFor(item.ID)
		if moved == nil || moved.Closure == nil || moved.JobID == "" || moved.JobID == "old-stuck-job" {
			t.Fatalf("report was not re-homed with fresh job on registered reviewer: %+v", moved)
		}
		jobs := rig.stores["authorB"].List()
		if len(jobs) != 1 || jobs[0].ID != moved.JobID || !jobs[0].OwnerOnly || jobs[0].Model == "model-alpha" {
			t.Fatalf("re-homed report missing independent acceptance job on reviewer: %+v", jobs)
		}

		reviewer.noteScheduledTurn(moved.JobID, "discord:chat1")
		reviewer.setTurnModel("discord:chat1", jobs[0].Model)
		w := rig.postVerdict(t, map[string]any{
			"board":      item.ID,
			"action":     "pass",
			"verdict":    "增量提交 fbae3d8 已核验通过",
			"by":         "authorB",
			"session":    "discord:chat1",
			"fix_commit": "fbae3d8",
			"closure": map[string]any{
				"result":    "final",
				"required":  []string{"R1"},
				"stages":    map[string]string{"R1": "fbae3d8 已核验"},
				"remaining": "",
			},
		})
		if w.Code != http.StatusOK {
			t.Fatalf("registered reviewer pass after re-home failed: %d %s", w.Code, w.Body.String())
		}
		calls, err := os.ReadFile(rig.boardLog)
		if err != nil || !strings.Contains(string(calls), "authorB|accepted 802") {
			t.Fatalf("board accepted did not close as authorB: err=%v calls=%q", err, string(calls))
		}
	})
}

func TestSwapVerifyRejectsCounterexamples(t *testing.T) {
	setupSwapped := func(t *testing.T, withClosure bool) (*swapVerifyRig, *teamTaskBoardItem, *pendingReport) {
		t.Helper()
		rig := newSwapVerifyRig(t, defaultSwapRoles()...)
		dispatcher := rig.engines["dispatcherA"]
		reviewer := rig.engines["authorB"]
		bound := time.Now().Add(-2 * time.Minute).UTC().Format(time.RFC3339Nano)
		item := teamTaskBoardItem{
			ID: 810, What: "swap guard check", Short: "swap guard",
			Status: "待核增量(abc1234)", Who: "工作区1DispatcherA",
			Chat: "discord:chat1", SK: "discord:chat1", WS: exitWSKey, WSWas: exitWSKey,
			Bound: bound, Dispatcher: "dispatcherA",
			OriginalAuthor: "authorB", FixAuthor: "dispatcherA",
			FixCommit: "abc1234def", FixCommits: []string{"abc1234def"},
			SwapCount: 1, SwapLimit: 2, SwapState: "awaiting_author_verify",
			Reviewer: "authorB", ReturnedAt: time.Now().UTC(),
		}
		if withClosure {
			item.GoalVersion = 1
			item.ClosureOriginal = "## 验收标准\n核对修复增量"
		}
		rig.writeBoard(t, item)
		if !dispatcher.holdReportForLead(dispatcher.ctx, rig.platform, "chat1", "ws1", "DispatcherA", acceptBody, exitWSKey, item.ID, "修复完成", "", "", &item) {
			t.Fatal("holdReportForLead failed")
		}
		rec := reviewer.heldReportFor(item.ID)
		if rec == nil {
			t.Fatal("expected report held on registered reviewer authorB")
		}
		if withClosure {
			reviewer.noteScheduledTurn(rec.JobID, "discord:chat1")
			reviewer.setTurnModel("discord:chat1", "model-beta")
		}
		return rig, &item, rec
	}

	validClosure := map[string]any{
		"result":    "final",
		"required":  []string{"R1"},
		"stages":    map[string]string{"R1": "已核对增量"},
		"remaining": "",
	}

	t.Run("fix_author self-review rejected on closure and non-closure", func(t *testing.T) {
		for _, withClosure := range []bool{true, false} {
			rig, item, _ := setupSwapped(t, withClosure)
			payload := map[string]any{
				"board": item.ID, "action": "pass", "verdict": "自审放行",
				"by": "dispatcherA", "session": "discord:chat1", "fix_commit": "abc1234def",
			}
			if withClosure {
				payload["closure"] = validClosure
			}
			w := rig.postVerdict(t, payload)
			if w.Code != http.StatusConflict {
				t.Fatalf("withClosure=%v: fix_author pass = %d %s, want 409", withClosure, w.Code, w.Body.String())
			}
			if len(rig.platform.sentTo("discord:chat1")) != 0 {
				t.Fatal("rejected self-review posted to chat")
			}
		}
	})

	t.Run("third-party proxy pass rejected on closure and non-closure", func(t *testing.T) {
		for _, withClosure := range []bool{true, false} {
			rig, item, _ := setupSwapped(t, withClosure)
			payload := map[string]any{
				"board": item.ID, "action": "pass", "verdict": "第三人代放",
				"by": "peerC", "session": "discord:chat1", "fix_commit": "abc1234def",
			}
			if withClosure {
				payload["closure"] = validClosure
			}
			w := rig.postVerdict(t, payload)
			if w.Code != http.StatusConflict {
				t.Fatalf("withClosure=%v: third-party pass = %d %s, want 409", withClosure, w.Code, w.Body.String())
			}
			if len(rig.platform.sentTo("discord:chat1")) != 0 {
				t.Fatal("rejected third-party pass posted to chat")
			}
		}
	})

	t.Run("commit mismatch rejected when caller provides wrong sha or board commit drifts", func(t *testing.T) {
		rig, item, _ := setupSwapped(t, true)
		// Wrong caller-supplied fix_commit.
		w := rig.postVerdict(t, map[string]any{
			"board": item.ID, "action": "pass", "verdict": "错提交号",
			"by": "authorB", "session": "discord:chat1", "fix_commit": "deadbeef0",
			"closure": validClosure,
		})
		if w.Code != http.StatusConflict {
			t.Fatalf("wrong caller fix_commit = %d %s, want 409", w.Code, w.Body.String())
		}

		// Board fix_commit drifted after report was held.
		drifted := *item
		drifted.FixCommit = "9999999abc"
		rig.writeBoard(t, drifted)
		w2 := rig.postVerdict(t, map[string]any{
			"board": item.ID, "action": "pass", "verdict": "板已变更提交号",
			"by": "authorB", "session": "discord:chat1", "fix_commit": "9999999abc",
			"closure": validClosure,
		})
		if w2.Code != http.StatusConflict {
			t.Fatalf("drifted board fix_commit = %d %s, want 409", w2.Code, w2.Body.String())
		}
	})

	t.Run("expired, superseded, paused, or escalated handoff rejected", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(it *teamTaskBoardItem)
		}{
			{"superseded_bound", func(it *teamTaskBoardItem) { it.Bound = time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano) }},
			{"goal_version_changed", func(it *teamTaskBoardItem) { it.GoalVersion++ }},
			{"user_paused", func(it *teamTaskBoardItem) { it.UserPaused = true }},
			{"halted", func(it *teamTaskBoardItem) { it.Halted = true }},
			{"paused_reason", func(it *teamTaskBoardItem) { it.Paused = "暂停核查" }},
			{"escalated", func(it *teamTaskBoardItem) { it.SwapState = "escalated" }},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rig, item, _ := setupSwapped(t, true)
				mutated := *item
				tc.mutate(&mutated)
				rig.writeBoard(t, mutated)
				w := rig.postVerdict(t, map[string]any{
					"board": item.ID, "action": "pass", "verdict": "过期或暂停放行",
					"by": "authorB", "session": "discord:chat1", "fix_commit": "abc1234def",
					"closure": validClosure,
				})
				if w.Code != http.StatusConflict {
					t.Fatalf("%s: pass = %d %s, want 409", tc.name, w.Code, w.Body.String())
				}
			})
		}
	})

	t.Run("offline or conflicting reviewer never falls back to fix_author or third party", func(t *testing.T) {
		rig := newSwapVerifyRig(t, defaultSwapRoles()...)
		dispatcher := rig.engines["dispatcherA"]
		// Take registered reviewer offline by removing platform readiness.
		rig.engines["authorB"].platformReady = map[Platform]bool{}
		bound := time.Now().Add(-2 * time.Minute).UTC().Format(time.RFC3339Nano)
		item := teamTaskBoardItem{
			ID: 811, What: "offline reviewer check", Short: "offline reviewer",
			Chat: "discord:chat1", SK: "discord:chat1", WS: exitWSKey, Bound: bound,
			Dispatcher: "dispatcherA", OriginalAuthor: "authorB",
			FixAuthor: "dispatcherA", FixCommit: "abc1234",
			SwapCount: 1, SwapLimit: 2, SwapState: "awaiting_author_verify",
			Reviewer: "authorB", GoalVersion: 1, ClosureOriginal: "核对增量",
			ReturnedAt: time.Now().UTC(),
		}
		rig.writeBoard(t, item)
		dispatcher.holdReportForLead(dispatcher.ctx, rig.platform, "chat1", "ws1", "DispatcherA", acceptBody, exitWSKey, item.ID, "修复完成", "", "", &item)
		if len(rig.stores["dispatcherA"].List()) != 0 || len(rig.stores["peerC"].List()) != 0 {
			t.Fatalf("offline reviewer fell back to dispatcher or third party: disp=%v peer=%v", rig.stores["dispatcherA"].List(), rig.stores["peerC"].List())
		}
		assertHeldReportException(t, dispatcher, item.ID, "acceptance_unavailable")
	})
}

func TestNonSwapGoalIndependentAcceptanceUnchanged(t *testing.T) {
	rig := newSwapVerifyRig(t, defaultSwapRoles()...)
	dispatcher := rig.engines["dispatcherA"]
	bound := time.Now().Add(-2 * time.Minute).UTC().Format(time.RFC3339Nano)
	item := teamTaskBoardItem{
		ID: 820, What: "ordinary protected goal", Short: "ordinary goal",
		Chat: "discord:chat1", SK: "discord:chat1", WS: exitWSKey, WSWas: exitWSKey,
		Bound: bound, Dispatcher: "dispatcherA",
		GoalVersion: 1, ClosureOriginal: "## 验收标准\n完整验收",
		ReturnedAt: time.Now().UTC(),
	}
	rig.writeBoard(t, item)

	if !dispatcher.holdReportForLead(dispatcher.ctx, rig.platform, "chat1", "ws1", "AuthorB", acceptBody, exitWSKey, item.ID, "已完成", "", "", &item) {
		t.Fatal("holdReportForLead failed")
	}
	rec := dispatcher.heldReportFor(item.ID)
	if rec == nil || rec.Closure == nil || rec.JobID == "" {
		t.Fatalf("ordinary task must still route to dispatcher: %+v", rec)
	}
	jobs := rig.stores["dispatcherA"].List()
	if len(jobs) != 1 || !jobs[0].OwnerOnly || jobs[0].Model != "model-beta" {
		t.Fatalf("ordinary task must keep OwnerOnly different-model job: %+v", jobs)
	}

	decision := map[string]any{
		"result": "final", "required": []string{"R1"},
		"stages": map[string]string{"R1": "已验证"}, "remaining": "",
	}
	// Non-owner cannot pass.
	wOther := rig.postVerdict(t, map[string]any{
		"board": item.ID, "action": "pass", "verdict": "代放",
		"by": "authorB", "session": "discord:chat1", "closure": decision,
	})
	if wOther.Code != http.StatusConflict {
		t.Fatalf("non-owner pass = %d, want 409", wOther.Code)
	}
	// Same model as worker cannot pass even in owner's scheduled turn.
	dispatcher.noteScheduledTurn(rec.JobID, "discord:chat1")
	dispatcher.setTurnModel("discord:chat1", "model-alpha")
	wSame := rig.postVerdict(t, map[string]any{
		"board": item.ID, "action": "pass", "verdict": "同模型",
		"by": "dispatcherA", "session": "discord:chat1", "closure": decision,
	})
	if wSame.Code != http.StatusConflict {
		t.Fatalf("same-model pass = %d, want 409", wSame.Code)
	}
	// Different model in owner's scheduled turn passes cleanly.
	dispatcher.setTurnModel("discord:chat1", "model-beta")
	wOK := rig.postVerdict(t, map[string]any{
		"board": item.ID, "action": "pass", "verdict": "异模型独立验收通过",
		"by": "dispatcherA", "session": "discord:chat1", "closure": decision,
	})
	if wOK.Code != http.StatusOK {
		t.Fatalf("valid independent pass = %d %s", wOK.Code, wOK.Body.String())
	}
}
