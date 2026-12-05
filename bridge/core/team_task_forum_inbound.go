package core

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// TaskForumReply is authenticated by the platform from the team's post map,
// never from a post title or the words in a message.
type TaskForumReply struct {
	Board    int
	Thread   string
	Chat     string
	Owned    bool
	prepared bool
}

func sameTaskForumPost(a, b *TaskForumReply) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Thread == b.Thread
}

// TaskForumInboundHandler is an optional capability of the platform's engine
// event handler. A known post is consumed by every bot and every bot gets a reply
// descriptor; the platform wakes a bot when the message @-s or replies to it
// (#2121), or when a person posts an unaddressed comment in the post whose owner
// is this bot (r.Owned). A thread of a task forum that is not a known post (one just opened, its
// post not saved yet) gets a descriptor with no Board and false.
type TaskForumInboundHandler interface {
	ResolveTaskForumReply(platform, guild, parent, thread string) (*TaskForumReply, bool)
}

// ChannelSessionKeyer preserves a platform's shared/per-user policy when a
// task post delivers a message to the task's originating conversation.
type ChannelSessionKeyer interface {
	SessionKeyFor(channelID, userID string) string
}

func (e *Engine) ResolveTaskForumReply(platform, guild, parent, thread string) (*TaskForumReply, bool) {
	if e.team == nil || thread == "" {
		return nil, false
	}
	// Read the saved post map without the task-post lock: every guild message comes through here,
	// and a sync pass holds that lock while it waits on Discord (agentm 11-24: messages stalled).
	s := e.taskForumReadSaved()
	board := 0
	chat := ""
	var matched *taskForumPostState
	for id, post := range s.Posts {
		if post != nil && post.Platform == platform && post.Guild == guild && post.Thread == thread {
			forum := post.Forum
			if forum == "" {
				forum = s.Forums[platform+":"+guild].ID
			}
			if forum == "" || (parent != "" && parent != forum) {
				return nil, false
			}
			board, _ = strconv.Atoi(id)
			chat = post.Chat
			matched = post
			break
		}
	}
	if board <= 0 {
		if taskForumHosts(&s, platform, guild, parent) {
			return &TaskForumReply{Thread: thread}, false
		}
		return nil, false
	}
	it := e.taskForumReplyItem(board)
	peerNames, hasPeers := taskForumPeerNames(e)
	owned := taskForumPostOwned(e.name, peerNames, hasPeers, e.isTeamLead(), matched, it)
	if it == nil {
		return &TaskForumReply{Board: board, Thread: thread, Owned: owned}, true
	}
	return &TaskForumReply{Board: board, Thread: thread, Chat: firstNonEmpty(chat, taskForumChat(*it)), Owned: owned}, true
}

// taskForumHosts reports whether channel is a saved task forum. A private channel that hosts posts
// as threads (Channel != "") is not one: its other threads are ordinary chat.
func taskForumHosts(s *taskForumState, platform, guild, channel string) bool {
	for key, f := range s.Forums {
		if channel != "" && strings.HasPrefix(key, platform+":") && f.GuildID == guild && f.ID == channel && f.Channel == "" {
			return true
		}
	}
	return false
}

// taskForumPeerNames: the bot projects running in this process besides e (hasPeers false when
// there is no relay manager to ask).
func taskForumPeerNames(e *Engine) (peerNames []string, hasPeers bool) {
	hasPeers = e.relayManager != nil
	if hasPeers {
		for _, peer := range e.taskForumPeers() {
			peerNames = append(peerNames, peer.name)
		}
	}
	return peerNames, hasPeers
}

// speaksForWork: of the bots that see one chat message, this engine is the one that acts on board
// item it for the bridge — the bot that handed it over (Dispatcher), else the lead. The same rule
// picks who answers in the item's task post (taskForumPostOwned). #2386: user replies to work
// 彩虹猫 handed over in her own channel were only forwarded by the lead (鲸鱼娘), so none went.
func speaksForWork(e *Engine, it *teamTaskBoardItem) bool {
	peerNames, hasPeers := taskForumPeerNames(e)
	return taskForumPostOwned(e.name, peerNames, hasPeers, e.isTeamLead(), nil, it)
}

// taskForumPostOwned reports whether this engine owns the task post for unaddressed
// human comments. Prefer the board item's dispatcher when it names a bot project;
// a human ID or missing/unknown dispatcher falls back to the post opener, then the lead.
func taskForumPostOwned(engineName string, peerNames []string, hasPeers, isLead bool, post *taskForumPostState, it *teamTaskBoardItem) bool {
	if it != nil {
		if disp := strings.TrimSpace(it.Dispatcher); taskForumBotOwner(engineName, peerNames, hasPeers, disp) {
			return disp == engineName
		}
	}
	if post != nil {
		if owner := strings.TrimSpace(post.Owner); taskForumBotOwner(engineName, peerNames, hasPeers, owner) {
			return owner == engineName
		}
	}
	return isLead
}

