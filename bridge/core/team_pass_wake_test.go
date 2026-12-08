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

func TestDeliverHeldReportWakesLeadWhenTeammateAcceptsHumanTask(t *testing.T) {
	teamDir, dataDir := t.TempDir(), t.TempDir()
	lead, _, leadStore := passWakeEngine(t, "lead", teamDir, dataDir, "LeadBot", "<@1001>", true)
	worker, workerP, _ := passWakeEngine(t, "worker", teamDir, dataDir, "WorkerBot", "<@1002>", false)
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
	jobs := leadStore.List()
	if len(jobs) != 1 || jobs[0].Project != "lead" || jobs[0].ReplyBoard != 42 {
		t.Fatalf("lead wakes = %+v, want 1 wake for #42", jobs)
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

func TestDeliverHeldReportTimeoutUncheckedWakesBotAssigner(t *testing.T) {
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
	jobs := leadStore.List()
	if len(jobs) != 1 || !strings.Contains(jobs[0].Prompt, leadUncheckedMark) {
		t.Fatalf("timeout callback jobs = %+v, want 1 mentioning unchecked", jobs)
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
