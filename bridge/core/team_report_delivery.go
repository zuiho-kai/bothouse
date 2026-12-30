package core

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// Forced reporting for workspace handbacks (user 2026-10-28 「这个能否强制汇报？」).
//
// queueing the lead's wake is not the report: the lead may answer NO_REPLY, the platform may
// reject the post, or the bridge may stop before the turn runs. A pending report is written
// before the wake is queued and cleared only when the chat has the user-visible message; a
// wake that ends without one falls back to the 📬 copy, and the record survives a restart so a
// report is never dropped silently. A [report] whose headline was already posted needs no
// fallback: the user has it, the lead may legitimately add nothing (#623).

const (
	teamReportDir = "team-reports"
	// teamReportDedupe: the same report within this window is not woken or posted twice.
	// 来源：沿用 exitHeadlineDedup（「同一件活、同一句话一小时内重复交回…只贴一次」）。
	teamReportDedupe = exitHeadlineDedup
	// teamReportRecoveryGrace: a record this young may still have its wake queued/firing.
	// 来源：沿用 teamTaskBoardNextGrace 的 120 秒（定时任务最多晚 59 秒触发）。
	teamReportRecoveryGrace = 2 * time.Minute
	// teamReportRecoveryEvery: how often the team watch retries records whose wake is gone.
	// 来源：与看门轮询的 minute 量级一致；记录满 teamReportRecoveryGrace 才会被补发。
	teamReportRecoveryEvery = time.Minute
)

