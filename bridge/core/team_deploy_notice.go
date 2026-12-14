package core

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

type deployReport struct {
	Board                 int
	Bound, Chat, Previous string
	PRs, Merges           []string
	Sent                  string `json:",omitempty"`
}

type deployNotePoster interface {
	PostDeployNote(context.Context, string, string) (string, error)
}

func (entry deployReport) included(changes map[string]string) bool {
	if len(entry.Merges) == 0 && len(entry.PRs) != 1 {
		return false
	}
	for _, prefix := range entry.Merges {
		if !deployCommitRE.MatchString(prefix) || !slices.ContainsFunc(entry.PRs, func(number string) bool {
			merge := changes[number]
			return len(merge) == 40 && deployCommitRE.MatchString(merge) && strings.HasPrefix(merge, prefix)
		}) {
			return false
		}
	}
	if len(entry.Merges) != 0 {
		return true
	}
	merge := changes[entry.PRs[0]]
	return len(merge) == 40 && deployCommitRE.MatchString(merge)
}

var bridgePull = regexp.MustCompile(`^https://github\.com/zuiho-kai/bothouse/pull/([1-9][0-9]*)$`)
var reportedMerge = regexp.MustCompile("(?i)(?:合入提交|合并提交|mergeCommit|merge commit)[ ：:=`]*([0-9a-f]{7,40})\\b")

func (e *Engine) trackDeployReport(item *teamTaskBoardItem, report pendingReport) {
	if item == nil || item.Probe || report.Batch || report.Waiting || report.Rejected || report.Failed || report.Board <= 0 || item.ID != report.Board ||
		item.Bound == "" || item.Bound != report.HeldBound || item.Chat != report.Platform+":"+report.Chat ||
		e.dataDir == "" || !deployCommitRE.MatchString(CurrentCommit) {
		return
	}
	entry := deployReport{Board: report.Board, Bound: item.Bound, Chat: item.Chat, Previous: CurrentCommit}
	if binding := item.PRBinding; binding != nil {
		if binding.NoDeploy || binding.Bound != item.Bound {
			return
		}
		if match := bridgePull.FindStringSubmatch(binding.URL); match != nil {
			entry.PRs = []string{match[1]}
		}
	} else {
		if !strings.Contains(report.Headline, "未上线") && !strings.Contains(report.Headline, "未部署") {
			return
		}
		for _, match := range reportedMerge.FindAllStringSubmatch(report.Body, -1) {
			entry.Merges = append(entry.Merges, strings.ToLower(match[1]))
		}
		if len(entry.Merges) == 0 {
			return
		}
		for _, link := range reportPullRequests(report.Body) {
			if match := bridgePull.FindStringSubmatch(link); match != nil {
				entry.PRs = append(entry.PRs, match[1])
			}
		}
	}
	if len(entry.PRs) == 0 {
		return
	}
	path := filepath.Join(e.dataDir, teamReportDir, "deploy", reportKey(report.Platform, report.Chat, "", "deploy", report.Board, item.Bound)+".json")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		return
	}
	if err := writeJSONFile(path, entry, 0600); err != nil {
		slog.Warn("release: saving deployment notice failed", "board", report.Board, "error", err)
	}
}

func (e *Engine) announceDeployReports(commit string) {
	if e.dataDir == "" || ProcessRetiring() {
		return
	}
	dir := filepath.Join(e.dataDir, teamReportDir, "deploy")
	paths, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(paths) == 0 {
		return
	}
	lock, err := os.OpenFile(filepath.Join(dir, "send.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return
	}
	defer lock.Close()
	if !tryLockFile(lock) {
		return
	}
	defer unlockFile(lock)
	pending := map[string]deployReport{}
	queries := map[string][]string{}
	for _, path := range paths {
		var entry deployReport
		if !readJSONFile(path, &entry) || entry.Sent != "" || entry.Previous == commit || !deployCommitRE.MatchString(entry.Previous) {
			continue
		}
		pending[path] = entry
		queries[entry.Previous] = append(queries[entry.Previous], entry.PRs...)
	}
	groups := map[string][]string{}
	for previous, numbers := range queries {
		slices.Sort(numbers)
		args := append([]string{"deployed-changes", previous, commit}, slices.Compact(numbers)...)
		out, err := e.runLeadScript(teamMainChat(e.dataDir), "board", args...)
		var included map[string]string
		if err != nil || json.Unmarshal(out, &included) != nil {
			slog.Warn("release: deployment comparison unavailable", "commit", commit, "error", err)
			continue
		}
		for path, entry := range pending {
			if entry.Previous == previous && entry.included(included) {
				groups[entry.Chat] = append(groups[entry.Chat], path)
			}
		}
	}
	for chat, batch := range groups {
		platform, _, ok := strings.Cut(chat, ":")
		poster, ready := e.lookupReadyPlatform(platform).(deployNotePoster)
		if !ok || !ready || chatOf(chat) != chat || e.teamBoardKindOf(chat) != teamBoardSummary {
			continue
		}
		slices.SortFunc(batch, func(left, right string) int { return pending[left].Board - pending[right].Board })
		var lines, delivered []string
		for _, path := range batch {
			entry := pending[path]
			item := e.boardItemByID(entry.Board)
			if item == nil || item.Chat != chat || item.Bound != entry.Bound || item.Probe || item.AutoPruned != "" || reportExecutionBlock(e, entry.Board, item, entry.Bound) != "" {
				continue
			}
			if binding := item.PRBinding; binding != nil {
				match := bridgePull.FindStringSubmatch(binding.URL)
				if binding.NoDeploy || binding.Bound != entry.Bound || match == nil || len(entry.PRs) != 1 || entry.PRs[0] != match[1] {
					continue
				}
			} else if len(entry.Merges) == 0 {
				continue
			}
			lines = append(lines, fmt.Sprintf("#%d %s", entry.Board, teamTaskBoardShort(*item)))
			delivered = append(delivered, path)
		}
		if len(lines) == 0 || ProcessRetiring() || !e.isTeamLead() {
			continue
		}
		ctx, cancel := context.WithTimeout(e.ctx, 15*time.Second)
		_, err := poster.PostDeployNote(ctx, chat, e.i18n.Tf(MsgDeployReports, commit, strings.Join(lines, "\n")))
		cancel()
		if err != nil {
			slog.Warn("release: deployment notice failed", "chat", chat, "error", err)
			continue
		}
		for _, path := range delivered {
			entry := pending[path]
			entry.Sent = commit
			if err := writeJSONFile(path, entry, 0600); err != nil {
				slog.Error("release: recording notice failed", "board", entry.Board, "error", err)
			}
		}
	}
}
