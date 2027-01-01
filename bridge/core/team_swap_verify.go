package core

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// Swap verification ownership & gate enforcement.
//
// When a reviewer appends a fix commit and triggers a role swap (swap_state ==
// "awaiting_author_verify"), acceptance ownership moves from the dispatcher/lead
// to the registered verifier (item.Reviewer) rather than the fix author. All
// helpers here are package-level functions so Engine's shape ratchet stays
// unchanged.

func swapVerifyGuarded(item *teamTaskBoardItem) bool {
	if item == nil {
		return false
	}
	switch item.SwapState {
	case "escalated", "resolved":
		return true
	case "awaiting_author_verify":
		return strings.TrimSpace(item.FixAuthor) != ""
	default:
		return false
	}
}

func swapVerifyActive(item *teamTaskBoardItem) bool {
	return item != nil && item.SwapState == "awaiting_author_verify" && strings.TrimSpace(item.FixAuthor) != ""
}

func swapLinkedRefID(item *teamTaskBoardItem) int {
	if item == nil {
		return 0
	}
	if item.SwapTarget > 0 && item.SwapTarget != item.ID {
		return item.SwapTarget
	}
	if item.ReviewTarget > 0 && item.ReviewTarget != item.ID {
		return item.ReviewTarget
	}
	return 0
}

func swapCommitsOf(item *teamTaskBoardItem) []string {
	if item == nil {
		return nil
	}
	out := make([]string, 0, len(item.FixCommits)+1)
	for _, c := range item.FixCommits {
		c = strings.TrimSpace(c)
		if c != "" && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	if latest := strings.TrimSpace(item.FixCommit); latest != "" && !slices.Contains(out, latest) {
		out = append(out, latest)
	}
	return out
}

func swapLatestTS(fields ...string) (time.Time, bool) {
	var best time.Time
	var ok bool
	for _, raw := range fields {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			t, err = time.Parse(time.RFC3339, raw)
			if err != nil {
				continue
			}
		}
		if !ok || t.After(best) {
			best, ok = t, true
		}
	}
	return best, ok
}

func swapArchivedTargetSupersedes(cur, target *teamTaskBoardItem) bool {
	curTS, curHasTS := swapLatestTS(cur.SwapUpdatedAt, cur.SwapResolvedAt)
	targetBoundFields := []string{target.ReviewAccepted, target.SwapUpdatedAt, target.SwapResolvedAt}
	if !target.ReturnedAt.IsZero() {
		targetBoundFields = append(targetBoundFields, target.ReturnedAt.UTC().Format(time.RFC3339Nano))
	}
	targetTS, targetHasTS := swapLatestTS(targetBoundFields...)
	if curHasTS && targetHasTS && curTS.After(targetTS) {
		return false
	}

	curCommit := strings.TrimSpace(cur.FixCommit)
	targetCommits := swapCommitsOf(target)
	curInTarget := curCommit != "" && slices.Contains(targetCommits, curCommit)
	if curCommit != "" && !curInTarget {
		inCurOwn := slices.Contains(cur.FixCommits, curCommit)
		newerReturn := !cur.ReturnedAt.IsZero() && targetHasTS && cur.ReturnedAt.After(targetTS)
		if inCurOwn || newerReturn {
			return false
		}
	}

	curCommitsLen := len(swapCommitsOf(cur))
	if target.SwapCount > cur.SwapCount || (target.SwapCount == cur.SwapCount && len(targetCommits) > curCommitsLen) {
		return true
	}
	if target.SwapCount == cur.SwapCount && len(targetCommits) == curCommitsLen &&
		cur.SwapState == "awaiting_author_verify" &&
		(target.SwapState == "escalated" || target.SwapState == "resolved") {
		return true
	}
	targetLatest := strings.TrimSpace(target.FixCommit)
	return curInTarget && targetLatest != "" && curCommit != targetLatest
}

type swapChainEntry struct {
	row    *teamTaskBoardItem
	active bool
}

