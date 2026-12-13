package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// ---- the decision table (decideBrokenTurn), row by row ----

func TestTurnBreakDecisionTable(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	broke := now.Add(-time.Second)
	brokenEn := func(reason, class string, mod ...func(*TurnJournalEntry)) TurnJournalEntry {
		en := TurnJournalEntry{TurnID: "t1", InteractiveKey: "discord:c1", SessionKey: "discord:c1",
			StartedAt: now.Add(-10 * time.Minute), InterruptedAt: broke, Interrupted: true, BreakCount: 1,
			InitiatorKind: TurnInitiatorPerson, InitiatorID: "u1",
			Outcome: &turnOutcome{Kind: turnOutcomeBroken, Reason: reason, ErrClass: class}}
		for _, f := range mod {
			f(&en)
		}
		return en
	}
	yes := func(TurnJournalEntry) bool { return true }
	stopped := func(TurnJournalEntry) string { return "#1 stopped" }
	for _, tc := range []struct {
		name   string
		en     TurnJournalEntry
		env    brokenEnv
		action brokenAction
		at     time.Duration // brokenResume: at - now
		auto   bool
	}{
		{"stop is not a break", brokenEn(outcomeReasonUserStop, "", func(en *TurnJournalEntry) { en.Outcome.Kind = turnOutcomeStopped }), brokenEnv{}, brokenDrop, 0, false},
		{"shutdown is the restart path's", brokenEn(outcomeReasonBridgeStopping, ""), brokenEnv{}, brokenDrop, 0, false},
		{"abandoned", brokenEn(outcomeReasonAgentError, "rate_limit", func(en *TurnJournalEntry) { en.Abandoned = true }), brokenEnv{}, brokenDrop, 0, false},
		{"watch stopped", brokenEn(outcomeReasonAgentError, "rate_limit"), brokenEnv{watchStopped: stopped}, brokenDrop, 0, false},
		{"a person wrote since", brokenEn(outcomeReasonAgentError, "rate_limit"), brokenEnv{humanAfter: yes}, brokenDrop, 0, false},
		{"idle watch took it", brokenEn(outcomeReasonAgentError, "transient"), brokenEnv{watchedByIdle: yes}, brokenLeave, 0, false},
		{"heartbeat", brokenEn(outcomeReasonAgentError, "transient", func(en *TurnJournalEntry) { en.Trigger = TurnTriggerHeartbeat }), brokenEnv{}, brokenDrop, 0, false},
		{"cron goes to cron_fail_wake", brokenEn(outcomeReasonAgentError, "transient", func(en *TurnJournalEntry) {
			en.Trigger, en.InitiatorKind, en.InitiatorID = TurnTriggerCron, TurnInitiatorTimer, "c1"
		}), brokenEnv{}, brokenLeave, 0, false},
		{"one-off timer re-runs", brokenEn(outcomeReasonAgentError, "transient", func(en *TurnJournalEntry) { en.TimerJobID = "j1" }), brokenEnv{timerWillRerun: func(string) bool { return true }}, brokenDrop, 0, false},
		{"two resumes without progress", brokenEn(outcomeReasonAgentError, "rate_limit", func(en *TurnJournalEntry) { en.NoProgressCount = 2 }), brokenEnv{}, brokenHandoff, 0, false},
		{"login lost", brokenEn(outcomeReasonAgentError, "permanent"), brokenEnv{}, brokenHandoff, 0, false},
		{"quota without reset time", brokenEn(outcomeReasonQuotaExhausted, "permanent"), brokenEnv{}, brokenHandoff, 0, false},
		{"quota back in 2m", brokenEn(outcomeReasonQuotaExhausted, "permanent", func(en *TurnJournalEntry) { en.Outcome.RetryAt = now.Add(2 * time.Minute) }), brokenEnv{}, brokenResume, 2 * time.Minute, false},
		{"quota back in 1h: tell, resume then", brokenEn(outcomeReasonQuotaExhausted, "permanent", func(en *TurnJournalEntry) { en.Outcome.RetryAt = now.Add(time.Hour) }), brokenEnv{}, brokenHandoff, 0, true},
		{"quota back in 84h: tell only", brokenEn(outcomeReasonQuotaExhausted, "permanent", func(en *TurnJournalEntry) { en.Outcome.RetryAt = now.Add(84 * time.Hour) }), brokenEnv{}, brokenHandoff, 0, false},
		{"rate limit, first break: 15s", brokenEn(outcomeReasonAgentError, "rate_limit"), brokenEnv{}, brokenResume, 15*time.Second - time.Second, false},
		{"second break: 1m", brokenEn(outcomeReasonProcessExit, "", func(en *TurnJournalEntry) { en.BreakCount = 2 }), brokenEnv{}, brokenResume, time.Minute - time.Second, false},
		{"third and later: 5m", brokenEn(outcomeReasonIdleTimeout, "", func(en *TurnJournalEntry) { en.BreakCount = 7 }), brokenEnv{}, brokenResume, 5*time.Minute - time.Second, false},
		{"retry-after used", brokenEn(outcomeReasonAgentError, "rate_limit", func(en *TurnJournalEntry) { en.Outcome.RetryAt = now.Add(40 * time.Second) }), brokenEnv{}, brokenResume, 40 * time.Second, false},
		{"cooldown pushes it back", brokenEn(outcomeReasonAgentError, "capacity"), brokenEnv{coolingUntil: now.Add(3 * time.Minute)}, brokenResume, 3 * time.Minute, false},
		{"too old", brokenEn(outcomeReasonAgentError, "transient", func(en *TurnJournalEntry) { en.StartedAt = now.Add(-3 * time.Hour) }), brokenEnv{}, brokenHandoff, 0, false},
		{"handed off with a time: resume then", brokenEn(outcomeReasonQuotaExhausted, "permanent", func(en *TurnJournalEntry) {
			en.HandedOffAt, en.Outcome.RetryAt = now.Add(-time.Hour), now.Add(time.Minute)
		}), brokenEnv{}, brokenResume, time.Minute, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.env.now = now
			d := decideBrokenTurn(tc.en, tc.env)
			if d.action != tc.action {
				t.Fatalf("action = %s (%s), want %s", d.action, d.reason, tc.action)
			}
			if tc.action == brokenResume {
				if got := d.at.Sub(now); got != tc.at {
					t.Fatalf("at = now+%s, want now+%s", got, tc.at)
				}
			}
			if (!d.autoAt.IsZero()) != tc.auto {
				t.Fatalf("autoAt = %v, want set=%v", d.autoAt, tc.auto)
			}
			if tc.action == brokenHandoff && d.why == "" {
				t.Fatal("a handoff must say why")
			}
		})
	}
}