func taskForumBotOwner(engineName string, peerNames []string, hasPeers bool, project string) bool {
	if project == "" {
		return false
	}
	if project == engineName {
		return true
	}
	if hasPeers {
		for _, peerName := range peerNames {
			if peerName == project {
				return true
			}
		}
		return false
	}
	// Single-engine unit tests without a relay manager still distinguish bot project
	// names from numeric platform user IDs (human dispatchers).
	return strings.Trim(project, "0123456789") != ""
}

// Use the same placement as the post card, including historical board rows
// and released workspaces. Normalize Chat because taskForumChat prefers it.
func (e *Engine) taskForumReplyItem(board int) *teamTaskBoardItem {
	it := e.boardItemByID(board)
	if it != nil {
		place := e.teamTaskBoardPlacer()
		place.place(it)
		if strings.TrimSpace(it.Chat) != "" {
			it.Chat = teamChatKey(strings.TrimSpace(it.Chat))
		}
	}
	return it
}

// prepareTaskForumReply keeps conversation identity (the originating chat)
// separate from delivery identity (ReplyCtx remains the forum post).
//
// A message addressed to this bot (@ or reply to its message), or an unaddressed
// human comment in the post this bot owns (r.Owned && !AddressedOther), starts a turn.
func (e *Engine) prepareTaskForumReply(p Platform, msg *Message) bool {
	r := msg.TaskForum
	if msg.FromBot || msg.Recalled || msg.scheduledFrom != nil {
		return false
	}
	if !msg.Mentioned {
		if !r.Owned || msg.AddressedOther {
			return false
		}
		msg.Mentioned = true
	}
	if r.prepared {
		return true
	}
	it := e.taskForumReplyItem(r.Board)
	if it == nil || firstNonEmpty(r.Chat, taskForumChat(*it)) == "" {
		e.replyToAuthorizedMessage(p, msg, e.i18n.Tf(MsgTaskForumSourceMissing, r.Board))
		return false
	}
	r.Chat = firstNonEmpty(r.Chat, taskForumChat(*it))
	if IsChatDeniedForBot(e.dataDir, e.name, r.Chat, nil) {
		return false
	}
	it.Chat = r.Chat
	msg.SessionKey = r.Chat
	if keys, ok := p.(ChannelSessionKeyer); ok {
		msg.SessionKey = keys.SessionKeyFor(teamChannelID(r.Chat), msg.UserID)
	}
	msg.ChannelKey = teamChannelID(r.Chat)
	msg.ChannelID = msg.ChannelKey
	msg.AddressedOther = false
	msg.StopAll = false
	msg.ExtraContent = strings.TrimSpace(msg.ExtraContent + "\n" + e.taskForumReplyFacts(*it))
	r.prepared = true
	return true
}

func (e *Engine) taskForumReplyFacts(it teamTaskBoardItem) string {
	tag, state := taskForumTagOf(it, time.Now())
	if it.DoneAt != "" {
		tag, state = TaskForumTagDone, "已完成"
	}
	question := ""
	var latest time.Time
	if tag == TaskForumTagWaiting {
		for _, peer := range e.taskForumPeers() {
			peer.teamExit.mu.Lock()
			peer.loadAsksLocked()
			for _, ask := range peer.teamExit.asks {
				if ask.Board == it.ID && (question == "" || ask.At.After(latest)) {
					question, latest = strings.Join(ask.Forwarded, "\n"), ask.At
				}
			}
			peer.teamExit.mu.Unlock()
		}
	}
	if question == "" && tag == TaskForumTagWaiting {
		question = firstNonEmpty(it.askText, it.PauseWhy, it.Status)
	}
	if question == "" {
		question = it.askText // waiting on the lead: the same stored copy
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[任务帖事实，由桥提供]\n这是任务帖 #%d 里的真人回话，只针对这件活。\n任务：%s\n当前状态：%s（%s）\n谁在做：%s\n工作区：%s\n来源聊天频道：%s\n", it.ID, it.What, tag, state, it.Who, firstNonEmpty(it.WS, it.WSWas, "没有在用的工作区"), taskForumChat(it))
	if question != "" && tag != TaskForumTagWaiting {
		fmt.Fprintf(&b, "工作区的提问原文（主角色先定，没转给用户）：\n%s\n", question)
	} else if question != "" {
		fmt.Fprintf(&b, "等用户的问题原文：\n%s\n", question)
	}
	fmt.Fprintf(&b, "按用户这句话的意思，用现成命令处理，不从关键词机械判断：\n等用户答复：ws-handoff --resume %d \"<答复>\"，找空工作区接续。\n在做时补要求：ws-forward --id %d \"<补充要求>\"；需要立即打断再用 --interrupt。\n暂停/继续/关掉：board pause %d / board resume %d / board done %d <返工次数>（没返工写 0，大于 0 再加原因）。\n已完成又回话：视为这件活返工，只跑一条 ws-handoff --resume %d \"<返工要求>\"：它自己把这件从完成记录拿回来，再交给一个工作区；不要先 board resume。帖子重开由状态同步处理。\n执行后在本帖子回一句实际结果；命令失败说清原始原因和下一步，不声称已经办成。\n[/任务帖事实]", it.ID, it.ID, it.ID, it.ID, it.ID, it.ID)
	return b.String()
}
