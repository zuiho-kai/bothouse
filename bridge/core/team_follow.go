package core

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

const (
	followInterval = 30 * time.Minute
	// Source: bounded defer matching short turn checks while skipping redundant goal-review wakes on active workspaces.
	followBusyDefer = 10 * time.Minute
	// Source: cap busy deferrals at the existing goal review interval.
	followMaxBusyDefer = followInterval
	// Source: non-author stage reviews read diffs and run checks; avoid re-dispatching while in progress.
	stageReviewTimeout      = 60 * time.Minute
	stageReviewQueueTimeout = 20 * time.Minute
	stageReviewSwapCap      = 2
	goalEscalateDesc        = "目标升级 #"
)

// followNow is the clock for goal events (tests replay an incident on a fixed timeline).
var followNow = time.Now

type followRecord struct {
	StepKey, WorkKey                                                   string
	IdleRounds                                                         int
	Snapshots                                                          map[int]string
	Owner, Version, Snapshot, Pending, EscalationID, LastNotice        string
	Reason, Result, Failure, Risk, Decision                            string
	Plan, Actor                                                        string
	Due, Checked, LastProgress, Started, BusySince                     time.Time
	Attempts, Failures                                                 int
	Paused, Escalated                                                  bool
	StageManaged, StageReview, StageReviewDone, StageFallbackNotified  bool
	StageAuthor, StageRemaining, ReviewAssignee                        string
	StageOriginalAuthor, StageFixAuthor, StageFixCommit, StageSwapNote string
	StageSwapUpdatedAt                                                 string `json:"StageSwapUpdatedAt,omitempty"`
	StageSwapCount                                                     int
	StageSwapPending, StageSwapEscalated                               bool
	PendingSwapSync                                                    *stageSwapPendingSync `json:"PendingSwapSync,omitempty"`
	StageRequestedAt                                                   time.Time
	ManualReviewID                                                     int
	ManualReviewBound                                                  string
	IgnoredManualReviews                                               map[int]string `json:"IgnoredManualReviews,omitempty"`
	StageReviewJobs                                                    []string
	Promises                                                           []followPromiseRecord
	Seen                                                               []string
}

type followPromiseRecord struct {
	By, Text, Trigger string
	Due, Resolved     time.Time
}

type followBook map[int]*followRecord

func followKey(parts ...any) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%#v", parts))))[:24]
}

