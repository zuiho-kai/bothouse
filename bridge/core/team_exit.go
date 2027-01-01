package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/chenhg5/cc-connect/core/team"
)

// Team mode unified exit (#139 C). The user only talks in the chat channel
// (user 2026-10-24 00:55 「工作区频道有问题，也是交给聊天频道，问用户，不要在子频道问，
// 我们统一出口在聊天频道」). A bot in a workspace marks a reply's first line
// [ask] or [report]; the bridge copies it into the parent chat channel as a
// visible record and keeps the workspace original. Only a user reply to a
// forwarded [ask] goes back to the workspace and its asking bot; [report] is
// forward-only.
//
// The chat channel's lead gets the content as an in-process turn (wakeChatLead,
// team_auto_return.go) and tells the user in its own words; nothing is posted there
// verbatim. Only when no lead can take it is the original copied into the chat channel,
// starting with 📬, a prefix every bot drops as a notice (platform/discord isBotNotice),
// with no user mentions, so the post itself wakes no bot.

// WorkspaceParentResolver tells whether a channel is a workspace and which
// chat channel it belongs to. NewEngine installs the engine itself (block D's
// recorded workspaces, team_workspace.go WorkspaceParent); tests may swap it.
type WorkspaceParentResolver interface {
	WorkspaceParent(channelID string) (parentID string, ok bool)
}

// teamAsk is one forwarded [ask] waiting for the user's answer.
type teamAsk struct {
	ID         string    `json:"id"`
	Platform   string    `json:"platform"`
	Workspace  string    `json:"workspace"`       // workspace channel id
	Parent     string    `json:"parent"`          // chat channel id
	SessionKey string    `json:"session_key"`     // the asking bot's workspace session
	Board      int       `json:"board,omitempty"` // the task-board item asked about (headline #id)
	Bot        string    `json:"bot"`
	Forwarded  []string  `json:"forwarded"` // the forwarded chunks, to strip the reply quote
	At         time.Time `json:"at"`
}

type teamExitState struct {
	chatStateMu sync.Mutex
	mu          sync.Mutex
	resolver    WorkspaceParentResolver
	asks        map[string]*teamAsk
	loaded      bool
	// answered holds the board rows answered from the panel's inbox (id -> the row's paused stamp
	// then), so the row leaves the inbox at once even when the answer went to the workspace's
	// session and the board still says paused until that turn updates it (management_inbox.go).
	answered map[int]string
	bounces  map[string]int // session key -> consecutive [ask] bounces (team_ask_evidence.go)
	// reports are the workspace handbacks still waiting for a user-visible post
	// (team_report_delivery.go); the same mutex guards them.
	reports       map[string]*pendingReport
	reportsLoaded bool
}

const exitPrefix = "📬"

// SetWorkspaceParentResolver installs the workspace -> chat channel lookup.
func (e *Engine) SetWorkspaceParentResolver(r WorkspaceParentResolver) {
	e.teamExit.mu.Lock()
	e.teamExit.resolver = r
	e.teamExit.mu.Unlock()
}

// workspaceParent is the chat a workspace's [ask]/[report] goes to: its current owner, else
// the chat of its latest handoff (a parked/closed workspace whose turn was still running).
//
// Choosing the target from records is all that happens here; which chat a handoff is recorded
// under is decided when it is claimed (ClaimTeamWorkspaceFor). On 10-28
// a claim recorded 「彩虹猫的外出」 as 工作区1's owner, so 工作区1's #674 report went there. That
// record was indistinguishable from a real handoff after the fact (the handoff row carried the
// same channel), so this path cannot repair it — the write side is where it is prevented, and
// the log lines below are what make a wrong target visible at all.
func (e *Engine) workspaceParent(channelID string) (string, bool) {
	if parent, ok := e.workspaceOwner(channelID); ok {
		return parent, true
	}
	parent, ok := e.WorkspaceLastChat(channelID)
	if !ok || parent == "" || parent == channelID {
		return "", false
	}
	return parent, true
}

// workspaceOwner is the chat that owns workspace channelID right now.
func (e *Engine) workspaceOwner(channelID string) (string, bool) {
	e.teamExit.mu.Lock()
	r := e.teamExit.resolver
	e.teamExit.mu.Unlock()
	if r == nil || channelID == "" {
		return "", false
	}
	parent, ok := r.WorkspaceParent(channelID)
	if !ok || parent == "" || parent == channelID {
		return "", false
	}
	return parent, true
}

// sessionChannel is the channel id inside "<platform>:<channel>[:<user>]".
func sessionChannel(sessionKey string) string {
	parts := strings.SplitN(sessionKey, ":", 3)
	if len(parts) < 2 {
		return ""
	}
	return parts[1]
}

