package core

// Channel folder (#2751, user 12-10「对话能直接限定某些到文件夹」「先定工作区域」): a channel
// of a gateway that binds channels to folders (dsh/collab) states its folder on every chat message
// (Message.Folder). Only such a statement binds or unbinds, and the binding is kept in the project
// state, so it holds across restarts and for everything else in the channel: a scheduled job, a
// heartbeat, a webhook, a slash command and a button click all run in the folder's conversation
// (channelFolderContext). Every member works with that folder as its cwd, in a per-folder agent
// and session store (the same pool /workspace and send --cwd use), so changing the folder starts
// a new conversation and changing back resumes the old one. The member keeps its persona and hooks, which live in its own role directory:
// the per-folder agent gets the role directory as OptChannelRoleDir, and each CLI loads it its
// own way (claudecode: --add-dir + CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD + --settings;
// codex: AGENTS.md into the prompt preamble; dsh: DSH_AGENTS_HOME).

import (
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	// OptChannelRoleDir: the role's own directory (persona, hooks) when the agent runs in a
	// channel folder. Set only on per-channel-folder agents.
	OptChannelRoleDir = "channel_role_dir"
	// OptChannelAddDirs: the channel's extra folders ([]string), besides the work_dir.
	OptChannelAddDirs = "channel_add_dirs"
	// channelFolderKeyPrefix marks a workspace-pool key that is a channel folder, so a folder
	// bound with /workspace (no role dir) and the same folder bound to a channel never share
	// an agent.
	channelFolderKeyPrefix = "chfolder:"
)

type channelFolder struct {
	primary string
	adds    []string
}

// channelFolders: channel-folder pool key → channelFolder. A key is fixed by its folder and
// extra folders (channelFolderKey), so one registry serves every project in the process and
// Engine stays at its field ceiling (engine_shape_test.go).
var channelFolders sync.Map

// ChannelFolderOptions reads OptChannelRoleDir / OptChannelAddDirs from agent options.
func ChannelFolderOptions(opts map[string]any) (roleDir string, addDirs []string) {
	roleDir, _ = opts[OptChannelRoleDir].(string)
	switch v := opts[OptChannelAddDirs].(type) {
	case []string:
		addDirs = append(addDirs, v...)
	case []any:
		for _, d := range v {
			if s, ok := d.(string); ok {
				addDirs = append(addDirs, s)
			}
		}
	}
	return strings.TrimSpace(roleDir), cleanDirs(addDirs)
}

func cleanDirs(dirs []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, d := range dirs {
		d = strings.TrimSpace(d)
		if d == "" || !filepath.IsAbs(d) || seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, filepath.Clean(d))
	}
	return out
}

// channelFolderKey is the workspace-pool key of a channel folder: readable (the folder first)
// and distinct per set of extra folders.
func channelFolderKey(primary string, adds []string) string {
	key := channelFolderKeyPrefix + primary
	if len(adds) > 0 {
		h := sha256.Sum256([]byte(strings.Join(adds, "\n")))
		key += "+" + hex.EncodeToString(h[:4])
	}
	return key
}

func isChannelFolderKey(key string) bool { return strings.HasPrefix(key, channelFolderKeyPrefix) }

// roleWorkDir is the role's own directory (the main agent's work_dir).
func roleWorkDir(agent Agent) string {
	if wd, ok := agent.(interface{ GetWorkDir() string }); ok {
		if d := wd.GetWorkDir(); d != "" {
			if abs, err := filepath.Abs(d); err == nil {
				return abs
			}
			return d
		}
	}
	return ""
}

// routeChannelFolder applies what msg says about its channel's folder to the session's routing
// (the send --cwd binding, so stop and replies find the same per-folder agent): a usable
// folder binds, "no folder" unbinds, and a message that says nothing changes nothing.
func routeChannelFolder(e *Engine, msg *Message) {
	routeChannelAccess(e, msg) // the member's level states itself on the same frame
	if msg.Folder == nil {
		return
	}
	if e.projectState != nil && e.projectState.SetChannelFolder(msg.SessionKey, *msg.Folder) {
		e.projectState.Save()
	}
	applyChannelFolder(e, msg.SessionKey, *msg.Folder)
}

func applyChannelFolder(e *Engine, sessionKey string, f MessageFolder) {
	if folderKey := channelFolderRoute(e, f); folderKey != "" {
		e.bindSendWorkDir(sessionKey, folderKey)
	} else {
		unbindChannelFolder(e, sessionKey)
	}
}

