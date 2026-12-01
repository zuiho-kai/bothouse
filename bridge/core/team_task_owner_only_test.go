package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// #2094: 龙娘, called into 彩虹猫's workspace, handed 彩虹猫's task back. Only the owner may.
func TestWorkspaceExitRefusesARoleThatIsNotTheOwner(t *testing.T) {
	e, _, p := exitFixture(t, mapParent{"ws1": "chat1"})
	e.SetTeam(t.TempDir(), "橘", true)
	e.markPlatformReady(p)
	exitBoardItem(t, e, 771, "彩虹猫的活")
	if err := e.ClaimTeamWorkspaceTask("discord:chat1", "ws1", "工作区1", "caihongmao", "彩虹猫的活", 771); err != nil {
		t.Fatal(err)
	}
	_, err := e.WorkspaceExit(e.ctx, exitWSKey, team.ExitKindReport, "[report] #771 背景：不是我的活。\n已经完成。\n要你做的：没有。\n给你的：无\n我加的：无")
	if !errors.Is(err, ErrWorkspaceExitNotOwner) {
		t.Fatalf("a non-owner's handback = %v, want ErrWorkspaceExitNotOwner", err)
	}
	if task, _, err := e.TeamTask(771); err != nil || task.State != TeamTaskDispatched {
		t.Fatalf("task changed by a refused handback: %+v err=%v", task, err)
	}
	if !notWorkspaceOwner(e, p, exitWSKey, 0) {
		t.Fatal("橘 counted as the owner of caihongmao's task")
	}
	if err := e.ClaimTeamWorkspaceTask("discord:chat1", "ws1", "工作区1", e.name, "彩虹猫的活", 771); err == nil && notWorkspaceOwner(e, p, exitWSKey, 771) {
		t.Fatal("the owner named by project is not the owner")
	}
}

// A teammate's @ in a workspace wakes only the role working the task there.
func TestTeammateCallInWorkspaceWakesOnlyTheOwner(t *testing.T) {
	e, _, p := exitFixture(t, mapParent{"ws1": "chat1"})
	e.SetTeam(t.TempDir(), "橘", true)
	e.markPlatformReady(p)
	call := &Message{SessionKey: exitWSKey, Mentioned: true, FromBot: true, UserName: "彩虹猫", Content: "进度：原句 @橘"}
	if got := e.addresseeOf(p, call); got != AddrSelf {
		t.Fatalf("no task in the workspace: addressee = %v, want self", got)
	}
	if err := e.ClaimTeamWorkspaceTask("discord:chat1", "ws1", "工作区1", "caihongmao", "彩虹猫的活", 771); err != nil {
		t.Fatal(err)
	}
	if got := e.addresseeOf(p, call); got != AddrOther {
		t.Fatalf("teammate's call to a non-owner: addressee = %v, want other", got)
	}
	person := *call
	person.FromBot = false
	if got := e.addresseeOf(p, &person); got != AddrSelf {
		t.Fatalf("a person's call: addressee = %v, want self", got)
	}
}

// #2098: #2082's wake was held by a cooldown 16:49→18:40; meanwhile #2082 closed and #2094 took
// 工作区6, and the wake ran there. The wake set through the API belongs to the task handed there.
func TestHandoffWakeIsDroppedWhenItsTaskLeftTheWorkspace(t *testing.T) {
	e, agent, ts := taskTimerFixture(t)
	api := &APIServer{timer: ts, engines: map[string]*Engine{e.name: e}}
	body, _ := json.Marshal(TimerAddRequest{Project: e.name, SessionKey: "discord:ws1", Delay: "1h",
		Description: "工作区接手：t", Prompt: "你是工作区频道里的主角色，接手 #7", Handoff: true})
	rec := httptest.NewRecorder()
	api.handleTimerAdd(rec, httptest.NewRequest(http.MethodPost, "/timer/add", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("timer add: %d %s", rec.Code, rec.Body.String())
	}
	var wake *TimerJob
	for _, j := range ts.store.ListPending() {
		if j.Handoff {
			wake = j
		}
	}
	if wake == nil || wake.TaskHandoff == "" || wake.TaskHandoff != e.workspaceHandoffID("discord:ws1") {
		t.Fatalf("handoff wake = %+v, want bound to task #7's handoff", wake)
	}

	if freed, err := e.ParkTeamWorkspaceWhy("discord:ws1", "", time.Time{}, "workspace park", false); err != nil || !freed {
		t.Fatalf("park = %v, %v", freed, err)
	}
	if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws1", "工作区1", "", "u", 8); err != nil {
		t.Fatal(err)
	}
	ts.executeJob(wake.ID)
	if got := ts.store.Get(wake.ID); !got.Fired || !strings.Contains(got.LastError, "no longer in") {
		t.Fatalf("wake after its task left = %+v, want dropped", got)
	}
	if n := agent.session.normal.Load() + agent.session.strict.Load(); n != 0 {
		t.Fatalf("%d prompts reached ws1, now task 8's", n)
	}
}

