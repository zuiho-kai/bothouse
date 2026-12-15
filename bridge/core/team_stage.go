package core

import (
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

const stageQuietAfter = 20 * time.Minute

var stageRules = []struct {
	pattern *regexp.Regexp
	stage   MsgKey
}{
	{regexp.MustCompile(`(?:等待|需要|缺少|尚需|卡在)(?:外部|用户|管理员)?(?:登录|授权|权限)|(?:登录|授权)(?:失败|过期)`), MsgStageAuthorization},
	{regexp.MustCompile(`(?:编译|构建)失败`), MsgStageBuildFailed},
	{regexp.MustCompile(`(?:测试|验证)失败`), MsgStageCheckFailed},
	{regexp.MustCompile(`连接失败|暂时连不上`), MsgStageConnection},
	{regexp.MustCompile(`(?:已(?:经)?合(?:入|并|进|到| PR)|合并已完成|合并成功)`), MsgStageMerged},
	{regexp.MustCompile(`新版(?:本)?已(?:经)?(?:接管|生效|启用)|(?:本机|本地|安装|装机|部署)(?:已(?:经)?)?(?:安装)?生效|已(?:经)?在本机生效`), MsgStageEffective},
	{regexp.MustCompile(`已(?:经)?(?:安装|装好|装到本机)|安装(?:已)?完成`), MsgStageInstalled},
	{regexp.MustCompile(`(?:回归(?:测试|检查)?|隔离测试)(?:已)?(?:全(?:部)?|均|都)?通过`), MsgStageRegression},
	{regexp.MustCompile(`(?:独立|非作者)(?:隔离)?(?:实测|走查|验证)(?:已)?(?:全部|均)?通过`), MsgStageIndependentPass},
	{regexp.MustCompile(`(?:实测|实际入口走查)(?:已)?(?:全部|均)?通过`), MsgStageVerified},
	{regexp.MustCompile(`已恢复(?:处理|运行|连接|正常)|(?:连接|授权|服务)已恢复`), MsgStageResumed},
	{regexp.MustCompile(`(?:初稿|草稿|对比稿)(?:已(?:经)?)?(?:保存|交付|写完|写好|完成|生成)|已(?:写好|交付|生成)(?:初稿|草稿|对比稿)`), MsgStageDraft},
	{regexp.MustCompile(`已(?:经)?(?:查完|整理完|汇总完|收齐)(?:了)?(?:清单|样本|资料|材料|数据|证据)|(?:清单|样本|资料|材料|数据|证据)已(?:经)?(?:查完|整理完|汇总完|收齐)`), MsgStagePrepared},
	{regexp.MustCompile(`(?:问题|故障|异常)已(?:经)?复现|已(?:经)?复现(?:了)?(?:问题|故障|异常)`), MsgStageReproduced},
	{regexp.MustCompile(`(?:新旧版本|改前改后|前后结果)(?:的)?(?:对比|对照)已完成|已完成(?:了)?(?:新旧版本|改前改后|前后结果)(?:的)?(?:对比|对照)`), MsgStageCompared},
}

var uncertainStage = regexp.MustCompile(`不会|尚未|没有|还没|未能|并非|不是|如果|假如|计划|预计|准备|等到|能否|是否|[?？]|^(?:在做：|Bash |Read |Exec |\[report\]|\[ask\])`)

type stageFact struct {
	Stage MsgKey `json:"stage"`
	Count int    `json:"count,omitempty"`
}

var stageCount = regexp.MustCompile(`(?:^|[^0-9/])([1-9][0-9]{0,5})项(?:隔离)?(?:回归(?:测试|检查)?|测试|用例|检查)(?:已)?(?:全(?:部)?|均|都)?通过`)
var stageNonFact = regexp.MustCompile(`(?:通过|生效|合入|合并)(?:之后|后|前|时|才|的话)|(?:待确认|将要|即将|等到|确认是否|并未|还未|尚不|未曾|未确认|要是|假设|打算|预期|争取|希望|仅当|不能算|不代表)`)
var stageInternal = regexp.MustCompile(`^(?:Bash\b|Read\b|Exec\b|Tool\b|Shell\b|Command\b|⏰|在做：|推了分支|后台在跑|\[report\]|\[ask\]|示例|原话|引用|>|＞)`)

func workspaceFacts(text string) []stageFact {
	text = followQuoted.ReplaceAllString(StripCode(text), " ")
	if stageInternal.MatchString(firstPlainLine(text)) {
		return nil
	}
	var facts []stageFact
	for _, part := range strings.FieldsFunc(text, func(ch rune) bool { return strings.ContainsRune("。；！\n", ch) }) {
		part = strings.TrimSpace(part)
		if followSkip.MatchString(part) || stageInternal.MatchString(part) {
			continue
		}
		for _, clause := range strings.FieldsFunc(part, func(ch rune) bool { return ch == '，' || ch == ',' }) {
			clause = strings.Join(strings.Fields(clause), "")
			if uncertainStage.MatchString(clause) || stageNonFact.MatchString(clause) || strings.Contains(clause, "之前") || strings.Contains(clause, "此前") || strings.Contains(clause, "曾经") {
				continue
			}
			count := 0
			if match := stageCount.FindStringSubmatch(clause); match != nil {
				count, _ = strconv.Atoi(match[1])
				facts = append(facts, stageFact{MsgStageCounted, count})
			}
			for _, rule := range stageRules {
				if !rule.pattern.MatchString(clause) || rule.stage != MsgStageResumed && stageRetry.MatchString(part) || rule.stage == MsgStageRegression && count != 0 {
					continue
				}
				if rule.stage == MsgStageInstalled && strings.Contains(clause, "生效") || rule.stage == MsgStageVerified && (strings.Contains(clause, "独立") || strings.Contains(clause, "非作者")) {
					continue
				}
				facts = append(facts, stageFact{Stage: rule.stage})
			}
		}
	}
	return facts
}

func workspaceStage(text string) MsgKey {
	if facts := workspaceFacts(text); len(facts) != 0 {
		return facts[0].Stage
	}
	return ""
}

var stageRetry = regexp.MustCompile(`重试|此前|之前|上次|上轮|旧提醒|曾经|已恢复|已解决|已排除|已修复|已绕过`)
var missingSection = regexp.MustCompile(`还缺\s*[:：]`)
var signInReturn = regexp.MustCompile(`(?:授权|登录)(?:完成|成功)?后?(?:返回|回跳|回调)|(?:授权|登录)后[^。；\n]{0,12}继续`)
var wrongDestination = regexp.MustCompile(`跳错|跳转(?:错误|异常|不对|到错误)|进入了?错误(?:的)?页面|打开了?错误(?:的)?页面|页面不对`)
var missingProgress = regexp.MustCompile(`(?:进度|进展|通知|汇报|回报)[^。；\n]{0,24}(?:空话|不具体|变化的事实|做到哪|实质进展|重复同一句)|(?:具体|实质|有变化)的?(?:进展|进度)|看不出[^。；\n]{0,12}做到哪`)

func reworkStage(verdict string) MsgKey {
	beforeNext, next, _ := strings.Cut(verdict, "下一棒")
	marker := missingSection.FindStringIndex(beforeNext)
	if marker == nil {
		return MsgStageRework
	}
	missing := beforeNext[marker[1]:]
	independent := strings.Contains(missing, "非作者") || strings.Contains(missing, "独立验收")
	switch {
	case signInReturn.MatchString(missing):
		sending := strings.Contains(missing, "继续发送") || strings.Contains(next, "继续发送")
		if independent {
			if sending {
				return MsgStageIndependentSend
			}
			return MsgStageIndependentSignIn
		}
		if sending {
			return MsgStageSignInSend
		}
		return MsgStageSignIn
	case wrongDestination.MatchString(missing) && strings.Contains(missing, "草稿"):
		return MsgStageDraftNavigation
	case wrongDestination.MatchString(missing):
		return MsgStageNavigation
	case missingProgress.MatchString(missing):
		return MsgStageProgressDetail
	case independent:
		return MsgStageIndependent
	case strings.Contains(missing, "对照"), strings.Contains(missing, "对比"):
		return MsgStageCompare
	case strings.Contains(missing, "实测"), strings.Contains(missing, "复验"), strings.Contains(missing, "复走"), strings.Contains(missing, "验证"), strings.Contains(missing, "走查"):
		return MsgStageRecheck
	}
	return MsgStageRework
}

type stageEvent struct {
	engine                   *Engine
	platform                 Platform
	board                    int
	stage                    MsgKey
	workspace, claim, report string
}

type stageGroup struct{ dir, chat string }

var stageQueue = struct {
	sync.Mutex
	groups map[stageGroup]map[int]stageEvent
}{groups: make(map[stageGroup]map[int]stageEvent)}

func queueWorkspaceStage(e *Engine, platform Platform, workspace string, handoff TeamHandoff, stage MsgKey) {
	if platform == nil || handoff.Board <= 0 || handoff.At.IsZero() || !teamHandoffOpen(handoff) {
		return
	}
	event := stageEvent{engine: e, platform: platform, board: handoff.Board, stage: stage, workspace: workspace, claim: teamHandoffID(handoff)}
	event.queue(handoff.Chat)
}

func queueReportStage(e *Engine, report *pendingReport, stage MsgKey) {
	if report.Authorization != nil || report.Board <= 0 || !e.progressOn.Load() {
		return
	}
	if stage == MsgStageReview {
		if report.Batch || report.Failed {
			return
		}
		if report.Waiting {
			stage = MsgStageBlocked
			if why, _, ok := team.WaitExternalOf(report.Body); ok && strings.Contains(why, "授权") {
				stage = MsgStageAuthorization
			}
		}
	}
	platform := e.lookupReadyPlatform(report.Platform)
	if platform == nil {
		slog.Warn("stage: platform unavailable", "board", report.Board)
		return
	}
	event := stageEvent{engine: e, platform: platform, board: report.Board, stage: stage, report: report.Key, claim: report.CreatedAt.String()}
	event.queue(report.Platform + ":" + report.Chat)
}

func (event stageEvent) queue(chat string) {
	if !event.engine.progressOn.Load() || chat == "" || event.engine.dataDir == "" || !strings.HasPrefix(chat, event.platform.Name()+":") {
		return
	}
	group := stageGroup{event.engine.dataDir, chat}
	stageQueue.Lock()
	defer stageQueue.Unlock()
	batch := stageQueue.groups[group]
	if batch == nil {
		batch = make(map[int]stageEvent)
		stageQueue.groups[group] = batch
		time.AfterFunc(5*time.Second, func() { flushStages(group) })
	}
	if prev, exists := batch[event.board]; exists && (event.stage == MsgStageQuiet || prev.report != "" && event.report == "") {
		return
	}
	batch[event.board] = event
}

func (event stageEvent) current(chat string) bool {
	engine := event.engine
	if engine.ctx.Err() != nil || !engine.progressOn.Load() || engine.isChatDenied(chat, nil) {
		return false
	}
	state, ok, err := engine.TeamTask(event.board)
	if err != nil || !ok || state.State == TeamTaskClosed || state.Chat != "" && state.Chat != chat {
		return false
	}
	if event.report == "" {
		return teamTaskInWork(state.State) && state.WS == event.workspace && engine.workspaceHandoffID(event.workspace) == event.claim
	}
	engine.teamExit.mu.Lock()
	defer engine.teamExit.mu.Unlock()
	record := engine.loadReportsLocked()[event.report]
	if record == nil || !record.Held || record.CreatedAt.String() != event.claim {
		return false
	}
	if record.Rejected {
		return event.stage == reworkStage(record.Verdict)
	}
	if record.delivered() || record.sending || record.Exception != "" || state.State != TeamTaskReturned && !(record.Waiting && state.State == TeamTaskPaused) {
		return false
	}
	_, decided := taskVerdictSince(engine.dataDir, event.board, record.CreatedAt)
	return !decided
}

func flushStages(group stageGroup) {
	stageQueue.Lock()
	batch := stageQueue.groups[group]
	delete(stageQueue.groups, group)
	stageQueue.Unlock()
	boards := make([]int, 0, len(batch))
	for board := range batch {
		boards = append(boards, board)
	}
	sort.Ints(boards)
	var lines []string
	var sent []stageEvent
	quiet := make(map[int]TeamHandoff)
	for _, board := range boards {
		event := batch[board]
		engine := event.engine
		item := engine.boardItemByID(board)
		owner, err := engine.taskOwnerChat(item)
		if err != nil || owner != group.chat || item.Probe || item.DoneAt != "" || !event.current(owner) {
			continue
		}
		if event.stage == MsgStageQuiet {
			handoff, found := engine.workspaceHandoffByID(event.workspace, event.claim)
			if !found || handoff.QuietSent || postedWithin(engine, "stage:last", board, owner, stageQuietAfter) {
				continue
			}
			quiet[board] = handoff
		} else if postedWithin(engine, "stage:"+owner, board, event.claim+string(event.stage), exitHeadlineDedup) {
			continue
		}
		name := fmt.Sprintf("#%d", board)
		if short := firstPlainLine(item.Short); short != "" && !followPrivate.MatchString(short) {
			name = quietText(truncateRunes(short, 28))
		}
		lines = append(lines, fmt.Sprintf("【%s】%s", name, engine.i18n.T(event.stage)))
		sent = append(sent, event)
	}
	if len(sent) == 0 {
		return
	}
	sender := sent[0]
	if why := sender.engine.holdProgress(group.chat); why != "" {
		slog.Info("stage: held", "chat", group.chat, "why", why)
		return
	}
	if err := newHandoffWatch(sender.engine).send(sender.platform, group.chat, strings.Join(lines, "\n")); err != nil {
		slog.Warn("stage: delivery failed", "chat", group.chat, "error", err)
		return
	}
	for _, event := range sent {
		if handoff, ok := quiet[event.board]; ok {
			watch := newHandoffWatch(event.engine)
			if _, err := watch.updateHandoff(event.workspace, handoff, func(current *TeamHandoff) { current.QuietSent = true }); err != nil {
				slog.Warn("stage: quiet receipt not saved", "board", event.board, "error", err)
			}
		}
		event.engine.exitMarkPosted("stage:"+group.chat, event.board, event.claim+string(event.stage))
		event.engine.exitMarkPosted("stage:last", event.board, group.chat)
		slog.Info("stage: delivered", "chat", group.chat, "board", event.board, "stage", event.stage, "batch", len(sent))
	}
}
