package core

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// #2343: an ID the backend does not list (a model newer than its catalog code, a relay's own
// name) is passed through, list or no list; only a display name is refused.
func TestQueueModelSwitchAcceptsUnlistedID(t *testing.T) {
	for _, models := range [][]ModelOption{nil, {{Name: "gemini-4-neon-high"}}} {
		agent := &stubStrictModelAgent{models: models}
		e := NewEngine("test", agent, nil, "", LangEnglish)
		t.Cleanup(func() { e.Stop() })
		r := e.QueueModelSwitch(context.Background(), "test", "gemini-9-brand-new", "", false)
		if !r.OK || r.Model != "gemini-9-brand-new" || !strings.Contains(r.Message, "not in this backend's model list") {
			t.Fatalf("unlisted ID refused (catalog %v): %+v", models, r)
		}
		if st := e.ModelStatus(context.Background(), "test"); st.Pending != "gemini-9-brand-new" {
			t.Fatalf("pending = %q", st.Pending)
		}
		r = e.QueueModelSwitch(context.Background(), "test", "Gemini 9 Brand New", "", false)
		if r.OK || !strings.Contains(r.Message, "display name") || len(r.Candidates) != len(models) {
			t.Fatalf("display name queued (catalog %v): %+v", models, r)
		}
	}
}

func TestResolveModelQuery(t *testing.T) {
	options := []ModelOption{{Name: "relay/opus-5", Alias: "opus"}, {Name: "relay/opus-5-5"}, {Name: "relay/opus55"}}
	for _, option := range options {
		got, candidates := resolveModelQuery(option.Name, options)
		if got != option.Name || len(candidates) != 0 {
			t.Fatalf("exact ID changed: %q -> %q", option.Name, got)
		}
	}
	for query, want := range map[string]string{"opus": "relay/opus-5", "RELAY/OPUS-5-5": "relay/opus-5-5", "unknown/model": "unknown/model", "opus5.5": "opus5.5"} {
		if got, _ := resolveModelQuery(query, options); got != want {
			t.Fatalf("%q -> %q, want %q", query, got, want)
		}
	}
	for _, query := range []string{"v4.1 falsh", "Opus 5.5", ""} {
		got, candidates := resolveModelQuery(query, options)
		if got != "" || len(candidates) != len(options) {
			t.Fatalf("display name %q -> %q", query, got)
		}
	}
}

func TestEffortVariant(t *testing.T) {
	gem := []ModelOption{{Name: "gemini-4-argon-low"}, {Name: "gemini-4-argon-medium"}, {Name: "gemini-4-argon-high"}}
	if got := effortVariant("gemini-4-argon-medium", "high", gem); got != "gemini-4-argon-high" {
		t.Fatalf("variant → %q", got)
	}
	if got := effortVariant("gemini-4-argon-medium", "xhigh", gem); got != "" {
		t.Fatalf("missing variant → %q", got)
	}
}

func TestQueueModelSwitchAppliesBeforeNextTurn(t *testing.T) {
	agent := &stubStrictModelAgent{stubModelModeAgent: stubModelModeAgent{model: "xiao/gpt-6-astra"},
		models: []ModelOption{{Name: "xiao/gpt-6-astra"}, {Name: "xiao/gpt-6-sol"}, {Name: "xiao/gpt-6-luna"}}}
	e := NewEngine("test", agent, []Platform{&stubPlatformEngine{n: "test"}}, "", LangEnglish)
	e.SetModelTiers("xiao/gpt-6-astra", "xiao/gpt-6-sol", "", "", 10)

	// The agent selects an exact advertised ID; nothing changes until the next turn.
	r := e.QueueModelSwitch(context.Background(), "discord:1", "xiao/gpt-6-sol", "", false)
	if !r.OK || r.Model != "xiao/gpt-6-sol" {
		t.Fatalf("queue = %+v", r)
	}
	if agent.model != "xiao/gpt-6-astra" {
		t.Fatal("switched mid-turn; must wait for the next turn")
	}
	if st := e.ModelStatus(context.Background(), "discord:1"); st.Pending != "xiao/gpt-6-sol" {
		t.Fatalf("pending = %q", st.Pending)
	}
	e.applyPendingSwitch("discord:1")
	if got := e.sessionModelFor("discord:1"); got != "xiao/gpt-6-sol" || agent.model != "xiao/gpt-6-astra" {
		t.Fatalf("model after apply = %q", agent.model)
	}
	// Hand-picked model holds off automatic tiers; "auto" releases it.
	if !e.tiers.manual("discord:1", time.Now()) {
		t.Fatal("manual hold not set")
	}
	if r := e.QueueModelSwitch(context.Background(), "discord:1", "", "", true); !r.OK {
		t.Fatalf("auto = %+v", r)
	}
	e.applyPendingSwitch("discord:1")
	if e.tiers.manual("discord:1", time.Now()) {
		t.Fatal("auto did not clear the manual hold")
	}
	if got := e.sessionModelFor("discord:1"); got != "" {
		t.Fatalf("auto kept the saved hand-picked model %q", got)
	}
}

