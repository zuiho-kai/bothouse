package core

import (
	"log/slog"
	"sync"
	"time"
)

// botLoopMaxIdleRounds is how many turns in a row a channel may run that a bot started and that
// called no tool. Past it, a bot's call no longer starts a turn there: the bridge posts one
// system notice and hands the channel to the team lead, who decides. A turn a person started,
// a scheduled turn (the lead's wake among them) or any turn that called a tool clears the count.
// Before this the cap was only a sentence in the lead's prompt; two bots that kept confirming
// each other ("收到" / "好的") went on until a person stepped in.
// 来源：沿用已有配置文档 README.zh-CN.md「来回三轮还没定，直接叫组长拍板」、config.example.toml team_lead_bot「超过 3 轮交给主 bot」
const botLoopMaxIdleRounds = 3 // 来源：沿用已有配置文档（README.zh-CN.md 三轮、config.example.toml 3 轮）

type botLoopState struct {
	idle   int  // turns in a row started by a bot that called no tool
	paused bool // the notice for this run was posted; cleared with the count
}

// botLoops is keyed by chat ("<platform>:<channel>"), not by engine: every role runs its own
// engine, and an exchange between two roles is one run in the channel.
var botLoops = struct {
	mu sync.Mutex
	m  map[string]*botLoopState
}{m: map[string]*botLoopState{}}

func botLoopKey(sessionKey string) string {
	if sessionKey == "" {
		return ""
	}
	return chatOf(sessionKey)
}

// resetBotLoop clears the channel's count: a person spoke, or a turn did real work.
func resetBotLoop(sessionKey string) {
	key := botLoopKey(sessionKey)
	if key == "" {
		return
	}
	botLoops.mu.Lock()
	delete(botLoops.m, key)
	botLoops.mu.Unlock()
}

// noteBotLoopMessage sees every message that reaches routing (addresseeOf): one from a person
// ends the run of bot-only turns and resets workspace non-owner mention hint cooldowns.
func noteBotLoopMessage(msg *Message) {
	if msg == nil || msg.FromBot {
		return
	}
	resetBotLoop(msg.SessionKey)
	resetWorkspaceMentionHints(msg.SessionKey)
}

// noteBotLoopTurn counts a finished turn of role e. Who started it comes from noteCallerTurn,
// recorded when the turn was sent. Package functions, not Engine methods (engine_shape_test.go).
func noteBotLoopTurn(e *Engine, sessionKey string, tools int) {
	key := botLoopKey(sessionKey)
	if key == "" {
		return
	}
	caller, ok := e.callerTurnOf(sessionKey)
	if tools > 0 || (ok && caller.kind != CallerBot) {
		resetBotLoop(sessionKey)
		return
	}
	if !ok {
		return // sender unknown: neither counts nor clears
	}
	botLoops.mu.Lock()
	st := botLoops.m[key]
	if st == nil {
		st = &botLoopState{}
		botLoops.m[key] = st
	}
	st.idle++
	n := st.idle
	botLoops.mu.Unlock()
	slog.Info("team: bot-started turn called no tool", "chat", key, "project", e.name, "idle_rounds", n)
}

// botLoopHalted reports whether a bot's call in msg's channel must not start a turn because the
// channel already ran botLoopMaxIdleRounds bot-started turns without a tool. The first call that
// is held posts the notice and wakes the lead; later ones are held quietly.
func botLoopHalted(e *Engine, p Platform, msg *Message) bool {
	key := botLoopKey(msg.SessionKey)
	if key == "" {
		return false
	}
	botLoops.mu.Lock()
	st := botLoops.m[key]
	if st == nil || st.idle < botLoopMaxIdleRounds {
		botLoops.mu.Unlock()
		return false
	}
	announce := !st.paused
	st.paused = true
	n := st.idle
	botLoops.mu.Unlock()
	slog.Info("team: bots only confirmed each other; call held for the lead",
		"chat", key, "project", e.name, "from", msg.UserName, "idle_rounds", n, "announce", announce)
	if announce {
		announceBotLoopPause(e, p, msg, n)
	}
	return true
}

// announceBotLoopPause posts the system notice in the channel and queues one turn of the team
// lead there, so it decides what happens next. The notice names the lead without @ (an @ from a
// bot would only be held again). The lead's turn is a scheduled one, so it clears the count.
func announceBotLoopPause(e *Engine, p Platform, msg *Message, rounds int) {
	var lead *Engine
	for _, x := range e.watchEngines() {
		if x.isTeamLead() && x.lookupReadyPlatform(p.Name()) != nil {
			lead = x
			break
		}
	}
	name := ""
	if lead != nil {
		name = lead.DisplayName()
	}
	e.send(p, msg.ReplyCtx, e.i18n.Tf(MsgBotLoopPaused, rounds, name))
	if lead == nil || lead.timerScheduler == nil {
		slog.Warn("team: bot loop held but no lead to wake", "session", msg.SessionKey, "project", e.name)
		return
	}
	silent := true
	job := &TimerJob{
		ID:          GenerateTimerID(),
		Project:     lead.name,
		SessionKey:  botLoopKey(msg.SessionKey),
		ScheduledAt: time.Now(),
		Prompt:      lead.i18n.Tf(MsgBotLoopLeadWake, rounds),
		Description: "bot loop paused",
		Silent:      &silent,
		CreatedAt:   time.Now(),
	}
	if err := lead.timerScheduler.AddJob(job); err != nil {
		slog.Error("team: queue lead turn for bot loop failed", "error", err)
	}
}
