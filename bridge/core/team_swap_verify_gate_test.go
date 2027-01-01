package core

import (
	"bytes"
	"context"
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

	t.Run("offline reviewer never falls back to fix_author or third party", func(t *testing.T) {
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

	t.Run("conflicting reviewer matching fix_author fails closed while all engines online", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			boardID  int
			reviewer string
		}{
			{name: "exact_project_name", boardID: 812, reviewer: "dispatcherA"},
			{name: "display_name_alias", boardID: 813, reviewer: "DispatcherA"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rig := newSwapVerifyRig(t, defaultSwapRoles()...)
				dispatcher := rig.engines["dispatcherA"]
				bound := time.Now().Add(-2 * time.Minute).UTC().Format(time.RFC3339Nano)
				item := teamTaskBoardItem{
					ID: tc.boardID, What: "conflicting reviewer check", Short: "conflicting reviewer",
					Chat: "discord:chat1", SK: "discord:chat1", WS: exitWSKey, Bound: bound,
					Dispatcher: "dispatcherA", OriginalAuthor: "authorB",
					FixAuthor: "dispatcherA", FixCommit: "abc1234def",
					SwapCount: 1, SwapLimit: 2, SwapState: "awaiting_author_verify",
					Reviewer: tc.reviewer, GoalVersion: 1, ClosureOriginal: "核对增量",
					ReturnedAt: time.Now().UTC(),
				}
				rig.writeBoard(t, item)
				dispatcher.holdReportForLead(dispatcher.ctx, rig.platform, "chat1", "ws1", "DispatcherA", acceptBody, exitWSKey, item.ID, "修复完成", "", "", &item)
				if len(rig.stores["dispatcherA"].List()) != 0 || len(rig.stores["authorB"].List()) != 0 || len(rig.stores["peerC"].List()) != 0 {
					t.Fatalf("conflicting reviewer scheduled a review job: disp=%v auth=%v peer=%v",
						rig.stores["dispatcherA"].List(), rig.stores["authorB"].List(), rig.stores["peerC"].List())
				}
				assertHeldReportException(t, dispatcher, item.ID, "acceptance_unavailable")
				for _, actor := range []string{"dispatcherA", "authorB", "peerC"} {
					w := rig.postVerdict(t, map[string]any{
						"board": item.ID, "action": "pass", "verdict": "冲突核验人放行",
						"by": actor, "session": "discord:chat1", "fix_commit": item.FixCommit,
						"closure": validClosure,
					})
					if w.Code != http.StatusConflict {
						t.Fatalf("actor=%s pass with conflicting reviewer = %d %s, want 409", actor, w.Code, w.Body.String())
					}
				}
			})
		}
	})
}

