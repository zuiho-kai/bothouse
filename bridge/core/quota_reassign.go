package core

import (
	"log/slog"
	"strings"
	"time"
)

// 派给的队友额度冷却时自动换人（#1549）。
// 来源：用户 2026-11-13 10:03「如果你指定的那个角色没额度了，可以换别人，而不用你在这傻等」。
// 起因：主角色在频道 @ 彩虹猫派活，彩虹猫只回「本角色额度冷却至…」，活就停在那里。
// 两条派活路都走这里：频道 @（engine.go 冷却分支）和任务接口派活（RelayManager.Send）。
// #2868（用户 2026-12-11 20:24）：频道 @ 这条不再自动换人，改成 @ 回派活的人并附人选
// （quotaReassignMention）；任务接口照旧换人。
// 挑人复用 quotaCandidate：同频道绑定、空着、不在冷却；派活的人自己不算。

// quotaReassignPick returns a free, non-cooling teammate bound in session's chat other than e
// and the names in exclude. When there is none it returns the earliest time a bound teammate's
// cooldown ends (zero when nobody has a known cooling deadline; other roles may
// be busy or have unknown quota). A deadline is not a recovery confirmation.
func (e *Engine) quotaReassignPick(session, title string, exclude ...string) (*Engine, time.Time) {
	reserved := map[string]bool{}
	for _, name := range exclude {
		if name != "" {
			reserved[name] = true
		}
	}
	for _, peer := range e.watchEngines() {
		// The lead dispatched this work; handing it back to the lead is not 换别人.
		if peer != e && peer.isTeamLead() {
			reserved[peer.name] = true
		}
	}
	if target := e.quotaCandidate(session, reserved); target != nil {
		return target, time.Time{}
	}
	var earliest time.Time
	bound := map[string]bool{}
	if rm := e.relayManager; rm != nil {
		if _, chat, err := parseSessionKeyParts(session); err == nil {
			plat, _, _ := strings.Cut(session, ":")
			if b := rm.EffectiveBindingFor(plat, chat, e.name); b != nil {
				for k := range b.Bots {
					bound[k] = true
				}
			}
		}
	}
	for _, peer := range e.watchEngines() {
		if peer == e || reserved[peer.name] || !bound[peer.name] {
			continue
		}
		until := peer.quotaCoolingFor(peer.admissionQuotaScope(peer.agent, session))
		if !until.IsZero() && (earliest.IsZero() || until.Before(earliest)) {
			earliest = until
		}
	}
	// e's own deadline is not a teammate's: counting it made 「能换的队友都在冷却」 appear when the
	// others were only busy or unavailable (#1592, 11-13 22:39).
	slog.Info("quota reassign: no free teammate", "from", e.name, "session", session, "earliest_teammate_back", earliest)
	return nil, earliest
}

// quotaDeadFor is the one answer to "can a teammate hand this role work right now" (#2868): no
// while a cooldown runs, and no while the verdict is "exhausted" with no reset time. until is
// zero in the second case. Before this the three dispatch paths (an @ in a channel, the task
// relay, a workspace claim) each read the deadline only, so a provider that gives no reset time
// (Grok's 402) was skipped by cron alone: 2026-12-11 grok had been exhausted since 10:10 and a
// 20:11 @ still started it, failed, and the work went nowhere.
func (e *Engine) quotaDeadFor(scope quotaScope, now time.Time) (until time.Time, dead bool) {
	until = e.quotaCoolingForAt(scope, now)
	e.capMu.Lock()
	if e.capUntil.After(now) && e.capUntil.After(until) {
		until = e.capUntil
	}
	e.capMu.Unlock()
	if !until.IsZero() {
		return until, true
	}
	return time.Time{}, quotaProbeExhausted(e, scope)
}

// quotaDead is quotaDeadFor for work arriving in session, now.
func (e *Engine) quotaDead(session string) bool {
	_, dead := e.quotaDeadFor(e.admissionQuotaScope(e.agent, session), time.Now())
	return dead
}

// quotaDeadState words when the role is back: the cooldown's end, or that no reset time is known.
func (e *Engine) quotaDeadState(until time.Time) string {
	if until.IsZero() {
		return e.i18n.T(MsgQuotaDeadNoReset)
	}
	return e.i18n.Tf(MsgQuotaDeadUntil, quotaCoolingWhen(until))
}

