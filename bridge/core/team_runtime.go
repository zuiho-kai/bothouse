package core

import (
	"encoding/json"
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
	TeamChat    bool   `json:"team_chat,omitempty"`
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
	scope.TeamChat = engine.isTeamChat(sessionKey) && !engine.isTeamWorkspaceChat(sessionKey)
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

func teamRequestText(message *Message) string {
	request := userTextOf(message)
	if ref := message.Reference; ref != nil {
		request = strings.TrimPrefix(strings.TrimPrefix(request, ref.Full), ref.Short)
	}
	return request
}

func teamRuntimePrompt(engine *Engine, message *Message, platform Platform, session *Session, agent Agent, workspaceDir string) string {
	prompt := engine.buildSenderPrompt("", message.UserID, message.UserName, message.Platform, message.SessionKey, message.ChannelKey)
	prompt = engine.withSharedMemoryHint(prompt, agent, message, workspaceDir)
	return engine.withChannelAgentInstructions(prompt, message.UserID, message.FromBot, platform, message.SessionKey, session, agent, teamRequestText(message))
}

func prepareContextTurn(engine *Engine, content string, message *Message, platform Platform, session *Session, state *interactiveState, agent Agent, workspaceDir, trigger string) (string, string) {
	if agent == nil {
		agent = engine.agent
	}
	engine.checkRulesContext(session, agent)
	beginContextDelivery(engine, session, state, agent, message.SessionKey, message.UserID, message.TurnCtxSender, workspaceDir)
	prefix := teamRuntimePrompt(engine, message, platform, session, agent, workspaceDir)
	envelope := turnEnvelope{standing: prefix, background: message.background}
	query := message.TurnCtxQuery
	if query == "" && !message.TurnCtx {
		query = userTextOf(message)
	}
	content = engine.withTurnBlocksRef(session, message.SessionKey, query, message.TurnCtxSender, trigger, content, message.TurnCtx, message.Reference, envelope)
	return content, prefix + withVoiceNote(content, message.FromVoice && !message.voiceMarked)
}

func prepareQueuedTurn(engine *Engine, queued *queuedMessage, session *Session, state *interactiveState, agent Agent, workspaceDir string) string {
	message := queuedToMessage(*queued)
	content, prompt := prepareContextTurn(engine, queued.content, &message, queued.platform, session, state, agent, workspaceDir, queuedTurnTrigger(queued))
	queued.content = content
	return prompt
}