func (r *swapVerifyRig) installRealBoardScript(t *testing.T) {
	t.Helper()
	boardPy, err := filepath.Abs(filepath.Join("..", "contrib", "gate", "board.py"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(boardPy); err != nil {
		t.Fatalf("board.py not found at %s: %v", boardPy, err)
	}
	gateDir := filepath.Dir(boardPy)
	isoHome := t.TempDir()
	fakeCC := filepath.Join(isoHome, "fake-cc")
	if err := os.WriteFile(fakeCC, []byte("#!/bin/sh\necho '{\"ok\":true,\"known\":false}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(r.dataDir, "collaboration", "runtime", "lead", "board")
	script := "#!/bin/sh\n" +
		"echo \"$CC_PROJECT|$*\" >> \"" + r.boardLog + "\"\n" +
		"exec env -u GATE_DIR -u GATE_SETUP_DIR -u TEAM_DIR -u BOTHOUSE_DATA_DIR -u CC_API_URL -u CC_BRIDGE_URL -u CC_HANDOFF -u CC_CONFIG_PATH -u CC_TEAM_RUNTIME -u LEAD_GATE_URL -u GATE_RERANK " +
		"HOME=\"" + isoHome + "\" " +
		"CC_BIN=\"" + fakeCC + "\" " +
		"BOARD_DIR=\"" + r.boardDir + "\" " +
		"CC_DATA_DIR=\"" + r.dataDir + "\" " +
		"PYTHONPATH=\"" + gateDir + "\" " +
		"python3 \"" + boardPy + "\" \"$@\"\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (r *swapVerifyRig) assertBoardClosed(t *testing.T, id int) {
	t.Helper()
	openSnap, err := loadTeamTaskBoardSnapshot(r.boardDir, "board.jsonl")
	if err != nil {
		t.Fatalf("read board.jsonl: %v", err)
	}
	if openSnap != nil && openSnap.itemByID(id) != nil {
		t.Fatalf("item #%d still open in board.jsonl after real board.py close", id)
	}
	doneSnap, err := loadTeamTaskBoardSnapshot(r.boardDir, "board-done.jsonl")
	if err != nil {
		t.Fatalf("read board-done.jsonl: %v", err)
	}
	doneItem := doneSnap.itemByID(id)
	if doneItem == nil || doneItem.DoneAt == "" {
		t.Fatalf("item #%d not archived with done_at in board-done.jsonl: %+v", id, doneItem)
	}
}

func TestSwapVerifyReceiptAndAuthorityBinding(t *testing.T) {
	newSwappedCard := func(id int, commit string, swapCount int) teamTaskBoardItem {
		return teamTaskBoardItem{
			ID: id, What: "verify appended fix", Short: "verify fix",
			Chat: "discord:chat1", SK: "discord:chat1", WSWas: exitWSKey,
			Who: "工作区1DispatcherA", Dispatcher: "dispatcherA",
			OriginalAuthor: "authorB", FixAuthor: "dispatcherA", Reviewer: "authorB",
			FixCommit: commit, FixCommits: []string{commit},
			SwapCount: swapCount, SwapLimit: 2, SwapState: "awaiting_author_verify",
			Bound:      time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano),
			ReturnedAt: time.Now().Add(-time.Minute).UTC(),
		}
	}

	t.Run("swapped step under ordinary parent goal", func(t *testing.T) {
		rig := newSwapVerifyRig(t, defaultSwapRoles()...)
		rig.installRealBoardScript(t)
		dispatcher := rig.engines["dispatcherA"]
		reviewer := rig.engines["authorB"]
		step := newSwappedCard(930, "bbbbbbb123", 2)
		goal := teamTaskBoardItem{
			ID: 931, Goal: true, What: "finish parent goal", Short: "parent goal",
			Chat: step.Chat, SK: step.Chat,
			GoalSteps: []int{step.ID}, DependsOn: []int{step.ID},
			ClosureOriginal: "## 验收标准\n核验子步骤增量修复", GoalVersion: 1,
		}
		rig.writeBoard(t, goal, step)

		if !dispatcher.holdReportForLead(dispatcher.ctx, rig.platform, "chat1", "ws1", "DispatcherA", acceptBody, exitWSKey, step.ID, "子步骤增量完成", "", "", &step) {
			t.Fatal("holdReportForLead did not retain swapped step report")
		}
		rec := reviewer.heldReportFor(step.ID)
		if rec == nil || rec.Closure == nil {
			t.Fatalf("registered reviewer missing held report with parent closure: %+v", rec)
		}
		if rec.Closure.Board != goal.ID {
			t.Fatalf("receipt board = %d, want parent goal %d", rec.Closure.Board, goal.ID)
		}
		if !rec.Closure.current(reviewer) {
			t.Fatalf("swapped step receipt rejected against ordinary parent goal (commit=%q)", rec.Closure.SwapFixCommit)
		}

		// Commit drift on the swapped child step must invalidate receipt and reject pass.
		drifted := step
		drifted.FixCommit = "ccccccc123"
		drifted.FixCommits = []string{"bbbbbbb123", "ccccccc123"}
		rig.writeBoard(t, goal, drifted)
		if rec.Closure.current(reviewer) {
			t.Fatal("receipt remained current after swapped child step commit drifted")
		}
		reviewer.noteScheduledTurn(rec.JobID, "discord:chat1")
		reviewer.setTurnModel("discord:chat1", "model-beta")
		decision := map[string]any{
			"result":    "final",
			"required":  []string{"R1"},
			"stages":    map[string]string{"R1": "子步骤增量已核验"},
			"remaining": "",
		}
		wDrift := rig.postVerdict(t, map[string]any{
			"board": step.ID, "action": "pass", "verdict": "漂移提交放行",
			"by": "authorB", "session": "discord:chat1", "fix_commit": "bbbbbbb123",
			"closure": decision,
		})
		if wDrift.Code != http.StatusConflict {
			t.Fatalf("drifted child step pass = %d %s, want 409", wDrift.Code, wDrift.Body.String())
		}

		// Restore matching child step and verify official pass closes step and parent goal via real board.py.
		rig.writeBoard(t, goal, step)
		if !rec.Closure.current(reviewer) {
			t.Fatal("receipt should be current again once child step matches")
		}
		wOK := rig.postVerdict(t, map[string]any{
			"board": step.ID, "action": "pass", "verdict": "子步骤增量 bbbbbbb123 逐条核验通过",
			"by": "authorB", "session": "discord:chat1", "fix_commit": "bbbbbbb123",
			"closure": decision,
		})
		if wOK.Code != http.StatusOK {
			t.Fatalf("swapped step pass failed: %d %s", wOK.Code, wOK.Body.String())
		}
		calls, err := os.ReadFile(rig.boardLog)
		if err != nil {
			t.Fatalf("board script log missing: %v", err)
		}
		if !strings.Contains(string(calls), "authorB|accepted 930 --fix-commit bbbbbbb123") {
			t.Fatalf("expected board accepted for step 930 as authorB, got: %s", calls)
		}
		rig.assertBoardClosed(t, step.ID)
		rig.assertBoardClosed(t, goal.ID)
	})

	t.Run("stale mirror and multihop linked authority", func(t *testing.T) {
		for _, multihop := range []bool{false, true} {
			name := "single_hop_stale_mirror"
			if multihop {
				name = "multihop_stale_leaf"
			}
			t.Run(name, func(t *testing.T) {
				rig := newSwapVerifyRig(t, defaultSwapRoles()...)
				rig.installRealBoardScript(t)
				dispatcher := rig.engines["dispatcherA"]
				reviewer := rig.engines["authorB"]

				target := newSwappedCard(900, "bbbbbbb123", 2)
				mirror := newSwappedCard(901, "aaaaaaa123", 1)
				mirror.SwapTarget, mirror.ReviewTarget, mirror.TaskKind = target.ID, target.ID, "review"
				mirror.GoalVersion, mirror.ClosureOriginal = 1, "## 验收标准\n核验权威提交增量"

				items := []teamTaskBoardItem{target, mirror}
				reported := &mirror
				if multihop {
					leaf := newSwappedCard(902, "1111111aaa", 1)
					leaf.ReviewTarget, leaf.TaskKind = mirror.ID, "review"
					leaf.GoalVersion, leaf.ClosureOriginal = 1, "## 验收标准\n核验多跳权威提交增量"
					items = append(items, leaf)
					reported = &leaf
				}
				rig.writeBoard(t, items...)

				if auth := swapVerifyAuthority(reviewer, reported); auth == nil || auth.ID != target.ID {
					t.Fatalf("authority = %+v, want #%d", auth, target.ID)
				}
				if !dispatcher.holdReportForLead(dispatcher.ctx, rig.platform, "chat1", "ws1", "DispatcherA", acceptBody, exitWSKey, reported.ID, "权威增量完成", "", "", reported) {
					t.Fatal("holdReportForLead failed")
				}
				rec := reviewer.heldReportFor(reported.ID)
				if rec == nil || rec.Closure == nil {
					t.Fatalf("registered reviewer missing held report: %+v", rec)
				}
				if rec.Closure.SwapFixCommit != target.FixCommit || rec.Closure.SwapCount != target.SwapCount {
					t.Fatalf("receipt bound (%s, %d), want (%s, %d)", rec.Closure.SwapFixCommit, rec.Closure.SwapCount, target.FixCommit, target.SwapCount)
				}
				if !rec.Closure.current(reviewer) {
					t.Fatalf("receipt for authoritative commit %s rejected against stale mirror %s", rec.Closure.SwapFixCommit, reported.FixCommit)
				}

				// Drift on authoritative target must invalidate receipt and reject pass.
				driftedTarget := target
				driftedTarget.FixCommit = "ddddddd456"
				driftedTarget.FixCommits = []string{"bbbbbbb123", "ddddddd456"}
				driftedItems := append([]teamTaskBoardItem{driftedTarget}, items[1:]...)
				rig.writeBoard(t, driftedItems...)
				if rec.Closure.current(reviewer) {
					t.Fatal("receipt remained current after linked authoritative commit drifted")
				}
				reviewer.noteScheduledTurn(rec.JobID, "discord:chat1")
				reviewer.setTurnModel("discord:chat1", "model-beta")
				decision := map[string]any{
					"result":    "final",
					"required":  []string{"R1"},
					"stages":    map[string]string{"R1": "权威增量已核验"},
					"remaining": "",
				}
				wDrift := rig.postVerdict(t, map[string]any{
					"board": reported.ID, "action": "pass", "verdict": "漂移后放行",
					"by": "authorB", "session": "discord:chat1", "fix_commit": target.FixCommit,
					"closure": decision,
				})
				if wDrift.Code != http.StatusConflict {
					t.Fatalf("drifted authority pass = %d %s, want 409", wDrift.Code, wDrift.Body.String())
				}

				// Restore matching authority and verify official pass succeeds and closes board via real board.py.
				rig.writeBoard(t, items...)
				wOK := rig.postVerdict(t, map[string]any{
					"board": reported.ID, "action": "pass", "verdict": "权威增量 bbbbbbb123 核验通过",
					"by": "authorB", "session": "discord:chat1", "fix_commit": target.FixCommit,
					"closure": decision,
				})
				if wOK.Code != http.StatusOK {
					t.Fatalf("authoritative mirror pass failed: %d %s", wOK.Code, wOK.Body.String())
				}
				rig.assertBoardClosed(t, reported.ID)
			})
		}
	})
}

func TestSwapVerifyUnrehomedNonClosurePassAndRecoveryRealBoard(t *testing.T) {
	newItem := func(id int) teamTaskBoardItem {
		return teamTaskBoardItem{
			ID: id, What: "verify appended fix", Short: "verify fix",
			Chat: "discord:chat1", SK: "discord:chat1", WSWas: exitWSKey,
			Who: "工作区1DispatcherA", Dispatcher: "dispatcherA",
			OriginalAuthor: "authorB", FixAuthor: "dispatcherA", Reviewer: "authorB",
			FixCommit: "bbbbbbb123", FixCommits: []string{"bbbbbbb123"},
			SwapCount: 1, SwapLimit: 2, SwapState: "awaiting_author_verify",
			Bound:      time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano),
			ReturnedAt: time.Now().Add(-time.Minute).UTC(),
		}
	}

	t.Run("unrehomed non-closure pass rehomes to registered reviewer and closes real board", func(t *testing.T) {
		rig := newSwapVerifyRig(t, defaultSwapRoles()...)
		rig.installRealBoardScript(t)
		from := rig.engines["dispatcherA"]
		reviewer := rig.engines["authorB"]
		item := newItem(910)
		rig.writeBoard(t, item)
		rec := &pendingReport{
			Key: "legacy-nonclosure-pass", Board: item.ID, Held: true, HeldBound: item.Bound,
			Platform: "discord", Chat: "chat1", Workspace: "ws1", Session: exitWSKey,
			Bot: "DispatcherA", Kind: "report", Body: acceptBody, Headline: "verified fix",
			CreatedAt: time.Now().Add(-time.Minute),
		}
		if ok, err := from.rememberReportErr(rec); !ok || err != nil {
			t.Fatalf("seed legacy report: ok=%v err=%v", ok, err)
		}

		w := rig.postVerdict(t, map[string]any{
			"board": item.ID, "action": "pass", "verdict": "已核实增量",
			"by": "authorB", "session": "discord:chat1", "fix_commit": item.FixCommit,
			"scope_checked": true, "no_video": true,
		})
		if w.Code != http.StatusOK {
			t.Fatalf("registered reviewer pass failed: %d %s", w.Code, w.Body.String())
		}
		calls, err := os.ReadFile(rig.boardLog)
		if err != nil {
			t.Fatalf("board log missing: %v", err)
		}
		if strings.Contains(string(calls), "dispatcherA|accepted") {
			t.Fatalf("board accepted ran as fix_author dispatcherA: %s", calls)
		}
		if !strings.Contains(string(calls), "authorB|accepted 910 --fix-commit bbbbbbb123") {
			t.Fatalf("board accepted did not run as registered reviewer authorB: %s", calls)
		}
		if from.heldReportFor(item.ID) != nil || reviewer.heldReportFor(item.ID) != nil {
			t.Fatalf("held report remained pending after pass: from=%+v reviewer=%+v", from.heldReportFor(item.ID), reviewer.heldReportFor(item.ID))
		}
		rig.assertBoardClosed(t, item.ID)
	})

	t.Run("unrehomed non-closure pass fails closed and keeps pending report when reviewer offline", func(t *testing.T) {
		rig := newSwapVerifyRig(t, defaultSwapRoles()...)
		rig.installRealBoardScript(t)
		from := rig.engines["dispatcherA"]
		rig.engines["authorB"].platformReady = map[Platform]bool{}
		item := newItem(911)
		rig.writeBoard(t, item)
		rec := &pendingReport{
			Key: "legacy-nonclosure-offline", Board: item.ID, Held: true, HeldBound: item.Bound,
			Platform: "discord", Chat: "chat1", Workspace: "ws1", Session: exitWSKey,
			Bot: "DispatcherA", Kind: "report", Body: acceptBody, Headline: "verified fix",
			CreatedAt: time.Now().Add(-time.Minute),
		}
		if ok, err := from.rememberReportErr(rec); !ok || err != nil {
			t.Fatalf("seed legacy report: ok=%v err=%v", ok, err)
		}

		w := rig.postVerdict(t, map[string]any{
			"board": item.ID, "action": "pass", "verdict": "离线核验人放行",
			"by": "authorB", "session": "discord:chat1", "fix_commit": item.FixCommit,
			"scope_checked": true, "no_video": true,
		})
		if w.Code != http.StatusConflict {
			t.Fatalf("pass with offline reviewer = %d %s, want 409", w.Code, w.Body.String())
		}
		if from.heldReportFor(item.ID) == nil {
			t.Fatal("pending report was lost after rejected pass with offline reviewer")
		}
		if _, err := os.Stat(rig.boardLog); !os.IsNotExist(err) {
			calls, _ := os.ReadFile(rig.boardLog)
			t.Fatalf("rejected pass must not invoke board script, got: %s", calls)
		}
		if _, recorded := taskVerdictSince(rig.dataDir, item.ID, rec.CreatedAt); recorded {
			t.Fatal("rejected pass must not record task verdict")
		}
	})

	t.Run("recovery rehomes before task verdict settlement on fix_author", func(t *testing.T) {
		rig := newSwapVerifyRig(t, defaultSwapRoles()...)
		rig.installRealBoardScript(t)
		from := rig.engines["dispatcherA"]
		reviewer := rig.engines["authorB"]
		item := newItem(912)
		rig.writeBoard(t, item)
		created := time.Now().Add(-2 * time.Minute)
		rec := &pendingReport{
			Key: "legacy-verdict-race", Board: item.ID, Held: true, HeldBound: item.Bound,
			Platform: "discord", Chat: "chat1", Workspace: "ws1", Session: exitWSKey,
			Bot: "DispatcherA", Kind: "report", Body: acceptBody, Headline: "verified fix",
			PassedBy: "authorB", CreatedAt: created,
		}
		if ok, err := from.rememberReportErr(rec); !ok || err != nil {
			t.Fatalf("seed legacy report: ok=%v err=%v", ok, err)
		}
		recordTaskVerdict(rig.dataDir, item.ID, "pass", "已核实增量", created.Add(30*time.Second))

		from.recoverPendingReports(false)

		if calls, err := os.ReadFile(rig.boardLog); err == nil && strings.Contains(string(calls), "dispatcherA|accepted") {
			t.Fatalf("recovery settled task verdict as fix_author dispatcherA: %s", calls)
		}
		if reviewer.heldReportFor(item.ID) == nil {
			t.Fatal("recovery did not rehome pending report to registered reviewer authorB")
		}
		// Now reviewer recovery settles the verdict and closes real board.py as authorB.
		reviewer.recoverPendingReports(false)
		calls, err := os.ReadFile(rig.boardLog)
		if err != nil || !strings.Contains(string(calls), "authorB|accepted 912 --fix-commit bbbbbbb123") {
			t.Fatalf("reviewer recovery did not close board as authorB: err=%v calls=%s", err, calls)
		}
		rig.assertBoardClosed(t, item.ID)
	})
}

func TestSwapVerifyRehomeDoesNotPolluteInboxOrShadowException(t *testing.T) {
	rig := newSwapVerifyRig(t, defaultSwapRoles()...)
	from := rig.engines["dispatcherA"]
	target := rig.engines["authorB"]
	item := teamTaskBoardItem{
		ID: 920, What: "verify inbox isolation", Short: "inbox isolation",
		Chat: "discord:chat1", SK: "discord:chat1", WS: exitWSKey, WSWas: exitWSKey,
		Who: "工作区1DispatcherA", Dispatcher: "dispatcherA",
		OriginalAuthor: "authorB", FixAuthor: "dispatcherA", Reviewer: "authorB",
		FixCommit: "bbbbbbb123", FixCommits: []string{"bbbbbbb123"},
		SwapCount: 1, SwapLimit: 2, SwapState: "awaiting_author_verify",
		Bound:      time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano),
		ReturnedAt: time.Now().Add(-time.Minute).UTC(),
	}
	rig.writeBoard(t, item)
	rec := &pendingReport{
		Key: "retire-inbox-key", Board: item.ID, Held: true, HeldBound: item.Bound,
		Platform: "discord", Chat: "chat1", Workspace: "ws1", Session: exitWSKey,
		Bot: "DispatcherA", Kind: "report", Body: acceptBody, Headline: "fix waiting",
		CreatedAt: time.Now().Add(-time.Minute),
	}
	if ok, err := from.rememberReportErr(rec); !ok || err != nil {
		t.Fatalf("seed report: ok=%v err=%v", ok, err)
	}
	if !rehomeSwapHeldReport(from, *rec, false) {
		t.Fatal("rehomeSwapHeldReport returned false")
	}
	if target.heldReportFor(item.ID) == nil {
		t.Fatal("target missing rehomed report")
	}

	from.teamExit.mu.Lock()
	old := *from.loadReportsLocked()[rec.Key]
	from.teamExit.mu.Unlock()
	if reportInboxResult(&old) {
		t.Fatalf("rehomed copy must not satisfy reportInboxResult: verdict=%q", old.Verdict)
	}
	if items := inboxReports([]*Engine{from, target}); len(items) != 0 {
		t.Fatalf("rehome alone must not emit inbox items, got: %+v", items)
	}

	// Recording an acceptance exception on target must stay visible even when from is scanned first.
	reportAcceptanceException(target, rec.Key, "acceptance_unavailable")
	excItems := inboxReports([]*Engine{from, target})
	if len(excItems) != 1 || excItems[0].Kind != "exception" || excItems[0].Project != "authorB" {
		t.Fatalf("expected 1 target exception item without shadowing, got: %+v", excItems)
	}

	// Genuine acceptance on target must yield exactly one result item.
	w := rig.postVerdict(t, map[string]any{
		"board": item.ID, "action": "pass", "verdict": "核验通过",
		"by": "authorB", "session": "discord:chat1", "fix_commit": item.FixCommit,
		"scope_checked": true, "no_video": true,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("target pass failed: %d %s", w.Code, w.Body.String())
	}
	doneItems := inboxReports([]*Engine{from, target})
	if len(doneItems) != 1 || doneItems[0].Kind != "result" || doneItems[0].Project != "authorB" {
		t.Fatalf("expected exactly 1 result item on target after pass, got: %+v", doneItems)
	}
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

func TestSwapVerifyRehomePreservesIdentityPasserAndTimestamp(t *testing.T) {
	newItem := func(id int) teamTaskBoardItem {
		return teamTaskBoardItem{
			ID: id, What: "verify appended fix", Short: "verify fix",
			Chat: "discord:chat1", SK: "discord:chat1", WSWas: exitWSKey,
			Who: "工作区1DispatcherA", Dispatcher: "dispatcherA",
			OriginalAuthor: "authorB", FixAuthor: "dispatcherA", Reviewer: "authorB",
			FixCommit: "bbbbbbb123", FixCommits: []string{"bbbbbbb123"},
			SwapCount: 2, SwapLimit: 2, SwapState: "awaiting_author_verify",
			Bound:      time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano),
			ReturnedAt: time.Now().Add(-time.Minute).UTC(),
		}
	}
	seed := func(t *testing.T, e *Engine, rec pendingReport) {
		t.Helper()
		if ok, err := e.rememberReportErr(&rec); !ok || err != nil {
			t.Fatalf("seed %s on %s: ok=%v err=%v", rec.Key, e.name, ok, err)
		}
	}

	t.Run("target holding closure rejects non-closure pass without retiring source or recording verdict", func(t *testing.T) {
		rig := newSwapVerifyRig(t, defaultSwapRoles()...)
		rig.installRealBoardScript(t)
		from, target := rig.engines["dispatcherA"], rig.engines["authorB"]
		item := newItem(940)
		rig.writeBoard(t, item)
		cur := pendingReport{
			Key: "current-key", Board: item.ID, Held: true, HeldBound: item.Bound,
			Platform: "discord", Chat: "chat1", Workspace: "ws1", Session: exitWSKey,
			Bot: "DispatcherA", Kind: "report", Body: acceptBody, Headline: "current fix",
			CreatedAt: time.Now().Add(-time.Minute), SwapFixCommit: item.FixCommit,
		}
		prior := cur
		prior.Key = "earlier-closure-key"
		prior.CreatedAt = cur.CreatedAt.Add(-time.Minute)
		prior.Closure = &goalReceipt{Board: item.ID, Report: prior.Key}
		seed(t, from, cur)
		seed(t, target, prior)

		w := rig.postVerdict(t, map[string]any{
			"board": item.ID, "action": "pass", "verdict": "增量核验通过",
			"by": target.name, "session": "discord:chat1", "fix_commit": item.FixCommit,
			"scope_checked": true, "no_video": true,
		})
		if w.Code != http.StatusConflict {
			t.Fatalf("status = %d %s, want 409", w.Code, w.Body.String())
		}
		if src := from.heldReportFor(item.ID); src == nil || src.Key != cur.Key {
			t.Fatalf("refusal retired or lost source report: %+v", src)
		}
		if _, recorded := taskVerdictSince(rig.dataDir, item.ID, cur.CreatedAt); recorded {
			t.Fatal("refusal must not record task verdict")
		}
		target.teamExit.mu.Lock()
		priorDelivered := target.loadReportsLocked()[prior.Key].delivered()
		target.teamExit.mu.Unlock()
		if priorDelivered {
			t.Fatal("refusal must not deliver target's earlier closure report")
		}
	})

	for _, tc := range []struct {
		name      string
		oldCommit string
	}{
		{name: "target holding older non-closure delivers current report", oldCommit: "bbbbbbb123"},
		{name: "target holding older drifted commit delivers current report", oldCommit: "aaaaaaa123"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newSwapVerifyRig(t, defaultSwapRoles()...)
			rig.installRealBoardScript(t)
			from, target := rig.engines["dispatcherA"], rig.engines["authorB"]
			item := newItem(941)
			rig.writeBoard(t, item)
			cur := pendingReport{
				Key: "current-key", Board: item.ID, Held: true, HeldBound: item.Bound,
				Platform: "discord", Chat: "chat1", Workspace: "ws1", Session: exitWSKey,
				Bot: "DispatcherA", Kind: "report", Body: acceptBody + "\ncurrent", Headline: "current fix",
				CreatedAt: time.Now().Add(-time.Minute), SwapFixCommit: item.FixCommit,
			}
			prior := cur
			prior.Key = "earlier-key"
			prior.CreatedAt = cur.CreatedAt.Add(-time.Minute)
			prior.Body = acceptBody + "\nearlier"
			prior.Headline = "earlier fix"
			prior.SwapFixCommit = tc.oldCommit
			seed(t, from, cur)
			seed(t, target, prior)

			w := rig.postVerdict(t, map[string]any{
				"board": item.ID, "action": "pass", "verdict": "增量核验通过",
				"by": target.name, "session": "discord:chat1", "fix_commit": item.FixCommit,
				"scope_checked": true, "no_video": true,
			})
			if w.Code != http.StatusOK {
				t.Fatalf("pass failed: %d %s", w.Code, w.Body.String())
			}
			target.teamExit.mu.Lock()
			priorRec := target.loadReportsLocked()[prior.Key]
			curRec := target.loadReportsLocked()[cur.Key]
			priorVerdict := ""
			if priorRec != nil {
				priorVerdict = priorRec.Verdict
			}
			curDelivered := curRec != nil && curRec.delivered()
			curVerdict := ""
			if curRec != nil {
				curVerdict = curRec.Verdict
			}
			target.teamExit.mu.Unlock()
			if !strings.HasPrefix(priorVerdict, sameTaskVerdict("pass", "")) {
				t.Fatalf("earlier report must be ended as superseded copy without posting, got verdict=%q", priorVerdict)
			}
			if !curDelivered || curVerdict != "增量核验通过" {
				t.Fatalf("current report was not transferred and delivered on target: delivered=%v verdict=%q", curDelivered, curVerdict)
			}
			sent := strings.Join(rig.platform.sentTo("discord:chat1"), "\n")
			if !strings.Contains(sent, "current") || strings.Contains(sent, "earlier") {
				t.Fatalf("posted chat content must be current report only, got: %q", sent)
			}
			rig.assertBoardClosed(t, item.ID)
		})
	}

	t.Run("recovery with older target report transfers newest report instead of dropping it", func(t *testing.T) {
		rig := newSwapVerifyRig(t, defaultSwapRoles()...)
		from, target := rig.engines["dispatcherA"], rig.engines["authorB"]
		item := newItem(942)
		rig.writeBoard(t, item)
		cur := pendingReport{
			Key: "current-key", Board: item.ID, Held: true, HeldBound: item.Bound,
			Platform: "discord", Chat: "chat1", Workspace: "ws1", Session: exitWSKey,
			Bot: "DispatcherA", Kind: "report", Body: acceptBody + "\ncurrent", Headline: "current fix",
			CreatedAt: time.Now().Add(-time.Minute), SwapFixCommit: item.FixCommit,
		}
		prior := cur
		prior.Key = "earlier-key"
		prior.CreatedAt = cur.CreatedAt.Add(-time.Minute)
		seed(t, from, cur)
		seed(t, target, prior)

		from.recoverPendingReports(false)
		got := target.heldReportFor(item.ID)
		if got == nil || got.Key != cur.Key {
			t.Fatalf("target newest report = %+v, want %s", got, cur.Key)
		}
	})

	t.Run("expired verified pass preserves original CreatedAt and settles on real board", func(t *testing.T) {
		rig := newSwapVerifyRig(t, defaultSwapRoles()...)
		rig.installRealBoardScript(t)
		from, target := rig.engines["dispatcherA"], rig.engines["authorB"]
		item := newItem(943)
		rig.writeBoard(t, item)
		origTime := time.Now().Add(-leadAcceptTimeout - time.Minute)
		rec := pendingReport{
			Key: "expired-verified-key", Board: item.ID, Held: true, HeldBound: item.Bound,
			Platform: "discord", Chat: "chat1", Workspace: "ws1", Session: exitWSKey,
			Bot: "DispatcherA", Kind: "report", Body: acceptBody, Headline: "verified fix",
			CreatedAt: origTime, PassedBy: target.name, SwapFixCommit: item.FixCommit,
		}
		seed(t, from, rec)
		recordTaskVerdict(rig.dataDir, item.ID, "pass", "核验通过", time.Now().Add(-time.Second))

		from.recoverPendingReports(false)
		target.recoverPendingReports(false)
		if held := target.heldReportFor(item.ID); held != nil {
			t.Fatalf("verified pass lost after rehome: orig=%v cur=%v", origTime, held.CreatedAt)
		}
		rig.assertBoardClosed(t, item.ID)
	})

	t.Run("unsigned task verdict without passer identity cannot settle or close board", func(t *testing.T) {
		rig := newSwapVerifyRig(t, defaultSwapRoles()...)
		rig.installRealBoardScript(t)
		from, target := rig.engines["dispatcherA"], rig.engines["authorB"]
		item := newItem(944)
		rig.writeBoard(t, item)
		rec := pendingReport{
			Key: "unsigned-pass-key", Board: item.ID, Held: true, HeldBound: item.Bound,
			Platform: "discord", Chat: "chat1", Workspace: "ws1", Session: exitWSKey,
			Bot: "DispatcherA", Kind: "report", Body: acceptBody, Headline: "unsigned fix",
			CreatedAt: time.Now().Add(-time.Minute), SwapFixCommit: item.FixCommit,
		}
		seed(t, from, rec)
		recordTaskVerdict(rig.dataDir, item.ID, "pass", "未签身份放行", time.Now().Add(-time.Second))

		from.recoverPendingReports(false)
		target.recoverPendingReports(false)
		if calls, err := os.ReadFile(rig.boardLog); err == nil && len(calls) > 0 {
			t.Fatalf("unsigned pass must not invoke board close, got: %s", calls)
		}
		if held := target.heldReportFor(item.ID); held == nil {
			t.Fatal("unsigned pass must keep pending report on target")
		}
	})

	t.Run("signed task verdict with verified reviewer settles on real board", func(t *testing.T) {
		rig := newSwapVerifyRig(t, defaultSwapRoles()...)
		rig.installRealBoardScript(t)
		from, target := rig.engines["dispatcherA"], rig.engines["authorB"]
		item := newItem(946)
		rig.writeBoard(t, item)
		rec := pendingReport{
			Key: "signed-verdict-pass-key", Board: item.ID, Held: true, HeldBound: item.Bound,
			Platform: "discord", Chat: "chat1", Workspace: "ws1", Session: exitWSKey,
			Bot: "DispatcherA", Kind: "report", Body: acceptBody, Headline: "signed verdict fix",
			CreatedAt: time.Now().Add(-leadAcceptTimeout - time.Minute), SwapFixCommit: item.FixCommit,
		}
		seed(t, from, rec)
		recordTaskVerdictBy(rig.dataDir, item.ID, "pass", "核验人签名放行", target.name, time.Now().Add(-time.Second))

		from.recoverPendingReports(false)
		target.recoverPendingReports(false)
		if held := target.heldReportFor(item.ID); held != nil {
			t.Fatalf("signed pass did not settle on target: %+v", held)
		}
		rig.assertBoardClosed(t, item.ID)
	})
}

func TestSwapVerifyRecoverySkipsDriftedStageReceipt(t *testing.T) {
	rig := newSwapVerifyRig(t, defaultSwapRoles()...)
	reviewer := rig.engines["authorB"]
	item := teamTaskBoardItem{
		ID: 945, What: "verify stage drift", Short: "stage drift",
		Chat: "discord:chat1", SK: "discord:chat1", WSWas: exitWSKey,
		Who: "工作区1DispatcherA", Dispatcher: "dispatcherA",
		OriginalAuthor: "authorB", FixAuthor: "dispatcherA", Reviewer: "authorB",
		FixCommit: "bbbbbbb123", FixCommits: []string{"bbbbbbb123"},
		SwapCount: 1, SwapLimit: 2, SwapState: "awaiting_author_verify",
		GoalVersion: 1, ClosureOriginal: "## 验收标准\n核验增量",
		Bound:      time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano),
		ReturnedAt: time.Now().UTC(),
	}
	rig.writeBoard(t, item)
	rec := pendingReport{
		Board: item.ID, Key: "prior-stage-key", Held: true, HeldBound: item.Bound,
		Platform: "discord", Chat: "chat1", WorkModel: "model-alpha", Bot: "DispatcherA",
		SwapFixCommit: item.FixCommit, GoalPending: true, DeliveredAt: time.Now(),
		CreatedAt: time.Now().Add(-time.Minute),
	}
	rec.Closure = newGoalReceipt(reviewer, &item, &rec)
	if rec.Closure == nil {
		t.Fatal("newGoalReceipt returned nil")
	}
	rec.Closure.goalDecision = goalDecision{
		Result: "stage", NextAction: "continue",
		Required: []string{"a", "b"}, Stages: map[string]string{"a": "done"}, Remaining: "b",
	}
	rec.Closure.Worker = "model-alpha"
	rec.Closure.Reviewer = "model-beta"
	rec.Closure.Coverage = "round 1 stage"
	if !rec.Closure.current(reviewer) {
		t.Fatal("round-1 stage receipt should be current before drift")
	}
	if ok, err := reviewer.rememberReportErr(&rec); !ok || err != nil {
		t.Fatalf("seed stage report: ok=%v err=%v", ok, err)
	}

	// Advance to round 2 with swapped roles and new commit before restart recovery runs.
	item.FixCommit = "ccccccc123"
	item.FixCommits = append(item.FixCommits, item.FixCommit)
	item.SwapCount++
	item.FixAuthor, item.Reviewer = item.Reviewer, item.FixAuthor
	rig.writeBoard(t, item)
	if rec.Closure.current(reviewer) {
		t.Fatal("receipt should no longer be current after round-2 swap")
	}

	reviewer.recoverPendingReports(false)
	saved, err := readGoalReceipt(rig.boardDir, item.ID)
	if err != nil {
		t.Fatalf("readGoalReceipt: %v", err)
	}
	if saved != nil {
		t.Fatalf("recovery persisted stale round-1 stage receipt after round-2 swap: %+v", saved)
	}
	item.own = item.Chat
	if !keepRunningWorkActive(reviewer, []teamTaskBoardItem{item}, item.Chat, time.Now()) {
		t.Fatal("round-2 swapped card must remain active after stale stage recovery is skipped")
	}
}

