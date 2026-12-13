package core

import (
	"context"
	"errors"
	"testing"
	"time"
)

// startedModelSession runs on the model StartSession was given and answers each prompt.
type startedModelSession struct{ *controllableAgentSession }

func (s *startedModelSession) Send(string, string, []ImageAttachment, []FileAttachment) error {
	s.events <- Event{Type: EventResult, Content: "ok", Done: true}
	return nil
}

// #2819: the channel kept the Gemini model its tier had when it was picked; the role's
// config then moved to Claude. A cron turn starts on the config's model and reports it.
func TestCronStartsOnCurrentTierModel(t *testing.T) {
	for _, tc := range []struct {
		name  string
		sel   sessionModelSelection
		setup func(*Engine)
		want  string
	}{
		{name: "stale task tier", sel: sessionModelSelection{Model: "gemini-old", Tier: tierTask}, want: "claude-task"},
		{name: "stale chat tier", sel: sessionModelSelection{Model: "gemini-old", Tier: tierChat}, want: "claude-chat"},
		{name: "hand pick stays", sel: sessionModelSelection{Model: "picked"}, want: "picked"},
		{name: "workspace untouched", sel: sessionModelSelection{Model: "gemini-old", Tier: tierTask}, want: "gemini-old",
			setup: func(e *Engine) { e.workspaceChatForTest = func(string) bool { return true } }},
		{name: "pinned channel untouched", sel: sessionModelSelection{Model: "gemini-old", Tier: tierTask}, want: "gemini-old",
			setup: func(e *Engine) { e.SetSessionModels(map[string]string{"test:c1": "gemini-pinned"}) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var started []string
			var live *startedModelSession
			ag := &controllableAgent{startSessionFn: func(ctx context.Context, _ string) (AgentSession, error) {
				model, _ := SessionModelAndEffort(ctx, "agent-default", "")
				started = append(started, model)
				live = &startedModelSession{newControllableSession("s1")}
				live.model = model
				return live, nil
			}}
			e := NewEngine("test", ag, []Platform{&cronCapPlatform{stubPlatformEngine{n: "test"}}}, "", LangEnglish)
			t.Cleanup(func() { _ = e.Stop() })
			e.SetModelTiers("gemini-old", "gemini-old", "", "", 10)
			if _, err := e.updateSessionModelState("test:c1", tc.sel, false, nil); err != nil {
				t.Fatal(err)
			}
			e.SetModelTiers("claude-chat", "claude-task", "", "", 10)
			if tc.setup != nil {
				tc.setup(e)
			}
			if err := e.ExecuteCronJob(&CronJob{ID: "j", SessionKey: "test:c1", Prompt: "go"}); err != nil {
				t.Fatal(err)
			}
			if len(started) != 1 || started[0] != tc.want {
				t.Fatalf("started on %v, want [%s]", started, tc.want)
			}
			if live.GetModel() != started[0] {
				t.Fatalf("reports %q, started on %q", live.GetModel(), started[0])
			}
			if m := e.turnModelFor("test:c1"); m != "" {
				t.Fatalf("the cron turn's model %q leaks into the chat's next start", m)
			}
		})
	}
	e := &Engine{}
	e.SetModelTiers("claude-chat", "claude-task", "", "", 10)
	if _, err := e.updateSessionModelState("k", sessionModelSelection{Model: "gemini-old", Tier: tierChat}, false, nil); err != nil {
		t.Fatal(err)
	}
	if m := scheduledTierModel(e, &Message{UserID: "u"}, "k"); m != "" {
		t.Fatalf("user turn changed to %q", m)
	}
}

// #2819: a session on pool-a (Gemini, 0% left until T) runs in a role whose default model
// is on pool-b (Claude, 99% left). Its exhaustion cools pool-a until T and the early probe,
// which measures pool-b, does not lift it. A session that does not report its model is the
// old behavior: pool-b is charged and lifted an hour later.
func TestQuotaExhaustionChargedToSessionModelSurvivesEarlyProbe(t *testing.T) {
	for _, reports := range []bool{true, false} {
		e, a := scopedQuotaFixture(t)
		rm := NewRelayManager(e.dataDir)
		e.SetRelayManager(rm)
		rm.RegisterEngine(e.name, e)
		a.model = "B"
		reset := time.Now().Add(38*time.Hour + 45*time.Minute + 59*time.Second)
		a.reports = map[string]*UsageReport{"B": {QuotaGroup: "pool-b", Buckets: []UsageBucket{
			{QuotaGroup: "pool-a", LimitReached: true, Windows: []UsageWindow{{UsedPercent: 100, ResetAtUnix: reset.Unix()}}},
			{QuotaGroup: "pool-b", Windows: []UsageWindow{{UsedPercent: 1}}},
		}}}
		full := newControllableSession("s")
		full.model = "A"
		var as AgentSession = full
		if !reports {
			as = struct{ AgentSession }{full} // hides GetModel
		}
		e.observeQuotaEventFor(Event{Type: EventError, Error: errors.New("Individual quota reached. Resets in 38h45m59s.")},
			"", as, e.quotaScopeOfSession(a, as))
		e.waitQuotaUpdates()
		now := time.Now()
		e.quotaTick(now)
		e.quotaTick(now.Add(quotaProbeBackoffMax + time.Second))

		poolA := e.quotaCoolingFor(e.quotaScopeFor(a, "A"))
		poolB := e.quotaCoolingFor(e.quotaScopeFor(a, "B"))
		if !poolB.IsZero() {
			t.Fatalf("reports=%v: pool-b (99%% left) cooling until %v", reports, poolB)
		}
		if reports && poolA.Before(reset.Add(-time.Minute)) {
			t.Fatalf("pool-a cooling = %v, want kept until %v", poolA, reset)
		}
		if !reports && !poolA.IsZero() {
			t.Fatalf("old behavior setup: pool-a charged until %v", poolA)
		}
	}
}
