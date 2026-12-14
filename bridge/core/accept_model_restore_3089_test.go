package core

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

type acceptRestoreSession struct {
	*controllableAgentSession
	onSend func(prompt string)
}

func (s *acceptRestoreSession) Send(prompt string, _ string, _ []ImageAttachment, _ []FileAttachment) error {
	if s.onSend != nil {
		s.onSend(prompt)
	}
	s.events <- Event{Type: EventResult, Content: "ok", Done: true}
	return nil
}

type acceptRestoreAgent struct {
	controllableAgent
	defaultModel  string
	defaultEffort string
	models        []ModelOption
}

func (a *acceptRestoreAgent) SetModel(string)  {}
func (a *acceptRestoreAgent) GetModel() string { return a.defaultModel }
func (a *acceptRestoreAgent) AvailableModels(context.Context) []ModelOption {
	if len(a.models) > 0 {
		return a.models
	}
	return []ModelOption{
		{Name: "gemini-4-hydrogen-medium"},
		{Name: "gemini-4-hydrogen-xhigh"},
		{Name: "gemini-4-carbon-high"},
		{Name: "custom-manual"},
	}
}

func TestAcceptWakeTieredRoleRestoresAndCronUsesOriginalModel(t *testing.T) {
	const (
		chatModel   = "gemini-4-hydrogen-medium"
		taskModel   = "gemini-4-hydrogen-xhigh"
		reviewModel = "gemini-4-carbon-high"
		key         = "test:chat1"
	)

	cases := []struct {
		name        string
		initSel     *sessionModelSelection
		acceptModel string
		wantModel   string
		wantTier    string
		wantExists  bool
	}{
		{
			name:        "chat tier with team_review model restores to chatModel",
			initSel:     &sessionModelSelection{Model: chatModel, Tier: tierChat},
			acceptModel: reviewModel,
			wantModel:   chatModel,
			wantTier:    tierChat,
			wantExists:  true,
		},
		{
			name:        "chat tier with taskModel fallback restores to chatModel",
			initSel:     &sessionModelSelection{Model: chatModel, Tier: tierChat},
			acceptModel: taskModel,
			wantModel:   chatModel,
			wantTier:    tierChat,
			wantExists:  true,
		},
		{
			name:        "task tier with team_review model restores to taskModel",
			initSel:     &sessionModelSelection{Model: taskModel, Tier: tierTask},
			acceptModel: reviewModel,
			wantModel:   taskModel,
			wantTier:    tierTask,
			wantExists:  true,
		},
		{
			name:        "no prior persisted selection removes temporary acceptance entry",
			initSel:     nil,
			acceptModel: reviewModel,
			wantModel:   chatModel,
			wantExists:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			statePath := filepath.Join(t.TempDir(), "state.json")
			var mu sync.Mutex
			var started []string

			p := &cronCapPlatform{stubPlatformEngine{n: "test"}}
			ag := &acceptRestoreAgent{
				defaultModel: chatModel,
				controllableAgent: controllableAgent{
					startSessionFn: func(ctx context.Context, _ string) (AgentSession, error) {
						model, effort := SessionModelAndEffort(ctx, chatModel, "")
						mu.Lock()
						started = append(started, model)
						mu.Unlock()
						cs := newControllableSession("s-" + model)
						cs.model = model
						cs.reasoningEffort = effort
						return &acceptRestoreSession{controllableAgentSession: cs}, nil
					},
				},
			}
			e := NewEngine("caihongmao", ag, []Platform{p}, "", LangEnglish)
			t.Cleanup(func() { e.cancel(); _ = e.Stop() })
			e.SetProjectStateStore(NewProjectStateStore(statePath))
			e.SetModelTiers(chatModel, taskModel, "", "xhigh", 10)

			if tc.initSel != nil {
				if _, err := e.updateSessionModelState(key, *tc.initSel, false, nil); err != nil {
					t.Fatal(err)
				}
			}

			// Warm up an idle session first, mimicking a live chat session prior to acceptance.
			e.getOrCreateInteractiveStateWith(key, p, "ctx", e.sessions.GetOrCreateActive(key), e.sessions, nil, "")

			if err := e.ExecuteTimerJob(&TimerJob{
				ID:         "acc-1",
				SessionKey: key,
				Prompt:     "验收 #2981",
				ReportID:   "r-2981",
				Model:      tc.acceptModel,
				ReplyBoard: 2981,
			}); err != nil {
				t.Fatalf("ExecuteTimerJob: %v", err)
			}

			mu.Lock()
			gotStarted := append([]string(nil), started...)
			mu.Unlock()
			if tc.initSel != nil && (len(gotStarted) < 2 || gotStarted[0] != tc.initSel.Model) {
				t.Fatalf("initial/accept starts = %v, want %q then %q", gotStarted, tc.initSel.Model, tc.acceptModel)
			}
			if !slices.Contains(gotStarted, tc.acceptModel) {
				t.Fatalf("acceptance turn never started on %q: starts=%v", tc.acceptModel, gotStarted)
			}

			if tc.wantExists {
				if got := e.sessionModelFor(key); got != tc.wantModel {
					t.Fatalf("post-accept sessionModelFor(%q) = %q, want %q", key, got, tc.wantModel)
				}
			} else if got := e.sessionModelFor(key); got != "" {
				t.Fatalf("post-accept sessionModelFor(%q) = %q, want empty override", key, got)
			}
			if got := e.currentSessionModel(key, ag); got != tc.wantModel {
				t.Fatalf("post-accept currentSessionModel(%q) = %q, want %q", key, got, tc.wantModel)
			}
			if got := e.sessionSettingsFor(key).Model; got == tc.acceptModel {
				t.Fatalf("post-accept sessionSettingsFor(%q).Model still retains %q", key, got)
			}

			reloaded := NewProjectStateStore(statePath)
			persisted, exists := reloaded.state.SessionModelOverrides[key]
			if exists != tc.wantExists {
				t.Fatalf("persisted override exists=%v (%+v), want %v", exists, persisted, tc.wantExists)
			}
			if tc.wantExists {
				if persisted.Model != tc.wantModel || persisted.Tier != tc.wantTier {
					t.Fatalf("persisted override = %+v, want model=%q tier=%q", persisted, tc.wantModel, tc.wantTier)
				}
			}
			if tc.wantTier == tierChat {
				if got := e.tiers.pick(key, tierChat, time.Now()); got != tierChat {
					t.Fatalf("post-accept pick(tierChat) = %q, want %q (not sticky %q)", got, tierChat, tierTask)
				}
			}

			// A subsequent scheduled cron turn (bypasses gate.go) must run on the restored model.
			if err := e.ExecuteCronJob(&CronJob{
				ID:         "cron-after-accept",
				SessionKey: key,
				Prompt:     "定时巡检",
			}); err != nil {
				t.Fatalf("ExecuteCronJob: %v", err)
			}
			mu.Lock()
			finalStart := started[len(started)-1]
			mu.Unlock()
			if finalStart != tc.wantModel {
				t.Fatalf("subsequent cron started on %q, want %q (all starts=%v)", finalStart, tc.wantModel, started)
			}
		})
	}
}

