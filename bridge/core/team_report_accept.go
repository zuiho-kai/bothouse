package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/chenhg5/cc-connect/core/team"
)

// A workspace's text [report] goes to the chat lead before the user sees it (user 11-09 「我都说工作群返回你要看一眼，结果你他妈就图片跟视频，你看一眼文字你不看」;
// 11-08 #1223 「他给了你的时候你再看一下是否符合预期，然后看打回还是说重做」). The lead releases it
// with th ok (posted as the usual 📬 headline) or sends it back with th no
// (nothing posted). A missing verdict keeps the result held and creates an inbox exception.

const (
	leadAcceptTimeout = 10 * time.Minute
	leadAcceptMark    = "【待主角色验收】"
	leadUncheckedMark = "主角色未验收"
	// source: matches acceptedResults 1850 UTF-16 digest ceiling in team_result_digest.go:50.
	linkedReportDigestMaxUTF16 = 1850
	// source: "\n\n" separator added per notice in team_result_digest.go:49.
	linkedReportDigestSepUTF16 = 2
)

// heldReportImages keeps the images a workspace sent with a held report until it is released
// (in memory only: after a restart only the images the report names by path go out).
var heldReportImages = struct {
	mu    sync.Mutex
	m     map[string][]ImageAttachment
	files map[string][]FileAttachment // the files it sent (team_exit_files.go)
}{m: map[string][]ImageAttachment{}, files: map[string][]FileAttachment{}}

// holdReportForLead takes the place of postExitHeadline for a [report]: the record is kept
// pending (Held) on the lead engine and the lead is woken to accept it. The board records the
// final handback and frees its workspace; a batch retains both.
func (e *Engine) holdReportForLead(ctx context.Context, p Platform, parent, ws, bot, body, sessionKey string, hid int, hline, doubt, check string, item *teamTaskBoardItem) bool {
	if item.DoneAt != "" && item.AutoPruned == "" && e.exitReportedForHandoff(hid, item.Bound) {
		slog.Info("team exit: report for a task already done; not held again", "board_item", hid, "workspace", ws)
		return false
	}
	lead := e.reportAcceptor(p.Name(), item)
	owner := e
	if lead != nil {
		owner = lead
	}
	if previous := owner.heldReportFor(hid); previous != nil && previous.HeldBound != "" && item.Bound != "" && previous.HeldBound != item.Bound {
		current := owner.boardItemByID(hid)
		if current == nil || current.Bound != item.Bound {
			return false
		}
		owner.dropHeldReport(previous.Key, "已按新要求重新交接")
	}
	// One handoff, one report: a repair turn's copy is not held while the first still waits for
	// the lead. Only a post counts as reported: a held report the lead sent back (th no) is
	// ended unposted, and the reworked report after it is held again (#1491: #1489's second report
	// was dropped as 「already posted」 after the first was rejected).
	if e.exitReportedSinceBound(hid, item.Bound) || owner.heldReportFor(hid) != nil || e.exitPostedRecently(team.ExitKindReport, hid, hline) {
		slog.Info("team exit: report for this handoff already held or posted; not held again", "board_item", hid, "workspace", ws)
		return false
	}
	_, _, waiting := team.WaitExternalOf(body)
	batch := workspaceBatchReport(ctx)
	outcome, _ := ctx.Value(exitOutcomeKey{}).(*exitOutcome)
	keyKind := team.ExitKindReport
	if batch {
		keyKind = exitKindBatch
	}
	if item.Bound != "" {
		keyKind += "\x00" + item.Bound
	}
	rec := &pendingReport{
		Key:      reportKey(p.Name(), parent, ws, keyKind, hid, body),
		Platform: p.Name(), Chat: parent, Workspace: ws, Bot: bot,
		Kind: team.ExitKindReport, Body: body, Headline: hline, Board: hid,
		Session: sessionKey, CreatedAt: time.Now(), Held: true, Doubt: doubt,
		Waiting: waiting && !batch, Batch: batch, HeldBound: item.Bound, HeldDone: item.DoneAt != "" && item.AutoPruned == "",
		Failed: outcome != nil && outcome.failed,
	}
	if privateDocumentChat(owner, rec) && !refGated(item) {
		rec.PrivateRoot = roleWorkDir(e.agent)
		if len(declaredDocuments(body)) > 0 {
			rec.DocumentRoot = rec.PrivateRoot
		}
	}
	if !rec.Waiting && !batch {
		rec.WorkModel = goalModelID(firstNonEmpty(e.currentSessionModel(sessionKey, e.agent), item.Model))
		if auth := swapVerifyAuthority(e, item); swapVerifyActive(auth) {
			rec.SwapFixCommit = strings.TrimSpace(auth.FixCommit)
		}
		rec.Closure = newGoalReceipt(e, item, rec)
		if rec.Closure != nil {
			rec.JobID = GenerateTimerID()
			rec.ReviewCheck = check
		}
	}
	if execution, ok := ctx.Value(proactiveExecutionKey{}).(proactiveExecution); ok {
		rec.Authorization = &AuthorizationTurn{Project: execution.source.name, TaskID: execution.taskID, DecisionID: execution.decisionID}
	}
	if ok, err := owner.rememberReportErr(rec); err != nil || !ok {
		if err != nil {
			slog.Error("report accept: cannot persist the held report", "board_item", hid, "error", err)
			rec.Exception = "acceptance_storage_failed"
			rec.LastError = err.Error()
			owner.teamExit.mu.Lock()
			owner.loadReportsLocked()[rec.Key] = rec
			owner.teamExit.mu.Unlock()
			noteExitOutcome(ctx, func(outcome *exitOutcome) { outcome.dropped = "cannot persist report for acceptance: " + err.Error() })
		}
		return false
	}
	heldImgs, heldFiles := takeWorkspaceImages(sessionKey, boundTime(item)), takeWorkspaceFiles(sessionKey, boundTime(item), false)
	heldReportImages.mu.Lock()
	heldReportImages.m[rec.Key] = heldImgs
	heldReportImages.files[rec.Key] = heldFiles
	heldReportImages.mu.Unlock()
	queued := false
	show := false
	if lead != nil && lead.timerScheduler != nil {
		silent := true
		job := &TimerJob{
			ID: GenerateTimerID(), Project: lead.name, SessionKey: p.Name() + ":" + parent,
			ScheduledAt: time.Now(), CreatedAt: time.Now(), Silent: &silent, ReplyBoard: hid, ReportID: rec.Key,
			Prompt:      thinAcceptPrompt(e.dataDir, channelLabel(p.Name(), ws), bot, body, check, item, goalOfStep(e, hid), rec.Waiting, show) + swapVerifyPromptNote(swapVerifyAuthority(e, item)) + passNextLine(lead, p.Name(), item, rec),
			Description: "工作区汇报待验收 #" + fmt.Sprint(hid),
		}
		// #2371: the acceptor's chat may be its light tier; the review turn runs on a strong model
		// that did not do the work (ExecuteTimerJob switches the session before the turn).
		if rec.Closure != nil {
			job.OwnerOnly = true
			job.Model = taskReviewTierModelID(*item)
			job.Model = independentGoalModel(lead, job, rec.Closure.Worker)
			job.ID = rec.JobID
			job.Prompt = goalReviewPrompt(owner, rec, check)
		} else {
			job.Model = lead.tiers.acceptModel(lead.agent, item, e.currentSessionModel(sessionKey, e.agent))
		}
		job.Prompt += heldMediaPrompt(saveHeldMedia(e.dataDir, hid, heldImgs, heldFiles), body)
		if refGated(item) {
			// attachments of a task done after an original are withheld on a plain pass
			// (deliverHeldReport): the lead must be told the one way they go out
			job.Prompt += refLeadPrompt(hid)
		}
		if batch {
			job.Prompt += "\n这是分批交回：只验本批交付，放行不会关卡；任务和工作区保留，最终交回后才结束整件活。\n"
		}
		if rec.Closure != nil && job.Model == "" {
			slog.Warn("goal acceptance needs a different model", "board", hid)
		} else if err := lead.timerScheduler.addJob(job, rec.Closure != nil); err != nil {
			slog.Error("report accept: waking the lead failed", "board_item", hid, "error", err)
		} else {
			queued = true
			owner.teamExit.mu.Lock()
			if cur := owner.loadReportsLocked()[rec.Key]; cur != nil {
				cur.JobID = job.ID
				owner.saveReportsLocked()
			}
			owner.teamExit.mu.Unlock()
		}
	}
	acceptor := ""
	if queued {
		acceptor = lead.name
	}
	// the event layer (cron_event.go): any `bothouse cron add --event workspace.report` job runs
	e.fireTrigger(TriggerEvent{Name: EventWorkspaceReport, Text: body, Fields: map[string]string{
		"board": fmt.Sprint(hid), "short": teamTaskBoardShort(*item), "dispatcher": item.Dispatcher,
		"chat": p.Name() + ":" + parent, "workspace": ws, "acceptor": acceptor, "batch": fmt.Sprint(batch),
	}})
	if !batch {
		e.endWorkspaceTask(p.Name()+":"+parent, sessionKey, team.ExitKindReport, hid, body)
	}
	queueReportStage(owner, rec, MsgStageReview)
	if !queued {
		slog.Warn("report accept: no lead to accept the report; keeping it pending", "board_item", hid, "workspace", ws)
		return reportAcceptanceException(owner, rec.Key, "acceptance_unavailable")
	}
	slog.Info("team exit: report held for the lead's acceptance", "board_item", hid, "workspace", ws, "parent", parent, "lead", lead.name)
	return true
}