var exitUserMention = regexp.MustCompile(`<@[!&]?\d+>|@everyone|@here`)

// quietText keeps forwarded text from pinging anyone.
func quietText(s string) string {
	return exitUserMention.ReplaceAllStringFunc(s, func(m string) string {
		return strings.Replace(m, "@", "@​", 1)
	})
}

func channelLabel(platform, id string) string {
	if platform == "discord" {
		return "<#" + id + ">" // a channel link, not a mention
	}
	return id
}

func (e *Engine) exitBotName() string {
	if e.team != nil && e.team.name != "" {
		return e.team.name
	}
	return e.name
}

func newAskID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return "ask-" + hex.EncodeToString(b)
}

// forwardWorkspaceExitKind forwards a workspace's answer of kind (report/ask) to the chat channel
// that handed the task off, with every check of the report. Since #699 batch C the bridge calls it
// only from the explicit exit command (WorkspaceExit: th back, POST /team/workspace/exit).
// No text marker in a reply is a handback, the first-line one included (design §7.2); the entry
// that read the kind from a reply's marker is gone from the bridge.
func (e *Engine) forwardWorkspaceExitKind(ctx context.Context, p Platform, sessionKey, kind, body string) string {
	ok := kind != ""
	// An open handoff can be waiting for external evidence with no background
	// process running. A turn ending is not a delivery: only explicit markers
	// enter report validation. Board/reset transitions recover missing reports
	// separately in finishWorkspaceReportTurn.
	// The first line's #id and sentence are posted as written (team_exit_headline.go); once the
	// bounces stop waking the bot, a reply still without them takes the old path (legacy).
	if kind == team.ExitKindReport {
		body = team.FoldExitLength(body) // #2410: sentences past the limit go to the details
	}
	var problems []string
	var hid int
	var hline string
	var item *teamTaskBoardItem
	var doubt, check string
	legacy, selfRoute := false, false
	if ok {
		v := team.JudgeExit(kind, body, false, func(id int) bool {
			item = e.boardItemByID(id)
			return item != nil
		}, e.exitBounceCount(sessionKey))
		problems, hid, hline, legacy = v.Problems, v.ID, v.Line, v.Legacy
		if item == nil && hid > 0 {
			item = e.boardItemByID(hid)
		}
		if kind == team.ExitKindReport && item != nil {
			// image work goes back without its side-by-side image, like an [ask] without its self-check
			notes := readNotes(item.Where)
			if art := team.ArtReportProblems(notes, body, team.LocalFileExists); art != nil {
				problems, legacy = append(problems, art...), false
			}
			// every 「改」 item of the handoff's scope must show up in the report, done or why not
			if sc := team.ScopeReportProblems(notes, body); sc != nil {
				problems, legacy = append(problems, sc...), false
			}
			// every row of the user-words checklist answered again, 做到 with evidence (team/said_rows.go)
			if sr := team.SaidRowsReportProblems(notes, body); sr != nil {
				problems, legacy = append(problems, sr...), false
			}
			// a report that says it produced a document carries it: a file or a link (team_exit_files.go)
			if dp := reportDeliverableProblems(sessionKey, body, item); dp != nil {
				problems, legacy = append(problems, dp...), false
			}
		}
		if kind == team.ExitKindReport {
			// a capability made for Claude Code only goes back unless it names why the others cannot have it
			if g := team.GenericReportProblems(body); g != nil {
				problems, legacy = append(problems, g...), false
			}
			// walked through where the user uses it, with a screenshot, file, link or command output
			if en := team.EntryReportProblems(body, team.LocalFileExists); en != nil {
				problems, legacy = append(problems, en...), false
			}
			// a result called useless, no improvement or not working answers the three questions
			// instead of stopping there (Fable method 2, 11-17 #1755)
			if rs := team.ResponsibilityReportProblems(body); rs != nil {
				problems, legacy = append(problems, rs...), false
			}
		}
		// 「要你做的」hands the user a file to place, a command to run, a setting to change: it goes back
		// for another route, a [report] too (user 11-10 「你自己搞」; team_exit_rules.go SelfRouteProblems)
		if sr := team.SelfRouteProblems(body); sr != nil {
			problems, legacy, selfRoute = append(problems, sr...), false, true
		}
		_, _, waiting := team.WaitExternalOf(body)
		if kind == team.ExitKindReport && item != nil && problems == nil && waiting {
			// blocked outside (no free GPU, CI, the other side): it cannot test what it cannot get;
			// the intent check would bounce it into a loop of repair turns (team_wait_external.go)
			slog.Info("team exit: report waits on something outside; intent check skipped", "board_item", hid)
		}
		if kind == team.ExitKindReport && item != nil && problems == nil && !waiting {
			// tested what the user named, not a look-alike (team_exit_intent.go); only once the form
			// passes, so a format bounce costs no model call
			var in []string
			in, doubt = e.teamLayer().ReportIntentCheck(sessionKey, item.Where, body, hid)
			if in != nil {
				problems, legacy = in, false
			}
		}
	}
	if problems == nil {
		// Any reply without a bounced [ask] ends the run of bounces.
		e.clearAskBounces(sessionKey)
	}
	if !ok || p == nil {
		return ""
	}
	ws := sessionChannel(sessionKey)
	if id, stopped := e.workspaceTaskStopped(sessionKey, item); stopped {
		slog.Info("team exit: the task was stopped by the user; the answer stays in the workspace",
			"kind", kind, "workspace", ws, "board_item", id)
		return ""
	}
	// A bounced [ask] goes back into the workspace itself, not out to a chat, so it needs no owner
	// chat: an [ask] without its task number is bounced to add it, not dropped (#2010).
	if problems != nil && (kind != team.ExitKindReport || selfRoute) && e.bounceWorkspaceExit(ctx, sessionKey, kind, problems) {
		noteExitOutcome(ctx, func(o *exitOutcome) { o.bounced = true })
		return ""
	}
	// Where the answer goes is the task's owner chat on the board and nothing else: not the
	// workspace's current owner, not the workspace's last chat. No task number, no owner chat or
	// one on another platform: the answer stays, the sender is told why (team_exit_command.go
	// returns the error to th back), and the lead fixes the item with board move (11-25 #2010).
	if item != nil && item.ID != hid {
		item = nil
	}
	owner, oerr := e.taskOwnerChat(item)
	if oerr == nil {
		if plat, _, _ := strings.Cut(owner, ":"); plat != p.Name() {
			oerr = fmt.Errorf("task #%d belongs to %s, another platform than this workspace's", hid, owner)
		}
	}
	if oerr != nil {
		slog.Error("team exit: no owner chat for the task; the answer stays in the workspace",
			"workspace", ws, "session", sessionKey, "board_item", hid, "error", oerr)
		why := oerr.Error()
		noteExitOutcome(ctx, func(o *exitOutcome) { o.dropped = why })
		return ""
	}
	parent := teamChannelID(owner)
	rec, ok := p.(ReplyContextReconstructor)
	if !ok {
		slog.Error("team exit: platform cannot rebuild a reply context", "platform", p.Name(), "workspace", ws)
		noteExitOutcome(ctx, func(o *exitOutcome) { o.dropped = "platform cannot reach the chat channel" })
		return ""
	}
	if problems != nil {
		// A [report] is not sent back: it goes on with what the check found, to the lead's
		// acceptance like any report. agentm 11-09/10 (#1347): 15 report bounces, the repair turns
		// mostly answered 「已补全」 without the marker, so the result was dropped and the user
		// waited hours for it. Only an [ask] still bounces, since it would wait on the user.
		// A report hands the user work it could do itself: that one still goes back once for another
		// route (bounceWorkspaceExit forwards it with the note past wake_limit or on a timer turn).
		// (a bounce, if any, already went back above, before the owner lookup)
		// No repair turn will come: forward it as is, with what the check found, so the user
		// still gets the answer and sees the gap.
		// the intent check's fail goes first, on its own line (user 11-07 交接: 「在 report 前加一行」)
		// What the check found is for whoever accepts the report, not for the user: since 11-09 the
		// lead accepts every report (holdReportForLead), so it goes into the lead's prompt and the
		// log, never into the four parts. Joined into the headline, the lead's pass posted it to an
		// outside user as written (agentm #33 11-10 「（系统核对：…）」).
		note := ""
		if rest := team.WithoutIntent(problems); rest != nil {
			note = team.ExitBounceNote(rest)
		}
		check = team.JoinIntentLines(team.IntentFailLine(problems), note)
		legacy = item == nil || strings.TrimSpace(hline) == ""
		slog.Info("team exit: report goes on with what the check found; for the acceptor only", "board_item", hid, "check", check)
		problems = nil
		e.clearAskBounces(sessionKey)
	}
	if kind == team.ExitKindReport {
		// a bgrun test log that tested other code than the code handed in: a line for the acceptor (#2408)
		if note := staleTestLogNote(e.backgroundRunsDir(), body); note != "" {
			check = team.JoinIntentLines(check, note)
			slog.Info("team exit: report cites a test log of other code; for the acceptor only", "board_item", hid, "note", note)
		}
	}
	// a doubt never blocks; like the check above it is for the acceptor (the lead's prompt), not the user
	if item != nil && item.Probe {
		// test work: the answer stays in the workspace and the log, the task still closes or yields
		// as usual (core/test_noise.go)
		slog.Info("team exit: test item; nothing posted in the chat channel",
			"kind", kind, "board_item", hid, "workspace", ws, "parent", parent, "headline", truncateStr(hline, 120))
		takeWorkspaceImages(sessionKey, time.Time{})
		if !workspaceBatchReport(ctx) {
			e.endWorkspaceTask(p.Name()+":"+parent, sessionKey, kind, hid, body)
		}
		return ""
	}
	rc, err := rec.ReconstructReplyCtx(p.Name() + ":" + parent)
	if err != nil {
		slog.Error("team exit: chat channel unreachable", "parent", parent, "workspace", ws, "error", err)
		noteExitOutcome(ctx, func(o *exitOutcome) { o.dropped = "chat channel unreachable: " + err.Error() })
		return ""
	}
	bot := e.exitBotName()
	if kind == team.ExitKindReport && item != nil && (e.exitReportedSinceBound(hid, item.Bound) || e.reportHeldForLead(p.Name(), hid)) {
		// Same rule as postExitHeadline, for the lead-rewrite and original-post paths below; a
		// copy of a report still waiting for the lead's acceptance is not posted either.
		slog.Info("team exit: report for this handoff already posted; not posted again", "board_item", hid, "workspace", ws, "bound", item.Bound, "legacy", legacy)
		return ""
	}
	if kind == team.ExitKindReport && item != nil {
		e.holdReportForLead(ctx, p, parent, ws, bot, body, sessionKey, hid, hline, doubt, check, item)
		return ""
	}
	if !legacy {
		// The 📬 posts report on board item hid: a reply to them brings its background (reply_task.go).
		rc = e.recordReplyTask(p, rc, hid)
		return e.postExitHeadline(ctx, p, rc, parent, ws, bot, kind, body, sessionKey, hid, hline, item)
	}
	// A missing or unknown ID is not evidence that the reply belongs to the newest occupant of this
	// workspace: only a task still on the board gets the reply tied to it.
	if item != nil {
		rc = e.recordReplyTask(p, rc, item.ID)
	}
	// The format is still wrong after the bounces: the chat channel's lead rewrites it in the same
	// three parts and posts that (user 10-30: no longer posted as written, 「一大坨根本看不懂」).
	// The workspace keeps the original; the 📬 copy below is only the fallback when no lead takes it.
	if e.wakeChatLeadContext(ctx, p, parent, ws, bot, kind, body, sessionKey, item, false, "") {
		slog.Info("team exit: handed to the chat lead to rewrite", "kind", kind, "workspace", ws, "parent", parent)
		// the lead rewrites the text only; the images go to the chat channel now
		e.postExitImages(ctx, p, rc, parent, sessionKey, body, item)
		return ""
	}
	id, err := e.postExitOriginalErr(ctx, p, rc, parent, ws, bot, kind, body, sessionKey, "")
	if err != nil {
		noteExitOutcome(ctx, func(o *exitOutcome) { o.dropped = err.Error() })
		return id
	}
	e.postExitImages(ctx, p, rc, parent, sessionKey, body, item)
	if kind == team.ExitKindReport && !workspaceBatchReport(ctx) {
		e.markExitReported(hid)
		e.endWorkspaceTask(owner, sessionKey, kind, hid, body)
	}
	return id
}

