package core

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

func TeamSessionKey(platform, channel, member string, shared bool) string {
	key := platform + ":" + channel
	if !shared {
		key += ":" + member
	}
	return key
}

type TeamRuntimeScope struct {
	Version     int    `json:"version"`
	Project     string `json:"project"`
	SessionKey  string `json:"session_key"`
	Channel     string `json:"channel"`
	TeamDir     string `json:"team_dir,omitempty"`
	MemoryIndex string `json:"memory_index,omitempty"`
	Workspace   string `json:"workspace,omitempty"`
	Parent      string `json:"parent,omitempty"`
	Handoff     string `json:"handoff,omitempty"`
	Board       int    `json:"board,omitempty"`
	Sender      string `json:"sender,omitempty"`
}

func (engine *Engine) TeamRuntimeScope(sessionKey string) TeamRuntimeScope {
	scope := TeamRuntimeScope{Version: 1, Project: engine.name, SessionKey: sessionKey, Channel: chatOf(sessionKey)}
	scope.MemoryIndex = engine.memoryIndex
	if engine.team != nil {
		scope.TeamDir = engine.team.dir
	}
	if engine.dataDir == "" || sessionKey == "" {
		return scope
	}
	if claims := engine.workspaceOpenHandoffs(sessionKey); len(claims) > 0 {
		claim := claims[len(claims)-1]
		scope.Workspace, scope.Parent, scope.Handoff = teamChatKey(sessionKey), claim.Chat, teamHandoffID(claim)
		scope.Board, scope.Sender = claim.Board, claim.Sender
	}
	return scope
}

func (scope TeamRuntimeScope) environment() []string {
	encoded, _ := json.Marshal(scope)
	env := []string{"CC_PROJECT=" + scope.Project, "CC_SESSION_KEY=" + scope.SessionKey, "CC_TEAM_RUNTIME=" + string(encoded)}
	if scope.TeamDir != "" {
		env = append(env, "BOARD_DIR="+scope.TeamDir)
	}
	if scope.Handoff != "" {
		env = append(env, "CC_HANDOFF="+scope.Handoff)
	}
	return env
}

// A channel mention, color or code review number can coincide with a real board ID.
var nonBoardNumber = regexp.MustCompile(`(?i)((?:任务|\btask|\bboard)\s*#[0-9]+\b)|(?:<|\b(?:pr|issue|pull request)\s*)#[0-9]+|#[a-f0-9]{6}(?:[a-f0-9]{2})?\b`)

func mentionsChatTask(engine *Engine, key, request string) bool {
	if engine.team == nil || !strings.Contains(request, "#") {
		return false
	}
	ids := make(map[int]bool)
	for _, match := range taskStateReference.FindAllStringSubmatch(nonBoardNumber.ReplaceAllString(request, "$1"), -1) {
		if id, err := strconv.Atoi(match[1]); err == nil && id > 0 {
			ids[id] = true
		}
	}
	if len(ids) == 0 {
		return false
	}
	chat := teamChatKey(key)
	for _, item := range readTeamTaskBoard(taskBoardDir(engine)) {
		if ids[item.ID] && !item.Probe && taskOwnerOf(item) == chat {
			return true
		}
	}
	return false
}

// Asking about previous messages uses channel backfill. Search long-term memory
// only when the sender asks to consult it.
var memoryLookup = regexp.MustCompile(`(?i)(?:查|搜|翻|检索|读取|看看|\bread\b|\bsearch\b|\bcheck\b|\blook up\b).{0,8}(?:记忆|\bwiki\b|\b(?:long[- ]term )?memory\b)|(?:记忆|\bwiki\b).{0,5}(?:查|搜|检索)`)

func prepareContextTurn(engine *Engine, content string, message *Message, platform Platform, session *Session, state *interactiveState, agent Agent, workspaceDir, trigger string) (string, string) {
	if agent == nil {
		agent = engine.agent
	}
	engine.checkRulesContext(session, agent)
	sender := message.TurnCtxSender
	if sender == "" && trigger == TurnTriggerUser {
		sender = personKey(message)
	}
	beginContextDelivery(engine, session, state, agent, message.SessionKey, message.UserID, sender, workspaceDir)
	// Select context from this turn, not from the channel's board or old dialogue.
	request := userTextOf(message)
	ref := message.Reference
	if ref != nil {
		request = strings.TrimPrefix(strings.TrimPrefix(request, ref.Full), ref.Short)
	}
	task := engine.isTeamWorkspaceChat(message.SessionKey) || trigger == TurnTriggerWorkspace ||
		message.TaskForum != nil && message.TaskForum.Board > 0 ||
		ref != nil && ref.task != nil && !ref.task.unsure ||
		trigger == TurnTriggerTimer && strings.HasPrefix(message.TurnCtxQuery, "#") ||
		trigger == TurnTriggerUser && mentionsChatTask(engine, message.SessionKey, request)
	recall := trigger == TurnTriggerUser && !message.FromBot && memoryLookup.MatchString(request)
	envelope := turnEnvelope{request: request, chat: !task, recall: recall, background: message.background}
	prefix := engine.buildSenderPrompt("", message.UserID, message.UserName, message.Platform, message.SessionKey, message.ChannelKey)
	prefix = engine.withSharedMemoryHint(prefix, agent, message, workspaceDir)
	prefix = engine.withChannelAgentInstructions(prefix, message.UserID, message.FromBot, platform, message.SessionKey, session, agent, envelope)
	envelope.standing = prefix
	query := message.TurnCtxQuery
	if query == "" && !message.TurnCtx {
		query = request
	}
	if post := message.TaskForum; post != nil && post.Board > 0 {
		query += " #" + strconv.Itoa(post.Board)
	}
	content = engine.withTurnBlocksRef(session, message.SessionKey, query, sender, trigger, content, message.TurnCtx, message.Reference, envelope)
	return content, prefix + withVoiceNote(content, message.FromVoice && !message.voiceMarked)
}

func prepareQueuedTurn(engine *Engine, queued *queuedMessage, session *Session, state *interactiveState, agent Agent, workspaceDir string) string {
	message := queuedToMessage(*queued)
	content, prompt := prepareContextTurn(engine, queued.content, &message, queued.platform, session, state, agent, workspaceDir, queuedTurnTrigger(queued))
	queued.content = content
	return prompt
}
