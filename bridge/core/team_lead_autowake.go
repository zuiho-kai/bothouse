package core

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// The lead is woken by the bridge, not by its own memory (user 2026-11-25 「这种问题修根因 我明明强调了
// 也不主动去设置定时唤醒或者其它的」「我给你的指令 明明让你续任务，你也不续？」).
//
// Before this, a ② stop was only posted to the chat and the workspace was nudged; nothing ran a
// turn of the chat's lead, so carrying on depended on the lead having armed a timer itself. Each
// way in below is one silent turn of the lead in that chat (queued like a workspace handback, held
// while the user is talking, queueChatLeadTurn):
//
//   - every ② stop of a chat's item also wakes that chat's lead with the item and where it stopped;
//   - a stuck item (handed out, no progress) is not a ② (#1993: the lead's business, not the
//     user's), so it wakes the lead once per stuck binding, without a post;
//   - keep-running (keep_running, default on; board keep-running on|off per chat): when a chat's
//     work has all finished or stopped for keepRunningAfter, the lead is woken once to dispatch
//     the next task or wrap up, and not again until that chat has work in progress and runs out
//     again (user 2026-11-25 「这持续推进是不是得默认开启啊，你这个做法任务弄完也会停吧」: no turns burnt
//     on an idle chat).

// teamKeepRunningFile: per-chat overrides of keep_running, written by board keep-running (board.py).
const teamKeepRunningFile = "keep-running.json"

// keepRunningAfter: how long a chat's work must have run out before its lead is woken, so a
// handover between two tasks is not taken for the end of the work.
// 沿用 the */20 patrol cron leads armed by hand for the same job before this switch.
var keepRunningAfter = 20 * time.Minute

// SetKeepRunning wires the project's keep_running switch (default on).
func (e *Engine) SetKeepRunning(on bool) { e.keepRunningOn.Store(on) }

// leadAutowakeHook: tests see the turns here instead of queueing them on a platform.
var leadAutowakeHook func(e *Engine, chat, desc, prompt string, board int) bool

// leadAutowake queues one lead turn in chat.
func leadAutowake(e *Engine, chat, desc, prompt string, board int) bool {
	if leadAutowakeHook != nil {
		return leadAutowakeHook(e, chat, desc, prompt, board)
	}
	plat, id, ok := strings.Cut(chat, ":")
	if !ok {
		return false
	}
	p := e.platformForName(plat)
	if p == nil {
		slog.Warn("team lead autowake: platform not ready", "chat", chat)
		return false
	}
	return e.queueChatLeadTurn(p, id, "", desc, prompt, board, nil)
}

type keepRunningOverride struct {
	On    *bool  `json:"on,omitempty"` // absent: on (the first version of the file only listed chats switched on)
	Since string `json:"since,omitempty"`
}

func (o keepRunningOverride) on() bool { return o.On == nil || *o.On }

// readKeepRunning: chat → its override. Missing or unreadable file: none.
func readKeepRunning(dir string) map[string]keepRunningOverride {
	out := map[string]keepRunningOverride{}
	b, err := os.ReadFile(filepath.Join(dir, teamKeepRunningFile))
	if err != nil {
		return out
	}
	if err := json.Unmarshal(b, &out); err != nil {
		slog.Warn("team lead autowake: bad keep-running file", "error", err)
		return map[string]keepRunningOverride{}
	}
	return out
}

// stopWakesLead: a ② stop the lead has to act on. A pause with a scheduled re-dispatch
// (WaitUntil) carries on by itself; a pause someone ordered with board pause (Halted, e.g.
// 「先别做，等某人看一下」, #1990) waits for that person, not for the lead to carry it on.
// A pause that does not need the user does not use this: wakeForStop wakes the dispatcher.
func stopWakesLead(it teamTaskBoardItem) bool {
	return it.WaitUntil == 0 && !(it.Halted && it.Paused != "")
}

