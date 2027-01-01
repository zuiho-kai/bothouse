package core

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The lead's acceptance is kept once per task (board item), not per held report (#1405).
//
// 11-10 had 16 reports posted 「主角色未验收」; in 11 of them the lead had passed or sent the work
// back, but the verdict only counted when it hit the one held record heldReportFor picked at that
// moment: a pass with attachments did not touch the text (#1341 #1342 #1395 #1398), a bounce that
// could not deliver its words exited before rejecting (#1318 #1348 #1359 #1374 #1376), a pass that
// came while the record was wrongly withdrawn found nothing (#1377), a lookup by notes failed (#1327).
// Each fix (#1371 #1378 #1382 #1402) covered one exit and the next one leaked.
//
// Now every pass and reject the bridge accepts is written here under the task's id first, held
// report or not, and every held report of that task settles from it: on the verdict call and on
// each recovery sweep before the unchecked fallback. Only pass and reject count; the timeout and
// the closed/handed-on withdrawal (#1378) are unchanged.

const teamTaskVerdictFile = "verdicts.json"

// teamTaskVerdictKeep: a verdict older than this cannot belong to a report still held.
const teamTaskVerdictKeep = 7 * 24 * time.Hour

// taskVerdict is the lead's last pass or reject of one board item.
type taskVerdict struct {
	Action    string    `json:"action"` // "pass" | "reject" | "stage"
	Verdict   string    `json:"verdict,omitempty"`
	By        string    `json:"by,omitempty"`
	ReportKey string    `json:"report_key,omitempty"`
	HeldBound string    `json:"held_bound,omitempty"`
	FixCommit string    `json:"fix_commit,omitempty"`
	At        time.Time `json:"at"`
}

var taskVerdictMu sync.Mutex

func taskVerdictPath(dataDir string) string {
	if dataDir == "" {
		return ""
	}
	return filepath.Join(dataDir, teamReportDir, teamTaskVerdictFile)
}

func readTaskVerdictsLocked(path string) map[int]taskVerdict {
	out := map[int]taskVerdict{}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// recordTaskVerdict keeps the lead's pass or reject of board item hid (the newest wins).
func recordTaskVerdict(dataDir string, hid int, action, verdict string, at time.Time) {
	recordTaskVerdictBy(dataDir, hid, action, verdict, "", at)
}

// recordTaskVerdictBy records the verdict together with the verified caller identity.
func recordTaskVerdictBy(dataDir string, hid int, action, verdict, by string, at time.Time) {
	recordTaskVerdictFor(dataDir, hid, action, verdict, by, nil, "", at)
}

// recordTaskVerdictFor records the verdict bound to the verified report key, handoff bind, and commit.
func recordTaskVerdictFor(dataDir string, hid int, action, verdict, by string, rec *pendingReport, fixCommit string, at time.Time) {
	path := taskVerdictPath(dataDir)
	if path == "" || hid <= 0 {
		return
	}
	taskVerdictMu.Lock()
	defer taskVerdictMu.Unlock()
	all := readTaskVerdictsLocked(path)
	for id, v := range all {
		if at.Sub(v.At) > teamTaskVerdictKeep {
			delete(all, id)
		}
	}
	tv := taskVerdict{
		Action:    action,
		Verdict:   verdict,
		By:        strings.TrimSpace(by),
		FixCommit: strings.TrimSpace(fixCommit),
		At:        at,
	}
	if rec != nil {
		tv.ReportKey = rec.Key
		tv.HeldBound = rec.HeldBound
		if tv.FixCommit == "" {
			tv.FixCommit = strings.TrimSpace(rec.SwapFixCommit)
		}
	}
	all[hid] = tv
	b, err := json.Marshal(all)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		slog.Error("report accept: task verdict dir", "path", path, "error", err)
		return
	}
	if err := AtomicWriteFile(path, b, 0o600); err != nil {
		slog.Error("report accept: task verdict not saved", "board_item", hid, "error", err)
	}
}

// taskVerdictSince is the lead's pass or reject of hid given at or after since (the hold of the
// report asking): an earlier verdict was about an earlier handback and does not settle this one.
func taskVerdictSince(dataDir string, hid int, since time.Time) (taskVerdict, bool) {
	path := taskVerdictPath(dataDir)
	if path == "" || hid <= 0 {
		return taskVerdict{}, false
	}
	taskVerdictMu.Lock()
	v, ok := readTaskVerdictsLocked(path)[hid]
	taskVerdictMu.Unlock()
	if !ok || v.At.Before(since) {
		return taskVerdict{}, false
	}
	return v, true
}

