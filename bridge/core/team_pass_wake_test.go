package core

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type passWakeTestPlatform struct {
	*reportTestPlatform
	mention string
}

func (p *passWakeTestPlatform) SelfMention() string { return p.mention }

func passWakeEngine(t *testing.T, name, teamDir, dataDir, display, mention string, isLead bool) (*Engine, *passWakeTestPlatform, *TimerStore) {
	t.Helper()
	_, baseP := reportFixture(t)
	p := &passWakeTestPlatform{reportTestPlatform: baseP, mention: mention}
	store, err := NewTimerStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := NewEngine(name, &stubAgent{}, []Platform{p}, "", LangChinese)
	e.dataDir = dataDir
	e.platformReady = map[Platform]bool{p: true}
	e.SetTeam(teamDir, display, isLead)
	e.timerScheduler = NewTimerScheduler(store)
	t.Cleanup(e.timerScheduler.Stop)
	return e, p, store
}

func writePassWakeLeadSelection(t *testing.T, dataDir, lead, name string) {
	t.Helper()
	b, err := json.Marshal(leadSelection{Lead: lead, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "lead.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func holdPassWakeReport(t *testing.T, e *Engine, p Platform, item *teamTaskBoardItem, body string) {
	t.Helper()
	if body == "" {
		body = "[report] #" + strconv.Itoa(item.ID) + " 背景：核查任务。\n已核查完成。\n要你做的：拍板下一步。\n给你的：无\n我加的：无\n细节：见报告"
	}
	e.holdReportForLead(e.ctx, p, "chat1", "ws1", e.DisplayName(), body, exitWSKey, item.ID,
		"背景：核查任务。\n已核查完成。\n要你做的：拍板下一步。\n给你的：无\n我加的：无", "", "", item)
}

func TestDeliverHeldReportWakesBotAssigner(t *testing.T) {
	teamDir, dataDir := t.TempDir(), t.TempDir()
	lead, leadP, leadStore := passWakeEngine(t, "lead", teamDir, dataDir, "LeadBot", "<@1001>", false)
	worker, workerP, workerStore := passWakeEngine(t, "worker", teamDir, dataDir, "WorkerBot", "<@1002>", false)
	writePassWakeLeadSelection(t, dataDir, "lead", "LeadBot")
	rm := NewRelayManager(t.TempDir())
	rm.RegisterEngine(lead.name, lead)
	rm.RegisterEngine(worker.name, worker)
	lead.relayManager, worker.relayManager = rm, rm
	worker.SetAdminFrom("777")
	lead.SetMentionAssigner(true)

	item := teamTaskBoardItem{
		ID:         41,
		What:       "review deliverable",
		Short:      "review deliverable",
		Chat:       "discord:chat1",
		WS:         exitWSKey,
		Where:      "/tmp/notes-41.md",
		Dispatcher: "worker",
		Assigner:   &teamTaskAssigner{ID: "1001", Name: "LeadBot", Kind: CallerBot},
	}
	writeReviewBoard(t, worker, item)
	body := "[report] #41 背景：复核产出。\n第一轮核查完成，建议补齐校验。\n要你做的：拍板下一步。\n给你的：无\n我加的：无\n细节：见审稿报告"
	holdPassWakeReport(t, worker, workerP, &item, body)

	if w := verdictCall(t, worker, 41, "pass", "逐条：复核完成，可进入下一步"); w.Code != http.StatusOK {
		t.Fatalf("pass = %d %s", w.Code, w.Body)
	}
	if got := workerP.sentTo("discord:chat1"); len(got) != 1 || !strings.HasPrefix(got[0], "<@777> ") {
		t.Fatalf("chat post = %q, want human mention", got)
	}
	if len(leadP.sentTo("discord:chat1")) != 0 {
		t.Fatalf("lead sent unexpectedly: %q", leadP.sentTo("discord:chat1"))
	}
	if len(workerStore.List()) != 1 {
		t.Fatalf("worker timer jobs = %d, want only the original accept wake", len(workerStore.List()))
	}
	jobs := leadStore.List()
	if len(jobs) != 1 {
		t.Fatalf("lead callback jobs = %d, want 1", len(jobs))
	}
	j := jobs[0]
	if j.Project != "lead" || j.SessionKey != "discord:chat1" || j.ReplyBoard != 41 || !j.Forward || !j.InjectIfBusy {
		t.Fatalf("unexpected callback job: %+v", j)
	}
	if j.Silent == nil || !*j.Silent {
		t.Fatalf("callback job must be silent: %+v", j)
	}
	for _, want := range []string{"#41", "WorkerBot", "/tmp/notes-41.md", "逐条：复核完成，可进入下一步", "第一轮核查完成，建议补齐校验", "NO_REPLY"} {
		if !strings.Contains(j.Prompt, want) {
			t.Fatalf("callback prompt missing %q:\n%s", want, j.Prompt)
		}
	}
}

func TestDeliverHeldReportLeavesNextStepToTheDispatcherThatPassed(t *testing.T) {
	teamDir, dataDir := t.TempDir(), t.TempDir()
	lead, _, leadStore := passWakeEngine(t, "lead", teamDir, dataDir, "LeadBot", "<@1001>", true)
	worker, workerP, workerStore := passWakeEngine(t, "worker", teamDir, dataDir, "WorkerBot", "<@1002>", false)
	rm := NewRelayManager(t.TempDir())
	rm.RegisterEngine(lead.name, lead)
	rm.RegisterEngine(worker.name, worker)
	lead.relayManager, worker.relayManager = rm, rm

	item := teamTaskBoardItem{
		ID:         42,
		What:       "check implementation",
		Short:      "check implementation",
		Chat:       "discord:chat1",
		WS:         exitWSKey,
		Where:      "/tmp/notes-42.md",
		Dispatcher: "worker",
		Assigner:   &teamTaskAssigner{ID: "1498", Name: "Human", Kind: CallerHuman},
	}
	writeReviewBoard(t, worker, item)
	holdPassWakeReport(t, worker, workerP, &item, "")
	if w := verdictCall(t, worker, 42, "pass", "逐条：审稿完成"); w.Code != http.StatusOK {
		t.Fatalf("pass = %d %s", w.Code, w.Body)
	}
	if n := len(leadStore.List()); n != 0 {
		t.Fatalf("lead wakes = %d, want 0: the dispatcher passed it and goes on itself", n)
	}
	jobs := workerStore.List()
	if len(jobs) != 1 || !strings.Contains(jobs[0].Prompt, "放行不是结束") {
		t.Fatalf("worker wakes = %+v, want the acceptance wake saying to go on", jobs)
	}
}

// The lead passes a report a teammate dispatched: the teammate goes on with it.
func TestPassWakeGoesToTheDispatcher(t *testing.T) {
	teamDir, dataDir := t.TempDir(), t.TempDir()
	lead, _, leadStore := passWakeEngine(t, "lead", teamDir, dataDir, "LeadBot", "<@1001>", true)
	worker, _, workerStore := passWakeEngine(t, "worker", teamDir, dataDir, "WorkerBot", "<@1002>", false)
	rm := NewRelayManager(t.TempDir())
	rm.RegisterEngine(lead.name, lead)
	rm.RegisterEngine(worker.name, worker)
	lead.relayManager, worker.relayManager = rm, rm
	item := teamTaskBoardItem{ID: 42, What: "step", Chat: "discord:chat1", Dispatcher: "worker"}
	writeReviewBoard(t, worker, item)
	if !wakeAssignerOnPass(worker, lead.name, "discord:chat1", 42, &item, "ok", "done", false, true) {
		t.Fatal("dispatcher not woken")
	}
	if len(workerStore.List()) != 1 || len(leadStore.List()) != 0 {
		t.Fatalf("worker=%d lead=%d", len(workerStore.List()), len(leadStore.List()))
	}

	// #2809: so does the goal wake once that step closes.
	goal := teamTaskBoardItem{ID: 50, Goal: true, What: "goal", Chat: "discord:chat1", GoalSteps: []int{42}, DependsOn: []int{42}}
	if err := os.WriteFile(filepath.Join(teamDir, "board-done.jsonl"), []byte("{\"id\":42,\"dispatcher\":\"worker\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wakeDepsReady(lead, &teamChatState{}, []teamTaskBoardItem{goal}, time.Now())
	if len(workerStore.List()) != 2 || len(leadStore.List()) != 0 {
		t.Fatalf("goal wake: worker=%d lead=%d", len(workerStore.List()), len(leadStore.List()))
	}
}

func TestDeliverHeldReportWakesNonLeadBotAssigner(t *testing.T) {
	teamDir, dataDir := t.TempDir(), t.TempDir()
	lead, _, leadStore := passWakeEngine(t, "lead", teamDir, dataDir, "LeadBot", "<@1001>", true)
	botA, _, storeA := passWakeEngine(t, "peer", teamDir, dataDir, "PeerBot", "<@1003>", false)
	botB, pB, _ := passWakeEngine(t, "worker", teamDir, dataDir, "WorkerBot", "<@1002>", false)
	rm := NewRelayManager(t.TempDir())
	rm.RegisterEngine(lead.name, lead)
	rm.RegisterEngine(botA.name, botA)
	rm.RegisterEngine(botB.name, botB)
	lead.relayManager, botA.relayManager, botB.relayManager = rm, rm, rm

	item := teamTaskBoardItem{
		ID:         43,
		What:       "co-work verification",
		Short:      "co-work verification",
		Chat:       "discord:chat1",
		WS:         exitWSKey,
		Dispatcher: "worker",
		Assigner:   &teamTaskAssigner{ID: "1003", Name: "PeerBot", Kind: CallerBot},
	}
	writeReviewBoard(t, botB, item)
	holdPassWakeReport(t, botB, pB, &item, "")
	if w := verdictCall(t, botB, 43, "pass", "逐条：协办核查通过"); w.Code != http.StatusOK {
		t.Fatalf("pass = %d %s", w.Code, w.Body)
	}
	if len(storeA.List()) != 1 || storeA.List()[0].Project != "peer" {
		t.Fatalf("assigner botA wakes = %+v, want 1", storeA.List())
	}
	if len(leadStore.List()) != 0 {
		t.Fatalf("lead wakes = %d, want 0 when non-lead botA assigned", len(leadStore.List()))
	}
}

func TestDeliverHeldReportNoSelfWakeOrWaitingWake(t *testing.T) {
	t.Run("lead accepts own task", func(t *testing.T) {
		teamDir, dataDir := t.TempDir(), t.TempDir()
		lead, leadP, leadStore := passWakeEngine(t, "lead", teamDir, dataDir, "LeadBot", "<@1001>", true)
		worker, _, workerStore := passWakeEngine(t, "worker", teamDir, dataDir, "WorkerBot", "<@1002>", false)
		rm := NewRelayManager(t.TempDir())
		rm.RegisterEngine(lead.name, lead)
		rm.RegisterEngine(worker.name, worker)
		lead.relayManager, worker.relayManager = rm, rm

		item := teamTaskBoardItem{
			ID:         44,
			What:       "own fix",
			Chat:       "discord:chat1",
			WS:         exitWSKey,
			Dispatcher: "lead",
			Assigner:   &teamTaskAssigner{ID: "1001", Name: "LeadBot", Kind: CallerBot},
		}
		writeReviewBoard(t, lead, item)
		holdPassWakeReport(t, lead, leadP, &item, "")
		if w := verdictCall(t, lead, 44, "pass", "逐条：修复完成"); w.Code != http.StatusOK {
			t.Fatalf("pass = %d %s", w.Code, w.Body)
		}
		if len(leadStore.List()) != 1 {
			t.Fatalf("lead wakes = %d, want 1 (only accept wake)", len(leadStore.List()))
		}
		if len(workerStore.List()) != 0 {
			t.Fatalf("worker wakes = %d, want 0", len(workerStore.List()))
		}
	})

	t.Run("worker assigns and accepts own task", func(t *testing.T) {
		teamDir, dataDir := t.TempDir(), t.TempDir()
		lead, _, leadStore := passWakeEngine(t, "lead", teamDir, dataDir, "LeadBot", "<@1001>", true)
		worker, workerP, workerStore := passWakeEngine(t, "worker", teamDir, dataDir, "WorkerBot", "<@1002>", false)
		rm := NewRelayManager(t.TempDir())
		rm.RegisterEngine(lead.name, lead)
		rm.RegisterEngine(worker.name, worker)
		lead.relayManager, worker.relayManager = rm, rm

		item := teamTaskBoardItem{
			ID:         45,
			What:       "self review",
			Chat:       "discord:chat1",
			WS:         exitWSKey,
			Dispatcher: "worker",
			Assigner:   &teamTaskAssigner{ID: "1002", Name: "WorkerBot", Kind: CallerBot},
		}
		writeReviewBoard(t, worker, item)
		holdPassWakeReport(t, worker, workerP, &item, "")
		if w := verdictCall(t, worker, 45, "pass", "逐条：自查完成"); w.Code != http.StatusOK {
			t.Fatalf("pass = %d %s", w.Code, w.Body)
		}
		if len(workerStore.List()) != 1 || len(leadStore.List()) != 0 {
			t.Fatalf("unexpected wakes: worker=%d lead=%d", len(workerStore.List()), len(leadStore.List()))
		}
	})

	t.Run("waiting progress report skips wake", func(t *testing.T) {
		teamDir, dataDir := t.TempDir(), t.TempDir()
		lead, _, leadStore := passWakeEngine(t, "lead", teamDir, dataDir, "LeadBot", "<@1001>", true)
		worker, workerP, _ := passWakeEngine(t, "worker", teamDir, dataDir, "WorkerBot", "<@1002>", false)
		rm := NewRelayManager(t.TempDir())
		rm.RegisterEngine(lead.name, lead)
		rm.RegisterEngine(worker.name, worker)
		lead.relayManager, worker.relayManager = rm, rm

		item := teamTaskBoardItem{
			ID:         46,
			What:       "wait upstream",
			Chat:       "discord:chat1",
			WS:         exitWSKey,
			Dispatcher: "worker",
			Assigner:   &teamTaskAssigner{ID: "1001", Name: "LeadBot", Kind: CallerBot},
		}
		writeReviewBoard(t, worker, item)
		waitBody := "[report] #46 背景：等外部。\n等外部：合并后再继续\n要你做的：没有。\n给你的：无\n我加的：无\n细节：等外部：https://github.com/org/repo/pull/1"
		holdPassWakeReport(t, worker, workerP, &item, waitBody)
		if w := verdictCall(t, worker, 46, "pass", "逐条：进度属实"); w.Code != http.StatusOK {
			t.Fatalf("pass = %d %s", w.Code, w.Body)
		}
		if len(leadStore.List()) != 0 {
			t.Fatalf("waiting progress report woke lead %d times, want 0", len(leadStore.List()))
		}
	})

	t.Run("probe task skips wake", func(t *testing.T) {
		teamDir, dataDir := t.TempDir(), t.TempDir()
		lead, _, leadStore := passWakeEngine(t, "lead", teamDir, dataDir, "LeadBot", "<@1001>", true)
		worker, workerP, _ := passWakeEngine(t, "worker", teamDir, dataDir, "WorkerBot", "<@1002>", false)
		rm := NewRelayManager(t.TempDir())
		rm.RegisterEngine(lead.name, lead)
		rm.RegisterEngine(worker.name, worker)
		lead.relayManager, worker.relayManager = rm, rm

		item := teamTaskBoardItem{
			ID:         47,
			What:       "probe check",
			Chat:       "discord:chat1",
			WS:         exitWSKey,
			Probe:      true,
			Dispatcher: "worker",
			Assigner:   &teamTaskAssigner{ID: "1001", Name: "LeadBot", Kind: CallerBot},
		}
		writeReviewBoard(t, worker, item)
		holdPassWakeReport(t, worker, workerP, &item, "")
		if w := verdictCall(t, worker, 47, "pass", "逐条：探针通过"); w.Code != http.StatusOK {
			t.Fatalf("pass = %d %s", w.Code, w.Body)
		}
		if len(leadStore.List()) != 0 {
			t.Fatalf("probe task woke lead %d times, want 0", len(leadStore.List()))
		}
	})
}

func TestDeliverHeldReportTimeoutKeepsExceptionUntilPassWakesBotAssigner(t *testing.T) {
	teamDir, dataDir := t.TempDir(), t.TempDir()
	lead, _, leadStore := passWakeEngine(t, "lead", teamDir, dataDir, "LeadBot", "<@1001>", true)
	worker, workerP, _ := passWakeEngine(t, "worker", teamDir, dataDir, "WorkerBot", "<@1002>", false)
	rm := NewRelayManager(t.TempDir())
	rm.RegisterEngine(lead.name, lead)
	rm.RegisterEngine(worker.name, worker)
	lead.relayManager, worker.relayManager = rm, rm

	item := teamTaskBoardItem{
		ID:         48,
		What:       "timeout release",
		Short:      "timeout release",
		Chat:       "discord:chat1",
		WS:         exitWSKey,
		Dispatcher: "worker",
		Assigner:   &teamTaskAssigner{ID: "1001", Name: "LeadBot", Kind: CallerBot},
	}
	writeReviewBoard(t, worker, item)
	holdPassWakeReport(t, worker, workerP, &item, "")
	key := worker.heldReportFor(48).Key
	worker.teamExit.mu.Lock()
	worker.teamExit.reports[key].CreatedAt = time.Now().Add(-leadAcceptTimeout - time.Second)
	worker.teamExit.mu.Unlock()

	worker.recoverPendingReports(true)
	assertHeldReportException(t, worker, 48, "acceptance_timeout")
	if got := workerP.sentTo("discord:chat1"); len(got) != 0 {
		t.Fatalf("timeout published unaccepted report: %q", got)
	}
	if jobs := leadStore.List(); len(jobs) != 0 {
		t.Fatalf("timeout woke assigner before acceptance: %+v", jobs)
	}
	if w := verdictCall(t, worker, 48, "pass", "逐条：超时后复核完成"); w.Code != http.StatusOK {
		t.Fatalf("pass = %d %s", w.Code, w.Body)
	}
	if got := workerP.sentTo("discord:chat1"); len(got) != 1 || strings.Contains(got[0], leadUncheckedMark) {
		t.Fatalf("accepted report posts = %q", got)
	}
	jobs := leadStore.List()
	if len(jobs) != 1 || jobs[0].ReplyBoard != 48 || !strings.Contains(jobs[0].Prompt, "逐条：超时后复核完成") || strings.Contains(jobs[0].Prompt, leadUncheckedMark) {
		t.Fatalf("accepted callback jobs = %+v", jobs)
	}
}

func TestSendMentionAssignerWakesBotAssigner(t *testing.T) {
	teamDir, dataDir := t.TempDir(), t.TempDir()
	lead, _, leadStore := passWakeEngine(t, "lead", teamDir, dataDir, "LeadBot", "<@1001>", true)
	worker, workerP, _ := passWakeEngine(t, "worker", teamDir, dataDir, "WorkerBot", "<@1002>", false)
	rm := NewRelayManager(t.TempDir())
	rm.RegisterEngine(lead.name, lead)
	rm.RegisterEngine(worker.name, worker)
	lead.relayManager, worker.relayManager = rm, rm
	worker.SetAdminFrom("777")
	lead.SetMentionAssigner(true)

	item := teamTaskBoardItem{
		ID:         49,
		What:       "attached summary",
		Short:      "attached summary",
		Chat:       "discord:chat1",
		WS:         exitWSKey,
		Dispatcher: "worker",
		Assigner:   &teamTaskAssigner{ID: "1001", Name: "LeadBot", Kind: CallerBot},
	}
	writeReviewBoard(t, worker, item)
	s := &APIServer{engines: map[string]*Engine{worker.name: worker, lead.name: lead}}
	b, _ := json.Marshal(SendRequest{
		Project:         worker.name,
		SessionKey:      "discord:chat1",
		Message:         "审稿结论已贴出",
		MentionAssigner: 49,
	})
	w := httptest.NewRecorder()
	s.handleSend(w, httptest.NewRequest(http.MethodPost, "/send", bytes.NewReader(b)))
	if w.Code != http.StatusOK {
		t.Fatalf("send = %d %s", w.Code, w.Body)
	}
	if got := workerP.sentTo("discord:chat1"); len(got) != 1 || got[0] != "<@777> 审稿结论已贴出" {
		t.Fatalf("post = %q, want human mention", got)
	}
	jobs := leadStore.List()
	if len(jobs) != 1 || jobs[0].ReplyBoard != 49 || !strings.Contains(jobs[0].Prompt, "审稿结论已贴出") {
		t.Fatalf("send callback jobs = %+v, want 1", jobs)
	}
}

func TestPassWakeCallbackReusesConversationUnderNewPerRunDefault(t *testing.T) {
	teamDir, dataDir := t.TempDir(), t.TempDir()
	lead, leadP, store := passWakeEngine(t, "lead", teamDir, dataDir, "LeadBot", "<@1001>", true)
	worker, _, _ := passWakeEngine(t, "worker", teamDir, dataDir, "WorkerBot", "<@1002>", false)
	as := newResultAgentSession("lead resumed")
	lead.agent = &resultAgent{session: as}
	rm := NewRelayManager(t.TempDir())
	rm.RegisterEngine(lead.name, lead)
	rm.RegisterEngine(worker.name, worker)
	lead.relayManager, worker.relayManager = rm, rm
	lead.timerScheduler.SetDefaultSessionMode("new_per_run")

	item := teamTaskBoardItem{
		ID:       51,
		What:     "review deliverable",
		Chat:     "discord:chat1",
		Assigner: &teamTaskAssigner{ID: "1001", Kind: CallerBot},
	}
	if !wakeAssignerOnPass(worker, worker.name, "discord:chat1", item.ID, &item, "review complete", "result", false, false) {
		t.Fatal("expected callback job to be scheduled")
	}
	jobs := store.List()
	if len(jobs) != 1 {
		t.Fatalf("callback jobs = %d, want 1", len(jobs))
	}
	if jobs[0].SessionMode != "reuse" {
		t.Fatalf("SessionMode = %q, want reuse", jobs[0].SessionMode)
	}
	if lead.timerScheduler.UsesNewSession(jobs[0]) {
		t.Fatal("callback inherits global new_per_run; expected original conversation reuse")
	}
	if err := lead.ExecuteTimerJob(jobs[0]); err != nil {
		t.Fatalf("ExecuteTimerJob: %v", err)
	}
	if got := leadP.sentTo("discord:chat1"); len(got) != 1 || got[0] != "lead resumed" {
		t.Fatalf("callback output = %q", got)
	}
	if len(as.sentPrompts) != 1 || !strings.Contains(as.sentPrompts[0], "[队友验收放行]") {
		t.Fatalf("prompts = %q", as.sentPrompts)
	}
}

func TestPassWakeGoalRouting(t *testing.T) {
	t.Run("historical goal step still wakes assigner while current dep is open", func(t *testing.T) {
		teamDir, dataDir := t.TempDir(), t.TempDir()
		lead, _, store := passWakeEngine(t, "lead", teamDir, dataDir, "LeadBot", "<@1001>", true)
		worker, _, _ := passWakeEngine(t, "worker", teamDir, dataDir, "WorkerBot", "<@1002>", false)
		rm := NewRelayManager(t.TempDir())
		rm.RegisterEngine(lead.name, lead)
		rm.RegisterEngine(worker.name, worker)
		lead.relayManager, worker.relayManager = rm, rm

		item := teamTaskBoardItem{ID: 41, What: "recheck earlier step", Chat: "discord:chat1", Assigner: &teamTaskAssigner{ID: "1001", Kind: CallerBot}}
		goal := teamTaskBoardItem{ID: 50, Goal: true, What: "overall work", Chat: "discord:chat1", GoalSteps: []int{41, 42}, DependsOn: []int{42}}
		writeReviewBoard(t, worker, goal, teamTaskBoardItem{ID: 42, What: "current step", Chat: "discord:chat1"})
		if err := os.WriteFile(filepath.Join(teamDir, "board-done.jsonl"), []byte("{\"id\":41}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if !wakeAssignerOnPass(worker, worker.name, "discord:chat1", item.ID, &item, "recheck done", "new finding", false, true) {
			t.Fatal("historical goal step was suppressed even though current goal dependency is still open")
		}
		calls := captureLeadAutowake(t)
		wakeDepsReady(lead, &teamChatState{}, []teamTaskBoardItem{goal, {ID: 42}}, time.Now())
		if len(store.List()) != 1 || len(*calls) != 0 {
			t.Fatalf("callbacks=%d autowake=%d, want 1 and 0", len(store.List()), len(*calls))
		}
	})

	t.Run("current goal step skips only when closing sole remaining dependency", func(t *testing.T) {
		teamDir, dataDir := t.TempDir(), t.TempDir()
		lead, _, store := passWakeEngine(t, "lead", teamDir, dataDir, "LeadBot", "<@1001>", true)
		worker, _, _ := passWakeEngine(t, "worker", teamDir, dataDir, "WorkerBot", "<@1002>", false)
		rm := NewRelayManager(t.TempDir())
		rm.RegisterEngine(lead.name, lead)
		rm.RegisterEngine(worker.name, worker)
		lead.relayManager, worker.relayManager = rm, rm

		item := teamTaskBoardItem{ID: 42, What: "current step", Chat: "discord:chat1", Assigner: &teamTaskAssigner{ID: "1001", Kind: CallerBot}}
		goal := teamTaskBoardItem{ID: 50, Goal: true, What: "overall work", Chat: "discord:chat1", GoalSteps: []int{41, 42}, DependsOn: []int{42}}
		writeReviewBoard(t, worker, goal, item)

		// Non-closing /send does not trigger wakeDepsReady, so it still wakes the assigner.
		if !wakeAssignerOnPass(worker, worker.name, "discord:chat1", item.ID, &item, "", "attached summary", false, false) {
			t.Fatal("non-closing send should still wake assigner")
		}
		if len(store.List()) != 1 {
			t.Fatalf("callbacks = %d, want 1", len(store.List()))
		}
		// Closing delivery on the active goal dependency defers to wakeDepsReady.
		if wakeAssignerOnPass(worker, worker.name, "discord:chat1", item.ID, &item, "pass", "done", false, true) {
			t.Fatal("closing sole goal dependency should defer to wakeDepsReady")
		}
		if len(store.List()) != 1 {
			t.Fatalf("callbacks = %d, want 1", len(store.List()))
		}
	})

	t.Run("multi-dependency goal step still wakes when sibling dep is open", func(t *testing.T) {
		teamDir, dataDir := t.TempDir(), t.TempDir()
		lead, _, store := passWakeEngine(t, "lead", teamDir, dataDir, "LeadBot", "<@1001>", true)
		worker, _, _ := passWakeEngine(t, "worker", teamDir, dataDir, "WorkerBot", "<@1002>", false)
		rm := NewRelayManager(t.TempDir())
		rm.RegisterEngine(lead.name, lead)
		rm.RegisterEngine(worker.name, worker)
		lead.relayManager, worker.relayManager = rm, rm

		item := teamTaskBoardItem{ID: 41, What: "step a", Chat: "discord:chat1", Assigner: &teamTaskAssigner{ID: "1001", Kind: CallerBot}}
		goal := teamTaskBoardItem{ID: 50, Goal: true, What: "overall work", Chat: "discord:chat1", GoalSteps: []int{41, 42}, DependsOn: []int{41, 42}}
		writeReviewBoard(t, worker, goal, item, teamTaskBoardItem{ID: 42, What: "step b", Chat: "discord:chat1"})

		if !wakeAssignerOnPass(worker, worker.name, "discord:chat1", item.ID, &item, "pass", "step a done", false, true) {
			t.Fatal("expected wake when sibling dependency #42 is still open")
		}
		if len(store.List()) != 1 {
			t.Fatalf("callbacks = %d, want 1", len(store.List()))
		}
	})
}

func TestSendMentionAssignerDeduplicatesSameRoundAndAllowsNewRound(t *testing.T) {
	teamDir, dataDir := t.TempDir(), t.TempDir()
	lead, _, store := passWakeEngine(t, "lead", teamDir, dataDir, "LeadBot", "<@1001>", true)
	worker, _, _ := passWakeEngine(t, "worker", teamDir, dataDir, "WorkerBot", "<@1002>", false)
	rm := NewRelayManager(t.TempDir())
	rm.RegisterEngine(lead.name, lead)
	rm.RegisterEngine(worker.name, worker)
	lead.relayManager, worker.relayManager = rm, rm
	worker.SetAdminFrom("777")
	lead.SetMentionAssigner(true)

	item := teamTaskBoardItem{
		ID:       41,
		What:     "attached result",
		Chat:     "discord:chat1",
		Bound:    "2026-12-08T18:00:00Z",
		Assigner: &teamTaskAssigner{ID: "1001", Kind: CallerBot},
	}
	writeReviewBoard(t, worker, item)
	s := &APIServer{engines: map[string]*Engine{worker.name: worker, lead.name: lead}}
	b, _ := json.Marshal(SendRequest{Project: worker.name, SessionKey: "discord:chat1", Message: "review complete", MentionAssigner: item.ID})

	// Resending the exact same result (even when human mention dedup alters the second chat post)
	// must enqueue only one assigner callback.
	for range []string{"initial send", "same result resend"} {
		w := httptest.NewRecorder()
		s.handleSend(w, httptest.NewRequest(http.MethodPost, "/send", bytes.NewReader(b)))
		if w.Code != http.StatusOK {
			t.Fatalf("send = %d %s", w.Code, w.Body)
		}
	}
	if len(store.List()) != 1 {
		t.Fatalf("same result created %d callback jobs, want 1", len(store.List()))
	}

	// A new handoff round (Bound updated) with the same summary text must wake again.
	item.Bound = "2026-12-08T19:00:00Z"
	writeReviewBoard(t, worker, item)
	w := httptest.NewRecorder()
	s.handleSend(w, httptest.NewRequest(http.MethodPost, "/send", bytes.NewReader(b)))
	if w.Code != http.StatusOK {
		t.Fatalf("new round send = %d %s", w.Code, w.Body)
	}
	if len(store.List()) != 2 {
		t.Fatalf("new round created %d callback jobs, want 2", len(store.List()))
	}

	// A distinct result message in the current round also wakes.
	b2, _ := json.Marshal(SendRequest{Project: worker.name, SessionKey: "discord:chat1", Message: "follow-up diff", MentionAssigner: item.ID})
	w2 := httptest.NewRecorder()
	s.handleSend(w2, httptest.NewRequest(http.MethodPost, "/send", bytes.NewReader(b2)))
	if w2.Code != http.StatusOK {
		t.Fatalf("distinct result send = %d %s", w2.Code, w2.Body)
	}
	if len(store.List()) != 3 {
		t.Fatalf("distinct result created %d callback jobs, want 3", len(store.List()))
	}
}