// postExitHeadline posts the part for the user (background, what was done, what the user is to
// do; exitSplit) in chat channel parent, named by board item hid; the details go under that post
// (postWithDetail; user 10-30 「要么只给最后一句…看不懂前面，要么给全量…更加炸」). A report normally
// does not come here: it is held for the chat lead first (holdReportForLead).
// An [ask] is handed to the
// lead as background. A report for an item the board already closed is the workspace answering
// a late nudge: it stays in the workspace. The same text for the same item within
// exitHeadlineDedup is not posted or handed again.
func (e *Engine) postExitHeadline(ctx context.Context, p Platform, rc any, parent, ws, bot, kind, body, sessionKey string, hid int, hline string, item *teamTaskBoardItem) string {
	// The board's done mark alone does not mean the user saw the result: a workspace often runs
	// `board update <id> 已完成` itself just before its [report] (#770 was dropped that way). Only
	// a report already posted for this item makes a later one a late-nudge answer.
	if kind == team.ExitKindReport && item.DoneAt != "" && item.AutoPruned == "" && e.exitReportedForHandoff(hid, item.Bound) {
		slog.Info("team exit: report for a task already done; not posted again", "board_item", hid, "workspace", ws, "done_at", item.DoneAt)
		return ""
	}
	// One handoff gets one report in the chat channel. A bounced report queues a repair turn; when
	// another turn of the same workspace reports the item first, the repair's report is a second
	// copy of the same answer (user 11-02「同一件回报贴了两条」). A new handoff (rework) re-binds
	// the item, so its report is posted.
	if kind == team.ExitKindReport && e.exitReportedSinceBound(hid, item.Bound) {
		slog.Info("team exit: report for this handoff already posted; not posted again", "board_item", hid, "workspace", ws, "bound", item.Bound)
		return ""
	}
	if e.exitPostedRecently(kind, hid, hline) {
		slog.Info("team exit: same headline already posted within the hour; not posted again", "kind", kind, "board_item", hid, "workspace", ws)
		return ""
	}
	rec := &pendingReport{
		Key:      reportKey(p.Name(), parent, ws, kind, hid, body),
		Platform: p.Name(), Chat: parent, Workspace: ws, Bot: bot,
		Kind: kind, Body: body, Headline: hline, Board: hid,
		Session: sessionKey, CreatedAt: time.Now(),
		Batch: workspaceBatchReport(ctx),
	}
	if rec.Batch {
		rec.Key = reportKey(p.Name(), parent, ws, exitKindBatch, hid, body)
	}
	if execution, bound := ctx.Value(proactiveExecutionKey{}).(proactiveExecution); bound {
		rec.Authorization = &AuthorizationTurn{
			Project: execution.source.name, TaskID: execution.taskID, DecisionID: execution.decisionID,
		}
	}
	if ok, err := e.rememberReportErr(rec); err != nil {
		slog.Error("team exit: persist headline failed", "error", err)
	} else if !ok {
		return ""
	}
	id := ""
	if kind == team.ExitKindAsk {
		id = newAskID()
	}
	name := teamTaskBoardShort(*item)
	text := spaceExitLines(exitHeadlineText(kind, name, hline, id))
	_, detail := team.ExitSplit(body)
	chatText, forumRC := e.taskForumExitText(ctx, p, sessionKey, hid, text, detail, kind == team.ExitKindAsk)
	inForum := forumRC != nil
	chatDetail := detail
	if inForum {
		chatDetail = ""
	}
	if err := e.postWithDetail(ctx, p, rc, name, chatText, chatDetail); err != nil {
		slog.Error("team exit: headline post failed; retaining fallback", "kind", kind, "error", err)
		if _, err := e.postExitOriginalErr(ctx, p, rc, parent, ws, bot, kind, body, sessionKey, ""); err != nil {
			e.noteReportFailure(rec, err)
		} else {
			e.postExitImages(ctx, p, rc, parent, sessionKey, body, item)
			e.completeReportDelivery(rec)
		}
		return ""
	}
	recordTeamTaskInterruption(e.dataDir, hid, rec.Key+rec.CreatedAt.String(), time.Now())
	// Attachments go to the chat channel the user reads, also when the text has a forum post (#1888);
	// a reference task's report keeps them for th ok's judge against the original (#1897).
	if kind != team.ExitKindReport || !refGated(item) {
		e.postExitImages(ctx, p, rc, parent, sessionKey, body, item)
	}
	if !rec.Batch {
		e.exitMarkPosted(kind, hid, hline)
	}
	if kind == team.ExitKindAsk && rec.Authorization == nil {
		e.rememberPostedAskWake(rec)
	} else {
		e.dropDeliveredReport(rec.Key)
	}
	if !postReportDetail {
		detail = ""
	}
	if !inForum {
		e.taskPoster().post(ctx, p, sessionKey, taskPostStage, joinExitDetail(text, detail))
		e.taskPoster().postBoard(hid, joinExitDetail(text, detail))
	}
	if kind == team.ExitKindReport {
		slog.Info("team exit: report posted", "board_item", hid, "workspace", ws, "parent", parent, "detail", detail != "")
		if !rec.Batch {
			e.markExitReported(hid)
			e.endWorkspaceTask(p.Name()+":"+parent, sessionKey, kind, hid, body)
		}
		return ""
	}
	slog.Info("team exit: headline posted", "kind", kind, "board_item", hid, "workspace", ws, "parent", parent, "detail", detail != "")
	e.putAsk(&teamAsk{ID: id, Platform: p.Name(), Workspace: ws, Parent: parent, SessionKey: sessionKey, Board: hid, Bot: bot, Forwarded: []string{text}, At: time.Now()})
	e.endWorkspaceTask(p.Name()+":"+parent, sessionKey, kind, hid, body)
	e.retryPostedAskWake(rec.Key)
	return id
}