func TestSwapVerifyRecoveryBindingClosureAndInbox(t *testing.T) {
	newItem := func(id int) teamTaskBoardItem {
		return teamTaskBoardItem{
			ID: id, What: "verify appended fix", Short: "verify appended fix",
			Chat: "discord:chat1", SK: "discord:chat1", WSWas: exitWSKey,
			Who: "工作区1DispatcherA", Dispatcher: "dispatcherA",
			OriginalAuthor: "authorB", FixAuthor: "dispatcherA", Reviewer: "authorB",
			FixCommit: "bbbbbbb123", FixCommits: []string{"bbbbbbb123"},
			SwapCount: 1, SwapLimit: 2, SwapState: "awaiting_author_verify",
			Bound:      time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano),
			ReturnedAt: time.Now().UTC(),
		}
	}
	seed := func(t *testing.T, e *Engine, item teamTaskBoardItem, body string, age time.Duration, withClosure bool) pendingReport {
		t.Helper()
		rec := pendingReport{
			Board: item.ID, Held: true, HeldBound: item.Bound,
			Platform: "discord", Chat: "chat1", Workspace: "ws1", Session: exitWSKey,
			Bot: "DispatcherA", Kind: "report", Body: acceptBody + "\n" + body, Headline: body,
			CreatedAt: time.Now().Add(-age), SwapFixCommit: item.FixCommit, WorkModel: "model-alpha",
		}
		rec.Key = reportKey(rec.Platform, rec.Chat, rec.Workspace, rec.Kind, rec.Board, rec.Body)
		if withClosure {
			rec.Closure = newGoalReceipt(e, &item, &rec)
			if rec.Closure == nil || !rec.Closure.current(e) {
				t.Fatal("invalid closure fixture")
			}
		}
		if ok, err := e.rememberReportErr(&rec); !ok || err != nil {
			t.Fatalf("seed report %s: ok=%v err=%v", body, ok, err)
		}
		return rec
	}

	t.Run("send failure recovery delivers only verified report and closes board once", func(t *testing.T) {
		rig := newSwapVerifyRig(t, defaultSwapRoles()...)
		rig.installRealBoardScript(t)
		from, target := rig.engines["dispatcherA"], rig.engines["authorB"]
		item := newItem(951)
		rig.writeBoard(t, item)
		seed(t, from, item, "CURRENT_BODY", time.Minute, false)
		seed(t, target, item, "PREVIOUS_BODY", 2*time.Minute, false)

		rig.platform.mu.Lock()
		rig.platform.failSends = 1
		rig.platform.mu.Unlock()

		w := rig.postVerdict(t, map[string]any{
			"board": item.ID, "action": "pass", "verdict": "增量核验通过",
			"by": target.name, "session": item.Chat, "fix_commit": item.FixCommit,
			"scope_checked": true, "no_video": true,
		})
		if w.Code != http.StatusBadGateway {
			t.Fatalf("first send status = %d, want 502: %s", w.Code, w.Body.String())
		}

		target.recoverPendingReports(false)

		sent := strings.Join(rig.platform.sentTo(item.Chat), " | ")
		if strings.Contains(sent, "PREVIOUS_BODY") || !strings.Contains(sent, "CURRENT_BODY") {
			t.Fatalf("recovered channel posts must contain only CURRENT_BODY, got: %q", sent)
		}
		calls, _ := os.ReadFile(rig.boardLog)
		if got := strings.Count(string(calls), "|accepted "); got != 1 {
			t.Fatalf("board accepted invoked %d times, want 1: %q", got, calls)
		}
		rig.assertBoardClosed(t, item.ID)
		for _, entry := range inboxReports([]*Engine{from, target}) {
			if entry.Kind == "result" && strings.Contains(entry.Text, "PREVIOUS_BODY") {
				t.Fatalf("superseded earlier report leaked into inbox after recovery: %+v", entry)
			}
		}
	})

	t.Run("closure conflict guard holds across recovery rehome and retry", func(t *testing.T) {
		rig := newSwapVerifyRig(t, defaultSwapRoles()...)
		rig.installRealBoardScript(t)
		from, target := rig.engines["dispatcherA"], rig.engines["authorB"]
		item := newItem(952)
		item.GoalVersion = 1
		item.ClosureOriginal = "verify increment"
		rig.writeBoard(t, item)
		seed(t, from, item, "CURRENT_BODY", time.Minute, false)
		seed(t, target, item, "PREVIOUS_BODY", 2*time.Minute, true)

		pass := func() *httptest.ResponseRecorder {
			return rig.postVerdict(t, map[string]any{
				"board": item.ID, "action": "pass", "verdict": "增量核验通过",
				"by": target.name, "session": item.Chat, "fix_commit": item.FixCommit,
				"scope_checked": true, "no_video": true,
			})
		}
		if w := pass(); w.Code != http.StatusConflict {
			t.Fatalf("initial non-closure pass status = %d, want 409: %s", w.Code, w.Body.String())
		}
		from.recoverPendingReports(false)
		if w := pass(); w.Code != http.StatusConflict {
			t.Fatalf("post-recovery non-closure pass status = %d, want 409: %s", w.Code, w.Body.String())
		}
		if calls, err := os.ReadFile(rig.boardLog); err == nil && len(calls) > 0 {
			t.Fatalf("closure conflict must not invoke board close: %q", calls)
		}
		if sent := rig.platform.sentTo(item.Chat); len(sent) != 0 {
			t.Fatalf("closure conflict must not post to channel: %q", sent)
		}
		if held := target.heldReportFor(item.ID); held == nil || held.Closure == nil {
			t.Fatalf("target closure report must remain intact, got: %+v", held)
		}
	})

	t.Run("superseded earlier copy excluded from inbox results after normal pass", func(t *testing.T) {
		rig := newSwapVerifyRig(t, defaultSwapRoles()...)
		rig.installRealBoardScript(t)
		from, target := rig.engines["dispatcherA"], rig.engines["authorB"]
		item := newItem(953)
		rig.writeBoard(t, item)
		seed(t, from, item, "CURRENT_BODY", time.Minute, false)
		seed(t, target, item, "PREVIOUS_BODY", 2*time.Minute, false)

		w := rig.postVerdict(t, map[string]any{
			"board": item.ID, "action": "pass", "verdict": "增量核验通过",
			"by": target.name, "session": item.Chat, "fix_commit": item.FixCommit,
			"scope_checked": true, "no_video": true,
		})
		if w.Code != http.StatusOK {
			t.Fatalf("pass status = %d, want 200: %s", w.Code, w.Body.String())
		}
		var results []inboxItem
		for _, entry := range inboxReports([]*Engine{from, target}) {
			if entry.Kind == "result" {
				results = append(results, entry)
			}
			if entry.Kind == "result" && strings.Contains(entry.Text, "PREVIOUS_BODY") {
				t.Fatalf("superseded report must not appear in inbox results: %+v", entry)
			}
		}
		if len(results) != 1 || !strings.Contains(results[0].Text, "CURRENT_BODY") {
			t.Fatalf("inbox results = %+v, want single CURRENT_BODY result", results)
		}
	})

	t.Run("verdict bound to commit does not settle after swap commit drift", func(t *testing.T) {
		rig := newSwapVerifyRig(t, defaultSwapRoles()...)
		rig.installRealBoardScript(t)
		from, target := rig.engines["dispatcherA"], rig.engines["authorB"]
		item := newItem(954)
		rig.writeBoard(t, item)
		seed(t, from, item, "CURRENT_BODY", time.Minute, false)

		rig.platform.mu.Lock()
		rig.platform.failSends = 1
		rig.platform.mu.Unlock()
		if w := rig.postVerdict(t, map[string]any{
			"board": item.ID, "action": "pass", "verdict": "增量核验通过",
			"by": target.name, "session": item.Chat, "fix_commit": item.FixCommit,
			"scope_checked": true, "no_video": true,
		}); w.Code != http.StatusBadGateway {
			t.Fatalf("first send status = %d, want 502", w.Code)
		}

		// Commit drifts before recovery runs.
		item.FixCommit = "ddddddd123"
		item.FixCommits = append(item.FixCommits, item.FixCommit)
		rig.writeBoard(t, item)

		target.recoverPendingReports(false)
		if calls, err := os.ReadFile(rig.boardLog); err == nil && len(calls) > 0 {
			t.Fatalf("drifted commit verdict must not close board: %q", calls)
		}
		if sent := rig.platform.sentTo(item.Chat); len(sent) != 0 {
			t.Fatalf("drifted commit verdict must not post: %q", sent)
		}
	})
}