func TestTurnBreakResumePromptDoesNotRepeatTheMessage(t *testing.T) {
	en := TurnJournalEntry{LastUserMessage: "把 #12 的 PR 合了然后发公告", LastStep: "Bash: gh pr merge 12", BreakCount: 1,
		Outcome: &turnOutcome{Kind: turnOutcomeBroken, Reason: outcomeReasonAgentError, ErrClass: "rate_limit"}}
	p := buildBrokenResumePrompt(en, false)
	for _, want := range []string{"上一轮因限流断了", "gh pr merge 12", "先核对做到哪", "不要重复已完成的对外动作", "接着做"} {
		if !strings.Contains(p, want) {
			t.Fatalf("prompt missing %q:\n%s", want, p)
		}
	}
	if strings.Contains(p, "原消息全文") {
		t.Fatalf("a resumed session must not get the message again:\n%s", p)
	}
	if !turnResumeNoticeLine(brokenResumeNotice(en)) {
		t.Fatal("the resume line must be sent as a bridge notice")
	}
}

// ---- the engine matrix: six ways a turn breaks × four places ----

// breakScriptAgent hands out a fresh breakScriptSession per start (a closed stream or a killed
// process leaves the old one dead), all reading one script: the next mode per prompt.
type breakScriptAgent struct {
	name    string // the provider: roles on different CLIs do not share a quota
	mu      sync.Mutex
	script  []string
	prompts []string
	started chan string // mode of each turn as it starts
}