// dispatcherAcceptNote heads the wake of the role that dispatched the task: it accepts, and when the
// report falls short of what the user asked it sends the next round itself instead of closing it to its
// own handoff (user 11-25 「我让你自己根据意见迭代，你没迭代，直接停了」).
const dispatcherAcceptNote = "（这件活是你派的：验收归派活人，也就是你。照用户原话验，不照你写的交接验；" +
	"用户原话要的结果没做到就退回或接着派下一轮，不要停在这份交回。结论里写「没看完」「没过关」「等谁定」，系统会拒绝放行。放行或退回都由你来。）\n"

func boundTime(item *teamTaskBoardItem) time.Time {
	if item == nil {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339Nano, item.Bound)
	return t
}

// reportAcceptor is who accepts a workspace's report of item: the dispatcher on the board row when
// that role runs here and can speak on platform, else the team lead. User 11-24: 「验收权跟派活人走」
// — #1921's reports (12:21, 12:57) went only to the configured lead (鲸鱼娘); the dispatcher (橘),
// who had promised to look, was never woken.
// A dispatcher that is e itself (its workspace session wrote the report) still accepts: the wake
// goes to its chat session, a different context from the workspace that did the work, and it is the
// one who knows what the user asked for and carries the next round (user 11-25 「返回为什么你没接收」
// — #1996 was dispatched by 橘 and done in 橘's workspace; #2193 had sent it to 鲸鱼娘, who closed it
// to the handoff, and 橘 never iterated on the reviews as the user wanted).
func (e *Engine) reportAcceptor(platform string, item *teamTaskBoardItem) *Engine {
	if target, active := swapVerifyAcceptor(e, platform, item); active {
		return target
	}
	if item != nil && item.Dispatcher != "" {
		for _, x := range e.watchEngines() {
			if x.name == item.Dispatcher && x.lookupReadyPlatform(platform) != nil && x.timerScheduler != nil {
				return x
			}
		}
	}
	return e.reportLead(platform)
}

// reportLead is the team lead engine that can speak on platform; nil when there is none.
func (e *Engine) reportLead(platform string) *Engine {
	for _, x := range e.watchEngines() {
		if x.isTeamLead() && x.lookupReadyPlatform(platform) != nil {
			return x
		}
	}
	return nil
}

// heldHeadlineText is the 📬 headline of a released report; unchecked marks one the lead never
// judged on its first line.
func heldHeadlineText(name, hline string, unchecked bool) string {
	text := exitHeadlineText(team.ExitKindReport, name, hline, "")
	if unchecked {
		head, rest, _ := strings.Cut(text, "\n")
		text = head + "（" + leadUncheckedMark + "）\n" + rest
	}
	return text
}