func TestSwapVerifyBatchRecoveryPreservesLaterFinalReport(t *testing.T) {
	for _, mode := range []string{"before-transfer", "after-transfer"} {
		t.Run(mode, func(t *testing.T) {
			rig := newSwapVerifyRig(t, defaultSwapRoles()...)
			rig.installRealBoardScript(t)
			from, target := rig.engines["dispatcherA"], rig.engines["authorB"]
			item := teamTaskBoardItem{
				ID: 955, What: "verify appended fix", Short: "verify appended fix",
				Chat: "discord:chat1", SK: "discord:chat1", WS: exitWSKey, WSWas: exitWSKey,
				Who: "工作区1DispatcherA", Dispatcher: "dispatcherA",
				OriginalAuthor: "authorB", FixAuthor: "dispatcherA", Reviewer: "authorB",
				FixCommit: "bbbbbbb123", FixCommits: []string{"bbbbbbb123"},
				SwapCount: 1, SwapLimit: 2, SwapState: "awaiting_author_verify",
				Bound: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano),
			}
			rig.writeBoard(t, item)

			hold := func(batch bool, label string) {
				ctx := context.WithValue(from.ctx, exitOutcomeKey{}, &exitOutcome{batch: batch})
				from.holdReportForLead(ctx, rig.platform, "chat1", "ws1", "DispatcherA", acceptBody+"\n"+label, exitWSKey, item.ID, label, "", "", &item)
			}

			hold(true, "EARLIER_BATCH")
			prev := target.heldReportFor(item.ID)
			if prev == nil || !prev.Batch {
				t.Fatalf("expected held batch report on target, got: %+v", prev)
			}

			rig.platform.mu.Lock()
			rig.platform.failSends = 1
			rig.platform.mu.Unlock()
			w := rig.postVerdict(t, map[string]any{
				"board": item.ID, "action": "pass", "verdict": "本批已核实",
				"by": target.name, "session": item.Chat, "fix_commit": item.FixCommit,
				"scope_checked": true, "no_video": true,
			})
			if w.Code != http.StatusBadGateway {
				t.Fatalf("batch pass status = %d, want 502: %s", w.Code, w.Body.String())
			}
			verdict, ok := taskVerdictSince(target.dataDir, item.ID, prev.CreatedAt)
			if !ok || verdict.ReportKey != prev.Key {
				t.Fatalf("expected bound batch verdict, got ok=%v verdict=%+v", ok, verdict)
			}

			// Reviewer temporarily offline while the subsequent final report is handed back.
			target.platformReady = map[Platform]bool{}
			hold(false, "LATER_FINAL")
			fresh := from.heldReportFor(item.ID)
			if fresh == nil || fresh.Batch || fresh.Closure != nil || !fresh.CreatedAt.After(verdict.At) {
				t.Fatalf("expected fresh later final report on source, got: %+v", fresh)
			}

			target.platformReady = map[Platform]bool{rig.platform: true}
			holder := from
			if mode == "after-transfer" {
				from.recoverPendingReports(false)
				holder = target
				if heldReportByKey(target, fresh.Key) == nil {
					t.Fatal("expected later final report transferred to target before batch recovery")
				}
			}

			target.recoverPendingReports(false)

			holder.teamExit.mu.Lock()
			cur := *holder.loadReportsLocked()[fresh.Key]
			holder.teamExit.mu.Unlock()
			sent := strings.Join(rig.platform.sentTo(item.Chat), " | ")
			if !strings.Contains(sent, "EARLIER_BATCH") || strings.Contains(sent, "LATER_FINAL") {
				t.Fatalf("batch recovery channel posts = %q, want only EARLIER_BATCH", sent)
			}
			if calls, err := os.ReadFile(rig.boardLog); err == nil && len(calls) > 0 {
				t.Fatalf("batch recovery must not close board: %q", calls)
			}
			if cur.Superseded || heldReportByKey(holder, fresh.Key) == nil {
				t.Fatalf("prior batch recovery retired later unverified final report: superseded=%v verdict=%q", cur.Superseded, cur.Verdict)
			}

			// Passing the later final report afterward succeeds and closes the board once.
			w2 := rig.postVerdict(t, map[string]any{
				"board": item.ID, "action": "pass", "verdict": "最终增量核验通过",
				"by": target.name, "session": item.Chat, "fix_commit": item.FixCommit,
				"scope_checked": true, "no_video": true,
			})
			if w2.Code != http.StatusOK {
				t.Fatalf("later final pass status = %d, want 200: %s", w2.Code, w2.Body.String())
			}
			sentAfter := strings.Join(rig.platform.sentTo(item.Chat), " | ")
			if !strings.Contains(sentAfter, "LATER_FINAL") {
				t.Fatalf("later final report was not delivered: %q", sentAfter)
			}
			rig.assertBoardClosed(t, item.ID)
		})
	}
}