func swapVerifyChainInDir(dir string, item *teamTaskBoardItem) []swapChainEntry {
	if item == nil {
		return nil
	}
	if swapLinkedRefID(item) == 0 {
		return []swapChainEntry{{row: item, active: item.DoneAt == "" && item.ReviewAccepted == ""}}
	}
	var openSnap, doneSnap *boardFileSnapshot
	if dir != "" {
		openSnap, _ = loadTeamTaskBoardSnapshot(dir, team.TaskBoardFile)
	}
	itemActive := true
	if openSnap != nil && item.ID > 0 && openSnap.itemByID(item.ID) != nil {
		itemActive = true
	} else if item.DoneAt != "" || item.ReviewAccepted != "" {
		itemActive = false
	}
	chain := []swapChainEntry{{row: item, active: itemActive}}
	seen := map[int]bool{}
	if item.ID > 0 {
		seen[item.ID] = true
	}
	cur := item
	for {
		refID := swapLinkedRefID(cur)
		if refID == 0 || seen[refID] {
			break
		}
		seen[refID] = true
		if openSnap != nil {
			if hit := openSnap.itemByID(refID); hit != nil {
				chain = append(chain, swapChainEntry{row: hit, active: true})
				cur = hit
				continue
			}
		}
		if dir != "" && doneSnap == nil {
			doneSnap, _ = loadTeamTaskBoardSnapshot(dir, team.TaskBoardDoneFile)
		}
		var doneHit *teamTaskBoardItem
		if doneSnap != nil {
			for i := len(doneSnap.items) - 1; i >= 0; i-- {
				cand := doneSnap.items[i]
				if cand.ID == refID && cand.AutoPruned == "" {
					cp := cand
					doneHit = &cp
					break
				}
			}
		}
		if doneHit == nil {
			break
		}
		chain = append(chain, swapChainEntry{row: doneHit, active: false})
		cur = doneHit
	}
	return chain
}

func swapPendingSyncErr(dir string, item *teamTaskBoardItem) error {
	if dir == "" || item == nil {
		return nil
	}
	pendingMap := readPendingStageSwapSyncs(dir)
	if len(pendingMap) == 0 {
		return nil
	}
	for _, entry := range swapVerifyChainInDir(dir, item) {
		row := entry.row
		if row == nil || row.ID <= 0 {
			continue
		}
		pending, ok := pendingMap[row.ID]
		if !ok || pending.SwapState == "" {
			continue
		}
		alreadyApplied := row.SwapState == pending.SwapState &&
			row.SwapCount == pending.SwapCount &&
			strings.TrimSpace(row.FixAuthor) == strings.TrimSpace(pending.FixAuthor) &&
			(strings.TrimSpace(pending.FixCommit) == "" || strings.TrimSpace(row.FixCommit) == strings.TrimSpace(pending.FixCommit))
		if !alreadyApplied {
			return fmt.Errorf("不能放行：#%d 有待同步写板的审改状态（%s），请等待写板一致后再放行", row.ID, pending.SwapState)
		}
	}
	return nil
}

// swapVerifyAuthority resolves the authoritative swap-guarded item across acyclic
// swap_target / review_target links, mirroring board.py resolve_review_fix_item.
func swapVerifyAuthority(e *Engine, item *teamTaskBoardItem) *teamTaskBoardItem {
	if item == nil {
		return nil
	}
	return swapVerifyAuthorityInDir(taskBoardDir(e), item)
}

func swapVerifyAuthorityInDir(dir string, item *teamTaskBoardItem) *teamTaskBoardItem {
	if item == nil {
		return nil
	}
	if swapLinkedRefID(item) == 0 {
		return item
	}
	chain := swapVerifyChainInDir(dir, item)

	type guardedEntry struct {
		idx    int
		row    *teamTaskBoardItem
		active bool
	}
	var guarded []guardedEntry
	for idx, entry := range chain {
		if swapVerifyGuarded(entry.row) {
			guarded = append(guarded, guardedEntry{idx: idx, row: entry.row, active: entry.active})
		}
	}
	if len(guarded) == 0 {
		return item
	}
	if len(guarded) == 1 {
		return guarded[0].row
	}

	bestIdx := guarded[0].idx
	bestRow := guarded[0].row
	for _, g := range guarded {
		if g.active {
			bestIdx = g.idx
			bestRow = g.row
		}
	}
	for _, g := range guarded {
		if g.idx <= bestIdx || g.active {
			continue
		}
		if swapArchivedTargetSupersedes(bestRow, g.row) {
			bestIdx = g.idx
			bestRow = g.row
		}
	}
	return bestRow
}

func swapStripWorkspacePrefix(actor string) string {
	s := strings.TrimSpace(actor)
	if !strings.HasPrefix(s, "工作区") {
		return s
	}
	rest := strings.TrimPrefix(s, "工作区")
	i := 0
	for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
		i++
	}
	rest = strings.TrimSpace(rest[i:])
	if rest == "" {
		return s
	}
	return rest
}