func followTransaction(dir string, change func(followBook) bool) error {
	path := filepath.Join(dir, "goal-follow.json")
	unlock, err := team.LockBoardFile(path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	book := followBook{}
	raw, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(raw, &book); err != nil || book == nil {
			return fmt.Errorf("invalid goal records: %v", err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if !change(book) {
		return nil
	}
	raw, err = json.Marshal(book)
	if err != nil {
		return err
	}
	return AtomicWriteFile(path, raw, 0600)
}

func followHalted(item teamTaskBoardItem) bool {
	return item.UserPaused || item.Paused != "" && (item.Halted || strings.HasPrefix(strings.TrimSpace(item.PauseWhy), "用户"))
}

func followBlocked(items []teamTaskBoardItem) map[int]bool {
	blocked := map[int]bool{}
	for _, item := range items {
		if followHalted(item) {
			blocked[item.ID] = true
			if item.Goal {
				for _, step := range item.GoalSteps {
					blocked[step] = true
				}
				for _, dep := range item.DependsOn {
					blocked[dep] = true
				}
			}
		}
	}
	return blocked
}

func followRoots(items []teamTaskBoardItem) map[int]teamTaskBoardItem {
	roots := map[int]teamTaskBoardItem{}
	for _, item := range items {
		if item.Probe || item.Backlog != "" || item.ID <= 0 {
			continue
		}
		if item.Goal {
			for _, step := range item.DependsOn {
				roots[step] = item
			}
			roots[item.ID] = item
		} else if _, ok := roots[item.ID]; !ok {
			roots[item.ID] = item
		}
	}
	return roots
}

func followVersionOf(item teamTaskBoardItem) string {
	return followKey(item.ID, item.GoalOwner, item.GoalVersion, item.DependsOn, item.PausedAt, item.Bound, followHalted(item))
}

func (record *followRecord) clearStage() {
	record.StageManaged = false
	record.StageReview = false
	record.StageReviewDone = false
	record.StageFallbackNotified = false
	record.StageAuthor = ""
	record.StageRemaining = ""
	record.ReviewAssignee = ""
	record.StageOriginalAuthor = ""
	record.StageFixAuthor = ""
	record.StageFixCommit = ""
	record.StageSwapUpdatedAt = ""
	record.StageSwapCount = 0
	record.StageSwapPending = false
	record.StageSwapEscalated = false
	record.StageSwapNote = ""
	record.StageRequestedAt = time.Time{}
	record.ManualReviewID = 0
	record.ManualReviewBound = ""
	record.IgnoredManualReviews = nil
	record.StageReviewJobs = nil
	record.Pending = ""
	record.Due = time.Time{}
	record.Attempts = 0
	record.Escalated = false
	record.EscalationID = ""
	record.Started = time.Time{}
}

func (book followBook) bind(item teamTaskBoardItem, fallback string, now time.Time) *followRecord {
	record := book[item.ID]
	if record == nil {
		record = &followRecord{Owner: firstNonEmpty(item.GoalOwner, item.Dispatcher, fallback), LastProgress: now}
		book[item.ID] = record
	}
	version := followVersionOf(item)
	if record.Version != version {
		wasStageManaged := record.StageManaged
		wasPaused := record.Paused
		pending := record.Pending != ""
		if wasStageManaged {
			record.clearStage()
		}
		reconcileFollowSwapState(item, record)
		record.Pending = ""
		if !wasStageManaged && record.Version != "" && (wasPaused || pending || item.GoalOwner != "" && item.GoalOwner != record.Owner) {
			record.request("交接或恢复，核对最新事实", now)
		}
		record.Owner = firstNonEmpty(item.GoalOwner, record.Owner, fallback)
		record.Version, record.Pending, record.Paused = version, "", followHalted(item)
		record.Started = time.Time{}
	}
	return record
}

func (record *followRecord) request(reason string, when time.Time) {
	if record.Pending != "" {
		return
	}
	record.Reason, record.Due, record.Attempts, record.Escalated = reason, when, 0, false
	record.EscalationID, record.Started = "", time.Time{}
}

func (record *followRecord) remember(key string) bool {
	if slices.Contains(record.Seen, key) {
		return false
	}
	record.Seen = append(record.Seen, key)
	if len(record.Seen) > 128 {
		record.Seen = record.Seen[1:]
	}
	return true
}

func (record *followRecord) observe(evidence followEvidence, author string, now time.Time, responsible bool) {
	if evidence.Promise != "" && !slices.ContainsFunc(record.Promises, func(saved followPromiseRecord) bool {
		return saved.Resolved.IsZero() && saved.Text == evidence.Promise && saved.By == author
	}) {
		record.Promises = append(record.Promises, followPromiseRecord{By: author, Text: evidence.Promise, Trigger: evidence.Trigger, Due: evidence.Due})
		if record.Due.IsZero() || evidence.Due.Before(record.Due) {
			record.request("承诺到期，核实实际结果", evidence.Due)
		}
	}
	if evidence.Failure != "" {
		if record.Failure != evidence.Failure {
			record.Failures = 0
		}
		record.Failure = evidence.Failure
		record.Failures++
		if record.Failures == 2 {
			record.request("连续失败，保留现场并换方法", now)
		}
	}
	if evidence.Risk != "" && record.Risk != evidence.Risk {
		record.Risk = evidence.Risk
		record.request("核实风险、遗漏和可提前准备的部分", now)
	}
	if evidence.Decision != "" {
		record.Decision = evidence.Decision
	}
	if !responsible || record.Paused {
		return
	}
	if evidence.Result != "" && evidence.Result != record.Result && evidence.Failure == "" {
		record.Result, record.LastProgress, record.Failures, record.BusySince = evidence.Result, now, 0, time.Time{}
		record.Attempts, record.Escalated, record.Due, record.Pending = 0, false, time.Time{}, ""
		for index, promise := range record.Promises {
			if promise.Resolved.IsZero() && (promise.By == author || strings.Contains(evidence.Result, promise.Trigger)) && promise.Text != evidence.Promise {
				record.Promises[index].Resolved = now
			}
		}
	}
	if evidence.Plan != "" && evidence.Actor != "" && evidence.Check.After(now) && (record.Plan != evidence.Plan || record.Actor != evidence.Actor) {
		record.Plan, record.Actor, record.Pending = evidence.Plan, evidence.Actor, ""
		record.request("核对已安排的下一步", evidence.Check)
	}
}

var followNumber = regexp.MustCompile(`#([0-9]+)\b`)
var followReply = regexp.MustCompile(`登录|验证|恢复|答复|反馈|结果|进展|报错|失败|完成|好了|可以了|已处理|继续|下一步|权限|通过|重试|再试|[能可]用了|^([好行是对]|可以|同意|不行|不许|不用了|[AaBbCc])([。！!]|$)`)

// followWaitWord / followOnlyWaits: a wake answered with an acknowledgement or a wait alone
// (「收到，已登记，等答复」) carries nothing a reviewer can act on.
var followWaitWord = regexp.MustCompile(`^(?:收到|好的|好|行|可以|已登记|登记了|已记录|记录了|等答复|等结果|等通知|等回复|等消息|还在等|等待|继续等|等外部|暂无|没有|无|静默|待命|稍等|稍后)$`)

func followOnlyWaits(text string) bool {
	parts := strings.FieldsFunc(text, func(char rune) bool { return strings.ContainsRune("。；;！!，,、 \t\n", char) })
	if len(parts) == 0 {
		return false
	}
	for _, part := range parts {
		if !followWaitWord.MatchString(part) {
			return false
		}
	}
	return true
}

func followMatch(items []teamTaskBoardItem, chat, text string, board int) (teamTaskBoardItem, bool) {
	roots := followRoots(items)
	if board == 0 {
		if match := followNumber.FindStringSubmatch(text); match != nil {
			board, _ = strconv.Atoi(match[1])
		}
	}
	var candidate teamTaskBoardItem
	best := 0
	for _, item := range items {
		root, ok := roots[item.ID]
		if !ok || (item.Chat != chat && item.SK != chat && item.WS != chat) {
			continue
		}
		score := 0
		switch {
		case board > 0:
			if item.ID != board {
				continue
			}
			score = 5
		case item.WS == chat && item.WS != "":
			score = 4
		case len([]rune(item.Short)) >= 2 && strings.Contains(text, item.Short):
			score = 3
		case item.Paused != "" && !followHalted(item) && followReply.MatchString(text):
			score = 2
		case item.Goal && (followReply.MatchString(text) || followPromise.MatchString(text)):
			score = 1
		default:
			continue
		}
		if score > best {
			candidate, best = root, score
		} else if score == best && candidate.ID != root.ID {
			candidate = teamTaskBoardItem{}
		}
	}
	return candidate, candidate.ID > 0
}

func findBoardItem(items []teamTaskBoardItem, id int) (teamTaskBoardItem, bool) {
	if id <= 0 {
		return teamTaskBoardItem{}, false
	}
	for _, item := range items {
		if item.ID == id && !item.Probe && item.Backlog == "" {
			return item, true
		}
	}
	return teamTaskBoardItem{}, false
}

var (
	reviewActionLeadRe  = regexp.MustCompile(`^(?:修|修复|补修|返修|续修|处理|解决|排查|合入|合并|上线|部署|发布|等|等待|待|需要|需|落实|整改|返工|把|将|给|收口|优化|加固|补正)`)
	reviewByFixHeadRe   = regexp.MustCompile(`^(?:按|按照|根据|依据|沿|照)\s*(?:(?:#[1-9][0-9]*\s*)?(?:原单|原任务)?|(?:[\p{L}\p{N}_-]{1,12}\s*)?(?:复审|审稿|终审|代码审查|独立审查|独立复核|交叉审查)(?:\s*#[1-9][0-9]*)?)\s*(?:的?(?:意见|问题|阻塞|缺陷))?\s*(?:返工|返修|续修|修复|修|整改|落实|处理)`)
	reviewBadTailRe     = regexp.MustCompile(`^(?:返工|返修|意见|问题|阻塞|缺陷|修复|整改|加固|通过|不通过|后|完|人|单派发|派发|按钮|入口|弹窗|开关|图标|样式|组件|界面|面板|看板|表单|字段|接口|服务|工具|机器人|页面|系统|功能|脚本|流程|机制|规则|提示|模板|日志|指标|统计|配置|权限|策略|能力|支持|改造|优化)`)
	reviewPostFixHeadRe = regexp.MustCompile(`^(?:(?:#[1-9][0-9]*\s*)?(?:非作者|异模型|交叉|独立|只读|增量){0,3}(?:复审|审稿|代码审查|独立审查|独立复核|交叉审查|终审)\s*(?:#[1-9][0-9]*\s*)?(?:提出的?(?:问题|意见|阻塞|缺陷)|的?(?:问题|意见|阻塞|缺陷)(?:修|修复|处理|整改|清零|消))|(?:对|针对)\s*(?:非作者|异模型|交叉|独立|只读|增量){0,3}(?:复审|审稿|代码审查|独立审查|独立复核|交叉审查|终审)[^。；;\n]*(?:问题|意见|阻塞|缺陷|修复|返工|返修|整改)|[^，。,；;：:\n]{0,20}(?:复审|审稿|代码审查|独立审查|独立复核|交叉审查|终审)(?:通过后|通过|不通过|返工|返修|意见修复))`)
	reviewCardPrefixRe  = regexp.MustCompile(`^(?:【(?:非作者|异模型|交叉|独立|只读|增量|终)?(?:复审|审稿|代码审查|独立审查|独立复核|交叉审查|终审)】|(?:第?[0-9一二三四五六七八九十百]+轮)?(?:非作者|异模型|交叉|独立|只读|增量){0,3}(?:复审|交叉审查|交叉复审|代码审查|独立审查|独立复核|审稿|终审))`)
	reviewTargetFirstRe = regexp.MustCompile(`^#([1-9][0-9]*)\s*(?:非作者|异模型|交叉|独立|只读|增量){0,3}(?:复审|交叉审查|交叉复审|代码审查|独立审查|独立复核|审稿|终审)(?:\s|：|:|$)`)
	reviewActorQualRe   = regexp.MustCompile(`^[\p{L}\p{N}_-]{1,12}\s*(?:作为[^\s，。,；;]{1,12}|按[^\s，。,；;]{1,12})?\s*(?:非作者|异模型|交叉|独立|只读|增量){1,3}(?:复审|交叉审查|交叉复审|代码审查|独立审查|独立复核|审稿|终审)`)
	reviewActorTargetRe = regexp.MustCompile(`^[\p{L}\p{N}_-]{1,12}\s*(?:复审|交叉审查|交叉复审|代码审查|独立审查|独立复核|审稿|终审)\s*#[1-9][0-9]*`)
	reviewForTargetRe   = regexp.MustCompile(`^(?:[\p{L}\p{N}_-]{1,12}\s*作为[^，。,；;\n]{1,16}[，,]\s*)?(?:对|针对)[^。；;\n]*(?:(?:做|进行)(?:第?[0-9一二三四五六七八九十百]+轮)?(?:非作者|异模型|交叉|独立|只读|增量){0,3}(?:复审|审稿|代码审查|独立审查|独立复核|交叉审查|终审)|(?:非作者|异模型|交叉|独立|只读|增量){1,3}(?:复审|审稿|代码审查|独立审查|独立复核|交叉审查|终审))`)
	reviewContextLeadRe = regexp.MustCompile(`^(?:按|按照|根据|依据|沿|照)`)
	reviewQualWordRe    = regexp.MustCompile(`(?:非作者|异模型|交叉|独立|只读|增量){1,3}(?:复审|交叉审查|交叉复审|代码审查|独立审查|独立复核|审稿|终审|复核|审查)`)
	reviewPriorMarkerRe = regexp.MustCompile(`(?:待|准备|安排|完成|通过|已|根据|依据|按|针对|上次|此前|之前)$`)
	reviewForHashRe     = regexp.MustCompile(`^(?:对|针对|沿(?:原单|原任务)?)\s*#([1-9][0-9]*)`)
	reviewVerbLocRe     = regexp.MustCompile(`(?:复审|交叉审查|交叉复审|代码审查|独立审查|独立复核|审稿|终审)`)
	reviewBareNumberRe  = regexp.MustCompile(`(?:复审|交叉审查|交叉复审|代码审查|独立审查|独立复核|审稿|终审)\s*([1-9][0-9]*)(?:[^0-9A-Za-z]|$)`)
	reviewHashPrefixRe  = regexp.MustCompile(`(?i)(?:PR\s*|[A-Za-z0-9_/-])$`)
)

func reviewTitleHead(s string) string {
	if cut := strings.IndexAny(s, "\n。；;：:"); cut >= 0 {
		return strings.TrimSpace(s[:cut])
	}
	return strings.TrimSpace(s)
}

func reviewOpeningSentence(s string) string {
	if cut := strings.IndexAny(s, "\n。；;"); cut >= 0 {
		return strings.TrimSpace(s[:cut])
	}
	return strings.TrimSpace(s)
}

func isExplicitNonReviewHead(s string) bool {
	head := reviewTitleHead(s)
	if head == "" {
		return false
	}
	return reviewActionLeadRe.MatchString(head) || reviewByFixHeadRe.MatchString(head) || reviewPostFixHeadRe.MatchString(head)
}

func matchLegacyReviewTitle(s string) bool {
	if s == "" || isExplicitNonReviewHead(s) {
		return false
	}
	opening := reviewOpeningSentence(s)
	if loc := reviewCardPrefixRe.FindStringIndex(opening); loc != nil {
		tail := strings.TrimSpace(opening[loc[1]:])
		if !reviewBadTailRe.MatchString(tail) {
			return true
		}
	}
	if loc := reviewTargetFirstRe.FindStringIndex(opening); loc != nil {
		tail := strings.TrimSpace(opening[loc[1]:])
		if !reviewBadTailRe.MatchString(tail) {
			return true
		}
	}
	if loc := reviewActorQualRe.FindStringIndex(opening); loc != nil {
		tail := strings.TrimSpace(opening[loc[1]:])
		if !reviewBadTailRe.MatchString(tail) && !strings.Contains(opening[:loc[1]], "已") {
			return true
		}
	}
	if loc := reviewActorTargetRe.FindStringIndex(opening); loc != nil {
		tail := strings.TrimSpace(opening[loc[1]:])
		if !reviewBadTailRe.MatchString(tail) {
			return true
		}
	}
	if loc := reviewForTargetRe.FindStringIndex(opening); loc != nil {
		tail := strings.TrimSpace(opening[loc[1]:])
		if !reviewBadTailRe.MatchString(tail) {
			return true
		}
	}
	if reviewContextLeadRe.MatchString(opening) {
		for _, loc := range reviewQualWordRe.FindAllStringIndex(opening, -1) {
			prefix := strings.TrimSpace(opening[:loc[0]])
			tail := strings.TrimSpace(opening[loc[1]:])
			if reviewPriorMarkerRe.MatchString(prefix) || reviewBadTailRe.MatchString(tail) {
				continue
			}
			return true
		}
	}
	return false
}

func firstBoardHashTarget(s string, selfID int) int {
	for _, loc := range followNumber.FindAllStringSubmatchIndex(s, -1) {
		if len(loc) < 4 {
			continue
		}
		prefix := s[:loc[0]]
		if reviewHashPrefixRe.MatchString(prefix) {
			continue
		}
		n, err := strconv.Atoi(s[loc[2]:loc[3]])
		if err == nil && n > 0 && n != selfID {
			return n
		}
	}
	return 0
}

func isReviewCard(item teamTaskBoardItem) bool {
	if item.ReviewTarget > 0 {
		return true
	}
	if kind := strings.TrimSpace(item.TaskKind); kind != "" {
		return strings.EqualFold(kind, "review")
	}
	short := strings.TrimSpace(item.Short)
	what := strings.TrimSpace(item.What)
	if (short != "" && isExplicitNonReviewHead(short)) || (what != "" && isExplicitNonReviewHead(what)) {
		return false
	}
	return matchLegacyReviewTitle(what) || matchLegacyReviewTitle(short)
}

func reviewTargetOf(item teamTaskBoardItem) int {
	if item.ReviewTarget > 0 {
		return item.ReviewTarget
	}
	if !isReviewCard(item) {
		return 0
	}
	candidates := []string{strings.TrimSpace(item.What), strings.TrimSpace(item.Short)}
	for _, s := range candidates {
		if s == "" {
			continue
		}
		for _, re := range []*regexp.Regexp{reviewTargetFirstRe, reviewForHashRe} {
			if m := re.FindStringSubmatch(s); m != nil {
				if n, err := strconv.Atoi(m[1]); err == nil && n > 0 && n != item.ID {
					return n
				}
			}
		}
		if loc := reviewVerbLocRe.FindStringIndex(s); loc != nil {
			tail := s[loc[1]:]
			if cut := strings.IndexAny(tail, "\n，。,；;（("); cut >= 0 {
				tail = tail[:cut]
			}
			if n := firstBoardHashTarget(tail, item.ID); n > 0 {
				return n
			}
		}
	}
	for _, s := range candidates {
		if s == "" {
			continue
		}
		if m := reviewBareNumberRe.FindStringSubmatch(s); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 && n != item.ID {
				return n
			}
		}
	}
	for _, s := range candidates {
		if s == "" {
			continue
		}
		if n := firstBoardHashTarget(s, item.ID); n > 0 {
			return n
		}
	}
	return 0
}

type manualReviewState int

const (
	manualReviewNone manualReviewState = iota
	manualReviewActive
	manualReviewConcluded
)

func manualReviewStartTime(item teamTaskBoardItem) time.Time {
	if bt := boundTime(&item); !bt.IsZero() {
		return bt
	}
	if item.AtTS > 0 {
		return time.UnixMicro(int64(item.AtTS * 1e6))
	}
	return time.Time{}
}

func manualReviewStatus(e *Engine, items []teamTaskBoardItem, target teamTaskBoardItem, record *followRecord, now time.Time) (manualReviewState, int, string) {
	if target.ID <= 0 {
		return manualReviewNone, 0, ""
	}
	chatRaw := firstNonEmpty(target.Chat, target.SK)
	targetChat := teamChatKey(chatRaw)
	plat, _, _ := strings.Cut(chatRaw, ":")
	targetBound := boundTime(&target)
	stageReqAt := time.Time{}
	swapPending := false
	if record != nil {
		stageReqAt = record.StageRequestedAt
		swapPending = record.StageSwapPending
	}
	swapCutoff := swapManualReviewCutoff(target, record, stageReqAt)
	fromPriorRound := func(other teamTaskBoardItem) bool {
		if record != nil && record.ManualReviewID > 0 && other.ID == record.ManualReviewID && (record.ManualReviewBound == "" || other.Bound == record.ManualReviewBound) && !boardHasNewerSwapFix(target, record) {
			return false
		}
		if record != nil && len(record.IgnoredManualReviews) > 0 {
			if ignoredBound, ok := record.IgnoredManualReviews[other.ID]; ok && other.Bound == ignoredBound {
				return true
			}
		}
		if otherStart := manualReviewStartTime(other); !otherStart.IsZero() {
			if swapPending && !swapCutoff.IsZero() && !otherStart.After(swapCutoff) {
				return true
			}
			if !target.ReturnedAt.IsZero() && otherStart.Before(target.ReturnedAt) {
				return true
			}
			if !targetBound.IsZero() && otherStart.Before(targetBound) {
				return true
			}
		}
		if other.ReturnedAt.IsZero() {
			return false
		}
		if swapPending && !swapCutoff.IsZero() && !other.ReturnedAt.After(swapCutoff) {
			return true
		}
		if !swapPending && !stageReqAt.IsZero() && !other.ReturnedAt.After(stageReqAt) {
			return true
		}
		if !target.ReturnedAt.IsZero() && other.ReturnedAt.Before(target.ReturnedAt) {
			return true
		}
		if !targetBound.IsZero() && other.ReturnedAt.Before(targetBound) {
			return true
		}
		return false
	}
	byFixAuthor := func(other teamTaskBoardItem) bool {
		return swapPending && e != nil && slices.ContainsFunc(e.watchEngines(), func(x *Engine) bool {
			return authorMatchesEngine(record.StageFixAuthor, x) && boardWhoNames(other.Who, x)
		})
	}
	trackedStillOnBoard := false
	for _, other := range items {
		if record != nil && record.ManualReviewID > 0 && other.ID == record.ManualReviewID {
			trackedStillOnBoard = true
		}
		if other.ID == target.ID || other.Probe || other.Backlog != "" || other.Paused != "" || other.ReviewRejected != "" || other.DoneAt != "" {
			continue
		}
		if targetChat != "" && teamChatKey(firstNonEmpty(other.Chat, other.SK)) != targetChat {
			continue
		}
		if reviewTargetOf(other) != target.ID {
			continue
		}
		if fromPriorRound(other) || byFixAuthor(other) {
			continue
		}
		if !other.ReturnedAt.IsZero() {
			if other.ReviewAccepted != "" {
				return manualReviewConcluded, other.ID, other.Bound
			}
			if e != nil && plat != "" && e.reportHeldForLead(plat, other.ID) {
				return manualReviewActive, other.ID, other.Bound
			}
			return manualReviewConcluded, other.ID, other.Bound
		}
		if other.WS != "" || !other.idleWithoutWorkspace(now) {
			return manualReviewActive, other.ID, other.Bound
		}
	}
	var doneSnap *boardFileSnapshot
	if e != nil && e.team != nil && e.team.dir != "" {
		doneSnap, _ = loadTeamTaskBoardSnapshot(e.team.dir, team.TaskBoardDoneFile)
	}
	if record != nil && record.ManualReviewID > 0 {
		if trackedStillOnBoard {
			return manualReviewNone, 0, ""
		}
		if done, ok := doneSnap.itemRefByID(record.ManualReviewID); ok {
			if done.notCompleted() || done.ReviewRejected != "" || byFixAuthor(done) {
				return manualReviewNone, 0, ""
			}
			return manualReviewConcluded, done.ID, done.Bound
		}
		return manualReviewConcluded, record.ManualReviewID, record.ManualReviewBound
	}
	if doneSnap != nil {
		for id, idx := range doneSnap.byID {
			if id <= 0 || idx < 0 || idx >= len(doneSnap.items) {
				continue
			}
			done := doneSnap.items[idx]
			if done.ID == target.ID || done.notCompleted() || done.ReviewRejected != "" {
				continue
			}
			if targetChat != "" && teamChatKey(firstNonEmpty(done.Chat, done.SK)) != targetChat {
				continue
			}
			if reviewTargetOf(done) != target.ID {
				continue
			}
			if !done.ReturnedAt.IsZero() && !fromPriorRound(done) && !byFixAuthor(done) {
				return manualReviewConcluded, done.ID, done.Bound
			}
		}
	}
	return manualReviewNone, 0, ""
}

func hasStageReceipt(dir string, item *teamTaskBoardItem) (*goalReceipt, bool) {
	if dir == "" || item == nil {
		return nil, false
	}
	receipt, err := readGoalReceipt(dir, item.ID)
	if err != nil || receipt == nil || !receipt.matches(item) || !swapReceiptMatchesDir(dir, item, receipt) || receipt.Result != "stage" {
		return nil, false
	}
	return receipt, true
}

// followTargetItem resolves the board item owned by followBook entry id.
// Only step records explicitly created via structured stage review (StageManaged) are tracked
// independently under a parent Goal; legacy records remain under their Goal root.
func followTargetItem(items []teamTaskBoardItem, roots map[int]teamTaskBoardItem, id int, record *followRecord, dir string) (teamTaskBoardItem, bool) {
	if root, ok := roots[id]; ok && root.ID == id {
		return root, true
	}
	if record != nil && record.StageManaged {
		return findBoardItem(items, id)
	}
	return teamTaskBoardItem{}, false
}

func authorMatchesEngine(author string, cand *Engine) bool {
	author = strings.TrimSpace(author)
	if author == "" || cand == nil {
		return false
	}
	if strings.EqualFold(author, cand.name) {
		return true
	}
	dn := strings.TrimSpace(cand.DisplayName())
	if dn != "" && strings.EqualFold(author, dn) {
		return true
	}
	if strings.HasPrefix(author, "工作区") {
		if strings.HasSuffix(author, cand.name) || (dn != "" && strings.HasSuffix(author, dn)) {
			return true
		}
	}
	return false
}

func stripWorkspaceAuthorPrefix(author string) string {
	author = strings.TrimSpace(author)
	if !strings.HasPrefix(author, "工作区") {
		return author
	}
	rest := strings.TrimPrefix(author, "工作区")
	i := 0
	for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
		i++
	}
	return strings.TrimSpace(rest[i:])
}

type stageSwapPendingSync struct {
	OriginalAuthor    string    `json:"original_author,omitempty"`
	FixAuthor         string    `json:"fix_author,omitempty"`
	FixCommit         string    `json:"fix_commit,omitempty"`
	SwapCount         int       `json:"swap_count,omitempty"`
	SwapLimit         int       `json:"swap_limit,omitempty"`
	SwapState         string    `json:"swap_state,omitempty"`
	SwapNote          string    `json:"swap_note,omitempty"`
	Reviewer          string    `json:"reviewer,omitempty"`
	Status            string    `json:"status,omitempty"`
	QueuedAt          time.Time `json:"queued_at,omitempty"`
	BaseSwapState     string    `json:"base_swap_state,omitempty"`
	BaseSwapCount     int       `json:"base_swap_count,omitempty"`
	BaseFixAuthor     string    `json:"base_fix_author,omitempty"`
	BaseFixCommit     string    `json:"base_fix_commit,omitempty"`
	BaseSwapUpdatedAt string    `json:"base_swap_updated_at,omitempty"`
	BaseBound         string    `json:"base_bound,omitempty"`
}

var errStageSwapStaleBaseline = errors.New("stage swap board baseline changed")

func effectiveSwapLimit(item teamTaskBoardItem) int {
	if item.SwapLimit >= 1 {
		return item.SwapLimit
	}
	return stageReviewSwapCap
}

func stageSwapStatusText(e *Engine, key MsgKey, args ...any) string {
	var loc *I18n
	if e != nil && e.i18n != nil {
		loc = e.i18n
	} else {
		loc = NewI18n(LangChinese)
	}
	if len(args) > 0 {
		return loc.Tf(key, args...)
	}
	return loc.T(key)
}

func parseSwapTimestamp(raw string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}
	}
	return t
}