func TestSwapVerifyRejectRecoveryRespectsVerdictScopeAndReworkCount(t *testing.T) {
	newItem := func(id int) teamTaskBoardItem {
		return teamTaskBoardItem{
			ID: id, What: "verify appended fix", Short: "verify appended fix",
			Chat: "discord:chat1", SK: "discord:chat1", WS: exitWSKey, WSWas: exitWSKey,
			Who: "工作区1DispatcherA", Dispatcher: "dispatcherA",
			OriginalAuthor: "authorB", FixAuthor: "dispatcherA", Reviewer: "authorB",
			FixCommit: "bbbbbbb123", FixCommits: []string{"bbbbbbb123"},
			SwapCount: 1, SwapLimit: 2, SwapState: "awaiting_author_verify",
			Bound: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano),
		}
	}

	t.Run("batch reject recovery preserves independent final report and single rework count", func(t *testing.T) {
		rig := newSwapVerifyRig(t, defaultSwapRoles()...)
		rig.installRealBoardScript(t)
		from, target := rig.engines["dispatcherA"], rig.engines["authorB"]
		item := newItem(956)
		rig.writeBoard(t, item)
		hold := func(batch bool, label string) {
			ctx := context.WithValue(from.ctx, exitOutcomeKey{}, &exitOutcome{batch: batch})
			from.holdReportForLead(ctx, rig.platform, "chat1", "ws1", "DispatcherA", acceptBody+"\n"+label, exitWSKey, item.ID, label, "", "", &item)
		}

		target.platformReady = map[Platform]bool{}
		hold(false, "INDEPENDENT_FINAL")
		final := from.heldReportFor(item.ID)
		if final == nil || final.Batch {
			t.Fatalf("expected offline final report on source, got: %+v", final)
		}
		target.platformReady = map[Platform]bool{rig.platform: true}
		hold(true, "BATCH")
		batch := target.heldReportFor(item.ID)
		if batch == nil || !batch.Batch {
			t.Fatalf("expected batch report on target, got: %+v", batch)
		}

		w := rig.postVerdict(t, map[string]any{
			"board": item.ID, "action": "reject", "verdict": "本批检查不通过",
			"by": target.name, "session": item.Chat, "fix_commit": item.FixCommit,
		})
		if w.Code != http.StatusOK {
			t.Fatalf("batch reject status = %d, want 200: %s", w.Code, w.Body.String())
		}
		reworkCount := func() int {
			return countSwapVerifyReworks(filepath.Join(rig.dataDir, teamTaskMetricsFile), item.ID)
		}
		if got := reworkCount(); got != 1 {
			t.Fatalf("reworks after single batch reject = %d, want 1", got)
		}

		from.recoverPendingReports(false)
		target.recoverPendingReports(false)

		if heldReportByKey(from, final.Key) == nil && heldReportByKey(target, final.Key) == nil {
			t.Fatal("batch reject recovery retired independent final report")
		}
		if got := reworkCount(); got != 1 {
			t.Fatalf("reworks after recovery = %d, want 1", got)
		}
	})

	t.Run("final reject recovery retires covered older duplicate without double rework count", func(t *testing.T) {
		rig := newSwapVerifyRig(t, defaultSwapRoles()...)
		from, target := rig.engines["dispatcherA"], rig.engines["authorB"]
		item := newItem(957)
		rig.writeBoard(t, item)
		current := pendingReport{
			Key: "current-reject-key", Board: item.ID, Held: true, HeldBound: item.Bound,
			Platform: "discord", Chat: "chat1", Workspace: "ws1", Session: exitWSKey,
			Bot: "DispatcherA", Kind: "report", Body: acceptBody + "\nCURRENT", Headline: "current",
			CreatedAt: time.Now().Add(-time.Minute), SwapFixCommit: item.FixCommit,
		}
		if ok, err := target.rememberReportErr(&current); !ok || err != nil {
			t.Fatalf("seed current: ok=%v err=%v", ok, err)
		}
		w := rig.postVerdict(t, map[string]any{
			"board": item.ID, "action": "reject", "verdict": "增量仍有问题",
			"by": target.name, "session": item.Chat, "fix_commit": item.FixCommit,
		})
		if w.Code != http.StatusOK {
			t.Fatalf("final reject status = %d, want 200: %s", w.Code, w.Body.String())
		}
		// Simulate an earlier duplicate copy surfacing after the reject was recorded.
		earlier := pendingReport{
			Key: "earlier-dup-key", Board: item.ID, Held: true, HeldBound: item.Bound,
			Platform: "discord", Chat: "chat1", Workspace: "ws1", Session: exitWSKey,
			Bot: "DispatcherA", Kind: "report", Body: acceptBody + "\nEARLIER", Headline: "earlier",
			CreatedAt: current.CreatedAt.Add(-time.Minute), SwapFixCommit: item.FixCommit,
		}
		if ok, err := from.rememberReportErr(&earlier); !ok || err != nil {
			t.Fatalf("seed earlier dup: ok=%v err=%v", ok, err)
		}

		from.recoverPendingReports(false)
		target.recoverPendingReports(false)

		if heldReportByKey(from, earlier.Key) != nil || heldReportByKey(target, earlier.Key) != nil {
			t.Fatal("covered earlier duplicate should be retired by bound reject verdict")
		}
		if got := countSwapVerifyReworks(filepath.Join(rig.dataDir, teamTaskMetricsFile), item.ID); got != 1 {
			t.Fatalf("reworks after retiring earlier duplicate = %d, want 1", got)
		}
	})

	t.Run("batch reject still rehomes preserved closure final report for independent pass and board close", func(t *testing.T) {
		rig := newSwapVerifyRig(t, defaultSwapRoles()...)
		rig.installRealBoardScript(t)
		from, target := rig.engines["dispatcherA"], rig.engines["authorB"]
		item := newItem(958)
		item.GoalVersion = 1
		item.ClosureOriginal = "## 验收标准\n独立核验修复增量"
		rig.writeBoard(t, item)
		hold := func(batch bool, label string) {
			ctx := context.WithValue(from.ctx, exitOutcomeKey{}, &exitOutcome{batch: batch})
			from.holdReportForLead(ctx, rig.platform, "chat1", "ws1", "DispatcherA", acceptBody+"\n"+label, exitWSKey, item.ID, label, "", "", &item)
		}

		target.platformReady = map[Platform]bool{}
		hold(false, "INDEPENDENT_CLOSURE_FINAL")
		final := from.heldReportFor(item.ID)
		if final == nil || final.Closure == nil || !final.Closure.current(from) || final.Exception != "acceptance_unavailable" {
			t.Fatalf("expected offline closure final report on source, got: %+v", final)
		}
		target.platformReady = map[Platform]bool{rig.platform: true}
		hold(true, "BATCH")
		batch := target.heldReportFor(item.ID)
		if batch == nil || !batch.Batch {
			t.Fatalf("expected batch report on target, got: %+v", batch)
		}

		w := rig.postVerdict(t, map[string]any{
			"board": item.ID, "action": "reject", "verdict": "本批检查不通过",
			"by": target.name, "session": item.Chat, "fix_commit": item.FixCommit,
		})
		if w.Code != http.StatusOK {
			t.Fatalf("batch reject status = %d, want 200: %s", w.Code, w.Body.String())
		}

		for _, periodic := range []bool{false, true} {
			from.recoverPendingReports(periodic)
			target.recoverPendingReports(periodic)
		}

		if heldReportByKey(from, final.Key) != nil {
			t.Fatal("preserved closure final report remained stuck on fix_author engine after batch reject")
		}
		cur := heldReportByKey(target, final.Key)
		if cur == nil {
			t.Fatal("preserved closure final report was not re-homed to registered reviewer")
		}
		assigned := false
		for _, job := range rig.stores[target.name].List() {
			if job.OwnerOnly && job.ReportID == cur.Key && job.ID == cur.JobID {
				assigned = true
				target.noteScheduledTurn(cur.JobID, item.Chat)
				target.setTurnModel(item.Chat, job.Model)
				break
			}
		}
		if !assigned {
			t.Fatalf("expected OwnerOnly acceptance job for re-homed report %s on %s", cur.Key, target.name)
		}

		decision := map[string]any{
			"result":    "final",
			"required":  []string{"R1"},
			"stages":    map[string]string{"R1": "增量已核实"},
			"remaining": "",
		}
		passResp := rig.postVerdict(t, map[string]any{
			"board": item.ID, "action": "pass", "verdict": "最终增量核验通过",
			"by": target.name, "session": item.Chat, "fix_commit": item.FixCommit,
			"closure": decision, "no_video": true,
		})
		if passResp.Code != http.StatusOK {
			t.Fatalf("registered reviewer closure pass status = %d, want 200: %s", passResp.Code, passResp.Body.String())
		}
		if got := countSwapVerifyReworks(filepath.Join(rig.dataDir, teamTaskMetricsFile), item.ID); got != 1 {
			t.Fatalf("reworks = %d, want 1", got)
		}
		rig.assertBoardClosed(t, item.ID)
	})
}