func TestAcceptWakePreservesManualTierHold(t *testing.T) {
	const (
		chatModel   = "gemini-4-hydrogen-medium"
		taskModel   = "gemini-4-hydrogen-xhigh"
		reviewModel = "gemini-4-carbon-high"
		manualModel = "custom-manual"
		key         = "test:chat-manual"
	)

	t.Run("existing manual hold before acceptance is left untouched", func(t *testing.T) {
		statePath := filepath.Join(t.TempDir(), "state.json")
		var mu sync.Mutex
		var started []string
		p := &cronCapPlatform{stubPlatformEngine{n: "test"}}
		ag := &acceptRestoreAgent{
			defaultModel: chatModel,
			controllableAgent: controllableAgent{
				startSessionFn: func(ctx context.Context, _ string) (AgentSession, error) {
					model, _ := SessionModelAndEffort(ctx, chatModel, "")
					mu.Lock()
					started = append(started, model)
					mu.Unlock()
					cs := newControllableSession("s-" + model)
					cs.model = model
					return &acceptRestoreSession{controllableAgentSession: cs}, nil
				},
			},
		}
		e := NewEngine("caihongmao", ag, []Platform{p}, "", LangEnglish)
		t.Cleanup(func() { e.cancel(); _ = e.Stop() })
		e.SetProjectStateStore(NewProjectStateStore(statePath))
		e.SetModelTiers(chatModel, taskModel, "", "xhigh", 10)

		if err := e.saveSessionSelection(key, manualModel, ""); err != nil {
			t.Fatal(err)
		}
		e.tiers.setManual(key, manualTierHold)

		if err := e.ExecuteTimerJob(&TimerJob{
			ID:         "acc-manual-before",
			SessionKey: key,
			Prompt:     "验收",
			ReportID:   "r-manual-1",
			Model:      reviewModel,
			ReplyBoard: 1,
		}); err != nil {
			t.Fatalf("ExecuteTimerJob: %v", err)
		}

		mu.Lock()
		gotStarted := append([]string(nil), started...)
		mu.Unlock()
		if len(gotStarted) == 0 || gotStarted[0] != manualModel {
			t.Fatalf("started = %v, want [%s]", gotStarted, manualModel)
		}
		if !e.tiers.manual(key, time.Now()) {
			t.Fatal("manualTierHold was cleared")
		}
		if got := NewProjectStateStore(statePath).state.SessionModelOverrides[key].Model; got != manualModel {
			t.Fatalf("persisted model = %q, want %q", got, manualModel)
		}
	})

	t.Run("mid-turn manual pick is not overwritten by restore", func(t *testing.T) {
		statePath := filepath.Join(t.TempDir(), "state.json")
		var e *Engine
		p := &cronCapPlatform{stubPlatformEngine{n: "test"}}
		ag := &acceptRestoreAgent{
			defaultModel: chatModel,
			controllableAgent: controllableAgent{
				startSessionFn: func(ctx context.Context, _ string) (AgentSession, error) {
					model, _ := SessionModelAndEffort(ctx, chatModel, "")
					cs := newControllableSession("s-" + model)
					cs.model = model
					return &acceptRestoreSession{
						controllableAgentSession: cs,
						onSend: func(string) {
							if err := e.saveSessionSelection(key, manualModel, "low"); err != nil {
								t.Errorf("saveSessionSelection: %v", err)
							}
							e.tiers.setManual(key, manualTierHold)
						},
					}, nil
				},
			},
		}
		e = NewEngine("caihongmao", ag, []Platform{p}, "", LangEnglish)
		t.Cleanup(func() { e.cancel(); _ = e.Stop() })
		e.SetProjectStateStore(NewProjectStateStore(statePath))
		e.SetModelTiers(chatModel, taskModel, "", "xhigh", 10)
		if _, err := e.updateSessionModelState(key, sessionModelSelection{Model: chatModel, Tier: tierChat}, false, nil); err != nil {
			t.Fatal(err)
		}

		if err := e.ExecuteTimerJob(&TimerJob{
			ID:         "acc-manual-mid",
			SessionKey: key,
			Prompt:     "验收",
			ReportID:   "r-manual-2",
			Model:      reviewModel,
			ReplyBoard: 2,
		}); err != nil {
			t.Fatalf("ExecuteTimerJob: %v", err)
		}

		if !e.tiers.manual(key, time.Now()) {
			t.Fatal("mid-turn manualTierHold was cleared")
		}
		persisted := NewProjectStateStore(statePath).state.SessionModelOverrides[key]
		if persisted.Model != manualModel || persisted.Effort != "low" || persisted.Tier != "" {
			t.Fatalf("mid-turn manual pick clobbered: %+v", persisted)
		}
	})
}