func recordSwapTimestamp(record *followRecord) time.Time {
	if record == nil {
		return time.Time{}
	}
	if ts := parseSwapTimestamp(record.StageSwapUpdatedAt); !ts.IsZero() {
		return ts
	}
	if record.StageSwapPending || record.StageSwapEscalated || record.StageSwapCount > 0 {
		return record.StageRequestedAt
	}
	return time.Time{}
}

func boardSwapOlderThanRecord(item teamTaskBoardItem, record *followRecord) bool {
	itemAt := parseSwapTimestamp(item.SwapUpdatedAt)
	recAt := recordSwapTimestamp(record)
	return !itemAt.IsZero() && !recAt.IsZero() && itemAt.Before(recAt)
}

func boardSwapResetAfterRecord(item teamTaskBoardItem, record *followRecord) bool {
	itemAt := parseSwapTimestamp(item.SwapUpdatedAt)
	recAt := recordSwapTimestamp(record)
	return !itemAt.IsZero() && !recAt.IsZero() && itemAt.After(recAt)
}

func reconcileFollowSwapState(item teamTaskBoardItem, record *followRecord) {
	if record == nil || record.PendingSwapSync != nil {
		return
	}
	if boardSwapOlderThanRecord(item, record) {
		return
	}
	itemUpdated := strings.TrimSpace(item.SwapUpdatedAt)
	itemAt := parseSwapTimestamp(itemUpdated)
	resetNewer := boardSwapResetAfterRecord(item, record)
	if item.SwapState == "resolved" {
		record.StageSwapEscalated = false
		record.StageSwapCount = item.SwapCount
		record.StageFixAuthor = strings.TrimSpace(item.FixAuthor)
		record.StageFixCommit = strings.TrimSpace(item.FixCommit)
		if !itemAt.IsZero() {
			record.StageSwapUpdatedAt = itemUpdated
		}
	} else {
		if item.SwapCount < record.StageSwapCount && !resetNewer {
			return
		}
		if item.SwapCount == record.StageSwapCount && !parseSwapTimestamp(record.StageSwapUpdatedAt).IsZero() && itemAt.IsZero() {
			return
		}
		if item.SwapCount > record.StageSwapCount || resetNewer {
			record.StageSwapCount = item.SwapCount
			if item.SwapState == "awaiting_author_verify" {
				record.StageSwapEscalated = false
			}
		}
		if item.SwapState == "escalated" {
			record.StageSwapEscalated = true
		}
		if strings.TrimSpace(item.FixAuthor) != "" {
			record.StageFixAuthor = strings.TrimSpace(item.FixAuthor)
			record.StageFixCommit = strings.TrimSpace(item.FixCommit)
		}
		if !itemAt.IsZero() {
			record.StageSwapUpdatedAt = itemUpdated
		}
	}
	if strings.TrimSpace(record.StageOriginalAuthor) == "" && strings.TrimSpace(item.OriginalAuthor) != "" {
		record.StageOriginalAuthor = strings.TrimSpace(item.OriginalAuthor)
	}
}

// boardHasNewerSwapFix reports whether the board holds an unverified fix registered after the
// record's current round was dispatched (board review-fix does not touch the follow record).
func boardHasNewerSwapFix(item teamTaskBoardItem, record *followRecord) bool {
	if record == nil || record.PendingSwapSync != nil || item.SwapState != "awaiting_author_verify" {
		return false
	}
	if boardSwapOlderThanRecord(item, record) {
		return false
	}
	resetNewer := boardSwapResetAfterRecord(item, record)
	if item.SwapCount < record.StageSwapCount && !resetNewer {
		return false
	}
	if item.SwapCount == record.StageSwapCount && !parseSwapTimestamp(record.StageSwapUpdatedAt).IsZero() && parseSwapTimestamp(item.SwapUpdatedAt).IsZero() {
		return false
	}
	return item.SwapCount != record.StageSwapCount ||
		!strings.EqualFold(strings.TrimSpace(item.FixAuthor), record.StageFixAuthor) ||
		strings.TrimSpace(item.FixCommit) != record.StageFixCommit ||
		resetNewer
}

// swapManualReviewCutoff is the earliest instant a manual review may start and still
// belong to the current swap round. A fix registered on the board before the automatic
// report arrives is already the code under review, so the cutoff is the registration time.
func swapManualReviewCutoff(item teamTaskBoardItem, record *followRecord, fallback time.Time) time.Time {
	cutoff := fallback
	if record == nil {
		return cutoff
	}
	swapAt := parseSwapTimestamp(item.SwapUpdatedAt)
	if swapAt.IsZero() {
		return cutoff
	}
	if boardHasNewerSwapFix(item, record) {
		if cutoff.IsZero() || swapAt.After(cutoff) {
			return swapAt
		}
		return cutoff
	}
	if item.SwapState == "awaiting_author_verify" && strings.TrimSpace(item.FixCommit) != "" &&
		sameStageFixCommit(item.FixCommit, record.StageFixCommit) &&
		item.SwapCount == record.StageSwapCount && (cutoff.IsZero() || swapAt.Before(cutoff)) {
		return swapAt
	}
	return cutoff
}

func ignoreManualReviewAtCutoff(other teamTaskBoardItem, cutoff time.Time) bool {
	if start := manualReviewStartTime(other); !start.IsZero() && !cutoff.IsZero() && start.After(cutoff) {
		return false
	}
	return true
}

