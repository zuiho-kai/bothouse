package core

import "encoding/json"

type TeamRuntimeScope struct {
	Version    int    `json:"version"`
	Project    string `json:"project"`
	SessionKey string `json:"session_key"`
	Channel    string `json:"channel"`
	TeamDir    string `json:"team_dir,omitempty"`
	Workspace  string `json:"workspace,omitempty"`
	Parent     string `json:"parent,omitempty"`
	Handoff    string `json:"handoff,omitempty"`
	Board      int    `json:"board,omitempty"`
	Sender     string `json:"sender,omitempty"`
}

func (engine *Engine) TeamRuntimeScope(sessionKey string) TeamRuntimeScope {
	scope := TeamRuntimeScope{Version: 1, Project: engine.name, SessionKey: sessionKey, Channel: chatOf(sessionKey)}
	if engine.team != nil {
		scope.TeamDir = engine.team.dir
	}
	if engine.dataDir == "" || sessionKey == "" {
		return scope
	}
	key := teamChatKey(sessionKey)
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	state, err := loadTeamWorkspacesLocked(teamWorkspacePath(engine.dataDir))
	if err != nil {
		return scope
	}
	for index := len(state.Handoffs[key]) - 1; index >= 0; index-- {
		claim := state.Handoffs[key][index]
		if id := teamHandoffID(claim); id != "" && teamHandoffOpen(claim) {
			scope.Workspace, scope.Parent, scope.Handoff = key, claim.Chat, id
			scope.Board, scope.Sender = claim.Board, claim.Sender
			break
		}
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

func (engine *Engine) teamRuntimePrompt(content string, message *Message, platform Platform, session *Session, agent Agent, workspaceDir string) string {
	prompt := engine.buildSenderPrompt(content, message.UserID, message.UserName, message.Platform, message.SessionKey, message.ChannelKey)
	prompt = engine.withSharedMemoryHint(prompt, agent, message, workspaceDir)
	return engine.withChannelAgentInstructions(prompt, message.UserID, message.FromBot, platform, message.SessionKey, session, agent)
}

func (engine *Engine) queuedRuntimePrompt(queued queuedMessage, session *Session, agent Agent, workspaceDir string) string {
	message := queuedToMessage(queued)
	content := withVoiceNote(queued.content, queued.fromVoice && !queued.voiceMarked)
	return engine.teamRuntimePrompt(content, &message, queued.platform, session, agent, workspaceDir)
}
