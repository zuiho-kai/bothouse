package core

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/chenhg5/cc-connect/core/team"
)

// The thin path (contrib/lead/th). One task file holds the user's words and the acceptance list;
// the workspace knows only that file and hands back one report; the lead judges it once against
// the list. Nothing sits between the handback and that judgment: no report format rules, no intent
// check, no judge of added settings. What stays is what a program can state as a fact — the
// caller owns the task, the named products are on disk, the named pull requests are green
// (WorkspaceExit, before this is called) — and the held record that survives a restart
// (holdReportForLead, team_report_delivery.go).

// forwardThinExit holds a thin task's report for the lead's one acceptance. It returns "" like
// forwardWorkspaceExitKind does for a held report; what went wrong is noted on the exit outcome.
func (e *Engine) forwardThinExit(ctx context.Context, p Platform, sessionKey, body string, item *teamTaskBoardItem) string {
	ws := sessionChannel(sessionKey)
	if id, stopped := e.workspaceTaskStopped(sessionKey, item); stopped {
		slog.Info("thin exit: the task was stopped by the user; the report stays in the workspace", "workspace", ws, "board_item", id)
		return ""
	}
	owner, err := e.taskOwnerChat(item)
	if err == nil {
		if plat, _, _ := strings.Cut(owner, ":"); plat != p.Name() {
			err = fmt.Errorf("task #%d belongs to %s, another platform than this workspace's", item.ID, owner)
		}
	}
	if err != nil {
		slog.Error("thin exit: no owner chat for the task; the report stays in the workspace", "workspace", ws, "board_item", item.ID, "error", err)
		why := err.Error()
		noteExitOutcome(ctx, func(o *exitOutcome) { o.dropped = why })
		return ""
	}
	_, hline, _ := team.ExitHeadline(body)
	if strings.TrimSpace(hline) == "" {
		hline = strings.TrimSpace(strings.SplitN(body, "\n", 2)[0])
	}
	e.clearAskBounces(sessionKey)
	e.holdReportForLead(ctx, p, teamChannelID(owner), ws, e.exitBotName(), body, sessionKey, item.ID, hline, "", "", item)
	slog.Info("thin exit: report held for the lead's one acceptance", "workspace", ws, "board_item", item.ID)
	return ""
}

// thinAcceptPrompt wakes the lead to judge a thin task's report: the task file, the report, two
// commands. goal is the long-running goal this task is a step of, nil when it is none.
func thinAcceptPrompt(dataDir, wsLabel, bot, body string, item *teamTaskBoardItem, goal *teamTaskBoardItem) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s 工作区 %s 的「%s」交回了 #%d。用户还没看到。\n", leadAcceptMark, wsLabel, bot, item.ID)
	fmt.Fprintf(&b, "任务文件：%s（用户原话和验收标准都在里面）\n", item.Where)
	b.WriteString("\n交回全文：\n" + truncateRelayMore(dataDir, "workspace-report", body, chatLeadWakeLimit) + "\n")
	fmt.Fprintf(&b, "\n你只做一件事：对着任务文件的「验收标准」逐条看成品，过没过。看交回里给的证据，不重做。\n"+
		"- 都过：th ok %d \"逐条：哪条过了、证据是什么\"，系统把交回贴给用户。\n"+
		"- 有没过的：th no %d \"哪条没过、要补什么\"，活回工作区返工。\n", item.ID, item.ID)
	if goal != nil {
		fmt.Fprintf(&b, "这件是长程目标 #%d 的一步，目标原话：%s\n放行后这一轮接着派下一步：对着目标原话挑下一项，写任务文件，th give --goal %d。"+
			"目标原话说到的都做到了就 board done %d 0，在频道说一句目标收了。撤不回、花钱、换方向的先问用户。\n",
			goal.ID, truncateRunes(goal.What, 600), goal.ID, goal.ID)
	}
	return b.String()
}

// thinGoalStepPrompt is goalStepPrompt for a goal handed out on the thin path.
func thinGoalStepPrompt(it teamTaskBoardItem, cur string) string {
	return fmt.Sprintf("[长程目标下一步] 本频道任务板 #%d【%s】这一步 %s 已收口。目标原话：\n%s\n\n"+
		"对着目标原话挑下一项，写任务文件（用户原话、验收标准），th give --goal %d 派出去，不问用户。"+
		"目标原话说到的都做到了就 board done %d 0，在频道说一句目标收了。撤不回、花钱、换方向的先问用户。"+
		"放行时已经派过下一步（#%d 的当前一步已不是 %s）就回 NO_REPLY。",
		it.ID, teamTaskBoardShort(it), cur, it.What, it.ID, it.ID, it.ID, cur)
}