// waitAfter: how long a waiting task stays parked; 0 for a report that is not waiting outside.
func waitAfter(waiting bool, after time.Duration) time.Duration {
	if !waiting {
		return 0
	}
	return after
}

// reportHeldForLead: board item hid has a report held for the lead of platform that is neither
// posted nor ended yet.
func (e *Engine) reportHeldForLead(platform string, hid int) bool {
	if item := e.boardItemByID(hid); item != nil {
		return e.heldReportThisRound(platform, *item) != nil
	}
	return e.heldReportOnAcceptor(platform, nil, hid) != nil
}

// heldReportOnAcceptor: the report for hid held on whoever may have taken it — the acceptor as e
// sees it, else the lead. e need not be the engine that wrote the report: when the dispatcher wrote
// it, the hold sits on the lead while e's reportAcceptor still names the dispatcher.
func (e *Engine) heldReportOnAcceptor(platform string, item *teamTaskBoardItem, hid int) *pendingReport {
	// then every engine: an engine that cannot see the board row (item nil) still finds a hold its
	// dispatcher keeps (#1999: the dispatcher accepts even when it wrote the report).
	owners := append([]*Engine{e.reportAcceptor(platform, item), e.reportLead(platform), e}, e.watchEngines()...)
	for _, owner := range owners {
		if owner == nil {
			continue
		}
		if rec := owner.heldReportFor(hid); rec != nil {
			return rec
		}
	}
	return nil
}

// heldReportFor is the newest held, undelivered record for board item hid on this engine.
func (e *Engine) heldReportFor(hid int) *pendingReport {
	e.teamExit.mu.Lock()
	defer e.teamExit.mu.Unlock()
	var held []*pendingReport
	for _, rec := range e.loadReportsLocked() {
		if rec != nil && rec.Held && !rec.delivered() && rec.Board == hid {
			held = append(held, rec)
		}
	}
	if len(held) == 0 {
		return nil
	}
	sort.Slice(held, func(i, j int) bool { return held[i].CreatedAt.After(held[j].CreatedAt) })
	cp := *held[0]
	return &cp
}

// rejectHeldReport ends a held report without posting it (the lead sent the work back).
func (e *Engine) rejectHeldReport(key, why string) bool {
	if !e.endHeldReportAs(key, "打回："+why, true) {
		return false
	}
	e.teamExit.mu.Lock()
	var cp pendingReport
	if rec := e.loadReportsLocked()[key]; rec != nil {
		cp = *rec
	}
	e.teamExit.mu.Unlock()
	// the user saw the product marked 验收中: the verdict follows in the same channel
	recordTeamTaskRework(e.dataDir, cp.Board, cp.Key+cp.CreatedAt.String(), cp.DeliveredAt)
	if cp.ShownAt.IsZero() {
		queueReportStage(e, &cp, reworkStage(why))
	} else {
		go tellShownRejected(e, cp, why)
	}
	return true
}

// heldWaitExpired: the verdict of a progress report (等外部) the lead did not judge in time.
const heldWaitExpired = "中间进度（等外部）主角色没在时限内验，不贴；活到点接着做，做完的汇报再验"

// dropHeldReport ends a held report without posting it because nothing is left to accept (#1378).
func (e *Engine) dropHeldReport(key, why string) bool {
	e.teamExit.mu.Lock()
	var jobID string
	var board int
	if rec := e.loadReportsLocked()[key]; rec != nil {
		jobID, board = rec.JobID, rec.Board
	}
	e.teamExit.mu.Unlock()
	if !e.endHeldReport(key, "撤销："+why) {
		return false
	}
	go e.tellAcceptTurnWithdrawn(jobID, board, why)
	return true
}

// heldReportWaiting: the held record key is a progress report on a task waiting outside.
func (e *Engine) heldReportWaiting(key string) bool {
	e.teamExit.mu.Lock()
	defer e.teamExit.mu.Unlock()
	rec := e.loadReportsLocked()[key]
	return rec != nil && rec.Waiting
}

// heldReportSuperseded says why a held report has nothing left to accept, or "": its board item
// was closed after the hold (board done), bound to a workspace again (th again), or
// the same handoff notes went to a newer item (a fresh th give). #1378: the lead closed #1376
// and handed its notes on as #1377, and the held report still went out 「主角色未验收」 10 minutes later.
func (e *Engine) heldReportSuperseded(key string) string {
	e.teamExit.mu.Lock()
	rec := e.loadReportsLocked()[key]
	var cp pendingReport
	if rec != nil {
		cp = *rec
	}
	e.teamExit.mu.Unlock()
	if rec == nil || cp.Board <= 0 {
		return ""
	}
	item := e.boardItemByID(cp.Board)
	if why := reportExecutionBlock(e, cp.Board, item, cp.HeldBound); why != "" {
		return why
	}
	if item == nil {
		return ""
	}
	if item.DoneAt != "" && item.AutoPruned == "" && !cp.HeldDone && !returnedThisBind(item) {
		return fmt.Sprintf("#%d 在任务板上已结束（%s）", cp.Board, item.DoneAt)
	}
	where := strings.TrimSpace(item.Where)
	if where == "" || strings.Contains(where, "://") {
		return ""
	}
	dir := e.teamStatusDir()
	if dir == "" {
		return ""
	}
	for _, it := range readTeamTaskBoard(dir) {
		if it.ID == cp.Board || strings.TrimSpace(it.Where) != where {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, it.Bound); err == nil && t.After(cp.CreatedAt) {
			return fmt.Sprintf("同一份交接已由 #%d 接着做", it.ID)
		}
	}
	return ""
}

func reportExecutionBlock(engine *Engine, board int, item *teamTaskBoardItem, heldBound string) string {
	if item != nil {
		if followHalted(*item) {
			return fmt.Sprintf("#%d 已暂停或变更要求，旧结果不能放行", board)
		}
		if heldBound != "" && item.Bound != "" && item.Bound != heldBound {
			return fmt.Sprintf("#%d 已重新交给工作区接着做", board)
		}
	}
	if goal := goalOfStep(engine, board); goal != nil && followHalted(*goal) {
		return fmt.Sprintf("目标 #%d 已叫停，不能放行 #%d", goal.ID, board)
	}
	return ""
}