// Without tiers, "auto" still drops a hand-picked model saved for the session (team
// workspaces with a saved pick otherwise never get the per-task route), and survives reload.
func TestModelAutoWithoutTiersClearsSavedPick(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.json")
	agent := &stubStrictModelAgent{stubModelModeAgent: stubModelModeAgent{model: "opus"},
		models: []ModelOption{{Name: "opus"}, {Name: "fable"}}}
	e := NewEngine("test", agent, []Platform{&stubPlatformEngine{n: "test"}}, "", LangEnglish)
	t.Cleanup(func() { e.Stop() })
	e.SetProjectStateStore(NewProjectStateStore(statePath))
	if err := e.saveSessionSelection("discord:ws2", "fable", ""); err != nil {
		t.Fatal(err)
	}
	if err := e.saveSessionSelection("discord:other", "opus", ""); err != nil {
		t.Fatal(err)
	}
	r := e.QueueModelSwitch(context.Background(), "discord:ws2", "", "", true)
	if !r.OK {
		t.Fatalf("auto without tiers = %+v", r)
	}
	// Dropped at once: a timer-started workspace turn (or a restart) never applies the queue.
	if got := e.sessionModelFor("discord:ws2"); got != "" {
		t.Fatalf("pick still saved before the next turn: %q", got)
	}
	e.applyPendingSwitch("discord:ws2")
	if got := e.sessionModelFor("discord:ws2"); got != "" {
		t.Fatalf("pick not dropped: %q", got)
	}
	if got := e.sessionModelFor("discord:other"); got != "opus" {
		t.Fatalf("other session's pick touched: %q", got)
	}
	reloaded := NewProjectStateStore(statePath)
	if _, ok := reloaded.state.SessionModelOverrides["discord:ws2"]; ok {
		t.Fatal("dropped pick came back after reload")
	}
	if _, ok := reloaded.state.SessionModelOverrides["discord:other"]; !ok {
		t.Fatal("other pick lost on save")
	}
}

func TestQueueModelSwitchDisplayNameReturnsCandidates(t *testing.T) {
	agent := &stubStrictModelAgent{models: []ModelOption{{Name: "xiao/gpt-6-astra"}, {Name: "xiao/gpt-6-sol"}}}
	e := NewEngine("test", agent, []Platform{&stubPlatformEngine{n: "test"}}, "", LangEnglish)
	r := e.QueueModelSwitch(context.Background(), "k", "GPT 6", "", false)
	if r.OK || len(r.Candidates) != 2 {
		t.Fatalf("ambiguous = %+v", r)
	}
	if st := e.ModelStatus(context.Background(), "k"); st.Pending != "" {
		t.Fatalf("nothing should be queued: %q", st.Pending)
	}
}

// 2026-10-22 23:21: a cutover restart dropped G哥's queued xiao/gpt-6.1-sol · high and
// came back on the config default. Queued switches must persist like /model does.
func TestQueuedModelSwitchPersistsModelAndEffort(t *testing.T) {
	agent := &stubStrictModelAgent{stubModelModeAgent: stubModelModeAgent{model: "xiao/gpt-6-astra"},
		models: []ModelOption{{Name: "xiao/gpt-6-astra"}, {Name: "xiao/gpt-6.1-sol"}}}
	e := NewEngine("test", agent, []Platform{&stubPlatformEngine{n: "test"}}, "", LangEnglish)
	t.Cleanup(func() { e.Stop() })
	statePath := filepath.Join(t.TempDir(), "state.json")
	e.SetProjectStateStore(NewProjectStateStore(statePath))
	var savedModel, savedEffort string
	e.SetModelSaveFunc(func(m string) error { savedModel = m; return nil })
	e.SetReasoningEffortSaveFunc(func(v string) error { savedEffort = v; return nil })
	if r := e.QueueModelSwitch(context.Background(), "discord:1", "xiao/gpt-6.1-sol", "high", false); !r.OK {
		t.Fatalf("queue = %+v", r)
	}
	if savedModel != "" || savedEffort != "" {
		t.Fatal("persisted before the switch was applied")
	}
	reloaded := NewEngine("test", agent, nil, "", LangEnglish)
	t.Cleanup(func() { reloaded.Stop() })
	reloaded.SetProjectStateStore(NewProjectStateStore(statePath))
	if status := reloaded.ModelStatus(context.Background(), "discord:1"); status.Pending != "xiao/gpt-6.1-sol high" {
		t.Fatalf("queued choice after restart = %q", status.Pending)
	}
	reloaded.applyPendingSwitch("discord:1")
	state := NewProjectStateStore(statePath).state
	if len(state.PendingModelSwitches) != 0 {
		t.Fatalf("applied choice remained in queue: %v", state.PendingModelSwitches)
	}
	persisted := state.SessionModelOverrides["discord:1"]
	if persisted.Model != "xiao/gpt-6.1-sol" || persisted.Effort != "high" || savedModel != "" || savedEffort != "" {
		t.Fatalf("persisted model=%q effort=%q", savedModel, savedEffort)
	}
}