func countSwapVerifyReworks(path string, boardID int) int {
	seen := map[string]bool{}
	count := 0
	scanTaskMetricLines(path, func(line []byte) {
		var event taskMetricEvent
		if json.Unmarshal(line, &event) != nil || event.ID != boardID || event.Kind != "rework" || event.At.IsZero() || event.Key == "" {
			return
		}
		if seen[event.Key] {
			return
		}
		seen[event.Key] = true
		count++
	})
	return count
}

func TestSwapVerifyBlocksInitialDriftEscalationAndPendingSync(t *testing.T) {
	t.Run("initial drift escalated without fix_author blocks direct and linked pass before verdict", func(t *testing.T) {
		rig := newSwapVerifyRig(t, defaultSwapRoles()...)
		rig.installRealBoardScript(t)
		lead := rig.engines["authorB"]
		bound := time.Now().Add(-2 * time.Minute).UTC().Format(time.RFC3339Nano)
		root := teamTaskBoardItem{
			ID: 960, What: "initial drift target", Short: "drift target",
			Status: "审改分歧待拍板", Who: "工作区1DispatcherA",
			Chat: "discord:chat1", SK: "discord:chat1", WSWas: exitWSKey,
			Bound: bound, Dispatcher: "authorB",
			SwapState: "escalated", SwapNote: "scope split",
			ReturnedAt: time.Now().UTC(),
		}
		reviewCard := teamTaskBoardItem{
			ID: 961, What: "linked review card", Short: "linked review",
			Status: "已交回", Who: "工作区2PeerC",
			Chat: "discord:chat1", SK: "discord:chat1", WSWas: exitWSKey,
			Bound: bound, Dispatcher: "authorB",
			TaskKind: "review", ReviewTarget: 960,
			ReturnedAt: time.Now().UTC(),
		}
		rig.writeBoard(t, root, reviewCard)
		for _, it := range []teamTaskBoardItem{root, reviewCard} {
			rec := pendingReport{
				Board: it.ID, Key: "drift-key-" + it.Short, Held: true, HeldBound: bound,
				Platform: "discord", Chat: "chat1", Workspace: "ws1", Bot: "PeerC",
				Body: "initial drift handback", CreatedAt: time.Now(),
			}
			if ok, err := lead.rememberReportErr(&rec); !ok || err != nil {
				t.Fatalf("seed held report #%d: ok=%v err=%v", it.ID, ok, err)
			}
		}

		for _, boardID := range []int{960, 961} {
			w := rig.postVerdict(t, map[string]any{
				"board": boardID, "action": "pass", "verdict": "approved",
				"by": "authorB", "session": "discord:chat1", "no_video": true,
			})
			if w.Code != http.StatusConflict {
				t.Fatalf("initial drift pass on #%d status = %d, want 409: %s", boardID, w.Code, w.Body.String())
			}
			if _, ok := taskVerdictSince(rig.dataDir, boardID, time.Now().Add(-time.Minute)); ok {
				t.Fatalf("initial drift rejection must not record task verdict for #%d", boardID)
			}
		}
		if got := rig.platform.sentTo("discord:chat1"); len(got) != 0 {
			t.Fatalf("blocked initial drift pass delivered messages: %+v", got)
		}
	})

	t.Run("pending stage swap sync on card or linked hop blocks pass until board catches up", func(t *testing.T) {
		rig := newSwapVerifyRig(t, defaultSwapRoles()...)
		rig.installRealBoardScript(t)
		lead := rig.engines["authorB"]
		bound := time.Now().Add(-2 * time.Minute).UTC().Format(time.RFC3339Nano)
		target := teamTaskBoardItem{
			ID: 962, What: "target with pending sync", Short: "pending target",
			Status: "已交回", Who: "工作区1DispatcherA",
			Chat: "discord:chat1", SK: "discord:chat1", WSWas: exitWSKey,
			Bound: bound, Dispatcher: "authorB",
			ReturnedAt: time.Now().UTC(),
		}
		leaf := teamTaskBoardItem{
			ID: 963, What: "leaf review card", Short: "leaf review",
			Status: "已交回", Who: "工作区2PeerC",
			Chat: "discord:chat1", SK: "discord:chat1", WSWas: exitWSKey,
			Bound: bound, Dispatcher: "authorB",
			TaskKind: "review", ReviewTarget: 962,
			ReturnedAt: time.Now().UTC(),
		}
		rig.writeBoard(t, target, leaf)
		if err := followTransaction(rig.boardDir, func(book followBook) bool {
			book[962] = &followRecord{
				PendingSwapSync: &stageSwapPendingSync{
					SwapState: "awaiting_author_verify",
					SwapCount: 1,
					FixAuthor: "dispatcherA",
					FixCommit: "abc1234",
					QueuedAt:  time.Now().UTC(),
				},
			}
			return true
		}); err != nil {
			t.Fatal(err)
		}
		rec := pendingReport{
			Board: 963, Key: "pending-sync-leaf", Held: true, HeldBound: bound,
			Platform: "discord", Chat: "chat1", Workspace: "ws1", Bot: "PeerC",
			Body: "leaf handback", CreatedAt: time.Now(),
		}
		if ok, err := lead.rememberReportErr(&rec); !ok || err != nil {
			t.Fatalf("seed leaf held report: ok=%v err=%v", ok, err)
		}

		blocked := rig.postVerdict(t, map[string]any{
			"board": 963, "action": "pass", "verdict": "approved",
			"by": "authorB", "session": "discord:chat1", "no_video": true,
		})
		if blocked.Code != http.StatusConflict || !strings.Contains(blocked.Body.String(), "待同步写板") {
			t.Fatalf("pending sync pass status = %d body = %q, want 409 mentioning 待同步写板", blocked.Code, blocked.Body.String())
		}
		if _, ok := taskVerdictSince(rig.dataDir, 963, time.Now().Add(-time.Minute)); ok {
			t.Fatal("pending sync rejection must not record task verdict")
		}
		if got := rig.platform.sentTo("discord:chat1"); len(got) != 0 {
			t.Fatalf("blocked pending sync pass delivered messages: %+v", got)
		}

		// Once target catches up with the pending sync and registers authorB as verifier, pass succeeds.
		target.OriginalAuthor = "authorB"
		target.FixAuthor = "dispatcherA"
		target.Reviewer = "authorB"
		target.FixCommit = "abc1234"
		target.FixCommits = []string{"abc1234"}
		target.SwapCount = 1
		target.SwapState = "awaiting_author_verify"
		rig.writeBoard(t, target, leaf)

		passed := rig.postVerdict(t, map[string]any{
			"board": 963, "action": "pass", "verdict": "核验增量 abc1234 通过",
			"by": "authorB", "session": "discord:chat1", "fix_commit": "abc1234", "no_video": true,
		})
		if passed.Code != http.StatusOK {
			t.Fatalf("pass after board caught up status = %d, want 200: %s", passed.Code, passed.Body.String())
		}
		rig.assertBoardClosed(t, 963)
	})
}