// returnedThisBind: the item was closed by this handback itself (board returned stamps returned_at
// and moves it to board-done.jsonl right after the hold), not by the lead or a new handoff. #1382:
// #1377's normal final report was withdrawn 11 s after the hold as 「已结束」 and th ok found nothing.
func returnedThisBind(item *teamTaskBoardItem) bool {
	if item.ReturnedAt.IsZero() {
		return false
	}
	bound, err := time.Parse(time.RFC3339Nano, item.Bound)
	return err != nil || !item.ReturnedAt.Before(bound)
}

// endHeldReport ends a held report unposted with verdict.
func (e *Engine) endHeldReport(key, verdict string) bool {
	return e.endHeldReportAs(key, verdict, false)
}

func (e *Engine) endHeldReportAs(key, verdict string, rejected bool) bool {
	e.teamExit.mu.Lock()
	rec := e.loadReportsLocked()[key]
	if rec == nil || !rec.Held || rec.delivered() || rec.sending {
		e.teamExit.mu.Unlock()
		return false
	}
	rec.Verdict = verdict
	rec.Rejected = rejected
	rec.Superseded = !rejected
	rec.DeliveredAt = time.Now()
	e.saveReportsLocked()
	e.teamExit.mu.Unlock()
	heldReportImages.mu.Lock()
	delete(heldReportImages.m, key)
	delete(heldReportImages.files, key)
	heldReportImages.mu.Unlock()
	slog.Info("report accept: held report ended; not posted", "board_item", rec.Board, "workspace", rec.Workspace, "verdict", truncateStr(verdict, 200))
	return true
}

// errHeldReportSending: another call is posting this held report right now; it ends the record and closes the item.
var errHeldReportSending = errors.New("held report is being posted by another call")