// joinExitDetail is a headline with its details below, as one post for the task thread.
func joinExitDetail(text, detail string) string {
	if detail == "" {
		return text
	}
	return text + "\n\n" + quietText(detail)
}

// postReportDetail: post the details under the report (off since 10-30).
const postReportDetail = false

// postWithDetail posts text in the chat channel and detail under it: in a thread on that post
// where the platform has one (DetailThreadSender), else as a following post marked as details.
func (e *Engine) postWithDetail(ctx context.Context, p Platform, rc any, name, text, detail string) error {
	// User 10-30 「细节先不用吧，把它给去掉」: only the four parts reach the user; the lead still
	// gets the details through the auto-return.
	if detail == "" || !postReportDetail {
		return e.sendRenderedWithContext(ctx, p, rc, text)
	}
	title := exitPrefix + " 细节「" + name + "」"
	detail = quietText(detail)
	if d, ok := p.(DetailThreadSender); ok {
		return authorizedOutput(ctx, func() error { return d.SendWithDetail(ctx, rc, text, title, detail) })
	}
	if err := e.sendRenderedWithContext(ctx, p, rc, text); err != nil {
		return err
	}
	head := title + "（想看再展开，不用回）\n"
	for i, c := range SplitMessageCodeFenceAware(detail, maxPlatformMessageLen-utf8.RuneCountInString(head)) {
		if i > 0 {
			head = exitPrefix + "（细节续）\n"
		}
		if err := e.sendRenderedWithContext(ctx, p, rc, head+c); err != nil {
			return err
		}
	}
	return nil
}