// wakeForStop wakes whoever should pick up a ②. A pause that waits on the user is already on
// the ① list, so it is not woken again. A pause whose reason only the user can decide (外发、删除、
// 换方向、花钱) still wakes the lead, unless someone ordered the stop. Every other pause wakes the
// dispatcher on that role's own timer (wakeNamed). leadAutowake would retarget the team lead.
// A halted pause still wakes: the dispatcher closes it, the user is not asked.
func wakeForStop(e *Engine, it teamTaskBoardItem, chat, text string) bool {
	if pauseNeedsUser(it) {
		if it.waitsUser() || !stopWakesLead(it) {
			return true
		}
		return leadAutowake(e, chat, "停摆唤醒 #"+strconv.Itoa(it.ID), stopLeadPrompt(it, text), it.ID)
	}
	who := e
	note := ""
	if plat, _, ok := strings.Cut(chat, ":"); ok {
		if acc := e.reportAcceptor(plat, &it); acc != nil {
			who = acc
			if disp := strings.TrimSpace(it.Dispatcher); disp != "" && acc.name != disp {
				note = "派活方 " + chatStopWho(it) + " 这轮没在，改由你收口。"
			}
		}
	}
	return wakeNamed(who, chat, "停摆唤醒 #"+strconv.Itoa(it.ID), stopDispatcherPrompt(it, text, note), it.ID)
}

// wakeNamed queues one silent turn on e itself. leadAutowake always retargets the team lead
// (queueChatLeadTurn → currentLead), so a dispatcher who is not the lead never ran. Same timer
// job as that door, no new scheduler. Falls back to the lead when e cannot speak here.
func wakeNamed(e *Engine, chat, desc, prompt string, board int) bool {
	if leadAutowakeHook != nil {
		return leadAutowakeHook(e, chat, desc, prompt, board)
	}
	plat, id, ok := strings.Cut(chat, ":")
	if !ok || e == nil || e.timerScheduler == nil {
		return leadAutowake(e, chat, desc, prompt, board)
	}
	p := e.platformForName(plat)
	if p == nil {
		return leadAutowake(e, chat, desc, prompt, board)
	}
	silent := true
	job := &TimerJob{
		ID:            GenerateTimerID(),
		Project:       e.name,
		SessionKey:    p.Name() + ":" + id,
		ScheduledAt:   time.Now(),
		Prompt:        prompt,
		Description:   desc,
		Silent:        &silent,
		WaitUserQuiet: true,
		ReplyBoard:    board,
		CreatedAt:     time.Now(),
	}
	if err := e.timerScheduler.AddJob(job); err != nil {
		slog.Error("team stop wake: queue dispatcher turn failed", "project", e.name, "error", err)
		return false
	}
	return true
}

func stopDispatcherPrompt(it teamTaskBoardItem, text, note string) string {
	return fmt.Sprintf("[停摆唤醒] 本频道任务板 #%d 停了，桥已把下面这条贴进本频道，不用再贴：\n%s\n\n"+
		"这件不用用户定。你是派活方（%s），这一轮你收口：写出阶段结论（现在能定什么、还缺什么、下一棒是谁），自己决定接着派还是收口。"+
		"%s还在跑同一目标的角色，在频道里 @ 对方，把这条阶段结论同步过去，不要等用户转述。"+
		"处理完一两句说清你怎么办的；确实不用动就回 NO_REPLY。", it.ID, text, chatStopWho(it), note)
}

func stopLeadPrompt(it teamTaskBoardItem, text string) string {
	return fmt.Sprintf("[停摆唤醒] 本频道任务板 #%d 停了，桥已把下面这条贴进本频道，不用再贴：\n%s\n\n"+
		"你是主角色，这一轮把它接上：看这一项的工作区和交回，干完没交回就催它交，卡在环境或外部就换路或改派，确实做不下去就派下一件。"+
		"工作区已经放回的，先看它在后台或远端跑的东西还在不在、出没出结果，再 th again %d \"<接着做什么>\" 接上。"+
		"用户叫停的、要花钱部署重启的先问用户。处理完一两句说清你怎么办的；确实不用动就回 NO_REPLY。", it.ID, text, it.ID)
}

func keepRunningPrompt() string {
	return fmt.Sprintf("[持续推进] 本频道任务板上的活都做完或都停了，已经 %d 分钟没有在做的活。"+
		"这是这一轮活做完后唯一的一次叫醒：按用户在本频道的原话，从最近的用户要求、任务板待办、上一件的交回里定下一件，直接派出去；"+
		"没有可派的就跟用户说一句做完了、等什么，或回 NO_REPLY。之后频道没新活桥不再叫你。用户叫停的、要花钱部署重启的先问用户；"+
		"用户不要这个频道续派就 board keep-running off。", int(keepRunningAfter/time.Minute))
}

// keepArm: a chat whose work may run out and wake its lead. Idle: when it was first seen with
// nothing in work (zero while work is in progress).
type keepArm struct {
	Idle time.Time `json:"idle,omitzero"`
}

