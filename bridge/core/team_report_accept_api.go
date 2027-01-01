package core

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// TeamReportVerdictResult answers POST /team/report/verdict (`bothouse report pass|reject`).
type TeamReportVerdictResult struct {
	Board              int    `json:"board"`
	Action             string `json:"action"`
	Posted             bool   `json:"posted"`
	DocumentsDelivered bool   `json:"documents_delivered,omitempty"`
}

// handleTeamReportVerdict ends a [report] held for the lead (team_report_accept.go): action
// "pass" posts it as the 📬 headline, "reject" drops it unposted (th no sends the work back).
func (s *APIServer) handleTeamReportVerdict(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Closure      *goalDecision `json:"closure"`
		Session      string        `json:"session"`
		Board        int           `json:"board"`
		Action       string        `json:"action"`
		Verdict      string        `json:"verdict"`
		Carried      bool          `json:"carried"`       // pass: the lead sends files with this pass itself (th ok <files>)
		NoVideo      bool          `json:"no_video"`      // pass: the lead explicitly declares no video deliverable is due (th ok --no-video)
		ScopeChecked bool          `json:"scope_checked"` // pass: the lead explicitly declares all assigned expectations were verified (th ok --scope-checked)
		Unverified   string        `json:"unverified"`    // pass: out-of-scope items disclosed as unverified (th ok --unverified)
		FixCommit    string        `json:"fix_commit"`    // pass: optional expected review-fix commit SHA
		By           string        `json:"by"`            // pass: the project that passes it ($CC_PROJECT)
		// CarriedSums: content hashes of those files; the report leaves its copies of them out
		CarriedSums   []string `json:"carried_sums"`
		DocumentPaths []string `json:"document_paths"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	req.Verdict = strings.TrimSpace(req.Verdict)
	req.Unverified = strings.TrimSpace(req.Unverified)
	if req.Board <= 0 || (req.Action != "pass" && req.Action != "reject") {
		http.Error(w, "board (>0) and action (pass|reject) are required", http.StatusBadRequest)
		return
	}
	s.mu.RLock()
	names := make([]string, 0, len(s.engines))
	for n := range s.engines {
		names = append(names, n)
	}
	sort.Strings(names)
	engines := make([]*Engine, 0, len(names))
	for _, n := range names {
		engines = append(engines, s.engines[n])
	}
	s.mu.RUnlock()
	var owner *Engine
	var rec *pendingReport
	for _, e := range engines {
		if got := e.heldReportFor(req.Board); got != nil && (rec == nil || got.CreatedAt.After(rec.CreatedAt) || (got.CreatedAt.Equal(rec.CreatedAt) && e.name == req.By)) {
			owner, rec = e, got
		}
	}
	if req.Action == "pass" && req.Closure != nil && (rec == nil || rec.Closure == nil) {
		if clOwner, clRec := heldClosureForBoard(engines, req.Board); clRec != nil {
			owner, rec = clOwner, clRec
		}
	}
	if rec != nil && rec.Whole && (req.Action != "pass" || req.Carried) {
		http.Error(w, "整件核验仅接受阶段或最终结论，返工请沿原子项接续", http.StatusConflict)
		return
	}
	if req.Action == "pass" {
		// #1527 (user 11-12 「还后面还有什么可以删的吗？一起搞了吧」): a doubt no longer needs a quoted user line
		// and the verdict has no length floor; only an empty verdict is refused. A real block stays a block upstream.
		if strings.TrimSpace(req.Verdict) == "" {
			http.Error(w, "verdict is required for pass", http.StatusBadRequest)
			return
		}
	}
	storedVerdict := req.Verdict
	signed := false
	if req.Action == "pass" {
		if rec != nil {
			if why := reportExecutionBlock(owner, req.Board, owner.boardItemByID(req.Board), rec.HeldBound); why != "" {
				http.Error(w, why, http.StatusConflict)
				return
			}
			if err := checkSwapVerifyPass(owner, rec, req.Board, req.By, req.FixCommit); err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
		} else {
			for _, engine := range engines {
				if why := reportExecutionBlock(engine, req.Board, engine.boardItemByID(req.Board), ""); why != "" {
					http.Error(w, why, http.StatusConflict)
					return
				}
				if err := checkSwapVerifyPass(engine, nil, req.Board, req.By, req.FixCommit); err != nil {
					http.Error(w, err.Error(), http.StatusConflict)
					return
				}
			}
		}
		// #2032: a verdict that admits it did not check the work, says the user's goal was not met,
		// or hands the decision to someone else cannot close the task. Refuse before the verdict is
		// recorded, so the lead's turn must finish the check, ask the question or send the work back.
		signedVerdict := ""
		if rec != nil && rec.Closure != nil {
			signed = awaitsStageConclusion(rec)
			if err := checkGoalDecision(owner, rec, req.By, req.Session, req.Verdict, req.Unverified, req.Closure); err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			if signed {
				signedVerdict = signedStageVerdict(owner.dataDir, rec) // the signed verdict stands
			}
		} else if why := verdictGateProblemWithScope(rec, req.Verdict, req.ScopeChecked, req.Unverified); why != "" {
			http.Error(w, why, http.StatusConflict)
			return
		} else if rec != nil {
			if err := swapClosureConflictErr(engines, req.Board, rec); err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			if err := checkSwapVerifyOwner(owner, owner.boardItemByID(req.Board)); err != nil {
				movedOwner, movedRec, moveErr := rehomeSwapHeldReportForPass(owner, *rec)
				if moveErr != nil {
					http.Error(w, moveErr.Error(), http.StatusConflict)
					return
				}
				owner, rec = movedOwner, movedRec
			}
		}
		if signedVerdict != "" {
			storedVerdict = signedVerdict
		} else {
			storedVerdict = formatStoredVerdict(req.Verdict, req.Unverified)
		}
		if req.Carried && len(req.DocumentPaths) > 0 {
			if rec == nil {
				for _, engine := range engines {
					if alreadyDeliveredDocuments(engine, req.Board, req.DocumentPaths, req.CarriedSums) {
						w.Header().Set("Content-Type", "application/json")
						_ = json.NewEncoder(w).Encode(TeamReportVerdictResult{Board: req.Board, Action: req.Action, Posted: true, DocumentsDelivered: true})
						return
					}
				}
			} else if rec.PrivateRoot != "" || (privateDocumentChat(owner, rec) && !refGated(owner.boardItemByID(req.Board))) {
				if err := approvePrivateDocuments(owner, rec, req.DocumentPaths, req.CarriedSums); err != nil {
					http.Error(w, err.Error(), http.StatusConflict)
					return
				}
			}
		}
	}
	// The verdict is the task's, not one record's (#1405): kept first, so a report of this task held
	// now or found again later (a withdrawn record put back, a second copy) settles from it too.
	if rec != nil && req.Action == "pass" && rec.Closure != nil {
		if !req.Carried && !signed {
			if why := heldReportReviewProblemWithNoVideo(owner, rec, req.NoVideo); why != "" {
				http.Error(w, why, http.StatusConflict)
				return
			}
		}
		if err := storeGoalDecision(owner, rec); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
	}
	verdictAt := time.Now()
	if len(engines) > 0 {
		action := req.Action
		if action == "pass" && rec != nil && rec.Closure != nil && rec.Closure.Result == "stage" {
			action = "stage"
		}
		recordTaskVerdictFor(engines[0].dataDir, req.Board, action, storedVerdict, strings.TrimSpace(req.By), rec, strings.TrimSpace(req.FixCommit), verdictAt)
	}
	if rec == nil {
		http.Error(w, "no text report of this board item is waiting for the lead's acceptance", http.StatusNotFound)
		return
	}
	res := TeamReportVerdictResult{Board: req.Board, Action: req.Action}
	if req.Action == "reject" {
		owner.rejectHeldReport(rec.Key, req.Verdict)
	} else {
		setReportPasser(owner, rec.Key, strings.TrimSpace(req.By))
		if !req.Carried && rec.Closure == nil {
			if why := heldReportReviewProblemWithNoVideo(owner, rec, req.NoVideo); why != "" {
				http.Error(w, why, http.StatusConflict)
				return
			}
		}
		// The verdict is already on disk (recordTaskVerdict above), so the post may outlast this call:
		// Discord sends of one report took 30-190 s on 12-07 (#2455: #2437 #2443 #2446 #2447 #2451),
		// and the lead's command sat that long though the pass was recorded at once. Wait a short
		// grace for the normal fast post; past it answer 200 and let the post finish in the
		// background. A post that fails there keeps the held record and the recovery sweep retries it
		// from the recorded verdict (settleFromTaskVerdict).
		rc, rk, rv, sums := rec, rec.Key, storedVerdict, req.CarriedSums
		done := make(chan error, 1)
		go func() {
			err := owner.deliverHeldReport(rk, rv, false, sums...)
			if err == nil {
				// The lead's pass is the acceptance: the board item closes now. Left 「已交回待验收」, the review
				// nudge hours later had the lead accept it again against the PR's newer head and send work the
				// user already had back for rework (agentm #35 11-10 07:16; contrib/gate/board.py accepted).
				// A progress report on a task waiting outside (#1378) leaves the item parked: it comes back by itself.
				if rc.Closure != nil {
					err = finishGoalReport(owner, rk)
				} else if rc.Waiting || rc.Batch {
					slog.Info("report accept: progress posted; task remains open", "board_item", rc.Board, "batch", rc.Batch)
				} else {
					args := append([]string{"accepted", strconv.Itoa(rc.Board)}, swapFixCommitArgs(rc)...)
					if out, cerr := owner.runLeadScript(rc.Platform+":"+rc.Chat, "board", args...); cerr != nil {
						slog.Warn("report accept: closing the board item failed", "board_item", rc.Board, "error", cerr, "output", strings.TrimSpace(string(out)))
					}
				}
			} else {
				slog.Error("report accept: posting the lead's pass failed; record kept for the recovery sweep", "board_item", rc.Board, "error", err)
			}
			done <- err
		}()
		var grace <-chan time.Time
		if rec.DocumentRoot == "" && len(privateReportPaths(owner, rec)) == 0 {
			grace = time.After(verdictPostGrace)
		}
		select {
		case err := <-done:
			if err != nil {
				http.Error(w, "post failed: "+err.Error(), http.StatusBadGateway)
				return
			}
			res.Posted = true
			res.DocumentsDelivered = len(rec.ApprovedPaths) > 0
		case <-grace:
			slog.Info("report accept: pass recorded; post still running, answering now", "board_item", rec.Board, "grace", verdictPostGrace)
		}
	}
	// Other held copies of the same task covered by this verdict end with it too: one post per
	// handback, while newer handbacks or independent final/closure reports remain pending.
	retireSupersededHeldReports(engines, owner, rec, verdictAt, req.Action, storedVerdict)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(res)
}

func alreadyDeliveredDocuments(engine *Engine, board int, paths, sums []string) bool {
	engine.teamExit.mu.Lock()
	defer engine.teamExit.mu.Unlock()
	for _, report := range engine.loadReportsLocked() {
		if report != nil && report.Board == board && report.delivered() && !report.Rejected && !report.Rehomed && !report.Superseded && slices.Equal(report.ApprovedPaths, paths) && slices.Equal(report.ApprovedSums, sums) {
			return true
		}
	}
	return false
}

// verdictPostGrace is how long the pass call waits for the post before answering 200 and leaving it running.
var verdictPostGrace = 5 * time.Second

// sameTaskVerdict is the verdict on a second held copy of a task the lead just judged.
func sameTaskVerdict(action, verdict string) string {
	if action == "reject" {
		return "打回（同一件活）：" + verdict
	}
	return "同一件活已放行，这份不再贴：" + verdict
}