// postExitOriginalErr is postExitOriginal with the platform error, so a caller that must keep a
// handback pending (team_report_delivery.go) knows the post did not happen.
func (e *Engine) postExitOriginalErr(ctx context.Context, p Platform, rc any, parent, ws, bot, kind, body, sessionKey, header string) (string, error) {
	from := "来自工作区 " + channelLabel(p.Name(), ws) + " 的「" + bot + "」"
	id := ""
	var cont string
	if kind == team.ExitKindAsk {
		id = newAskID()
		if header == "" {
			header = exitPrefix + " " + from + "的提问（直接回复这条就能答复，编号 " + id + "）：\n"
		}
		cont = exitPrefix + "（续 " + id + "）\n"
	} else {
		if header == "" {
			header = exitPrefix + " " + from + "的阶段结果：\n"
		}
		cont = exitPrefix + "（续）\n"
	}
	limit := maxPlatformMessageLen - utf8.RuneCountInString(header)
	chunks := SplitMessageCodeFenceAware(quietText(body), limit)
	sent := make([]string, 0, len(chunks))
	for i, c := range chunks {
		text := cont + c
		if i == 0 {
			text = header + c
		}
		if err := e.sendRenderedWithContext(ctx, p, rc, text); err != nil {
			slog.Error("team exit: forward failed", "parent", parent, "workspace", ws, "error", err)
			return id, fmt.Errorf("forward %s to %s: %w", ws, parent, err)
		}
		sent = append(sent, text)
	}
	if len(sent) > 0 {
		e.taskPoster().post(ctx, p, sessionKey, taskPostStage, strings.Join(sent, "\n"))
	}
	slog.Info("team exit: forwarded", "kind", kind, "workspace", ws, "parent", parent, "chunks", len(sent))
	if id == "" || len(sent) == 0 {
		return "", nil
	}
	e.putAsk(&teamAsk{ID: id, Platform: p.Name(), Workspace: ws, Parent: parent, SessionKey: sessionKey, Bot: bot, Forwarded: sent, At: time.Now()})
	return id, nil
}