func swapVerifyMatchesActor(e *Engine, a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	if strings.EqualFold(a, b) {
		return true
	}
	sa, sb := swapStripWorkspacePrefix(a), swapStripWorkspacePrefix(b)
	if sa != "" && sb != "" && strings.EqualFold(sa, sb) {
		return true
	}
	if e != nil {
		for _, x := range e.watchEngines() {
			if authorMatchesEngine(a, x) && authorMatchesEngine(b, x) {
				return true
			}
		}
	}
	return false
}

func swapIsHexString(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func swapCommitMatches(a, b string) bool {
	ca := strings.ToLower(strings.TrimSpace(a))
	cb := strings.ToLower(strings.TrimSpace(b))
	if ca == "" || cb == "" {
		return false
	}
	if ca == cb {
		return true
	}
	short, full := ca, cb
	if len(ca) > len(cb) {
		short, full = cb, ca
	}
	return len(short) >= 7 && swapIsHexString(short) && strings.HasPrefix(full, short)
}

// swapVerifyAcceptor resolves acceptance routing for an awaiting_author_verify item.
// The second return value is true whenever the item is in active swap verification;
// in that mode a nil engine means fail-closed (never fall back to dispatcher/lead).
func swapVerifyAcceptor(e *Engine, platform string, item *teamTaskBoardItem) (*Engine, bool) {
	if e == nil || item == nil {
		return nil, false
	}
	auth := swapVerifyAuthority(e, item)
	if !swapVerifyActive(auth) {
		return nil, false
	}
	reviewer := strings.TrimSpace(auth.Reviewer)
	if reviewer == "" || swapVerifyMatchesActor(e, reviewer, auth.FixAuthor) {
		return nil, true
	}
	for _, x := range e.watchEngines() {
		if x == nil || x.timerScheduler == nil || x.lookupReadyPlatform(platform) == nil {
			continue
		}
		if authorMatchesEngine(reviewer, x) && !authorMatchesEngine(auth.FixAuthor, x) {
			return x, true
		}
	}
	return nil, true
}

// checkSwapVerifyOwner confirms that owner is allowed to hold/review item under swap rules.
func checkSwapVerifyOwner(owner *Engine, item *teamTaskBoardItem) error {
	if owner == nil || item == nil {
		return nil
	}
	if err := swapPendingSyncErr(taskBoardDir(owner), item); err != nil {
		return err
	}
	auth := swapVerifyAuthority(owner, item)
	if !swapVerifyGuarded(auth) {
		return nil
	}
	if swapVerifyMatchesActor(owner, owner.name, auth.FixAuthor) {
		return fmt.Errorf("不能自审放行：%s 是复审修复提交作者", auth.FixAuthor)
	}
	if auth.SwapState == "escalated" {
		return fmt.Errorf("#%d 当前处于 escalated 状态，需先解除升级拍板", auth.ID)
	}
	if auth.SwapState == "awaiting_author_verify" {
		reg := strings.TrimSpace(auth.Reviewer)
		if reg == "" || swapVerifyMatchesActor(owner, reg, auth.FixAuthor) {
			return fmt.Errorf("#%d 处于 awaiting_author_verify 但缺少有效的登记核验人", auth.ID)
		}
		if !swapVerifyMatchesActor(owner, owner.name, reg) {
			return fmt.Errorf("仅登记核验人 %s 可核验放行 #%d", reg, auth.ID)
		}
	}
	return nil
}

// checkSwapVerifyPass enforces anti-self-review, registered-verifier ownership,
// pending-sync blocking, escalated blocking, and fix_commit consistency on every pass path.
func checkSwapVerifyPass(owner *Engine, rec *pendingReport, board int, by, fixCommit string) error {
	if owner == nil {
		return nil
	}
	item := owner.boardItemByID(board)
	if err := swapPendingSyncErr(taskBoardDir(owner), item); err != nil {
		return err
	}
	auth := swapVerifyAuthority(owner, item)
	if !swapVerifyGuarded(auth) {
		return nil
	}
	actor := strings.TrimSpace(by)
	if swapVerifyMatchesActor(owner, actor, auth.FixAuthor) {
		return fmt.Errorf("不能自审放行：%s 是本次复审修复提交作者，不得自审通过自己的修复提交", auth.FixAuthor)
	}
	if auth.SwapState == "escalated" {
		return fmt.Errorf("#%d 当前处于 escalated 状态，需先解除升级拍板后再放行", auth.ID)
	}
	if auth.SwapState == "awaiting_author_verify" {
		reg := strings.TrimSpace(auth.Reviewer)
		if reg == "" || swapVerifyMatchesActor(owner, reg, auth.FixAuthor) {
			return fmt.Errorf("#%d 处于 awaiting_author_verify 但登记核验人缺失或与修复作者冲突，禁止放行", auth.ID)
		}
		if actor == "" || !swapVerifyMatchesActor(owner, actor, reg) {
			return fmt.Errorf("仅登记核验人 %s 可核验并放行 #%d 的复审修复增量，%s 无权代放", reg, auth.ID, actor)
		}
		boardCommit := strings.TrimSpace(auth.FixCommit)
		heldCommit := ""
		if rec != nil {
			heldCommit = strings.TrimSpace(rec.SwapFixCommit)
			if heldCommit == "" && rec.Closure != nil {
				heldCommit = strings.TrimSpace(rec.Closure.SwapFixCommit)
			}
		}
		if heldCommit != "" && (boardCommit == "" || !swapCommitMatches(heldCommit, boardCommit)) {
			return fmt.Errorf("登记修复提交已变更（交回 %s，当前板 %s），请重新核验最新增量后再放行", heldCommit, boardCommit)
		}
		if reqCommit := strings.TrimSpace(fixCommit); reqCommit != "" {
			expected := firstNonEmpty(heldCommit, boardCommit)
			if expected == "" || !swapCommitMatches(reqCommit, expected) {
				return fmt.Errorf("核验提交号 %s 与登记修复提交 %s 不符，禁止放行", reqCommit, expected)
			}
		}
		return nil
	}
	if reqCommit := strings.TrimSpace(fixCommit); reqCommit != "" {
		boardCommit := strings.TrimSpace(auth.FixCommit)
		if boardCommit != "" && !swapCommitMatches(reqCommit, boardCommit) {
			return fmt.Errorf("核验提交号 %s 与登记修复提交 %s 不符，禁止放行", reqCommit, boardCommit)
		}
	}
	return nil
}

func swapVerifyPromptNote(auth *teamTaskBoardItem) string {
	if !swapVerifyActive(auth) {
		return ""
	}
	commit := strings.TrimSpace(auth.FixCommit)
	commitPart := ""
	if commit != "" {
		commitPart = fmt.Sprintf("（登记提交：%s，放行时可附 --fix-commit %s）", commit, commit)
	}
	return fmt.Sprintf("\n（身份互换增量核验：修复作者为 %s，你是登记核验人 %s%s；仅由你按正式流程核验增量后放行或退回。）\n",
		strings.TrimSpace(auth.FixAuthor), strings.TrimSpace(auth.Reviewer), commitPart)
}

func swapFixCommitArgs(rec *pendingReport) []string {
	if rec == nil {
		return nil
	}
	sha := strings.TrimSpace(rec.SwapFixCommit)
	if sha == "" && rec.Closure != nil {
		sha = strings.TrimSpace(rec.Closure.SwapFixCommit)
	}
	if sha == "" {
		return nil
	}
	return []string{"--fix-commit", sha}
}

// swapItemInDir looks up a board item by ID across active board.jsonl first,
// falling back to non-auto-pruned entries in board-done.jsonl.
func swapItemInDir(dir string, id int) *teamTaskBoardItem {
	if dir == "" || id <= 0 {
		return nil
	}
	if openSnap, err := loadTeamTaskBoardSnapshot(dir, team.TaskBoardFile); err == nil && openSnap != nil {
		if hit := openSnap.itemByID(id); hit != nil {
			return hit
		}
	}
	if doneSnap, err := loadTeamTaskBoardSnapshot(dir, team.TaskBoardDoneFile); err == nil && doneSnap != nil {
		for i := len(doneSnap.items) - 1; i >= 0; i-- {
			cand := doneSnap.items[i]
			if cand.ID == id && cand.AutoPruned == "" {
				cp := cand
				return &cp
			}
		}
	}
	return nil
}

// swapReceiptMatchesDir validates a goalReceipt's swap binding against the
// authoritative swap item resolved from receipt.SwapBoard (or item itself).
func swapReceiptMatchesDir(dir string, item *teamTaskBoardItem, receipt *goalReceipt) bool {
	if item == nil || receipt == nil {
		return false
	}
	swapItem := item
	if receipt.SwapBoard > 0 && receipt.SwapBoard != item.ID {
		swapItem = swapItemInDir(dir, receipt.SwapBoard)
		if swapItem == nil {
			return false
		}
	}
	if swapPendingSyncErr(dir, swapItem) != nil {
		return false
	}
	auth := swapVerifyAuthorityInDir(dir, swapItem)
	if receipt.SwapBoard > 0 || receipt.SwapFixCommit != "" || receipt.SwapCount > 0 {
		if auth == nil || auth.SwapState == "escalated" {
			return false
		}
		if receipt.SwapFixCommit != "" && !swapCommitMatches(receipt.SwapFixCommit, auth.FixCommit) {
			return false
		}
		if receipt.SwapCount > 0 && auth.SwapCount != receipt.SwapCount {
			return false
		}
		return true
	}
	if auth != nil {
		if auth.SwapState == "escalated" {
			return false
		}
		if swapVerifyActive(auth) && (strings.TrimSpace(auth.FixCommit) != "" || auth.SwapCount > 0) {
			return false
		}
	}
	return true
}

// retireRehomedReport marks the old engine's copy retired without wiping
// heldReportImages, which remain associated with the same key on the target engine.
func retireRehomedReport(from *Engine, key, targetName string) {
	if from == nil {
		return
	}
	var oldJobID string
	from.teamExit.mu.Lock()
	if rec := from.loadReportsLocked()[key]; rec != nil && rec.Held && !rec.delivered() && !rec.sending {
		oldJobID = rec.JobID
		rec.Rehomed = true
		rec.Verdict = "转交登记核验人：" + targetName
		rec.DeliveredAt = time.Now()
		_ = from.saveReportsLocked()
	}
	from.teamExit.mu.Unlock()
	if oldJobID != "" && from.timerScheduler != nil {
		_ = from.timerScheduler.RemoveJob(oldJobID)
	}
}

// swapVerifyPassActor returns the passer identity to validate against swap
// verification rules. Active awaiting_author_verify items require an explicit
// verified passer identity and never substitute the engine's own name.
func swapVerifyPassActor(e *Engine, item *teamTaskBoardItem, explicitBy string) string {
	actor := strings.TrimSpace(explicitBy)
	if swapVerifyActive(swapVerifyAuthority(e, item)) {
		return actor
	}
	if actor != "" || e == nil {
		return actor
	}
	return strings.TrimSpace(e.name)
}

func heldReportByKey(e *Engine, key string) *pendingReport {
	if e == nil || key == "" {
		return nil
	}
	e.teamExit.mu.Lock()
	defer e.teamExit.mu.Unlock()
	rec := e.loadReportsLocked()[key]
	if rec == nil || !rec.Held || rec.delivered() {
		return nil
	}
	cp := *rec
	return &cp
}

func sameSwapHeldReport(existing *pendingReport, report pendingReport, auth *teamTaskBoardItem) bool {
	if existing == nil || existing.Key != report.Key || existing.Board != report.Board ||
		existing.HeldBound != report.HeldBound || (existing.Closure != nil) != (report.Closure != nil) {
		return false
	}
	if strings.TrimSpace(existing.SwapFixCommit) != "" {
		if auth != nil && strings.TrimSpace(auth.FixCommit) != "" && !swapCommitMatches(existing.SwapFixCommit, auth.FixCommit) {
			return false
		}
		if strings.TrimSpace(report.SwapFixCommit) != "" && !swapCommitMatches(existing.SwapFixCommit, report.SwapFixCommit) {
			return false
		}
	}
	return true
}

func heldClosureForBoard(engines []*Engine, board int) (*Engine, *pendingReport) {
	if board <= 0 {
		return nil, nil
	}
	var bestOwner *Engine
	var best *pendingReport
	for _, e := range engines {
		if e == nil {
			continue
		}
		for _, cand := range e.heldReportsFor(board) {
			if cand.Closure != nil && (best == nil || cand.CreatedAt.After(best.CreatedAt)) {
				cp := cand
				bestOwner, best = e, &cp
			}
		}
	}
	return bestOwner, best
}

// swapClosureConflictErr blocks non-closure pass or non-closure transfer when
// any engine already holds a closure-gated pending report for the same board item.
func swapClosureConflictErr(engines []*Engine, board int, rec *pendingReport) error {
	if rec != nil && rec.Closure != nil {
		return nil
	}
	holder, cl := heldClosureForBoard(engines, board)
	if cl == nil {
		return nil
	}
	return fmt.Errorf("#%d 在 %s 上已有闭环待验记录，请带 --closure 走独立验收放行", board, holder.name)
}

// rehomeSwapHeldReportForPass synchronously transfers an un-rehomed non-closure
// swap report from a non-reviewer engine to the registered verifier engine
// immediately before pass delivery and board closure, without queueing a
// redundant wake job. Fails closed while leaving the source copy untouched if
// the registered verifier engine is unavailable, holds a conflicting closure
// record, or persistence fails.
func rehomeSwapHeldReportForPass(from *Engine, report pendingReport) (*Engine, *pendingReport, error) {
	if from == nil || !report.Held || report.delivered() || report.Board <= 0 {
		return nil, nil, fmt.Errorf("待验汇报状态无效，无法转交核验归属")
	}
	item := from.boardItemByID(report.Board)
	if item == nil {
		return nil, nil, fmt.Errorf("#%d 不在任务板上，无法转交核验归属", report.Board)
	}
	auth := swapVerifyAuthority(from, item)
	if !swapVerifyActive(auth) {
		return nil, nil, checkSwapVerifyOwner(from, item)
	}
	target, active := swapVerifyAcceptor(from, report.Platform, item)
	if !active || target == nil || target == from {
		return nil, nil, fmt.Errorf("#%d 的登记核验人当前离线或不可用，无法转交核验归属，保留待验", auth.ID)
	}
	if err := checkSwapVerifyOwner(target, item); err != nil {
		return nil, nil, err
	}
	if err := swapClosureConflictErr(append([]*Engine{target, from}, from.watchEngines()...), report.Board, &report); err != nil {
		return nil, nil, err
	}
	if existing := heldReportByKey(target, report.Key); existing != nil {
		if !sameSwapHeldReport(existing, report, auth) {
			return nil, nil, fmt.Errorf("#%d 在登记核验人 %s 上存在不匹配的同名待验记录，保留待验", report.Board, target.name)
		}
		retireRehomedReport(from, report.Key, target.name)
		return target, existing, nil
	}

	moved := report
	moved.sending = false
	moved.Rehomed = false
	moved.LastError = ""
	moved.ReviewRetryAt = time.Time{}
	moved.JobID = ""
	moved.Exception = ""
	if strings.TrimSpace(moved.SwapFixCommit) == "" {
		moved.SwapFixCommit = strings.TrimSpace(auth.FixCommit)
	}
	ok, err := target.rememberReportErr(&moved)
	if err != nil {
		return nil, nil, fmt.Errorf("转交待验汇报到登记核验人 %s 失败：%w", target.name, err)
	}
	if !ok {
		if existing := heldReportByKey(target, report.Key); sameSwapHeldReport(existing, report, auth) {
			retireRehomedReport(from, report.Key, target.name)
			return target, existing, nil
		}
		return nil, nil, fmt.Errorf("转交待验汇报到登记核验人 %s 被去重拒绝，保留待验", target.name)
	}
	retireRehomedReport(from, report.Key, target.name)
	slog.Info("swap verify: synchronously re-homed held report for pass",
		"board", report.Board, "from", from.name, "to", target.name, "fix_commit", moved.SwapFixCommit)
	cp := moved
	return target, &cp, nil
}

// rehomeSwapHeldReport transfers an awaiting_author_verify held report from a
// non-reviewer engine (e.g. fix_author/dispatcher) to the registered reviewer
// engine and schedules the reviewer's acceptance turn. Returns true when this
// helper took over handling for the current recovery iteration.
func rehomeSwapHeldReport(from *Engine, report pendingReport, onlyFailed bool) bool {
	if from == nil || !report.Held || report.delivered() || report.Board <= 0 {
		return false
	}
	if v, ok := taskVerdictSince(from.dataDir, report.Board, report.CreatedAt); ok && v.Action == "reject" &&
		taskVerdictCoversReport(append([]*Engine{from}, from.watchEngines()...), v, &report) {
		return false
	}
	item := from.boardItemByID(report.Board)
	if item == nil {
		return false
	}
	auth := swapVerifyAuthority(from, item)
	if !swapVerifyActive(auth) {
		return false
	}
	target, active := swapVerifyAcceptor(from, report.Platform, item)
	if !active {
		return false
	}
	if target == nil {
		// Registered reviewer is offline, missing, or conflicts with fix_author:
		// never fall back to fix_author or unchecked delivery.
		if checkSwapVerifyOwner(from, item) != nil {
			if report.Exception == "" {
				reportAcceptanceException(from, report.Key, "acceptance_unavailable")
			}
			return true
		}
		return false
	}
	if target == from {
		return false
	}
	if err := swapClosureConflictErr(append([]*Engine{target, from}, from.watchEngines()...), report.Board, &report); err != nil {
		slog.Warn("swap verify: skip re-homing non-closure report onto reviewer holding closure record",
			"board", report.Board, "from", from.name, "to", target.name, "error", err)
		return true
	}
	if existing := heldReportByKey(target, report.Key); existing != nil {
		if sameSwapHeldReport(existing, report, auth) {
			retireRehomedReport(from, report.Key, target.name)
		}
		return true
	}

	moved := report
	moved.sending = false
	moved.Rehomed = false
	moved.LastError = ""
	moved.ReviewRetryAt = time.Time{}
	if strings.TrimSpace(moved.SwapFixCommit) == "" {
		moved.SwapFixCommit = strings.TrimSpace(auth.FixCommit)
	}
	if moved.Closure != nil {
		cl := *moved.Closure
		if cl.SwapBoard == 0 {
			cl.SwapBoard = report.Board
		}
		if strings.TrimSpace(cl.SwapFixCommit) == "" {
			cl.SwapFixCommit = strings.TrimSpace(auth.FixCommit)
		}
		if cl.SwapCount == 0 {
			cl.SwapCount = auth.SwapCount
		}
		moved.Closure = &cl
		moved.JobID = GenerateTimerID()
		// Seed acceptance_unavailable so recoverGoalReview schedules a fresh
		// independent turn immediately without recording a spurious timeout.
		moved.Exception = "acceptance_unavailable"
	} else {
		moved.JobID = ""
		moved.Exception = ""
	}

	ok, err := target.rememberReportErr(&moved)
	if err != nil {
		slog.Warn("swap verify: cannot persist re-homed report on registered reviewer",
			"board", report.Board, "from", from.name, "to", target.name, "error", err)
		return true
	}
	if !ok {
		if sameSwapHeldReport(heldReportByKey(target, report.Key), report, auth) {
			retireRehomedReport(from, report.Key, target.name)
		}
		return true
	}

	retireRehomedReport(from, report.Key, target.name)
	slog.Info("swap verify: re-homed held report to registered reviewer",
		"board", report.Board, "from", from.name, "to", target.name, "fix_commit", moved.SwapFixCommit)

	if moved.Closure != nil {
		recoverGoalReview(target, moved, false)
		return true
	}

	if target.timerScheduler != nil {
		silent := true
		job := &TimerJob{
			ID:          GenerateTimerID(),
			Project:     target.name,
			SessionKey:  moved.Platform + ":" + moved.Chat,
			ScheduledAt: time.Now(),
			CreatedAt:   time.Now(),
			Silent:      &silent,
			ReplyBoard:  moved.Board,
			ReportID:    moved.Key,
			Prompt:      thinAcceptPrompt(from.dataDir, channelLabel(moved.Platform, moved.Workspace), moved.Bot, moved.Body, moved.ReviewCheck, item, goalOfStep(target, moved.Board), moved.Waiting, false) + swapVerifyPromptNote(auth) + passNextLine(target, moved.Platform, item, &moved),
			Description: fmt.Sprintf("身份互换增量核验 #%d", moved.Board),
		}
		job.Model = target.tiers.acceptModel(target.agent, item, moved.WorkModel)
		if refGated(item) {
			job.Prompt += refLeadPrompt(moved.Board)
		}
		if err := target.timerScheduler.addJob(job, false); err != nil {
			slog.Warn("swap verify: waking registered reviewer failed", "board", moved.Board, "to", target.name, "error", err)
			reportAcceptanceException(target, moved.Key, "acceptance_unavailable")
		} else {
			target.teamExit.mu.Lock()
			if cur := target.loadReportsLocked()[moved.Key]; cur != nil {
				cur.JobID = job.ID
				_ = target.saveReportsLocked()
			}
			target.teamExit.mu.Unlock()
		}
	}
	return true
}
