package core

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// dispatchChatWork consumes a message the chat gate has already selected for a
// workspace. Even if the handoff fails, do not start a chat turn for it.
func dispatchChatWork(e *Engine, p Platform, msg *Message) bool {
	fail := func(reason string, err error) bool {
		slog.Warn("chat workspace dispatch unconfirmed", "project", e.name, "session", msg.SessionKey, "msg_id", msg.MessageID, "reason", reason, "error", err)
		e.replyToAuthorizedMessage(p, msg, "工作区交接未确认，"+reason+"。聊天区没有执行这项工作。")
		return true
	}
	chat := chatOf(msg.SessionKey)
	channel := sessionChannel(chat)
	words := strings.TrimSpace(userTextOf(msg))
	if e.dataDir == "" || e.teamStatusDir() == "" || channel == "" || chat != p.Name()+":"+channel ||
		(msg.ChannelID != "" && msg.ChannelID != channel) || msg.MessageID == "" || words == "" {
		return fail("缺少可核对的频道或消息", nil)
	}

	// One claim per platform message across restarts and team members. Never
	// resubmit an ambiguous timeout: th may already have woken the workspace.
	dir := filepath.Join(e.dataDir, "collaboration", "chat-dispatch")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fail("无法保存任务", err)
	}
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fail("无法定位任务目录", err)
	}
	key := sha256.Sum256([]byte(chat + "\x00" + msg.MessageID))
	path := filepath.Join(dir, fmt.Sprintf("%x.md", key))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if os.IsExist(err) {
		slog.Info("chat workspace duplicate skipped", "session", chat, "msg_id", msg.MessageID)
		return true
	}
	if err != nil {
		return fail("无法保存任务", err)
	}
	_, err = fmt.Fprintf(f, "## 用户原话\n%s\n\n## 验收标准\n按原话逐项交回结果和可核实的证据。\n\n## 停止条件\n涉及未授权操作或范围不清时先停下提问。达到原话要求即交回。\n", words)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return fail("任务文件写入失败", errors.Join(err, closeErr))
	}
	title := truncateRunes(quietText(strings.Join(strings.Fields(words), " ")), 60)
	if strings.HasPrefix(title, "--") {
		title = "任务 " + title
	}
	_, err = e.runLeadScript(msg.SessionKey, "th", "give", "--notes", path, "--tier", "normal", "--chat-message", msg.MessageID, title)
	if err != nil {
		return fail("派活命令未成功返回", err)
	}
	// A successful exit alone is not a receipt. th resolves the notes path,
	// rebinds the board row, and must wake the workspace before returning.
	for _, it := range readTeamTaskBoard(e.teamStatusDir()) {
		if it.ID <= 0 || it.Chat != chat || it.Where != path || it.Bound == "" || it.WS == chat ||
			!strings.HasPrefix(it.WS, p.Name()+":") || sessionChannel(it.WS) == "" {
			continue
		}
		e.noteReplyTask(msg.MessageID, it.ID)
		reply := *msg
		if recorder, ok := p.(SentMessageRecorder); ok {
			reply.ReplyCtx = recorder.RecordSentMessages(msg.ReplyCtx, func(id string) { e.noteReplyTask(id, it.ID) })
		}
		slog.Info("chat work dispatched", "project", e.name, "session", chat, "msg_id", msg.MessageID, "board", it.ID, "workspace", it.WS)
		e.replyToAuthorizedMessage(p, &reply, fmt.Sprintf("已交给工作区，任务 #%d。", it.ID))
		return true
	}
	return fail("没有查到对应的工作区回执", nil)
}
