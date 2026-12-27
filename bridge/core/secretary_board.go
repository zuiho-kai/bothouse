package core

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// normSecretaryChatKey turns a session key into the channel key used by the
// secretary board. QQ and DingTalk put the chat kind in the second segment
// (for example qq:g:<groupID>). chatOf's generic two-segment rule would erase
// the group ID, so handle these platform keys before using the common helper.
func normSecretaryChatKey(key string) string {
	s := strings.TrimSpace(key)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "relay:") {
		parts := strings.SplitN(s, ":", 3)
		if len(parts) == 3 && parts[2] != "" {
			s = parts[2]
		}
	}
	parts := strings.Split(s, ":")
	if len(parts) >= 3 && parts[0] == "qq" && parts[1] == "g" && parts[2] != "" {
		return strings.Join(parts[:3], ":")
	}
	if len(parts) >= 3 && parts[0] == "dingtalk" &&
		(parts[1] == "g" || parts[1] == "d") && parts[2] != "" {
		return parts[0] + ":" + parts[2]
	}
	return chatOf(s)
}

func normalizeSecretaryBoardItem(it *teamTaskBoardItem) {
	if it == nil {
		return
	}
	it.Chat = normSecretaryChatKey(it.Chat)
	it.SK = normSecretaryChatKey(it.SK)
	it.WS = normSecretaryChatKey(it.WS)
	it.WSWas = normSecretaryChatKey(it.WSWas)
}

// secretaryBoard counts independent work, not workspace turns. Only the
// recorded owner chat may receive a summary, even if another board shows it.
func secretaryBoard(e *Engine, chat string) (active int, summary string) {
	active, summary, _ = secretaryBoardFor(e, chat, 0)
	return active, summary
}

// Resolve a named item from the same visibility-filtered snapshot as the
// threshold, before limiting the channel summary to eight lines.
func secretaryBoardFor(e *Engine, chat string, requested int) (active int, summary string, target *teamTaskBoardItem) {
	chat = normSecretaryChatKey(chat)
	dir := e.teamStatusDir()
	if dir == "" || chat == "" || e.isWorkspaceKey(chat) {
		return 0, "", nil
	}
	// The display reader skips malformed rows. A routing decision needs
	// the entire snapshot, including both sides of a goal/step relationship.
	file, err := os.Open(filepath.Join(dir, team.TaskBoardFile))
	if err != nil {
		return 0, "", nil
	}
	defer file.Close()
	scan := bufio.NewScanner(file)
	scan.Buffer(nil, teamBoardMaxRowBytes)
	placer := e.teamTaskBoardPlacer()
	iso := e.loadChannelIsolator()
	var items []*teamTaskBoardItem
	byID := map[int]*teamTaskBoardItem{}
	latest := map[string]time.Time{}
	for scan.Scan() {
		var it teamTaskBoardItem
		if json.Unmarshal(scan.Bytes(), &it) != nil || it.ID <= 0 {
			return 0, "", nil
		}
		normalizeSecretaryBoardItem(&it)
		if it.WS != "" && boundTime(&it).After(latest[it.WS]) {
			latest[it.WS] = boundTime(&it)
		}
		if it.Probe || taskOwnerOf(it) != chat || it.DoneAt != "" || it.notCompleted() {
			continue
		}
		placer.place(&it)
		if !teamTaskBoardItemVisible(it, chat, e.name, iso) {
			continue
		}
		items = append(items, &it)
		byID[it.ID] = &it
	}
	if scan.Err() != nil {
		return 0, "", nil
	}

	// Older goals list their steps only on the parent. A step's explicit
	// reference takes precedence for nested splits.
	parent := map[int]*teamTaskBoardItem{}
	group := map[int]bool{}
	for _, it := range items {
		if it.Goal {
			for _, id := range it.GoalSteps {
				parent[id] = it
				group[it.ID] = true
			}
		}
	}
	for _, it := range items {
		if goal := byID[it.StepGoal]; goal != nil && goal.Goal {
			parent[it.ID] = goal
			group[goal.ID] = true
		}
	}

	now := time.Now()
	states := map[int]teamTaskBoardState{}
	var ids []int
	for _, it := range items {
		state, _ := teamTaskBoardStateOf(*it, now)
		if state != teamTaskRunning && state != teamTaskReview {
			continue
		}
		if state == teamTaskRunning && (group[it.ID] || boundTime(it).Before(latest[it.WS]) || len(it.DependsOn) > 0 && it.WS == "") {
			continue
		}
		root := it
		for depth := 0; parent[root.ID] != nil && !goalBlocked(root); depth++ {
			if depth >= len(items) { // cycle
				return 0, "", nil
			}
			root = parent[root.ID]
		}
		if goalBlocked(root) {
			continue
		}
		if it.ID == requested && state == teamTaskRunning {
			target = it
		}
		_, seen := states[root.ID]
		if !seen {
			ids = append(ids, root.ID)
		}
		if !seen || state == teamTaskRunning {
			states[root.ID] = state
		}
	}

	lang := e.i18n
	if lang == nil {
		lang = NewI18n(LangChinese)
	}
	slices.Sort(ids)
	var lines []string
	for _, id := range ids {
		if states[id] == teamTaskRunning {
			active++
		}
		if requested != 0 || len(lines) == 8 {
			continue
		}
		lines = append(lines, secretaryBoardLine(lang, *byID[id], states[id]))
	}
	if requested != 0 {
		it := byID[requested]
		if it == nil {
			return active, "", nil
		}
		state, ok := states[requested]
		if !ok {
			state, _ = teamTaskBoardStateOf(*it, now)
			if state == teamTaskHidden || (state == teamTaskRunning && target == nil) {
				return active, "", nil
			}
		}
		line := secretaryBoardLine(lang, *it, state)
		if note := teamTaskBoardHumanStatus(it.Status); note != "" {
			line += " · " + shortLabel(note, teamTaskBoardReasonRunes)
		}
		return active, line, target
	}
	if len(ids) > len(lines) {
		lines = append(lines, lang.Tf(MsgBoardTasksMore, len(ids)-len(lines)))
	}
	return active, strings.Join(lines, "\n"), nil
}

var secretaryStateLabels = map[teamTaskBoardState]MsgKey{
	teamTaskRunning: MsgBoardTasksRunning, teamTaskWaiting: MsgBoardTasksWaiting,
	teamTaskReview: MsgSecretaryReview, teamTaskStuck: MsgSecretaryStuck,
	teamTaskPaused: MsgSecretaryPaused, teamTaskRelease: MsgSecretaryRelease, teamTaskOnHold: MsgSecretaryHold,
}

func secretaryBoardLine(lang *I18n, it teamTaskBoardItem, state teamTaskBoardState) string {
	who := firstNonEmpty(teamTaskBoardOwner(it.GoalOwner), teamTaskBoardOwner(it.Who), teamTaskBoardOwner(it.Dispatcher), lang.T(MsgSecretaryUnassigned))
	return fmt.Sprintf("#%d %s · %s · %s", it.ID, shortLabel(teamTaskBoardShort(it), teamTaskBoardNameRunes), who, lang.T(secretaryStateLabels[state]))
}