type mentionTestPlatform struct {
	*exitTestPlatform
	selfID string
}

func (p *mentionTestPlatform) SelfMention() string {
	if p.selfID == "" {
		return ""
	}
	return "<@" + p.selfID + ">"
}

func workspaceMentionFixture(t *testing.T, withGate bool) (map[string]*Engine, map[string]*inputTestAgent, map[string]*mentionTestPlatform, *TimerScheduler, string) {
	t.Helper()
	dir := t.TempDir()
	rm := NewRelayManager(dir)
	store, err := NewTimerStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ts := NewTimerScheduler(store)
	t.Cleanup(ts.Stop)

	gateSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"action": "reply", "reason": "test"})
	}))
	t.Cleanup(gateSrv.Close)

	engines := map[string]*Engine{}
	agents := map[string]*inputTestAgent{}
	platforms := map[string]*mentionTestPlatform{}
	parents := mapParent{"ws-room": "chat-room"}

	for _, spec := range []struct {
		name    string
		display string
		selfID  string
		lead    bool
	}{
		{"alpha", "Alpha", "bot-alpha", true},
		{"beta", "Beta", "bot-beta", false},
		{"gamma", "Gamma", "bot-gamma", false},
	} {
		as := &inputTestSession{events: make(chan Event, 32), prompts: make(chan string, 32), id: spec.name}
		ag := &inputTestAgent{session: as, requested: make(chan string, 32)}
		ep := &exitTestPlatform{inputTestPlatform: inputTestPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}}}
		p := &mentionTestPlatform{exitTestPlatform: ep, selfID: spec.selfID}
		e := NewEngine(spec.name, ag, []Platform{p}, "", LangEnglish)
		e.dataDir = dir
		disp := spec.display
		e.displayName.Store(&disp)
		e.SetTeam(dir, spec.display, spec.lead)
		e.SetWorkspaceParentResolver(parents)
		e.SetRelayManager(rm)
		rm.RegisterEngine(spec.name, e)
		e.SetTimerScheduler(ts)
		ts.RegisterEngine(spec.name, e)
		e.markPlatformReady(p)
		if withGate {
			e.SetGate(gateSrv.URL, 2000, "context")
		}
		engines[spec.name], agents[spec.name], platforms[spec.name] = e, ag, p
		t.Cleanup(func() { e.cancel(); _ = e.Stop() })
	}
	rm.Bind("discord", "chat-room", map[string]string{"alpha": "Alpha", "beta": "Beta", "gamma": "Gamma"})
	if err := engines["alpha"].ClaimTeamWorkspaceTask("discord:chat-room", "ws-room", "工作区1", "alpha", "sample task", 42); err != nil {
		t.Fatal(err)
	}
	return engines, agents, platforms, ts, "discord:ws-room:bot-alpha"
}

