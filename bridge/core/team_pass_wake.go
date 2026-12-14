package core

import (
	"crypto/sha256"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// wakeAssignerOnPass wakes the bot that delegated a task, so its result is followed by the next step
// without manual @-mentions: resolvePassWakeTarget says who. passer is the project that passed the
// report ("" when nobody did, i.e. the unchecked timeout post); when it delegated the task itself it
// is not woken again, thinAcceptPrompt and th ok already told it to go on (#2809).
//
// It queues a silent internal TimerJob rather than @-mentioning the bot in chat, because public
// release posts resolve bot assigners to human owners, notice filters may drop 📬/③ prefixes
// before checking mentions, and a direct TimerJob avoids bot-to-bot channel ping-pong loops.
func wakeAssignerOnPass(e *Engine, passer, chatKey string, boardID int, item *teamTaskBoardItem, verdict, body string, unchecked, closingBoard bool) bool {
	if e == nil {
		return false
	}
	platform, chat, ok := strings.Cut(chatKey, ":")
	if !ok || platform == "" || chat == "" {
		return false
	}
	if _, isWS := e.workspaceOwner(chat); isWS || e.isWorkspaceKey(chatKey) {
		return false
	}
	if item != nil && (item.Probe || isTestWorkTitle(item.What) || isTestWorkTitle(item.Short)) {
		return false
	}
	target := resolvePassWakeTarget(e, platform, item)
	if target == nil || target.name == passer || target.timerScheduler == nil {
		return false
	}
	if closingBoard && goalDepsWillWake(e.reportLead(platform), chatKey, boardID) {
		// Only skip when closing this step immediately satisfies an open goal's current DependsOn
		// and wakeDepsReady has not already woken for that dependency set. That wake goes to this
		// same target (goalStepTarget).
		return false
	}
	now := time.Now()
	desc := "队友放行回调"
	if boardID > 0 {
		desc = fmt.Sprintf("队友放行回调 #%d", boardID)
	}
	silent := true
	job := &TimerJob{
		ID:           passWakeJobID(chatKey, target.name, boardID, item, verdict, body),
		Project:      target.name,
		SessionKey:   chatKey,
		ScheduledAt:  now,
		Prompt:       assignerPassWakePrompt(e.dataDir, e.exitBotName(), boardID, item, verdict, body, unchecked),
		Description:  desc,
		Silent:       &silent,
		SessionMode:  "reuse",
		Forward:      true,
		InjectIfBusy: true,
		ReplyBoard:   boardID,
		CreatedAt:    now,
	}
	if err := target.timerScheduler.addJob(job, true); err != nil {
		slog.Warn("report accept: waking assigner after pass failed", "board_item", boardID, "target", target.name, "error", err)
		return false
	}
	slog.Info("report accept: assigner woken after teammate pass", "board_item", boardID, "from", e.name, "target", target.name, "chat", chatKey)
	return true
}

// goalDepsWillWake: lead runs the board pass (wakeDepsReady) and keeps its DepsWoke.
func goalDepsWillWake(lead *Engine, chatKey string, boardID int) bool {
	if lead == nil || lead.team == nil || boardID <= 0 {
		return false
	}
	closed := closedBoardIDs(lead.team.dir)
	if closed[boardID] {
		return false
	}
	st := loadTeamChatState(lead.teamChatStatePath())
	for _, it := range readTeamTaskBoardFile(lead.team.dir, team.TaskBoardFile) {
		if !it.Goal || !slices.Contains(it.DependsOn, boardID) || lead.leadChatOf(it) != chatKey {
			continue
		}
		if _, woke := st.DepsWoke[depsWokeKey(it)]; !woke && boardDepsClosed(it.DependsOn, closed, boardID) {
			return true
		}
	}
	return false
}

func passWakeJobID(chatKey, targetName string, boardID int, item *teamTaskBoardItem, verdict, body string) string {
	bound := ""
	if item != nil {
		bound = item.Bound
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{
		chatKey,
		targetName,
		strconv.Itoa(boardID),
		bound,
		strings.TrimSpace(verdict),
		strings.TrimSpace(body),
	}, "\x00")))
	return fmt.Sprintf("pass-wake-%x", sum[:10])
}

