package core

import (
	"context"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const secretaryDedupTTL = 2 * time.Minute

type secretaryRuntime struct {
	enabled atomic.Pointer[bool] // nil: local only, false: off, true: allow gate chat
	// After secretaryDedupTTL a retry follows the current board and configuration.
	seen MessageDedup
}

type secretaryAction int

const (
	secretaryPass secretaryAction = iota
	secretaryReply
	secretaryQueue
	secretaryDuplicate
)

// SetSecretary selects the channel front desk at startup and on configuration reload.
func SetSecretary(e *Engine, enabled *bool) { e.heard().secretary.enabled.Store(enabled) }

// Whole-message matches keep mixed requests ("进度如何，顺便改下文档") on the lead.
var (
	secretaryNumber     = regexp.MustCompile(`[#＃]([1-9][0-9]*)`)
	secretarySupplement = regexp.MustCompile(`^(?:(?:请|帮我|请帮我|再)?(?:补充|追加)(?:一下|下)?\s*(?:给|到|关于)?\s*(?:事项|任务)?\s*[#＃][1-9][0-9]*|(?:给|为)?\s*(?:事项|任务)?\s*[#＃][1-9][0-9]*\s*(?:再)?(?:补充|追加))`)
	secretaryStatus     = regexp.MustCompile(`(?i)^(?:(?:请问|看下|看看|查一下|汇报一下|说说)?(?:大家|你们|你)?(?:现在|目前|当前)?(?:任务|工作|整体|项目)?(?:(?:进度|进展)(?:如何|怎么样了?|咋样了?|呢|到哪了|到哪一步了)?|在做什么|在忙什么|做得?怎么样了?|做到哪了|做到哪一步了|有哪些任务|有几件事在做)|status|progress(?: update)?)$`)
	secretaryChat       = regexp.MustCompile(`(?i)^(?:你好呀?|在吗|早上好|晚上好|晚安|谢谢(?:你)?|辛苦了|讲个笑话|hi|hello|thanks|how are you|什么是[\p{Han}a-z0-9 +.-]{1,28}|what is [a-z0-9 +.-]{1,36})$`)
	secretaryControl    = regexp.MustCompile(`(?i)^(?:先|请|你|你先|你现在|请先)?(?:停|暂停|取消|中止|终止|别|不要|改成|继续|恢复|补充|重来|撤回|换|切换|纠正|纠偏|不对|错了|搞错|我说的|不是|我要的是|stop\b|pause\b|cancel\b|resume\b)`)
)

// secretaryRoute runs before busy-turn insertion. The lead keeps its original
// session, lock and queue. Only a standalone answer consumes the user's message.
func secretaryRoute(e *Engine, msg *Message, session *Session, g *gateState) (secretaryAction, string) {
	if e.team == nil {
		return secretaryPass, ""
	}
	front := &e.heard().secretary
	mode := front.enabled.Load()
	if !msg.Mentioned || !msg.steersWork() || msg.AddressedOther || msg.AddressedElsewhere ||
		msg.IsPermissionResponse || msg.Reference != nil || msg.panelTarget != nil || msg.inputTurn != nil || msg.externalInput != nil ||
		msg.Location != nil || len(msg.gateParts) != 0 || msg.burstDone || msg.freshRetried || msg.resumedFrom != "" || turnTriggerOf(msg) != TurnTriggerUser {
		return secretaryPass, ""
	}
	hasMedia := len(msg.Images)+len(msg.Files) != 0 || msg.FromVoice || msg.ExtraContent != ""
	text := strings.TrimRight(localGateText(userTextOf(msg)), "？?")
	if (text == "" && !hasMedia) || strings.HasPrefix(text, "/") || isLocalStopWord(text) || isLocalRedirect(text) {
		return secretaryPass, ""
	}
	supplement := secretarySupplement.MatchString(text)
	if !supplement && secretaryControl.MatchString(text) {
		return secretaryPass, ""
	}
	query := text
	requested := 0
	if ids := secretaryNumber.FindAllStringSubmatch(text, 2); len(ids) == 1 {
		query = strings.TrimSpace(strings.Replace(text, ids[0][0], "", 1))
		query = strings.TrimSpace(strings.TrimPrefix(query, "的"))
		requested, _ = strconv.Atoi(ids[0][1])
	}
	status := !hasMedia && secretaryStatus.MatchString(query)
	if !status && !supplement {
		requested = 0
	}
	chat := mode != nil && g != nil && !hasMedia && secretaryChat.MatchString(text)
	if !e.isTeamLead() {
		return secretaryPass, ""
	}
	// Check for a redelivery before a config reload or a board change can
	// send a previously accepted message into an unrelated running turn.
	seenKey := msg.SessionKey + "\x00" + msg.MessageID
	if msg.MessageID != "" && front.seen.check(seenKey, secretaryDedupTTL, false) {
		return secretaryDuplicate, ""
	}
	// Disabled mode must not consume a new message. The duplicate check above
	// still protects a message that was already handled before a config reload.
	if mode != nil && !*mode {
		return secretaryPass, ""
	}
	// A chat-shaped message remains ordinary traffic unless explicit chat mode
	// and a gate are enabled. A busy ordinary work request still uses the
	// secretary queue path to preserve the original main-model queue.
	if !status && !chat && !supplement && !session.Busy() {
		return secretaryPass, ""
	}
	active, summary, item := secretaryBoardFor(e, msg.SessionKey, requested)
	if active < 3 {
		return secretaryPass, ""
	}
	if msg.MessageID != "" && front.seen.check(seenKey, secretaryDedupTTL, true) {
		return secretaryDuplicate, ""
	}
	if requested > 0 {
		if summary == "" {
			return secretaryReply, e.i18n.Tf(MsgSecretaryMissing, requested)
		}
		if status {
			return secretaryReply, summary
		}
		// Queue only this message. Plain th say also forwards channel history
		// and may inject into the active turn. --user restarts the target.
		// Keep attachments and unconfirmed handoffs intact in the lead queue.
		if !hasMedia && item != nil && item.wsActive && speaksForWork(e, item) {
			chat := normSecretaryChatKey(msg.SessionKey)
			h, ok := e.TeamHandoffOf(item.WS, "", time.Time{})
			if ok && h.Board == requested && !h.At.IsZero() && !h.At.After(boundTime(item)) && teamHandoffOpen(h) && normSecretaryChatKey(h.Chat) == chat {
				_, err := e.runLeadScript(chat, "th", "say", "--secretary", item.WS, item.Bound, teamHandoffID(h), strconv.Itoa(requested), userTextOf(msg))
				if err == nil {
					return secretaryReply, e.i18n.Tf(MsgSecretaryQueued, requested)
				}
				slog.Warn("secretary: could not relay supplement, keeping original message", "board_item", requested, "error", err)
			}
		}
		return secretaryQueue, ""
	}
	if status {
		return secretaryReply, e.i18n.Tf(MsgSecretarySummary, active) + "\n" + summary
	}
	if chat {
		ctx, cancel := context.WithTimeout(e.ctx, 3*time.Second)
		defer cancel()
		var reply struct {
			Answer string `json:"answer"`
		}
		req := map[string]string{"session_key": msg.SessionKey, "bot": g.bot(), "content": text}
		if err := g.post(ctx, "/secretary", req, &reply); err == nil && strings.TrimSpace(reply.Answer) != "" {
			return secretaryReply, strings.TrimSpace(reply.Answer)
		}
	}
	// No second consumer on a timeout. The normal queue will deliver the original
	// message when the lead is free, without steering the task it is working on.
	return secretaryQueue, ""
}

// Read the task and latest claim together. A slot can be reused even by the same task.
func (e *Engine) currentSupplement(job *TimerJob) bool {
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	if err != nil {
		slog.Warn("secretary: cannot verify handoff", "error", err)
		return false
	}
	ws := teamChatKey(job.SessionKey)
	claims := st.Handoffs[ws]
	task, ok := st.Tasks[job.SupplementBoard]
	if !ok || !teamTaskInWork(task.State) || task.WS != ws || len(claims) == 0 {
		return false
	}
	h := claims[len(claims)-1]
	return h.Board == job.SupplementBoard && teamHandoffOpen(h) && job.TaskHandoff != "" && teamHandoffID(h) == job.TaskHandoff
}
