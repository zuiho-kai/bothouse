package core

import (
	"crypto/sha256"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// SetTaskReviewAfter configures the existing stuck threshold for handback verification.
func (e *Engine) SetTaskReviewAfter(after time.Duration) { e.teamReviewAfter.Store(int64(after)) }

func (e *Engine) taskReviewAfter() time.Duration {
	if after := time.Duration(e.teamReviewAfter.Load()); after > 0 {
		return after
	}
	return watchCheckAfter() // 来源：#72 沿用团队看门周期，显式配置仍优先。
}

func taskReviewOverdue(it teamTaskBoardItem, now time.Time) bool {
	after := it.reviewAfter
	if after <= 0 {
		after = watchCheckAfter()
	}
	return !it.ReturnedAt.IsZero() && !now.Before(it.ReturnedAt.Add(after))
}

func taskReviewNote(it teamTaskBoardItem, now time.Time) string {
	who := it.reviewerName
	if who == "" {
		who = it.Reviewer
	}
	if who == "" {
		who = "派活人"
	}
	if it.Deployed != nil {
		return "待上线验收 · 等" + boardLabel(who)
	}
	if it.PRMerge != nil {
		return "PR已合并 · 待收口 · 等" + boardLabel(who)
	}
	if taskReviewOverdue(it, now) {
		return "没人验收 · 等" + boardLabel(who)
	}
	return "已交回待核对 · 等" + boardLabel(who)
}

func (e *Engine) taskReviewerInfo(project string) (string, time.Duration) {
	for _, x := range e.watchEngines() {
		if x.name == project {
			return x.DisplayName(), x.taskReviewAfter()
		}
	}
	return project, e.taskReviewAfter()
}

// applyRelayBoardReturn consumes dispatch metadata, never a board number in a
// worker's response. The caller serializes task revision changes while applying it.
func (e *Engine) applyRelayBoardReturn(task *Task, request string, receipt taskRelayRecord, board int, bound string, revision int, now time.Time) {
	if e.team == nil || task == nil || task.Agent != e.name || request == "" || bound == "" ||
		revision != task.RevisionNo() || receipt.Status != "done" || receipt.Error != "" ||
		task.State == TaskStateCompleted || task.State == TaskStateCancelled ||
		(task.AssignedProject != "" && task.AssignedProject != e.name) {
		return
	}
	if err := e.CheckTaskAuthorization(task, "task.dispatch"); err != nil {
		return
	}
	chat := task.SessionKey
	if parent, ok := e.WorkspaceParent(chat); ok {
		chat = parent
	}
	for _, it := range readTeamTaskBoard(e.team.dir) {
		if it.ID != board || it.Bound != bound || it.Chat == "" || teamChatKey(it.Chat) != teamChatKey(chat) ||
			it.Paused != "" || it.Backlog != "" || (it.Dispatcher != e.name && !e.isTeamLead()) {
			continue
		}
		matched := false
		for _, path := range receipt.HandoffRefs {
			matched = matched || (it.Where != "" && path == it.Where)
		}
		if !matched {
			continue
		}
		key := sha256.Sum256([]byte(fmt.Sprintf("%q/%d/%q", task.ID, revision, request)))
		receiptID := fmt.Sprintf("relay-%x", key)
		for _, consumed := range it.RelayReturns {
			if consumed == receiptID {
				return
			}
		}
		if out, err := e.runLeadScript(it.Chat, "board", "returned", strconv.Itoa(it.ID), e.name, now.UTC().Format(time.RFC3339Nano), bound, receiptID); err != nil {
			slog.Warn("task review: relay return failed", "board", it.ID, "error", err, "output", string(out))
		}
		return
	}
}

// Consume committed dispatch links on the existing watch cycle, including after
// restart. Keep revision changes serialized until the board's atomic write has
// checked the captured generation; a snapshot alone would admit stale rework.
func (e *Engine) reconcileRelayBoardReturns(now time.Time) {
	p := e.publicProgress
	if p == nil || e.team == nil {
		return
	}
	p.transitionMu.Lock()
	defer p.transitionMu.Unlock()
	p.mu.Lock()
	runs := make([]*publicRun, 0, len(p.records))
	for _, r := range p.records {
		runs = append(runs, r)
	}
	p.mu.Unlock()
	for _, r := range runs {
		r.mu.Lock()
		for request, receipt := range r.record.Relays {
			if receipt.Status != "done" {
				continue
			}
			for _, ref := range receipt.BoardRefs {
				e.applyRelayBoardReturn(r.record.Task, request, receipt, ref.Board, ref.Bound, ref.Revision, now)
			}
		}
		r.mu.Unlock()
	}
}

// taskReviewRef ties a persisted timer to one handback. Rework creates a new ReturnedAt;
// an accepted or rejected task invalidates already queued reminders before they run.
type taskReviewRef struct {
	Paused     string          `json:"paused,omitempty"`
	Board      int             `json:"board"`
	ReturnedAt time.Time       `json:"returned_at"`
	Stage      string          `json:"stage,omitempty"`
	Items      []taskReviewRef `json:"items,omitempty"`
	Hour       time.Time       `json:"hour,omitempty"`
	// Tier the verification was queued for ("complex" or "" = simple). After board tier
	// escalates, a queued simple review no longer applies (taskReviewPending).
	Tier      string `json:"tier,omitempty"`
	SwapState string `json:"swap_state,omitempty"`
	SwapCount int    `json:"swap_count,omitempty"`
}

func (e *Engine) taskReviewPending(ref *taskReviewRef) bool {
	if e.team == nil {
		return false
	}
	for _, it := range readTeamTaskBoard(e.team.dir) {
		if it.ID == ref.Board && ref.Paused != "" {
			return it.Paused != "" && taskPauseKey(it) == ref.Paused
		}
		if it.ID == ref.Board {
			res := resolveTaskReviewSwapAuthority(e.team.dir, it)
			auth := res.item
			if it.Paused == "" && it.ReviewRejected == "" && auth.SwapState != "escalated" &&
				!hasPendingStageSwapSyncInChain(e.team.dir, res.chainIDs) &&
				it.ReturnedAt.Equal(ref.ReturnedAt) && taskReviewTier(it) == ref.Tier &&
				auth.SwapState == ref.SwapState && auth.SwapCount == ref.SwapCount {
				return true
			}
			return false
		}
	}
	return false
}

// reconcileTaskReviews shares the workspace watcher and durable timer receipts. Each scan
// chooses one due stage; hourly summaries aggregate by dispatcher and chat.
func (w *handoffWatch) reconcileTaskReviews(now time.Time, roundup bool) {
	e := w.e
	if e.team == nil {
		return
	}
	for _, source := range w.engines() {
		source.reconcileRelayBoardReturns(now)
	}
	// Source: #72 checks merged, explicitly no-deploy work on the existing hourly roundup; #134 ③
	// adds deploy bindings (merged → 等发布) and items waiting on a release (deployed → 待上线验收).
	if roundup && e.isTeamLead() {
		for _, it := range readTeamTaskBoard(e.team.dir) {
			if it.PRBinding != nil && it.PRBinding.Bound == it.Bound && it.PRMerge == nil && it.Paused == "" && it.Backlog == "" {
				if out, err := e.runLeadScript(it.Chat, "board", "merged"); err != nil {
					slog.Warn("task review: merged PR reconciliation failed", "error", err, "output", string(out))
				}
				break
			}
		}
	}
	if roundup && e.isTeamLead() {
		e.markDeployed()
	}
	type group struct {
		reviewer *Engine
		chat     string
		refs     []taskReviewRef
	}
	groups := map[string]*group{}
	load := map[string]int{} // reviews handed to each role in this scan: spread a batch of handbacks
	boardItems := readTeamTaskBoard(e.team.dir)
	if len(w.closeRetry) > 0 {
		openIDs := make(map[int]struct{}, len(boardItems))
		for _, it := range boardItems {
			openIDs[it.ID] = struct{}{}
		}
		for id := range w.closeRetry {
			if _, ok := openIDs[id]; !ok {
				delete(w.closeRetry, id)
			}
		}
	}
	for _, it := range boardItems {
		// A paused item waits for its owner's resume: no hourly reminder, no wake-up
		// (user 11-07 「隔壁这在跑啥」: paused #15/#20 left a card every hour).
		if it.Paused != "" {
			continue
		}
		if it.ReturnedAt.IsZero() || it.Chat == "" {
			// Only a delivered-report receipt proves a legacy handback. Release alone does not.
			if it.Chat != "" && it.ReviewRejected == "" && it.Paused == "" && it.Backlog == "" {
				e.teamExit.mu.Lock()
				at := e.readExitReported()[strconv.Itoa(it.ID)]
				e.teamExit.mu.Unlock()
				bound, _ := time.Parse(time.RFC3339Nano, it.Bound)
				if !at.IsZero() && !at.Before(bound) {
					reviewer := it.Dispatcher
					if reviewer == "" {
						reviewer = e.name
					}
					if out, err := e.runLeadScript(it.Chat, "board", "returned", strconv.Itoa(it.ID), reviewer, at.Format(time.RFC3339Nano)); err != nil {
						slog.Warn("task review: recover delivered handback failed", "board", it.ID, "error", err, "output", string(out))
					}
				}
			}
			continue
		}
		if teamReviewDisabled.Load() {
			// Verification off: a delivered handback closes as done, no reviewer is woken. Delivered
			// means its report reached the chat channel for this handoff: a report still held for
			// the lead, or one the lead sent back for rework, is not done.
			if it.ReviewRejected == "" && e.isTeamLead() && e.handbackPosted(it) {
				w.tryAutoCloseHandback(e, it, now)
			}
			continue
		}
		auth := resolveTaskReviewSwapItem(e.team.dir, it)
		unavailable := true
		for _, x := range w.engines() {
			if x.name == auth.Reviewer && x.timerScheduler != nil {
				unavailable = false
				break
			}
		}
		reviewer, fresh := w.pickTaskReviewer(it, load, now)
		if reviewer == nil {
			continue
		} // board keeps its owner; next scan retries when a role is free of cooldown.
		load[reviewer.name]++
		it.reviewAfter = reviewer.taskReviewAfter()
		stage := "returned"
		if taskReviewOverdue(it, now) {
			stage = "overdue"
		}
		if unavailable && auth.Reviewer != "" {
			stage = "unavailable"
		}
		id := taskReviewJobID(e.team.dir, auth, reviewer.name, stage)
		ref := taskReviewRef{Board: it.ID, ReturnedAt: it.ReturnedAt, Stage: stage, Tier: taskReviewTier(it), SwapState: auth.SwapState, SwapCount: auth.SwapCount}
		prior := reviewer.timerScheduler.store.Get(id)
		if prior == nil {
			reviewer.queueTaskReviewIn(id, it.Chat, &ref, now, fresh, taskReviewModelFor(it, reviewer))
		} else if roundup && prior.Fired && prior.ScheduledAt.Before(now.Truncate(teamWorkspaceReconcileEvery)) {
			key := reviewer.name + "/" + it.Chat
			g := groups[key]
			if g == nil {
				g = &group{reviewer: reviewer, chat: it.Chat}
				groups[key] = g
			}
			g.refs = append(g.refs, ref)
		}
	}
	for key, g := range groups {
		hour := now.Truncate(teamWorkspaceReconcileEvery)
		sum := sha256.Sum256([]byte(e.team.dir + "/" + key + "/roundup/" + hour.UTC().Format(time.RFC3339)))
		g.reviewer.queueTaskReview(fmt.Sprintf("review-%x", sum), g.chat, &taskReviewRef{Items: g.refs, Stage: "roundup", Hour: hour}, now)
	}
}

// handbackPosted: board item it's [report] reached the chat channel for its current handoff (after
// its bind; an item without a bind time: within exitReportedKeep).
func (e *Engine) handbackPosted(it teamTaskBoardItem) bool {
	if it.Bound == "" {
		return e.exitReportedBefore(it.ID)
	}
	return e.exitReportedSinceBound(it.ID, it.Bound)
}

const (
	taskReviewCloseBaseBackoff = time.Minute
	taskReviewCloseMaxBackoff  = 16 * time.Minute
	taskReviewCloseMaxAttempts = 5
)

type taskReviewCloseState struct {
	bound      string
	returnedAt time.Time
	attempts   int
	nextRetry  time.Time
	tripped    bool
	alerted    bool
}

// taskReviewAutoCloseBlockedReason mirrors board.py's closure preconditions so
// auto-close under teamReviewDisabled never repeatedly forks `board done` when
// closure requirements (milestones, pending steps, or independent closure proof
// on protected items) are not satisfied.
func taskReviewAutoCloseBlockedReason(dir string, it teamTaskBoardItem) string {
	if it.Milestones != nil {
		allEvidenced := true
		for _, m := range it.Milestones.Items {
			if strings.TrimSpace(m.Evidence) == "" {
				allEvidenced = false
				break
			}
		}
		if it.Milestones.Achieved != len(it.Milestones.Items) || (strings.TrimSpace(it.Milestones.ConfirmedBy) == "" && !allEvidenced) {
			return "目标里程碑尚未全部核实达标"
		}
	}
	if it.StepPending {
		return "排队步骤尚未执行"
	}
	if !protectedGoal(&it) {
		return ""
	}
	if goalBlocked(&it) {
		return "任务处于暂停、等待或已退回状态"
	}
	if len(it.DependsOn) > 0 && !boardDepsClosed(it.DependsOn, closedBoardIDs(dir), it.ID) {
		return "前置任务尚未全部完成"
	}
	if !finalGoalReady(dir, &it) {
		return fmt.Sprintf("缺少有效的异模型终验凭据（closures/%d.json）", it.ID)
	}
	return ""
}

func (w *handoffWatch) tryAutoCloseHandback(e *Engine, it teamTaskBoardItem, now time.Time) {
	if w.closeRetry == nil {
		w.closeRetry = map[int]*taskReviewCloseState{}
	}
	st := w.closeRetry[it.ID]
	if st == nil || st.bound != it.Bound || !st.returnedAt.Equal(it.ReturnedAt) {
		st = &taskReviewCloseState{bound: it.Bound, returnedAt: it.ReturnedAt}
		w.closeRetry[it.ID] = st
	}
	if reason := taskReviewAutoCloseBlockedReason(e.team.dir, it); reason != "" {
		if !st.alerted {
			slog.Warn("task review: auto-close blocked by closure preconditions", "board", it.ID, "reason", reason)
			leadAutowake(e, it.Chat,
				fmt.Sprintf("自动收口受阻 #%d", it.ID),
				fmt.Sprintf("自动验收关闭状态下无法直接收口任务 #%d：%s。请核实后补齐终验凭据或手动收口。", it.ID, reason),
				it.ID,
			)
			st.alerted = true
		}
		return
	}
	if st.tripped || (!st.nextRetry.IsZero() && now.Before(st.nextRetry)) {
		return
	}
	out, err := e.runLeadScript(it.Chat, "board", "done", strconv.Itoa(it.ID), "0", "交回即完成（自动验收已关）")
	if err == nil {
		delete(w.closeRetry, it.ID)
		return
	}
	st.attempts++
	if st.attempts >= taskReviewCloseMaxAttempts {
		st.tripped = true
		slog.Warn("task review: close handback circuit-broken", "board", it.ID, "attempts", st.attempts, "error", err, "output", string(out))
		if !st.alerted {
			leadAutowake(e, it.Chat,
				fmt.Sprintf("自动收口连续失败已熔断 #%d", it.ID),
				fmt.Sprintf("任务 #%d 连续 %d 次自动关闭失败，已停止自动重试。最后错误：%s。请核实后手动处理。", it.ID, st.attempts, strings.TrimSpace(string(out))),
				it.ID,
			)
			st.alerted = true
		}
		return
	}
	delay := taskReviewCloseBaseBackoff << (st.attempts - 1)
	if delay > taskReviewCloseMaxBackoff {
		delay = taskReviewCloseMaxBackoff
	}
	st.nextRetry = now.Add(delay)
	slog.Warn("task review: close handback failed", "board", it.ID, "attempt", st.attempts, "next_retry_in", delay, "error", err, "output", string(out))
}

// teamReviewDisabled: [team_review] disabled = true closes handbacks without a verifier.
var teamReviewDisabled atomic.Bool

// SetTeamReviewDisabled turns automatic handback verification off (bridge-wide).
func SetTeamReviewDisabled(off bool) { teamReviewDisabled.Store(off) }

// teamReviewTiers: the role preferred for each review tier, from [team_review] (bridge-wide,
// updated live from the settings page).
var teamReviewTiers atomic.Pointer[[2]string]

// SetTeamReviewTiers sets the role (project name) that verifies simple and complex handbacks;
// "" leaves that tier to the usual pick.
func SetTeamReviewTiers(simple, complex string) {
	teamReviewTiers.Store(&[2]string{strings.TrimSpace(simple), strings.TrimSpace(complex)})
}

// teamReviewModels: the model each tier's role reviews on, from [team_review] simple_model /
// complex_model ("" = the role's own model).
var teamReviewModels atomic.Pointer[[2]string]

// SetTeamReviewModels sets the model ID the simple and complex tier roles review on (user
// 2026-11-04 13:20「DSH 设置简单/复杂档可直接选模型」); "" keeps the role's own model.
func SetTeamReviewModels(simple, complex string) {
	teamReviewModels.Store(&[2]string{strings.TrimSpace(simple), strings.TrimSpace(complex)})
}

func taskReviewComplex(it teamTaskBoardItem) bool {
	return strings.EqualFold(strings.TrimSpace(it.ReviewTier), "complex") || strings.TrimSpace(it.ReviewTier) == "复杂"
}

// taskReviewTier: "complex" for an escalated handback, "" for the default simple tier.
func taskReviewTier(it teamTaskBoardItem) string {
	if taskReviewComplex(it) {
		return "complex"
	}
	return ""
}

// taskReviewTierRole: the configured role for the item's tier ("" = none).
func taskReviewTierRole(it teamTaskBoardItem) string {
	t := teamReviewTiers.Load()
	if t == nil {
		return ""
	}
	if taskReviewComplex(it) {
		return t[1]
	}
	return t[0]
}

// taskReviewStages: every stage a handback's verification job can have, for finding the job
// already queued for it (taskReviewJobID).
var taskReviewStages = []string{"returned", "overdue", "unavailable"}

func taskReviewJobID(dir string, it teamTaskBoardItem, reviewer, stage string) string {
	key := fmt.Sprintf("%s/%d/%s/%s/%s", dir, it.ID, it.ReturnedAt.Format(time.RFC3339Nano), reviewer, stage)
	if taskReviewComplex(it) {
		key += "/complex" // an escalated handback is a new verification, not the simple one again
	}
	if it.SwapState != "" || it.SwapCount > 0 {
		key += fmt.Sprintf("/swap:%s:%d", it.SwapState, it.SwapCount)
	}
	sum := sha256.Sum256([]byte(key))
	return fmt.Sprintf("review-%x", sum)
}

func hasTaskReviewSwapGuard(it teamTaskBoardItem) bool {
	return strings.TrimSpace(it.FixAuthor) != "" || strings.TrimSpace(it.SwapState) != "" || it.SwapCount > 0
}

type taskReviewSwapResolution struct {
	item       teamTaskBoardItem
	chainIDs   []int
	sourceChat string
}

// A later handback of a mirror does not make its old commit a new fix.
func archivedSwapSupersedes(local, archived teamTaskBoardItem) bool {
	latest := archived.ReturnedAt
	for _, raw := range []string{archived.SwapUpdatedAt, archived.ReviewAccepted} {
		if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil && ts.After(latest) {
			latest = ts
		}
	}
	updated, _ := time.Parse(time.RFC3339Nano, local.SwapUpdatedAt)
	if !latest.IsZero() && updated.After(latest) {
		return false
	}
	known := local.FixCommit != "" && (local.FixCommit == archived.FixCommit || slices.Contains(archived.FixCommits, local.FixCommit))
	if local.FixCommit != "" && !known && (slices.Contains(local.FixCommits, local.FixCommit) || (!latest.IsZero() && local.ReturnedAt.After(latest))) {
		return false
	}
	historyLen := func(it teamTaskBoardItem) int {
		n := len(it.FixCommits)
		if it.FixCommit != "" && !slices.Contains(it.FixCommits, it.FixCommit) {
			n++
		}
		return n
	}
	if archived.SwapCount > local.SwapCount || archived.SwapCount == local.SwapCount && historyLen(archived) > historyLen(local) {
		return true
	}
	if archived.SwapCount == local.SwapCount && historyLen(archived) == historyLen(local) && local.SwapState == "awaiting_author_verify" && (archived.SwapState == "resolved" || archived.SwapState == "escalated") {
		return true
	}
	return known && archived.FixCommit != "" && local.FixCommit != archived.FixCommit
}

func hasPendingStageSwapSyncInChain(dir string, ids []int) bool {
	pending := readPendingStageSwapSyncs(dir)
	for _, id := range ids {
		if _, ok := pending[id]; ok {
			return true
		}
	}
	return false
}

func taskReviewSourceDenied(res taskReviewSwapResolution, x *Engine) bool {
	if x == nil || res.sourceChat == "" {
		return false
	}
	return x.isChatDenied(res.sourceChat, nil)
}

// resolveTaskReviewSwapAuthority resolves linked review_target / swap_target chains across active
// board.jsonl and archived board-done.jsonl, mirroring Python resolve_review_fix_item, and returns
// the effective review item, all visited chain IDs, and the linked authority's source channel.
func resolveTaskReviewSwapAuthority(dir string, it teamTaskBoardItem) taskReviewSwapResolution {
	res := taskReviewSwapResolution{
		item:     it,
		chainIDs: []int{it.ID},
	}
	if dir == "" || (it.ReviewTarget <= 0 && it.SwapTarget <= 0) {
		return res
	}
	activeByID := map[int]teamTaskBoardItem{}
	for _, r := range readTeamTaskBoard(dir) {
		activeByID[r.ID] = r
	}
	var doneByID map[int]teamTaskBoardItem
	lookup := func(id int) (teamTaskBoardItem, bool, bool) {
		if r, ok := activeByID[id]; ok {
			return r, true, true
		}
		if doneByID == nil {
			doneByID = map[int]teamTaskBoardItem{}
			for _, r := range readTeamTaskBoardFile(dir, "board-done.jsonl") {
				if r.AutoPruned == "" {
					doneByID[r.ID] = r
				}
			}
		}
		if r, ok := doneByID[id]; ok {
			return r, false, true
		}
		return teamTaskBoardItem{}, false, false
	}

	type hop struct {
		item   teamTaskBoardItem
		active bool
	}
	chain := []hop{{item: it, active: true}}
	seen := map[int]bool{it.ID: true}
	cur := it
	for {
		nextID := cur.SwapTarget
		if nextID <= 0 {
			nextID = cur.ReviewTarget
		}
		if nextID <= 0 || seen[nextID] {
			break
		}
		res.chainIDs = append(res.chainIDs, nextID)
		nxt, isActive, ok := lookup(nextID)
		if !ok {
			break
		}
		seen[nextID] = true
		chain = append(chain, hop{item: nxt, active: isActive})
		cur = nxt
	}
	var chosen *hop
	for i := range chain {
		h := &chain[i]
		if !hasTaskReviewSwapGuard(h.item) {
			continue
		}
		if chosen == nil || h.active || archivedSwapSupersedes(chosen.item, h.item) {
			chosen = h
		}
	}
	if chosen == nil {
		return res
	}
	if chosen.item.ID != it.ID {
		res.sourceChat = strings.TrimSpace(chosen.item.Chat)
	}
	out := it
	out.OriginalAuthor = firstNonEmpty(strings.TrimSpace(chosen.item.OriginalAuthor), strings.TrimSpace(it.OriginalAuthor))
	out.FixAuthor = chosen.item.FixAuthor
	out.FixCommit = chosen.item.FixCommit
	out.FixCommits = chosen.item.FixCommits
	out.SwapCount = chosen.item.SwapCount
	out.SwapLimit = chosen.item.SwapLimit
	out.SwapState = chosen.item.SwapState
	out.SwapNote = chosen.item.SwapNote
	out.SwapUpdatedAt = chosen.item.SwapUpdatedAt
	if strings.TrimSpace(chosen.item.Reviewer) != "" {
		out.Reviewer = chosen.item.Reviewer
	}
	res.item = out
	return res
}

func resolveTaskReviewSwapItem(dir string, it teamTaskBoardItem) teamTaskBoardItem {
	return resolveTaskReviewSwapAuthority(dir, it).item
}

func taskReviewSwapFixAuthorLocked(it teamTaskBoardItem) bool {
	if strings.TrimSpace(it.FixAuthor) == "" {
		return false
	}
	return it.SwapState == "awaiting_author_verify" || it.SwapState == "escalated" || it.SwapState == "resolved"
}

func taskReviewIneligibleFixAuthor(it teamTaskBoardItem, x *Engine) bool {
	return x != nil && taskReviewSwapFixAuthorLocked(it) && authorMatchesEngine(it.FixAuthor, x)
}

// taskReviewAuthor: role x is named in the item's owner text (or is the FixAuthor during a
// swapped incremental verification or resolved fix), so it must not self-review.
func taskReviewAuthor(it teamTaskBoardItem, x *Engine) bool {
	if x == nil {
		return false
	}
	if taskReviewSwapFixAuthorLocked(it) {
		return authorMatchesEngine(it.FixAuthor, x)
	}
	return boardWhoNames(it.Who, x)
}

// boardWhoNames: a card's owner text names role x, with or without its workspace.
func boardWhoNames(who string, x *Engine) bool {
	return who != "" && (strings.Contains(who, x.name) || strings.Contains(who, x.DisplayName()))
}

func (e *Engine) reviewUnavailable(chat string) bool {
	_, status := e.quotaAvailabilityFor(e.admissionQuotaScope(e.agent, chat), time.Now())
	return status != "available"
}

// pickTaskReviewer chooses who verifies handback it (user 2026-11-04 10:4x: the lead alone cannot
// keep up; hand reviews out, even to a busy role in a new conversation; no fixed cap):
//   - a job already queued for this handback keeps its role, unless that role lacks confirmed quota and the
//     job has not run: then it is withdrawn and the handback goes to someone else (#112 waited on
//     a role cooling for 624h);
//   - never the author; require confirmed available quota;
//   - the designated reviewer first, then the role with the fewest reviews handed out this scan;
//     an idle role reviews in its channel session, and when every candidate is busy the first
//     one reviews in a fresh side session (new_per_run) next to its running work.
//
// No candidate (all authors or without confirmed quota): nil, the next scan tries again.
func (w *handoffWatch) pickTaskReviewer(it teamTaskBoardItem, load map[string]int, now time.Time) (*Engine, bool) {
	dir := w.e.team.dir
	res := resolveTaskReviewSwapAuthority(dir, it)
	auth := res.item
	if auth.SwapState == "escalated" || hasPendingStageSwapSyncInChain(dir, res.chainIDs) {
		return nil, false
	}
	chat := teamChatKey(it.Chat)
	skip := map[string]bool{}
	back := false // the designated reviewer is present again: an "unavailable" stand-in does not stick
	for _, x := range w.engines() {
		back = back || (auth.Reviewer != "" && x.name == auth.Reviewer && x.timerScheduler != nil)
	}
	for _, x := range w.engines() {
		if x.timerScheduler == nil {
			continue
		}
		for _, stage := range taskReviewStages {
			if back && stage == "unavailable" {
				continue
			}
			id := taskReviewJobID(dir, auth, x.name, stage)
			prior := x.timerScheduler.store.Get(id)
			if prior == nil {
				continue
			}
			if taskReviewIneligibleFixAuthor(auth, x) || taskReviewSourceDenied(res, x) {
				if !prior.Fired {
					x.timerScheduler.RemoveJob(id)
				}
				skip[x.name] = true
				slog.Info("task review: cached job belongs to ineligible or channel-denied reviewer, skipping", "board", it.ID, "from", x.name)
				continue
			}
			if !prior.Fired && x.reviewUnavailable(chat) {
				x.timerScheduler.RemoveJob(id)
				skip[x.name] = true
				slog.Info("task review: reviewer quota unavailable, handing the review to another role", "board", it.ID, "from", x.name)
				continue
			}
			// The queued review has waited behind the role's own work for a full watch window:
			// hand it to an idle teammate (user 2026-11-04 23:2x「派活的角色忙超过 10 分钟，就转给空着的队友去验收」;
			// window 来源：沿用 watchCheckAfter，团队看门的 10 分钟).
			if !prior.Fired && !prior.UsesNewSessionPerRun() && x.quotaBusy(chat) && !now.Before(prior.ScheduledAt.Add(watchCheckAfter())) {
				x.timerScheduler.RemoveJob(id)
				skip[x.name] = true
				slog.Info("task review: reviewer busy past the watch window, handing the review to an idle role", "board", it.ID, "from", x.name)
				continue
			}
			return x, prior.UsesNewSessionPerRun()
		}
	}
	if auth.SwapState == "awaiting_author_verify" {
		// Prefer the registered eligible swap verifier before original-author or tier fallbacks.
		for _, targetName := range []string{strings.TrimSpace(auth.Reviewer), strings.TrimSpace(auth.OriginalAuthor)} {
			if targetName == "" {
				continue
			}
			for _, x := range w.engines() {
				if x.timerScheduler == nil || skip[x.name] || taskReviewAuthor(auth, x) || taskReviewSourceDenied(res, x) || x.reviewUnavailable(chat) {
					continue
				}
				if p, _, _ := x.sessionKeyPlatform(chat); p == nil {
					continue
				}
				if authorMatchesEngine(targetName, x) {
					return x, x.quotaBusy(chat) || x.taskReviewQueuedIn(chat)
				}
			}
		}
	}
	var tier, designated *Engine
	var pool []*Engine
	tierRole := taskReviewTierRole(auth)
	for _, x := range w.engines() {
		if x.timerScheduler == nil || skip[x.name] || taskReviewAuthor(auth, x) || taskReviewSourceDenied(res, x) || x.reviewUnavailable(chat) {
			continue
		}
		if p, _, _ := x.sessionKeyPlatform(chat); p == nil {
			continue // cannot reply on the handback's platform: its timer would fail (platform not found)
		}
		switch x.name {
		case tierRole:
			tier = x
		case auth.Reviewer:
			designated = x
		default:
			pool = append(pool, x)
		}
	}
	sort.SliceStable(pool, func(i, j int) bool {
		if load[pool[i].name] != load[pool[j].name] {
			return load[pool[i].name] < load[pool[j].name]
		}
		if pool[i].isTeamLead() != pool[j].isTeamLead() {
			return pool[i].isTeamLead()
		}
		return pool[i].name < pool[j].name
	})
	if designated != nil {
		pool = append([]*Engine{designated}, pool...)
	}
	if tier == nil && tierRole != "" && rankTaskReviewStandIns(auth, pool, chat) {
		// The tier's role is cooling or wrote the work: the stand-in ranked first (offers the tier
		// model, or is the cheapest for a simple review) reviews, in a side session when busy or on
		// the tier model, like the tier role would.
		x := pool[0]
		return x, taskReviewModelFor(auth, x) != "" || x.quotaBusy(chat) || x.taskReviewQueuedIn(chat)
	}
	if tier != nil {
		// The tier's role reviews even when busy (in a new side session): it is the model chosen
		// for this kind of review. Only author or cooling sends the review elsewhere. A chosen
		// tier model always takes a new session: the channel session keeps its own model.
		if taskReviewTierModelID(auth) == "" && !tier.quotaBusy(chat) && !tier.taskReviewQueuedIn(chat) {
			return tier, false
		}
		return tier, true
	}
	for _, x := range pool {
		if !x.quotaBusy(chat) && !x.taskReviewQueuedIn(chat) {
			return x, false
		}
	}
	if len(pool) > 0 {
		return pool[0], true
	}
	// Hard anti-self-review: never let FixAuthor verify its own fix in awaiting_author_verify, resolved, or escalated states.
	if taskReviewSwapFixAuthorLocked(auth) {
		return nil, false
	}
	// Nobody but the author can reply here (a one-role team: the lead dispatched the task to its
	// own workspace): the author reviews in a fresh side session, a clean context apart from the
	// workspace that did the work, instead of the handback waiting forever.
	// 来源：2026-11-10 agentm 只有龙娘一个角色，#15 #26 #27 #29 #35 交回后一直「已交回待验收」。
	for _, x := range w.engines() {
		if x.timerScheduler == nil || skip[x.name] || !taskReviewAuthor(auth, x) || taskReviewIneligibleFixAuthor(auth, x) || taskReviewSourceDenied(res, x) || x.reviewUnavailable(chat) {
			continue
		}
		if p, _, _ := x.sessionKeyPlatform(chat); p == nil {
			continue
		}
		return x, true
	}
	return nil, false
}

// taskReviewQueuedIn: a review job of e for chat is waiting to run in the channel session, so
// that session is already taken; another review in this batch goes to a free role or a side
// session instead of queueing behind it.
func (e *Engine) taskReviewQueuedIn(chat string) bool {
	for _, j := range e.timerScheduler.store.List() {
		if j.Project == e.name && j.TaskReview != nil && !j.Fired && !j.UsesNewSessionPerRun() && teamChatKey(j.SessionKey) == chat {
			if j.TaskReview.Stage != "roundup" && !e.taskReviewPending(j.TaskReview) {
				continue // superseded (escalated, accepted, rejected): it will not run a turn
			}
			return true
		}
	}
	return false
}

// taskReviewSessionAtRun: the channel session got busy after the review was queued, so the
// review runs in a side session instead of queueing behind that work (user 2026-11-04
// 「新对话来审核」). The hourly roundup keeps the channel session, and so runs on that session's
// model, not a tier model: keeping a conversation and switching its model exclude each other, so
// the roundup's empty model is by design and not an ignored tier model (no notice; #980 review).
func (e *Engine) taskReviewSessionAtRun(job *TimerJob) *TimerJob {
	if job.TaskReview == nil || job.TaskReview.Stage == "roundup" || job.UsesNewSessionPerRun() || !e.quotaBusy(job.SessionKey) {
		return job
	}
	j := *job
	j.SessionMode = "new_per_run"
	return &j
}

func (e *Engine) queueTaskReview(id, chat string, ref *taskReviewRef, now time.Time) {
	e.queueTaskReviewIn(id, chat, ref, now, false, "")
}

// queueTaskReviewIn: fresh runs the verification in a new side session of the role, so a busy
// role reviews without waiting for, or disturbing, the conversation it is working in. model
// (the tier's chosen model) runs that side session on it; it implies fresh.
func (e *Engine) queueTaskReviewIn(id, chat string, ref *taskReviewRef, now time.Time, fresh bool, model string) {
	silent := true
	job := &TimerJob{ID: id, Project: e.name, SessionKey: teamChatKey(chat), ScheduledAt: now,
		Silent: &silent, WaitUserQuiet: true, ReplyBoard: ref.Board, CreatedAt: now, TaskReview: ref}
	if fresh || model != "" {
		job.SessionMode = "new_per_run"
	}
	job.Model = model
	prepared, err := e.prepareTaskReview(job, now)
	if err != nil {
		slog.Warn("task review: prepare reminder", "error", err)
		return
	}
	if prepared == nil {
		return
	}
	if err := e.timerScheduler.addTaskReviewJob(prepared); err != nil {
		slog.Warn("task review: queue verification failed", "error", err)
	}
}

// Rebuild from the board at execution, including after a queued turn waits behind other work.
// Stale roundups expire at the next hour; stale initial reminders give way to the overdue stage.
func (e *Engine) prepareTaskReview(job *TimerJob, now time.Time) (*TimerJob, error) {
	ref := job.TaskReview
	if ref == nil {
		return job, nil
	}
	if teamReviewDisabled.Load() {
		return nil, nil // queued before the switch: fire as a no-op
	}
	if ref.Stage == "roundup" && !now.Before(ref.Hour.Add(teamWorkspaceReconcileEvery)) {
		return nil, nil
	}
	refs := ref.Items
	if len(refs) == 0 {
		refs = []taskReviewRef{*ref}
	}
	var prompts []string
	title := ""
	for _, r := range refs {
		if !e.taskReviewPending(&r) {
			continue
		}
		it := e.boardItemByID(r.Board)
		if it == nil {
			continue
		}
		res := resolveTaskReviewSwapAuthority(e.team.dir, *it)
		auth := res.item
		if auth.SwapState == "escalated" || taskReviewIneligibleFixAuthor(auth, e) || taskReviewSourceDenied(res, e) || hasPendingStageSwapSyncInChain(e.team.dir, res.chainIDs) {
			continue
		}
		if r.Paused != "" {
			// Reminders queued before 11-07 for paused items fire as no-ops.
			continue
		}
		it.reviewAfter = e.taskReviewAfter()
		if ref.Stage == "returned" && taskReviewOverdue(*it, now) {
			continue
		}
		if r.Stage == "unavailable" {
			available := false
			for _, x := range e.watchEngines() {
				if x.name == auth.Reviewer && x.timerScheduler != nil {
					available = true
					break
				}
			}
			if available {
				continue
			}
		}
		t := e.i18n.Tf(MsgTaskReviewReturned, it.ID)
		if taskReviewOverdue(*it, now) {
			t = e.i18n.Tf(MsgTaskReviewOverdue, it.ID)
		}
		if r.Stage == "unavailable" {
			t = e.i18n.Tf(MsgTaskReviewUnavailable, it.ID, auth.Reviewer)
		}
		title = t
		if auth.SwapState == "awaiting_author_verify" {
			fixAuthor := firstNonEmpty(strings.TrimSpace(auth.FixAuthor), "reviewer")
			fixCommit := firstNonEmpty(strings.TrimSpace(auth.FixCommit), "-")
			swapNote := firstNonEmpty(strings.TrimSpace(auth.SwapNote), strings.TrimSpace(it.Where), "-")
			prompts = append(prompts, e.i18n.Tf(MsgTaskReviewSwapPrompt, t, it.What, fixAuthor, fixCommit, swapNote, it.ID))
		} else {
			prompts = append(prompts, e.i18n.Tf(MsgTaskReviewPrompt, t, it.What, it.Where, it.ID))
			if !taskReviewComplex(*it) {
				prompts = append(prompts, e.i18n.Tf(MsgTaskReviewEscalate, it.ID))
			}
		}
	}
	if len(prompts) == 0 {
		return nil, nil
	}
	if ref.Stage == "roundup" {
		title = e.i18n.T(MsgTaskReviewRoundup)
		if summary := e.taskForumWaitingSummary(job.SessionKey, now); summary != "" {
			prompts = append(prompts, summary)
		}
	}
	prompt := strings.Join(prompts, "\n\n")
	copy := *job
	copy.Prompt, copy.Description = prompt, title
	return &copy, nil
}

func taskPauseKey(it teamTaskBoardItem) string {
	if it.PausedAt != "" {
		return it.PausedAt
	}
	return it.Paused
}

// addTaskReviewJob serializes the two callers (report and periodic watch) around the
// durable timer receipt. Other timer IDs keep their existing behavior.
func (ts *TimerScheduler) addTaskReviewJob(job *TimerJob) error {
	ts.reviewMu.Lock()
	defer ts.reviewMu.Unlock()
	if ts.store.Get(job.ID) != nil {
		return nil
	}
	return ts.AddJob(job)
}

// The two queue drains share this check: a reminder can wait behind a human turn that
// accepts or rejects the task. Do not start a new agent turn with that obsolete request.
func (e *Engine) refreshQueuedTaskReviewsLocked(state *interactiveState) {
	if e.timerScheduler == nil {
		return
	}
	pending := state.pendingMessages[:0]
	for _, q := range state.pendingMessages {
		job := e.timerScheduler.store.Get(q.timerJobID)
		if job != nil && job.TaskReview != nil {
			prepared, err := e.prepareTaskReview(job, time.Now())
			if err != nil {
				slog.Warn("task review: refresh queued reminder", "error", err)
			} else {
				if prepared == nil {
					continue
				}
				q.content, q.boardDesc = prepared.Prompt, prepared.Description
			}
		}
		pending = append(pending, q)
	}
	state.pendingMessages = pending
}