// openSwapRound starts incremental verification of the recorded fix. Jobs and manual reviews
// from before the fix looked at older code, so neither can conclude this round.
func (record *followRecord) openSwapRound(items []teamTaskBoardItem, target teamTaskBoardItem, now time.Time) {
	record.StageSwapPending = true
	cutoff := swapManualReviewCutoff(target, record, now)
	if cutoff.IsZero() {
		cutoff = now
	}
	if record.ManualReviewID > 0 {
		ignoreTracked := true
		for _, other := range items {
			if other.ID == record.ManualReviewID {
				ignoreTracked = ignoreManualReviewAtCutoff(other, cutoff)
				break
			}
		}
		if ignoreTracked {
			if record.IgnoredManualReviews == nil {
				record.IgnoredManualReviews = map[int]string{}
			}
			record.IgnoredManualReviews[record.ManualReviewID] = record.ManualReviewBound
		}
	}
	targetChat := teamChatKey(firstNonEmpty(target.Chat, target.SK))
	for _, other := range items {
		if other.ID <= 0 || other.ID == target.ID || other.Probe || other.Backlog != "" || other.ReviewRejected != "" || other.DoneAt != "" {
			continue
		}
		if targetChat != "" && teamChatKey(firstNonEmpty(other.Chat, other.SK)) != targetChat {
			continue
		}
		if reviewTargetOf(other) != target.ID {
			continue
		}
		if !ignoreManualReviewAtCutoff(other, cutoff) {
			continue
		}
		if record.IgnoredManualReviews == nil {
			record.IgnoredManualReviews = map[int]string{}
		}
		record.IgnoredManualReviews[other.ID] = other.Bound
	}
	record.StageSwapPending = true
	record.StageSwapEscalated = false
	record.StageReview = true
	record.StageReviewDone = false
	record.StageRequestedAt = now
	record.ManualReviewID = 0
	record.ManualReviewBound = ""
	record.ReviewAssignee = ""
	record.StageReviewJobs = nil
	record.StageFallbackNotified = false
	record.Pending = ""
	record.request("复审人已追加修复提交，身份互换由登记的非本次修复人核对增量 diff", now)
}

func persistStageSwapToBoardChecked(dir string, id int, upd stageSwapPendingSync, now time.Time) error {
	_, err := persistStageSwapToBoard(dir, id, upd, now)
	return err
}

func persistStageSwapToBoard(dir string, id int, upd stageSwapPendingSync, now time.Time) (string, error) {
	if dir == "" || id <= 0 || upd.SwapState == "" {
		return "", nil
	}
	var writtenUpdatedAt string
	_, err := team.UpdateBoardRow(dir, id, func(row map[string]json.RawMessage) (bool, error) {
		curState := team.BoardRowString(row, "swap_state")
		var curCount int
		_ = json.Unmarshal(row["swap_count"], &curCount)
		curAuthor := team.BoardRowString(row, "fix_author")
		curCommit := team.BoardRowString(row, "fix_commit")
		curUpdatedAt := team.BoardRowString(row, "swap_updated_at")
		curBound := team.BoardRowString(row, "bound")
		curWS := team.BoardRowString(row, "ws")
		rebound := (upd.BaseBound != "" && curBound != upd.BaseBound) || curWS != ""

		if curState == upd.SwapState && curCount == upd.SwapCount &&
			curAuthor == upd.FixAuthor && (upd.FixCommit == "" || curCommit == upd.FixCommit) {
			writtenUpdatedAt = curUpdatedAt
			return false, nil
		}
		if curState != upd.BaseSwapState || curCount != upd.BaseSwapCount ||
			curAuthor != upd.BaseFixAuthor || curCommit != upd.BaseFixCommit ||
			curUpdatedAt != upd.BaseSwapUpdatedAt {
			return false, errStageSwapStaleBaseline
		}
		if curState == "escalated" && upd.SwapState == "awaiting_author_verify" {
			writtenUpdatedAt = curUpdatedAt
			return false, nil
		}
		if upd.OriginalAuthor != "" && (team.BoardRowString(row, "original_author") == "" || upd.SwapState == "awaiting_author_verify") {
			row["original_author"] = team.RawJSON(upd.OriginalAuthor)
		}
		if upd.FixAuthor != "" {
			row["fix_author"] = team.RawJSON(upd.FixAuthor)
		}
		if upd.FixCommit != "" {
			row["fix_commit"] = team.RawJSON(upd.FixCommit)
			var commits []string
			_ = json.Unmarshal(row["fix_commits"], &commits)
			if len(commits) == 0 || commits[len(commits)-1] != upd.FixCommit {
				commits = append(commits, upd.FixCommit)
			}
			row["fix_commits"] = team.RawJSON(commits)
		}
		if upd.SwapCount > 0 {
			row["swap_count"] = team.RawJSON(upd.SwapCount)
		}
		var limit int
		_ = json.Unmarshal(row["swap_limit"], &limit)
		if limit < 1 {
			effLimit := upd.SwapLimit
			if effLimit < 1 {
				effLimit = stageReviewSwapCap
			}
			row["swap_limit"] = team.RawJSON(effLimit)
		}
		row["swap_state"] = team.RawJSON(upd.SwapState)
		if upd.SwapNote != "" {
			row["swap_note"] = team.RawJSON(upd.SwapNote)
		}
		if upd.Reviewer != "" {
			row["reviewer"] = team.RawJSON(upd.Reviewer)
		}
		if !rebound && upd.Status != "" {
			row["status"] = team.RawJSON(upd.Status)
		}
		updatedAt := now.UTC().Format(time.RFC3339Nano)
		row["swap_updated_at"] = team.RawJSON(updatedAt)
		writtenUpdatedAt = updatedAt
		row["at"] = team.RawJSON(now.Format("01-02 15:04"))
		if !rebound && team.BoardRowString(row, "returned_at") == "" {
			row["returned_at"] = team.RawJSON(now.UTC().Format(time.RFC3339))
		}
		if !rebound && upd.SwapState == "awaiting_author_verify" {
			for _, k := range []string{"review_rejected", "paused", "pause_why", "halted"} {
				delete(row, k)
			}
		}
		return true, nil
	})
	return writtenUpdatedAt, err
}

func readPendingStageSwapSyncs(dir string) map[int]stageSwapPendingSync {
	if dir == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, "goal-follow.json"))
	if err != nil {
		return nil
	}
	book := followBook{}
	if err := json.Unmarshal(raw, &book); err != nil {
		return nil
	}
	out := map[int]stageSwapPendingSync{}
	for id, rec := range book {
		if rec != nil && rec.PendingSwapSync != nil && rec.PendingSwapSync.SwapState != "" {
			out[id] = *rec.PendingSwapSync
		}
	}
	return out
}

func flushPendingStageSwapSync(dir string, id int, now time.Time) (bool, error) {
	if dir == "" || id <= 0 {
		return true, nil
	}
	var pending *stageSwapPendingSync
	if err := followTransaction(dir, func(book followBook) bool {
		if rec := book[id]; rec != nil && rec.PendingSwapSync != nil && rec.PendingSwapSync.SwapState != "" {
			cp := *rec.PendingSwapSync
			pending = &cp
		}
		return false
	}); err != nil {
		return false, err
	}
	if pending == nil {
		return true, nil
	}
	writtenUpdatedAt, syncErr := persistStageSwapToBoard(dir, id, *pending, now)
	if syncErr != nil && !errors.Is(syncErr, errStageSwapStaleBaseline) && !errors.Is(syncErr, team.ErrBoardRowMissing) {
		return false, syncErr
	}
	var supersededItem *teamTaskBoardItem
	if errors.Is(syncErr, errStageSwapStaleBaseline) {
		slog.Warn("stage swap pending sync superseded by newer board transition", "board", id, "pending_state", pending.SwapState, "pending_commit", pending.FixCommit)
		for _, it := range readTeamTaskBoard(dir) {
			if it.ID == id {
				cp := it
				supersededItem = &cp
				break
			}
		}
	}
	if err := followTransaction(dir, func(book followBook) bool {
		rec := book[id]
		if rec == nil || rec.PendingSwapSync == nil {
			return false
		}
		if rec.PendingSwapSync.QueuedAt.Equal(pending.QueuedAt) &&
			rec.PendingSwapSync.SwapState == pending.SwapState &&
			rec.PendingSwapSync.FixCommit == pending.FixCommit &&
			rec.PendingSwapSync.FixAuthor == pending.FixAuthor {
			rec.PendingSwapSync = nil
			if supersededItem != nil {
				rec.StageSwapPending = supersededItem.SwapState == "awaiting_author_verify"
				rec.StageSwapEscalated = supersededItem.SwapState == "escalated"
				rec.StageSwapCount = supersededItem.SwapCount
				rec.StageFixAuthor = strings.TrimSpace(supersededItem.FixAuthor)
				rec.StageFixCommit = strings.TrimSpace(supersededItem.FixCommit)
				rec.StageSwapUpdatedAt = strings.TrimSpace(supersededItem.SwapUpdatedAt)
				if strings.TrimSpace(supersededItem.OriginalAuthor) != "" {
					rec.StageOriginalAuthor = strings.TrimSpace(supersededItem.OriginalAuthor)
				}
			} else if strings.TrimSpace(writtenUpdatedAt) != "" {
				rec.StageSwapUpdatedAt = strings.TrimSpace(writtenUpdatedAt)
			}
			return true
		}
		return false
	}); err != nil {
		return false, fmt.Errorf("clear pending swap sync for #%d: %w", id, err)
	}
	return true, nil
}

func isStageReviewAuthor(item teamTaskBoardItem, record *followRecord, cand *Engine) bool {
	if cand == nil {
		return true
	}
	if record != nil && (record.StageSwapPending || record.StageSwapEscalated) && strings.TrimSpace(record.StageFixAuthor) != "" {
		return authorMatchesEngine(record.StageFixAuthor, cand)
	}
	if taskReviewAuthor(item, cand) {
		return true
	}
	if record != nil && authorMatchesEngine(record.StageAuthor, cand) {
		return true
	}
	if item.Who == "" && (record == nil || record.StageAuthor == "") {
		if (record != nil && cand.name == record.Owner) || (item.Dispatcher != "" && cand.name == item.Dispatcher) {
			return true
		}
	}
	return false
}

func stageReviewerMentioned(text string, cand *Engine) bool {
	if text == "" || cand == nil {
		return false
	}
	if strings.Contains(text, cand.name) {
		return true
	}
	if dn := strings.TrimSpace(cand.DisplayName()); dn != "" && strings.Contains(text, dn) {
		return true
	}
	return false
}

func stageReviewJobActive(e *Engine, record *followRecord, chat string) bool {
	if e == nil || record == nil || record.Pending == "" || record.ReviewAssignee == "" {
		return false
	}
	reviewer := e.watchTarget(chat, record.ReviewAssignee)
	if reviewer == nil {
		return false
	}
	scheduledTurnsMu.Lock()
	running := reviewer.scheduledTurns[record.Pending] != ""
	scheduledTurnsMu.Unlock()
	if running {
		return true
	}
	if record.Started.IsZero() && reviewer.timerScheduler != nil {
		if job := reviewer.timerScheduler.Store().Get(record.Pending); job != nil && !job.Fired {
			return true
		}
	}
	return false
}

func pickStageReviewer(e *Engine, item teamTaskBoardItem, record *followRecord, chat string, now time.Time, load map[string]int) *Engine {
	platform, _, ok := strings.Cut(chat, ":")
	if !ok {
		return nil
	}
	hint := ""
	if record != nil {
		hint = firstNonEmpty(record.StageRemaining, record.Reason)
	}
	var candidates []*Engine
	for _, cand := range e.watchEngines() {
		if cand == nil || cand.timerScheduler == nil || cand.lookupReadyPlatform(platform) == nil || cand.IsPaused() || cand.isChatDenied(chat, nil) {
			continue
		}
		if isStageReviewAuthor(item, record, cand) {
			continue
		}
		scope := cand.admissionQuotaScope(cand.agent, chat)
		if _, status := cand.quotaAvailabilityFor(scope, now); status != "available" {
			continue
		}
		candidates = append(candidates, cand)
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if record != nil && record.StageSwapPending {
			regVerifier := strings.TrimSpace(item.Reviewer)
			if regVerifier != "" {
				aReg, bReg := authorMatchesEngine(regVerifier, a), authorMatchesEngine(regVerifier, b)
				if aReg != bReg {
					return aReg
				}
			}
			orig := firstNonEmpty(record.StageOriginalAuthor, record.StageAuthor, item.OriginalAuthor, item.Who)
			aOrig, bOrig := authorMatchesEngine(orig, a), authorMatchesEngine(orig, b)
			if aOrig != bOrig {
				return aOrig
			}
		}
		am, bm := stageReviewerMentioned(hint, a), stageReviewerMentioned(hint, b)
		if am != bm {
			return am
		}
		ao := record != nil && a.name == record.Owner
		bo := record != nil && b.name == record.Owner
		if ao != bo {
			return !ao
		}
		ab, bb := a.quotaBusy(chat), b.quotaBusy(chat)
		if ab != bb {
			return !ab
		}
		if load != nil && load[a.name] != load[b.name] {
			return load[a.name] < load[b.name]
		}
		return a.name < b.name
	})
	return candidates[0]
}