func TestWorkspaceNonOwnerMentionHint_GateOnAndOff(t *testing.T) {
	for _, withGate := range []bool{false, true} {
		name := "gate-off"
		if withGate {
			name = "gate-on"
		}
		t.Run(name, func(t *testing.T) {
			engines, agents, platforms, ts, wsSession := workspaceMentionFixture(t, withGate)
			beta, pBeta := engines["beta"], platforms["beta"]
			s := beta.sessions.GetOrCreateActive(wsSession)

			newCall := func(id string) *Message {
				return &Message{
					SessionKey: wsSession,
					ChannelID:  "ws-room",
					Platform:   "discord",
					MessageID:  id,
					UserID:     "bot-alpha",
					UserName:   "Alpha",
					Content:    "<@bot-beta> please check this",
					Mentioned:  true,
					FromBot:    true,
					ReplyCtx:   "discord:ws-room",
					burstDone:  withGate,
				}
			}
			call := newCall("msg-1")
			if !beta.applyGate(pBeta, call, s, wsSession) {
				t.Fatalf("expected non-owner bot mention in workspace to be held as context")
			}
			if got := len(agents["beta"].session.prompts); got != 0 {
				t.Fatalf("non-owner agent received %d prompts, want 0", got)
			}
			sent := pBeta.sentTo("discord:ws-room")
			if len(sent) != 1 {
				t.Fatalf("expected 1 hint sent to workspace, got %d (%v)", len(sent), sent)
			}
			hint := sent[0]
			if !strings.Contains(hint, "bothouse relay send --to beta") || !strings.Contains(hint, "Beta / beta") {
				t.Fatalf("hint %q missing relay command or role label", hint)
			}
			if strings.Contains(hint, "@") {
				t.Fatalf("hint %q must not contain @ mentions", hint)
			}
			if strings.HasPrefix(hint, "❌") || strings.HasPrefix(hint, "⚠️") {
				t.Fatalf("hint %q must not start with error alert prefix", hint)
			}

			// Passing the hint itself into alpha (owner) and gamma (non-owner) must not wake either bot.
			for _, targetName := range []string{"alpha", "gamma"} {
				te, tp := engines[targetName], platforms[targetName]
				tsess := te.sessions.GetOrCreateActive("discord:ws-room:bot-beta")
				echo := &Message{
					SessionKey: "discord:ws-room:bot-beta",
					ChannelID:  "ws-room",
					Platform:   "discord",
					MessageID:  "msg-hint",
					UserID:     "bot-beta",
					UserName:   "Beta",
					Content:    hint,
					Mentioned:  false,
					FromBot:    true,
					ReplyCtx:   "discord:ws-room",
					burstDone:  withGate,
				}
				if !te.applyGate(tp, echo, tsess, echo.SessionKey) {
					t.Fatalf("%s unexpectedly woke on the hint message", targetName)
				}
			}

			// Duplicate evaluation of the same MessageID must not emit another hint.
			if !beta.applyGate(pBeta, newCall("msg-1"), s, wsSession) {
				t.Fatalf("duplicate evaluation should still drop")
			}
			if got := len(pBeta.sentTo("discord:ws-room")); got != 1 {
				t.Fatalf("duplicate MessageID sent %d hints, want 1", got)
			}

			// Repeated mention from the same sender in cooldown must not loop or spam.
			if !beta.applyGate(pBeta, newCall("msg-2"), s, wsSession) {
				t.Fatalf("repeat call should still drop")
			}
			if got := len(pBeta.sentTo("discord:ws-room")); got != 1 {
				t.Fatalf("repeat call within cooldown sent %d hints, want 1", got)
			}

			// Owner alpha should receive exactly one wake prompt pointing to relay.
			select {
			case prompt := <-agents["alpha"].session.prompts:
				if !strings.Contains(prompt, "bothouse relay send --to beta") {
					t.Fatalf("owner wake prompt %q missing relay guidance", prompt)
				}
				agents["alpha"].session.events <- Event{Type: EventResult, Content: "ok", Done: true}
			case <-time.After(2 * time.Second):
				t.Fatalf("timed out waiting for owner wake prompt")
			}
			select {
			case extra := <-agents["alpha"].session.prompts:
				t.Fatalf("unexpected second owner wake prompt: %q", extra)
			case <-time.After(50 * time.Millisecond):
			}

			// Human speech resets the cooldown, allowing a fresh hint afterwards.
			human := &Message{
				SessionKey: wsSession,
				ChannelID:  "ws-room",
				Platform:   "discord",
				MessageID:  "msg-human",
				UserID:     "human-1",
				UserName:   "User",
				Content:    "please check",
				Mentioned:  true,
				FromBot:    false,
				ReplyCtx:   "discord:ws-room",
				burstDone:  withGate,
			}
			if beta.applyGate(pBeta, human, s, wsSession) {
				t.Fatalf("human mention in workspace should not be dropped")
			}
			if !beta.applyGate(pBeta, newCall("msg-3"), s, wsSession) {
				t.Fatalf("call after human reset should still drop")
			}
			if got := len(pBeta.sentTo("discord:ws-room")); got != 2 {
				t.Fatalf("after human reset got %d hints, want 2", got)
			}
			select {
			case prompt := <-agents["alpha"].session.prompts:
				if !strings.Contains(prompt, "bothouse relay send --to beta") {
					t.Fatalf("owner wake prompt after reset %q missing relay guidance", prompt)
				}
				agents["alpha"].session.events <- Event{Type: EventResult, Content: "ok", Done: true}
			case <-time.After(2 * time.Second):
				t.Fatalf("timed out waiting for owner wake prompt after human reset")
			}
			_ = ts
		})
	}
}

