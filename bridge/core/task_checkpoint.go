package core

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	taskCheckpointHead = "【事项续接资料】"
	taskCheckpointEnd  = "【事项续接资料结束】"
)

type taskCheckpoint struct {
	Board  int    `json:"board"`
	Chat   string `json:"chat"`
	Source string `json:"source"`
	Text   string `json:"text"`
}

func checkpointPath(engine *Engine, item teamTaskBoardItem) string {
	key := sealAheadHash(taskBoardDir(engine) + "\x00" + item.Chat)
	return filepath.Join(SealMemoryDir(engine.dataDir), fmt.Sprintf("task-%s-%d.json", key, item.ID))
}

func checkpointAhead(engine *Engine, sessionKey, id string, session *Session, handoff *SessionHandoff) {
	if engine.team == nil || sessionKey == "" || session.GetAgentSessionID() != id {
		return
	}
	engine.restoreContextWindow(session, id)
	if handoff == nil {
		var err error
		handoff, err = engine.contextHandoff(engine.agent, session, id)
		if err != nil {
			slog.Warn("task checkpoint: usage unavailable", "error", err)
			return
		}
	}
	limit := engine.contextFreshLimit(id, handoff)
	if engine.autoCompressEnabled && engine.autoCompressMaxTokens > 0 {
		limit = engine.autoCompressMaxTokens
	}
	if limit <= 0 {
		limit = defaultFreshWindow * 7 / 10
	}
	if window, ok := engine.ctxWindows.Load(id); ok {
		limit = min(limit, window.(int)*7/10)
	}
	if handoff == nil || handoff.ContextTokens < limit*handoffNoteWarnPct/100 {
		return
	}
	for _, item := range checkpointItems(engine, sessionKey) {
		if _, err := prepareCheckpoint(engine, item); err != nil {
			slog.Warn("task checkpoint: retry on next turn", "board", item.ID, "error", err)
		}
	}
}

func taskCheckpointBlock(engine *Engine, session *Session, sessionKey, query string, ref *MessageReference) string {
	if session == nil || engine.team == nil {
		return ""
	}
	wanted := map[int]bool{}
	if ref != nil && ref.task != nil && !ref.task.unsure && ref.task.board > 0 {
		wanted[ref.task.board] = true
	} else {
		for _, match := range taskStateReference.FindAllStringSubmatch(query, -1) {
			id, _ := strconv.Atoi(match[1])
			wanted[id] = true
		}
	}
	session.mu.Lock()
	switching := session.HandoffFrom != ""
	session.mu.Unlock()
	items := checkpointItems(engine, sessionKey)
	var blocks []string
	for _, item := range items {
		if len(wanted) != 0 && !wanted[item.ID] {
			continue
		}
		if len(wanted) == 0 && len(items) > 1 && teamChatKey(sessionKey) == item.Chat {
			continue
		}
		name := fmt.Sprintf("task_checkpoint_%d", item.ID)
		session.mu.Lock()
		sent := session.TurnCtx != nil && session.TurnCtx.Once[name] != ""
		session.mu.Unlock()
		if sent && len(wanted) == 0 {
			continue
		}
		if !switching && len(wanted) == 0 {
			if _, err := os.Stat(checkpointPath(engine, item)); os.IsNotExist(err) {
				continue
			}
		}
		text, err := prepareCheckpoint(engine, item)
		if err != nil {
			slog.Warn("task checkpoint: recovery incomplete", "board", item.ID, "error", err)
		}
		if text != "" && session.takeOnce(name, sealAheadHash(text)) {
			blocks = append(blocks, text)
		}
	}
	if len(blocks) == 0 {
		return ""
	}
	return taskCheckpointHead + "仅供核对，转交意见不代表用户决定。以原件和本轮权威状态为准，不据此唤醒或重新派活。\n" + strings.Join(blocks, "\n") + "\n" + taskCheckpointEnd
}

func checkpointItems(engine *Engine, sessionKey string) []teamTaskBoardItem {
	if engine.dataDir == "" || sessionKey == "" || engine.team == nil {
		return nil
	}
	items, err := readTeamTaskBoardStrict(taskBoardDir(engine))
	if err != nil || len(items) == 0 {
		return nil
	}
	state, err := readTeamWorkspaceCheckState(teamWorkspacePath(engine.dataDir))
	if err != nil {
		slog.Warn("task checkpoint: state unavailable", "error", err)
		return nil
	}
	key := teamChatKey(sessionKey)
	isolator := engine.loadChannelIsolator()
	var active []teamTaskBoardItem
	for _, item := range items {
		if item.Probe || item.Halted || item.Paused != "" || item.PauseReq != "" || item.Backlog != "" || item.ReleaseHold != nil || item.DoneAt != "" || item.statusClosed() {
			continue
		}
		if item.Chat == "" {
			item.Chat = item.SK
		}
		if item.Chat == "" || (item.Chat != key && item.WS != key) || isolator.IsDenied(engine.name, item.Chat, nil) {
			continue
		}
		if task, known := state.Tasks[item.ID]; known || item.WS != "" {
			if !teamTaskInWork(task.State) || task.Chat != item.Chat || task.WS != item.WS || item.WS == "" {
				continue
			}
		} else if item.WSWas != "" || item.Ask != nil || item.WaitEvent {
			continue
		}
		active = append(active, item)
	}
	return active
}