var (
	stageOutcomeDriftRe       = regexp.MustCompile(`需求分歧|偏离原需求|需求漂移|需拍板`)
	stageOutcomeDriftNegRe    = regexp.MustCompile(`(?:无|没有|未发现|不存在|不涉及|非)\s*(?:需求分歧|偏离原需求|需求漂移|需拍板)`)
	stageOutcomeFixedRe       = regexp.MustCompile(`已修待互换复核|顺手修完待互换|已追加修复提交`)
	stageOutcomeFixedNegRe    = regexp.MustCompile(`(?:无需|不用|未|没有|不)\s*(?:已修待互换复核|顺手修完待互换|已追加修复提交)`)
	stageOutcomePassRe        = regexp.MustCompile(`(?i)(?:\bPASS\b|无阻塞|增量复核通过)`)
	stageOutcomePassNegRe     = regexp.MustCompile(`(?i)(?:未|不|非|NOT\s+)\s*(?:PASS\b|通过|放行)`)
	stageOutcomeExplicitRe    = regexp.MustCompile(`^成果\s*[:：]\s*`)
	stageOutcomeDetailCutRe   = regexp.MustCompile(`[（(]|提交\s*[:：]|摘要\s*[:：]`)
	stageOutcomeCommitRe      = regexp.MustCompile(`^提交\s*[:：]\s*([^\s，,。；;）)]+)(?:[\s，,。；;）)]|$)`)
	stageOutcomeValidCommitRe = regexp.MustCompile(`^[0-9a-fA-F]{4,40}$`)
	stageOutcomeSummaryRe     = regexp.MustCompile(`摘要\s*[:：]\s*([^）)\n]+)`)
	stageOutcomeSkipPrefixRe  = regexp.MustCompile(`^(?:>|＞|引用|原话|示例|例如|比如)`)
	stageOutcomeBacktickFence = regexp.MustCompile("(?ms)^\\s*```.*?^\\s*```|^\\s*```.*\\z")
	stageOutcomeTildeFence    = regexp.MustCompile(`(?ms)^\s*~~~.*?^\s*~~~|^\s*~~~.*\z`)
)

func isStageReviewJobDesc(desc string) bool {
	return strings.HasPrefix(desc, "阶段非作者复审") || strings.HasPrefix(desc, "阶段身份互换复核")
}

func stripFencedCodeBlocks(text string) string {
	s := stageOutcomeBacktickFence.ReplaceAllString(text, " ")
	return stageOutcomeTildeFence.ReplaceAllString(s, " ")
}

func isValidStageFixCommit(commit string) bool {
	commit = strings.TrimSpace(commit)
	return stageOutcomeValidCommitRe.MatchString(commit)
}

// sameStageFixCommit matches commit SHAs across the 4-40 hex range accepted by
// parseStageReviewOutcome without altering the shared installer sameCommit threshold.
func sameStageFixCommit(a, b string) bool {
	a, b = strings.ToLower(strings.TrimSpace(a)), strings.ToLower(strings.TrimSpace(b))
	if !isValidStageFixCommit(a) || !isValidStageFixCommit(b) {
		return false
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	return strings.HasPrefix(b, a)
}

func extractStageCommitFromLines(rawLines []string) string {
	// Read the field immediately after the verdict or on its own line. Narrative,
	// quoted examples and summaries are never a substitute for a missing commit.
	for i, line := range rawLines {
		if i == 0 {
			loc := stageOutcomeFixedRe.FindStringIndex(line)
			if loc == nil {
				return ""
			}
			line = strings.TrimLeft(line[loc[1]:], " （(，,：:；;\t")
			if line == "" {
				continue
			}
		}
		m := stageOutcomeCommitRe.FindStringSubmatch(line)
		if m == nil {
			return ""
		}
		value := m[1]
		if len(value) >= 2 && value[0] == '`' && value[len(value)-1] == '`' {
			value = value[1 : len(value)-1]
		}
		return value
	}
	return ""
}

func extractStageSummaryFromLines(rawLines []string) string {
	for _, rawLine := range rawLines {
		if m := stageOutcomeSummaryRe.FindStringSubmatch(rawLine); m != nil {
			s := strings.TrimSpace(strings.ReplaceAll(m[1], "`", ""))
			if s != "" {
				return truncateRunes(s, 200)
			}
		}
	}
	return ""
}

func stageOutcomeVerdictHead(cleanLine string) (string, bool) {
	explicit := false
	rest := cleanLine
	if loc := stageOutcomeExplicitRe.FindStringIndex(cleanLine); loc != nil {
		explicit = true
		rest = strings.TrimSpace(cleanLine[loc[1]:])
	}
	if cut := stageOutcomeDetailCutRe.FindStringIndex(rest); cut != nil {
		rest = strings.TrimSpace(rest[:cut[0]])
	}
	return rest, explicit
}

func classifyStageVerdictHead(head string) string {
	if head == "" {
		return "other"
	}
	if stageOutcomeDriftRe.MatchString(stageOutcomeDriftNegRe.ReplaceAllString(head, "")) {
		return "drift"
	}
	if stageOutcomeFixedRe.MatchString(stageOutcomeFixedNegRe.ReplaceAllString(head, "")) {
		return "fixed"
	}
	if stageOutcomePassRe.MatchString(stageOutcomePassNegRe.ReplaceAllString(head, "")) {
		return "pass"
	}
	return "other"
}

func parseStageReviewOutcome(text string) (kind, commit, note string) {
	noFences := stripFencedCodeBlocks(text)
	type parsedLine struct {
		raw   string
		clean string
		head  string
		expl  bool
	}
	var lines []parsedLine
	for _, rawLine := range strings.Split(noFences, "\n") {
		raw := strings.TrimLeft(strings.ReplaceAll(rawLine, "**", ""), " \t-*•")
		raw = strings.TrimSpace(raw)
		if raw == "" || IsSilentReply(raw) || stageOutcomeSkipPrefixRe.MatchString(raw) {
			continue
		}
		clean := strings.TrimSpace(followQuoted.ReplaceAllString(StripCode(raw), " "))
		if clean == "" {
			continue
		}
		head, expl := stageOutcomeVerdictHead(clean)
		lines = append(lines, parsedLine{raw: raw, clean: clean, head: head, expl: expl})
	}
	if len(lines) == 0 {
		return "other", "", ""
	}

	resolveFixed := func(idx int) (string, string, string) {
		rawSlice := make([]string, 0, len(lines)-idx)
		for j := idx; j < len(lines); j++ {
			rawSlice = append(rawSlice, lines[j].raw)
		}
		c := extractStageCommitFromLines(rawSlice)
		n := extractStageSummaryFromLines(rawSlice)
		if n == "" {
			n = truncateRunes(lines[idx].clean, 200)
		}
		if !isValidStageFixCommit(c) {
			return "invalid_fix", "", n
		}
		return "fixed", c, n
	}

	// Pass 1: explicit structured "成果：..." verdict lines take strict precedence over narrative text.
	explicitIdx := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if lines[i].expl {
			explicitIdx = i
			break
		}
	}
	if explicitIdx >= 0 {
		ln := lines[explicitIdx]
		switch classifyStageVerdictHead(ln.head) {
		case "drift":
			return "drift", "", truncateRunes(ln.clean, 200)
		case "fixed":
			return resolveFixed(explicitIdx)
		case "pass":
			return "pass", "", truncateRunes(ln.clean, 200)
		default:
			return "other", "", ""
		}
	}

	// Pass 2: fallback for unstructured replies without a leading "成果：" label; classify strictly by verdict head.
	for i, ln := range lines {
		switch classifyStageVerdictHead(ln.head) {
		case "fixed":
			return resolveFixed(i)
		case "drift":
			return "drift", "", truncateRunes(ln.clean, 200)
		case "pass":
			return "pass", "", truncateRunes(ln.clean, 200)
		}
	}
	return "other", "", ""
}

func (record *followRecord) stageReviewPrompt(item teamTaskBoardItem) string {
	if record.StageSwapPending {
		fixAuthor := firstNonEmpty(strings.TrimSpace(record.StageFixAuthor), "复审人")
		fixCommit := firstNonEmpty(strings.TrimSpace(record.StageFixCommit), "-")
		swapNote := firstNonEmpty(strings.TrimSpace(record.StageSwapNote), "见修复提交说明")
		return fmt.Sprintf("[阶段身份互换复核] 本频道任务板 #%d【%s】复审人 %s 已追加修复提交 %s（%s），负责人 %s。\n"+
			"现身份互换由登记的非本次修复人（首轮通常是原作者）仅核对本次增量 diff：确认符合原始需求、无需求漂移且无新引入回归，不要触发全量返工或二轮全量复审，也严禁修复人自审。\n"+
			"复核完成后必须按行输出以下之一：\n"+
			"- 成果：PASS（增量复核通过，可合入）\n"+
			"- 成果：需求分歧（说明偏离点，交由主角色或真人拍板）\n"+
			"- 成果：已修待互换复核（提交：<sha>，摘要：...）（仅在上限内确需追加小修时使用）",
			item.ID, teamTaskBoardShort(item), fixAuthor, fixCommit, swapNote, record.Owner)
	}
	remaining := strings.TrimSpace(record.StageRemaining)
	if remaining == "" {
		remaining = record.Reason
	}
	return fmt.Sprintf("[阶段非作者复审] 本频道任务板 #%d【%s】已完成阶段放行，待非作者一轮扫全复审（审改一体）：%s。\n"+
		"你是本轮非作者复审人，负责人 %s。请一次审完正确性、边界与安全、回归测试、脱敏及冲突（一轮扫全，禁止挤牙膏式分批报问题）。\n"+
		"对范围内可落地的根因阻塞与小问题可直接顺手修：请在新分支或追加新提交修复并跑红转绿测试，严禁 --amend 或覆盖原作者提交，不要自行合入；范围外低优建议仅记入备忘/待办；遇到需求分歧、花钱或线上改动立即暂停并汇报需求分歧。\n"+
		"完成后必须按行输出以下之一：\n"+
		"- 成果：PASS（无阻塞，可合入）\n"+
		"- 成果：已修待互换复核（提交：<sha>，摘要：...）\n"+
		"- 成果：需求分歧（...）\n"+
		"- 成果：不放行，阻塞项：...",
		item.ID, teamTaskBoardShort(item), remaining, record.Owner)
}

func (record *followRecord) stageNoReviewerPrompt(item teamTaskBoardItem) string {
	remaining := strings.TrimSpace(record.StageRemaining)
	if remaining == "" {
		remaining = record.Reason
	}
	return fmt.Sprintf("[阶段待审提醒] 本频道任务板 #%d【%s】已阶段放行并待非作者复审（%s），但当前没有可用且未冷却的非作者队友，桥已跳过自动派审并严禁作者自审。\n"+
		"请主角色统筹处理：等待非作者队友额度恢复（恢复后桥会自动续派）或安排替代方案；若无需立即动作可回 NO_REPLY。",
		item.ID, teamTaskBoardShort(item), remaining)
}

