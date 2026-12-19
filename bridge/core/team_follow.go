package core

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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
	goalEscalateDesc   = "目标升级 #"
)

// followNow is the clock for goal events (tests replay an incident on a fixed timeline).
var followNow = time.Now

type followRecord struct {
	StepKey, WorkKey                                            string
	IdleRounds                                                  int
	Snapshots                                                   map[int]string
	Owner, Version, Snapshot, Pending, EscalationID, LastNotice string
	Reason, Result, Failure, Risk, Decision                     string
	Plan, Actor                                                 string
	Due, Checked, LastProgress, Started, BusySince              time.Time
	Attempts, Failures                                          int
	Paused, Escalated                                           bool
	Promises                                                    []followPromiseRecord
	Seen                                                        []string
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

func (book followBook) bind(item teamTaskBoardItem, fallback string, now time.Time) *followRecord {
	record := book[item.ID]
	if record == nil {
		record = &followRecord{Owner: firstNonEmpty(item.GoalOwner, item.Dispatcher, fallback), LastProgress: now}
		book[item.ID] = record
	}
	version := followVersionOf(item)
	if record.Version != version {
		wasPaused := record.Paused
		pending := record.Pending != ""
		record.Pending = ""
		if record.Version != "" && (wasPaused || pending || item.GoalOwner != "" && item.GoalOwner != record.Owner) {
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
	item, ok := followMatch(items, teamChatKey(chat), text, board)
	if !ok {
		return internal
	}
	quiet := internal
	err := followTransaction(e.team.dir, func(book followBook) bool {
		record := book.bind(item, e.name, now)
		if internal && (record.Pending != job.ID || record.Version != job.FollowVersion) {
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
		responsible := internal || record.Owner == e.name || item.WS == chat
		record.observe(evidence, e.name, now, responsible)
		if record.Paused {
			return true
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
			notice := followKey(evidence.Result, evidence.Risk, evidence.Failure, evidence.Decision)
			if notice != record.LastNotice && (evidence.Result != "" || evidence.Decision != "" || evidence.Failure != "" || strings.HasPrefix(evidence.Risk, "风险")) {
				record.LastNotice, quiet = notice, false
			}
		}
		return true
	})
	if err != nil {
		slog.Warn("goal event not saved", "board", item.ID, "error", err)
		return internal
	}
	return quiet
}

func (record *followRecord) dueNow(item teamTaskBoardItem, now time.Time) bool {
	if record.Paused || item.ReleaseHold != nil {
		return false
	}
	if record.Pending != "" {
		if now.Before(record.Checked.Add(10 * time.Minute)) {
			return false
		}
		record.Pending = ""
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

func queueFollow(e *Engine, item teamTaskBoardItem, record *followRecord, now time.Time) bool {
	chat := firstNonEmpty(item.Chat, item.SK)
	platform, _, ok := strings.Cut(chat, ":")
	if !ok {
		return false
	}
	target := e.watchTarget(chat, record.Owner)
	if record.Attempts >= 2 || record.Failures >= 2 || target == nil || target.IsPaused() || !target.quotaCoolingFor(target.admissionQuotaScope(target.agent, chat)).IsZero() {
		target = e.reportLead(platform)
		if target == nil || target.name == record.Owner || target.IsPaused() || !target.quotaCoolingFor(target.admissionQuotaScope(target.agent, chat)).IsZero() {
			for _, candidate := range e.watchEngines() {
				if candidate.name != record.Owner && candidate.timerScheduler != nil && candidate.lookupReadyPlatform(platform) != nil && !candidate.IsPaused() && candidate.quotaCoolingFor(candidate.admissionQuotaScope(candidate.agent, chat)).IsZero() && !candidate.isChatDenied(chat, nil) {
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
		err = followTransaction(e.team.dir, func(book followBook) bool {
			record := book[board]
			if record == nil || record.EscalationID != job.ID {
				return false
			}
			if !record.Started.IsZero() {
				return false // already delivered once
			}
			valid = !blocked && !record.Paused && record.Escalated && record.Version == job.FollowVersion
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
	if !ok || followVersionOf(root) != job.FollowVersion || protectedGoal(&root) && goalBlocked(&root) {
		return true
	}
	valid := false
	err = followTransaction(e.team.dir, func(book followBook) bool {
		record := book[root.ID]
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
		for id, record := range book {
			item, ok := roots[id]
			if !ok || item.ID != id || blocked[id] || protectedGoal(&item) && goalBlocked(&item) {
				continue
			}
			before := *record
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
					if !queueFollow(e, item, record, now) {
						record.Due = now.Add(time.Minute)
						slog.Warn("goal review has no available recipient", "board", id)
					}
				}
			case record.escalateNow():
				if !queueEscalation(e, item, record, now) {
					slog.Error("goal escalation has no available recipient", "board", id, "owner", record.Owner)
				}
			}
			if before.Pending != record.Pending || before.Due != record.Due || before.BusySince != record.BusySince || before.Escalated != record.Escalated || before.EscalationID != record.EscalationID {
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
		if receipt, err := readGoalReceipt(e.team.dir, item.ID); err == nil && receipt != nil && receipt.matches(&item) && receipt.Result == "stage" {
			record.Reason = fmt.Sprintf("本阶段通过，按原目标补齐 %q", receipt.Remaining)
		}
		queued = queueFollow(e, item, record, now)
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
		if root, ok := roots[row.ID]; !ok || root.ID != rootID {
			continue
		}
		if e.watchBusy(row.WS) || watchSessionBusy(e, row.WS) || e.watchBackgroundRun(row.WS) != "" {
			return true
		}
	}
	return false
}
