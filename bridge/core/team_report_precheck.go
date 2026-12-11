package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// Handback precheck (user 12-01 「做」: 「交回那一刻程序先检查格式、截图有没有、CI 绿没绿、产物在不在。
// 不过的当场退回给干活的人，不叫醒验收的人。验收的人只看一件事：成品合不合你的原话。」).
// Every workspace handback goes through WorkspaceExit (th back, POST /team/workspace/exit,
// DSH), so the check sits there, before the task's state moves: a failing report is refused with
// the reason, the task stays in the workspace, and the lead is never woken for it. Format and
// screenshot checks stay where they were (ReportPreflight, forwardWorkspaceExitKind); this adds the
// two the program can see and the model kept getting wrong: named products that are not on disk,
// and a pull request whose checks are red or still running.

// ErrWorkspaceExitPrecheck: the handback failed the program's precheck and was not taken.
var ErrWorkspaceExitPrecheck = errors.New("交回预检没过，没有交回，主角色没被叫醒")

// reportProductPathRe: a local path to a product file — an image, a video, audio, a document or an
// archive (absolute or ~/). Source code is not a product and is not checked here.
var reportProductPathRe = regexp.MustCompile(`(?i)(?:~/|/)[^\s"'` + "`" + `<>()（）「」，。；：、]*\.(?:png|jpe?g|gif|webp|svg|mp4|mov|webm|mkv|m4v|avi|mp3|wav|m4a|md|markdown|txt|pdf|html?|csv|docx?|xlsx?|pptx?|zip)`)

// reportNameGoesOn: the text right after a matched path is still the file's name.
var reportNameGoesOn = regexp.MustCompile(`^(?:\.?[A-Za-z0-9_-])`)

// reportVentLine: a blocker line is the vent list's own text (team.VentReportLine); the program
// writes it into the report, so a path in it is not a product.
var reportVentLine = regexp.MustCompile(`^[\t ]*-[\t ]*卡点「`)

// reportGoneWords: a line saying the file was removed on purpose; its path is not a product.
var reportGoneWords = regexp.MustCompile(`(?i)删[了掉除]|删除|移除|清[理掉]了|deleted|removed|\brm\b`)

// reportPRNumberRe: 「PR #123」 written without a link; the repository comes from the report's other GitHub links.
var reportPRNumberRe = regexp.MustCompile(`(?i)\bPR\s*#\s*([1-9]\d*)`)

// reportRepoRe: a GitHub repository named by a link in the report.
var reportRepoRe = regexp.MustCompile(`https://github\.com/([\w.-]+/[\w.-]+?)(?:\.git)?(?:[/#?\s)）]|$)`)

// localProductRoots: only paths here are known to be on this machine; a path on a server
// (/opt/..., /srv/...) cannot be checked and is let through.
func localProductRoot(path string) bool {
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(path, home+"/") {
		return true
	}
	for _, root := range []string{"/tmp/", "/private/tmp/", "/private/var/folders/", "/var/folders/"} {
		if strings.HasPrefix(path, root) {
			return true
		}
	}
	return false
}

// missingReportProducts lists the product paths body names that are not on disk, each once.
// Quoted blocks (command output) and lines that say the file was deleted are skipped.
func missingReportProducts(body string, exists func(string) bool) []string {
	fenced := fencedSpans(body)
	seen := map[string]bool{}
	var out []string
	for _, m := range reportProductPathRe.FindAllStringIndex(body, -1) {
		if !pathStartsHere(body, m[0]) {
			continue // part of a URL or a longer word
		}
		if reportNameGoesOn.MatchString(body[m[1]:]) {
			continue // restart.md.before is not restart.md (#2522: a backup's name sent the report back)
		}
		quoted := false
		for _, f := range fenced {
			if m[0] >= f[0] && m[0] < f[1] {
				quoted = true
				break
			}
		}
		if quoted {
			continue
		}
		ls := strings.LastIndex(body[:m[0]], "\n") + 1
		le := strings.Index(body[m[1]:], "\n")
		if le < 0 {
			le = len(body) - m[1]
		}
		if reportVentLine.MatchString(body[ls:]) || reportGoneWords.MatchString(reportProductPathRe.ReplaceAllString(body[ls:m[1]+le], " ")) {
			continue
		}
		raw := body[m[0]:m[1]]
		path := filepath.Clean(team.ExpandHome(raw))
		if seen[path] || !localProductRoot(path) {
			continue
		}
		seen[path] = true
		if !exists(path) {
			out = append(out, raw)
		}
	}
	return out
}

