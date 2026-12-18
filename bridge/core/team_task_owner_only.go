package core

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// A workspace's task belongs to the role it was handed to (the handoff's Owner), not to whoever is
// called there. 11-27 #2094 (工作区6): 彩虹猫 worked the task; her progress quoted a test line with
// 鲸鱼娘's and 橘's @, both were woken, 橘 was cooling so the bridge handed the "mention" to 龙娘
// as work, and 龙娘 merged and handed the task back before 彩虹猫 had put it on line — the
// handback was refused at acceptance and the task ran a second round. Three gates now hold the
// task to its owner: another bot's @ in the workspace wakes no one but the owner (addresseeOf),
// a quota reassign does not hand on a mention in a workspace (quotaReassignMention), and only the
// owner hands the task back (WorkspaceExit).

// ErrWorkspaceExitNotOwner: the caller of the exit command is not the role working the task.
var ErrWorkspaceExitNotOwner = errors.New("the task in this workspace is not yours; only the role it was handed to hands it back")

// workspaceNonOwnerHintCooldown bounds repeated non-owner mention hints per sender and target
// within a workspace task, preventing bot-to-bot notice loops.
// 来源：沿用 anti_spin.go antiSpinWindow（同频道防循环时间窗）
const workspaceNonOwnerHintCooldown = antiSpinWindow

var workspaceMentionHints = struct {
	mu      sync.Mutex
	msgSeen map[string]time.Time
	sentAt  map[string]time.Time
}{
	msgSeen: map[string]time.Time{},
	sentAt:  map[string]time.Time{},
}

// ownsHandoff: e is the role working handoff h — its Owner, the primary role when it names none,
// or, when the owner is a person, the role that handed it off (as worksWorkspaceTask decides).
func ownsHandoff(e *Engine, p Platform, plat string, h TeamHandoff) bool {
	if e.watchOwns(p, h.Owner) {
		return true
	}
	return e.watchOwnerIsPerson(plat, h.Chat, h.Owner) && e.watchSender(h) == e
}

// workspaceOpenHandoff returns the handoff in work in workspace session: the one of task-board
// item board when board > 0, else the newest. false: none is in work there.
func workspaceOpenHandoff(e *Engine, session string, board int) (TeamHandoff, bool) {
	if e == nil || e.dataDir == "" || session == "" {
		return TeamHandoff{}, false
	}
	key := teamChatKey(session)
	teamWorkspaceStore.mu.Lock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	teamWorkspaceStore.mu.Unlock()
	if err != nil {
		slog.Error("team workspace: state unreadable", "channel", key, "error", err)
		return TeamHandoff{}, false
	}
	var out TeamHandoff
	found := false
	for _, h := range st.Handoffs[key] {
		if !teamHandoffOpen(h) || (board > 0 && h.Board != board) {
			continue
		}
		out, found = h, true
	}
	return out, found
}

// workspaceNonOwnerHandoff returns the active handoff and platform name when session is an
// occupied workspace and e is not the role working it.
func workspaceNonOwnerHandoff(e *Engine, p Platform, session string, board int) (TeamHandoff, string, bool) {
	h, ok := workspaceOpenHandoff(e, session, board)
	if !ok {
		return TeamHandoff{}, "", false
	}
	plat, _, _ := strings.Cut(teamChatKey(session), ":")
	if p == nil {
		p = e.lookupReadyPlatform(plat)
	}
	if ownsHandoff(e, p, plat, h) {
		return TeamHandoff{}, "", false
	}
	return h, plat, true
}

// notWorkspaceOwner: session is a workspace with a task in work and e is not the role working it.
func notWorkspaceOwner(e *Engine, p Platform, session string, board int) bool {
	_, _, ok := workspaceNonOwnerHandoff(e, p, session, board)
	return ok
}

func resetWorkspaceMentionHints(sessionKey string) {
	chatKey := teamChatKey(sessionKey)
	if chatKey == "" {
		return
	}
	prefix := chatKey + "\x00"
	workspaceMentionHints.mu.Lock()
	for k := range workspaceMentionHints.sentAt {
		if strings.HasPrefix(k, prefix) {
			delete(workspaceMentionHints.sentAt, k)
		}
	}
	workspaceMentionHints.mu.Unlock()
}

