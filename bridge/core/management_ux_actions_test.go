package core

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

func TestCanonicalBoardStateAndCheckpoint(t *testing.T) {
	cases := map[string]string{
		"waiting": "needs_you",
		"review":  "in_review",
		"stuck":   "blocked",
		"paused":  "blocked",
		"on_hold": "blocked",
		"running": "running",
		"release": "running",
		"done":    "done",
	}
	for raw, want := range cases {
		if got := canonicalBoardState(raw); got != want {
			t.Errorf("canonicalBoardState(%q) = %q, want %q", raw, got, want)
		}
	}

	it := teamTaskBoardItem{
		Short:  "Short name",
		Status: "First line summary\nSecond line details that should not leak",
		What:   "Fallback description",
	}
	if got := boardCheckpoint(it, "running", ""); got != "First line summary" {
		t.Errorf("boardCheckpoint = %q, want single first line", got)
	}
	longLine := strings.Repeat("a", 150)
	if got := singleLineSummary(longLine); len([]rune(got)) != 120 || !strings.HasSuffix(got, "…") {
		t.Errorf("singleLineSummary long len=%d got=%q", len([]rune(got)), got)
	}
}

func TestInboxArchiveRejectsClearAllAndArchivesSingleItem(t *testing.T) {
	f := newInboxFixture(t)
	f.askRow(51, "Need signoff", "Details for signoff", "discord:chat1")

	// Bulk clear-all must be rejected.
	rec := f.do(http.MethodPost, "/api/v1/team/inbox/archive", `{"all":true}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bulk archive status = %d, want 400", rec.Code)
	}

	// Single item archive succeeds and removes item from subsequent list.
	rec = f.do(http.MethodPost, "/api/v1/team/inbox/archive", `{"id":"ask:51"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("single archive status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if items := f.list(); len(items) != 0 {
		t.Fatalf("expected archived item to be filtered out, got %+v", items)
	}
}

func TestInboxProgressStaleDetection(t *testing.T) {
	f := newInboxFixture(t)
	staleTS := float64(time.Now().Add(-10 * time.Minute).Unix())
	freshTS := float64(time.Now().Add(-30 * time.Second).Unix())
	rows := []map[string]any{
		{"id": 61, "short": "Stale job", "status": "Waiting on build", "progress_at": staleTS},
		{"id": 62, "short": "Active job", "status": "Running checks", "progress_at": freshTS},
	}
	path := filepath.Join(f.e.team.dir, team.TaskBoardFile)
	fh, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		b, _ := json.Marshal(r)
		fh.Write(append(b, '\n'))
	}
	fh.Close()

	rec := f.do(http.MethodGet, "/api/v1/team/inbox", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET inbox: %d %s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data struct {
			Items    []inboxItem         `json:"items"`
			Progress []inboxProgressItem `json:"progress"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if len(env.Data.Items) != 0 {
		t.Fatalf("running progress must not pollute Needs You items: %+v", env.Data.Items)
	}
	if len(env.Data.Progress) != 2 {
		t.Fatalf("expected 2 progress rows, got %+v", env.Data.Progress)
	}
	staleByID := map[int]bool{}
	for _, p := range env.Data.Progress {
		staleByID[p.BoardID] = p.Stale
	}
	if !staleByID[61] || staleByID[62] {
		t.Fatalf("stale flags = %+v, want 61=true, 62=false", staleByID)
	}
}

func TestProjectAtomicStopAndRoleResetStuck(t *testing.T) {
	ClearWatchdogPause("*")
	t.Cleanup(func() { ClearWatchdogPause("*") })

	f := newInboxFixture(t)
	f.permission("discord:chat2:u1", "appr-stop")

	rec := f.do(http.MethodPost, "/api/v1/projects/maomao/stop", `{"session_key":"discord:chat2:u1","pause_watchdog":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST stop: %d %s", rec.Code, rec.Body.String())
	}
	var stopEnv struct {
		Data AtomicStopResult `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &stopEnv); err != nil {
		t.Fatal(err)
	}
	if !stopEnv.Data.WatchdogPaused || !IsWatchdogPaused("discord:chat2:u1") {
		t.Fatalf("expected atomic stop to pause watchdogs, res=%+v paused=%v", stopEnv.Data, IsWatchdogPaused("discord:chat2:u1"))
	}

	f.e.SetPaused(true)
	resetRec := f.do(http.MethodPost, "/api/v1/roles/maomao/reset-stuck", `{}`)
	if resetRec.Code != http.StatusOK {
		t.Fatalf("POST reset-stuck: %d %s", resetRec.Code, resetRec.Body.String())
	}
	if f.e.IsPaused() {
		t.Fatalf("expected reset-stuck to unpause role")
	}
	if IsWatchdogPaused("discord:chat2:u1") {
		t.Fatalf("expected reset-stuck to clear role watchdog pause holds")
	}
}

func TestQuotaWarningThresholdAndVendorHelpers(t *testing.T) {
	if !hasQuotaWarning(&RoleQuota{Windows: []RoleQuotaWindow{{UsedPercent: 80, RemainingPercent: 20}}}) {
		t.Error("expected >=80% used to trigger quota warning")
	}
	if hasQuotaWarning(&RoleQuota{Windows: []RoleQuotaWindow{{UsedPercent: 45, RemainingPercent: 55}}}) {
		t.Error("did not expect 45% used to trigger quota warning")
	}
	if got := loginCommandForAgent("claudecode"); got != "claude login" {
		t.Errorf("loginCommandForAgent(claudecode) = %q, want claude login", got)
	}
	if got := loginCommandForAgent("codex"); got != "codex login" {
		t.Errorf("loginCommandForAgent(codex) = %q, want codex login", got)
	}
	// The agent type decides the account vendor; the model only breaks ties for
	// unrecognized agent types.
	if got := inferAgentVendor("codex", "claude-sonnet-4-5"); got != "codex" {
		t.Errorf("inferAgentVendor(codex, claude-*) = %q, want codex", got)
	}
	if got := inferAgentVendor("gemini", ""); got != "gemini" {
		t.Errorf("inferAgentVendor(gemini) = %q, want gemini", got)
	}
	if got := inferAgentVendor("acp", "gpt-5"); got != "codex" {
		t.Errorf("inferAgentVendor(acp, gpt-5) = %q, want codex", got)
	}
}

func TestInboxArchiveRateLimitDoesNotHideNextEpisode(t *testing.T) {
	f := newInboxFixture(t)
	f.e.quotaUntil = time.Now().Add(30 * time.Minute)

	rateLimitID := func() string {
		rec := f.do(http.MethodGet, "/api/v1/team/inbox", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET inbox: %d %s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data struct {
				Items []inboxItem `json:"items"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		for _, it := range env.Data.Items {
			if strings.HasPrefix(it.ID, "ratelimit:maomao:") {
				return it.ID
			}
		}
		return ""
	}

	first := rateLimitID()
	if first == "" {
		t.Fatal("expected a rate-limit inbox item while cooling")
	}
	rec := f.do(http.MethodPost, "/api/v1/team/inbox/archive", `{"id":"`+first+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("archive: %d %s", rec.Code, rec.Body.String())
	}
	if got := rateLimitID(); got != "" {
		t.Fatalf("archived episode still listed: %q", got)
	}

	// A new cooling deadline is a new episode and must surface again.
	f.e.quotaUntil = time.Now().Add(90 * time.Minute)
	second := rateLimitID()
	if second == "" {
		t.Fatal("next rate-limit episode was hidden by the archived id")
	}
	if second == first {
		t.Fatalf("rate-limit id did not change between episodes: %q", second)
	}
}

func TestProjectStopSessionKeyMatchesOnSegmentBoundary(t *testing.T) {
	ClearWatchdogPause("*")
	t.Cleanup(func() { ClearWatchdogPause("*") })

	f := newInboxFixture(t)
	f.e.capPending = append(f.e.capPending,
		capPendingEntry{key: "ws:chat2"},
		capPendingEntry{key: "ws:otherchat2"},
	)

	rec := f.do(http.MethodPost, "/api/v1/projects/maomao/stop", `{"session_key":"ws:chat2","pause_watchdog":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST stop: %d %s", rec.Code, rec.Body.String())
	}
	var stopEnv struct {
		Data AtomicStopResult `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &stopEnv); err != nil {
		t.Fatal(err)
	}
	if stopEnv.Data.CancelledRetries != 1 || stopEnv.Data.WatchdogPaused {
		t.Fatalf("unexpected stop result: %+v", stopEnv.Data)
	}
	if IsWatchdogPaused("ws:chat2") {
		t.Fatalf("expected pause_watchdog=false not to set watchdog pause hold")
	}
	f.e.capMu.Lock()
	defer f.e.capMu.Unlock()
	if len(f.e.capPending) != 1 || f.e.capPending[0].key != "ws:otherchat2" {
		keys := make([]string, 0, len(f.e.capPending))
		for _, entry := range f.e.capPending {
			keys = append(keys, entry.key)
		}
		t.Fatalf("capPending = %v, want only ws:otherchat2 retained", keys)
	}
}

func TestTeamBoardIncludesCanonicalStateAndUnpriced(t *testing.T) {
	f := newInboxFixture(t)
	f.askRow(71, "Approve migration", "Choose region", "discord:chat1")

	rec := f.do(http.MethodGet, "/api/v1/team/board?names=1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET team board: %d %s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data struct {
			Items []struct {
				ID             int    `json:"id"`
				State          string `json:"state"`
				CanonicalState string `json:"canonical_state"`
				Checkpoint     string `json:"checkpoint"`
				Unpriced       bool   `json:"unpriced"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if len(env.Data.Items) != 1 {
		t.Fatalf("expected 1 board item, got %d", len(env.Data.Items))
	}
	got := env.Data.Items[0]
	if got.CanonicalState != "needs_you" {
		t.Errorf("canonical_state = %q, want needs_you", got.CanonicalState)
	}
	if got.Checkpoint == "" {
		t.Errorf("expected non-empty 1-line checkpoint")
	}
	if !got.Unpriced {
		t.Errorf("expected unpriced=true when model has no priced board ledger cost")
	}
}