// deliverHeldReport publishes a held report after acceptance. An unchecked attempt records an exception.
// carried: content hashes of the files the lead sends itself with this pass; they are not posted here too.
func (e *Engine) deliverHeldReport(key, verdict string, unchecked bool, carried ...string) (deliveryErr error) {
	if unchecked {
		reportAcceptanceException(e, key, "acceptance_timeout")
		return nil
	}
	defer func() {
		if deliveryErr != nil && !errors.Is(deliveryErr, errHeldReportSending) {
			reportAcceptanceException(e, key, "delivery_failed")
		}
	}()
	e.teamExit.mu.Lock()
	rec := e.loadReportsLocked()[key]
	if rec != nil && rec.Held && !rec.delivered() && rec.sending {
		e.teamExit.mu.Unlock()
		return errHeldReportSending
	}
	if rec == nil || !rec.Held || rec.delivered() {
		e.teamExit.mu.Unlock()
		return errors.New("交回已经失效，未投递")
	}
	rec.sending = true
	cp := *rec
	e.teamExit.mu.Unlock()
	defer func() {
		e.teamExit.mu.Lock()
		rec.sending = false
		e.teamExit.mu.Unlock()
	}()
	if why := reportExecutionBlock(e, cp.Board, e.boardItemByID(cp.Board), cp.HeldBound); why != "" {
		return errors.New(why)
	}
	boardItem := e.boardItemByID(cp.Board)
	if err := checkSwapVerifyOwner(e, boardItem); err != nil {
		return err
	}
	if err := checkSwapVerifyPass(e, &cp, cp.Board, swapVerifyPassActor(e, boardItem, cp.PassedBy), ""); err != nil {
		return err
	}
	if cp.Closure != nil {
		if cp.Closure.Reviewer == "" || !cp.Closure.current(e) {
			return errors.New("goal review is missing or superseded")
		}
		if cp.Closure.Result == "stage" {
			cp.Batch = true
		}
	}
	if cp.Whole {
		return deliverWholeReport(e, rec, cp)
	}
	if cp.StageReport != "" {
		if cp.Closure == nil || !stepSourceCurrent(e, &cp, e.boardItemByID(cp.Board)) {
			return errors.New("已送达的阶段材料与子步骤交接不符")
		}
		e.teamExit.mu.Lock()
		defer e.teamExit.mu.Unlock()
		before := *rec
		rec.Verdict, rec.Batch, rec.DeliveredAt = verdict, cp.Batch, e.teamExit.reports[cp.StageReport].DeliveredAt
		rec.GoalPending, rec.LastError, rec.Exception = true, "", ""
		if err := e.saveReportsLocked(); err != nil {
			*rec = before
			return err
		}
		return nil
	}
	stageText := ""
	if cp.Closure != nil && postsStageConclusion(&cp, &cp.Closure.goalDecision) {
		conclusion, refusal := stageConclusion(&cp)
		if refusal != nil {
			return errors.New(refusal.text(e.i18n))
		}
		stageText = stageAcceptanceText(e.i18n, conclusion, cp.Closure.Remaining)
	}
	ctx, err := e.turnOutputContext(cp.Authorization)
	if err != nil {
		return fmt.Errorf("restore report authority: %w", err)
	}
	var p Platform
	for _, x := range e.platforms {
		if x != nil && x.Name() == cp.Platform {
			p = x
			break
		}
	}
	if p == nil {
		return fmt.Errorf("platform %q not available", cp.Platform)
	}
	rcr, ok := p.(ReplyContextReconstructor)
	if !ok {
		return fmt.Errorf("platform %q cannot rebuild a reply context", cp.Platform)
	}
	rc, err := rcr.ReconstructReplyCtx(cp.Platform + ":" + cp.Chat)
	if err != nil {
		return fmt.Errorf("chat %s unreachable: %w", cp.Chat, err)
	}
	rc = e.recordReplyTask(p, rc, cp.Board)
	item := e.boardItemByID(cp.Board)
	ref := refGated(item)
	paths := privateReportPaths(e, &cp)
	if len(cp.ApprovedPaths) > 0 && (ref || len(paths) == 0) {
		return errors.New("cannot confirm approved private document destination")
	}
	if !ref && (len(paths) > 0 || cp.DocumentRoot != "") {
		if len(paths) == 0 {
			return errors.New("无法确认原私聊，未发送成品")
		}
		if err := deliverReportDocuments(ctx, e, p, rc, rec, paths); err != nil {
			e.teamExit.mu.Lock()
			rec.Attempts++
			rec.LastError = err.Error()
			e.saveReportsLocked()
			e.teamExit.mu.Unlock()
			return err
		}
	}
	// 12-08 quant channel: the 📬 card (text and its attachments) is bridge output, not a reply to
	// the user; a chat with a log channel (Discord aux_channels) gets it there.
	rc = markSystemNotice(p, rc)
	name := fmt.Sprintf("#%d", cp.Board)
	if item != nil {
		name = teamTaskBoardShort(*item)
	}
	text := spaceExitLines(heldHeadlineText(name, cp.Headline, unchecked))
	if stageText != "" {
		text = fmt.Sprintf("%s：%s", name, stageText)
	}
	// #1897: a reference task's attachments go out only through th ok's judge against the original.
	withhold := ref
	refNote := ""
	if ref {
		heldReportImages.mu.Lock()
		n := len(heldReportImages.m[key]) + len(heldReportImages.files[key])
		heldReportImages.mu.Unlock()
		// what the lead sends itself with this pass (th ok <files>) was judged and is not withheld
		if n += len(reportNamedImages(cp.Body)) + len(exitFilesFor(cp.Session, cp.Body, item, nil, false)) - len(carried); n > 0 {
			note := refWithheldNote
			refNote = fmt.Sprintf(note, n)
			text += "\n" + refNote
			slog.Info("report accept: reference task attachments", "board_item", cp.Board, "attachments", n, "withheld", withhold)
		}
	}
	_, detail := team.ExitSplit(cp.Body)
	chatText, forumRC := e.taskForumExitText(ctx, p, cp.Session, cp.Board, text, detail, false)
	forumSuffix := ""
	if strings.HasPrefix(chatText, text) {
		forumSuffix = chatText[len(text):]
	}
	if line := heldReleaseLine(cp, name, unchecked); line != "" && !cp.Waiting && !cp.Batch && !cp.Failed {
		// Summary and links were already posted to this chat marked 「验收中」; emit only the
		// verdict line (plus any reference note and forum link) so content is not duplicated.
		chatText = line
		if refNote != "" {
			chatText += "\n" + refNote
		}
		chatText += forumSuffix
	} else if done := chatDoneText(name, text, unchecked, cp.Waiting || cp.Batch || cp.Failed); done != "" && strings.HasPrefix(chatText, text) {
		// #1965 ③做完: the chat gets the result first, without the background; the forum post and
		// task thread keep the whole four parts.
		chatText = done + forumSuffix
	}
	inForum := forumRC != nil
	linked := inForum && strings.Contains(forumSuffix, "](https://") && strings.HasSuffix(chatText, forumSuffix)
	chatKey := cp.Platform + ":" + cp.Chat
	cardOnly := cp.Closure != nil && cp.Closure.MilestoneGoal != 0 && (cp.Closure.Result == "stage" || cp.Closure.Board != cp.Closure.MilestoneGoal) && len(cp.ApprovedPaths) == 0 && refNote == "" && len(carried) == 0 && hasMilestoneCard(taskBoardDir(e), e.boardItemByID(cp.Closure.MilestoneGoal), chatKey)
	// The result reaches the person who set the task: the chat post opens with their mention (#988);
	// the task thread and forum keep the text without it.
	mentionPrefix, mentionUser := e.prepareAssignerMention(p, chatKey, item, "")
	if cardOnly {
		mentionUser = ""
		mentionPrefix = ""
	}
	if linked && refNote == "" {
		summary := strings.TrimSuffix(chatText, forumSuffix)
		budget := linkedReportSummaryBudget(p, cp, summary, forumSuffix, mentionPrefix, verdict)
		chatText = truncateLinkedSummary(summary, budget) + forumSuffix
	}
	chatText = cp.releaseText(chatText, verdict)
	if len(cp.ApprovedPaths) > 0 {
		files := make([]string, 0, len(cp.ApprovedPaths))
		for _, path := range cp.ApprovedPaths {
			files = append(files, filepath.Base(path))
		}
		chatText = e.i18n.Tf(MsgPrivateDocumentsDelivered, strings.Join(files, ", "))
		linked = false
	}
	addressed := mentionPrefix + chatText
	sendCtx := ctx
	if mentionUser != "" {
		sendCtx = WithAllowHumanMentions(ctx, mentionUser)
	}
	if cardOnly {
		mentionUser = ""
	} else if linked && cp.Authorization == nil && !cp.Waiting && !cp.Batch && refNote == "" && len(carried) == 0 {
		err = acceptedResults.post(sendCtx, p, rc, resultDestination{e, chatKey, mentionUser}, cp.Board, chatText)
	} else {
		err = e.sendRenderedWithContext(sendCtx, p, rc, addressed)
	}
	if err != nil {
		e.teamExit.mu.Lock()
		rec.Attempts++
		rec.LastError = err.Error()
		e.saveReportsLocked()
		e.teamExit.mu.Unlock()
		return err
	}
	recordTeamTaskInterruption(e.dataDir, cp.Board, cp.Key+cp.CreatedAt.String(), time.Now())
	trackDeployReport(e, item, cp)
	if mentionUser != "" {
		e.recordHumanMention(chatKey, mentionUser, cp.Board)
	}
	// The 「材料逐条：」 block follows an accepted result in the channel.
	if !cardOnly && !linked && len(cp.ApprovedPaths) == 0 {
		e.postChatItems(sendCtx, p, rc, cp.Body)
	}
	heldReportImages.mu.Lock()
	imgs, files := heldReportImages.m[key], heldReportImages.files[key]
	delete(heldReportImages.m, key)
	delete(heldReportImages.files, key)
	heldReportImages.mu.Unlock()
	// Attachments go where the user reads the result: the chat channel, also when the text has a
	// task forum post (#1888: #1885's video went only into the forum post, archived a second later).
	if !withhold && len(cp.ApprovedPaths) == 0 {
		skip := map[string]bool{}
		for _, sum := range carried {
			skip[sum] = true
		}
		e.postHeldImages(ctx, p, rc, cp.Chat, cp.Board, imgs, cp.Body, skip)
		outgoing := exitFilesFor(cp.Session, cp.Body, item, files, false)
		if len(paths) > 0 {
			outgoing = slices.DeleteFunc(outgoing, func(file FileAttachment) bool { return !isMediaFile(file) })
		}
		e.postExitFiles(ctx, p, rc, exitImageChat(p.Name(), cp.Chat), cp.Board, outgoing, skip)
	}
	if !cp.Batch {
		e.exitMarkPosted(team.ExitKindReport, cp.Board, cp.Headline)
		if cp.Board > 0 {
			e.markExitReported(cp.Board) // posted: only a final report completes the handoff
		}
	}
	e.teamExit.mu.Lock()
	rec.Verdict = verdict
	rec.DeliveredAt = time.Now()
	rec.GoalPending = rec.Closure != nil
	rec.Batch = cp.Batch
	rec.LastError = ""
	rec.Exception = ""
	e.saveReportsLocked()
	e.teamExit.mu.Unlock()
	if !inForum {
		e.taskPoster().post(ctx, p, cp.Session, taskPostStage, text)
		e.taskPoster().postBoard(cp.Board, joinExitDetail(text, detail))
	}
	if !cp.Waiting && cp.Closure == nil {
		if broker := e.roleEvents.Load(); broker != nil && !cp.Failed && !ref && len(paths) > 0 {
			broker.publish(RoleEvent{Type: "celebrate", Status: "celebrate", Category: "delivery",
				RoleKey: "bridge:" + e.name, SessionKey: chatKey, Time: time.Now().UTC()})
		}
		passer := reportPasser(e, cp.Platform, cp.PassedBy, item)
		wakeAssignerOnPass(e, passer, chatKey, cp.Board, item, verdict, cp.Body, false, !cp.Batch)
	}
	slog.Info("report accept: report posted", "board_item", cp.Board, "workspace", cp.Workspace, "parent", cp.Chat, "unchecked", unchecked, "verdict", truncateStr(verdict, 200))
	return nil
}