func TestWorkspaceNonOwnerMentionHint_NonOwnerCallerAndPassThrough(t *testing.T) {
	engines, _, platforms, ts, _ := workspaceMentionFixture(t, false)
	beta, pBeta := engines["beta"], platforms["beta"]
	alpha, pAlpha := engines["alpha"], platforms["alpha"]

	// A non-owner bot (gamma) calling beta in alpha's workspace sends a channel hint,
	// but does not wake gamma (single-owner isolation).
	wsGamma := "discord:ws-room:bot-gamma"
	callFromGamma := &Message{
		SessionKey: wsGamma,
		ChannelID:  "ws-room",
		Platform:   "discord",
		MessageID:  "msg-g1",
		UserID:     "bot-gamma",
		UserName:   "Gamma",
		Content:    "<@bot-beta> help",
		Mentioned:  true,
		FromBot:    true,
		ReplyCtx:   "discord:ws-room",
	}
	if !beta.applyGate(pBeta, callFromGamma, beta.sessions.GetOrCreateActive(wsGamma), wsGamma) {
		t.Fatalf("expected non-owner call from gamma to be dropped")
	}
	if got := len(pBeta.sentTo("discord:ws-room")); got != 1 {
		t.Fatalf("expected 1 channel hint for gamma call, got %d", got)
	}
	for _, j := range ts.store.ListPending() {
		if j.Project == "gamma" {
			t.Fatalf("non-owner caller gamma must not be woken: %+v", j)
		}
	}

	// Calling the workspace owner (alpha) passes through with no hint.
	callOwner := &Message{
		SessionKey: "discord:ws-room:bot-gamma",
		ChannelID:  "ws-room",
		Platform:   "discord",
		MessageID:  "msg-o1",
		UserID:     "bot-gamma",
		UserName:   "Gamma",
		Content:    "<@bot-alpha> status",
		Mentioned:  true,
		FromBot:    true,
		ReplyCtx:   "discord:ws-room",
	}
	if alpha.applyGate(pAlpha, callOwner, alpha.sessions.GetOrCreateActive(callOwner.SessionKey), callOwner.SessionKey) {
		t.Fatalf("calling workspace owner must not be dropped")
	}
	if got := len(pAlpha.sentTo("discord:ws-room")); got != 0 {
		t.Fatalf("calling workspace owner must not send hint, got %v", pAlpha.sentTo("discord:ws-room"))
	}

	// Calling beta in the ordinary group chat (not a workspace) passes through with no hint.
	groupCall := &Message{
		SessionKey: "discord:chat-room:bot-alpha",
		ChannelID:  "chat-room",
		Platform:   "discord",
		MessageID:  "msg-grp",
		UserID:     "bot-alpha",
		UserName:   "Alpha",
		Content:    "<@bot-beta> hello",
		Mentioned:  true,
		FromBot:    true,
		ReplyCtx:   "discord:chat-room",
	}
	if beta.applyGate(pBeta, groupCall, beta.sessions.GetOrCreateActive(groupCall.SessionKey), groupCall.SessionKey) {
		t.Fatalf("calling teammate in non-workspace chat must not be dropped")
	}
	if got := len(pBeta.sentTo("discord:chat-room")); got != 0 {
		t.Fatalf("non-workspace call must not send hint, got %v", pBeta.sentTo("discord:chat-room"))
	}
}

