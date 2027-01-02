package core

import (
	"log/slog"
	"sort"
	"strings"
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

const (
	defaultBotLoopMaxRounds = 10
	defaultBotLoopWindow    = 120 * time.Second
)

// BotLoopProtectionSettings controls the channel-level sliding-window circuit breaker.
type BotLoopProtectionSettings struct {
	Enabled   bool          `json:"enabled"`
	MaxRounds int           `json:"max_rounds"`
	Window    time.Duration `json:"window"`
}

// BotLoopChannelStatus describes the live bot-loop protection state for one channel.
type BotLoopChannelStatus struct {
	Channel      string `json:"channel"`
	IdleRounds   int    `json:"idle_rounds"`
	WindowRounds int    `json:"window_rounds"`
	MaxRounds    int    `json:"max_rounds"`
	WindowSecs   int    `json:"window_secs"`
	CircuitOpen  bool   `json:"circuit_open"`
	TrippedAt    string `json:"tripped_at,omitempty"`
	LastBot      string `json:"last_bot,omitempty"`
}

type botLoopState struct {
	idle             int         // turns in a row started by a bot that called no tool
	paused           bool        // the idle-pause notice for this run was posted
	window           []time.Time // timestamps of bot-started turns within the sliding window
	circuitOpen      bool        // true once sliding-window circuit breaker trips
	circuitAnnounced bool        // true once the circuit breaker notice was posted
	trippedAt        time.Time   // timestamp when the circuit breaker tripped
	lastBot          string      // last bot project that ran in this channel
}

var botLoopNow = time.Now

// botLoops is keyed by chat ("<platform>:<channel>"), not by engine: every role runs its own
// engine, and an exchange between two roles is one run in the channel.
var botLoops = struct {
	mu  sync.Mutex
	m   map[string]*botLoopState
	cfg BotLoopProtectionSettings
}{
	m: map[string]*botLoopState{},
	cfg: BotLoopProtectionSettings{
		Enabled:   true,
		MaxRounds: defaultBotLoopMaxRounds,
		Window:    defaultBotLoopWindow,
	},
}

// ConfigureBotLoopProtection updates the process-wide channel sliding-window circuit breaker settings.
func ConfigureBotLoopProtection(enabled bool, maxRounds int, window time.Duration) {
	if maxRounds <= 0 {
		maxRounds = defaultBotLoopMaxRounds
	}
	if window <= 0 {
		window = defaultBotLoopWindow
	}
	botLoops.mu.Lock()
	botLoops.cfg = BotLoopProtectionSettings{
		Enabled:   enabled,
		MaxRounds: maxRounds,
		Window:    window,
	}
	botLoops.mu.Unlock()
}

// BotLoopProtectionStateConfig returns the active sliding-window circuit breaker configuration.
func BotLoopProtectionStateConfig() BotLoopProtectionSettings {
	botLoops.mu.Lock()
	defer botLoops.mu.Unlock()
	return botLoops.cfg
}

func pruneBotLoopWindow(ts []time.Time, now time.Time, window time.Duration) []time.Time {
	if len(ts) == 0 {
		return nil
	}
	cutoff := now.Add(-window)
	keep := ts[:0]
	for _, t := range ts {
		if !t.Before(cutoff) {
			keep = append(keep, t)
		}
	}
	if len(keep) == 0 {
		return nil
	}
	return keep
}

func botLoopKey(sessionKey string) string {
	if sessionKey == "" {
		return ""
	}
	return chatOf(sessionKey)
}

// resetBotLoop clears the channel's idle and sliding-window counts.
func resetBotLoop(sessionKey string) {
	key := botLoopKey(sessionKey)
	if key == "" {
		return
	}
	botLoops.mu.Lock()
	st := botLoops.m[key]
	wasTripped := st != nil && st.circuitOpen
	delete(botLoops.m, key)
	botLoops.mu.Unlock()
	if wasTripped {
		slog.Info("team: bot-loop circuit breaker cleared", "chat", key)
	}
}

// ResetBotLoopCircuit explicitly clears the bot-loop circuit breaker for one channel
// (or all channels when channelOrSessionKey is "" or "*"). Returns true if any state was cleared.
func ResetBotLoopCircuit(channelOrSessionKey string) bool {
	target := strings.TrimSpace(channelOrSessionKey)
	botLoops.mu.Lock()
	defer botLoops.mu.Unlock()
	if target == "" || target == "*" {
		if len(botLoops.m) == 0 {
			return false
		}
		clear(botLoops.m)
		slog.Info("team: bot-loop circuit breaker reset for all channels")
		return true
	}
	key := botLoopKey(target)
	if _, ok := botLoops.m[key]; ok {
		delete(botLoops.m, key)
		slog.Info("team: bot-loop circuit breaker explicitly reset", "chat", key)
		return true
	}
	if _, ok := botLoops.m[target]; ok {
		delete(botLoops.m, target)
		slog.Info("team: bot-loop circuit breaker explicitly reset", "chat", target)
		return true
	}
	return false
}

// BotLoopCircuitSnapshot returns the live per-channel bot-loop circuit breaker status.
func BotLoopCircuitSnapshot() []BotLoopChannelStatus {
	now := botLoopNow()
	botLoops.mu.Lock()
	defer botLoops.mu.Unlock()
	cfg := botLoops.cfg
	out := make([]BotLoopChannelStatus, 0, len(botLoops.m))
	for ch, st := range botLoops.m {
		st.window = pruneBotLoopWindow(st.window, now, cfg.Window)
		if st.idle == 0 && len(st.window) == 0 && !st.circuitOpen {
			continue
		}
		item := BotLoopChannelStatus{
			Channel:      ch,
			IdleRounds:   st.idle,
			WindowRounds: len(st.window),
			MaxRounds:    cfg.MaxRounds,
			WindowSecs:   int(cfg.Window.Seconds()),
			CircuitOpen:  st.circuitOpen,
			LastBot:      st.lastBot,
		}
		if !st.trippedAt.IsZero() {
			item.TrippedAt = st.trippedAt.UTC().Format(time.RFC3339)
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Channel < out[j].Channel })
	return out
}

// noteBotLoopMessage sees every message that reaches routing (addresseeOf): one from a person
// ends the run of bot-only turns, auto-recovers any tripped circuit breaker, and resets workspace
// non-owner mention hint cooldowns.
func noteBotLoopMessage(msg *Message) {
	if msg == nil || msg.FromBot {
		return
	}
	resetBotLoop(msg.SessionKey)
	resetWorkspaceMentionHints(msg.SessionKey)
	if !isStopCommandOrWord(msg.Content) {
		ClearWatchdogPause(msg.SessionKey)
	}
}

// noteBotLoopTurn counts a finished turn of role e. Who started it comes from noteCallerTurn,
// recorded when the turn was sent. Package functions, not Engine methods (engine_shape_test.go).
func noteBotLoopTurn(e *Engine, sessionKey string, tools int) {
	key := botLoopKey(sessionKey)
	if key == "" {
		return
	}
	caller, ok := e.callerTurnOf(sessionKey)
	if ok && caller.kind != CallerBot {
		if caller.kind == CallerScheduled {
			// A scheduled/cron turn resets the idle-bot-turn counter, but must NOT
			// clear a tripped dual-bot sliding-window circuit breaker without human
			// intervention or an explicit reset.
			botLoops.mu.Lock()
			if st := botLoops.m[key]; st != nil {
				st.idle = 0
				st.paused = false
			}
			botLoops.mu.Unlock()
			return
		}
		resetBotLoop(sessionKey)
		return
	}
	if !ok {
		return // sender unknown: neither counts nor clears
	}

	now := botLoopNow()
	botLoops.mu.Lock()
	cfg := botLoops.cfg
	st := botLoops.m[key]
	if st == nil {
		st = &botLoopState{}
		botLoops.m[key] = st
	}
	st.lastBot = e.name
	if tools > 0 {
		st.idle = 0
		st.paused = false
	} else {
		st.idle++
	}
	st.window = pruneBotLoopWindow(st.window, now, cfg.Window)
	st.window = append(st.window, now)
	idleN := st.idle
	winN := len(st.window)
	justTripped := false
	if cfg.Enabled && winN >= cfg.MaxRounds && !st.circuitOpen {
		st.circuitOpen = true
		st.trippedAt = now
		justTripped = true
	}
	botLoops.mu.Unlock()

	if tools == 0 {
		slog.Info("team: bot-started turn called no tool", "chat", key, "project", e.name, "idle_rounds", idleN)
	}
	if justTripped {
		slog.Warn("team: bot-loop sliding-window circuit breaker tripped",
			"chat", key, "project", e.name, "window_rounds", winN,
			"max_rounds", cfg.MaxRounds, "window_secs", int(cfg.Window.Seconds()))
	}
}

// botLoopHalted reports whether a bot's call in msg's channel must not start a turn because
// either the sliding-window circuit breaker tripped or the channel already ran
// botLoopMaxIdleRounds bot-started turns without a tool.
func botLoopHalted(e *Engine, p Platform, msg *Message) bool {
	key := botLoopKey(msg.SessionKey)
	if key == "" {
		return false
	}
	now := botLoopNow()
	botLoops.mu.Lock()
	cfg := botLoops.cfg
	st := botLoops.m[key]
	if st == nil {
		botLoops.mu.Unlock()
		return false
	}
	st.window = pruneBotLoopWindow(st.window, now, cfg.Window)
	if cfg.Enabled && (st.circuitOpen || len(st.window) >= cfg.MaxRounds) {
		if !st.circuitOpen {
			st.circuitOpen = true
			st.trippedAt = now
		}
		announce := !st.circuitAnnounced
		st.circuitAnnounced = true
		rounds := len(st.window)
		if rounds < cfg.MaxRounds {
			rounds = cfg.MaxRounds
		}
		windowSecs := int(cfg.Window.Seconds())
		botLoops.mu.Unlock()
		slog.Warn("team: bot-to-bot forwarding held by circuit breaker",
			"chat", key, "project", e.name, "from", msg.UserName,
			"window_rounds", rounds, "window_secs", windowSecs, "announce", announce)
		if announce {
			announceBotLoopCircuitTripped(e, p, msg, rounds, windowSecs)
		}
		return true
	}
	if st.idle < botLoopMaxIdleRounds {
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

func announceBotLoopCircuitTripped(e *Engine, p Platform, msg *Message, rounds, windowSecs int) {
	lang := e.i18n.CurrentLang()
	var notice string
	switch lang {
	case LangChinese, LangTraditionalChinese, LangJapanese:
		notice = e.i18n.Tf(MsgBotLoopCircuitTripped, windowSecs, rounds)
	default:
		notice = e.i18n.Tf(MsgBotLoopCircuitTripped, rounds, windowSecs)
	}
	e.send(p, msg.ReplyCtx, notice)
}

// announceBotLoopPause posts the system notice in the channel and queues one turn of the team
// lead there, so it decides what happens next. The notice names the lead without @ (an @ from a
// bot would only be held again). The lead's turn is a scheduled one, so it clears the count.
func announceBotLoopPause(e *Engine, p Platform, msg *Message, rounds int) {
	lead := currentLead(e, p)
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
