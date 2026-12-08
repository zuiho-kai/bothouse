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

	"github.com/chenhg5/cc-connect/core/team"
)

// A workspace's text [report] goes to the chat lead before the user sees it, like ws-up's
// attachments (user 11-09 「我都说工作群返回你要看一眼，结果你他妈就图片跟视频，你看一眼文字你不看」;
// 11-08 #1223 「他给了你的时候你再看一下是否符合预期，然后看打回还是说重做」). The lead releases it
// with ws-pass --verdict (posted as the usual 📬 headline) or sends it back with ws-forward
// (nothing posted). A lead that does neither within leadAcceptTimeout gets the report posted
// as written with 「主角色未验收」 on its first line, so a report is never lost (10-29 「我这看不见」).

const (
	// leadAcceptTimeout: no verdict from the lead this long after the hold, the report is posted
	// unchecked. 来源：团队规矩「分发的活系统每10分钟看进展」、主角色手册「10 分钟砍活」的同一节奏；
	// teamReportRecoveryGrace（2 分钟）只防记录刚写、叫醒还没排上，不够主角色读交接逐条对。
	leadAcceptTimeout = 10 * time.Minute
	leadAcceptMark    = "【待主角色验收】"
	leadUncheckedMark = "主角色未验收"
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
// final handback and frees its workspace; a batch retains both. false: nothing was held (a duplicate, or no
// lead could be asked and the unchecked copy went out instead) — the caller does nothing more.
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
	// One handoff, one report: a repair turn's copy is not held while the first still waits for
	// the lead. Only a post counts as reported: a held report the lead sent back (ws-forward) is
	// ended unposted, and the reworked report after it is held again (#1491: #1489's second report
	// was dropped as 「already posted」 after the first was rejected).
	if e.exitReportedSinceBound(hid, item.Bound) || owner.heldReportFor(hid) != nil || e.exitPostedRecently(team.ExitKindReport, hid, hline) {
		slog.Info("team exit: report for this handoff already held or posted; not held again", "board_item", hid, "workspace", ws)
		return false
	}
	_, _, waiting := team.WaitExternalOf(body)
	batch := workspaceBatchReport(ctx)
	keyKind := team.ExitKindReport
	if batch {
		keyKind = exitKindBatch
	}
	rec := &pendingReport{
		Key:      reportKey(p.Name(), parent, ws, keyKind, hid, body),
		Platform: p.Name(), Chat: parent, Workspace: ws, Bot: bot,
		Kind: team.ExitKindReport, Body: body, Headline: hline, Board: hid,
		Session: sessionKey, CreatedAt: time.Now(), Held: true, Doubt: doubt,
		Waiting: waiting && !batch, Batch: batch, HeldBound: item.Bound, HeldDone: item.DoneAt != "" && item.AutoPruned == "",
	}
	if ok, err := owner.rememberReportErr(rec); err != nil || !ok {
		if err != nil {
			slog.Error("report accept: cannot persist the held report; posting it unchecked", "board_item", hid, "error", err)
			e.postUncheckedNow(ctx, p, rec, item)
		}
		return false
	}
	heldImgs, heldFiles := takeWorkspaceImages(sessionKey, boundTime(item)), takeWorkspaceFiles(sessionKey, boundTime(item), false)
	heldReportImages.mu.Lock()
	heldReportImages.m[rec.Key] = heldImgs
	heldReportImages.files[rec.Key] = heldFiles
	heldReportImages.mu.Unlock()
	queued := false
	show := lead != nil && lead.timerScheduler != nil && showHeldWanted(sessionKey, body, item, rec.Waiting, heldImgs, heldFiles)
	if lead != nil && lead.timerScheduler != nil {
		silent := true
		job := &TimerJob{
			ID: GenerateTimerID(), Project: lead.name, SessionKey: p.Name() + ":" + parent,
			ScheduledAt: time.Now(), CreatedAt: time.Now(), Silent: &silent, ReplyBoard: hid, ReportID: rec.Key,
			Prompt:      thinAcceptPrompt(e.dataDir, channelLabel(p.Name(), ws), bot, body, check, item, goalOfStep(e, hid), rec.Waiting, show),
			Description: "工作区汇报待验收 #" + fmt.Sprint(hid),
		}
		// #2371: the acceptor's chat may be its light tier; the review turn runs on a strong model
		// that did not do the work (ExecuteTimerJob switches the session before the turn).
		job.Model = lead.tiers.acceptModel(lead.agent, item, e.currentSessionModel(sessionKey, e.agent))
		job.Prompt += heldMediaPrompt(saveHeldMedia(e.dataDir, hid, heldImgs, heldFiles), body)
		if refGated(item) {
			// attachments of a task done after an original are withheld on a plain pass
			// (deliverHeldReport): the lead must be told the one way they go out
			job.Prompt += refLeadPrompt(hid)
		}
		if batch {
			job.Prompt += "\n这是分批交回：只验本批交付，放行不会关卡；任务和工作区保留，最终交回后才结束整件活。\n"
		}
		if err := lead.timerScheduler.AddJob(job); err != nil {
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
		if show {
			// the product goes to the user now, marked 验收中 (team_report_show.go); the verdict follows
			markDir := ""
			if e.dataDir != "" && hid > 0 {
				markDir = filepath.Join(e.dataDir, "team", "held-media", fmt.Sprint(hid))
			}
			showHeldReport(owner, ctx, p, rec.Key, markDir, heldImgs, heldFiles)
		}
	}
	// the event layer (cron_event.go): any `bothouse cron add --event workspace.report` job runs
	e.fireTrigger(TriggerEvent{Name: EventWorkspaceReport, Text: body, Fields: map[string]string{
		"board": fmt.Sprint(hid), "short": teamTaskBoardShort(*item), "dispatcher": item.Dispatcher,
		"chat": p.Name() + ":" + parent, "workspace": ws, "acceptor": acceptor, "batch": fmt.Sprint(batch),
	}})
	if !batch {
		e.endWorkspaceTask(p.Name()+":"+parent, sessionKey, team.ExitKindReport, hid, body)
	}
	if !queued {
		// No lead can look at it: the user still gets it, marked unchecked.
		slog.Warn("report accept: no lead to accept the report; posting it unchecked", "board_item", hid, "workspace", ws)
		if err := owner.deliverHeldReport(rec.Key, "", true); err != nil {
			slog.Error("report accept: unchecked post failed; record kept for recovery", "board_item", hid, "error", err)
		}
		return false
	}
	slog.Info("team exit: report held for the lead's acceptance", "board_item", hid, "workspace", ws, "parent", parent, "lead", lead.name)
	return true
}

// dispatcherAcceptNote heads the wake of the role that dispatched the task: it accepts, and when the
// report falls short of what the user asked it sends the next round itself instead of closing it to its
// own handoff (user 11-25 「我让你自己根据意见迭代，你没迭代，直接停了」).
const dispatcherAcceptNote = "（这件活是你派的：验收归派活人，也就是你。照用户原话验，不照你写的交接验；" +
	"用户原话要的结果没做到就退回或接着派下一轮，不要停在这份交回。结论里写「没看完」「没过关」「等谁定」，系统会拒绝放行。放行或退回都由你来。）\n"

// postUncheckedNow posts a report whose record could not be saved, marked unchecked.
func (e *Engine) postUncheckedNow(ctx context.Context, p Platform, rec *pendingReport, item *teamTaskBoardItem) {
	rcr, ok := p.(ReplyContextReconstructor)
	if !ok {
		return
	}
	rc, err := rcr.ReconstructReplyCtx(rec.Platform + ":" + rec.Chat)
	if err != nil {
		slog.Error("report accept: chat unreachable", "chat", rec.Chat, "error", err)
		return
	}
	rc = e.recordReplyTask(p, rc, rec.Board)
	rc = markSystemNotice(p, rc) // same route as the 📬 card in deliverHeldReport (12-08)
	chatKey := rec.Platform + ":" + rec.Chat
	text := spaceExitLines(heldHeadlineText(teamTaskBoardShort(*item), rec.Headline, true))
	text, mentionUser := e.prepareAssignerMention(p, chatKey, item, text)
	sendCtx := ctx
	if mentionUser != "" {
		sendCtx = WithAllowHumanMentions(ctx, mentionUser)
	}
	if err := e.sendRenderedWithContext(sendCtx, p, rc, text); err != nil {
		slog.Error("report accept: unchecked post failed", "board_item", rec.Board, "error", err)
		return
	}
	if mentionUser != "" {
		e.recordHumanMention(chatKey, mentionUser, rec.Board)
	}
	e.postChatItems(sendCtx, p, rc, rec.Body)                           // #1949: same rule when the record could not be kept
	e.postExitImages(ctx, p, rc, rec.Chat, rec.Session, rec.Body, item) // unchecked: shown even on a reference task (#1951)
	if !rec.Batch {
		e.exitMarkPosted(team.ExitKindReport, rec.Board, rec.Headline)
		e.markExitReported(rec.Board)
		e.endWorkspaceTask(rec.Platform+":"+rec.Chat, rec.Session, team.ExitKindReport, rec.Board, rec.Body)
	}
}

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

// leadAcceptPrompt is the lead's turn for a held report: the four parts as written, where the
// handoff is, what the intent check said, and the two ways out.
// waitAfter: how long a waiting task stays parked; 0 for a report that is not waiting outside.
func waitAfter(waiting bool, after time.Duration) time.Duration {
	if !waiting {
		return 0
	}
	return after
}

// planAcceptQuestions: a report that hands back a plan or a list of fixes is the only review the plan
// gets (user 12-05 「工作区返回的不是验收吗？这个也算是审核吧」), so its acceptor answers the three
// questions a second look used to catch; other reports skip it.
const planAcceptQuestions = "交回是方案或改法清单（不是做好的成品）时，放行前在 --verdict 里逐条答这三句，答不上或有一条没盖住就打回：" +
	"①要解决的每个问题都盖住了没有，逐条对上；②有没有现成的做法或代码，是不是把现成的当新做；③这些问题上面有没有同一个更上游的原因，方案修的是不是它。" +
	"不是方案的交回不用答。\n"

// reportAddedJudge: the judge's per-item verdicts on the report's 「我加的」, written next to the handoff by
// ws-up --report (contrib/lead/_added_judge.py report_block, <handoff>.added-judge.txt). #2443, user 12-07
// 09:24 「你也知道为什么没有打回」: #2437's report narrowed who may call the bot and swapped its model in
// 「我加的」, and nothing at handback or acceptance looked at that line.
func reportAddedJudge(notes string) string {
	if notes == "" || strings.Contains(notes, "://") {
		return ""
	}
	if strings.HasPrefix(notes, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			notes = filepath.Join(home, notes[2:])
		}
	}
	raw, err := os.ReadFile(strings.TrimSuffix(notes, filepath.Ext(notes)) + ".added-judge.txt")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// shown: the product was already posted to the user marked 验收中 (team_report_show.go).
// goal: the open long-running goal hid is a step of (#2475), nil if none; the pass line then tells the
// lead to hand out its next step in the same turn (#2483).
func leadAcceptPrompt(dataDir, wsLabel, bot, body string, hid int, notes, doubt, check, background string, waitFor time.Duration, shown bool, goal *teamTaskBoardItem) string {
	var b strings.Builder
	seen := "用户还没看到"
	if shown {
		seen = "成品已标「验收中」贴给用户看了，你的结论跟在后面"
	}
	fmt.Fprintf(&b, "%s 工作区 %s 的「%s」交回了 #%d 的 [report]。系统先交给你验收，四段汇报没有贴进本频道，%s。\n", leadAcceptMark, wsLabel, bot, hid, seen)
	if notes != "" {
		fmt.Fprintf(&b, "交接：%s\n", notes)
	}
	if background != "" {
		b.WriteString("\n这件活的背景：\n" + background + "\n")
	}
	head, _ := team.ExitSplit(body)
	b.WriteString("\n给用户的四段（原文）：\n" + head + "\n")
	b.WriteString("\n全文：\n" + truncateRelayMore(dataDir, "workspace-report", body, chatLeadWakeLimit) + "\n")
	if check != "" {
		b.WriteString("\n系统核对没过（只给你看，用户看不到；按它判合格还是打回）：" + check + "\n")
	}
	if added := reportAddedJudge(notes); added != "" {
		b.WriteString("\n判官对「我加的」逐条结论（交回时程序已判，缩小或改变用户原话的当场退回了，这里是放过的；只给你看）：\n" + added + "\n")
	}
	if doubt != "" {
		b.WriteString("\n对题检查：有疑点——" + doubt + "\n" + doubtPassRule + "\n")
	} else {
		b.WriteString("\n对题检查：通过（只查了做的是不是用户点名的那件，不等于合格）。\n")
	}
	// 按任务号指明这件活：路径栏是交接文件还是 PR/分支/提交链接都认得出（#1371；#1350 只盖了 PR 链接、
	// 不带 --notes 时本频道交出去好几件就认不出）。没有编号的旧记录才退回 --notes <交接文件>。
	notesArg := ""
	if hid > 0 {
		notesArg = fmt.Sprintf(" --id %d", hid)
	} else if notes != "" && !strings.Contains(notes, "://") {
		notesArg = " --notes " + notes
	}
	if waitFor > 0 {
		// progress on a task blocked outside: the work is not finished and does not need to be; the
		// lead judges whether what it says is true (#1378: read as a final report, it was left unjudged)
		fmt.Fprintf(&b, "\n这是中间进度：工作区写了「等外部」，活已暂停、工作区已放回，约 %d 分钟后系统自动交工作区接着做。"+
			"只看它说的进度是不是属实，没做完不算不合格。\n"+
			"- 属实：ws-pass%s --verdict \"逐条：哪条属实、证据是什么\"，系统照原文贴给用户，活不关、到点照常接着做。\n"+
			"- 不属实或要现在接着做：ws-forward%s \"要补什么\"，汇报不贴，系统找空工作区接着做。\n"+
			"改派、重新交接或关掉这件活，这份汇报自动撤销。%d 分钟内没定，这份中间进度不贴，等活做完的汇报再验。验收完回 NO_REPLY 或一句你怎么定的。\n",
			int(waitFor/time.Minute), notesArg, notesArg, int(leadAcceptTimeout/time.Minute))
		return b.String()
	}
	now := time.Now()
	// #1888: #1885's lead spent 26 minutes on a 35-second clip (sprite-sheet json, rebuilt montages)
	// and the report went out unchecked at minute 10. User 11-23: 「他看多少就验收多少，或者不用完全看完」.
	// 12-01 user: 「验收的人只看一件事：成品合不合你的原话。」 Format, screenshots, CI and products on disk
	// were checked when the workspace handed back (team_report_precheck.go, ReportPreflight).
	fmt.Fprintf(&b, "\n格式、截图、CI、成品文件在不在，交回时程序已经查过，没过的当场退回工作区，到不了你这里。"+
		"你只判一件事：成品合不合用户原话和交接里的验收。看多少判多少，但没看到的不能放行：到 %s 前定（现在 %s）。"+
		"看随交回的附件就够（视频抽一张帧拼图），不翻工作区的中间产物、不自己重做。结论里写「没看完」「没过关」「等谁定」，系统会拒绝放行。\n"+
		planAcceptQuestions+
		"二选一：\n"+
		"- 合格：ws-pass%s --verdict \"逐条：用户原话哪条做到、证据是什么\"，系统贴出汇报原文和附件（已贴过的不重贴；另带附件放行时这份文字一并放行，不用再跑一次）。"+
		"只提到旧视频、本活不交视频加 --no-video；范围外没验的写进 --unverified \"<说明>\"。\n"+
		"- 不合格：ws-forward%s \"打回：引用没做到的那句用户原话或验收标准，再写要补什么\"，活回工作区返工。引不出原话或验收标准的，不能打回。"+
		"要用户定就先 bothouse send --ask-user，不能写「等谁定」就放行。\n"+
		"%d 分钟内两样都没做，系统照原文贴出并注明「%s」。\n",
		now.Add(5*time.Minute).Format("15:04"), now.Format("15:04"), notesArg, notesArg, int(leadAcceptTimeout/time.Minute), leadUncheckedMark)
	b.WriteString(passNextLine(hid, goal))
	return b.String()
}

// reportHeldForLead: board item hid has a report held for the lead of platform that is neither
// posted nor ended yet.
func (e *Engine) reportHeldForLead(platform string, hid int) bool {
	return e.heldReportOnAcceptor(platform, e.boardItemByID(hid), hid) != nil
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
	go tellShownRejected(e, cp, why)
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
// was closed after the hold (board done), bound to a workspace again (ws-handoff --resume), or
// the same handoff notes went to a newer item (a fresh ws-handoff). #1378: the lead closed #1376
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
	if item == nil {
		return ""
	}
	if item.DoneAt != "" && item.AutoPruned == "" && !cp.HeldDone && !returnedThisBind(item) {
		return fmt.Sprintf("#%d 在任务板上已结束（%s）", cp.Board, item.DoneAt)
	}
	if cp.HeldBound != "" && item.Bound != "" && item.Bound != cp.HeldBound {
		return fmt.Sprintf("#%d 已重新交给工作区接着做", cp.Board)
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

// returnedThisBind: the item was closed by this handback itself (board returned stamps returned_at
// and moves it to board-done.jsonl right after the hold), not by the lead or a new handoff. #1382:
// #1377's normal final report was withdrawn 11 s after the hold as 「已结束」 and ws-pass found nothing.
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

// deliverHeldReport posts a held report as the 📬 headline: released by the lead (verdict) or,
// unchecked, after leadAcceptTimeout. The workspace was already freed when it was held.
// carried: content hashes of the files the lead sends itself with this pass; they are not posted here too.
func (e *Engine) deliverHeldReport(key, verdict string, unchecked bool, carried ...string) error {
	e.teamExit.mu.Lock()
	rec := e.loadReportsLocked()[key]
	if rec != nil && rec.Held && !rec.delivered() && rec.sending {
		e.teamExit.mu.Unlock()
		return errHeldReportSending
	}
	if rec == nil || !rec.Held || rec.delivered() {
		e.teamExit.mu.Unlock()
		return nil
	}
	rec.sending = true
	cp := *rec
	e.teamExit.mu.Unlock()
	defer func() {
		e.teamExit.mu.Lock()
		rec.sending = false
		e.teamExit.mu.Unlock()
	}()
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
	// 12-08 quant channel: the 📬 card (text and its attachments) is bridge output, not a reply to
	// the user; a chat with a log channel (Discord aux_channels) gets it there.
	rc = markSystemNotice(p, rc)
	item := e.boardItemByID(cp.Board)
	name := fmt.Sprintf("#%d", cp.Board)
	if item != nil {
		name = teamTaskBoardShort(*item)
	}
	text := spaceExitLines(heldHeadlineText(name, cp.Headline, unchecked))
	// #1897: a reference task's attachments go out only through ws-pass's judge against the original.
	// #1951: at timeout nobody judged; the attachments still go out, marked not judged yet.
	ref := refGated(item)
	withhold := ref && !unchecked
	refNote := ""
	if ref {
		heldReportImages.mu.Lock()
		n := len(heldReportImages.m[key]) + len(heldReportImages.files[key])
		heldReportImages.mu.Unlock()
		if n += len(reportNamedImages(cp.Body)) + len(exitFilesFor(cp.Session, cp.Body, item, nil, false)); n > 0 {
			note := refWithheldNote
			if unchecked {
				note = refUncheckedNote
			}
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
	if line := heldReleaseLine(cp, name, unchecked); line != "" {
		// Summary and links were already posted to this chat marked 「验收中」; emit only the
		// verdict line (plus any reference note and forum link) so content is not duplicated.
		chatText = line
		if refNote != "" {
			chatText += "\n" + refNote
		}
		chatText += forumSuffix
	} else if done := chatDoneText(name, text, unchecked, cp.Waiting); done != "" && strings.HasPrefix(chatText, text) {
		// #1965 ③做完: the chat gets the result first, without the background; the forum post and
		// task thread keep the whole four parts.
		chatText = done + forumSuffix
	}
	inForum := forumRC != nil
	// The result reaches the person who set the task: the chat post opens with their mention (#988);
	// the task thread and forum keep the text without it.
	chatKey := cp.Platform + ":" + cp.Chat
	chatText, mentionUser := e.prepareAssignerMention(p, chatKey, item, chatText)
	sendCtx := ctx
	if mentionUser != "" {
		sendCtx = WithAllowHumanMentions(ctx, mentionUser)
	}
	if err := e.sendRenderedWithContext(sendCtx, p, rc, chatText); err != nil {
		e.teamExit.mu.Lock()
		rec.Attempts++
		rec.LastError = err.Error()
		e.saveReportsLocked()
		e.teamExit.mu.Unlock()
		return err
	}
	if mentionUser != "" {
		e.recordHumanMention(chatKey, mentionUser, cp.Board)
	}
	// #1949: both posting paths (the lead's pass and the unchecked timeout copy) go through here;
	// the 「材料逐条：」 block is read in the channel, right after the four parts.
	e.postChatItems(sendCtx, p, rc, cp.Body)
	heldReportImages.mu.Lock()
	imgs, files := heldReportImages.m[key], heldReportImages.files[key]
	delete(heldReportImages.m, key)
	delete(heldReportImages.files, key)
	heldReportImages.mu.Unlock()
	// Attachments go where the user reads the result: the chat channel, also when the text has a
	// task forum post (#1888: #1885's video went only into the forum post, archived a second later).
	if !withhold {
		skip := map[string]bool{}
		for _, sum := range carried {
			skip[sum] = true
		}
		e.postHeldImages(ctx, p, rc, cp.Chat, cp.Board, imgs, cp.Body, skip)
		e.postExitFiles(ctx, p, rc, exitImageChat(p.Name(), cp.Chat), cp.Board, exitFilesFor(cp.Session, cp.Body, e.boardItemByID(cp.Board), files, false), skip)
	}
	if !cp.Batch {
		e.exitMarkPosted(team.ExitKindReport, cp.Board, cp.Headline)
		if cp.Board > 0 {
			e.markExitReported(cp.Board) // posted: only a final report completes the handoff
		}
	}
	e.teamExit.mu.Lock()
	if unchecked {
		rec.Verdict = leadUncheckedMark
	} else {
		rec.Verdict = verdict
	}
	rec.DeliveredAt = time.Now()
	rec.LastError = ""
	e.saveReportsLocked()
	e.teamExit.mu.Unlock()
	if !inForum {
		e.taskPoster().post(ctx, p, cp.Session, taskPostStage, text)
		e.taskPoster().postBoard(cp.Board, joinExitDetail(text, detail))
	}
	if !cp.Waiting {
		wakeAssignerOnPassWith(e, cp.Platform, cp.Chat, cp.Board, item, verdict, cp.Body, unchecked, passWakeOptions{
			closingBoard: !cp.Batch && !unchecked,
			mediaSums:    passReportMediaSums(imgs, files),
		})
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

// passNextLine: what the lead does after ws-pass (#2483, 彩虹猫 12-07 15:52, user 15:55 「可以，做，快一点」):
// it used to end 「放行后回 NO_REPLY」, so a multi-step job stopped after a middle step until the user
// asked again. Now the same turn hands out the next step: a goal's next step, or the next step the
// report itself names within the user's words. Only with neither does the turn end silent.
func passNextLine(hid int, goal *teamTaskBoardItem) string {
	var b strings.Builder
	b.WriteString("放行后这一轮接着派下一棒，不停在放行：")
	if goal != nil {
		fmt.Fprintf(&b, "这件是长程目标 #%d【%s】的一步，目标原话：%s\n按目标原话挑下一项，ws-handoff 交活带 --goal %d，不问用户、不等用户说做；"+
			"目标原话说到的都做到了就 board done %d 0 并在频道说一句目标收了。",
			goal.ID, teamTaskBoardShort(*goal), truncateRunes(goal.What, 300), goal.ID, goal.ID)
	} else {
		fmt.Fprintf(&b, "交回里写了还要接着做的下一步、且在用户原话范围内，就 ws-handoff --follow %d 派出去，不问用户、不等用户说做；没写下一步才回 NO_REPLY。", hid)
	}
	b.WriteString("撤不回、花钱、换方向的先问用户。另外只有你查到汇报里没写的事（对不上、没上线、要用户动手）才说，最多两句。\n")
	return b.String()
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