// workspaceTaskStopped: the workspace's task was stopped by the user (board pause), so its
// [ask]/[report] is not forwarded (user 2026-10-28 「我都说不做了，你还问我」: a turn already
// running when the task was paused still sent an [ask]). Stopped means no handoff is in work
// there and the board item last bound to it is paused for a reason other than waiting on the
// user (th ask pauses its own item with 「等待用户答复」; that [ask] still goes out).
// named is the item the first line's #id names: when it was bound to this workspace it is the
// one judged (a newer item stopped there no longer swallows its answer), and only a handoff
// open for it (or one without an item) counts as work in progress.
func (e *Engine) workspaceTaskStopped(sessionKey string, named *teamTaskBoardItem) (int, bool) {
	key := teamChatKey(sessionKey)
	here := func(it *teamTaskBoardItem) bool {
		w := it.WS
		if w == "" {
			w = it.WSWas
		}
		return w != "" && teamChatKey(w) == key
	}
	var items []teamTaskBoardItem
	if dir := e.teamStatusDir(); dir != "" {
		items = readTeamTaskBoard(dir)
	}
	namedID := 0
	cands := make([]team.ExitTaskCand, 0, len(items)+1)
	if named != nil {
		// named may already be among the finished items; it is judged all the same.
		namedID = named.ID
		cands = append(cands, team.ExitTaskCand{ID: named.ID, Here: here(named), Bound: named.Bound})
	}
	byID := map[int]*teamTaskBoardItem{}
	for i := range items {
		it := &items[i]
		byID[it.ID] = it
		cands = append(cands, team.ExitTaskCand{ID: it.ID, Here: here(it), Bound: it.Bound})
	}
	pick := team.ExitTaskPick(namedID, cands)
	if pick != 0 && pick == namedID {
		if e.workspaceHasOpenHandoffFor(sessionKey, named.ID) {
			return 0, false
		}
		return named.ID, boardItemStopped(named)
	}
	if e.workspaceHasOpenHandoff(sessionKey) {
		return 0, false
	}
	last := byID[pick]
	if !boardItemStopped(last) {
		return 0, false
	}
	return last.ID, true
}