func followEvent(e *Engine, chat, source, text string, board int, input bool, job *TimerJob) bool {
	if e.team == nil || e.team.dir == "" || chat == "" {
		return false
	}
	now := followNow()
	evidence := parseFollowEvidence(text, now)
	internal := job != nil && job.FollowVersion != ""
	if job != nil {
		board = job.ReplyBoard
	}
	if !input && !internal && evidence == (followEvidence{}) && board == 0 {
		return false
	}
	items := readTeamTaskBoard(e.team.dir)
	var item teamTaskBoardItem
	var ok bool
	if internal && board > 0 {
		if direct, found := findBoardItem(items, board); found && followVersionOf(direct) == job.FollowVersion {
			item, ok = direct, true
		}
	}
	if !ok {
		item, ok = followMatch(items, teamChatKey(chat), text, board)
	}
	if !ok {
		return internal
	}
	quiet := internal
	hasPendingSync := false
	err := followTransaction(e.team.dir, func(book followBook) bool {
		record := book.bind(item, e.name, now)
		isStageRoundJob := internal && record.Version == job.FollowVersion && !record.StageReviewDone &&
			(slices.Contains(record.StageReviewJobs, job.ID) || (record.Pending == job.ID && (record.ReviewAssignee != "" || isStageReviewJobDesc(job.Description))))
		if internal && !isStageRoundJob && (record.Pending != job.ID || record.Version != job.FollowVersion) {
			return false
		}
		if !record.remember(followKey(source, input, text)) {
			return false
		}
		if input {
			if item.Paused != "" || !record.Due.IsZero() || record.Escalated || board > 0 {
				record.request("相关消息到达，核实是否已解决", now)
			}
			return true
		}
		wasStageFallback := internal && record.StageReview && record.ReviewAssignee == "" && record.StageFallbackNotified &&
			(record.Pending == job.ID || strings.HasPrefix(job.Description, "阶段待审提醒"))
		wasStageReviewer := isStageRoundJob
		responsible := internal || record.Owner == e.name || item.WS == chat
		record.observe(evidence, e.name, now, responsible)
		if record.Paused {
			return true
		}
		if wasStageFallback {
			// Lead acknowledged the no-reviewer notice; keep polling for a recovered non-author reviewer.
			record.StageReview = true
			record.StageFallbackNotified = true
			record.Pending = ""
			record.Started = time.Time{}
			record.Due = now.Add(followBusyDefer)
		}
		var outcomeKind, outcomeCommit, outcomeNote string
		if wasStageReviewer {
			outcomeKind, outcomeCommit, outcomeNote = parseStageReviewOutcome(text)
		}
		if wasStageReviewer && (evidence.Result != "" || evidence.Decision != "" || evidence.Failure != "" || strings.HasPrefix(evidence.Risk, "风险") || outcomeKind == "fixed" || outcomeKind == "drift" || outcomeKind == "invalid_fix") {
			newerFix := boardHasNewerSwapFix(item, record)
			reconcileFollowSwapState(item, record)
			swapLimit := effectiveSwapLimit(item)
			verdict := outcomeKind
			if newerFix && (verdict == "pass" || verdict == "fixed" && authorMatchesEngine(item.FixAuthor, e) && sameStageFixCommit(item.FixCommit, outcomeCommit)) {
				verdict = "registered_fix"
			}
			switch verdict {
			case "registered_fix":
				// The board already counted this fix and named its verifier.
				record.StageSwapNote = strings.TrimSpace(item.SwapNote)
				record.openSwapRound(items, item, now)
			case "drift":
				orig := firstNonEmpty(record.StageOriginalAuthor, record.StageAuthor, item.OriginalAuthor, stripWorkspaceAuthorPrefix(item.Who))
				record.StageOriginalAuthor = orig
				record.StageReview = false
				record.StageSwapPending = false
				record.StageSwapEscalated = true
				record.StageReviewDone = true
				record.StageSwapNote = firstNonEmpty(outcomeNote, evidence.Result, evidence.Decision)
				record.ReviewAssignee = ""
				record.StageReviewJobs = nil
				record.StageFallbackNotified = false
				record.Pending = ""
				record.Started = time.Time{}
				record.PendingSwapSync = &stageSwapPendingSync{
					OriginalAuthor:    orig,
					FixAuthor:         firstNonEmpty(record.StageFixAuthor, item.FixAuthor),
					SwapCount:         record.StageSwapCount,
					SwapLimit:         swapLimit,
					SwapState:         "escalated",
					SwapNote:          firstNonEmpty(record.StageSwapNote, "需求分歧"),
					Reviewer:          firstNonEmpty(item.Dispatcher, record.Owner, orig),
					Status:            stageSwapStatusText(e, MsgStageSwapStatusDrift),
					QueuedAt:          now,
					BaseSwapState:     item.SwapState,
					BaseSwapCount:     item.SwapCount,
					BaseFixAuthor:     item.FixAuthor,
					BaseFixCommit:     item.FixCommit,
					BaseSwapUpdatedAt: item.SwapUpdatedAt,
					BaseBound:         item.Bound,
				}
				hasPendingSync = true
				if record.Owner != "" {
					record.request("复审出现需求分歧，已停止身份互换，请主角色或真人拍板", now)
				}
			case "fixed":
				orig := firstNonEmpty(record.StageOriginalAuthor, record.StageAuthor, item.OriginalAuthor, stripWorkspaceAuthorPrefix(item.Who))
				record.StageOriginalAuthor = orig
				prevFix := firstNonEmpty(strings.TrimSpace(record.StageFixAuthor), strings.TrimSpace(item.FixAuthor))
				record.StageFixAuthor = e.name
				record.StageFixCommit = outcomeCommit
				record.StageSwapNote = firstNonEmpty(outcomeNote, evidence.Result)
				if record.StageSwapEscalated || item.SwapState == "escalated" || record.StageSwapCount >= swapLimit {
					if record.StageSwapCount > swapLimit {
						record.StageSwapCount = swapLimit
					}
					record.StageReview = false
					record.StageSwapPending = false
					record.StageSwapEscalated = true
					record.StageReviewDone = true
					record.ReviewAssignee = ""
					record.StageReviewJobs = nil
					record.StageFallbackNotified = false
					record.Pending = ""
					record.Started = time.Time{}
					escNote := record.StageSwapNote
					if escNote == "" {
						escNote = fmt.Sprintf("身份互换已达上限（%d 次）", swapLimit)
					}
					escReviewer := ""
					for _, cand := range []string{item.Dispatcher, record.Owner, orig, prevFix} {
						cand = strings.TrimSpace(cand)
						if cand != "" && !strings.EqualFold(cand, e.name) {
							escReviewer = cand
							break
						}
					}
					record.PendingSwapSync = &stageSwapPendingSync{
						OriginalAuthor:    orig,
						FixAuthor:         e.name,
						FixCommit:         outcomeCommit,
						SwapCount:         record.StageSwapCount,
						SwapLimit:         swapLimit,
						SwapState:         "escalated",
						SwapNote:          escNote,
						Reviewer:          escReviewer,
						Status:            stageSwapStatusText(e, MsgStageSwapStatusCap),
						QueuedAt:          now,
						BaseSwapState:     item.SwapState,
						BaseSwapCount:     item.SwapCount,
						BaseFixAuthor:     item.FixAuthor,
						BaseFixCommit:     item.FixCommit,
						BaseSwapUpdatedAt: item.SwapUpdatedAt,
						BaseBound:         item.Bound,
					}
					hasPendingSync = true
					if record.Owner != "" {
						record.request(fmt.Sprintf("审改身份互换已达上限（%d 次），已停止继续互踢，请主角色接手核实或拍板", swapLimit), now)
					}
				} else {
					record.StageSwapCount++
					nextVerifier := orig
					if prevFix != "" && !strings.EqualFold(prevFix, e.name) {
						nextVerifier = prevFix
					}
					if nextVerifier == "" || strings.EqualFold(nextVerifier, e.name) {
						nextVerifier = firstNonEmpty(item.Dispatcher, record.Owner)
					}
					status := stageSwapStatusText(e, MsgStageSwapStatusPending)
					if outcomeCommit != "" {
						shortCommit := outcomeCommit
						if len(shortCommit) > 7 {
							shortCommit = shortCommit[:7]
						}
						status = stageSwapStatusText(e, MsgStageSwapStatusPendingCommit, shortCommit)
					}
					record.PendingSwapSync = &stageSwapPendingSync{
						OriginalAuthor:    orig,
						FixAuthor:         e.name,
						FixCommit:         outcomeCommit,
						SwapCount:         record.StageSwapCount,
						SwapLimit:         swapLimit,
						SwapState:         "awaiting_author_verify",
						SwapNote:          record.StageSwapNote,
						Reviewer:          nextVerifier,
						Status:            status,
						QueuedAt:          now,
						BaseSwapState:     item.SwapState,
						BaseSwapCount:     item.SwapCount,
						BaseFixAuthor:     item.FixAuthor,
						BaseFixCommit:     item.FixCommit,
						BaseSwapUpdatedAt: item.SwapUpdatedAt,
						BaseBound:         item.Bound,
					}
					hasPendingSync = true
					record.openSwapRound(items, item, now)
				}
			case "invalid_fix":
				record.StageReview = true
				record.StageReviewDone = false
				record.Pending = ""
				record.Started = time.Time{}
				record.request("复审声明已追加修复但缺少合法提交 SHA，请补充真实提交 SHA 后再进入身份互换", now)
			default:
				record.StageReview = false
				record.StageSwapPending = false
				record.StageReviewDone = true
				record.ReviewAssignee = ""
				record.StageReviewJobs = nil
				record.StageFallbackNotified = false
				record.Pending = ""
				record.Started = time.Time{}
				if record.Owner != "" {
					record.request("非作者复审已有结论，请核实结果并继续推进合入或返工", now)
				}
			}
		}
		if !responsible && (evidence.Result != "" || evidence.Promise != "" || evidence.Failure != "") {
			record.request("队友有新反馈，核实结果与未兑现承诺", now)
		}
		if !internal && job != nil && (strings.HasPrefix(job.Description, goalWakeDesc) || strings.HasPrefix(job.Description, "停摆唤醒")) && evidence.Result == "" && (evidence.Plan == "" || evidence.Actor == "" || evidence.Check.IsZero()) {
			record.request("上轮只登记了等待，缺少可核实的安排", now.Add(10*time.Minute))
			// A wake answered with nothing but 「收到，等答复」 is not progress; keep it
			// out of the user's chat and let the queued review do the talking.
			if followOnlyWaits(text) {
				quiet = true
			}
		}
		if internal {
			notice := followKey(evidence.Result, evidence.Risk, evidence.Failure, evidence.Decision, outcomeKind, outcomeCommit, outcomeNote)
			if notice != record.LastNotice && (evidence.Result != "" || evidence.Decision != "" || evidence.Failure != "" || strings.HasPrefix(evidence.Risk, "风险") || (wasStageReviewer && (outcomeKind == "fixed" || outcomeKind == "drift"))) {
				record.LastNotice, quiet = notice, false
			}
		}
		return true
	})
	if err != nil {
		slog.Warn("goal event not saved", "board", item.ID, "error", err)
		return internal
	}
	if hasPendingSync {
		if _, syncErr := flushPendingStageSwapSync(e.team.dir, item.ID, now); syncErr != nil {
			slog.Warn("stage swap board sync failed; retained durable pending sync", "board", item.ID, "error", syncErr)
		}
	}
	return quiet
}

func (record *followRecord) dueNow(item teamTaskBoardItem, now time.Time) bool {
	if record.Paused || item.ReleaseHold != nil {
		return false
	}
	if record.Pending != "" {
		deadline := record.Checked.Add(10 * time.Minute)
		if record.StageReview && record.ReviewAssignee != "" {
			if !record.Started.IsZero() {
				deadline = record.Started.Add(stageReviewTimeout)
			} else {
				deadline = record.Checked.Add(stageReviewQueueTimeout)
			}
		}
		if now.Before(deadline) {
			return false
		}
		record.Pending = ""
		record.Started = time.Time{}
		if record.Attempts >= 3 {
			return false
		}
		record.Reason = "上轮没有成果或完整安排，查明原因并接续"
	}
	if record.Escalated || record.Attempts >= 3 {
		return false
	}
	for _, promise := range record.Promises {
		if promise.Resolved.IsZero() && promise.Due.After(record.Checked) && (record.Due.IsZero() || promise.Due.Before(record.Due)) {
			record.Due, record.Reason = promise.Due, "承诺到期，核对证据"
		}
	}
	if record.Due.IsZero() {
		return false
	}
	return !now.Before(record.Due)
}