// postHeldImages posts, in chat channel parent, the images kept with the held report, then those
// its text names that are not another chat channel's (namedImagesOfChat, team_exit_images.go).
func (e *Engine) postHeldImages(ctx context.Context, p Platform, rc any, parent string, boardID int, kept []ImageAttachment, body string, skip map[string]bool) {
	chat := exitImageChat(p.Name(), parent)
	all := append(append([]ImageAttachment{}, kept...), namedImagesOfChat(e.dataDir, chat, reportNamedImages(body))...)
	all = unpostedImages(unpostedImages(all, postedMedia(e.dataDir, chat, boardID)), skip)
	if len(all) == 0 {
		return
	}
	sender, ok := p.(ImageSender)
	if !ok {
		return
	}
	seen := map[string]bool{}
	var sent []ImageAttachment
	for _, img := range all {
		k := img.FileName + fmt.Sprint(len(img.Data))
		if seen[k] {
			continue
		}
		seen[k] = true
		if err := authorizedOutput(ctx, func() error { return sender.SendImage(ctx, rc, img) }); err != nil {
			slog.Warn("report accept: image post failed", "file", img.FileName, "error", err)
			continue
		}
		sent = append(sent, img)
		notePostedMedia(e.dataDir, chat, boardID, mediaSum(img.Data))
	}
	noteExitImagesShown(e.dataDir, chat, sent)
	slog.Info("report accept: images posted with the report in the chat channel", "chat", chat, "images", len(sent), "of", len(seen))
}

// saveHeldMedia keeps a copy of what the workspace sent with a held report where the lead can open
// it, so the lead looks at the deliverable itself instead of searching the workspace (#1888).
// Re-handbacks on the same task clear stale files from previous rounds first (#2130).
func saveHeldMedia(dataDir string, hid int, imgs []ImageAttachment, files []FileAttachment) []string {
	if dataDir == "" || hid <= 0 {
		return nil
	}
	dir := filepath.Join(dataDir, "team", "held-media", fmt.Sprint(hid))
	if entries, err := os.ReadDir(dir); err == nil {
		for _, ent := range entries {
			if err := os.RemoveAll(filepath.Join(dir, ent.Name())); err != nil {
				slog.Warn("report accept: cannot remove stale held attachment", "board_item", hid, "file", ent.Name(), "error", err)
			}
		}
	}
	if len(imgs)+len(files) == 0 {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		slog.Warn("report accept: cannot keep the held attachments for the lead", "board_item", hid, "error", err)
		return nil
	}
	var out []string
	save := func(name string, data []byte) {
		name = filepath.Base(name)
		if name == "." || name == "/" || len(data) == 0 {
			return
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o600); err == nil {
			out = append(out, path)
		}
	}
	for _, img := range imgs {
		save(img.FileName, img.Data)
	}
	for _, f := range files {
		save(f.FileName, f.Data)
	}
	return out
}

