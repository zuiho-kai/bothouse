package core

import (
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Restart drain (#2481). Installing a new bridge used to restart it at once, killing every
// turn running in every channel (12-07 15:47–15:53: four installs, four restarts, one channel
// interrupted three times). safe-restart now writes a drain mark before it restarts: while
// the mark is valid no new turn starts — a message that would start one, or that waits behind
// a running turn, is written to the turn journal as held — and safe-restart restarts only once
// the running turns have ended (their replies sent). The next process sends the held messages
// as the turns they would have been (turn_resume.go). The mark carries a deadline, so a
// safe-restart that died never leaves the bridge holding messages; a new process clears it.

// RestartDrainPath is the drain mark under the data dir; its content is the unix deadline.
func RestartDrainPath(dataDir string) string {
	return filepath.Join(dataDir, "run", "restart-drain")
}

// restartDrainActive reports whether the drain mark exists and its deadline has not passed.
func restartDrainActive(dataDir string) bool {
	if dataDir == "" {
		return false
	}
	b, err := os.ReadFile(RestartDrainPath(dataDir))
	if err != nil {
		return false
	}
	sec, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return err == nil && time.Now().Unix() < sec
}

// restartHolding: no new turn starts in this process — it drains for a restart, or it retired
// and only finishes the turns it has (handover.go).
func restartHolding(e *Engine) bool {
	return ProcessRetiring() || restartDrainActive(e.dataDir)
}

// ClearRestartDrain removes the drain mark; a starting process calls it before any turn runs.
func ClearRestartDrain(dataDir string) {
	if err := os.Remove(RestartDrainPath(dataDir)); err == nil {
		slog.Info("restart drain: cleared the mark left by the previous process")
	}
}

// holdForRestart writes messages that would start a turn while the bridge drains as one held
// journal entry per chat (appended to when more arrive); the next process runs them.
func holdForRestart(e *Engine, base TurnJournalEntry, msgs, ids []string) bool {
	if !holdJournaled(e, base, msgs, ids) {
		return false
	}
	slog.Info("restart drain: held a turn until the restart", "project", e.name, "key", base.InteractiveKey, "messages", len(msgs))
	return true
}

// holdJournaled writes the held journal entry; callers log why they hold.
func holdJournaled(e *Engine, base TurnJournalEntry, msgs, ids []string) bool {
	j := e.turnJournalStore()
	if j == nil || len(msgs) == 0 {
		return false
	}
	base.Project = e.name
	base.AgentType = e.agentTypeName()
	if err := j.Hold(base, msgs, ids); err != nil {
		slog.Warn("restart drain: hold failed", "key", base.InteractiveKey, "error", err)
		return false
	}
	return true
}

// holdMessageForRestart holds msg instead of starting its turn. Input turns (a caller waits on
// them) and relays (another bot waits) still run.
func holdMessageForRestart(e *Engine, msg *Message, interactiveKey, workspaceDir string, session *Session) bool {
	if msg == nil || msg.inputTurn != nil || !restartHolding(e) {
		return false
	}
	trigger := turnTriggerOf(msg)
	if trigger == "relay" || trigger == "relay_task" || trigger == TurnTriggerHeartbeat {
		return false
	}
	if keepResumed(e, msg.resumedFrom) {
		msg.restartHeld = true
		return true
	}
	en := TurnJournalEntry{SessionKey: msg.SessionKey, InteractiveKey: interactiveKey, WorkspaceDir: workspaceDir,
		Platform: msg.Platform, Trigger: trigger, TimerJobID: msg.timerJobID, Supplement: msg.supplement, MessageID: msg.MessageID, CronPin: msg.cronPin}
	if session != nil {
		en.AgentSessionID = session.GetAgentSessionID()
	}
	var ids []string
	if msg.MessageID != "" {
		ids = []string{msg.MessageID}
	}
	held := heldWithSender(e, msg.Content, msg.UserID, msg.UserName, msg.Platform, msg.SessionKey, msg.ChannelKey)
	if !holdForRestart(e, en, []string{held}, ids) {
		return false
	}
	msg.restartHeld = true
	return true
}

// holdQueuedForRestart holds the messages queued behind a turn that just ended.
func holdQueuedForRestart(e *Engine, queued []queuedMessage, interactiveKey, workspaceDir string) {
	if len(queued) == 0 {
		return
	}
	q0 := queued[0]
	en := TurnJournalEntry{SessionKey: q0.msgSessionKey, InteractiveKey: interactiveKey, WorkspaceDir: workspaceDir,
		Platform: q0.msgPlatform, Trigger: q0.turnTrigger, TimerJobID: q0.timerJobID, MessageID: q0.messageID}
	if en.Trigger == "" {
		en.Trigger = TurnTriggerUser
	}
	var msgs, ids []string
	for _, q := range queued {
		for _, c := range q.contextBefore {
			ids = append(ids, c.messageID)
			msgs = append(msgs, heldWithSender(e, withVoiceNote(c.content, c.fromVoice && !c.voiceMarked), c.userID, c.userName, c.msgPlatform, c.msgSessionKey, c.channelKey))
		}
		if keepResumed(e, q.resumedFrom) {
			continue
		}
		ids = append(ids, q.messageID)
		msgs = append(msgs, heldWithSender(e, withVoiceNote(q.content, q.fromVoice && !q.voiceMarked), q.userID, q.userName, q.msgPlatform, q.msgSessionKey, q.channelKey))
	}
	if len(msgs) > 0 && !holdForRestart(e, en, msgs, ids) {
		slog.Error("restart drain: queued messages could not be held; they are lost", "key", interactiveKey, "count", len(msgs))
	}
}

// heldWithSender keeps who sent a held message on the message itself (#2505). After the restart
// the held messages go out as one timer turn, whose header names the timer, not the senders: a
// teammate's message held there was read as the user's words by the handoff export
// (contrib/lead/_source.py) and put at the top of a workspace handoff as the user's new goal.
func heldWithSender(e *Engine, content, userID, userName, platform, sessionKey, channelKey string) string {
	if strings.HasPrefix(content, "[bothouse sender_id=") {
		return content
	}
	return e.buildSenderPrompt(content, userID, userName, platform, sessionKey, channelKey)
}

// buildHeldTurnPrompt is what a held turn sends after the restart: the held messages as they
// were (one message is sent unchanged), after anything an older entry on the chat folded in.
func buildHeldTurnPrompt(en TurnJournalEntry) string {
	msgs := append(append([]string{}, en.QueuedMessages...), en.HeldMessages...)
	if len(msgs) == 1 {
		return msgs[0]
	}
	var b strings.Builder
	b.WriteString("（桥重启前发来、等重启后处理的消息，按顺序，一并处理）")
	for i, m := range msgs {
		b.WriteString("\n\n" + strconv.Itoa(i+1) + ". " + m)
	}
	return b.String()
}