func (a *breakScriptAgent) Name() string { return a.name }
func (a *breakScriptAgent) StartSession(context.Context, string) (AgentSession, error) {
	return &breakScriptSession{a: a, events: make(chan Event, 16), alive: true}, nil
}
func (a *breakScriptAgent) ListSessions(context.Context) ([]AgentSessionInfo, error) { return nil, nil }
func (a *breakScriptAgent) Stop() error                                              { return nil }

func (a *breakScriptAgent) promptsWith(sub string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, p := range a.prompts {
		if strings.Contains(p, sub) {
			n++
		}
	}
	return n
}
func (a *breakScriptAgent) promptCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.prompts)
}

type breakScriptSession struct {
	a      *breakScriptAgent
	mu     sync.Mutex
	events chan Event
	alive  bool
	closed bool
}

// Send plays the next mode. Every break first runs a tool, so the turn has done work outside
// (the 「先出工具再报错」 case the in-turn retry cannot take).
func (s *breakScriptSession) Send(prompt string, _ string, _ []ImageAttachment, _ []FileAttachment) error {
	a := s.a
	a.mu.Lock()
	a.prompts = append(a.prompts, prompt)
	mode := "ok"
	if len(a.script) > 0 {
		mode, a.script = a.script[0], a.script[1:]
	}
	a.mu.Unlock()
	if a.started != nil {
		select {
		case a.started <- mode:
		default:
		}
	}
	go func() {
		if mode == "ok" {
			s.emit(Event{Type: EventResult, Content: "done", Done: true})
			return
		}
		s.emit(Event{Type: EventToolUse, ToolName: "Bash", ToolInput: "gh pr merge 12"})
		s.emit(Event{Type: EventToolResult, ToolName: "Bash", ToolResult: "merged"})
		time.Sleep(20 * time.Millisecond)
		switch mode {
		case "rate_limit":
			s.emit(Event{Type: EventError, Error: errors.New("429 rate_limit_error: Number of request tokens has exceeded your per-minute rate limit")})
		case "stream_cut":
			s.closeEvents(true)
		case "killed":
			s.closeEvents(false)
		case "quota":
			s.emit(Event{Type: EventError, Error: errors.New("RESOURCE_EXHAUSTED (code 429) Individual quota reached. Resets in 83h59m53s")})
		case "login":
			s.emit(Event{Type: EventError, Error: errors.New("401 authentication_error: OAuth token has expired")})
		case "hang", "hold":
			// silent until the idle timeout (hang) or /stop (hold)
		}
	}()
	return nil
}

func (s *breakScriptSession) emit(ev Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.events <- ev
	}
}
func (s *breakScriptSession) closeEvents(alive bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.closed, s.alive = true, alive
		close(s.events)
	}
}
func (s *breakScriptSession) RespondPermission(string, PermissionResult) error { return nil }
func (s *breakScriptSession) Events() <-chan Event                             { return s.events }
func (s *breakScriptSession) CurrentSessionID() string                         { return "brk" }
func (s *breakScriptSession) Alive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.alive
}
func (s *breakScriptSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.alive = false
	return nil
}

type breakTestPlatform struct {
	exitTestPlatform
	mention string
}

func (p *breakTestPlatform) SelfMention() string { return p.mention }
func (p *breakTestPlatform) sentAll() []exitSent {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]exitSent(nil), p.out...)
}

type breakRole struct {
	e     *Engine
	agent *breakScriptAgent
	plats map[string]*breakTestPlatform
}

