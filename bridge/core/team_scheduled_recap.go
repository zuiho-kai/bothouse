package core

import (
	"regexp"
	"strings"
)

var recapNeedsAttention = regexp.MustCompile(`更正|纠正|要紧的是|异常|故障|失败|无法|未解决|还没修|没修住|漏报|需你|需要你|请你|请确认|请决定|请授权|【要你定】|[？?]|https?://|附件|交付物`)
var routineUpdate = regexp.MustCompile(`^(?:[【\[]进度[】\]]|没有新(?:进展|结论|变化)|暂无(?:进展|变化|新消息)|一切正常|仍在等待|已催办|已退回返工|已转回原事项)[。！.\s]*$`)

func holdScheduledRecap(engine *Engine, job *TimerJob, text string) bool {
	if job == nil || job.Handoff || job.resume != nil || job.Mute {
		return false
	}
	text = strings.TrimSpace(stripAgentFooterLines(text))
	if recapNeedsAttention.MatchString(text) {
		return false
	}
	_, action, hasAction := strings.Cut(text, "【要你做的】")
	action = strings.TrimSpace(action)
	if hasAction && action != "不用。" && action != "无" {
		return false
	}
	routineSummary := hasAction && strings.Contains(text, "【要紧吗】不急") && strings.Contains(text, "【接下来】")
	if job.ReportID != "" {
		engine.teamExit.mu.Lock()
		report := engine.loadReportsLocked()[job.ReportID]
		delivered := reportInboxResult(report)
		settled := delivered || (report != nil && report.Rejected)
		engine.teamExit.mu.Unlock()
		if delivered && routineSummary && strings.Contains(text, "修好并上线了") {
			return true
		}
		if settled && (routineUpdate.MatchString(text) || strings.Contains(text, "已放行") || strings.Contains(text, "我验过") || strings.Contains(text, "已退回")) {
			return true
		}
	}
	internal := strings.HasPrefix(job.Prompt, "[停摆唤醒] 原事项 #") || strings.HasPrefix(job.Prompt, "[卡住唤醒]") || strings.HasPrefix(job.Prompt, "[整体跟踪]")
	if !internal && !isCheckJob(job.Description, job.Prompt) {
		return false
	}
	return routineUpdate.MatchString(text) || (internal && routineSummary)
}