// quotaReassignOptions lists who can take the work instead of e, for the dispatcher to read:
// free, quota available, bound in session's chat; the primary role and exclude are left out, as
// in quotaReassignPick. Empty text means nobody.
func (e *Engine) quotaReassignOptions(session string, exclude ...string) string {
	reserved := map[string]bool{}
	for _, name := range exclude {
		if name != "" {
			reserved[name] = true
		}
	}
	for _, peer := range e.watchEngines() {
		if peer != e && peer.isTeamLead() {
			reserved[peer.name] = true
		}
	}
	var names []string
	for _, peer := range e.quotaCandidates(session, reserved) {
		names = append(names, peer.DisplayName())
	}
	return strings.Join(names, "、")
}

// quotaDeadNotice is the line for a dispatch that is not handed on (a call inside a workspace, a
// workspace claim): the role has no quota, the message did not reach it, and who is free.
func (e *Engine) quotaDeadNotice(until time.Time, session string, exclude ...string) string {
	who, state := e.DisplayName(), e.quotaDeadState(until)
	if options := e.quotaReassignOptions(session, exclude...); options != "" {
		return e.i18n.Tf(MsgQuotaDeadOptions, who, state, options)
	}
	return e.i18n.Tf(MsgQuotaReassignBusy, who, state)
}

// quotaReassignNone is the channel line when no teammate can take the work.
func (e *Engine) quotaReassignNone(who string, until, earliest time.Time) string {
	if !earliest.IsZero() {
		return e.i18n.Tf(MsgQuotaReassignNone, who, e.quotaDeadState(until), quotaCoolingWhen(earliest))
	}
	return e.i18n.Tf(MsgQuotaReassignBusy, who, e.quotaDeadState(until))
}

// quotaReassignMention handles a message that calls this role while it has no quota (an @ from
// another bot, a hand-off or a scheduled turn; until is zero when the provider gave no reset
// time). The role is not started. The channel gets one line that @s the caller back: this role
// has no quota, why, the message did not reach it, and who is free with quota. Nothing is handed
// to another teammate: the caller, woken by the @, dispatches again.
// 用户 2026-12-11 20:24「死了应该脚本直接艾特回你就行了，谁艾特他，脚本艾特回谁」。
// Before #2868 this handed the message to a free teammate itself (#1549); on 2026-12-11 10:08
// that moved one piece of work twice in a row to roles that had no quota either.
// It reports whether the channel line was sent (the caller then sends nothing else).
func (e *Engine) quotaReassignMention(p Platform, msg *Message, until time.Time) bool {
	if msg == nil || !msg.Mentioned || strings.TrimSpace(msg.Content) == "" {
		return false
	}
	session := teamChatKey(msg.SessionKey)
	// The caller is not its own replacement: leave the role behind the calling bot out of the list.
	caller := ""
	if msg.FromBot && p != nil && msg.UserID != "" {
		for _, peer := range e.watchEngines() {
			if m, ok := peer.lookupReadyPlatform(p.Name()).(SelfMentioner); ok && peer != e && watchOwnerID(m.SelfMention()) == msg.UserID {
				caller = peer.name
			}
		}
	}
	line := e.quotaDeadNotice(until, session, caller)
	if e.quotaReassignOptions(session, caller) == "" {
		// Nobody to name: keep the earliest known teammate deadline in the line.
		if target, earliest := e.quotaReassignPick(session, msg.Content, caller); target == nil {
			line = e.quotaReassignNone(e.DisplayName(), until, earliest)
		}
	}
	if msg.FromBot && p != nil {
		if m := watchMention(p.Name(), msg.UserID); m != "" {
			line = m + " " + line + e.i18n.T(MsgQuotaDeadYours)
		}
	}
	e.send(p, msg.ReplyCtx, line)
	slog.Info("quota dead: call not started, caller told", "project", e.name, "caller", msg.UserID, "session", session, "message", msg.MessageID)
	return true
}

// quotaReassignedLine tells the dispatcher the work moved: e has no quota, the message did not
// reach it, target took it, and who else is free (target left out).
func (e *Engine) quotaReassignedLine(until time.Time, target *Engine, session string, exclude ...string) string {
	line := e.i18n.Tf(MsgQuotaReassigned, e.DisplayName(), e.quotaDeadState(until), target.DisplayName())
	if others := e.quotaReassignOptions(session, append(exclude, target.name)...); others != "" {
		line += e.i18n.Tf(MsgQuotaReassignOthers, others)
	}
	return line
}