// pendingReport owns an undelivered handback or an accepted ask's pending lead wake.
type pendingReport struct {
	Whole         bool         `json:"whole,omitempty"`
	WorkModel     string       `json:"work_model,omitempty"`
	WholeAttempt  time.Time    `json:"whole_attempt,omitempty"`
	Closure       *goalReceipt `json:"closure,omitempty"`
	ReviewRetryAt time.Time    `json:"review_retry_at,omitzero"`
	ReviewCheck   string       `json:"review_check,omitempty"`
	GoalPending   bool         `json:"goal_pending,omitempty"`
	StageReport   string       `json:"stage_report,omitempty"`
	finishingGoal bool
	// A posted ask still owes a lead wake. Keep its stable timer ID and prompt
	// on the source engine until the timer store durably accepts it.
	Wake *TimerJob `json:"wake,omitempty"`
	// Preserve the source grant when a failed headline is retried after restart.
	Authorization *AuthorizationTurn `json:"authorization,omitempty"`
	// sending serializes a finishing turn and recovery sweep for this record;
	// it is process-local so a restart can retry an interrupted delivery.
	sending   bool
	Key       string `json:"key"` // dedupe key: platform/chat/workspace/kind/board/body
	JobID     string `json:"job_id"`
	Platform  string `json:"platform"`
	Chat      string `json:"chat"`
	Workspace string `json:"workspace"`
	Bot       string `json:"bot"`
	Kind      string `json:"kind"`
	Body      string `json:"body"`
	Headline  string `json:"headline,omitempty"` // first line posted by postExitHeadline, if any
	Board     int    `json:"board,omitempty"`
	Session   string `json:"session"`
	Posted    bool   `json:"posted"` // the headline is already in the chat channel
	// Held: a [report] waiting for the chat lead's acceptance (team_report_accept.go); the user
	// has not seen it. Only th ok (release), th no (reject) or leadAcceptTimeout end it.
	Held    bool   `json:"held,omitempty"`
	Verdict string `json:"verdict,omitempty"` // the lead's item-by-item check, or why it went back
	// PassedBy: the project that ran th ok ($CC_PROJECT); "" from an older client (reportPasser).
	PassedBy string `json:"passed_by,omitempty"`
	Doubt    string `json:"doubt,omitempty"` // the intent check's doubt; pass then needs the user's own words (team_report_doubt.go)
	// Waiting: the held report says the task is blocked outside (「等外部：」, team_wait_external.go): progress,
	// not the end. Its board item is parked and comes back by itself, so the lead's pass posts it without
	// closing the item, and no verdict in time drops it instead of posting it unchecked (#1378).
	Waiting bool `json:"waiting,omitempty"`
	// Batch publishes one delivery without ending the task or releasing its workspace.
	Batch    bool `json:"batch,omitempty"`
	Failed   bool `json:"failed,omitempty"`
	Rejected bool `json:"rejected,omitempty"` // Lead rejected this delivery; identical rework can be submitted again.
	// ShownAt: this handback's product was posted to the chat marked 「验收中」 while the lead judges it
	// (team_report_show.go); set once, so a restart or a duplicate does not post it again.
	ShownAt time.Time `json:"shown_at,omitzero"`
	// HeldBound / HeldDone: the board item's bind time and whether it was already closed when the report
	// was held. A later rebind, a newer handoff of the same notes or a close ends the hold (#1378).
	HeldBound       string    `json:"held_bound,omitempty"`
	DocumentRoot    string    `json:"document_root,omitempty"`
	PrivateRoot     string    `json:"private_root,omitempty"`
	ApprovedPaths   []string  `json:"approved_paths,omitempty"`
	ApprovedSums    []string  `json:"approved_sums,omitempty"`
	PendingDocument string    `json:"pending_document,omitempty"`
	HeldDone        bool      `json:"held_done,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	DeliveredAt     time.Time `json:"delivered_at,omitzero"`
	Attempts        int       `json:"attempts,omitempty"`
	LastError       string    `json:"last_error,omitempty"`
	Exception       string    `json:"exception,omitempty"`
}

func (rec *pendingReport) delivered() bool { return !rec.DeliveredAt.IsZero() }

// reportKey identifies one handback independently of the wake job, so a repeated event does
// not queue a second wake or post the same report twice.
func reportKey(platform, chat, ws, kind string, board int, body string) string {
	sum := sha1.Sum([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%d\x00%s", platform, chat, ws, kind, board, body)))
	return hex.EncodeToString(sum[:12])
}

func (e *Engine) reportsPath() string {
	if e.dataDir == "" {
		return ""
	}
	return filepath.Join(e.dataDir, teamReportDir, e.name+".json")
}

// isStageProofRecord reports whether rec is a delivered batch stage receipt
// that split-step recovery (postedStepStage) may still verify against the live goal.
func isStageProofRecord(rec *pendingReport) bool {
	return rec != nil && rec.Batch && !rec.Failed && !rec.Whole &&
		rec.Kind == team.ExitKindReport && rec.Closure != nil && rec.Closure.Result == "stage"
}

// openGoalBoardIDs returns the set of non-closed board item IDs currently on the
// active task board. It returns nil if the board cannot be read, signaling
// compactDeliveredReport to conservatively keep stage proof payloads intact.
// A package function rather than an Engine method to stay within Engine's method ceiling.
func openGoalBoardIDs(e *Engine) map[int]bool {
	dir := taskBoardDir(e)
	if dir == "" {
		return nil
	}
	snap, err := loadTeamTaskBoardSnapshot(dir, team.TaskBoardFile)
	if err != nil || snap == nil {
		return nil
	}
	open := make(map[int]bool, len(snap.items))
	for _, it := range snap.items {
		if it.DoneAt == "" {
			open[it.ID] = true
		}
	}
	return open
}

// compactDeliveredReport clears pre-delivery payload fields that are no longer
// referenced once a report is delivered and its goal transition is finished.
// For batch stage proofs whose parent goal is still open (or when openBoards is
// nil), Closure.Original is preserved because postedStepStage compares it against
// the archived closure JSON during split-step recovery.
func compactDeliveredReport(rec *pendingReport, openBoards map[int]bool) {
	if rec == nil || !rec.delivered() || rec.GoalPending {
		return
	}
	rec.Wake = nil
	rec.Authorization = nil
	rec.PendingDocument = ""
	if rec.Closure != nil {
		if isStageProofRecord(rec) && (openBoards == nil || openBoards[rec.Closure.Board]) {
			return
		}
		rec.Closure.Original = ""
	}
}

// loadReportsLocked reads the engine's pending/delivered records once. Callers hold teamExit.mu.
func (e *Engine) loadReportsLocked() map[string]*pendingReport {
	if e.teamExit.reportsLoaded {
		return e.teamExit.reports
	}
	e.teamExit.reportsLoaded = true
	e.teamExit.reports = map[string]*pendingReport{}
	path := e.reportsPath()
	if path == "" {
		return e.teamExit.reports
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return e.teamExit.reports
	}
	_ = json.Unmarshal(b, &e.teamExit.reports)
	now := time.Now()
	var openBoards map[int]bool
	openBoardsLoaded := false
	for k, rec := range e.teamExit.reports {
		if rec == nil || (rec.delivered() && !rec.GoalPending && now.Sub(rec.DeliveredAt) > teamReportDedupe && !reportInboxResult(rec)) {
			delete(e.teamExit.reports, k)
			continue
		}
		if !openBoardsLoaded && rec.delivered() && !rec.GoalPending && isStageProofRecord(rec) {
			openBoards = openGoalBoardIDs(e)
			openBoardsLoaded = true
		}
		compactDeliveredReport(rec, openBoards)
	}
	return e.teamExit.reports
}

// saveReportsLocked persists the map and drops dedupe records that aged out.
// Callers hold teamExit.mu.
func (e *Engine) saveReportsLocked() error {
	path := e.reportsPath()
	if path == "" {
		return nil
	}
	now := time.Now()
	var openBoards map[int]bool
	openBoardsLoaded := false
	for k, rec := range e.teamExit.reports {
		if rec.delivered() && !rec.GoalPending && now.Sub(rec.DeliveredAt) > teamReportDedupe && !reportInboxResult(rec) {
			delete(e.teamExit.reports, k)
			continue
		}
		if !openBoardsLoaded && rec.delivered() && !rec.GoalPending && isStageProofRecord(rec) {
			openBoards = openGoalBoardIDs(e)
			openBoardsLoaded = true
		}
		compactDeliveredReport(rec, openBoards)
	}
	b, err := json.Marshal(e.teamExit.reports)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		slog.Error("report delivery: create dir failed", "path", path, "error", err)
		return err
	}
	if err := AtomicWriteFile(path, b, 0o600); err != nil {
		slog.Error("report delivery: save failed", "path", path, "error", err)
		return err
	}
	return nil
}

// rememberReportErr keeps the dedupe answer apart from the persistence error: a record that
// could not be written must not become a wake's only copy. Callers hold no lock.
func (e *Engine) rememberReportErr(rec *pendingReport) (bool, error) {
	e.teamExit.mu.Lock()
	defer e.teamExit.mu.Unlock()
	if old := e.loadReportsLocked()[rec.Key]; old != nil {
		if !old.delivered() || (time.Since(old.DeliveredAt) <= teamReportDedupe && !old.Rejected) {
			return false, nil
		}
		delete(e.teamExit.reports, rec.Key)
	}
	e.teamExit.reports[rec.Key] = rec
	if err := e.saveReportsLocked(); err != nil {
		delete(e.teamExit.reports, rec.Key)
		return false, err
	}
	return true, nil
}

// queueReportWake persists rec, then queues job. The order is the point: AddJob runs a job
// whose time has already come, so its turn can settle before a later write; that settle would
// find no record, and a record written afterwards has no LastError for a retry.
//
// A wake that cannot be queued is posted here instead, and only the platform's acceptance marks
// the record delivered (review 5686795473: marking it delivered before the post was accepted lost
// the report whenever the fallback was also rejected). false is reserved for a record that could
// not be persisted at all, where the caller posts the original without a recovery record.
func (e *Engine) queueReportWake(job *TimerJob, rec *pendingReport, enqueue func(*TimerJob) error) bool {
	ok, err := e.rememberReportErr(rec)
	if err != nil {
		slog.Error("report delivery: cannot persist the pending report; not queueing the wake",
			"workspace", rec.Workspace, "board_item", rec.Board, "error", err)
		return false
	}
	if !ok {
		return true // the same handback is already pending or was just delivered
	}
	if err := enqueue(job); err != nil {
		slog.Error("report delivery: queueing the wake failed; posting the report now",
			"workspace", rec.Workspace, "board_item", rec.Board, "error", err)
		// No turn can settle a wake that was never queued. A posted headline is already the
		// report (#623); otherwise post it here and keep the record pending until the platform
		// accepts it, so a rejected post is still retried by the recovery sweep.
		if rec.Posted {
			e.completeReportDelivery(rec)
			return true
		}
		if derr := e.deliverPendingReport(rec); derr != nil {
			e.noteReportFailure(rec, derr)
			return true
		}
		e.completeReportDelivery(rec)
		return true
	}
	return true
}

// noteReportFailure keeps a rejected immediate post as a pending record: not delivered, with the
// error, and owned by no wake, so the start/periodic recovery retries it.
func (e *Engine) noteReportFailure(rec *pendingReport, err error) {
	e.teamExit.mu.Lock()
	defer e.teamExit.mu.Unlock()
	cur := e.loadReportsLocked()[rec.Key]
	if cur == nil || cur.delivered() {
		cur = rec
		cur.Attempts = 0
		e.teamExit.reports[rec.Key] = cur
	}
	cur.Attempts++
	cur.JobID = ""
	cur.LastError = err.Error()
	if serr := e.saveReportsLocked(); serr != nil {
		slog.Error("report delivery: save failed; the rejected post cannot be retried",
			"workspace", cur.Workspace, "board_item", cur.Board, "error", serr)
	}
	slog.Error("report delivery: immediate post failed; record kept for recovery",
		"workspace", cur.Workspace, "board_item", cur.Board, "attempts", cur.Attempts, "error", err)
}

// dropDeliveredReport marks a handback as delivered (kept briefly for dedupe).
func (e *Engine) dropDeliveredReport(key string) {
	e.teamExit.mu.Lock()
	defer e.teamExit.mu.Unlock()
	if rec := e.loadReportsLocked()[key]; rec != nil {
		rec.DeliveredAt = time.Now()
		rec.LastError = ""
	}
	e.saveReportsLocked()
}

func (e *Engine) rememberPostedAskWake(rec *pendingReport) {
	prompt := chatLeadPrompt(e.dataDir, channelLabel(rec.Platform, rec.Workspace), rec.Bot,
		rec.Kind, rec.Body, e.workspaceTaskBackground(rec.Session, rec.Board), true)
	silent := true
	wake := &TimerJob{
		ID: GenerateTimerID(), SessionKey: rec.Platform + ":" + rec.Chat,
		ScheduledAt: time.Now(), CreatedAt: time.Now(), Silent: &silent,
		Prompt:      askRef.ReplaceAllString(prompt, "ask-…"),
		Description: "工作区回传 " + rec.Workspace, WaitUserQuiet: true, ReplyBoard: rec.Board,
	}
	e.teamExit.mu.Lock()
	defer e.teamExit.mu.Unlock()
	cur := e.loadReportsLocked()[rec.Key]
	if cur == nil {
		cur = rec
		e.teamExit.reports[rec.Key] = cur
	}
	cur.Posted = true
	cur.Wake = wake
	if err := e.saveReportsLocked(); err != nil {
		slog.Error("report delivery: cannot persist posted ask wake", "error", err)
	}
}

// retryPostedAskWake transfers responsibility to the existing timer scheduler.
// The source record survives an unavailable lead or failed timer write. A stable
// ID also covers a restart after the timer write but before the receipt write.
func (e *Engine) retryPostedAskWake(key string) {
	e.teamExit.mu.Lock()
	rec := e.loadReportsLocked()[key]
	if rec == nil || rec.delivered() || rec.Wake == nil || rec.sending {
		e.teamExit.mu.Unlock()
		return
	}
	rec.sending = true
	copy := *rec
	job := *rec.Wake
	e.teamExit.mu.Unlock()
	defer func() {
		e.teamExit.mu.Lock()
		rec.sending = false
		e.teamExit.mu.Unlock()
	}()
	// As on the immediate path, proactive authority cannot become an unbound
	// timer. User cancellation also invalidates a pending handback wake.
	if copy.Authorization != nil {
		return
	}
	if _, isWS := e.workspaceOwner(copy.Chat); isWS {
		slog.Error("report delivery: wake target is itself a workspace", "parent", copy.Chat)
		return
	}
	if _, stopped := e.workspaceTaskStopped(copy.Session, e.boardItemByID(copy.Board)); stopped {
		e.dropDeliveredReport(key)
		return
	}
	var lead *Engine
	for _, candidate := range e.watchEngines() {
		selected := candidate.isTeamLead()
		if job.Project != "" {
			selected = candidate.name == job.Project
		}
		if selected && candidate.lookupReadyPlatform(copy.Platform) != nil && candidate.timerScheduler != nil {
			lead = candidate
			break
		}
	}
	var err error
	if lead == nil {
		err = fmt.Errorf("lead unavailable for posted ask")
	} else {
		job.Project = lead.name
		e.teamExit.mu.Lock()
		rec.Wake = &job
		err = e.saveReportsLocked()
		e.teamExit.mu.Unlock()
		if err == nil {
			// The scheduler owns its own copy; firing it cannot race a report save.
			queued := job
			err = lead.timerScheduler.addJob(&queued, true)
		}
	}
	if err == nil {
		e.dropDeliveredReport(key)
		return
	}
	e.teamExit.mu.Lock()
	rec.Attempts++
	rec.LastError = err.Error()
	if saveErr := e.saveReportsLocked(); saveErr != nil {
		slog.Error("report delivery: cannot save wake retry error", "error", saveErr)
	}
	e.teamExit.mu.Unlock()
	slog.Warn("report delivery: posted ask wake retained for retry", "key", key, "error", err)
}

// reportTextVisible: only text the user can read is a report; an empty or bare NO_REPLY turn,
// or the "model returned nothing" placeholder, reported nothing.
func (e *Engine) reportTextVisible(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" || isSilentReply(text) {
		return false
	}
	if text == strings.TrimSpace(e.i18n.T(MsgEmptyResponse)) {
		return false
	}
	return true
}

// settleReportWake runs when a wake job's turn ends (or its job fails): jobID is the timer job
// that carried the handback. text is the lead's visible answer, "" when the turn produced none.
func (e *Engine) settleReportWake(jobID, text string, runErr error) {
	if jobID == "" || e.timerScheduler == nil || e.timerScheduler.Store() == nil {
		return
	}
	job := e.timerScheduler.Store().Get(jobID)
	if job == nil || job.ReportID == "" {
		return
	}
	e.settleReportRecord(job.ReportID, text, runErr)
}

// settleReportRecord is settleReportWake keyed by the persisted record.
func (e *Engine) settleReportRecord(key, text string, runErr error) {
	if e.dataDir == "" || key == "" {
		return
	}
	if errors.Is(runErr, errTimerPlatformNotReady) {
		return // the same job is re-queued; the report is not lost
	}
	e.teamExit.mu.Lock()
	rec := e.loadReportsLocked()[key]
	if rec == nil || rec.delivered() || rec.sending || rec.Held {
		// A held report is ended by the lead's verdict or the timeout, not by its turn ending.
		e.teamExit.mu.Unlock()
		return
	}
	rec.sending = true
	recCopy := *rec
	e.teamExit.mu.Unlock()
	defer func() {
		e.teamExit.mu.Lock()
		rec.sending = false
		e.teamExit.mu.Unlock()
	}()

	if runErr == nil && e.reportTextVisible(text) {
		e.completeReportDelivery(&recCopy)
		return
	}
	if recCopy.Posted {
		// The headline is already in the chat; the lead adding nothing is allowed (#623).
		e.completeReportDelivery(&recCopy)
		return
	}
	if _, stopped := e.workspaceTaskStopped(recCopy.Session, e.boardItemByID(recCopy.Board)); stopped {
		slog.Info("report delivery: task was stopped by the user; not posting its report",
			"workspace", recCopy.Workspace, "board_item", recCopy.Board)
		e.dropDeliveredReport(key)
		return
	}
	if err := e.deliverPendingReport(&recCopy); err != nil {
		e.teamExit.mu.Lock()
		if cur := e.loadReportsLocked()[key]; cur != nil && !cur.delivered() {
			cur.Attempts++
			cur.LastError = err.Error()
		}
		e.saveReportsLocked()
		e.teamExit.mu.Unlock()
		slog.Error("report delivery: fallback post failed; record kept",
			"workspace", recCopy.Workspace, "board_item", recCopy.Board, "attempts", recCopy.Attempts+1, "error", err)
		return
	}
	e.completeReportDelivery(&recCopy)
}

// completeReportDelivery records platform acceptance separately from task verification.
// All successful paths retain the same receipt so PR800 can retry a failed board write.
func (e *Engine) completeReportDelivery(rec *pendingReport) {
	if !rec.Posted {
		recordTeamTaskInterruption(e.dataDir, rec.Board, rec.Key+rec.CreatedAt.String(), time.Now())
	}
	if !rec.Batch && rec.Headline != "" {
		e.exitMarkPosted(rec.Kind, rec.Board, rec.Headline)
	}
	if !rec.Batch && rec.Kind == team.ExitKindReport && rec.Board > 0 {
		e.markExitReported(rec.Board)
	}
	if !rec.Batch && rec.Board > 0 && !rec.Posted {
		e.endWorkspaceTask(rec.Platform+":"+rec.Chat, rec.Session, rec.Kind, rec.Board, rec.Body)
	}
	e.dropDeliveredReport(rec.Key)
}

// deliverPendingReport posts the handback as the 📬 record, so the user still sees it when the
// lead's turn had nothing to say or the platform rejected that turn's send.
func (e *Engine) deliverPendingReport(rec *pendingReport) error {
	ctx, err := e.turnOutputContext(rec.Authorization)
	if err != nil {
		return fmt.Errorf("restore report authority: %w", err)
	}
	var p Platform
	for _, x := range e.platforms {
		if x != nil && x.Name() == rec.Platform {
			p = x
			break
		}
	}
	if p == nil {
		return fmt.Errorf("platform %q not available", rec.Platform)
	}
	rec2, ok := p.(ReplyContextReconstructor)
	if !ok {
		return fmt.Errorf("platform %q cannot rebuild a reply context", rec.Platform)
	}
	rc, err := rec2.ReconstructReplyCtx(rec.Platform + ":" + rec.Chat)
	if err != nil {
		return fmt.Errorf("chat %s unreachable: %w", rec.Chat, err)
	}
	_, err = e.postExitOriginalErr(ctx, p, rc, rec.Chat, rec.Workspace, rec.Bot, rec.Kind, rec.Body, rec.Session, "")
	return err
}

// reportWakeLive: this process still owns a wake for the record — queued, waiting for the user
// to go quiet, or running now. A fired or missing job can never settle it, so recovery must.
func (e *Engine) reportWakeLive(jobID string) bool {
	if jobID == "" || e.timerScheduler == nil || e.timerScheduler.Store() == nil {
		return false
	}
	job := e.timerScheduler.Store().Get(jobID)
	if job != nil && !job.Fired {
		return true
	}
	// ExecuteTimerJob returns after queueAccepted; the timer is then Fired even
	// though the report turn is still queued or running in this process.
	e.interactiveMu.Lock()
	states := make([]*interactiveState, 0, len(e.interactiveStates))
	for _, state := range e.interactiveStates {
		states = append(states, state)
	}
	e.interactiveMu.Unlock()
	for _, state := range states {
		state.mu.Lock()
		live := state.currentJobID == jobID
		for _, queued := range state.pendingMessages {
			live = live || queued.timerJobID == jobID
		}
		state.mu.Unlock()
		if live {
			return true
		}
	}
	return false
}

// recoverPendingReports runs at scheduler start and on the team watch. At start the scheduler
// has already re-armed every job it could keep, so a record whose wake is not live can never be
// settled by a turn and is delivered here. On the watch onlyFailed first waits out the grace
// window (a record is persisted a moment before its AddJob), then retries every record whose
// wake is gone, whether the last fallback failed or never ran at all.
func (e *Engine) recoverPendingReports(onlyFailed bool) {
	if e == nil || e.dataDir == "" {
		return
	}
	e.teamExit.mu.Lock()
	keys := make([]string, 0, len(e.loadReportsLocked()))
	for k := range e.teamExit.reports {
		keys = append(keys, k)
	}
	e.teamExit.mu.Unlock()
	for _, k := range keys {
		e.teamExit.mu.Lock()
		rec := e.teamExit.reports[k]
		if rec != nil && rec.Whole && !rec.delivered() {
			copy := *rec
			e.teamExit.mu.Unlock()
			recoverWholeReport(e, copy, onlyFailed)
			continue
		}
		if rec != nil && rec.GoalPending && rec.delivered() {
			e.teamExit.mu.Unlock()
			if err := finishGoalReport(e, k); err != nil {
				slog.Warn("pending goal transition", "key", k, "error", err)
			}
			continue
		}
		if rec == nil || rec.delivered() {
			e.teamExit.mu.Unlock()
			continue
		}
		jobID := rec.JobID
		createdAt := rec.CreatedAt
		wakePending := rec.Posted && rec.Wake != nil
		held := rec.Held
		report := *rec
		e.teamExit.mu.Unlock()
		if held {
			// The lead closed the item, or the work went on in a new handoff: nothing is left to accept (#1378).
			if why := e.heldReportSuperseded(k); why != "" {
				e.dropHeldReport(k, why)
				continue
			}
			// The lead passed or rejected this task after the hold, whichever way the call came (#1405).
			if e.settleFromTaskVerdict(k) {
				continue
			}
			if report.Closure != nil {
				recoverGoalReview(e, report, onlyFailed)
				if report.Closure.StepGoal > 0 && report.Closure.Reviewer == "" {
					if pending := e.heldReportFor(report.Board); pending != nil && pending.Key == report.Key && !e.reportWakeLive(pending.JobID) {
						if pending.Exception != "" {
							notifyStepBlock(e, pending, "独立验收未完成："+pending.Exception)
						} else if pending.StageReport != "" && !goalReviewCurrent(e, *pending) {
							notifyStepBlock(e, pending, "补验所需的分组、交接或阶段存档不再有效")
						}
					}
				}
				continue
			}
			// No verdict from the lead in time: post it as written, marked unchecked (11-09). A
			// progress report on a task waiting outside is not posted: the task comes back by itself
			// and its final report goes to the lead again (#1378).
			if time.Since(createdAt) >= leadAcceptTimeout && e.heldReportWaiting(k) {
				if e.dropHeldReport(k, heldWaitExpired) {
					tellHeldWaitingExpired(e, report)
				}
				continue
			}
			if time.Since(createdAt) >= leadAcceptTimeout {
				// #699 E: the time limit belongs to the returned state. A task the lead already moved
				// on (closed, sent back, paused) has nothing left waiting for acceptance.
				if board := e.heldReportBoard(k); board > 0 {
					if t, ok, err := e.TeamTask(board); err == nil && ok && t.State != TeamTaskReturned && t.State != TeamTaskFailed {
						e.dropHeldReport(k, "task moved on: "+string(t.State))
						continue
					}
				}
				if err := e.deliverHeldReport(k, "", true); err != nil && !errors.Is(err, errHeldReportSending) {
					slog.Error("report accept: unchecked fallback post failed; record kept", "key", k, "error", err)
				}
			}
			continue
		}
		if wakePending {
			if !onlyFailed || time.Since(createdAt) >= teamReportRecoveryGrace {
				e.retryPostedAskWake(k)
			}
			continue
		}
		if e.reportWakeLive(jobID) {
			continue // queued behind a busy session, waiting, or running now
		}
		if onlyFailed && time.Since(createdAt) < teamReportRecoveryGrace {
			continue // just persisted; AddJob may not have queued it yet
		}
		e.settleReportRecord(k, "", nil)
	}
}

// tellHeldWaitingExpired closes the lead-only hold with a user-visible fact when
// the acceptance turn timed out.  The task itself remains parked and will resume
// at its recorded time, so silence here would leave the user waiting forever.
func tellHeldWaitingExpired(e *Engine, report pendingReport) {
	if report.Board <= 0 || report.Chat == "" || e.isChatDenied(report.Platform+":"+report.Chat, nil) {
		return
	}
	item := e.boardItemByID(report.Board)
	if item == nil || item.Probe {
		return
	}
	// A queued stage notice already explains this blocker.  Its receipt uses the
	// same claim key as the held report, so do not send a second timeout copy.
	stageKey := report.CreatedAt.String()
	stagePrefix := "stage:" + report.Platform + ":" + report.Chat
	if postedWithin(e, stagePrefix, report.Board, stageKey+string(MsgStageBlocked), exitHeadlineDedup) ||
		postedWithin(e, stagePrefix, report.Board, stageKey+string(MsgStageAuthorization), exitHeadlineDedup) {
		return
	}
	text := waitingReportStageText(e, &report)
	if text == "" || postedWithin(e, "waiting-expired:"+report.Platform+":"+report.Chat, report.Board, text, exitHeadlineDedup) {
		return
	}
	p := e.lookupReadyPlatform(report.Platform)
	reconstructor, ok := p.(ReplyContextReconstructor)
	if !ok {
		return
	}
	rc, err := reconstructor.ReconstructReplyCtx(report.Platform + ":" + report.Chat)
	if err != nil {
		slog.Warn("report delivery: waiting timeout notice cannot reach chat", "board_item", report.Board, "error", err)
		return
	}
	text = team.SanitizeUserVisibleText(text)
	if err := e.sendRenderedWithContext(e.ctx, p, rc, text); err != nil {
		slog.Warn("report delivery: waiting timeout notice failed", "board_item", report.Board, "error", err)
		return
	}
	e.exitMarkPosted("waiting-expired:"+report.Platform+":"+report.Chat, report.Board, text)
}

// heldReportBoard: the board item of held report k (0 when unknown).
func (e *Engine) heldReportBoard(k string) int {
	e.teamExit.mu.Lock()
	defer e.teamExit.mu.Unlock()
	if rec := e.teamExit.reports[k]; rec != nil {
		return rec.Board
	}
	return 0
}
