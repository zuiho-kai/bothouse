package core

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/chenhg5/cc-connect/core/team"
)

type desktopWorkspaceReport struct {
	Task int    `json:"task"`
	Kind string `json:"kind"`
	Body string `json:"body"`
}

func (r desktopWorkspaceReport) summary(chinese bool) string {
	title := desktopHandoffText(chinese, "Task #%d · Awaiting review", "任务 #%d · 待验收")
	switch r.Kind {
	case exitKindFailed:
		title = desktopHandoffText(chinese, "Task #%d · Failed", "任务 #%d · 失败")
	case exitKindBatch:
		title = desktopHandoffText(chinese, "Task #%d · Progress", "任务 #%d · 阶段进展")
	}
	body := strings.TrimSpace(r.Body)
	if _, unmarked, ok := team.ParseExitKind(body); ok {
		body = unmarked
	}
	sum, _ := team.ExitSplit(body)
	lines := []string{fmt.Sprintf(title, r.Task)}
	if outcome := team.ReportOutcome(sum); outcome != "" {
		lines = append(lines, compactDesktopReportLine(outcome))
	}
	if why, _, waiting := team.WaitExternalOf(body); waiting && why != "" {
		lines = append(lines, desktopHandoffText(chinese, "Waiting on ", "等待：")+compactDesktopReportLine(why))
	}
	if action := team.UserTodo(body); action != "" {
		lines = append(lines, desktopHandoffText(chinese, "Your action: ", "需要你做：")+compactDesktopReportLine(action))
	}
	give, _ := team.GiveLine(sum)
	for _, item := range strings.Fields(give) {
		link := strings.Trim(item, "<>`'“”。，；")
		if u, err := url.Parse(link); err == nil && u.Host != "" && (u.Scheme == "https" || u.Scheme == "http") {
			if !strings.Contains(strings.Join(lines, "\n"), link) {
				lines = append(lines, link)
			}
			break
		}
	}
	return strings.Join(lines, "\n")
}

func compactDesktopReportLine(text string) string {
	const maxRunes = 180
	plain := strings.Join(strings.Fields(text), " ")
	runes := []rune(plain)
	if len(runes) <= maxRunes {
		return plain
	}
	cut := maxRunes
	for i := maxRunes; i > maxRunes-24; i-- {
		if unicode.IsSpace(runes[i]) {
			cut = i
			break
		}
	}
	return string(runes[:cut]) + "…"
}

func (r desktopWorkspaceReport) legacyTitle(chinese bool) string {
	title := desktopHandoffText(chinese, "Workspace report for task #%d (submitted for team review)", "任务 #%d 的工作区汇报（已提交团队验收）")
	switch r.Kind {
	case exitKindFailed:
		title = desktopHandoffText(chinese, "Workspace reported task #%d failed", "工作区报告任务 #%d 失败")
	case exitKindBatch:
		title = desktopHandoffText(chinese, "Workspace update for task #%d", "任务 #%d 的工作区阶段汇报")
	}
	return fmt.Sprintf(title, r.Task)
}

// Older transcripts stored the report as a single message with a bridge-generated heading.
func legacyDesktopWorkspaceReport(entry HistoryEntry) (*desktopWorkspaceReport, bool) {
	if entry.Role != "assistant" || entry.WorkspaceReport != nil {
		return nil, false
	}
	head, body, ok := strings.Cut(entry.Content, "\n\n")
	_, number, hasTask := strings.Cut(head, "#")
	if !ok || !hasTask || body == "" {
		return nil, false
	}
	end := strings.IndexFunc(number, func(r rune) bool { return r < '0' || r > '9' })
	if end >= 0 {
		number = number[:end]
	}
	id, err := strconv.Atoi(number)
	if err != nil || id <= 0 {
		return nil, false
	}
	for _, kind := range []string{team.ExitKindReport, exitKindBatch, exitKindFailed} {
		report := &desktopWorkspaceReport{Task: id, Kind: kind, Body: body}
		for _, chinese := range []bool{false, true} {
			if head == report.legacyTitle(chinese) {
				return report, chinese
			}
		}
	}
	return nil, false
}
