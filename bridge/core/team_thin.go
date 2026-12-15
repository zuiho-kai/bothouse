package core

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// The one path for handed-out work (contrib/lead/th). One task file holds the user's words and the acceptance list;
// the workspace knows only that file and hands back one report; the lead judges it once against
// the list. Nothing sits between the handback and that judgment: no report format rules, no intent
// check, no judge of added settings. What stays is what a program can state as a fact — the
// caller owns the task, the named products are on disk, the named pull requests are green
// (WorkspaceExit, before this is called) — and the held record that survives a restart
// (holdReportForLead, team_report_delivery.go).

// forwardThinExit holds a thin task's report for the lead's one acceptance. It returns "" like
// forwardWorkspaceExitKind does for a held report; what went wrong is noted on the exit outcome.
// A package function: Engine is at its method ceiling (engine_shape_test.go).
func forwardThinExit(e *Engine, ctx context.Context, p Platform, sessionKey, body string, item *teamTaskBoardItem) string {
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
	// facts a program can state: stale test log (#2408) + PR skipped checks (#2764)
	var checks []string
	if s := staleTestLogNote(e.backgroundRunsDir(), body); s != "" {
		checks = append(checks, s)
	}
	if s := prCheckSkippedNote(ctx, body); s != "" {
		checks = append(checks, s)
	}
	check := strings.Join(checks, "\n")
	e.holdReportForLead(ctx, p, teamChannelID(owner), ws, e.exitBotName(), body, sessionKey, item.ID, hline, "", check, item)
	slog.Info("thin exit: report held for the lead's one acceptance", "workspace", ws, "board_item", item.ID)
	return ""
}

// passNextLine tells acceptor lead that passing item is not the end, when the next step is its own to
// decide (#2809: 12-11 #2806 was passed by its dispatcher, which then stopped). "" when someone else is
// woken for that (wakeAssignerOnPass), or the goal line above already says so, or the task goes on.
func passNextLine(lead *Engine, platform string, item *teamTaskBoardItem, rec *pendingReport) string {
	if rec.Waiting || rec.Batch || item.Probe || goalOfStep(lead, item.ID) != nil || resolvePassWakeTarget(lead, platform, item) != lead {
		return ""
	}
	return "这件是你派的，放行不是结束，系统不会再叫别人接：放行后这一轮接着定下一步。对着用户原话，还有没做到的就现在派下一件；" +
		"补漏沿原事项续做，不另派同一件事。放行后系统会发成果，不再复述。没有新结论、内部返工或等待时回复 NO_REPLY；需用户决定或发生真实异常才通知。\n"
}

// thinAcceptPrompt wakes the lead to judge a thin task's report: the task file, the report, two
// commands. goal is the long-running goal this task is a step of, nil when it is none.
func thinAcceptPrompt(dataDir, wsLabel, bot, body, check string, item *teamTaskBoardItem, goal *teamTaskBoardItem, waiting, shown bool) string {
	var b strings.Builder
	seen := "用户还没看到"
	if shown {
		seen = "成品已标「验收中」贴给用户看了，你的结论跟在后面"
	}
	fmt.Fprintf(&b, "%s 工作区 %s 的「%s」交回了 #%d。%s。\n", leadAcceptMark, wsLabel, bot, item.ID, seen)
	fmt.Fprintf(&b, "任务文件：%s（用户原话和验收标准都在里面）\n本轮文字不外发。需要拍板用 th ask，真实异常用 bothouse send 明确告知。\n", item.Where)
	b.WriteString("\n交回全文：\n" + truncateRelayMore(dataDir, "workspace-report", body, chatLeadWakeLimit) + "\n")
	if check != "" {
		b.WriteString("\n程序核到（只给你看）：" + check + "\n")
	}
	if !waiting && len(declaredDocuments(body)) > 0 {
		b.WriteString("\n先打开交回中声明的成品。先从原话提取要求，再逐项对照成品，别把建议或成品里的内容当成用户要求。核对事实出处和数量，编造事实或用占位符代替所需内容要退回。用户要求的模板可留填写处。\n")
	}
	fmt.Fprintf(&b, "\n你只做一件事：对着任务文件的「用户原话」和「验收标准」逐条看成品，过没过；验收标准和原话对不上时信原话。看交回里给的证据，不重做。\n"+
		"- 都过：th ok %d \"逐条：哪条过了、证据是什么\"，系统负责投递。送达未确认时先核收件记录，不报完成、不重复发送（有留尾/剩余项须先 board add/backlog 补卡号或写明放弃，不写无卡号的「我自己收」）。\n"+
		"- 有没过的："+reworkCommand+"，活回工作区返工。已由非作者在同一版本实际入口验过的项目直接用原证据，只补缺项和受改动影响的项。返工不另开事项，不叫用户代传。没有新的用户决定或异常就回复 NO_REPLY。\n", item.ID, item.ID)
	if !waiting {
		fmt.Fprintf(&b, "%d 分钟内没有结论，系统保留交回并在收件箱列出验收异常，不向用户发布未验收成果。\n", int(leadAcceptTimeout/time.Minute))
	}
	if waiting {
		b.WriteString("这是中间进度：工作区写了「等外部」，活没做完也不用做完。只看它说的进度属不属实；th ok 后活不关，到点系统接着做。\n")
	}
	if goal != nil && goal.WholeTask {
		fmt.Fprintf(&b, "这是整件任务 #%d 的一个子项，只验本项。系统会在全部子项放行后另请负责人核实原目标并汇报，不要自行关总单或重复汇报。\n", goal.ID)
	} else if goal != nil {
		fmt.Fprintf(&b, "这件是长程目标 #%d 的一步，目标原话：%s\n放行后这一轮接着派下一步：对着目标原话挑下一项，写任务文件，th give --goal %d。"+
			"不按步数设上限；连着两步量不出进展、要花钱、撤不回、换方向才停下找用户。目标原话说到的都做到了就 board done %d 0，在频道说一句目标收了。\n",
			goal.ID, truncateRunes(goal.What, 600), goal.ID, goal.ID)
	}
	return b.String()
}