// turnBreakScale: the matrix runs every wait at 1/20 of its live length (15s → 750ms), so
// "within two minutes live" is "within six seconds" here.
const turnBreakScale = 20

func scaled(d time.Duration) time.Duration { return d / turnBreakScale }

func shortenTurnBreakWaits(t *testing.T) {
	t.Helper()
	backoff, scan, stagger, watch, rl := turnBreakBackoff, turnSuperviseScan, turnSuperviseStagger, watchTurnEndDelay, rateLimitBackoffBase
	turnBreakBackoff = []time.Duration{scaled(15 * time.Second), scaled(time.Minute), scaled(5 * time.Minute)}
	turnSuperviseScan = scaled(time.Minute)
	turnSuperviseStagger = scaled(10 * time.Second)
	watchTurnEndDelay = scaled(15 * time.Second)
	rateLimitBackoffBase = scaled(15 * time.Second)
	t.Cleanup(func() {
		turnBreakBackoff, turnSuperviseScan, turnSuperviseStagger, watchTurnEndDelay, rateLimitBackoffBase = backoff, scan, stagger, watch, rl
	})
}

func newBreakRole(t *testing.T, name, display, id string, lead bool, teamDir, dataDir string, parents mapParent) *breakRole {
	t.Helper()
	ag := &breakScriptAgent{name: "stub-" + name, started: make(chan string, 16)}
	r := &breakRole{agent: ag, plats: map[string]*breakTestPlatform{}}
	var ps []Platform
	for _, n := range []string{"discord", "cloud_web"} {
		p := &breakTestPlatform{mention: "<@" + id + ">"}
		p.n = n
		r.plats[n] = p
		ps = append(ps, p)
	}
	e := NewEngine(name, ag, ps, "", LangChinese)
	t.Cleanup(func() { e.cancel(); _ = e.Stop() })
	e.dataDir = dataDir
	e.SetTeam(teamDir, display, lead)
	e.SetWorkspaceParentResolver(parents)
	for _, p := range ps {
		e.markPlatformReady(p)
	}
	store, err := NewTimerStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.timerScheduler = NewTimerScheduler(store)
	t.Cleanup(e.timerScheduler.Stop)
	// "stuck, silent": the live idle timeout shortened (#2885 step 3 brings it to ten minutes)
	e.SetEventIdleTimeout(scaled(time.Minute))
	r.e = e
	return r
}

type breakPlace struct {
	name string
	// set up returns the role that runs the turn, the message, and the chat its initiator reads.
	setup func(t *testing.T, lead, worker *breakRole) (*breakRole, *Message, string)
}

var turnBreakPlaces = []breakPlace{
	{"chat/person", func(t *testing.T, lead, worker *breakRole) (*breakRole, *Message, string) {
		return worker, &Message{SessionKey: "discord:chatA:u1", Platform: "discord", UserID: "u1", UserName: "瑞凤", Content: "把 #12 合了", ReplyCtx: "discord:chatA:u1"}, "discord:chatA:u1"
	}},
	{"chat/lead", func(t *testing.T, lead, worker *breakRole) (*breakRole, *Message, string) {
		return worker, &Message{SessionKey: "discord:chatA:1001", Platform: "discord", UserID: "1001", UserName: "橘", FromBot: true, Mentioned: true, Content: "<@1002> 把 #12 合了", ReplyCtx: "discord:chatA:1001"}, "discord:chatA:1001"
	}},
	{"workspace", func(t *testing.T, lead, worker *breakRole) (*breakRole, *Message, string) {
		e := lead.e
		e.handoffWatchOn.Store(true)
		now := time.Now()
		ws, chat := "discord:ws1", "discord:chatA"
		teamWorkspaceStore.mu.Lock()
		st := testLoadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
		st.Handoffs = map[string][]TeamHandoff{ws: {{Chat: chat, At: now, Due: now.Add(time.Hour), Owner: "橘", Title: "#170 额度用量快捷按钮", Board: 170}}}
		err := saveTeamWorkspacesLocked(teamWorkspacePath(e.dataDir), st)
		teamWorkspaceStore.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		writeReleaseBoard(t, e, map[string]any{"id": 170, "what": "额度用量快捷按钮", "status": "进行中", "who": "橘", "ws": ws, "chat": chat})
		return lead, &Message{SessionKey: ws, Platform: "discord", UserID: "human", Content: "接着做 #170", ReplyCtx: ws}, ws
	}},
	{"cloud_web", func(t *testing.T, lead, worker *breakRole) (*breakRole, *Message, string) {
		return worker, &Message{SessionKey: "cloud_web:chatA:u1", Platform: "cloud_web", UserID: "u1", UserName: "瑞凤", Content: "把 #12 合了", ReplyCtx: "cloud_web:chatA:u1"}, "cloud_web:chatA:u1"
	}},
}