// heldReportsFor lists every held, undelivered record of board item hid on this engine, newest first.
func (e *Engine) heldReportsFor(hid int) []pendingReport {
	e.teamExit.mu.Lock()
	defer e.teamExit.mu.Unlock()
	var out []pendingReport
	for _, rec := range e.loadReportsLocked() {
		if rec != nil && rec.Held && !rec.delivered() && rec.Board == hid {
			out = append(out, *rec)
		}
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].CreatedAt.After(out[j-1].CreatedAt); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// settleFromTaskVerdict ends held record key with its task's verdict when the lead passed or
// rejected the task after the hold; true when it did. A pass needs what a pass call needs (a
// verdict, and the user's words when the intent check doubted); otherwise it is left to the
// timeout like any report the lead did not judge.
func (e *Engine) settleFromTaskVerdict(key string) bool {
	e.teamExit.mu.Lock()
	rec := e.loadReportsLocked()[key]
	var cp pendingReport
	if rec != nil {
		cp = *rec
	}
	e.teamExit.mu.Unlock()
	if rec == nil || !cp.Held || cp.delivered() || cp.Board <= 0 {
		return false
	}
	v, ok := taskVerdictSince(e.dataDir, cp.Board, cp.CreatedAt)
	if cp.Closure != nil && v.Action != "reject" {
		if goalReviewOpen(&cp) || cp.Closure.Coverage == "" {
			return false
		}
		v = taskVerdict{Action: "pass", Verdict: signedStageVerdict(e.dataDir, &cp), By: v.By, At: v.At}
		ok = true
	}
	if !ok {
		return false
	}
	switch v.Action {
	case "reject":
		if cp.Whole {
			return false
		}
		if v.ReportKey != "" && v.ReportKey != cp.Key {
			boundCopy, boundHeld, boundRejected := lookupBoundTaskVerdictReport(append([]*Engine{e}, e.watchEngines()...), v.ReportKey, true)
			if boundRejected && verdictCoversOtherReport(boundCopy, &cp, v.At, true) {
				e.endHeldReportAs(key, sameTaskVerdict("reject", v.Verdict), true)
				return true
			}
			if boundHeld && verdictCoversOtherReport(boundCopy, &cp, v.At, true) {
				// Leave settlement to the report bound to this verdict.
				return true
			}
			return false
		}
		if v.HeldBound != "" && cp.HeldBound != "" && v.HeldBound != cp.HeldBound {
			return false
		}
		if !e.rejectHeldReport(key, v.Verdict) {
			return false
		}
		retireSupersededHeldReports(append([]*Engine{e}, e.watchEngines()...), e, &cp, v.At, "reject", v.Verdict)
		return true
	case "pass":
		if strings.TrimSpace(v.Verdict) == "" {
			return false
		}
		if v.ReportKey != "" && v.ReportKey != cp.Key {
			boundCopy, boundHeld, boundPosted := lookupBoundTaskVerdictReport(append([]*Engine{e}, e.watchEngines()...), v.ReportKey, false)
			if boundPosted && verdictCoversOtherReport(boundCopy, &cp, v.At, false) {
				e.endHeldReportAs(key, sameTaskVerdict("pass", v.Verdict), false)
				return true
			}
			if boundHeld && verdictCoversOtherReport(boundCopy, &cp, v.At, false) {
				// Leave settlement to the verified report bound to this verdict.
				return true
			}
			return false
		}
		if v.HeldBound != "" && cp.HeldBound != "" && v.HeldBound != cp.HeldBound {
			return false
		}
		item := e.boardItemByID(cp.Board)
		if err := swapClosureConflictErr(append([]*Engine{e}, e.watchEngines()...), cp.Board, &cp); err != nil {
			slog.Warn("report accept: skip non-closure task verdict settlement while closure record is held", "board_item", cp.Board, "engine", e.name, "error", err)
			return false
		}
		if err := checkSwapVerifyOwner(e, item); err != nil {
			slog.Warn("report accept: skip task verdict settlement on non-reviewer engine", "board_item", cp.Board, "engine", e.name, "error", err)
			return false
		}
		passer := firstNonEmpty(strings.TrimSpace(cp.PassedBy), strings.TrimSpace(v.By))
		if err := checkSwapVerifyPass(e, &cp, cp.Board, swapVerifyPassActor(e, item, passer), v.FixCommit); err != nil {
			slog.Warn("report accept: skip task verdict settlement without verified swap passer", "board_item", cp.Board, "engine", e.name, "by", passer, "error", err)
			return false
		}
		if strings.TrimSpace(cp.PassedBy) == "" && strings.TrimSpace(v.By) != "" {
			setReportPasser(e, key, strings.TrimSpace(v.By))
		}
		err := e.deliverHeldReport(key, v.Verdict, false)
		if errors.Is(err, errHeldReportSending) {
			// The pass call's own post is still running (slow Discord); it closes the item when done.
			// Before #2455 this returned nil, logged 「settled」 every sweep and closed the item before the post.
			return true
		}
		if err != nil {
			slog.Error("report accept: posting a report the lead passed failed; record kept", "board_item", cp.Board, "error", err)
			return false
		}
		slog.Info("report accept: held report settled by the task's pass", "board_item", cp.Board, "at", v.At)
		retireSupersededHeldReports(append([]*Engine{e}, e.watchEngines()...), e, &cp, v.At, "pass", v.Verdict)
		// Same as the pass call (team_report_accept_api.go): the pass is the acceptance and the
		// board item closes, except a progress report on a task waiting outside (#1378), which
		// stays parked and comes back by itself.
		if cp.Closure != nil {
			if err := finishGoalReport(e, key); err != nil {
				slog.Error("goal receipt pending", "board", cp.Board, "error", err)
			}
		} else if cp.Waiting || cp.Batch {
			slog.Info("report accept: progress posted; task remains open", "board_item", cp.Board, "batch", cp.Batch)
		} else {
			args := append([]string{"accepted", strconv.Itoa(cp.Board)}, swapFixCommitArgs(&cp)...)
			if out, err := e.runLeadScript(cp.Platform+":"+cp.Chat, "board", args...); err != nil {
				slog.Warn("report accept: closing the board item failed", "board_item", cp.Board, "error", err, "output", strings.TrimSpace(string(out)))
			}
		}
		return true
	}
	return false
}

// taskVerdictCoversReport reports whether stored verdict v covers held report cp,
// ignoring verdicts bound to another report whose scope does not include cp.
func taskVerdictCoversReport(engines []*Engine, v taskVerdict, cp *pendingReport) bool {
	if cp == nil {
		return false
	}
	if v.Action == "reject" && cp.Whole {
		return false
	}
	if v.ReportKey != "" && v.ReportKey != cp.Key {
		wantRejected := v.Action == "reject"
		boundCopy, boundHeld, boundSettled := lookupBoundTaskVerdictReport(engines, v.ReportKey, wantRejected)
		return (boundSettled || boundHeld) && verdictCoversOtherReport(boundCopy, cp, v.At, wantRejected)
	}
	if v.HeldBound != "" && cp.HeldBound != "" && v.HeldBound != cp.HeldBound {
		return false
	}
	return true
}

// lookupBoundTaskVerdictReport finds the report a stored taskVerdict was bound to across
// engines, ignoring rehomed and superseded copies.
func lookupBoundTaskVerdictReport(engines []*Engine, reportKey string, wantRejected bool) (bound *pendingReport, held, settled bool) {
	for _, sibling := range engines {
		if sibling == nil {
			continue
		}
		sibling.teamExit.mu.Lock()
		rec := sibling.loadReportsLocked()[reportKey]
		if rec != nil {
			if rec.Held && !rec.delivered() {
				cp := *rec
				bound, held = &cp, true
			} else if rec.delivered() && rec.Rejected == wantRejected && !rec.Rehomed && !rec.Superseded {
				cp := *rec
				bound, settled = &cp, true
			}
		}
		sibling.teamExit.mu.Unlock()
		if held || settled {
			break
		}
	}
	return bound, held, settled
}

// verdictCoversOtherReport reports whether a verdict issued at verdictAt for settled
// covers another held record of the same board item, keeping newer handbacks and
// independent final/closure reports intact.
func verdictCoversOtherReport(settled, other *pendingReport, verdictAt time.Time, rejected bool) bool {
	if settled == nil || other == nil {
		return false
	}
	if !verdictAt.IsZero() && other.CreatedAt.After(verdictAt) {
		return false
	}
	if settled.Batch || settled.Waiting {
		if !other.Batch && !other.Waiting {
			return false
		}
		if other.CreatedAt.After(settled.CreatedAt) {
			return false
		}
	}
	if settled.Closure == nil && other.Closure != nil {
		return false
	}
	if rejected && other.Whole {
		return false
	}
	if settled.HeldBound != "" && other.HeldBound != "" && other.HeldBound != settled.HeldBound && other.CreatedAt.After(settled.CreatedAt) {
		return false
	}
	return true
}

// retireSupersededHeldReports ends earlier held copies of settled.Board covered by the
// verdict issued at verdictAt while leaving later or independent held reports pending.
func retireSupersededHeldReports(engines []*Engine, owner *Engine, settled *pendingReport, verdictAt time.Time, action, storedVerdict string) {
	if settled == nil || settled.Board <= 0 {
		return
	}
	rejected := action == "reject"
	verdict := sameTaskVerdict(action, storedVerdict)
	for _, sibling := range engines {
		if sibling == nil {
			continue
		}
		for _, other := range sibling.heldReportsFor(settled.Board) {
			if other.Key == settled.Key && sibling == owner {
				continue
			}
			if !verdictCoversOtherReport(settled, &other, verdictAt, rejected) {
				continue
			}
			sibling.endHeldReportAs(other.Key, verdict, rejected)
		}
	}
}