// keepRunningWorkActive reports whether chat currently has active execution or live
// in-flight verification. Unlike teamTaskBoardLive (which keeps returned cards visible on
// the pinned summary card), stale returned items, stage-released steps, and idle container
// or waiting cards (goals without an active workspace, deploy/release holds, dependency-only
// rows, queued steps, user/release waits, or closed-status rows) must not indefinitely block
// keep-running from waking the lead once after keepRunningAfter.
func keepRunningWorkActive(e *Engine, items []teamTaskBoardItem, chat string, now time.Time) bool {
	plat, _, _ := strings.Cut(chat, ":")
	dir := ""
	if e != nil && e.team != nil {
		dir = e.team.dir
	}
	openIDs := make(map[int]bool, len(items))
	for _, it := range items {
		if it.ID > 0 {
			openIDs[it.ID] = true
		}
	}
	var closed map[int]bool
	hasUnclosedDep := func(deps []int) bool {
		if len(deps) == 0 {
			return false
		}
		for _, d := range deps {
			if openIDs[d] {
				return true
			}
		}
		if dir == "" {
			return true
		}
		if closed == nil {
			closed = closedBoardIDs(dir)
		}
		return !boardDepsClosed(deps, closed, 0)
	}
	for _, it := range items {
		if !it.shownIn(chat) || it.Backlog != "" || it.Paused != "" {
			continue
		}
		if !it.ReturnedAt.IsZero() {
			if e != nil && e.reportHeldForLead(plat, it.ID) {
				return true
			}
			if !teamReviewDisabled.Load() && !taskReviewOverdue(it, now) {
				if dir != "" {
					if receipt, err := readGoalReceipt(dir, it.ID); err == nil && receipt != nil && receipt.matches(&it) && receipt.Result == "stage" {
						continue
					}
				}
				return true
			}
			continue
		}
		if it.WS != "" {
			if !it.wsEnded {
				return true
			}
			continue
		}
		if it.Goal || hasUnclosedDep(it.DependsOn) || it.StepPending ||
			it.AwaitDeploy != nil || it.ReleaseHold != nil ||
			it.waitsOn(teamWaitUser) || it.waitsOn(teamWaitLead) ||
			it.waitsOn(teamWaitRelease) || it.waitsOn(teamWaitExternal) ||
			it.statusClosed() || it.idleWithoutWorkspace(now) {
			continue
		}
		return true
	}
	return false
}

// wakeKeepRunning: for every keep-running chat, arm while it has work in progress; once it has had
// none for keepRunningAfter, wake its lead once and disarm. Reports whether st changed.
func (e *Engine) wakeKeepRunning(st *teamChatState, items []teamTaskBoardItem, now time.Time) bool {
	over := readKeepRunning(e.team.dir)
	chats := map[string]bool{}
	for _, it := range items {
		if c := e.leadChatOf(it); c != "" {
			chats[c] = true
		}
	}
	for c := range st.KeepArm {
		chats[c] = true
	}
	for c, o := range over {
		if o.on() {
			chats[c] = true
		}
	}
	changed := false
	for chat := range chats {
		on := e.keepRunningOn.Load()
		o, explicit := over[chat]
		if explicit {
			on = o.on()
		}
		if !on {
			if _, ok := st.KeepArm[chat]; ok {
				delete(st.KeepArm, chat)
				changed = true
			}
			continue
		}
		if st.KeepArm == nil {
			st.KeepArm = map[string]*keepArm{}
		}
		if explicit && o.Since != "" && st.KeepOnSeen[chat] != o.Since {
			// just switched on: the lead gets the one wake even if the chat's work already ran out
			if st.KeepOnSeen == nil {
				st.KeepOnSeen = map[string]string{}
			}
			st.KeepOnSeen[chat] = o.Since
			if st.KeepArm[chat] == nil {
				st.KeepArm[chat] = &keepArm{}
			}
			changed = true
		}
		a := st.KeepArm[chat]
		if keepRunningWorkActive(e, items, chat, now) {
			if a == nil || !a.Idle.IsZero() {
				st.KeepArm[chat] = &keepArm{}
				changed = true
			}
			continue
		}
		switch {
		case a == nil:
		case a.Idle.IsZero():
			a.Idle = now
			changed = true
		case now.Sub(a.Idle) >= keepRunningAfter:
			if leadAutowake(e, chat, "持续推进", keepRunningPrompt(), 0) {
				delete(st.KeepArm, chat)
				changed = true
			}
		}
	}
	return changed
}