// restoreChannelFolders binds every session to the folder the project state records for it.
func restoreChannelFolders(e *Engine) {
	e.projectState.mu.RLock()
	folders := maps.Clone(e.projectState.state.ChannelFolders)
	e.projectState.mu.RUnlock()
	for sessionKey, f := range folders {
		applyChannelFolder(e, sessionKey, f)
	}
}

// channelFolderContext is where a session bound to a channel folder runs: the folder's agent,
// session store and interactive key. ok false: the session has no channel folder.
func (e *Engine) channelFolderContext(sessionKey string) (messageRoute, bool) {
	key := e.sendWorkDirForSession(sessionKey)
	if !isChannelFolderKey(key) {
		return messageRoute{}, false
	}
	agent, sessions, err := e.getOrCreateWorkspaceAgent(key)
	if err != nil {
		slog.Warn("channel folder: agent unavailable, the role's own directory is used", "project", e.name, "session_key", sessionKey, "err", err)
		return messageRoute{}, false
	}
	return messageRoute{agent: agent, sessions: sessions, interactiveKey: key + ":" + sessionKey, workspace: key}, true
}

// folderOrOwnRoute is where a heartbeat or webhook turn runs: the session's channel folder,
// else the role's own agent.
func (e *Engine) folderOrOwnRoute(sessionKey string) messageRoute {
	if route, ok := e.channelFolderContext(sessionKey); ok {
		return route
	}
	return messageRoute{agent: e.agent, sessions: e.sessions, interactiveKey: sessionKey}
}

// sessionRoute is where a scheduled job's turn runs: the session's channel folder, else its
// channel's workspace, else the role's own agent.
func (e *Engine) sessionRoute(p Platform, sessionKey string) messageRoute {
	route := e.folderOrOwnRoute(sessionKey)
	if route.workspace != "" || !e.multiWorkspace {
		return route
	}
	channelID := extractChannelID(sessionKey)
	if channelID == "" {
		return route
	}
	if workspace, _, err := e.resolveWorkspace(p, channelID); err == nil && workspace != "" {
		if agent, sessions, _, dir, err := e.workspaceContext(workspace, sessionKey); err == nil {
			route = messageRoute{agent: agent, sessions: sessions, interactiveKey: dir + ":" + sessionKey, workspace: dir}
		}
	}
	return route
}

// channelFolderRoute resolves a stated channel folder to a pool key, registered for
// getOrCreateWorkspaceAgent. "" when there is no usable folder: none, not a directory,
// or the role's own directory (the role already works there).
func channelFolderRoute(e *Engine, f MessageFolder) string {
	primary := strings.TrimSpace(f.WorkDir)
	if primary == "" || !filepath.IsAbs(primary) {
		return ""
	}
	primary = filepath.Clean(primary)
	if st, err := os.Stat(primary); err != nil || !st.IsDir() {
		slog.Warn("channel folder: not a directory, the role stays in its own directory", "project", e.name, "work_dir", primary, "err", err)
		return ""
	}
	if role := roleWorkDir(e.agent); role != "" && sameDir(role, primary) {
		return ""
	}
	var adds []string
	for _, d := range cleanDirs(f.AddDirs) {
		if d == primary {
			continue
		}
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			slog.Warn("channel folder: extra folder is not a directory, skipped", "project", e.name, "dir", d)
			continue
		}
		adds = append(adds, d)
	}
	key := channelFolderKey(primary, adds)
	channelFolders.Store(key, channelFolder{primary: primary, adds: adds})
	return key
}

// channelFolderSpec returns the folder a channel-folder pool key stands for.
func channelFolderSpec(key string) (channelFolder, bool) {
	if !isChannelFolderKey(key) {
		return channelFolder{}, false
	}
	if v, ok := channelFolders.Load(key); ok {
		return v.(channelFolder), true
	}
	return channelFolder{}, false
}

// unbindChannelFolder drops a session's channel-folder routing (the channel's folder was
// cleared), so it goes back to the role's own directory.
func unbindChannelFolder(e *Engine, sessionKey string) {
	keys := []string{sessionKey}
	if participantKey := directParticipantKeyForSession(sessionKey); participantKey != "" {
		keys = append(keys, participantKey)
	}
	e.sendWorkDirMu.Lock()
	defer e.sendWorkDirMu.Unlock()
	for _, k := range keys {
		if isChannelFolderKey(e.sendWorkDirs[k]) {
			delete(e.sendWorkDirs, k)
		}
	}
}
