package core

import (
	"fmt"
	"log/slog"
	"regexp"
	"slices"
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
	{regexp.MustCompile(`已恢复(?:处理|运行|连接|正常)|(?:连接|授权|服务|后台)已恢复`), MsgStageResumed},
	{regexp.MustCompile(`(?:初稿|草稿|对比稿)(?:已(?:经)?)?(?:保存|交付|写完|写好|完成|生成)|已(?:写好|交付|生成)(?:初稿|草稿|对比稿)`), MsgStageDraft},
	{regexp.MustCompile(`已(?:经)?(?:查完|整理完|汇总完|收齐)(?:了)?(?:清单|样本|资料|材料|数据|证据)|(?:清单|样本|资料|材料|数据|证据)已(?:经)?(?:查完|整理完|汇总完|收齐)`), MsgStagePrepared},
	{regexp.MustCompile(`(?:问题|故障|异常)已(?:经)?复现|已(?:经)?复现(?:了)?(?:问题|故障|异常)`), MsgStageReproduced},
	{regexp.MustCompile(`(?:新旧版本|改前改后|前后结果)(?:的)?(?:对比|对照)已完成|已完成(?:了)?(?:新旧版本|改前改后|前后结果)(?:的)?(?:对比|对照)`), MsgStageCompared},
}

var uncertainStage = regexp.MustCompile(`不会|尚未|没有|还没|未能|并非|不是|如果|假如|计划|预计|准备|等到|能否|是否|[?？]|^(?:在做：|Bash |Read |Exec |\[report\]|\[ask\])`)

type stageFact struct {
	Stage MsgKey `json:"stage"`
	Count int    `json:"count,omitempty"`
	// Text is the public-safe original result sentence that established this fact; it comes
	// from the same workspace progress line workspaceFacts already classifies, never from a
	// later inference or from a quote/code-stripped fragment.
	Text string `json:"text,omitempty"`
}

var stageCount = regexp.MustCompile(`(?:^|[^0-9/])([1-9][0-9]{0,5})项(?:隔离)?(?:回归(?:测试|检查)?|测试|用例|检查)(?:已)?(?:全(?:部)?|均|都)?通过`)
var stageNonFact = regexp.MustCompile(`(?:通过|生效|合入|合并)(?:之后|后|前|时|才|的话)|(?:待确认|将要|即将|等到|确认是否|并未|还未|尚不|未曾|未确认|要是|假设|打算|预期|争取|希望|仅当|不能算|不代表)`)

const stageInternalPrefix = `Bash\b|Read\b|Exec\b|Tool\b|Shell\b|Command\b|⏰|在做[:：]|推了分支|后台在跑|\[report\]|\[ask\]|示例|原话|引用|>|＞`

var stageInternal = regexp.MustCompile(`^(?:` + stageInternalPrefix + `)`)

// stageInlineInternal locates the start of an internal/quote/attribution/example span anywhere
// on a workspace progress line, reusing stageInternalPrefix so line-start, sentence-level, and
// inline detection share one source of truth.
var stageInlineInternal = regexp.MustCompile(
	`(?:原话|引用|示例|例如|比如)\s*[:：]` +
		`|(?:^|[\s。；！;!,，.:：()（）])(?:` + stageInternalPrefix + `|(?:用户|真人|对方|客户|老板|他|她|你)?原话|(?:用户|真人|对方|客户|老板|他|她|你)说|例如|比如|请你)`,
)

// blankPreservingNewlines blanks a quote/code span without changing the line structure, so a
// classified line can still be paired with the original line that may be repeated publicly.
func blankPreservingNewlines(text string) string {
	var out strings.Builder
	for _, r := range text {
		if r == '\n' || r == '\r' {
			out.WriteRune(r)
		} else {
			out.WriteByte(' ')
		}
	}
	return out.String()
}

// stripCodePreservingNewlines is StripCode with the same parsing, but blanked code keeps its
// newlines instead of collapsing or shifting the surrounding lines.
func stripCodePreservingNewlines(text string) string {
	if !strings.Contains(text, "`") {
		return text
	}
	var out strings.Builder
	start := 0
	for i := 0; i < len(text); {
		if text[i] != '`' {
			i++
			continue
		}
		n := backtickRun(text, i)
		end := closingBackticks(text, i+n, n)
		if end < 0 {
			i += n
			continue
		}
		out.WriteString(text[start:i])
		out.WriteString(blankPreservingNewlines(text[i : end+n]))
		i = end + n
		start = i
	}
	out.WriteString(text[start:])
	return out.String()
}