// heldMediaPrompt lists the held attachments for the lead, with one command that turns a video
// into a single contact sheet.
func heldMediaPrompt(paths []string, body string) string {
	seen := map[string]bool{}
	for _, p := range paths {
		seen[p] = true
	}
	for _, p := range reportImagePaths(body) {
		if !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n随交回的附件（用户会看到的就是这些，直接打开）：\n")
	for _, p := range paths {
		b.WriteString("- " + p + "\n")
		if strings.HasPrefix(mime.TypeByExtension(strings.ToLower(filepath.Ext(p))), "video/") {
			fmt.Fprintf(&b, "  视频不用播完，抽帧拼一张图看：ffmpeg -v error -i %q -vf \"fps=1/4,scale=400:-1,tile=4x3\" -frames:v 1 -y %q\n", p, p+".sheet.jpg")
		}
	}
	return b.String()
}

func (report pendingReport) releaseText(text, verdict string) string {
	if report.Closure != nil && report.Closure.Result == "stage" {
		return text
	}
	label := "验收通过"
	switch {
	case report.Failed:
		label = "任务未完成"
	case report.Waiting:
		label = "等待外部条件"
	case report.Batch:
		label = "分批进展"
	case strings.TrimSpace(verdict) == "":
		label = leadUncheckedMark
	case !report.ShownAt.IsZero():
		return text
	}
	head, rest, _ := strings.Cut(text, "\n")
	if (report.Failed || report.Batch) && strings.HasPrefix(head, "③做了一半") {
		return "③" + label + strings.TrimPrefix(text, "③做了一半")
	}
	header := head + "（" + label + "）"
	if rest != "" {
		return header + "\n" + rest
	}
	return header
}

// chatDoneText: the chat copy of a released report (#1965 ③, mock 「③做完【事件触发】第一步上线了……还差一步没做」):
// 「③做完【名】<做了什么>」, 「③做了一半」 for a report still waiting outside, then 要你做的 and 我加的 only
// when they say something, then any lines after the four parts (attachment notes). full is the
// spaced four-part post (spaceExitLines); "" when it has no 【做了什么】 to lead with.
func chatDoneText(name, full string, unchecked, waiting bool) string {
	var did, ask, added, give string
	var rest []string
	inGive := false
	var giveBlock team.GiveBlock
	for _, l := range strings.Split(full, "\n") {
		t := strings.TrimSpace(l)
		switch {
		case t == "":
			inGive = false
		case strings.HasPrefix(t, exitPrefix) || strings.HasPrefix(t, "【背景】"):
			inGive = false
		case strings.HasPrefix(t, "【做了什么】"):
			inGive = false
			did = strings.TrimSpace(strings.TrimPrefix(t, "【做了什么】"))
		case strings.HasPrefix(t, "【要你做的】"):
			inGive = false
			ask = strings.TrimSpace(strings.TrimPrefix(t, "【要你做的】"))
		case strings.HasPrefix(t, "【我加的】"):
			inGive = false
			added = strings.TrimSpace(strings.TrimPrefix(t, "【我加的】"))
		case strings.HasPrefix(t, "【给你的】"):
			inGive = true
			give = strings.TrimSpace(strings.TrimPrefix(t, "【给你的】"))
			giveBlock = team.NewGiveBlock(give)
		case inGive && giveBlock.Accept(t):
			if give == "" {
				give = t
			} else {
				give += "\n" + t
			}
		default:
			inGive = false
			rest = append(rest, t)
		}
	}
	if did == "" {
		return ""
	}
	head := "③做完"
	if waiting {
		head = "③做了一半"
	}
	out := head + "【" + name + "】" + did
	if unchecked {
		out = head + "【" + name + "】（" + leadUncheckedMark + "）" + did
	}
	nothing := func(s string) bool {
		s = strings.Trim(strings.TrimSpace(strings.TrimLeft(s, "-*• ")), "。.！!")
		return s == "" || s == "没有" || s == "无"
	}
	if !nothing(ask) {
		out += "\n要你做的：" + ask
	}
	if !nothing(give) {
		if strings.Contains(give, "\n") {
			out += "\n给你的：\n" + give
		} else {
			out += "\n给你的：" + give
		}
	}
	if !nothing(added) {
		out += "\n我加的：" + added
	}
	for _, r := range rest {
		out += "\n" + r
	}
	return out
}

// goalOfStep: the open goal on the board whose steps include hid (board.py goal_of_step), nil if none.
// A package function: Engine is at its method ceiling (engine_shape_test.go).
func goalOfStep(e *Engine, hid int) *teamTaskBoardItem {
	if e.team == nil || hid <= 0 {
		return nil
	}
	return goalOfStepIn(readTeamTaskBoardFile(e.team.dir, team.TaskBoardFile), hid)
}

func goalOfStepIn(items []teamTaskBoardItem, hid int) *teamTaskBoardItem {
	for i := range items {
		if items[i].Goal && slices.Contains(items[i].GoalSteps, hid) {
			return &items[i]
		}
	}
	return nil
}

func utf16Len(s string) int {
	return len(utf16.Encode([]rune(s)))
}

func runeUTF16Prefix(runes []rune) []int {
	prefix := make([]int, len(runes)+1)
	for i, r := range runes {
		units := 1
		if utf16.RuneLen(r) == 2 {
			units = 2
		}
		prefix[i+1] = prefix[i] + units
	}
	return prefix
}

func linkedReportSummaryBudget(p Platform, cp pendingReport, summary, forumSuffix, mentionPrefix, verdict string) int {
	ceiling := linkedReportDigestMaxUTF16
	if poster, ok := p.(interface{ TaskPostLimit() int }); ok {
		if limit := poster.TaskPostLimit(); limit > 0 && limit < ceiling {
			ceiling = limit
		}
	}
	probe := "x"
	if strings.HasPrefix(summary, "③做了一半") {
		probe = "③做了一半"
	}
	releaseDelta := max(0, utf16Len(cp.releaseText(probe, verdict))-utf16Len(probe))
	return ceiling - linkedReportDigestSepUTF16 - utf16Len(mentionPrefix) - utf16Len(forumSuffix) - releaseDelta
}

// truncateLinkedSummary caps a forum-linked handback summary at maxUTF16 UTF-16 code units
// without cutting inside Markdown links, bare URLs, inline code spans, or mid-sentence text.
func truncateLinkedSummary(s string, maxUTF16 int) string {
	if maxUTF16 <= 0 {
		return ""
	}
	runes := []rune(s)
	u16 := runeUTF16Prefix(runes)
	if u16[len(runes)] <= maxUTF16 {
		return s
	}
	if maxUTF16 < 2 {
		return "…"
	}
	limitUTF16 := maxUTF16 - 1 // reserve 1 UTF-16 unit for trailing "…"
	cut := sort.Search(len(runes), func(i int) bool { return u16[i+1] > limitUTF16 })
	spans := protectedSummarySpans(runes)

	for _, sp := range spans {
		if sp[0] < cut && cut < sp[1] {
			cut = sp[0]
			break
		}
	}

	minCut := summaryBodyStart(runes, cut)
	if best, keepTrail := bestSummaryBoundary(runes, spans, minCut, cut); best > minCut {
		if prefix := trimSummaryPrefix(runes, spans, best, keepTrail); prefix != "" {
			return prefix + "…"
		}
	}

	fallback := trimFallbackBoundary(runes, spans, minCut, cut)
	return trimSummaryPrefix(runes, spans, fallback, false) + "…"
}

func inSummarySpans(spans [][2]int, pos int) bool {
	return slices.ContainsFunc(spans, func(sp [2]int) bool { return sp[0] <= pos && pos < sp[1] })
}

func trimSummaryPrefix(runes []rune, spans [][2]int, end int, keepTrail bool) string {
	for end > 0 && strings.ContainsRune(" \t\r\n", runes[end-1]) {
		end--
	}
	if !keepTrail {
		for end > 0 && strings.ContainsRune(" \t\r\n，；：、,;:-", runes[end-1]) && !inSummarySpans(spans, end-1) {
			end--
		}
	}
	return string(runes[:end])
}

func summaryBodyStart(runes []rune, cut int) int {
	for i := 0; i+1 < cut; i++ {
		if runes[i] == '\n' && runes[i+1] == '\n' {
			return i + 2
		}
	}
	return 0
}

func protectedSummarySpans(runes []rune) [][2]int {
	var spans [][2]int
	for i := 0; i < len(runes); {
		switch {
		case runes[i] == '`':
			if end := scanInlineCodeSpan(runes, i); end > i {
				spans = append(spans, [2]int{i, end})
				i = end
				continue
			}
		case runes[i] == '[':
			if end := scanMarkdownLinkSpan(runes, i); end > i {
				spans = append(spans, [2]int{i, end})
				i = end
				continue
			}
		case hasRunePrefix(runes[i:], "https://") || hasRunePrefix(runes[i:], "http://"):
			end := scanBareURLSpan(runes, i)
			spans = append(spans, [2]int{i, end})
			i = end
			continue
		}
		i++
	}
	return spans
}

func scanInlineCodeSpan(runes []rune, start int) int {
	ticks := 0
	for start+ticks < len(runes) && runes[start+ticks] == '`' {
		ticks++
	}
	for i := start + ticks; i < len(runes) && runes[i] != '\n'; {
		if runes[i] != '`' {
			i++
			continue
		}
		run := 0
		for i+run < len(runes) && runes[i+run] == '`' {
			run++
		}
		if run == ticks {
			return i + run
		}
		i += run
	}
	return 0
}

func scanMarkdownLinkSpan(runes []rune, start int) int {
	closeBracket := -1
	for i := start + 1; i < len(runes) && runes[i] != '\n'; i++ {
		if runes[i] == ']' {
			closeBracket = i
			break
		}
	}
	if closeBracket < 0 || closeBracket+1 >= len(runes) || runes[closeBracket+1] != '(' {
		return 0
	}
	depth := 1
	for i := closeBracket + 2; i < len(runes) && !unicode.IsSpace(runes[i]); i++ {
		switch runes[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return 0
}

func scanBareURLSpan(runes []rune, start int) int {
	end := start
	parens := 0
	for end < len(runes) && !unicode.IsSpace(runes[end]) && !strings.ContainsRune("<>\"'，。；：！？（）【】「」、》《“”‘’", runes[end]) {
		if runes[end] == '(' {
			parens++
		} else if runes[end] == ')' {
			if parens == 0 {
				break
			}
			parens--
		}
		end++
	}
	for end > start {
		switch runes[end-1] {
		case '.', ',', ';', ':', '!', '?', ']':
			end--
		default:
			return end
		}
	}
	return end
}

func bestSummaryBoundary(runes []rune, spans [][2]int, minCut, cut int) (int, bool) {
	// Pass 1: prefer the latest newline or sentence terminator.
	for i := cut - 1; i > minCut; i-- {
		if inSummarySpans(spans, i) {
			continue
		}
		if runes[i] == '\n' {
			return i, false
		}
		if isSentenceEndAt(runes, i) {
			end := i + 1
			for end < cut && strings.ContainsRune("”’））」】)\"'", runes[end]) {
				end++
			}
			return end, true
		}
	}
	// Pass 2: fall back to the latest clause boundary or space.
	for i := cut - 1; i > minCut; i-- {
		if inSummarySpans(spans, i) {
			continue
		}
		if isClauseOrSpaceBoundary(runes, i) {
			return i, false
		}
	}
	return 0, false
}

func trimFallbackBoundary(runes []rune, spans [][2]int, minCut, cut int) int {
	if cut <= minCut || cut >= len(runes) {
		return cut
	}
	if !inSummarySpans(spans, cut) && continuesASCIITokenAt(runes, cut) {
		hasJoiner := false
		for k := cut - 1; k > minCut; k-- {
			if isASCIITokenJoiner(runes[k]) {
				hasJoiner = true
			}
			if !continuesASCIITokenAt(runes, k) {
				return k
			}
		}
		if hasJoiner || isASCIITokenJoiner(runes[cut]) || isASCIITokenJoiner(runes[cut-1]) {
			return minCut
		}
	}
	return cut
}

func isASCIITokenJoiner(r rune) bool {
	return r == '.' || r == ':' || r == '/' || r == '-'
}

func continuesASCIITokenAt(runes []rune, pos int) bool {
	if pos <= 0 || pos >= len(runes) {
		return false
	}
	prev, cur := runes[pos-1], runes[pos]
	if isASCIIWord(prev) && isASCIIWord(cur) {
		return true
	}
	if isASCIIWord(prev) && isASCIITokenJoiner(cur) && pos+1 < len(runes) && isASCIIWord(runes[pos+1]) {
		return true
	}
	return isASCIITokenJoiner(prev) && pos >= 2 && isASCIIWord(runes[pos-2]) && isASCIIWord(cur)
}

func hasRunePrefix(runes []rune, prefix string) bool {
	if len(runes) < len(prefix) {
		return false
	}
	for i, r := range prefix {
		if runes[i] != r {
			return false
		}
	}
	return true
}

func isSentenceEndAt(runes []rune, i int) bool {
	switch runes[i] {
	case '。', '！', '？':
		return true
	case '.', '!', '?':
		if i+1 >= len(runes) {
			return true
		}
		next := runes[i+1]
		return !isASCIIWord(next) && next != '/' && next != '_'
	default:
		return false
	}
}

func isClauseOrSpaceBoundary(runes []rune, i int) bool {
	switch runes[i] {
	case '；', '，', '：', '、', ' ', '\t':
		return true
	case ';':
		return true
	case ',', ':':
		return i+1 >= len(runes) || !isASCIIWord(runes[i+1])
	default:
		return false
	}
}

func isASCIIWord(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_'
}