func stuckLeadPrompt(it teamTaskBoardItem, why string) string {
	where := ""
	if it.wsName != "" {
		where = "（" + it.wsName + "）"
	}
	if it.WS == "" && it.Paused == "" {
		return fmt.Sprintf("[卡住唤醒] 本频道任务板 #%d【%s】还挂着「在做」，但没有工作区在做它：%s。这条没贴给用户。\n"+
			"你是主角色，这一轮给它一个去处：先核做完没有（合并请求、后来的活），做完了 board done；没做完就 th again %d \"<接着做什么>\" 派出去；"+
			"不值得做了就问用户要不要收。处理完一两句说清你怎么办的。", it.ID, teamTaskBoardShort(it), why, it.ID)
	}
	return fmt.Sprintf("[卡住唤醒] 本频道任务板 #%d【%s】%s卡住了：%s。这条没贴给用户。\n"+
		"你是主角色，这一轮把它接上：看工作区在干什么，干完没交回就催它交，卡在环境或外部就换路或改派，确实做不下去就派下一件。"+
		"用户叫停的、要花钱部署重启的先问用户。处理完一两句说清你怎么办的；确实不用动就回 NO_REPLY。", it.ID, teamTaskBoardShort(it), where, why)
}

// leadRow: one item a chat's lead has to look at. key: its StuckWoke key; prompt: the whole turn
// when it is the only one.
type leadRow struct {
	id                int
	key, line, prompt string
	done              func() // after the wake was queued
}

// wakeLeadRound (#2510, user 12-07 「定时跟踪改成整体跟踪，不要一个个跟踪，每个频道」): everything the
// watch wants the lead of one chat to look at — stuck items, items whose workspace did not carry on
// after two wakes, items waiting on the lead — is one turn, at most one per watchCheckAfter per
// chat. What turns up in between waits for the next round. Reports whether st changed.
func wakeLeadRound(e *Engine, st *teamChatState, items []teamTaskBoardItem, now time.Time) bool {
	stuck := stuckLeadRows(e, st, items, now)
	for chat, rows := range idleLeadRows(e) {
		for _, r := range rows {
			if i := slices.IndexFunc(stuck[chat], func(x leadRow) bool { return x.id == r.id }); i >= 0 {
				stuck[chat][i].done = r.done
				continue
			}
			stuck[chat] = append(stuck[chat], r)
		}
	}
	waits, waitKeys, waitDue := leadWaitRows(e, st, items, now)
	chats := map[string]bool{}
	for c := range stuck {
		chats[c] = true
	}
	for c := range waitDue {
		chats[c] = true
	}
	changed := false
	for chat := range chats {
		if last, ok := st.LeadRound[chat]; ok && now.Sub(last) < watchCheckAfter() {
			continue
		}
		rows, waiting := stuck[chat], waits[chat]
		if !waitDue[chat] {
			waiting = nil
		}
		desc, prompt, board := "", "", 0
		switch {
		case len(rows) == 0:
			desc, prompt = "等你定的活", leadWaitsPrompt(waiting)
		case len(rows) == 1 && len(waiting) == 0:
			desc, prompt, board = fmt.Sprintf("卡住唤醒 #%d", rows[0].id), rows[0].prompt, rows[0].id
		default:
			desc, prompt = fmt.Sprintf("整体跟踪 %d 件", len(rows)+len(waiting)), leadRoundPrompt(rows, waiting)
		}
		if !leadAutowake(e, chat, desc, prompt, board) {
			continue
		}
		slog.Info("team lead round", "chat", chat, "stuck", len(rows), "waiting", len(waiting))
		if st.StuckWoke == nil {
			st.StuckWoke = map[string]time.Time{}
		}
		if st.LeadRound == nil {
			st.LeadRound = map[string]time.Time{}
		}
		st.LeadRound[chat] = now
		for _, r := range rows {
			if r.key != "" {
				st.StuckWoke[r.key] = now
			}
			if r.done != nil {
				r.done()
			}
		}
		if len(waiting) > 0 {
			for _, key := range waitKeys[chat] {
				st.StuckWoke[key] = now
			}
		}
		changed = true
	}
	return changed
}

