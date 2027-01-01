package core

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func swapRecoveryItem(id int) teamTaskBoardItem {
	return teamTaskBoardItem{
		ID: id, What: "verify appended fix", Short: "verify appended fix",
		Chat: "discord:chat1", SK: "discord:chat1", WSWas: exitWSKey,
		Who: "工作区1DispatcherA", Dispatcher: "dispatcherA",
		OriginalAuthor: "authorB", FixAuthor: "dispatcherA", Reviewer: "authorB",
		FixCommit: "bbbbbbb123", FixCommits: []string{"bbbbbbb123"},
		SwapCount: 1, SwapLimit: 2, SwapState: "awaiting_author_verify",
		GoalVersion: 1, ClosureOriginal: "verify increment",
		Bound:      time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano),
		ReturnedAt: time.Now().UTC(),
	}
}

func signedStageReport(t *testing.T, owner *Engine, item teamTaskBoardItem, key, headline string) pendingReport {
	t.Helper()
	rec := pendingReport{
		Key: key, Board: item.ID, Held: true, HeldBound: item.Bound,
		Platform: "discord", Chat: "chat1", Workspace: "ws1", Session: exitWSKey,
		Bot: "DispatcherA", Kind: "report", Body: headline, Headline: headline,
		CreatedAt: time.Now().Add(-time.Minute), WorkModel: "model-alpha",
	}
	rec.Closure = newGoalReceipt(owner, &item, &rec)
	if rec.Closure == nil {
		t.Fatal("newGoalReceipt returned nil")
	}
	rec.SwapFixCommit = rec.Closure.SwapFixCommit
	rec.Closure.goalDecision = goalDecision{
		Result: "stage", NextAction: "continue",
		Required: []string{"a", "b"}, Stages: map[string]string{"a": "done"}, Remaining: "b",
	}
	rec.Closure.Worker, rec.Closure.Reviewer = "model-alpha", "model-beta"
	rec.Closure.Coverage = "增量已核"
	return rec
}

func seedSwapReport(t *testing.T, owner *Engine, rec pendingReport) {
	t.Helper()
	if ok, err := owner.rememberReportErr(&rec); !ok || err != nil {
		t.Fatalf("seed %s: ok=%v err=%v", rec.Key, ok, err)
	}
}

func storedSwapReport(t *testing.T, owner *Engine, key string) pendingReport {
	t.Helper()
	owner.teamExit.mu.Lock()
	defer owner.teamExit.mu.Unlock()
	rec := owner.loadReportsLocked()[key]
	if rec == nil {
		t.Fatalf("%s lost report %s", owner.name, key)
	}
	return *rec
}

// A signed stage pass whose post failed settles from its own receipt: the unverified scope
// stays in the verdict, the recorded passer still satisfies swap verification, and a verdict
// stored later for another report of the same item does not replace it.
func TestSwapVerifySignedStageRecoveryKeepsScopeAndPasser(t *testing.T) {
	for _, tc := range []struct {
		name  string
		other bool
	}{{name: "own verdict"}, {name: "later verdict of another report", other: true}} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newSwapVerifyRig(t, defaultSwapRoles()...)
			rig.installRealBoardScript(t)
			reviewer := rig.engines["authorB"]
			item := swapRecoveryItem(970)
			rig.writeBoard(t, item)
			rec := signedStageReport(t, reviewer, item, "signed-stage", "隔离验证已通过。")
			rec.Closure.Unverified = "线上入口"
			seedSwapReport(t, reviewer, rec)
			want := formatStoredVerdict("增量已核", "线上入口")
			if tc.other {
				later := rec
				later.Key, later.Closure = "other-report", nil
				later.DeliveredAt, later.Verdict = time.Now(), "另一份已核"
				seedSwapReport(t, reviewer, later)
				recordTaskVerdictFor(rig.dataDir, item.ID, "pass", "另一份已核", reviewer.name, &later, "", time.Now())
			} else {
				recordTaskVerdictFor(rig.dataDir, item.ID, "stage", want, reviewer.name, &rec, "", time.Now())
			}

			reviewer.recoverPendingReports(false)

			got := storedSwapReport(t, reviewer, rec.Key)
			if !got.delivered() || got.Superseded || got.Verdict != want || got.PassedBy != reviewer.name {
				t.Fatalf("delivered=%v superseded=%v verdict=%q passer=%q, want verdict %q by %s",
					got.delivered(), got.Superseded, got.Verdict, got.PassedBy, want, reviewer.name)
			}
			if sent := strings.Join(rig.platform.sentTo(item.Chat), "\n"); !strings.Contains(sent, "隔离验证已通过") {
				t.Fatalf("stage conclusion not posted: %q", sent)
			}
		})
	}
}

