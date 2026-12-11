package core

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

type projectStateData struct {
	SessionModelOverrides   map[string]sessionModelSelection `json:"session_model_overrides,omitempty"`
	PendingModelSwitches    map[string]pendingModelSwitch    `json:"pending_model_switches,omitempty"`
	HandoffModelBases       map[string]sessionModelSelection `json:"handoff_model_bases,omitempty"` // #2075: workspace sessions on a handoff's model → selection before it (restored on give-back)
	WorkDirOverride         string                           `json:"work_dir_override,omitempty"`
	WorkspaceDirOverrides   map[string]string                `json:"workspace_dir_overrides,omitempty"`
	WorkspaceModelOverrides map[string]string                `json:"workspace_model_overrides,omitempty"`
	ChannelFolders          map[string]MessageFolder         `json:"channel_folders,omitempty"` // session key → its channel's folder (channel_folder.go)
	ChannelAccess           map[string]string                `json:"channel_access,omitempty"`  // session key → the permission level its channel picked for this member (channel_access.go)
}

// ProjectStateStore persists lightweight runtime state for one project.
type ProjectStateStore struct {
	mu        sync.RWMutex
	storePath string
	state     projectStateData
}

func NewProjectStateStore(path string) *ProjectStateStore {
	ps := &ProjectStateStore{storePath: path}
	if path != "" {
		ps.load()
	}
	return ps
}

func (ps *ProjectStateStore) WorkDirOverride() string {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	return ps.state.WorkDirOverride
}

func (ps *ProjectStateStore) SetWorkDirOverride(dir string) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.state.WorkDirOverride = dir
}

func (ps *ProjectStateStore) WorkspaceDirOverride(workspace string) string {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	if ps.state.WorkspaceDirOverrides == nil {
		return ""
	}
	return ps.state.WorkspaceDirOverrides[workspace]
}

func (ps *ProjectStateStore) SetWorkspaceDirOverride(workspace, dir string) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.state.WorkspaceDirOverrides == nil {
		ps.state.WorkspaceDirOverrides = make(map[string]string)
	}
	ps.state.WorkspaceDirOverrides[workspace] = dir
}

func (ps *ProjectStateStore) ClearWorkspaceDirOverride(workspace string) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.state.WorkspaceDirOverrides == nil {
		return
	}
	delete(ps.state.WorkspaceDirOverrides, workspace)
	if len(ps.state.WorkspaceDirOverrides) == 0 {
		ps.state.WorkspaceDirOverrides = nil
	}
}

func (ps *ProjectStateStore) WorkspaceModelOverride(workspace string) string {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	if ps.state.WorkspaceModelOverrides == nil {
		return ""
	}
	return ps.state.WorkspaceModelOverrides[workspace]
}

func (ps *ProjectStateStore) SetWorkspaceModelOverride(workspace, model string) {
	if model == "" {
		ps.ClearWorkspaceModelOverride(workspace)
		return
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.state.WorkspaceModelOverrides == nil {
		ps.state.WorkspaceModelOverrides = make(map[string]string)
	}
	ps.state.WorkspaceModelOverrides[workspace] = model
}

func (ps *ProjectStateStore) ClearWorkspaceModelOverride(workspace string) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.state.WorkspaceModelOverrides == nil {
		return
	}
	delete(ps.state.WorkspaceModelOverrides, workspace)
	if len(ps.state.WorkspaceModelOverrides) == 0 {
		ps.state.WorkspaceModelOverrides = nil
	}
}

func (ps *ProjectStateStore) ClearWorkDirOverride() {
	ps.SetWorkDirOverride("")
}

// SetChannelFolder records the folder of a session's channel ("" WorkDir: none) and reports
// whether that changed what was recorded.
func (ps *ProjectStateStore) SetChannelFolder(sessionKey string, f MessageFolder) bool {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	old, had := ps.state.ChannelFolders[sessionKey]
	if f.WorkDir == "" {
		delete(ps.state.ChannelFolders, sessionKey)
		return had
	}
	if had && old.WorkDir == f.WorkDir && slices.Equal(old.AddDirs, f.AddDirs) {
		return false
	}
	if ps.state.ChannelFolders == nil {
		ps.state.ChannelFolders = make(map[string]MessageFolder)
	}
	ps.state.ChannelFolders[sessionKey] = f
	return true
}

func (ps *ProjectStateStore) Save() {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	ps.saveLocked()
}

func (ps *ProjectStateStore) saveLocked() {
	if ps.storePath == "" {
		return
	}

	data, err := json.MarshalIndent(ps.state, "", "  ")
	if err != nil {
		slog.Error("project_state: failed to marshal", "error", err)
		return
	}
	if err := ps.write(data); err != nil {
		slog.Error("project_state: failed to write", "path", ps.storePath, "error", err)
	}
}

func (ps *ProjectStateStore) write(data []byte) error {
	if err := os.MkdirAll(filepath.Dir(ps.storePath), 0o755); err != nil {
		return err
	}
	return AtomicWriteFile(ps.storePath, data, 0o644)
}

func (ps *ProjectStateStore) load() {
	data, err := os.ReadFile(ps.storePath)
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Error("project_state: failed to read", "path", ps.storePath, "error", err)
		}
		return
	}

	var state projectStateData
	if err := json.Unmarshal(data, &state); err != nil {
		slog.Error("project_state: failed to unmarshal", "path", ps.storePath, "error", err)
		return
	}
	ps.state = state
}