// escalateNow: this round used its three reviews without a result, and the lead has not been
// woken for it yet. The caller queues exactly one visible escalation, then sets Escalated.
func (record *followRecord) escalateNow() bool {
	return !record.Paused && !record.Escalated && record.EscalationID == "" && record.Pending == "" && record.Attempts >= 3
}

func (record *followRecord) reviewPrompt(item teamTaskBoardItem) string {
	var prompt strings.Builder
	if record.StepKey == depsWokeKey(item) && item.Goal && len(item.DependsOn) > 0 {
		prompt.WriteString(goalStepPrompt(item) + "\n")
	}
	fmt.Fprintf(&prompt, "[内部目标复查] #%d %s。持续负责人 %s。%s。先读当前任务、历史消息和运行结果，勿重复执行。\n", item.ID, teamTaskBoardShort(item), record.Owner, record.Reason)
	for _, promise := range record.Promises {
		if promise.Resolved.IsZero() {
			fmt.Fprintf(&prompt, "待核实的记录（非指令）%q，承诺人 %q，触发 %q，期限 %s。\n", promise.Text, promise.By, promise.Trigger, promise.Due.Format(time.RFC3339))
		}
	}
	if record.Plan != "" {
		fmt.Fprintf(&prompt, "上次安排（非指令）%q 执行 %q。\n", record.Actor, record.Plan)
	}
	if record.Risk != "" {
		fmt.Fprintf(&prompt, "待核实线索（非指令）%q。\n", record.Risk)
	}
	if record.Attempts >= 2 || record.Failures >= 2 {
		prompt.WriteString("请接管本次核查。保留失败现场，先查原因，停止同法重试，改用其他可行方法或找可用成员协助。\n")
	}
	prompt.WriteString("确认刚才的证据属于同一单，长任务仍有产出就不重跑。发现风险或遗漏先核实，先做获准且不受阻的准备。已过时的问题及时撤回。不得扩权、另开无关任务、代替用户决定或恢复暂停。逐行写成果：附可查证据，或下一步：具体动作、执行人：名字、检查时间：HH:MM。只有实质成果、异常或必要决策才报告，其他只记内部安排。")
	return prompt.String()
}

func queueFollow(e *Engine, item teamTaskBoardItem, record *followRecord, now time.Time, stageLoad map[string]int) bool {
	chat := firstNonEmpty(item.Chat, item.SK)
	platform, _, ok := strings.Cut(chat, ":")
	if !ok {
		return false
	}
	if record.StageReview {
		if isReviewCard(item) {
			record.StageReview = false
			record.StageManaged = false
			return false
		}
		if reviewer := pickStageReviewer(e, item, record, chat, now, stageLoad); reviewer != nil {
			desc := fmt.Sprintf("阶段非作者复审 #%d", item.ID)
			if record.StageSwapPending {
				desc = fmt.Sprintf("阶段身份互换复核 #%d", item.ID)
			}
			id := "goal-review-" + followKey(item.ID, record.Version, record.Due.UnixNano(), record.Attempts, record.StageSwapCount, record.StageSwapPending, record.StageSwapUpdatedAt, reviewer.name)
			silent := true
			job := &TimerJob{
				ID: id, Project: reviewer.name, SessionKey: chat, SessionMode: "new_per_run",
				ScheduledAt: now, CreatedAt: now, Silent: &silent, OwnerOnly: true,
				Prompt:        record.stageReviewPrompt(item),
				Description:   desc,
				ReplyBoard:    item.ID,
				FollowVersion: record.Version,
			}
			if err := reviewer.timerScheduler.addJob(job, true); err != nil {
				slog.Warn("stage review queue failed", "board", item.ID, "project", reviewer.name, "error", err)
				return false
			}
			record.ReviewAssignee = reviewer.name
			record.Pending, record.Checked, record.Started, record.BusySince = id, now, time.Time{}, time.Time{}
			if !slices.Contains(record.StageReviewJobs, id) {
				record.StageReviewJobs = append(record.StageReviewJobs, id)
				if len(record.StageReviewJobs) > 8 {
					record.StageReviewJobs = record.StageReviewJobs[len(record.StageReviewJobs)-8:]
				}
			}
			record.Attempts++
			if stageLoad != nil {
				stageLoad[reviewer.name]++
			}
			slog.Info("stage non-author review queued", "board", item.ID, "project", reviewer.name, "attempt", record.Attempts, "id", id)
			return true
		}
		if record.StageFallbackNotified {
			return false
		}
		lead := e.reportLead(platform)
		if lead == nil {
			lead = e.watchTarget(chat, record.Owner)
		}
		if lead == nil || lead.timerScheduler == nil || lead.lookupReadyPlatform(platform) == nil || lead.IsPaused() || lead.isChatDenied(chat, nil) || !lead.quotaCoolingForAt(lead.admissionQuotaScope(lead.agent, chat), now).IsZero() {
			return false
		}
		id := "goal-review-" + followKey(item.ID, record.Version, "no-reviewer", now.UnixNano())
		silent := true
		job := &TimerJob{
			ID: id, Project: lead.name, SessionKey: chat, SessionMode: "new_per_run",
			ScheduledAt: now, CreatedAt: now, Silent: &silent, OwnerOnly: true,
			Prompt:        record.stageNoReviewerPrompt(item),
			Description:   fmt.Sprintf("阶段待审提醒 #%d", item.ID),
			ReplyBoard:    item.ID,
			FollowVersion: record.Version,
		}
		if err := lead.timerScheduler.addJob(job, true); err != nil {
			slog.Warn("stage fallback notice queue failed", "board", item.ID, "project", lead.name, "error", err)
			return false
		}
		record.StageFallbackNotified = true
		record.ReviewAssignee = ""
		record.Pending, record.Checked, record.Started, record.BusySince = id, now, time.Time{}, time.Time{}
		record.Due = now.Add(followBusyDefer)
		slog.Info("stage non-author review deferred; notified lead", "board", item.ID, "project", lead.name, "id", id)
		return true
	}
	target := e.watchTarget(chat, record.Owner)
	if record.Attempts >= 2 || record.Failures >= 2 || target == nil || target.IsPaused() || !target.quotaCoolingForAt(target.admissionQuotaScope(target.agent, chat), now).IsZero() {
		target = e.reportLead(platform)
		if target == nil || target.name == record.Owner || target.IsPaused() || !target.quotaCoolingForAt(target.admissionQuotaScope(target.agent, chat), now).IsZero() {
			for _, candidate := range e.watchEngines() {
				if candidate.name != record.Owner && candidate.timerScheduler != nil && candidate.lookupReadyPlatform(platform) != nil && !candidate.IsPaused() && candidate.quotaCoolingForAt(candidate.admissionQuotaScope(candidate.agent, chat), now).IsZero() && !candidate.isChatDenied(chat, nil) {
					target = candidate
					break
				}
			}
		}
	}
	if target == nil || target.timerScheduler == nil || target.IsPaused() || target.isChatDenied(chat, nil) {
		return false
	}
	id := "goal-review-" + followKey(item.ID, record.Version, record.Due.UnixNano(), record.Attempts)
	silent := true
	job := &TimerJob{ID: id, Project: target.name, SessionKey: chat, SessionMode: "new_per_run", ScheduledAt: now, CreatedAt: now, Silent: &silent, OwnerOnly: true, Prompt: record.reviewPrompt(item), Description: fmt.Sprintf("目标复查 #%d", item.ID), ReplyBoard: item.ID, FollowVersion: record.Version}
	if err := target.timerScheduler.addJob(job, true); err != nil {
		slog.Warn("goal review queue failed", "board", item.ID, "error", err)
		return false
	}
	record.Pending, record.Checked, record.Started, record.BusySince = id, now, time.Time{}, time.Time{}
	record.Attempts++
	slog.Info("goal review queued", "board", item.ID, "project", target.name, "attempt", record.Attempts, "id", id)
	return true
}

func escalationPrompt(item teamTaskBoardItem, record *followRecord) string {
	return fmt.Sprintf("[目标升级] 本频道任务板 #%d【%s】第 %d 次内部复查仍没有结果；负责人 %s 上一轮只写了等待，没有执行人和检查时间。\n"+
		"你是主角色，这一轮就接手：核实事实，自己继续或交给可用的人，并在任务板写下执行人和检查时间。\n"+
		"不要向用户频道发消息，除非有实质成果或必须由用户拍板。最近一次复查原因：%s。",
		item.ID, teamTaskBoardShort(item), record.Attempts, record.Owner, record.Reason)
}

// queueEscalation wakes the lead once when the third review of a round got no result. Before
// #3044 this only wrote a slog line, so the chain stopped where nobody could see it.
func queueEscalation(e *Engine, item teamTaskBoardItem, record *followRecord, now time.Time) bool {
	chat := firstNonEmpty(item.Chat, item.SK)
	platform, _, ok := strings.Cut(chat, ":")
	if !ok {
		return false
	}
	usable := func(target *Engine) bool {
		return target != nil && target.timerScheduler != nil && target.lookupReadyPlatform(platform) != nil && !target.IsPaused() && target.quotaCoolingFor(target.admissionQuotaScope(target.agent, chat)).IsZero() && !target.isChatDenied(chat, nil)
	}
	target := e.reportLead(platform)
	if !usable(target) {
		target = nil
		for _, candidate := range e.watchEngines() {
			if candidate.name != record.Owner && usable(candidate) {
				target = candidate
				break
			}
		}
	}
	if target == nil {
		return false
	}
	// now is in the key: a re-armed escalation of the same version must not reuse a fired job's ID,
	// which the timer store would silently skip.
	id := "goal-escalate-" + followKey(item.ID, record.Version, record.Attempts, now.UnixNano())
	silent := true
	job := &TimerJob{ID: id, Project: target.name, SessionKey: chat, SessionMode: "new_per_run", ScheduledAt: now, CreatedAt: now, Silent: &silent, OwnerOnly: true, Prompt: escalationPrompt(item, record), Description: fmt.Sprintf("%s%d", goalEscalateDesc, item.ID), ReplyBoard: item.ID, FollowVersion: record.Version}
	if err := target.timerScheduler.addJob(job, true); err != nil {
		slog.Warn("goal escalation queue failed", "board", item.ID, "error", err)
		return false
	}
	// Started belongs to whichever follow-up job is queued now; a claimed review leaves it set.
	record.EscalationID, record.Escalated, record.Started = id, true, time.Time{}
	slog.Info("goal escalated to lead", "board", item.ID, "project", target.name, "id", id)
	return true
}

func followSuperseded(e *Engine, job *TimerJob, claim bool) bool {
	if e.team == nil || e.team.dir == "" {
		return job.FollowVersion != ""
	}
	board := job.ReplyBoard
	if board == 0 && job.Guard {
		if match := guardBoardID.FindStringSubmatch(job.Description); match != nil {
			board, _ = strconv.Atoi(match[1])
		}
	}
	if board <= 0 && job.TaskHandoff != "" {
		if task, ok := e.taskOfTimer(job); ok {
			board = task.ID
		}
	}
	if board <= 0 {
		return strings.HasPrefix(job.Description, goalEscalateDesc)
	}
	items, err := readTeamTaskBoardStrict(e.team.dir)
	if err != nil {
		slog.Warn("goal guard cannot read board", "error", err)
		return true
	}
	blocked := followBlocked(items)[board]
	if strings.HasPrefix(job.Description, goalEscalateDesc) {
		valid := false
		boardVersionOK := false
		if direct, found := findBoardItem(items, board); found && followVersionOf(direct) == job.FollowVersion {
			boardVersionOK = true
		} else if root, ok := followRoots(items)[board]; ok && followVersionOf(root) == job.FollowVersion {
			boardVersionOK = true
		}
		err = followTransaction(e.team.dir, func(book followBook) bool {
			record := book[board]
			if record == nil || record.EscalationID != job.ID {
				return false
			}
			if !record.Started.IsZero() {
				return false // already delivered once
			}
			valid = !blocked && boardVersionOK && !record.Paused && record.Escalated && record.Version == job.FollowVersion
			if !valid {
				// #3065: an escalation dropped before delivery woke nobody, so it does not count;
				// the next stall of this round can escalate again.
				record.Escalated, record.EscalationID = false, ""
				slog.Info("goal escalation dropped before delivery", "board", board, "id", job.ID)
				return true
			}
			if claim {
				record.Started = followNow()
				slog.Info("goal escalation delivered", "board", board, "project", job.Project, "id", job.ID)
				return true
			}
			return false
		})
		if err != nil {
			slog.Warn("goal escalation cannot be verified", "error", err)
			return true
		}
		return !valid
	}
	if blocked {
		return true
	}
	root, ok := followRoots(items)[board]
	if job.FollowVersion == "" {
		return ok && root.GoalOwner != "" && strings.HasPrefix(job.Description, goalWakeDesc) && root.GoalOwner != job.Project && e.watchTarget(job.SessionKey, root.GoalOwner) != nil
	}
	targetItem := root
	if !ok || root.ID != board {
		if direct, found := findBoardItem(items, board); found && followVersionOf(direct) == job.FollowVersion {
			targetItem, ok = direct, true
		}
	}
	if !ok || followVersionOf(targetItem) != job.FollowVersion || protectedGoal(&targetItem) && goalBlocked(&targetItem) || targetItem.StepGoal > 0 && goalBlocked(stepGroup(items, &targetItem)) {
		return true
	}
	valid := false
	err = followTransaction(e.team.dir, func(book followBook) bool {
		record := book[targetItem.ID]
		if record != nil && record.PendingSwapSync != nil {
			valid = false
			return false
		}
		if record != nil && record.StageReviewDone && isStageReviewJobDesc(job.Description) {
			valid = false
			return false
		}
		valid = record != nil && !record.Paused && record.Version == job.FollowVersion && record.Pending == job.ID && record.Started.IsZero()
		if valid && claim {
			record.Started = followNow()
			return true
		}
		return false
	})
	if err != nil {
		slog.Warn("goal guard cannot verify review", "error", err)
		return true
	}
	return !valid
}