var turnBreakModes = []struct{ mode, label string }{
	{"rate_limit", "动过工具后限流"},
	{"stream_cut", "动过工具后断流"},
	{"killed", "进程被杀"},
	{"hang", "卡死不出声"},
	{"quota", "额度用完"},
	{"login", "登录失效"},
}

// breakSeen is what came of a broken turn, looked at once.
type breakSeen struct {
	resumed   bool // the same role got the 「上一轮因…断了」 resume prompt
	rewoken   bool // the same role got another turn (the idle watch's wake)
	leadWoken bool // the primary role got a turn about it
	told      bool // the initiator's chat got the 「⚠️ 这件活停了…」 hand-off line
	mentioned bool // the initiator was mentioned in the chat (a role)
}

func (s breakSeen) any() bool { return s.resumed || s.rewoken || s.leadWoken || s.told || s.mentioned }

func (s breakSeen) String() string {
	var out []string
	if s.resumed {
		out = append(out, "续做（原会话）")
	}
	if s.rewoken {
		out = append(out, "看门叫醒本角色")
	}
	if s.leadWoken {
		out = append(out, "叫醒主角色")
	}
	if s.told {
		out = append(out, "频道告知发起人")
	}
	if s.mentioned {
		out = append(out, "频道@发起角色")
	}
	if len(out) == 0 {
		return "无"
	}
	return strings.Join(out, "+")
}

func lookBreak(runner, lead *breakRole, chat string, firstPrompts int) breakSeen {
	var s breakSeen
	s.resumed = runner.agent.promptsWith("断了）在做") > 0
	s.rewoken = !s.resumed && runner.agent.promptCount() > firstPrompts
	if lead != runner {
		s.leadWoken = lead.agent.promptsWith("断了") > 0 || lead.agent.promptCount() > 0
	}
	for _, p := range runner.plats {
		for _, m := range p.sentAll() {
			if strings.Contains(m.text, "⚠️ "+brokenHandoffHead) {
				s.told = true
			}
			if lead != runner && strings.Contains(m.text, "<@1001>") {
				s.mentioned = true
			}
		}
	}
	return s
}

type breakCell struct {
	mode, label, place string
	seen               breakSeen
	took               time.Duration
}

