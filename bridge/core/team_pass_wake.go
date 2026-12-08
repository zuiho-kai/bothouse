package core

import (
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// wakeAssignerOnPass wakes the upstream bot that delegated a task (or the chat's team lead when a
// non-lead teammate accepted a workspace report / deliverable), so cross-teammate reviews and
// co-authored work resume with the assigner without manual @-mentions.
//
// It queues a silent internal TimerJob rather than @-mentioning the bot in chat, because public
// release posts resolve bot assigners to human owners, notice filters may drop 📬/③ prefixes
// before checking mentions, and a direct TimerJob avoids bot-to-bot channel ping-pong loops.
func wakeAssignerOnPass(e *Engine, platform, chat string, boardID int, item *teamTaskBoardItem, verdict, body string, unchecked bool) bool {
	if e == nil || platform == "" || chat == "" {
		return false
	}
	chatKey := platform + ":" + chat
	if e.isWorkspaceKey(chatKey) {
		return false
	}
	if _, isWS := e.workspaceOwner(chat); isWS {
		return false
	}
	if item != nil && (item.Probe || isTestWorkTitle(item.What) || isTestWorkTitle(item.Short)) {
		return false
	}
	target := resolvePassWakeTarget(e, platform, item)
	if target == nil || target == e || target.name == e.name || target.timerScheduler == nil {
		return false
	}
	if !unchecked && target.isTeamLead() && goalOfStep(e, boardID) != nil {
		// Long-running goal steps trigger wakeDepsReady with goalStepPrompt upon board acceptance.
		return false
	}
	silent := true
	job := &TimerJob{
		ID:           GenerateTimerID(),
		Project:      target.name,
		SessionKey:   chatKey,
		ScheduledAt:  time.Now(),
		Prompt:       assignerPassWakePrompt(e.dataDir, e.exitBotName(), boardID, item, verdict, body, unchecked),
		Description:  passWakeDescription(boardID),
		Silent:       &silent,
		Forward:      true,
		InjectIfBusy: true,
		ReplyBoard:   boardID,
		CreatedAt:    time.Now(),
	}
	if err := target.timerScheduler.AddJob(job); err != nil {
		slog.Warn("report accept: waking assigner after pass failed", "board_item", boardID, "target", target.name, "error", err)
		return false
	}
	slog.Info("report accept: assigner woken after teammate pass", "board_item", boardID, "from", e.name, "target", target.name, "chat", chatKey)
	return true
}

func resolvePassWakeTarget(e *Engine, platform string, item *teamTaskBoardItem) *Engine {
	engines := e.watchEngines()
	if item != nil && item.Assigner != nil && item.Assigner.Kind == CallerBot {
		assignerID := watchOwnerID(item.Assigner.ID)
		if assignerID != "" {
			for _, x := range engines {
				if x == nil || x.lookupReadyPlatform(platform) == nil {
					continue
				}
				if sm, ok := x.lookupReadyPlatform(platform).(SelfMentioner); ok {
					if id := watchOwnerID(sm.SelfMention()); id != "" && id == assignerID {
						if x == e || x.name == e.name || x.timerScheduler == nil {
							return nil
						}
						return x
					}
				}
			}
		}
		for _, x := range engines {
			if x == nil || x.lookupReadyPlatform(platform) == nil {
				continue
			}
			if (item.Assigner.ID != "" && x.name == item.Assigner.ID) ||
				(item.Assigner.Name != "" && (x.DisplayName() == item.Assigner.Name || x.name == item.Assigner.Name)) {
				if x == e || x.name == e.name || x.timerScheduler == nil {
					return nil
				}
				return x
			}
		}
	}
	if e.isTeamLead() {
		return nil
	}
	return e.reportLead(platform)
}

func passWakeDescription(boardID int) string {
	if boardID > 0 {
		return fmt.Sprintf("队友放行回调 #%d", boardID)
	}
	return "队友放行回调"
}

func assignerPassWakePrompt(dataDir, teammate string, boardID int, item *teamTaskBoardItem, verdict, body string, unchecked bool) string {
	var b strings.Builder
	label := ""
	if item != nil {
		if s := teamTaskBoardShort(*item); s != "" {
			label = fmt.Sprintf("【%s】", s)
		}
	}
	status := "已验收放行"
	if unchecked {
		status = "已超时贴出（" + leadUncheckedMark + "）"
	}
	if boardID > 0 {
		fmt.Fprintf(&b, "[队友验收放行] 队友「%s」#%d%s%s。\n", teammate, boardID, label, status)
	} else {
		fmt.Fprintf(&b, "[队友验收放行] 队友「%s」%s%s。\n", teammate, label, status)
	}
	if item != nil && strings.TrimSpace(item.Where) != "" {
		fmt.Fprintf(&b, "交接/位置：%s\n", strings.TrimSpace(item.Where))
	}
	if v := strings.TrimSpace(verdict); v != "" {
		fmt.Fprintf(&b, "队友验收结论：%s\n", v)
	}
	if out := strings.TrimSpace(body); out != "" {
		fmt.Fprintf(&b, "\n交回内容：\n%s\n", truncateRelayMore(dataDir, "team-pass", out, chatLeadWakeLimit))
	}
	b.WriteString("\n你是本任务的派活方/频道主角色：请对照用户原话自己评判以上结果并决定下一步（例如修改代码、补测、继续推进或答复用户）。\n")
	b.WriteString("（这是系统内部回调通知，结果已贴进频道，无需重复转述；若该任务已完结且无需你评判、修改或跟进，直接回复 NO_REPLY，不要把同一件已完结的活再次派回同一队友。）\n")
	return b.String()
}