func checkpointSource(engine *Engine, item teamTaskBoardItem) (string, string, error) {
	delivery := filepath.Join(engine.deliverDir(), strconv.Itoa(item.ID)+".json")
	var source strings.Builder
	fmt.Fprintf(&source, "%d\n%s\n%s\n%s\n%s\n%s\n%s\n%s\n%s", item.ID, item.Chat, item.At, item.Where, item.What, item.Status, item.Next, item.Bound, item.Post)
	for _, path := range []string{item.Where, delivery} {
		if !filepath.IsAbs(path) {
			continue
		}
		info, err := os.Stat(path)
		if os.IsNotExist(err) && path == delivery {
			continue
		}
		if err != nil {
			return "", "", err
		}
		if !info.Mode().IsRegular() {
			return "", "", fmt.Errorf("invalid task source %s", path)
		}
		fmt.Fprintf(&source, "\n%s %d %d", path, info.Size(), info.ModTime().UnixNano())
	}
	return sealAheadHash(source.String()), delivery, nil
}

func prepareCheckpoint(engine *Engine, item teamTaskBoardItem) (string, error) {
	source, delivery, err := checkpointSource(engine, item)
	if err != nil {
		return "", err
	}
	path := checkpointPath(engine, item)
	var saved taskCheckpoint
	if raw, err := os.ReadFile(path); err == nil && json.Unmarshal(raw, &saved) == nil && saved.Board == item.ID && saved.Chat == item.Chat && saved.Source == source && saved.Text != "" {
		return saved.Text, nil
	}
	var text strings.Builder
	fmt.Fprintf(&text, "#%d %s\n任务文件（含验收标准和停止条件）%s", item.ID, clipRunes(item.What, 180, false), item.Where)
	add := func(label, value string) {
		if value != "" {
			fmt.Fprintf(&text, "\n%s：%s", label, clipRunes(value, handoffEntryRunes, true))
		}
	}
	if filepath.IsAbs(item.Where) {
		raw, err := os.ReadFile(item.Where)
		if err != nil {
			return "", err
		}
		sections := map[string]string{}
		var section string
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, "#") && strings.HasPrefix(strings.TrimLeft(line, "#"), " ") {
				section = ""
				for _, name := range []string{userWordsHeading, "补充要求", "转交结果", "接着做", "决定", "未完成", "检查点", "产物", changeHeading} {
					if strings.HasPrefix(strings.TrimSpace(strings.TrimLeft(line, "#")), name) {
						section = name
						break
					}
				}
			} else if section != "" {
				sections[section] += line + "\n"
			}
		}
		words := strings.TrimSpace(sections[userWordsHeading])
		if len([]rune(words)) > 800 {
			words = clipRunes(words, 320, false) + "\n" + clipRunes(words, 480, true)
		}
		if words != "" {
			text.WriteString("\n用户原话（含后续补充，省略处见原件）：" + words)
		}
		for _, name := range []string{"补充要求", "转交结果", "接着做", "决定", "未完成", "检查点", "产物", changeHeading} {
			add("交接记录·"+name, strings.TrimSpace(sections[name]))
		}
	}
	var record struct {
		deliverRecord
		Product string `json:"product"`
	}
	if raw, err := os.ReadFile(delivery); err == nil {
		if err := json.Unmarshal(raw, &record); err != nil {
			return "", err
		}
		if deliverRecordID(record.ID, delivery) == item.ID && (record.Chat == "" || record.Chat == item.Chat) {
			add("已有产物", record.Product)
			if count := len(record.Approvals); count > 0 {
				last := record.Approvals[count-1]
				add("认可版本", last.File)
				add("用户认可原话", last.Quote)
			}
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	add("进度", item.Status)
	add("下一步", item.Next)
	add("原帖", item.Post)
	result := text.String()
	raw, err := json.Marshal(taskCheckpoint{Board: item.ID, Chat: item.Chat, Source: source, Text: result})
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o700)
	}
	if err == nil {
		err = AtomicWriteFile(path, raw, 0o600)
	}
	return result, err
}