// A receipt signed on the previous owner's engine is not the registered verifier's decision.
// Moving the report must reopen the whole review, not only ask for a missing conclusion.
func TestSwapVerifyRehomeReopensReviewSignedByPreviousOwner(t *testing.T) {
	for _, tc := range []struct{ name, headline string }{
		{name: "conclusion cannot be posted", headline: "证据在 /private/legacy/out.log，修复已提交。"},
		{name: "conclusion can be posted", headline: "隔离验证已通过。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newSwapVerifyRig(t, defaultSwapRoles()...)
			from, target := rig.engines["dispatcherA"], rig.engines["authorB"]
			item := swapRecoveryItem(971)
			before := item
			before.SwapState, before.FixAuthor, before.Reviewer, before.FixCommit, before.FixCommits, before.SwapCount = "", "", "", "", nil, 0
			rig.writeBoard(t, before)
			rec := signedStageReport(t, from, before, "signed-before-swap", tc.headline)
			rec.PassedBy, rec.ConclusionAsked = from.name, true
			rec.Closure.Unverified = "线上入口"
			seedSwapReport(t, from, rec)
			rig.writeBoard(t, item)

			from.recoverPendingReports(false)

			moved := storedSwapReport(t, target, rec.Key)
			if moved.Closure == nil || moved.Closure.Reviewer != "" || moved.Closure.Coverage != "" ||
				moved.Closure.Unverified != "" || moved.Closure.Result != "" || moved.PassedBy != "" || moved.ConclusionAsked {
				t.Fatalf("previous signature survived the transfer: passer=%q asked=%v closure=%+v", moved.PassedBy, moved.ConclusionAsked, moved.Closure)
			}
			if moved.Closure.SwapFixCommit != item.FixCommit || moved.Closure.Worker != "model-alpha" {
				t.Fatalf("receipt lost its binding: %+v", moved.Closure)
			}
			job := rig.stores[target.name].Get(moved.JobID)
			if job == nil || !job.OwnerOnly || !strings.Contains(job.Prompt, "逐项核对用户原话") {
				t.Fatalf("registered verifier did not get a full review turn: %+v", job)
			}
			if source := storedSwapReport(t, from, rec.Key); source.Closure.Reviewer != "model-beta" {
				t.Fatalf("source receipt was modified: %+v", source.Closure)
			}
		})
	}
}

// The signed receipt is persisted before the task verdict. A stop between the two must not
// leave an accepted report without the passer that recovery needs.
func TestSwapVerifySignedReceiptKeepsPasserWithoutTaskVerdict(t *testing.T) {
	rig := newSwapVerifyRig(t, defaultSwapRoles()...)
	rig.installRealBoardScript(t)
	reviewer := rig.engines["authorB"]
	item := swapRecoveryItem(972)
	rig.writeBoard(t, item)
	signed := signedStageReport(t, reviewer, item, "signed-no-verdict", "隔离验证已通过。")
	open := signed
	receipt := *signed.Closure
	receipt.goalDecision, receipt.Reviewer, receipt.Coverage = goalDecision{}, "", ""
	open.Closure = &receipt
	seedSwapReport(t, reviewer, open)
	if err := storeGoalDecision(reviewer, &signed); err != nil {
		t.Fatal(err)
	}

	reviewer.recoverPendingReports(false)

	if got := storedSwapReport(t, reviewer, signed.Key); !got.delivered() || got.PassedBy != reviewer.name {
		t.Fatalf("signed report stayed held: delivered=%v passer=%q error=%q", got.delivered(), got.PassedBy, got.LastError)
	}
}