func leadRoundPrompt(rows []leadRow, waiting []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[整体跟踪] 本频道这一轮有 %d 件活要你看，一次看完。\n", len(rows)+len(waiting))
	if len(rows) > 0 {
		b.WriteString("\n卡住的：\n")
		for _, r := range rows {
			b.WriteString(r.line + "\n")
		}
	}
	if len(waiting) > 0 {
		b.WriteString("\n停着等你定的：\n" + strings.Join(waiting, "\n") + "\n")
	}
	b.WriteString("\n你是主角色，这一轮每件给一个去处：\n")
	if len(rows) > 0 {
		b.WriteString("- 卡住的：看工作区在干什么，干完没交回就催它交，卡在环境或外部就换路或改派；没有工作区在做的，做完了 board done，没做完 th again <编号> \"<接着做什么>\" 派出去，不值得做了就问用户要不要收。\n")
	}
	if len(waiting) > 0 {
		b.WriteString("- 等你定的：先核它等的事是不是已经发生；不用用户的就 th again <编号> \"<接着做什么>\" 接着做；真要用户定的在本频道用大白话问用户，带推荐；不要的先问用户再收。\n")
	}
	b.WriteString("用户叫停的、要花钱部署重启的先问用户。内部进展只记原事项。有需要拍板的事或无法自行解决的异常才发，其他回 NO_REPLY。")
	return b.String()
}

// stuckLeadRows: the items that went stuck and whose lead has not been woken for it (per binding),
// by chat.
func stuckLeadRows(e *Engine, st *teamChatState, items []teamTaskBoardItem, now time.Time) map[string][]leadRow {
	out := map[string][]leadRow{}
	for _, it := range items {
		if it.Backlog != "" || it.Probe {
			continue
		}
		state, why := teamTaskBoardStateOf(it, now)
		if state != teamTaskStuck {
			continue
		}
		key := fmt.Sprintf("%d@s%s", it.ID, it.Bound)
		if it.Paused != "" {
			key += "p" + it.PausedAt // a 在等 past its time: once per wait, not per old binding
		}
		if _, ok := st.StuckWoke[key]; ok {
			continue
		}
		chat := e.leadChatOf(it)
		if chat == "" {
			continue
		}
		where := it.wsName
		if it.WS == "" && it.Paused == "" {
			where = "没有工作区在做"
		}
		if where != "" {
			where = "（" + where + "）"
		}
		out[chat] = append(out[chat], leadRow{id: it.ID, key: key, prompt: stuckLeadPrompt(it, why),
			line: fmt.Sprintf("- #%d【%s】%s：%s", it.ID, teamTaskBoardShort(it), where, why)})
	}
	return out
}

// idleLeadRows: the assignments two wakes did not get going (fireIdleWake), by owner chat. One
// that is working again by now is left out; it is named if it stops again without a handback.
func idleLeadRows(e *Engine) map[string][]leadRow {
	out := map[string][]leadRow{}
	if e.dataDir == "" {
		return out
	}
	var pending []idleAssignment
	teamWorkspaceStore.mu.Lock()
	ws, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	if err == nil {
		for script, m := range map[bool]map[string][]TeamHandoff{false: ws.Handoffs, true: ws.ScriptWatches} {
			for key, list := range m {
				for _, h := range list {
					if h.Idle.ToLead && teamHandoffOpen(h) && !h.Idle.Returned {
						pending = append(pending, idleAssignment{key, h, script})
					}
				}
			}
		}
	}
	teamWorkspaceStore.mu.Unlock()
	if err != nil {
		slog.Warn("team lead round: workspace state unreadable", "error", err)
		return out
	}
	for _, a := range pending {
		x := e.watchTarget(a.key, a.h.Owner)
		if x == nil {
			x = e
		}
		if idleWorkInFlight(x, a) || restartDrainActive(e.dataDir) {
			continue
		}
		if running, _ := newHandoffWatch(x).workspaceBackgroundProgress(a.key, a.h.Idle.Ended); running {
			continue
		}
		chat, err := e.handoffOwnerChat(a.h)
		if err != nil {
			continue
		}
		name := firstNonEmpty(a.h.Name, "工作区")
		said := e.i18n.Tf(MsgWatchIdleEscalate, name, a.h.Title)
		out[chat] = append(out[chat], leadRow{id: a.h.Board,
			line: fmt.Sprintf("- #%d【%s】（%s）：一轮结束没交回，叫醒两次仍没接着做", a.h.Board, shortLabel(a.h.Title, 40), name),
			prompt: "[卡住唤醒] " + said + fmt.Sprintf("（任务板 #%d）内部提醒，未发给用户。\n", a.h.Board) +
				"你是主角色，核对工作区进展，干完就催交，卡住就换路或改派。只有确需用户介入才告知，否则回 NO_REPLY。",
			done: func() { x.updateIdle(a, func(h *TeamHandoff) { h.Idle.ToLead = false }) }})
	}
	return out
}

