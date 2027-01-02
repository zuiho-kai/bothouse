package core

import (
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

func reportInboxResult(rec *pendingReport) bool {
	if rec == nil || !rec.Held || !rec.delivered() || rec.Rejected || rec.Rehomed || rec.Superseded || rec.Waiting {
		return false
	}
	verdict := strings.TrimSpace(rec.Verdict)
	return verdict != "" && verdict != leadUncheckedMark &&
		!strings.HasPrefix(verdict, "撤销：") &&
		!strings.HasPrefix(verdict, sameTaskVerdict("pass", ""))
}

func reportAcceptanceException(engine *Engine, key, reason string) bool {
	engine.teamExit.mu.Lock()
	defer engine.teamExit.mu.Unlock()
	rec := engine.loadReportsLocked()[key]
	if rec == nil || !rec.Held || rec.delivered() {
		return false
	}
	if rec.Exception == reason {
		return true
	}
	rec.Exception = reason
	if err := engine.saveReportsLocked(); err != nil {
		slog.Error("report accept: cannot persist acceptance exception", "board_item", rec.Board, "error", err)
	}
	return true
}

func inboxTaskURL(item *teamTaskBoardItem) string {
	if item == nil {
		return ""
	}
	if item.Post != "" {
		return item.Post
	}
	return item.Card
}

func inboxReports(engines []*Engine) []inboxItem {
	var out []inboxItem
	seen := map[string]bool{}
	lookup := newBoardDirLookup()
	for _, engine := range engines {
		dir := taskBoardDir(engine)
		state := loadTeamChatState(engine.teamChatStatePath())
		for board, failure := range state.StopExceptions {
			identity := "stop:" + strconv.Itoa(board)
			if seen[identity] {
				continue
			}
			item := lookup.byID(dir, board)
			if item == nil || pauseNeedsUser(*item) {
				continue
			}
			stamp, _, _ := chatStopOf(*item, time.Now())
			if stamp == "" || state.StopNotices[board] != chatStopNoticeKey(*item, failure.Chat, time.Now()) {
				continue
			}
			seen[identity] = true
			out = append(out, inboxItem{
				// failure.At keeps the id unique per exception episode so archiving
				// one stop exception does not hide a later one on the same board.
				ID: "exception:" + identity + ":" + strconv.FormatInt(failure.At.Unix(), 10), Kind: "exception", Project: engine.name,
				Title: "#" + strconv.Itoa(board) + " " + teamTaskBoardShort(*item),
				Text:  engine.i18n.T(MsgInboxOwnerException), Channel: failure.Chat,
				ChannelName: inboxChannelName(engine, failure.Chat), Who: item.Who,
				At: failure.At.Format(time.RFC3339Nano), BoardID: board, TaskURL: inboxTaskURL(item),
			})
		}
		engine.teamExit.mu.Lock()
		var reports []pendingReport
		for _, rec := range engine.loadReportsLocked() {
			if rec != nil && (reportInboxResult(rec) || (rec.Held && !rec.delivered() && rec.Exception != "")) {
				reports = append(reports, *rec)
			}
		}
		engine.teamExit.mu.Unlock()
		for _, rec := range reports {
			identity := rec.Platform + ":" + rec.Chat + ":" + rec.Key
			if seen[identity] {
				continue
			}
			seen[identity] = true
			item := lookup.byID(dir, rec.Board)
			title, who := "#"+strconv.Itoa(rec.Board), rec.Bot
			if item != nil {
				title += " " + teamTaskBoardShort(*item)
				if item.Who != "" {
					who = item.Who
				}
			}
			kind, text, at := "result", rec.Body, rec.DeliveredAt
			if rec.Closure != nil && rec.Closure.Result == "stage" {
				summary, detail := team.ExitSplit(rec.Body)
				summary = stripStageSummaryResult(summary)
				// A record delivered without a public conclusion still opens, with its stage and details.
				conclusion, _ := stageConclusion(&rec)
				text = stageAcceptanceText(engine.i18n, conclusion, rec.Closure.Remaining)
				if summary != "" {
					text = joinExitDetail(text, summary)
				}
				text = joinExitDetail(text, detail)
			}
			if rec.Exception != "" && !rec.delivered() {
				kind, at = "exception", rec.CreatedAt
				text = engine.i18n.T(MsgInboxAcceptanceException)
				if rec.Exception == "acceptance_no_verdict" {
					text = engine.i18n.T(MsgInboxMissingGoalVerdict)
				}
			}
			out = append(out, inboxItem{
				ID: kind + ":" + rec.Key, Kind: kind, Project: engine.name,
				Title: title, Text: text, Channel: rec.Platform + ":" + rec.Chat,
				ChannelName: inboxChannelName(engine, rec.Platform+":"+rec.Chat),
				Who:         who, At: at.Format(time.RFC3339Nano), BoardID: rec.Board, TaskURL: inboxTaskURL(item),
			})
		}
	}
	sort.Slice(out, func(left, right int) bool {
		if out[left].At == out[right].At {
			return out[left].ID < out[right].ID
		}
		return out[left].At > out[right].At
	})
	return out
}

// stripStageSummaryResult removes only the structural result line from a report summary
// (the done line after 背景：/【背景】 in a structured report, or the first conclusion line
// in a thin report), preserving original labels and leaving 背景： intact even when its
// wording repeats the conclusion text.
func stripStageSummaryResult(summary string) string {
	lines := strings.Split(summary, "\n")
	hasBg := false
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "背景：") || strings.HasPrefix(t, "【背景】") {
			hasBg = true
			break
		}
	}
	var kept []string
	afterBg, removed, inGive := false, false, false
	var giveBlock team.GiveBlock
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" {
			inGive = false
			continue
		}
		if !removed && strings.HasPrefix(t, "【做了什么】") {
			removed, inGive = true, false
			continue
		}
		labeled := false
		for _, lb := range exitPartLabels {
			prefix := ""
			switch {
			case strings.HasPrefix(t, lb.from):
				prefix = lb.from
			case strings.HasPrefix(t, lb.to):
				prefix = lb.to
			}
			if prefix != "" {
				rest := strings.TrimPrefix(t, prefix)
				labeled = true
				afterBg = lb.from == "背景："
				inGive = lb.from == "给你的："
				if inGive {
					giveBlock = team.NewGiveBlock(rest)
				}
				break
			}
		}
		if labeled {
			kept = append(kept, l)
			continue
		}
		if inGive && len(kept) > 0 && giveBlock.Accept(t) {
			kept = append(kept, l)
			continue
		}
		inGive = false
		if !removed {
			if hasBg {
				if afterBg {
					removed = true
					continue
				}
			} else if !strings.HasPrefix(t, exitPrefix) {
				removed = true
				continue
			}
		}
		kept = append(kept, l)
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}