func runBreakCell(t *testing.T, mode string, place breakPlace, stop bool) (breakSeen, time.Duration) {
	t.Helper()
	resetTeamTurns(t)
	teamDir, dataDir := t.TempDir(), t.TempDir()
	parents := mapParent{"discord:ws1": "discord:chatA"}
	lead := newBreakRole(t, "orange", "橘", "1001", true, teamDir, dataDir, parents)
	worker := newBreakRole(t, "whale", "鲸鱼娘", "1002", false, teamDir, dataDir, parents)
	writePassWakeLeadSelection(t, dataDir, "orange", "橘")
	rm := NewRelayManager("") // no data dir: its balance watch would outlive the fake clock
	rm.RegisterEngine(lead.e.name, lead.e)
	rm.RegisterEngine(worker.e.name, worker.e)
	lead.e.relayManager, worker.e.relayManager = rm, rm

	runner, msg, chat := place.setup(t, lead, worker)
	runner.agent.script = []string{mode}
	session := runner.e.sessions.GetOrCreateActive(msg.SessionKey)
	runner.e.handleMessage(runner.plats[msg.Platform], msg)
	select {
	case <-runner.agent.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the turn never started")
	}
	if stop {
		inputWait(t, func() bool { return runner.agent.promptCount() == 1 })
		time.Sleep(50 * time.Millisecond)
		if !runner.e.stopInteractiveSessionForAbort(msg.SessionKey) {
			t.Fatal("/stop found no turn")
		}
	}
	broke := time.Now()
	inputWait(t, func() bool { return !session.Busy() })
	budget := scaled(2 * time.Minute)
	deadline := broke.Add(budget)
	var seen breakSeen
	for time.Now().Before(deadline) {
		seen = lookBreak(runner, lead, chat, 1)
		if seen.any() && !stop {
			// the time is the first sign; look a little longer for the rest (tell + wake the lead)
			took := time.Since(broke)
			time.Sleep(scaled(10 * time.Second))
			return lookBreak(runner, lead, chat, 1), took
		}
		time.Sleep(10 * time.Millisecond)
	}
	return lookBreak(runner, lead, chat, 1), time.Since(broke)
}

// runBreakCellFakeClock is runBreakCell on a fake clock. The cell's budget is about the waits the
// bridge plans, but every journal write is an fsync: on the real clock one slow disk write on a
// CI runner ate the two seconds left over in the "hang" cells. The fake clock stands still while
// anything is running or writing.
func runBreakCellFakeClock(t *testing.T, mode string, place breakPlace, stop bool) (seen breakSeen, took time.Duration) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) { seen, took = runBreakCell(t, mode, place, stop) })
	return seen, took
}

// TestTurnBreakMatrix: each way a turn breaks off, in each place a turn runs, must be resumed or
// its initiator woken within two minutes (live time; run here at 1/turnBreakScale), and /stop
// must be neither.
func TestTurnBreakMatrix(t *testing.T) {
	shortenTurnBreakWaits(t)
	var cells []breakCell
	for _, m := range turnBreakModes {
		for _, place := range turnBreakPlaces {
			t.Run(m.mode+"/"+place.name, func(t *testing.T) {
				seen, took := runBreakCellFakeClock(t, m.mode, place, false)
				cells = append(cells, breakCell{m.mode, m.label, place.name, seen, took})
				if !seen.any() {
					t.Fatalf("%s in %s: nothing within %s (live 2m)", m.label, place.name, scaled(2*time.Minute))
				}
				if (m.mode == "quota" || m.mode == "login") && seen.resumed {
					t.Fatalf("%s in %s: resumed though waiting does not help", m.label, place.name)
				}
			})
		}
	}
	t.Run("stop/chat/person", func(t *testing.T) {
		seen, took := runBreakCellFakeClock(t, "hold", turnBreakPlaces[0], true)
		cells = append(cells, breakCell{"stop", "/stop 主动停", turnBreakPlaces[0].name, seen, took})
		if seen.any() {
			t.Fatalf("/stop must not be resumed or handed on: %s", seen)
		}
	})
	var b strings.Builder
	fmt.Fprintf(&b, "\n所有等待按 1/%d 缩短（假时钟，写盘快慢不算在内）；耗时从这轮开始算起，到第一个续做/叫醒/告知信号。\n| 断法 | 位置 | 结果 | 实测耗时 | 线上折算 |\n|---|---|---|---|---|\n", turnBreakScale)
	for _, c := range cells {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", c.label, c.place, c.seen, c.took.Round(time.Millisecond), (c.took * turnBreakScale).Round(time.Second))
	}
	t.Log(b.String())
}
