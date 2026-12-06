package team

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Blocker reconciliation at hand-back (#2301, user 12-03 「遇到拦路的,只绕开, 不查为什么,也不回头看
// 结果」, 15:52 「做」). Every 卡点 recorded for the task (`bothouse vent`, written by hand, by bgrun when
// most of a background run's output is failures, or before a foreground retry with changed arguments)
// must come back in the [report] with its cause, or 「没核」 when it could not be checked. The vent list
// itself is the ledger; nothing new is stored.

// ventKeyRunes is how much of a vent's text a report line must quote to be matched to it.
const ventKeyRunes = 16

// VentKey is the start of a vent's text that its report line quotes.
func VentKey(text string) string {
	s := strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(s) > ventKeyRunes {
		s = string([]rune(s)[:ventKeyRunes])
	}
	return s
}

// VentReportLine is the line to put in the report for one vent.
func VentReportLine(text string) string {
	return fmt.Sprintf("- 卡点「%s」—— 原因：%s：为什么卡住，查不了写「没核」）", VentKey(text), ReportBlank)
}

// VentReportProblems: vents of the task the [report] body does not account for. A vent is accounted
// for by a line quoting VentKey(text) that also says 「没核」 or gives a cause after 「原因」.
func VentReportProblems(body string, vents []string) []string {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	var missing []string
	for _, v := range vents {
		key := VentKey(v)
		if key == "" {
			continue
		}
		if !ventAccounted(lines, key) {
			missing = append(missing, VentReportLine(v))
		}
	}
	if missing == nil {
		return nil
	}
	return []string{fmt.Sprintf("这件活记过 %d 条卡点没在交回里对上账：每条加一行写为什么卡住（查不了写「没核」），照抄：\n%s",
		len(missing), strings.Join(missing, "\n"))}
}

// ventAccounted: some line quotes key (VentKey of the vent) and says 「没核」 or gives a cause after 「原因」.
func ventAccounted(lines []string, key string) bool {
	for _, ln := range lines {
		ln = strings.Join(strings.Fields(ln), " ")
		if !strings.Contains(ln, key) || strings.Contains(ln, ReportBlank) {
			continue
		}
		if strings.Contains(ln, "没核") {
			return true
		}
		if i := strings.LastIndex(ln, "原因"); i >= 0 {
			rest := strings.Trim(ln[i+len("原因"):], " ：:，,。")
			if utf8.RuneCountInString(rest) >= 4 {
				return true
			}
		}
	}
	return false
}