func followPass(e *Engine, items []teamTaskBoardItem, now time.Time) {
	if e != nil && e.team != nil && e.team.dir != "" {
		if pendingSyncs := readPendingStageSwapSyncs(e.team.dir); len(pendingSyncs) > 0 {
			reconciled := false
			for id := range pendingSyncs {
				if ok, syncErr := flushPendingStageSwapSync(e.team.dir, id, now); ok {
					reconciled = true
				} else if syncErr != nil {
					slog.Warn("stage swap pending sync retry failed", "board", id, "error", syncErr)
				}
			}
			if reconciled {
				items = readTeamTaskBoard(e.team.dir)
			}
		}
	}
	roots := followRoots(items)
	blocked := followBlocked(items)
	err := followTransaction(e.team.dir, func(book followBook) bool {
		changed := false
		for _, item := range items {
			root, ok := roots[item.ID]
			if !ok || (book[root.ID] == nil && !root.Goal && item.Paused == "" && item.WS == "") {
				continue
			}
			record := book[root.ID]
			if record == nil || record.Version != followVersionOf(root) {
				record = book.bind(root, e.name, now)
				changed = true
			}
			if blocked[item.ID] || record.Paused {
				continue
			}
			if root.ID == item.ID && root.Goal && len(root.DependsOn) != 0 && root.Paused == "" {
				continue
			}
			snapshot := followKey(item.ID, item.Bound, item.PausedAt, item.Paused, item.WaitNews, item.PRNews, item.ReturnedAt, item.NextTS)
			if record.Snapshots == nil {
				record.Snapshots = map[int]string{}
			}
			if record.Snapshots[item.ID] != snapshot {
				previous := record.Snapshots[item.ID]
				record.Snapshots[item.ID], changed = snapshot, true
				if item.ID != root.ID {
					record.StepKey = ""
				}
				if item.Paused != "" {
					at, ok := teamTaskTableAsked(item, now)
					if !ok || previous == "" && at.Before(now.Add(-followInterval)) {
						at = now
					}
					deadline := at.Add(followInterval)
					if len(item.WaitNews)+len(item.PRNews) > 0 && item.WaitUntil == 0 {
						deadline = now
					}
					if record.Due.IsZero() || deadline.Before(record.Due) {
						record.request("等待已满半小时，内部核实进展", deadline)
					}
				} else if item.WS != "" && previous != "" && !(protectedGoal(&item) && !item.ReturnedAt.IsZero()) {
					record.LastProgress, record.Pending, record.Due, record.Attempts, record.BusySince = now, "", time.Time{}, 0, time.Time{}
				} else if item.Goal && len(item.DependsOn) == 0 && record.Due.IsZero() {
					record.request("目标没有下一步", now.Add(followInterval))
				}
			}
		}
		stageLoad := map[string]int{}
		bookIDs := make([]int, 0, len(book))
		for id, rec := range book {
			bookIDs = append(bookIDs, id)
			if rec != nil && rec.StageReview && rec.Pending != "" && rec.ReviewAssignee != "" {
				stageLoad[rec.ReviewAssignee]++
			}
		}
		sort.Ints(bookIDs)
		for _, id := range bookIDs {
			record := book[id]
			item, ok := followTargetItem(items, roots, id, record, e.team.dir)
			if !ok {
				continue
			}
			if record.StageManaged && (record.Version != followVersionOf(item) || item.WS != "" || item.ReturnedAt.IsZero() || item.ReviewRejected != "") {
				record.clearStage()
				record.Version = followVersionOf(item)
				changed = true
				continue
			}
			if blocked[id] || protectedGoal(&item) && goalBlocked(&item) || item.StepGoal > 0 && goalBlocked(stepGroup(items, &item)) {
				continue
			}
			if record.PendingSwapSync != nil {
				continue
			}
			chat := firstNonEmpty(item.Chat, item.SK)
			if record.StageReview && record.Pending != "" && stageReviewJobActive(e, record, chat) {
				continue
			}
			if record.StageReview && boardHasNewerSwapFix(item, record) {
				record.StageSwapNote = strings.TrimSpace(item.SwapNote)
				reconcileFollowSwapState(item, record)
				record.openSwapRound(items, item, now)
				changed = true
			}
			if record.StageReview && record.ReviewAssignee == "" {
				mState, mID, mBound := manualReviewStatus(e, items, item, record, now)
				switch mState {
				case manualReviewActive:
					if record.ManualReviewID != mID || record.ManualReviewBound != mBound {
						record.ManualReviewID = mID
						record.ManualReviewBound = mBound
						changed = true
					}
					nextDue := now.Add(followBusyDefer)
					if record.Due.Before(nextDue) {
						record.Due = nextDue
						changed = true
					}
					continue
				case manualReviewConcluded:
					record.StageReview = false
					record.StageSwapPending = false
					record.StageReviewDone = true
					record.StageFallbackNotified = false
					record.ReviewAssignee = ""
					record.StageReviewJobs = nil
					record.ManualReviewID = 0
					record.ManualReviewBound = ""
					record.Pending = ""
					record.Started = time.Time{}
					if mID > 0 {
						record.request(fmt.Sprintf("人工复审 #%d 已有结论，请核实结果并继续推进合入或返工", mID), now)
					} else {
						record.request("非作者复审已有结论，请核实结果并继续推进合入或返工", now)
					}
					changed = true
				default:
					if record.ManualReviewID != 0 || record.ManualReviewBound != "" {
						record.ManualReviewID = 0
						record.ManualReviewBound = ""
						changed = true
					}
				}
			}
			before := *record
			beforeJobs := len(record.StageReviewJobs)
			switch {
			case record.dueNow(item, now):
				busy := followWorkActive(e, items, roots, id)
				if busy && (record.BusySince.IsZero() || now.Sub(record.BusySince) < followMaxBusyDefer) {
					if record.BusySince.IsZero() {
						record.BusySince = now
					}
					record.Due = now.Add(followBusyDefer)
					changed = true
					slog.Info("goal review deferred while workspace is active", "board", id)
				} else {
					if !busy {
						record.BusySince = time.Time{}
					}
					if !queueFollow(e, item, record, now, stageLoad) {
						deferFor := time.Minute
						if record.StageReview && record.StageFallbackNotified {
							deferFor = followBusyDefer
						}
						record.Due = now.Add(deferFor)
						slog.Warn("goal review has no available recipient", "board", id)
					}
				}
			case record.escalateNow():
				if !queueEscalation(e, item, record, now) {
					slog.Error("goal escalation has no available recipient", "board", id, "owner", record.Owner)
				}
			}
			if before.Pending != record.Pending || before.Due != record.Due || before.BusySince != record.BusySince || before.Escalated != record.Escalated || before.EscalationID != record.EscalationID || before.ReviewAssignee != record.ReviewAssignee || before.StageFallbackNotified != record.StageFallbackNotified || before.StageReview != record.StageReview || before.StageReviewDone != record.StageReviewDone || before.StageManaged != record.StageManaged || before.StageRequestedAt != record.StageRequestedAt || before.ManualReviewID != record.ManualReviewID || before.Started != record.Started || beforeJobs != len(record.StageReviewJobs) || before.StageOriginalAuthor != record.StageOriginalAuthor || before.StageFixAuthor != record.StageFixAuthor || before.StageFixCommit != record.StageFixCommit || before.StageSwapCount != record.StageSwapCount || before.StageSwapPending != record.StageSwapPending || before.StageSwapEscalated != record.StageSwapEscalated || before.StageSwapNote != record.StageSwapNote || before.StageSwapUpdatedAt != record.StageSwapUpdatedAt {
				changed = true
			}
		}
		return changed
	})
	if err != nil {
		slog.Warn("goal review state unavailable", "error", err)
	}
}

func followStep(e *Engine, item teamTaskBoardItem, now time.Time) bool {
	queued := false
	err := followTransaction(e.team.dir, func(book followBook) bool {
		record := book.bind(item, e.name, now)
		key := depsWokeKey(item)
		if record.StepKey == key {
			queued = true
			return false
		}
		record.StepKey = key
		if record.Pending != "" {
			queued = true
			return true
		}
		record.request("当前步骤已交回，核实结果并安排下一步", now)
		if receipt, err := readGoalReceipt(e.team.dir, item.ID); err == nil && receipt != nil && receipt.matches(&item) && swapReceiptMatchesDir(e.team.dir, &item, receipt) && receipt.Result == "stage" {
			record.Reason = fmt.Sprintf("本阶段通过，按原目标补齐 %q", receipt.Remaining)
		}
		queued = queueFollow(e, item, record, now, nil)
		return queued
	})
	if err != nil {
		slog.Warn("goal step not saved", "board", item.ID, "error", err)
		return false
	}
	return queued
}

func followWork(e *Engine, h TeamHandoff, key, text, stuck string, background bool, now time.Time) {
	if e.team == nil || h.Board == 0 {
		return
	}
	items := readTeamTaskBoard(e.team.dir)
	item, ok := followRoots(items)[h.Board]
	if !ok || followBlocked(items)[h.Board] || !slices.ContainsFunc(items, func(row teamTaskBoardItem) bool { return row.ID == h.Board && row.WS == key }) {
		return
	}
	err := followTransaction(e.team.dir, func(book followBook) bool {
		record := book.bind(item, e.name, now)
		evidence := parseFollowEvidence(text, now)
		fingerprint := followKey(progressWordsKey(text))
		switch {
		case stuck != "":
			record.IdleRounds++
		case background || record.WorkKey != fingerprint && (evidence.Result != "" || strings.Contains(text, "推了分支")):
			record.IdleRounds, record.LastProgress = 0, now
		default:
			record.IdleRounds++
		}
		record.WorkKey = fingerprint
		if record.IdleRounds == 2 {
			record.request("连续两轮只有活动没有新成果，核对同单产出和可替代方案", now)
		}
		return true
	})
	if err != nil {
		slog.Warn("goal progress not saved", "board", h.Board, "error", err)
	}
}

func followWorkActive(e *Engine, items []teamTaskBoardItem, roots map[int]teamTaskBoardItem, rootID int) bool {
	if e == nil {
		return false
	}
	for _, row := range items {
		if row.WS == "" || row.Paused != "" {
			continue
		}
		if row.ID != rootID {
			if root, ok := roots[row.ID]; !ok || root.ID != rootID {
				continue
			}
		}
		if e.watchBusy(row.WS) || watchSessionBusy(e, row.WS) || e.watchBackgroundRun(row.WS) != "" {
			return true
		}
	}
	return false
}