func TestWorkspaceNonOwnerMentionHint_ConcurrentMultiTarget(t *testing.T) {
	// Verify that one owner message mentioning multiple non-owner teammates concurrently
	// schedules distinct atomic wake jobs (one per target) with zero dropped targets,
	// zero duplicate job IDs, and zero leftover pending jobs.
	for iter := 0; iter < 5; iter++ {
		engines, agents, platforms, ts, wsSession := workspaceMentionFixture(t, false)

		var wg sync.WaitGroup
		start := make(chan struct{})
		for _, target := range []string{"beta", "gamma"} {
			e, p := engines[target], platforms[target]
			s := e.sessions.GetOrCreateActive(wsSession)
			msg := &Message{
				SessionKey: wsSession,
				ChannelID:  "ws-room",
				Platform:   "discord",
				MessageID:  "msg-multi",
				UserID:     "bot-alpha",
				UserName:   "Alpha",
				Content:    "<@bot-beta> <@bot-gamma> please review",
				Mentioned:  true,
				FromBot:    true,
				ReplyCtx:   "discord:ws-room",
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if !e.applyGate(p, msg, s, wsSession) {
					t.Errorf("iter %d: non-owner %s unexpectedly woke", iter, e.name)
				}
			}()
		}
		close(start)
		wg.Wait()

		seenTargets := map[string]bool{}
		deadline := time.After(2 * time.Second)
		for len(seenTargets) < 2 {
			select {
			case prompt := <-agents["alpha"].session.prompts:
				for _, target := range []string{"beta", "gamma"} {
					if strings.Contains(prompt, "relay send --to "+target) {
						seenTargets[target] = true
					}
				}
				agents["alpha"].session.events <- Event{Type: EventResult, Content: "ok", Done: true}
			case <-deadline:
				t.Fatalf("iter %d: timed out waiting for owner wakes, got %v", iter, seenTargets)
			}
		}

		// Wait briefly for the timer scheduler to mark both jobs fired.
		var pending int
		for wait := 0; wait < 40; wait++ {
			pending = len(ts.store.ListPending())
			if pending == 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if pending != 0 {
			t.Fatalf("iter %d: expected 0 pending wake jobs, got %d", iter, pending)
		}
		jobs := ts.store.List()
		if len(jobs) != 2 {
			t.Fatalf("iter %d: expected 2 wake jobs (one per target), got %d", iter, len(jobs))
		}
		if jobs[0].ID == jobs[1].ID {
			t.Fatalf("iter %d: expected distinct wake job IDs, got duplicate %q", iter, jobs[0].ID)
		}
	}

	// Concurrent wake calls for the same target and MessageID must add only one job via addJob(job, true).
	engines, agents, _, ts, wsSession := workspaceMentionFixture(t, false)
	beta := engines["beta"]
	h, plat, ok := workspaceNonOwnerHandoff(beta, nil, wsSession, 0)
	if !ok {
		t.Fatal("expected active workspace handoff")
	}
	chatKey := teamChatKey(wsSession)
	handoffID := teamHandoffID(h)
	who := workspaceRoleLabel(beta)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 4; i++ {
		msg := &Message{
			SessionKey: wsSession,
			ChannelID:  "ws-room",
			Platform:   "discord",
			MessageID:  "msg-same-target",
			UserID:     "bot-alpha",
			UserName:   "Alpha",
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			wakeWorkspaceOwnerOnNonOwnerMention(beta, plat, chatKey, handoffID, h, msg, who)
		}()
	}
	close(start)
	wg.Wait()

	select {
	case prompt := <-agents["alpha"].session.prompts:
		if !strings.Contains(prompt, "relay send --to beta") {
			t.Fatalf("unexpected wake prompt: %q", prompt)
		}
		agents["alpha"].session.events <- Event{Type: EventResult, Content: "ok", Done: true}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for deduplicated owner wake")
	}
	if jobs := ts.store.List(); len(jobs) != 1 {
		t.Fatalf("expected 1 deduplicated wake job, got %d", len(jobs))
	}
}
