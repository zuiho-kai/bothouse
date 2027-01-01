package core

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestTimerScheduler(t *testing.T) (*TimerScheduler, *TimerStore) {
	t.Helper()
	store, err := NewTimerStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewTimerStore: %v", err)
	}
	return NewTimerScheduler(store), store
}

func markPlatformReady(e *Engine, p Platform) {
	e.platformLifecycleMu.Lock()
	if e.platformReady == nil {
		e.platformReady = map[Platform]bool{}
	}
	e.platformReady[p] = true
	e.platformLifecycleMu.Unlock()
}

func TestProjectStartNotice_WakesTeamLeadAndDeduplicates(t *testing.T) {
	ClearProjectStartFailures()
	t.Cleanup(ClearProjectStartFailures)

	store, err := NewCronStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewCronStore: %v", err)
	}
	if err := store.Add(&CronJob{
		ID:          "job-disabled",
		Project:     "maomao",
		SessionKey:  "discord:999888",
		Description: "早报推送",
		Enabled:     false,
		FailStreak:  5,
		LastError:   `project "maomao" not found`,
	}); err != nil {
		t.Fatalf("add disabled job: %v", err)
	}
	if err := store.Add(&CronJob{
		ID:          "job-enabled",
		Project:     "maomao",
		SessionKey:  "discord:999888",
		Description: "晚间复盘",
		Enabled:     true,
		FailStreak:  2,
		LastError:   `project "maomao" not found`,
	}); err != nil {
		t.Fatalf("add enabled job: %v", err)
	}
	if err := store.Add(&CronJob{
		ID:          "job-other",
		Project:     "longniang",
		SessionKey:  "discord:999888",
		Description: "其他角色任务",
		Enabled:     true,
	}); err != nil {
		t.Fatalf("add other job: %v", err)
	}

	nonLeadPlat := &cronFailurePlatform{n: "discord"}
	nonLead := NewEngine("longniang", &stubAgent{}, []Platform{nonLeadPlat}, "", LangChinese)
	t.Cleanup(nonLead.cancel)
	nonLead.SetAdminFrom("10001")
	markPlatformReady(nonLead, nonLeadPlat)

	leadPlat := &cronFailurePlatform{n: "discord"}
	lead := NewEngine("jingyu", &stubAgent{}, []Platform{leadPlat}, "", LangChinese)
	t.Cleanup(lead.cancel)
	lead.SetAdminFrom("10001")
	lead.team = &teamState{}
	lead.setDynamicTeamLead(true)
	ts, tstore := newTestTimerScheduler(t)
	lead.timerScheduler = ts
	markPlatformReady(lead, leadPlat)
	// Seed a loaded lead session in the parent channel.
	lead.sessions.GetOrCreateActive("discord:999888")

	// Duplicate record for the same project+reason in one startup should only produce one notice.
	RecordProjectStartFailure("maomao", "agent CLI claude not found")
	RecordProjectStartFailure("maomao", "agent CLI claude not found")

	engines := []*Engine{nonLead, lead}
	FlushProjectStartFailures(engines, store)

	if got := len(nonLeadPlat.getSent()); got != 0 {
		t.Fatalf("non-lead engine sent %d owner DMs, want 0", got)
	}
	if got := len(leadPlat.getSent()); got != 0 {
		t.Fatalf("lead engine sent %d owner DMs, want 0 (should wake lead session instead)", got)
	}
	jobs := tstore.List()
	if len(jobs) != 1 {
		t.Fatalf("lead timer queue has %d jobs, want 1", len(jobs))
	}
	job := jobs[0]
	if job.Project != "jingyu" {
		t.Errorf("wake job project = %q, want jingyu", job.Project)
	}
	if job.SessionKey != "discord:999888" {
		t.Errorf("wake job session = %q, want discord:999888", job.SessionKey)
	}
	if job.Silent == nil || !*job.Silent {
		t.Errorf("wake job Silent = %v, want true", job.Silent)
	}
	msg := job.Prompt
	for _, want := range []string{
		"当前主角色",
		"maomao",
		"启动失败",
		"当前不可用",
		"agent CLI claude not found",
		"早报推送",
		"job-disabled",
		"连续失败 5 次",
		"晚间复盘",
		"job-enabled",
		"bothouse cron enable <任务ID>",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("lead wake prompt missing %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "其他角色任务") || strings.Contains(msg, "job-other") {
		t.Errorf("lead wake prompt included unrelated project job:\n%s", msg)
	}

	// Same failure again should be deduplicated until cleared.
	if ok := NotifyProjectStartFailure(engines, store, ProjectStartFailure{
		Project: "maomao",
		Reason:  "agent CLI claude not found",
	}); ok {
		t.Fatalf("duplicate NotifyProjectStartFailure returned true, want false")
	}
	if len(tstore.List()) != 1 {
		t.Fatalf("duplicate wake queued: %d jobs", len(tstore.List()))
	}

	// After the project starts cleanly, a later failure notifies again.
	ClearProjectStartFailure("maomao")
	if ok := NotifyProjectStartFailure(engines, store, ProjectStartFailure{
		Project: "maomao",
		Reason:  "agent CLI claude not found",
	}); !ok {
		t.Fatalf("NotifyProjectStartFailure after ClearProjectStartFailure returned false, want true")
	}
	if len(tstore.List()) != 2 {
		t.Fatalf("lead timer queue has %d jobs after clear, want 2", len(tstore.List()))
	}
}