type stageSentence struct {
	scan, orig string
}

func isASCIIListNumber(runes []rune) bool {
	trimmed := strings.TrimSpace(string(runes))
	if trimmed == "" {
		return false
	}
	for _, r := range trimmed {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// splitStageSentences splits a scanned line and its original line in lockstep at
// top-level sentence terminators (outside quotes/code that blankPreservingNewlines
// already replaced rune-for-rune with spaces).
func splitStageSentences(scanLine, origLine string) []stageSentence {
	scanRunes := []rune(scanLine)
	origRunes := []rune(origLine)
	if len(scanRunes) != len(origRunes) {
		return nil
	}
	var out []stageSentence
	start := 0
	for i, r := range scanRunes {
		isPeriodEnd := r == '.' &&
			(i+1 == len(scanRunes) || scanRunes[i+1] == ' ' || scanRunes[i+1] == '\t') &&
			!isASCIIListNumber(scanRunes[start:i])
		if !strings.ContainsRune("。；！;!", r) && !isPeriodEnd {
			continue
		}
		out = append(out, stageSentence{
			scan: strings.TrimSpace(string(scanRunes[start:i])),
			orig: strings.TrimSpace(string(origRunes[start : i+1])),
		})
		start = i + 1
	}
	if start < len(scanRunes) {
		out = append(out, stageSentence{
			scan: strings.TrimSpace(string(scanRunes[start:])),
			orig: strings.TrimSpace(string(origRunes[start:])),
		})
	}
	return out
}

func workspaceFacts(text string) []stageFact {
	scan := followQuoted.ReplaceAllStringFunc(stripCodePreservingNewlines(text), blankPreservingNewlines)
	if stageInternal.MatchString(firstPlainLine(scan)) {
		return nil
	}
	originalLines := strings.Split(text, "\n")
	var facts []stageFact
	for index, rawLine := range strings.Split(scan, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || stageInternal.MatchString(line) {
			continue
		}
		factScan := rawLine
		hadInternal := false
		if loc := stageInlineInternal.FindStringIndex(rawLine); loc != nil {
			factScan = rawLine[:loc[0]]
			hadInternal = true
		}
		if !hadInternal {
			for _, sentence := range splitStageSentences(rawLine, originalLines[index]) {
				if sentence.scan == "" && sentence.orig != "" {
					hadInternal = true
					break
				}
			}
		}
		result := ""
		if !hadInternal {
			result = publicResultText(originalLines[index])
		}
		for _, sentence := range splitStageSentences(factScan, factScan) {
			part := sentence.scan
			if part == "" || followSkip.MatchString(part) || stageInternal.MatchString(part) {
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
					stage := MsgStageCounted
					if strings.Contains(match[0], "隔离回归") {
						stage = MsgStageIsolated
					}
					facts = append(facts, stageFact{Stage: stage, Count: count, Text: result})
				}
				for _, rule := range stageRules {
					if !rule.pattern.MatchString(clause) || rule.stage != MsgStageResumed && stageRetry.MatchString(part) || rule.stage == MsgStageRegression && count != 0 {
						continue
					}
					if rule.stage == MsgStageInstalled && strings.Contains(clause, "生效") || rule.stage == MsgStageVerified && (strings.Contains(clause, "独立") || strings.Contains(clause, "非作者")) {
						continue
					}
					facts = append(facts, stageFact{Stage: rule.stage, Text: result})
				}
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
var stageSensitiveURL = regexp.MustCompile(`(?i)https?://[^\s<>()]+`)
var stageSensitiveEmail = regexp.MustCompile(`(?i)\b[\w.+-]+@[\w.-]+\.[a-z]{2,}\b`)
var stageSensitiveToken = regexp.MustCompile(`(?i)\b(?:sk-|ghp_|github_pat_)[a-z0-9_-]{8,}\b`)
var stageSensitiveRandom = regexp.MustCompile(`\b[a-zA-Z0-9_-]{40,}\b`)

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
	// reportResult is the public-safe original first result sentence of the pending report's
	// existing Headline summary, captured when the report is queued.
	reportResult string
	facts        []stageFact
	retried      bool
	sentKey      string
	sentParts    int
	frozenLine   string
	frozenFacts  []stageFact
}

type stageGroup struct{ dir, chat string }

var stageQueue = struct {
	sync.Mutex
	groups  map[stageGroup]map[int]stageEvent
	sending map[stageGroup]bool
}{groups: make(map[stageGroup]map[int]stageEvent), sending: make(map[stageGroup]bool)}

func queueReportStage(e *Engine, report *pendingReport, stage MsgKey) {
	initialReview := stage == MsgStageReview
	if report.Authorization != nil || report.Board <= 0 || !e.progressOn.Load() {
		return
	}
	// A held report is an internal lead-acceptance exchange.  The workspace and
	// task records keep that exchange, but the user's chat should only hear about
	// a real external blocker.  In particular, do not turn "submitted", "sent
	// back", or "needs another check" into public progress notices.
	if report != nil && !report.Waiting {
		return
	}
	if stage == MsgStageReview {
		if report.Batch || report.Failed {
			return
		}
		if report.Waiting {
			stage = MsgStageBlocked
			if why, _, ok := team.WaitExternalOf(report.Body); ok && workspaceStage(why) == MsgStageAuthorization {
				stage = MsgStageAuthorization
			}
		}
	}
	if report != nil && stage != MsgStageBlocked && stage != MsgStageAuthorization {
		return
	}
	platform := e.lookupReadyPlatform(report.Platform)
	if platform == nil {
		slog.Warn("stage: platform unavailable", "board", report.Board)
		return
	}
	event := stageEvent{engine: e, platform: platform, board: report.Board, stage: stage, report: report.Key, claim: report.CreatedAt.String()}
	if initialReview {
		event.reportResult = reportResultText(report)
	}
	event.queue(report.Platform + ":" + report.Chat)
}

func (event stageEvent) sameIdentity(other stageEvent) bool {
	return event.workspace == other.workspace &&
		event.claim == other.claim &&
		event.report == other.report &&
		event.stage == other.stage
}

func (event stageEvent) queue(chat string) {
	event.enqueue(chat, false)
}

func (event stageEvent) requeue(chat string) {
	event.enqueue(chat, true)
}

func (event stageEvent) enqueue(chat string, retry bool) {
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
	if prev, exists := batch[event.board]; exists {
		if prev.report != "" && event.report == "" {
			return
		}
		if retry && !event.sameIdentity(prev) {
			return
		}
		if event.sameIdentity(prev) {
			if retry && event.sentParts == 0 && prev.sentParts == 0 {
				prev.retried = prev.retried || event.retried
				batch[event.board] = prev
				return
			}
			if event.sentParts == 0 && prev.sentParts > 0 {
				event.sentKey = prev.sentKey
				event.sentParts = prev.sentParts
				event.frozenLine = prev.frozenLine
				event.frozenFacts = slices.Clone(prev.frozenFacts)
				event.retried = event.retried || prev.retried
			}
		}
	}
	batch[event.board] = event
}

func (event stageEvent) current(chat string) bool {
	engine := event.engine
	if engine.ctx.Err() != nil || !engine.progressOn.Load() || engine.isChatDenied(chat, nil) {
		return false
	}
	state, ok, err := engine.TeamTask(event.board)
	if err != nil {
		slog.Error("stage: cannot read task state", "board", event.board, "error", err)
	}
	if err != nil || !ok || state.State == TeamTaskClosed || state.Chat != "" && state.Chat != chat {
		return false
	}
	if event.report == "" {
		claims := engine.workspaceOpenHandoffs(event.workspace)
		return teamTaskInWork(state.State) && state.WS == event.workspace && len(claims) == 1 && claims[0].Board == event.board && claims[0].Chat == chat && !claims[0].Idle.Returned && teamHandoffID(claims[0]) == event.claim
	}
	engine.teamExit.mu.Lock()
	record := engine.loadReportsLocked()[event.report]
	if record == nil || !record.Held || record.CreatedAt.String() != event.claim {
		engine.teamExit.mu.Unlock()
		return false
	}
	if record.Rejected {
		verdict := record.Verdict
		engine.teamExit.mu.Unlock()
		return event.stage == reworkStage(verdict)
	}
	if record.delivered() || record.sending || record.Exception != "" || state.State != TeamTaskReturned && !(record.Waiting && state.State == TeamTaskPaused) {
		engine.teamExit.mu.Unlock()
		return false
	}
	cp := *record
	engine.teamExit.mu.Unlock()
	v, decided := taskVerdictSince(engine.dataDir, event.board, cp.CreatedAt)
	return !decided || !taskVerdictCoversReport(append([]*Engine{engine}, engine.watchEngines()...), v, &cp)
}

func flushStages(group stageGroup) {
	stageQueue.Lock()
	if stageQueue.sending[group] {
		stageQueue.Unlock()
		return
	}
	stageQueue.sending[group] = true
	defer func() {
		stageQueue.Lock()
		delete(stageQueue.sending, group)
		if len(stageQueue.groups[group]) != 0 {
			time.AfterFunc(5*time.Second, func() { flushStages(group) })
		}
		stageQueue.Unlock()
	}()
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
	var keys []string
	for _, board := range boards {
		event := batch[board]
		engine := event.engine
		items, err := readTeamTaskBoardStrict(taskBoardDir(engine))
		if err != nil {
			slog.Error("stage: original board unreadable", "board", board, "error", err)
			continue
		}
		var item *teamTaskBoardItem
		for index := range items {
			if items[index].ID == board {
				item = &items[index]
				break
			}
		}
		owner, err := engine.taskOwnerChat(item)
		if err != nil {
			slog.Warn("stage: cannot resolve original chat", "board", board, "error", err)
			continue
		}
		if owner != group.chat || item.Probe || item.DoneAt != "" || followBlocked(items)[board] || !event.current(owner) {
			continue
		}
		if hasMilestoneCard(taskBoardDir(engine), goalOfStepIn(items, board), owner) {
			if event.report == "" {
				if handoff, found := engine.workspaceHandoffByID(event.workspace, event.claim); found && handoff.Chat == owner && handoff.Stages != nil {
					event.facts = slices.Clone(handoff.Stages.Pending)
					event.settle(handoff, false)
				}
			} else {
				engine.exitMarkPosted("stage:"+owner, board, event.claim+string(event.stage))
			}
			continue
		}
		if event.sentParts > 0 && event.frozenLine != "" {
			event.facts = slices.Clone(event.frozenFacts)
			lines = append(lines, event.frozenLine)
			keys = append(keys, event.sentKey)
			sent = append(sent, event)
			continue
		}
		var text string
		if event.report == "" {
			handoff, found := engine.workspaceHandoffByID(event.workspace, event.claim)
			if !found || handoff.Stages == nil || len(handoff.Stages.Pending) == 0 {
				continue
			}
			event.facts = slices.Clone(handoff.Stages.Pending)
			if event.facts[0].quiet() && !event.blocked(handoff) {
				event.settle(handoff, false)
				continue
			}
			text = handoff.Stages.message(engine)
		} else if postedWithin(engine, "stage:"+owner, board, event.claim+string(event.stage), exitHeadlineDedup) {
			continue
		} else {
			if event.stage == MsgStageBlocked || event.stage == MsgStageAuthorization {
				engine.teamExit.mu.Lock()
				record := engine.loadReportsLocked()[event.report]
				if record != nil && record.Waiting {
					text = waitingReportStageText(engine, record)
				}
				engine.teamExit.mu.Unlock()
			}
			if text == "" {
				text = engine.i18n.T(event.stage)
			}
			if event.reportResult != "" {
				text = joinResultPieces([]string{engine.i18n.Tf(MsgStageReportSays, resultSentence(event.reportResult)), text})
			}
		}
		text = team.SanitizeUserVisibleText(text)
		name := fmt.Sprintf("#%d", board)
		if short := firstPlainLine(item.Short); short != "" {
			seenShort := foldStageText(short)
			if !followPrivate.MatchString(seenShort) && !hasStageCredential(seenShort) && !stageInternal.MatchString(seenShort) && !strings.ContainsAny(seenShort, "`/$@\\") {
				name = quietText(truncateRunes(short, 28))
			}
		}
		lines = append(lines, fmt.Sprintf("【%s】%s", name, text))
		keys = append(keys, followKey(board, event.claim, event.stage, event.facts))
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
	chunks := packStageChunks(sender.platform, lines, keys, sent)
	for chunkIdx, chunk := range chunks {
		batchKey := "stage:" + followKey(group.chat, chunk.keys)
		startPart := 0
		if len(chunk.events) == 1 && chunk.events[0].sentParts > 0 && chunk.events[0].sentKey != "" {
			batchKey = chunk.events[0].sentKey
			startPart = chunk.events[0].sentParts
		}
		deliveredParts, err := chunk.events[0].deliverParts(group.chat, batchKey, strings.Join(chunk.lines, "\n"), startPart)
		if err != nil {
			slog.Warn("stage: delivery failed", "chat", group.chat, "error", err)
			for i := chunkIdx; i < len(chunks); i++ {
				for _, event := range chunks[i].events {
					if i == chunkIdx {
						if len(chunks[i].events) == 1 && deliveredParts > 0 {
							event.sentKey = batchKey
							event.sentParts = deliveredParts
							event.frozenLine = chunks[i].lines[0]
							event.frozenFacts = slices.Clone(event.facts)
						}
						if !event.retried {
							event.retried = true
							event.requeue(group.chat)
						}
					} else {
						event.requeue(group.chat)
					}
				}
			}
			return
		}
		for _, event := range chunk.events {
			if event.report == "" {
				if handoff, found := event.engine.workspaceHandoffByID(event.workspace, event.claim); found && handoff.Chat == group.chat {
					if event.settle(handoff, true) {
						stageEvent{
							engine:    event.engine,
							platform:  event.platform,
							board:     event.board,
							workspace: event.workspace,
							claim:     event.claim,
						}.queue(group.chat)
					}
				} else {
					slog.Warn("stage: handoff unavailable for receipt", "board", event.board)
				}
			} else {
				event.engine.exitMarkPosted("stage:"+group.chat, event.board, event.claim+string(event.stage))
			}
			slog.Info("stage: delivered", "chat", group.chat, "board", event.board, "stage", event.stage, "facts", event.facts, "batch", len(chunk.events))
		}
	}
}

// waitingReportStageText gives the user the actual outside dependency instead of
// a generic "waiting" status.  Report bodies can contain private paths, URLs,
// or tool chatter, so only a short plain detail is allowed through.
func waitingReportStageText(e *Engine, report *pendingReport) string {
	if report == nil {
		return e.i18n.T(MsgStageBlocked)
	}
	why, _, ok := team.WaitExternalOf(report.Body)
	detail := ""
	if ok {
		detail = safeStageDetail(why)
	}
	if detail == "" {
		detail = safeStageDetail(reportResultText(report))
	}
	if detail == "" {
		return e.i18n.T(MsgStageBlocked)
	}
	switch e.i18n.CurrentLang() {
	case LangChinese:
		return fmt.Sprintf("卡在：%s。条件恢复后会继续处理，完成后再汇报。", detail)
	case LangTraditionalChinese:
		return fmt.Sprintf("卡在：%s。條件恢復後會繼續處理，完成後再回報。", detail)
	case LangJapanese:
		return fmt.Sprintf("現在は%sで止まっています。条件が戻れば処理を続け、終わったら報告します。", detail)
	case LangSpanish:
		return fmt.Sprintf("Bloqueado por %s. El trabajo continuará cuando se resuelva y se informará al terminar.", detail)
	default:
		return fmt.Sprintf("Blocked by %s. Work will continue when it clears, then I’ll report the result.", detail)
	}
}

func safeStageDetail(text string) string {
	text = strings.TrimSpace(followQuoted.ReplaceAllString(StripCode(text), " "))
	text = RedactDiagnosticSecrets(text)
	text = stageSensitiveURL.ReplaceAllString(text, "链接")
	text = stageSensitiveEmail.ReplaceAllString(text, "邮箱")
	text = stageSensitiveToken.ReplaceAllString(text, "***")
	text = stageSensitiveRandom.ReplaceAllString(text, "***")
	text = strings.Join(strings.Fields(text), " ")
	seen := foldStageText(text)
	if text == "" || strings.Trim(text, "*链接邮箱，,。；;:： ") == "" || stageInternal.MatchString(firstPlainLine(seen)) || hasStageCredential(seen) {
		return ""
	}
	return strings.Trim(text, "，,。；;:： ")
}
