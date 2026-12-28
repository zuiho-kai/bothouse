package core

import (
	"regexp"
	"strings"
)

// A task tier chooses a model, not an execution location. Only explicit
// execution requests should bypass the chat agent. Match the user's words
// before adding channel history or a tool-specific prompt.
var (
	workClause     = regexp.MustCompile(`[，,。；;！!\n]`)
	workDirective  = regexp.MustCompile(`(?i)^(?:(?:请|麻烦|你|帮我|给我|现在|直接|先|再|完整|快速|顺便|赶紧|也|然后|并|去|重新|please\b)\s*)*(?:修一下|修复|修好|改(?:一下|下|写|动)?代码|修改(?:一下)?(?:源码|代码|程序)|编译|跑(?:一下|下)?(?:单元|集成|回归)?测试|构建项目|部署到|合并\s*(?:pr|分支)|(?:fix|build|deploy|run tests)\b)`)
	workObject     = regexp.MustCompile(`(?:也?修一下|改代码|重新编译|跑测试|部署上线)(?:吧|一下)?$`)
	workSequence   = regexp.MustCompile(`(?:请|帮我|用|把|先|检查|排查|修|改).+(?:并|然后|再|之后|接着)(?:在.+?)?(?:修改|修复|编译|重启|验证|测试|部署|运行|提交|安装|检查)`)
	workNonRequest = regexp.MustCompile(`(?i)不要|不许|不用|(?:^|[^能])不能|无需|不准|(?:^|[，,。；;\s])别|先别|不(?:修|改|编译|部署|跑测试)|禁止|只查|只看|只读|只问|仅调查|暂缓|暂停|取消|停止|[「“"'『]|(?m)^\s*>|\x60|转述|原话|(?:他|她|对方|有人)(?:说|让|要求)|\b(?:don't|never|stop)\b`)
	workQuestion   = regexp.MustCompile(`(?i)为什么|如何|怎么|是否|要不要|能不能|什么情况|[吗么？?]|^(?:看看|查一下|分析|解释|比如|如果|建议)|^(?:编译|跑测试|部署|修复)(?:失败|报错|通过|成功|完成|方案|进度|结果|日志|时间|命令|器)|好了$|过了$|了$|\b(?:why|how|should|failed|status)\b`)
)

func explicitChatWork(text string) bool {
	text = localGateText(text)
	if workNonRequest.MatchString(text) || strings.HasPrefix(text, "/") {
		return false
	}
	for _, part := range workClause.Split(text, -1) {
		part = strings.TrimSpace(part)
		if !workQuestion.MatchString(part) && (workDirective.MatchString(part) || workObject.MatchString(part) || workSequence.MatchString(part)) {
			return true
		}
	}
	return false
}

func routeChatWork(e *Engine, p Platform, msg *Message, session *Session, key string) bool {
	if !msg.steersWork() || msg.MessageID == "" || msg.UserID == "" || msg.AutomatedNotice || msg.Recalled ||
		msg.AddressedElsewhere || msg.AddressedOther || msg.TaskForum != nil || msg.IsPermissionResponse ||
		msg.Reference != nil && msg.Reference.task != nil || msg.inputTurn != nil || msg.externalInput != nil ||
		msg.authorization != nil || msg.resumedFrom != "" || msg.freshRetried || msg.nativeCommand ||
		msg.timerJobID != "" || msg.cronJobID != "" || turnTriggerOf(msg) != TurnTriggerUser ||
		e.team == nil || !explicitChatWork(teamRequestText(msg)) || !e.teamWorkspacesOn() {
		return false
	}
	if _, ok := p.(TeamWorkspaceChannels); !ok || !e.isTeamChat(msg.SessionKey) || e.isTeamWorkspaceChat(msg.SessionKey) {
		return false
	}
	// th authenticates the original request against the same event stream
	// as queued messages. No chat agent turn or journal entry was started.
	request := *msg
	request.userText, request.userTextSet = strings.TrimSpace(teamRequestText(msg)), true
	q := queuedMessage{human: true, msgSessionKey: msg.SessionKey, messageID: msg.MessageID,
		userName: msg.UserName, reference: msg.Reference, content: request.userText}
	e.emitQueuedHumanMessageEvent(&q)
	if !q.eventEmitted {
		e.replyNotice(p, msg.ReplyCtx, "未能记录原消息，未派到工作区，聊天区没有执行。")
		return true
	}
	session.TouchUserActivity()
	e.noteUserMessageAccepted(key, msg.UserMessageTimeMs)
	runMessageAccepted(msg)
	markSeen(p, session, msg)
	return dispatchChatWork(e, p, &request)
}