// resolvePassWakeTarget: who decides what comes after item. The bot that asked for it, when a teammate
// handed it off on that bot's word (th give records it as the assigner); else the dispatcher on the
// board row, whoever the configured lead is; the lead only when that role is not running here.
func resolvePassWakeTarget(e *Engine, platform string, item *teamTaskBoardItem) *Engine {
	if item != nil && item.Assigner != nil && item.Assigner.Kind == CallerBot {
		for _, id := range []string{item.Assigner.ID, item.Assigner.Name} {
			if id != "" {
				if target := e.watchTarget(platform+":", id); target != nil {
					return target
				}
			}
		}
	}
	return e.reportAcceptor(platform, item)
}

// reportPasser: the project that passed rec. by is what report pass said ($CC_PROJECT); an older
// client says nothing, then it is the role the acceptance wake went to.
func reportPasser(e *Engine, platform, by string, item *teamTaskBoardItem) string {
	if by != "" {
		return by
	}
	if x := e.reportAcceptor(platform, item); x != nil {
		return x.name
	}
	return e.name
}

// goalStepTarget: who hands out the next step of goal it, the role resolvePassWakeTarget names for the
// step that closed last; nil when no closed step is on record (the lead then).
func goalStepTarget(e *Engine, chat string, it teamTaskBoardItem) *Engine {
	if it.GoalOwner != "" {
		return e.watchTarget(chat, it.GoalOwner)
	}
	plat, _, ok := strings.Cut(chat, ":")
	if !ok || e.team == nil {
		return nil
	}
	done := readTeamTaskBoardFile(e.team.dir, team.TaskBoardDoneFile)
	for i := len(done) - 1; i >= 0; i-- {
		if done[i].AutoPruned == "" && slices.Contains(it.DependsOn, done[i].ID) {
			return resolvePassWakeTarget(e, plat, &done[i])
		}
	}
	return nil
}

func assignerPassWakePrompt(dataDir, teammate string, boardID int, item *teamTaskBoardItem, verdict, body string, unchecked bool) string {
	var b strings.Builder
	label := ""
	if item != nil {
		if s := teamTaskBoardShort(*item); s != "" {
			label = fmt.Sprintf("【%s】", s)
		}
	}
	idTag := ""
	if boardID > 0 {
		idTag = fmt.Sprintf("#%d", boardID)
	}
	status := "已验收放行"
	if unchecked {
		status = "已超时贴出（" + leadUncheckedMark + "）"
	}
	fmt.Fprintf(&b, "[队友验收放行] 队友「%s」%s%s%s。\n", teammate, idTag, label, status)
	if item != nil && strings.TrimSpace(item.Where) != "" {
		fmt.Fprintf(&b, "交接/位置：%s\n", strings.TrimSpace(item.Where))
	}
	if v := strings.TrimSpace(verdict); v != "" {
		fmt.Fprintf(&b, "队友验收结论：%s\n", v)
	}
	if out := strings.TrimSpace(body); out != "" {
		fmt.Fprintf(&b, "\n交回内容：\n%s\n", truncateRelayMore(dataDir, "team-pass", out, chatLeadWakeLimit))
	}
	b.WriteString("\n这件活的下一步归你定（你是派活方；派活方不在时是主角色）：请对照用户原话自己评判以上结果并决定下一步（例如修改代码、补测、继续推进或答复用户）。\n")
	b.WriteString("（这是系统内部回调通知，结果已贴进频道，无需重复转述；若该任务已完结且无需你评判、修改或跟进，直接回复 NO_REPLY，不要把同一件已完结的活再次派回同一队友。）\n")
	return b.String()
}

// setReportPasser keeps who passed the held report, for the wake after it is posted (a slow post or the
// recovery sweep outlasts the call that passed it).
func setReportPasser(e *Engine, key, by string) {
	e.teamExit.mu.Lock()
	defer e.teamExit.mu.Unlock()
	if rec := e.loadReportsLocked()[key]; rec != nil && by != "" {
		rec.PassedBy = by
		e.saveReportsLocked()
	}
}