// leadWaitAfter: how long an item may wait on the lead before it is named in the chat's reminder
// (same hour as teamTaskBoardStuckAfter). leadWaitEvery: one reminder per item per day.
const (
	leadWaitAfter = time.Hour
	leadWaitEvery = 24 * time.Hour
)

// leadWaitRows (#2486): an item that waits on its dispatcher (wait_kind lead: an unanswered
// question, 「两轮未过，等用户」, a pause 「等用户…」 nobody passed on) is not 等你 for the user, not a ②
// and never auto-pruned, so nothing moved it: on 12-07 thirteen hung there, the oldest since 11-08.
// When one of them has not been named for a day (a new one: at once), the chat's lead gets them all in one turn: carry on what needs no one, pass the rest to
// the user. Items the lead passes on show in the chat's ①等你定 list. due: the chats to wake.
func leadWaitRows(e *Engine, st *teamChatState, items []teamTaskBoardItem, now time.Time) (rows, keys map[string][]string, due map[string]bool) {
	rows, keys, due = map[string][]string{}, map[string][]string{}, map[string]bool{}
	for _, it := range items {
		if it.Backlog != "" || it.Probe || it.Paused == "" || !(it.waitsOn(teamWaitLead) || it.rejectedIdle()) || strings.HasPrefix(strings.TrimSpace(it.PauseWhy), "用户") {
			continue // a stop the user ordered waits for the user to say go on (chatStopOf)
		}
		at, ok := teamTaskTableAsked(it, now)
		if !ok || now.Sub(at) < leadWaitAfter {
			continue
		}
		why := firstNonEmpty(it.askTitle(), shortLabel(it.PauseWhy, 60))
		if chat := e.leadChatOf(it); chat != "" {
			rows[chat] = append(rows[chat], fmt.Sprintf("- #%d【%s】%s停下：%s", it.ID, teamTaskBoardShort(it), teamTaskBoardAgo(at, now), why))
			key := fmt.Sprintf("wait:%s:%d@%s%s", chat, it.ID, it.PausedAt, it.Paused)
			keys[chat] = append(keys[chat], key)
			if woke, ok := st.StuckWoke[key]; !ok || now.Sub(woke) >= leadWaitEvery {
				due[chat] = true
			}
		}
	}
	return rows, keys, due
}

// rejectedIdle: sent back at acceptance, and the hand-back to a workspace did not go through, so the
// row stayed paused with no one on it (#2471: 12-07 16:02 rejected while its last turn was still
// ending; the claim failed, and wait_kind is empty, so no reminder named it).
func (it teamTaskBoardItem) rejectedIdle() bool {
	return it.Paused != "" && it.ReviewRejected != "" && it.WS == "" && !it.Halted && it.WaitKind != nil && *it.WaitKind == ""
}

func leadWaitsPrompt(rows []string) string {
	return fmt.Sprintf("[等主角色定] 本频道有 %d 件活停着等你定，用户没看到它们在等他：\n%s\n\n"+
		"你是主角色，这一轮每件给一个去处：先核它等的事是不是已经发生（合并了、机器重启过、后来的活做掉了）；"+
		"不用用户的就 th again <编号> \"<接着做什么>\" 接着做；真要用户定的在本频道用大白话问用户，带推荐；"+
		"做完了的 board done。不要的先问用户再收。同一件一天只提醒一次。", len(rows), strings.Join(rows, "\n"))
}

// depsReadyPrompt: the one wake of the lead when the last prerequisite of it closed.
func depsReadyPrompt(it teamTaskBoardItem) string {
	deps := make([]string, len(it.DependsOn))
	for i, d := range it.DependsOn {
		deps[i] = fmt.Sprintf("#%d", d)
	}
	return fmt.Sprintf("[前置齐了] 本频道任务板 #%d【%s】等的 %s 都已收口，现在可以接着做。\n"+
		"你是主角色，这一轮就把它接上：看前置的交回，按用户原话把这件派出去或自己接着做。这条只叫这一次。"+
		"用户叫停的、要花钱部署重启的先问用户；确实不用动就回 NO_REPLY。", it.ID, teamTaskBoardShort(it), strings.Join(deps, "、"))
}

