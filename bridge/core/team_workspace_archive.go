package core

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

func (watch *handoffWatch) reconcileArchivedTasks(missing []TeamTask, now time.Time) []string {
	if len(missing) == 0 {
		return nil
	}
	var freed []string
	for _, task := range missing {
		if watch.workspaceBusy(task.WS) {
			continue
		}
		if running, _ := watch.workspaceBackgroundProgress(task.WS, task.Since); running {
			continue
		}
		if watch.releaseArchivedTask(task, now) {
			freed = append(freed, task.WS)
		}
	}
	return freed
}

func (watch *handoffWatch) releaseArchivedTask(task TeamTask, now time.Time) bool {
	engine := watch.e
	key := task.WS
	platform, _, _ := strings.Cut(key, ":")
	_, releases := engine.platformForName(platform).(TeamWorkspaceReleaser)
	unlock, err := team.LockBoardFile(filepath.Join(engine.team.dir, "board.lock"))
	if err != nil {
		return false
	}
	item, ok := archivedWorkspaceItem(engine.team.dir, task)
	if !ok {
		unlock()
		return false
	}
	teamWorkspaceOpMu.Lock()
	defer teamWorkspaceOpMu.Unlock()
	teamWorkspaceStore.mu.Lock()
	released, err := commitArchivedWorkspaceLocked(engine, task, item, platform, releases, now)
	teamWorkspaceStore.mu.Unlock()
	unlock()
	if err != nil {
		slog.Error("team workspace: archive reconciliation failed", "board", task.ID, "error", err)
	}
	if !released {
		return false
	}
	for _, peer := range watch.engines() {
		peer.ResetTeamWorkspaceSessions(key)
	}
	engine.afterWorkspaceGivenBack(key, task.Chat, releases)
	slog.Info("team workspace: released archived assignment", "board", task.ID, "workspace", key, "paused", item.AutoPruned != "")
	return true
}

func archivedWorkspaceItem(dir string, task TeamTask) (teamTaskBoardItem, bool) {
	var archived teamTaskBoardItem
	for _, name := range []string{team.TaskBoardFile, team.TaskBoardDoneFile} {
		file, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return archived, false
		}
		defer file.Close()
		decoder := json.NewDecoder(file)
		for {
			var row struct {
				ID         int    `json:"id"`
				WS         string `json:"ws"`
				WSWas      string `json:"ws_was"`
				Chat       string `json:"chat"`
				Bound      string `json:"bound"`
				DoneAt     string `json:"done_at"`
				AutoPruned string `json:"auto_pruned"`
			}
			err := decoder.Decode(&row)
			if err == io.EOF {
				break
			}
			if err != nil || row.ID <= 0 {
				return archived, false
			}
			if name == team.TaskBoardFile {
				if row.ID == task.ID || row.WS == task.WS {
					return archived, false
				}
			} else if row.ID == task.ID {
				archived = teamTaskBoardItem{ID: row.ID, WS: row.WS, WSWas: row.WSWas, Chat: row.Chat, Bound: row.Bound, DoneAt: row.DoneAt, AutoPruned: row.AutoPruned}
			}
		}
	}
	workspace := archived.WS
	if workspace == "" {
		workspace = archived.WSWas
	}
	return archived, archived.DoneAt != "" && workspace == task.WS && task.Chat != "" && archived.Chat == task.Chat
}

func commitArchivedWorkspaceLocked(engine *Engine, task TeamTask, item teamTaskBoardItem, platform string, releases bool, now time.Time) (bool, error) {
	path := teamWorkspacePath(engine.dataDir)
	state, err := loadTeamWorkspacesLocked(path)
	if err != nil || state.Tasks[task.ID] != task {
		return false, err
	}
	key := task.WS
	owner, workspace := teamWorkspaceOwnerLocked(state, platform, teamChannelID(key))
	bound, err := time.Parse(time.RFC3339Nano, item.Bound)
	if err != nil || owner != task.Chat || workspace.ReleasePending || ProcessRetiring() || teamTurnRunning(key) {
		return false, nil
	}
	for _, other := range state.Tasks {
		if other.ID != task.ID && other.WS == key && teamTaskInWork(other.State) {
			return false, nil
		}
	}
	var current *TeamHandoff
	for index := range state.Handoffs[key] {
		handoff := &state.Handoffs[key][index]
		if handoff.At.After(bound) {
			return false, nil
		}
		if teamHandoffOpen(*handoff) {
			if current != nil || handoff.Board != task.ID || handoff.Chat != owner || handoff.At.IsZero() || now.Sub(handoff.At) < teamWorkspaceReconcileGrace {
				return false, nil
			}
			current = handoff
		}
	}
	if current == nil || task.Since.Before(current.At) {
		return false, nil
	}
	undo, err := engine.restoreWorkspaceHandoffModels(key)
	if err != nil {
		return false, err
	}
	event := teamTaskEvent{ID: task.ID, To: TeamTaskClosed, By: "archive reconcile"}
	if item.AutoPruned != "" {
		current.Parked = now
		event.To, event.Why = TeamTaskPaused, item.AutoPruned
	} else {
		current.Closed = now
	}
	teamWorkspaceGiveBackLocked(state, owner, workspace.ID, releases, event.To == TeamTaskPaused)
	if err := commitTeamTaskAndWorkspacesLocked(engine.dataDir, path, state, event, now); err != nil {
		return false, errors.Join(err, undo())
	}
	return true, nil
}