// boardItemStopped: it is paused for a reason other than waiting on the user's answer.
func boardItemStopped(it *teamTaskBoardItem) bool {
	return it != nil && it.Paused != "" && !it.waitsAnswer()
}

var askRef = regexp.MustCompile(`\bask-[0-9a-f]{8}\b`)

// routeWorkspaceAnswer handles a user's reply in a chat channel to a forwarded
// [ask]: the answer is posted in the workspace and handed to the asking bot's
// workspace session. It returns true when the message was consumed.
func (e *Engine) routeWorkspaceAnswer(p Platform, msg *Message) bool {
	if !msg.steersWork() || p == nil {
		return false
	}
	ch := msg.ChannelID
	if ch == "" {
		ch = sessionChannel(msg.SessionKey)
	}
	if _, inWorkspace := e.workspaceOwner(ch); inWorkspace {
		return false
	}
	var ask *teamAsk
	for _, id := range askRef.FindAllString(msg.Content, -1) {
		if a := e.takeAsk(id, p.Name(), ch); a != nil {
			ask = a
			break
		}
	}
	if ask == nil {
		return false
	}
	answer := stripForwardQuote(msg.Content, ask.Forwarded)
	return deliverAskAnswer(e, p, ask, msg.UserName, answer, *msg)
}

// deliverAskAnswer hands answer to the task that asked: to a free workspace when the asking one
// was given up (resumeAskedTask), else into the asking workspace as a turn built on base. Shared by
// a reply in the chat channel (routeWorkspaceAnswer) and the panel's inbox (management_inbox.go).
func deliverAskAnswer(e *Engine, p Platform, ask *teamAsk, who, answer string, base Message) bool {
	if e.resumeAskedTask(p.Name()+":"+ask.Parent, ask.Board, answer) {
		return true
	}
	rec, ok := p.(ReplyContextReconstructor)
	if !ok {
		return false
	}
	rc, err := rec.ReconstructReplyCtx(ask.SessionKey)
	if err != nil {
		slog.Warn("team exit: workspace unreachable", "ask", ask.ID, "error", err)
		return false
	}
	if who == "" {
		who = "用户"
	}
	visible := exitPrefix + " " + who + " 在聊天频道 " + channelLabel(p.Name(), ask.Parent) + " 回复了「" + ask.Bot + "」的提问 " + ask.ID + "：\n" + quietText(answer)
	for _, c := range SplitMessageCodeFenceAware(visible, maxPlatformMessageLen) {
		if err := p.Send(e.ctx, rc, c); err != nil {
			slog.Warn("team exit: answer post failed", "ask", ask.ID, "error", err)
			break
		}
	}
	turn := base
	turn.SessionKey = ask.SessionKey
	turn.ChannelID = ask.Workspace
	turn.ChannelKey = ""
	turn.LegacyChannelKey = ""
	turn.Folder = nil // base states the chat channel's folder, not the workspace's
	turn.ReplyCtx = rc
	turn.Reference = nil
	turn.Mentioned = true
	turn.Content = "【" + who + " 在聊天频道回复了你的提问 " + ask.ID + "】\n" + answer
	e.handleMessage(p, &turn)
	return true
}

// stripForwardQuote drops the platform's "[replying to X: <forwarded>]" quote
// so the workspace sees only the user's own words.
func stripForwardQuote(content string, forwarded []string) string {
	for _, f := range forwarded {
		if i := strings.Index(content, f+"]\n"); i >= 0 {
			if rest := strings.TrimSpace(content[i+len(f)+2:]); rest != "" {
				return rest
			}
		}
	}
	return strings.TrimSpace(content)
}

func (e *Engine) asksPath() string {
	if e.dataDir == "" {
		return ""
	}
	return filepath.Join(e.dataDir, "team-asks", e.name+".json")
}