func TestProjectStartNotice_UsesTeamWorkspacesParentWhenNoSessionLoaded(t *testing.T) {
	ClearProjectStartFailures()
	t.Cleanup(ClearProjectStartFailures)

	dataDir := t.TempDir()
	wsPath := teamWorkspacePath(dataDir)
	if err := os.MkdirAll(filepath.Dir(wsPath), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(wsPath, []byte(`{"version":4,"parents":{"discord:999888":[{"id":"ws-1","name":"工作区1"}]}}`), 0o644); err != nil {
		t.Fatalf("write team_workspaces.json: %v", err)
	}

	leadPlat := &cronFailurePlatform{n: "discord"}
	lead := NewEngine("jingyu", &stubAgent{}, []Platform{leadPlat}, "", LangChinese)
	t.Cleanup(lead.cancel)
	lead.dataDir = dataDir
	lead.team = &teamState{inject: true}
	ts, tstore := newTestTimerScheduler(t)
	lead.timerScheduler = ts
	markPlatformReady(lead, leadPlat)

	RecordProjectStartFailure("maomao", "exec: claude: not found")
	FlushProjectStartFailures([]*Engine{lead}, nil)

	if len(leadPlat.getSent()) != 0 {
		t.Fatalf("expected no owner DM when lead chat comes from team_workspaces.json, got %d", len(leadPlat.getSent()))
	}
	jobs := tstore.List()
	if len(jobs) != 1 || jobs[0].SessionKey != "discord:999888" {
		t.Fatalf("got wake jobs %+v, want 1 job for discord:999888", jobs)
	}
}

func TestProjectStartNotice_FallbackToOwnerDMWhenLeadUnreachable(t *testing.T) {
	ClearProjectStartFailures()
	t.Cleanup(ClearProjectStartFailures)

	leadPlat := &cronFailurePlatform{n: "qq", dmErr: errors.New("dm blocked")}
	lead := NewEngine("jingyu", &stubAgent{}, []Platform{leadPlat}, "", LangChinese)
	t.Cleanup(lead.cancel)
	lead.SetAdminFrom("10001")
	lead.team = &teamState{}
	lead.setDynamicTeamLead(true)
	// No timerScheduler and platform not ready -> lead session unreachable, must fall back to owner DM.

	fallbackPlat := &cronFailurePlatform{n: "qq"}
	fallback := NewEngine("longniang", &stubAgent{}, []Platform{fallbackPlat}, "", LangChinese)
	t.Cleanup(fallback.cancel)
	fallback.SetAdminFrom("10001")

	RecordProjectStartFailure("maomao", "exec: claude: not found")
	FlushProjectStartFailures([]*Engine{lead, fallback}, nil)

	if len(fallbackPlat.getSent()) != 1 {
		t.Fatalf("fallback engine sent %d messages, want 1", len(fallbackPlat.getSent()))
	}
	msg := fallbackPlat.getSent()[0]
	if !strings.Contains(msg, "maomao") || !strings.Contains(msg, "exec: claude: not found") {
		t.Fatalf("unexpected fallback notice: %s", msg)
	}
}

func TestProjectStartNotice_FallbackToOwnerDMWhenNoLeadEngine(t *testing.T) {
	ClearProjectStartFailures()
	t.Cleanup(ClearProjectStartFailures)

	fallbackPlat := &cronFailurePlatform{n: "qq"}
	fallback := NewEngine("longniang", &stubAgent{}, []Platform{fallbackPlat}, "", LangChinese)
	t.Cleanup(fallback.cancel)
	fallback.SetAdminFrom("10001")

	RecordProjectStartFailure("jingyu", "exec: claude: not found")
	FlushProjectStartFailures([]*Engine{fallback}, nil)

	if len(fallbackPlat.getSent()) != 1 {
		t.Fatalf("fallback engine sent %d messages, want 1", len(fallbackPlat.getSent()))
	}
	msg := fallbackPlat.getSent()[0]
	if !strings.Contains(msg, "jingyu") || !strings.Contains(msg, "exec: claude: not found") {
		t.Fatalf("unexpected fallback notice: %s", msg)
	}
}
