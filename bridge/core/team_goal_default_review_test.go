package core

import "testing"

func TestGoalReviewUsesConfiguredDefaultAfterSessionOverride(t *testing.T) {
	engine, platform, store, item := heldFixture(t)
	engine.agent = &acceptRestoreAgent{defaultModel: "judge", models: []ModelOption{{Name: "worker"}, {Name: "judge"}}}
	for _, key := range []string{item.Chat, exitWSKey} {
		if _, err := engine.updateSessionModelState(key, sessionModelSelection{Model: "worker"}, false, nil); err != nil {
			t.Fatal(err)
		}
	}
	item.ClosureOriginal, item.GoalVersion, item.Bound = "## 验收标准\n核对交付", 1, "binding"
	writeReviewBoard(t, engine, *item)
	holdForTest(t, engine, platform, item, "")
	report := engine.heldReportFor(item.ID)
	if report == nil || report.Closure == nil || report.Closure.Worker != "worker" {
		t.Fatalf("missing worker receipt: %+v", report)
	}
	jobs := store.List()
	if len(jobs) != 1 || jobs[0].Model != "judge" || jobs[0].ReportID != report.Key || !jobs[0].OwnerOnly {
		t.Fatalf("configured independent reviewer was not queued: jobs=%+v exception=%q", jobs, report.Exception)
	}
	if got := platform.sentTo(item.Chat); len(got) != 0 {
		t.Fatalf("unaccepted result was published: %q", got)
	}
	engine.recoverPendingReports(false)
	holdForTest(t, engine, platform, item, "")
	if len(store.List()) != 1 {
		t.Fatal("recovery or duplicate return queued another acceptance")
	}
	engine.noteScheduledTurn(jobs[0].ID, item.Chat)
	engine.setTurnModel(item.Chat, jobs[0].Model)
	decision := &goalDecision{Result: "final", Required: []string{"R1"}, Stages: map[string]string{"R1": "verified delivery"}}
	if err := checkGoalDecision(engine, report, engine.name, item.Chat, "verified", "", decision); err != nil {
		t.Fatal(err)
	}
	if err := storeGoalDecision(engine, report); err != nil {
		t.Fatal(err)
	}
	if err := engine.deliverHeldReport(report.Key, "verified", false); err != nil {
		t.Fatal(err)
	}
	if err := engine.deliverHeldReport(report.Key, "verified", false); err == nil {
		t.Fatal("duplicate acceptance was not rejected")
	}
	if got := platform.sentTo(item.Chat); len(got) != 1 {
		t.Fatalf("accepted report must be posted once: %q", got)
	}
}

func TestGoalReviewConfiguredDefaultResolvesAndRespectsPriority(t *testing.T) {
	for _, test := range []struct {
		name, configured, explicit, hard, current, want string
	}{
		{name: "default alias", configured: "review-alias", want: "judge"},
		{name: "worker alias excluded", configured: "worker-alias"},
		{name: "unavailable default excluded", configured: "missing"},
		{name: "explicit review precedes default", configured: "judge", explicit: "preferred", want: "preferred"},
		{name: "dispatch tier precedes default", configured: "judge", hard: "preferred", want: "preferred"},
		{name: "independent chat model precedes default", configured: "judge", current: "preferred", want: "preferred"},
	} {
		t.Run(test.name, func(t *testing.T) {
			engine, platform, store, item := heldFixture(t)
			engine.agent = &acceptRestoreAgent{defaultModel: test.configured, models: []ModelOption{{Name: "worker", Alias: "worker-alias"}, {Name: "judge", Alias: "review-alias"}, {Name: "preferred"}}}
			previous := append([]string(nil), acceptModels()...)
			SetAcceptModels([]string{test.explicit})
			t.Cleanup(func() { SetAcceptModels(previous) })
			SetDispatchTiers(engine, "", "", "", test.hard)
			for _, key := range []string{item.Chat, exitWSKey} {
				model := "worker"
				if key == item.Chat && test.current != "" {
					model = test.current
				}
				if _, err := engine.updateSessionModelState(key, sessionModelSelection{Model: model}, false, nil); err != nil {
					t.Fatal(err)
				}
			}
			item.ClosureOriginal, item.GoalVersion, item.Bound = "Verify delivery", 1, "binding"
			writeReviewBoard(t, engine, *item)
			holdForTest(t, engine, platform, item, "")
			jobs := store.List()
			if test.want == "" {
				assertHeldReportException(t, engine, item.ID, "acceptance_unavailable")
				if len(jobs) != 0 {
					t.Fatalf("invalid default queued acceptance: %+v", jobs)
				}
			} else if len(jobs) != 1 || jobs[0].Model != test.want {
				t.Fatalf("acceptance jobs = %+v, want model %q", jobs, test.want)
			}
			if len(platform.sentTo(item.Chat)) != 0 {
				t.Fatal("unaccepted report was posted")
			}
		})
	}
}

func TestGoalReviewConfiguredDefaultAfterWorkspaceResume(t *testing.T) {
	engine, platform, store, item := heldFixture(t)
	engine.agent = &acceptRestoreAgent{defaultModel: "judge", models: []ModelOption{{Name: "worker"}, {Name: "judge"}}}
	engine.SetWorkspaceParentResolver(mapParent{"ws1": "chat1", "ws2": "chat1"})
	if err := engine.ClaimTeamWorkspaceTask(item.Chat, "ws1", "工作区1", "", item.What, item.ID); err != nil {
		t.Fatal(err)
	}
	engine.sessions.GetOrCreateActive("discord:ws1").SetAgentSessionID("saved-worker-session", engine.agent.Name())
	if _, err := engine.ParkTeamWorkspace("discord:ws1"); err != nil {
		t.Fatal(err)
	}
	if err := engine.ClaimTeamWorkspaceTask(item.Chat, "ws2", "工作区2", "", item.What, item.ID); err != nil {
		t.Fatal(err)
	}
	task, _, err := engine.TeamTask(item.ID)
	if err != nil || task.SessionWS != "discord:ws1" || engine.sessions.GetOrCreateActive("discord:ws2").GetAgentSessionID() != "saved-worker-session" {
		t.Fatalf("saved context was not resumed in the new workspace: %+v, %v", task, err)
	}
	for _, key := range []string{item.Chat, "discord:ws2"} {
		if _, err := engine.updateSessionModelState(key, sessionModelSelection{Model: "worker"}, false, nil); err != nil {
			t.Fatal(err)
		}
	}
	item.WS, item.ClosureOriginal, item.GoalVersion, item.Bound = "discord:ws2", "Verify delivery", 1, "resumed-binding"
	writeReviewBoard(t, engine, *item)
	result := exitByCommand(t, engine, "discord:ws2", acceptBody)
	report := engine.heldReportFor(item.ID)
	jobs := store.List()
	if result.State != string(TeamTaskReturned) || report == nil || report.Session != "discord:ws2" || report.Chat != "chat1" || len(jobs) != 1 || jobs[0].Model != "judge" || jobs[0].SessionKey != item.Chat {
		t.Fatalf("resumed return was not routed to independent acceptance: result=%+v report=%+v jobs=%+v", result, report, jobs)
	}
	if len(platform.sentTo(item.Chat)) != 0 {
		t.Fatal("resumed report bypassed acceptance")
	}
}