// loadAsksLocked reads the persisted asks once, so a restart keeps open asks.
func (e *Engine) loadAsksLocked() {
	if e.teamExit.loaded {
		return
	}
	e.teamExit.loaded = true
	e.teamExit.asks = map[string]*teamAsk{}
	path := e.asksPath()
	if path == "" {
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var list []*teamAsk
	if json.Unmarshal(b, &list) == nil {
		for _, a := range list {
			if a != nil && a.ID != "" {
				e.teamExit.asks[a.ID] = a
			}
		}
	}
}

func (e *Engine) saveAsksLocked() {
	path := e.asksPath()
	if path == "" {
		return
	}
	list := make([]*teamAsk, 0, len(e.teamExit.asks))
	for _, a := range e.teamExit.asks {
		list = append(list, a)
	}
	b, err := json.Marshal(list)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		slog.Warn("team exit: save asks failed", "error", err)
		return
	}
	if err := AtomicWriteFile(path, b, 0o600); err != nil {
		slog.Warn("team exit: save asks failed", "error", err)
	}
}

func (e *Engine) putAsk(a *teamAsk) {
	e.teamExit.mu.Lock()
	defer e.teamExit.mu.Unlock()
	e.loadAsksLocked()
	e.teamExit.asks[a.ID] = a
	e.saveAsksLocked()
}

// takeAsk removes and returns the ask when it was forwarded to this chat channel.
// An answered ask is closed; a later reply is an ordinary chat message.
func (e *Engine) takeAsk(id, platform, parent string) *teamAsk {
	e.teamExit.mu.Lock()
	defer e.teamExit.mu.Unlock()
	e.loadAsksLocked()
	a := e.teamExit.asks[id]
	if a == nil || a.Platform != platform || a.Parent != parent {
		return nil
	}
	delete(e.teamExit.asks, id)
	e.saveAsksLocked()
	return a
}

// exitPartLabels turns a part's leading 「名：」 into 【名】 (user 10-30 「【背景】，加那种符号」).
var exitPartLabels = []struct{ from, to string }{
	{"背景：", "【背景】"}, {"要你做的：", "【要你做的】"}, {"要你定的：", "【要你定的】"},
	{"要你定：", "【要你定】"}, {"我加的、原话里没有：", "【我加的】"}, {"我加的：", "【我加的】"},
	{"给你的：", "【给你的】"},
}

// spaceExitLines puts one blank line between the non-empty lines of a post and labels each
// part 【…】; the first unlabeled line after 【背景】 is what was done. Multi-line 「给你的：」
// items stay grouped under 【给你的】.
func spaceExitLines(s string) string {
	var out []string
	afterBg, doneLabeled, inGive := false, false, false
	var giveBlock team.GiveBlock
	for _, l := range strings.Split(s, "\n") {
		t := strings.TrimSpace(l)
		if t == "" {
			inGive = false
			continue
		}
		labeled := false
		for _, lb := range exitPartLabels {
			if strings.HasPrefix(t, lb.from) {
				rest := strings.TrimPrefix(t, lb.from)
				l, labeled = lb.to+rest, true
				afterBg = lb.from == "背景："
				inGive = lb.from == "给你的："
				if inGive {
					giveBlock = team.NewGiveBlock(rest)
				}
				break
			}
		}
		if labeled {
			out = append(out, l)
			continue
		}
		if inGive && len(out) > 0 && giveBlock.Accept(t) {
			out[len(out)-1] += "\n" + t
			continue
		}
		inGive = false
		if afterBg && !doneLabeled {
			l, doneLabeled = "【做了什么】"+t, true
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n\n")
}

// maxNotesFileBytes bounds full handoff-note reads in readNotes so pointing Where
// at a huge log or media artifact cannot trigger a gigabyte-scale transient spike.
const maxNotesFileBytes = 4 << 20 // 4 MiB

// readNotes reads a board item's handoff file (its Where); "" when it is not a readable text file.
func readNotes(where string) string {
	path := team.ExpandHome(strings.TrimSpace(where))
	if path == "" || !filepath.IsAbs(path) {
		return ""
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxNotesFileBytes+1))
	if err != nil {
		return ""
	}
	probe := len(b)
	if probe > 8192 {
		probe = 8192
	}
	if bytes.IndexByte(b[:probe], 0) >= 0 {
		return ""
	}
	if len(b) > maxNotesFileBytes {
		// The prefix, not "": exit checks read "" as a handoff without requirements.
		slog.Warn("team exit: notes file is oversized; only its start is checked", "path", path, "limit", maxNotesFileBytes)
		b = cutAtRune(b, maxNotesFileBytes)
	}
	return string(b)
}