func claimWorkspaceNonOwnerNotice(e *Engine, chatKey, handoffID string, msg *Message, now time.Time) bool {
	sender := strings.TrimSpace(msg.UserID)
	if sender == "" {
		sender = strings.TrimSpace(msg.UserName)
	}
	cooldownKey := chatKey + "\x00" + e.dataDir + "\x00" + handoffID + "\x00" + e.name + "\x00" + sender
	msgKey := ""
	if msg.MessageID != "" {
		msgKey = e.dataDir + "\x00" + e.name + "\x00" + chatKey + "\x00" + msg.MessageID
	}

	workspaceMentionHints.mu.Lock()
	defer workspaceMentionHints.mu.Unlock()
	for k, t := range workspaceMentionHints.msgSeen {
		if now.Sub(t) > workspaceNonOwnerHintCooldown {
			delete(workspaceMentionHints.msgSeen, k)
		}
	}
	for k, t := range workspaceMentionHints.sentAt {
		if now.Sub(t) > workspaceNonOwnerHintCooldown {
			delete(workspaceMentionHints.sentAt, k)
		}
	}
	if msgKey != "" {
		if _, seen := workspaceMentionHints.msgSeen[msgKey]; seen {
			return false
		}
	}
	if last, ok := workspaceMentionHints.sentAt[cooldownKey]; ok && now.Sub(last) < workspaceNonOwnerHintCooldown {
		return false
	}
	if msgKey != "" {
		workspaceMentionHints.msgSeen[msgKey] = now
	}
	workspaceMentionHints.sentAt[cooldownKey] = now
	return true
}

func workspaceRoleLabel(e *Engine) string {
	disp := strings.TrimSpace(e.DisplayName())
	if disp == "" || disp == e.name {
		return e.name
	}
	return disp + " / " + e.name
}

// noticeWorkspaceNonOwnerCall posts one non-mentioning relay hint in the workspace channel when
// a teammate's @ to a non-owner role is dropped as AddrOther, and wakes the workspace owner once
// when the owner itself initiated the mention.
func noticeWorkspaceNonOwnerCall(e *Engine, p Platform, msg *Message) {
	if e == nil || p == nil || msg == nil || !msg.Mentioned || !msg.FromBot {
		return
	}
	if _, ok := ownerWorkspacePermissionNotice(e, p, msg); ok {
		return
	}
	h, plat, ok := workspaceNonOwnerHandoff(e, p, msg.SessionKey, 0)
	if !ok {
		return
	}
	chatKey := teamChatKey(msg.SessionKey)
	handoffID := teamHandoffID(h)
	if !claimWorkspaceNonOwnerNotice(e, chatKey, handoffID, msg, time.Now()) {
		return
	}
	who := workspaceRoleLabel(e)
	hint := e.i18n.Tf(MsgWorkspaceNonOwnerMentionHint, who, e.name)
	if !e.noticeKeptOut(p, msg.ReplyCtx, hint) {
		e.send(p, msg.ReplyCtx, hint)
	}
	wakeWorkspaceOwnerOnNonOwnerMention(e, plat, chatKey, handoffID, h, msg, who)
}

func wakeWorkspaceOwnerOnNonOwnerMention(e *Engine, plat, chatKey, handoffID string, h TeamHandoff, msg *Message, who string) {
	if msg.UserID == "" {
		return
	}
	var owner *Engine
	for _, peer := range e.watchEngines() {
		if peer == nil || peer == e {
			continue
		}
		pp := peer.lookupReadyPlatform(plat)
		if pp == nil {
			pp = peer.platformForName(plat)
		}
		if pp == nil || !ownsHandoff(peer, pp, plat, h) {
			continue
		}
		if sp, ok := pp.(SelfMentioner); ok && watchOwnerID(sp.SelfMention()) == watchOwnerID(msg.UserID) {
			owner = peer
		}
		break
	}
	if owner == nil || owner.timerScheduler == nil {
		return
	}
	jobID := ""
	if msg.MessageID != "" {
		sum := sha256.Sum256([]byte(chatKey + "\x00" + handoffID + "\x00" + e.name + "\x00" + msg.MessageID))
		jobID = fmt.Sprintf("ws-mention-%x", sum[:10])
	} else {
		jobID = GenerateTimerID()
	}
	silent := true
	job := &TimerJob{
		ID:           jobID,
		Project:      owner.name,
		SessionKey:   chatKey,
		ScheduledAt:  time.Now(),
		Prompt:       owner.i18n.Tf(MsgWorkspaceNonOwnerMentionWake, who, e.name),
		Description:  "workspace non-owner mention hint",
		Silent:       &silent,
		Forward:      true,
		InjectIfBusy: true,
		TaskHandoff:  handoffID,
		CreatedAt:    time.Now(),
	}
	if err := owner.timerScheduler.addJob(job, true); err != nil {
		slog.Warn("team workspace: queue owner wake for non-owner mention failed", "owner", owner.name, "target", e.name, "error", err)
	}
}