// reportPullRequests: the PR links in body, plus 「PR #n」 when the report links exactly one repository.
func reportPullRequests(body string) []string {
	out := team.PullRequestLinks(body)
	seen := map[string]bool{}
	for _, u := range out {
		seen[u] = true
	}
	repos := map[string]bool{}
	for _, m := range reportRepoRe.FindAllStringSubmatch(body, -1) {
		repos[m[1]] = true
	}
	if len(repos) != 1 {
		return out
	}
	var repo string
	for r := range repos {
		repo = r
	}
	for _, m := range reportPRNumberRe.FindAllStringSubmatch(body, -1) {
		u := "https://github.com/" + repo + "/pull/" + m[1]
		if !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	return out
}

// prCheck is one check of a pull request as `gh pr checks --json name,bucket` gives it
// (bucket: pass, fail, pending, skipping, cancel).
type prCheck struct {
	Name   string `json:"name"`
	Bucket string `json:"bucket"`
}

// reportPRChecks reads a pull request's checks; swapped in tests. An error lets the report through.
var reportPRChecks = func(ctx context.Context, url string) ([]prCheck, error) {
	gh, err := exec.LookPath("gh")
	if err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	// gh exits non-zero while checks fail or run; the JSON on stdout is still the answer.
	out, runErr := exec.CommandContext(cctx, gh, "pr", "checks", url, "--json", "name,bucket").Output()
	var checks []prCheck
	if err := json.Unmarshal(out, &checks); err != nil {
		if runErr != nil {
			return nil, runErr
		}
		return nil, err
	}
	return checks, nil
}

// prCheckProblems: a red or still-running check on a pull request the report hands over. A failing
// check the report names (it says why it is not this change's) passes. gh missing or the PR not found: logged, not blocked.
func prCheckProblems(ctx context.Context, body string) []string {
	var problems []string
	for _, url := range reportPullRequests(body) {
		checks, err := reportPRChecks(ctx, url)
		if err != nil {
			slog.Info("report precheck: PR checks not readable; not blocked", "pr", url, "error", err)
			continue
		}
		var failed, pending []string
		for _, c := range checks {
			switch c.Bucket {
			case "fail":
				if !strings.Contains(body, c.Name) {
					failed = append(failed, c.Name)
				}
			case "pending":
				pending = append(pending, c.Name)
			}
		}
		if len(failed) > 0 {
			problems = append(problems, fmt.Sprintf("%s 有检查失败：%s。打开看原因：这次改动弄的就修好再推；和这次无关的，在汇报里点出检查名、写明依据再交", url, strings.Join(failed, "、")))
		} else if len(pending) > 0 {
			problems = append(problems, fmt.Sprintf("%s 的检查还在跑（%s）。用 bgrun 挂 gh pr checks %s --watch，绿了再交", url, strings.Join(pending, "、"), url))
		}
	}
	return problems
}

// prCheckSkippedNote: non-blocking factual note for the lead when a PR cited in the report has
// skipped checks (e.g. bridge-go skipped on pull_request per ci.yml). Does not block handback
// (preserving hard rule [R-test]), so the lead sees skipped checks clearly and never treats
// skipped as passed (2026-12-11 #2764, 12-10 reflection a #8).
func prCheckSkippedNote(ctx context.Context, body string) string {
	var notes []string
	for _, url := range reportPullRequests(body) {
		checks, err := reportPRChecks(ctx, url)
		if err != nil {
			continue
		}
		var skipped []string
		for _, c := range checks {
			if c.Bucket == "skipping" {
				skipped = append(skipped, c.Name)
			}
		}
		if len(skipped) > 0 {
			notes = append(notes, fmt.Sprintf("%s 有跳过检查（%s），跳过项不算通过，汇报请列清已跑/跳过/未跑", url, strings.Join(skipped, "、")))
		}
	}
	return strings.Join(notes, "；")
}

// reportPrecheckProblems is why a handback is refused before anyone is woken; nil: it goes on.
// A report waiting outside (「等外部：」) is progress, not a product: its PR is watched while it waits
// and its products may not exist yet.
func reportPrecheckProblems(ctx context.Context, body string) []string {
	if _, _, waiting := team.WaitExternalOf(body); waiting {
		return nil
	}
	return append(ReportProductProblems(body), prCheckProblems(ctx, body)...)
}

// ReportProductProblems: the products a report names that are not on disk. `report check` lists them
// with the draft's other problems, so a report does not pass there only to be refused here (#2522).
func ReportProductProblems(body string) []string {
	if _, _, waiting := team.WaitExternalOf(body); waiting {
		return nil
	}
	var problems []string
	for _, p := range missingReportProducts(body, team.LocalFileExists) {
		problems = append(problems, "汇报里写的 "+p+" 不在这台机器上：写错了路径就改对，还没生成就做出来再交")
	}
	return problems
}