// goalStepPrompt: the wake of the role that handed out the step (goalStepTarget) when the current step of a long-running goal closed (#2475:
// 12-07 a step of 「流程加速，goal」 closed at 14:59, the lead was busy with a broken restart and handed
// out nothing until the user asked at 15:27 「你怎么忘记了你的目标goal」). The goal's words come with it, so
// a new session, a restart or another lead still knows what it is for.
func goalStepPrompt(it teamTaskBoardItem) string {
	deps := make([]string, len(it.DependsOn))
	for i, d := range it.DependsOn {
		deps[i] = fmt.Sprintf("#%d", d)
	}
	cur := strings.Join(deps, "、")
	orig, origErr := it.closureOriginal()
	originalText := firstNonEmpty(orig, it.What)
	if origErr != nil {
		slog.Error("goal step prompt: failed to load closure_original", "board", it.ID, "file", it.ClosureOriginalFile, "error", origErr)
		originalText = fmt.Sprintf("（目标原文读取失败：%v，请先核查 %s）", origErr, it.ClosureOriginalFile)
	}
	return fmt.Sprintf("[长程目标下一步] 本频道任务板 #%d【%s】这一步 %s 已收口。目标原话：\n%s\n\n"+
		"下一步归你派（这一步是你派的，或派的人不在），这一轮就派下一步：看这一步的交回，按目标原话挑下一项，写任务文件（用户原话、验收标准），th give 交活时带 --goal %d，不问用户、不等用户说做；"+
		"能撤回的自己定；不按步数设上限，不做完几步就回头问。按结果停：连着两步量不出进展、要花钱、撤不回、换方向才停下找用户；"+
		"用户叫停或改方向就 board pause %d \"用户要求暂停。能定：…；还缺：…；下一棒：…\" 冻结。目标 #%d 由异模型按原话和成品证据终验，系统关单，缺证据先补，不自行关单。"+
		"手上在救别的火也先把下一步派出去再回去救火。"+
		// 放行那一轮已经派了下一棒（#2483 passNextLine），这条排在它后面到：板上当前一步已不是它就不再派。
		"放行时已经派过下一步（任务板上 #%d 的当前一步已不是 %s）就回 NO_REPLY。",
		it.ID, teamTaskBoardShort(it), cur, originalText+strings.Join(it.ClosureChanges, "\n"), it.ID, it.ID, it.ID, it.ID, cur)
}

// goalWakeDesc: the description prefix of the goal-step wake job (wakeDepsReady queues it).
const goalWakeDesc = "长程目标下一步 #"

// goalWakeSuperseded: the goal-step wake sat in the timer queue (WaitUserQuiet holds it) while the lead
// already handed out the next step in the acceptance turn (th give --goal moves depends_on to the new
// step). Checked when the job is about to run: the goal's row is still open and one of its depends_on
// steps is not closed (next_step_out). A goal whose row is gone (done/accepted) or paused has nothing
// to hand out either (goal_closed): the wake would only spin the lead for one empty turn (bridge test,
// 3 of 3). holdForUser only holds for a talking user, so pause is judged here. Returns the open step
// (0 for goal_closed) and the reason ("" = run the wake).
func goalWakeSuperseded(e *Engine, job *TimerJob) (int, string) {
	if e == nil || e.team == nil || job.ReplyBoard <= 0 || !strings.HasPrefix(job.Description, goalWakeDesc) {
		return 0, ""
	}
	var goal *teamTaskBoardItem
	for _, it := range readTeamTaskBoard(e.team.dir) {
		if it.ID == job.ReplyBoard && it.Goal {
			it := it
			goal = &it
			break
		}
	}
	if goal == nil || goal.Paused != "" {
		return 0, "goal_closed"
	}
	closed := closedBoardIDs(e.team.dir)
	for _, d := range goal.DependsOn {
		if !closed[d] {
			return d, "next_step_out"
		}
	}
	return 0, ""
}

// depsWokeKey: one wake per item and prerequisite set (board depends to a new set may wake again).
func depsWokeKey(it teamTaskBoardItem) string {
	if it.GoalVersion > 0 {
		return fmt.Sprintf("%d@v%d:%v", it.ID, it.GoalVersion, it.DependsOn)
	}
	deps := make([]string, len(it.DependsOn))
	for i, d := range it.DependsOn {
		deps[i] = strconv.Itoa(d)
	}
	return fmt.Sprintf("%d@%s", it.ID, strings.Join(deps, ","))
}