func TestAcceptWakeQueuedCronDuringAcceptanceRunsOnRestoredModel(t *testing.T) {
	const (
		chatModel   = "gemini-4-hydrogen-medium"
		taskModel   = "gemini-4-hydrogen-xhigh"
		reviewModel = "gemini-4-carbon-high"
		key         = "test:chat-queued"
	)

	statePath := filepath.Join(t.TempDir(), "state.json")
	var mu sync.Mutex
	var starts []string
	var queueCronOnce sync.Once
	cronDone := make(chan string, 1)
	var e *Engine

	p := &cronCapPlatform{stubPlatformEngine{n: "test"}}
	ag := &acceptRestoreAgent{
		defaultModel: chatModel,
		controllableAgent: controllableAgent{
			startSessionFn: func(ctx context.Context, _ string) (AgentSession, error) {
				model, _ := SessionModelAndEffort(ctx, chatModel, "")
				mu.Lock()
				starts = append(starts, model)
				mu.Unlock()
				cs := newControllableSession("s-" + model)
				cs.model = model
				return &acceptRestoreSession{
					controllableAgentSession: cs,
					onSend: func(string) {
						if model == reviewModel {
							queueCronOnce.Do(func() {
								if err := e.ExecuteCronJob(&CronJob{
									ID:         "cron-while-accept",
									SessionKey: key,
									Prompt:     "排队定时",
								}); err != nil {
									t.Errorf("queued cron error: %v", err)
								}
							})
						} else {
							select {
							case cronDone <- model:
							default:
							}
						}
					},
				}, nil
			},
		},
	}
	e = NewEngine("caihongmao", ag, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { e.cancel(); _ = e.Stop() })
	e.SetProjectStateStore(NewProjectStateStore(statePath))
	e.SetModelTiers(chatModel, taskModel, "", "xhigh", 10)
	if _, err := e.updateSessionModelState(key, sessionModelSelection{Model: chatModel, Tier: tierChat}, false, nil); err != nil {
		t.Fatal(err)
	}

	if err := e.ExecuteTimerJob(&TimerJob{
		ID:         "acc-queued",
		SessionKey: key,
		Prompt:     "验收",
		ReportID:   "r-queued",
		Model:      reviewModel,
		ReplyBoard: 3,
	}); err != nil {
		t.Fatalf("ExecuteTimerJob: %v", err)
	}

	select {
	case got := <-cronDone:
		if got != chatModel {
			t.Fatalf("queued cron ran on %q, want %q", got, chatModel)
		}
	case <-time.After(5 * time.Second):
		mu.Lock()
		gotStarts := append([]string(nil), starts...)
		mu.Unlock()
		t.Fatalf("timed out waiting for queued cron; starts=%v", gotStarts)
	}

	// Wait for the background drain worker to finish the queued turn and unlock
	// the session before t.Cleanup invokes e.Stop(). Note that an idle
	// interactiveState intentionally remains in e.interactiveStates until idle
	// shutdown, so wait on session lock + cleared pending state instead of entry removal.
	deadline := time.Now().Add(5 * time.Second)
	for {
		sess := e.sessions.GetOrCreateActive(key)
		if sess.TryLock() {
			e.interactiveMu.Lock()
			st := e.interactiveStates[key]
			pending := false
			if st != nil {
				st.mu.Lock()
				pending = st.pending != nil || len(st.pendingMessages) > 0
				st.mu.Unlock()
			}
			e.interactiveMu.Unlock()
			sess.Unlock()
			if !pending {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for queued cron turn cleanup")
		}
		time.Sleep(time.Millisecond)
	}
}