// After an escalation is resolved the board still refuses a close for another fix commit, so
// the pass must be refused before anything is recorded or posted.
func TestSwapVerifyResolvedPassChecksHeldCommitBeforePosting(t *testing.T) {
	for _, tc := range []struct{ name, held, board, requested string }{
		{name: "held commit is older", held: "aaaaaaa123", board: "bbbbbbb123"},
		{name: "requested commit has no registered commit", requested: "aaaaaaa123"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newSwapVerifyRig(t, defaultSwapRoles()...)
			rig.installRealBoardScript(t)
			reviewer := rig.engines["authorB"]
			item := swapRecoveryItem(973)
			item.GoalVersion, item.ClosureOriginal = 0, ""
			item.SwapState, item.FixCommit, item.FixCommits = "resolved", tc.board, nil
			rig.writeBoard(t, item)
			rec := pendingReport{
				Key: "resolved-held", Board: item.ID, Held: true, HeldBound: item.Bound,
				Platform: "discord", Chat: "chat1", Workspace: "ws1", Session: exitWSKey,
				Bot: "DispatcherA", Kind: "report", Body: acceptBody, Headline: "fix",
				CreatedAt: time.Now().Add(-time.Minute), SwapFixCommit: tc.held,
			}
			seedSwapReport(t, reviewer, rec)
			w := rig.postVerdict(t, map[string]any{
				"board": item.ID, "action": "pass", "verdict": "核验通过", "by": reviewer.name,
				"session": item.Chat, "fix_commit": tc.requested, "scope_checked": true, "no_video": true,
			})
			if w.Code != http.StatusConflict {
				t.Fatalf("status = %d, want 409: %s", w.Code, w.Body.String())
			}
			if _, recorded := taskVerdictSince(rig.dataDir, item.ID, rec.CreatedAt); recorded {
				t.Fatal("refused pass recorded a verdict")
			}
			if sent := rig.platform.sentTo(item.Chat); len(sent) != 0 {
				t.Fatalf("refused pass was posted: %q", sent)
			}
			if calls, _ := os.ReadFile(rig.boardLog); len(calls) != 0 {
				t.Fatalf("refused pass called the board: %s", calls)
			}
		})
	}
}

// A report being posted right now still belongs to that call; moving it would queue a second copy.
func TestSwapVerifyRecoveryDoesNotMoveReportBeingPosted(t *testing.T) {
	rig := newSwapVerifyRig(t, defaultSwapRoles()...)
	from, target := rig.engines["dispatcherA"], rig.engines["authorB"]
	item := swapRecoveryItem(974)
	rig.writeBoard(t, item)
	rec := signedStageReport(t, from, item, "posting", "隔离验证已通过。")
	rec.Closure, rec.sending = nil, true
	seedSwapReport(t, from, rec)

	from.recoverPendingReports(false)

	if held := target.heldReportFor(item.ID); held != nil {
		t.Fatalf("report being posted was copied to %s: %+v", target.name, held)
	}
}

// A workspace claim made through the API rebinds the row without board.py; the registered
// verifier must stay with the swap record there too.
func TestSwapVerifyWorkspaceClaimKeepsRegisteredVerifier(t *testing.T) {
	for _, tc := range []struct{ name, state, reviewer, want string }{
		{name: "registered verifier", state: "awaiting_author_verify", reviewer: "authorB", want: "authorB"},
		{name: "verifier is the fix author", state: "awaiting_author_verify", reviewer: "dispatcherA"},
		{name: "no swap record", reviewer: "authorB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newSwapVerifyRig(t, defaultSwapRoles()...)
			item := swapRecoveryItem(975)
			item.SwapState, item.Reviewer = tc.state, tc.reviewer
			rig.writeBoard(t, item)
			owner := rig.engines["authorB"]
			owner.bindBoardRow(item.ID, "discord:ws2", "工作区2DispatcherA")
			got := owner.boardItemByID(item.ID)
			if got == nil || got.WS != "discord:ws2" || got.Reviewer != tc.want {
				t.Fatalf("row after claim = %+v, want reviewer %q", got, tc.want)
			}
		})
	}
}