func closedBoardIDs(dir string) map[int]bool {
	closed := map[int]bool{}
	snap, _ := loadTeamTaskBoardSnapshot(dir, team.TaskBoardDoneFile)
	if snap == nil {
		return closed
	}
	latest := make(map[int]teamTaskBoardItem, len(snap.byID))
	for id, idx := range snap.byID {
		if id > 0 && idx >= 0 && idx < len(snap.items) {
			latest[id] = snap.items[idx]
		}
	}
	for id, it := range latest {
		if !it.notCompleted() || (it.AutoPruned != "" && (it.ReviewAccepted != "" || it.ClosureFinal)) {
			closed[id] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for id, it := range latest {
			if closed[id] || !it.notCompleted() {
				continue
			}
			if ref := boardItemSupersededByID(it); ref > 0 && ref != id && closed[ref] {
				closed[id] = true
				changed = true
			}
		}
	}
	return closed
}

func boardDepsClosed(deps []int, closed map[int]bool, assumeClosed int) bool {
	for _, d := range deps {
		if d != assumeClosed && !closed[d] {
			return false
		}
	}
	return true
}

// wakeDepsReady (#2619; a package function: Engine is at its method ceiling, fan-out → fan-in): an item with depends_on wakes its chat's lead once, as
// soon as every prerequisite is closed (board done / accepted moved it to board-done.jsonl; an
// auto-pruned row is not work done). It runs in the board pass, which follows a write of
// board.jsonl within teamBoardFileCheck, so the next step starts within about a second of the last
// acceptance, whatever else runs in the chat (keep-running waits for the whole chat to go idle).
// The key in st.DepsWoke keeps a restart or rescan from waking it twice. Reports whether st changed.
func wakeDepsReady(e *Engine, st *teamChatState, items []teamTaskBoardItem, now time.Time) bool {
	changed := false
	open := map[int]bool{}
	var waiting []teamTaskBoardItem
	for _, it := range items {
		open[it.ID] = true
		if len(it.DependsOn) > 0 && it.StepGoal == 0 {
			waiting = append(waiting, it)
		}
	}
	for k, at := range st.DepsWoke {
		id, _ := strconv.Atoi(strings.SplitN(k, "@", 2)[0])
		if !open[id] && now.Sub(at) > 14*24*time.Hour {
			delete(st.DepsWoke, k)
			changed = true
		}
	}
	if len(waiting) == 0 || e.team == nil {
		return changed
	}
	closed := closedBoardIDs(e.team.dir)
	for _, it := range waiting {
		if followHalted(it) || protectedGoal(&it) && (goalBlocked(&it) || finalGoalReady(e.team.dir, &it)) {
			continue
		}
		key := depsWokeKey(it)
		if _, woke := st.DepsWoke[key]; woke && slices.ContainsFunc(it.DependsOn, func(d int) bool { return open[d] }) {
			delete(st.DepsWoke, key) // a closed prerequisite was reopened (th again keeps its number): its next closing wakes again
			changed = true
		}
		if _, ok := st.DepsWoke[key]; ok || !boardDepsClosed(it.DependsOn, closed, 0) {
			continue
		}
		chat := e.leadChatOf(it)
		desc, prompt := fmt.Sprintf("前置齐了 #%d", it.ID), depsReadyPrompt(it)
		if it.Goal {
			if _, err := it.closureOriginal(); err != nil {
				slog.Error("wake deps ready: skipping goal wake because closure_original cannot be loaded", "board", it.ID, "file", it.ClosureOriginalFile, "error", err)
				continue
			}
			desc, prompt = fmt.Sprintf("长程目标下一步 #%d", it.ID), goalStepPrompt(it)
		}
		if chat == "" {
			continue
		}
		// #2809: the next step of a goal is for whoever handed out this one, not always the lead.
		queued := false
		if it.WholeTask {
			queued = queueWholeReview(e, it, now)
		} else if it.Goal && it.GoalOwner != "" && leadAutowakeHook == nil {
			queued = followStep(e, it, now)
		} else if who := goalStepTarget(e, chat, it); it.Goal && who != nil && !who.isTeamLead() {
			queued = wakeNamed(who, chat, desc, prompt, it.ID)
		} else {
			queued = leadAutowake(e, chat, desc, prompt, it.ID)
		}
		if !queued {
			continue
		}
		if st.DepsWoke == nil {
			st.DepsWoke = map[string]time.Time{}
		}
		st.DepsWoke[key] = now
		changed = true
	}
	return changed
}

// leadChatOf: the chat (not a workspace) an item is shown on, where its lead talks with the user.
func (e *Engine) leadChatOf(it teamTaskBoardItem) string {
	// The chat that dispatched it first: own can be a past binding's workspace channel, and once that
	// channel is deleted nothing marks it as one (#2486: #1233, #1520 and #2331 were woken there, 404).
	for _, c := range append([]string{it.Chat}, it.chats()...) {
		if c == "" {
			continue
		}
		if _, isWS := e.workspaceOwner(teamChannelID(c)); !isWS {
			return c
		}
	}
	return ""
}
