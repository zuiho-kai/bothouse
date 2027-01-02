package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestRunDoctorChecks_AllSixCategoriesAndJSON(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	workDir := filepath.Join(dir, "work")
	launchDir := filepath.Join(dir, "LaunchAgents")
	for _, d := range []string{
		filepath.Join(dataDir, "sessions"),
		filepath.Join(dataDir, "crons"),
		workDir,
		launchDir,
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Dangling symlink under dataDir/sessions
	brokenLink := filepath.Join(dataDir, "sessions", "stale-link.json")
	if err := os.Symlink(filepath.Join(dir, "does-not-exist.json"), brokenLink); err != nil {
		t.Fatal(err)
	}

	// 2. Dead channel cron job (HTTP 404 Unknown Channel)
	cronPath := filepath.Join(dataDir, "crons", "jobs.json")
	cronJobs := `[{"id":"job-404","project":"demo","session_key":"discord:999999","enabled":true,"last_error":"HTTP 404 Not Found: Unknown Channel (10003)"}]`
	if err := os.WriteFile(cronPath, []byte(cronJobs), 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. Mock Gate, Rerank/Embed, and Management API servers
	gateSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"ready":true}`))
	}))
	t.Cleanup(gateSrv.Close)

	rerankSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ready":false,"status":"loading"}`))
	}))
	t.Cleanup(rerankSrv.Close)

	// 4. Write valid config.toml pointing to workDir and dataDir
	cfgPath := filepath.Join(dir, "config.toml")
	cfgContent := `
language = "en"
data_dir = "` + filepath.ToSlash(dataDir) + `"

[log]
level = "info"

[gate]
vector = true
rerank = true
vector_url = "` + rerankSrv.URL + `"

[[projects]]
name = "demo"

[projects.agent]
type = "claudecode"

[projects.agent.options]
work_dir = "` + filepath.ToSlash(workDir) + `"

[[projects.platforms]]
type = "discord"
[projects.platforms.options]
token = "tok"
admin_from = "misplaced-owner"
`
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0o600); err != nil {
		t.Fatal(err)
	}

	// Mock management API returning a stale applied_config_hash (drift!)
	mgmtSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"applied_config_hash":"oldhash","saved_config_hash":"newhash","config_drift":true}}`))
	}))
	t.Cleanup(mgmtSrv.Close)

	// 5. LaunchAgent plist pointing to a missing binary path
	plistPath := filepath.Join(launchDir, "com.bothouse.service.plist")
	plistXML := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>Label</key><string>com.bothouse.wronglabel</string>
  <key>ProgramArguments</key>
  <array><string>` + filepath.Join(dir, "missing-bothouse-bin") + `</string></array>
</dict></plist>`
	if err := os.WriteFile(plistPath, []byte(plistXML), 0o600); err != nil {
		t.Fatal(err)
	}

	// 6. Stub process list with one zombie + duplicate gate.py
	origProcs := doctorListProcesses
	doctorListProcesses = func() ([]doctorProcInfo, error) {
		return []doctorProcInfo{
			{PID: 1001, PPID: 1, Stat: "Z", Elapsed: "01:12:00", Command: "bothouse.test -test.run=TestHold"},
			{PID: 1002, PPID: 1, Stat: "S", Elapsed: "02:00:00", Command: "python3 contrib/gate/gate.py --port 9930"},
			{PID: 1003, PPID: 1, Stat: "S", Elapsed: "00:30:00", Command: "python3 contrib/gate/gate.py --port 9930"},
		}, nil
	}
	t.Cleanup(func() { doctorListProcesses = origProcs })

	report := runDoctorDiagnostics(doctorOptions{
		ConfigPath:      cfgPath,
		DataDir:         dataDir,
		GateURL:         gateSrv.URL,
		RerankURL:       rerankSrv.URL,
		MgmtURL:         mgmtSrv.URL,
		LaunchAgentsDir: launchDir,
		LaunchdLabel:    "com.bothouse.service",
	})

	// Must have all 6 diagnostic categories.
	byID := make(map[string]doctorCheckResult, len(report.Checks))
	for _, c := range report.Checks {
		byID[c.ID] = c
	}
	wantIDs := []string{
		"orphan_processes",
		"dangling_symlinks",
		"dead_channels",
		"gate_rerank_health",
		"config_schema_drift",
		"binary_launchagent_alignment",
	}
	for _, id := range wantIDs {
		if _, ok := byID[id]; !ok {
			t.Fatalf("missing doctor check %q; got %+v", id, report.Checks)
		}
	}

	if byID["orphan_processes"].Status != doctorStatusWarn {
		t.Errorf("orphan_processes status = %q, want warn", byID["orphan_processes"].Status)
	}
	if byID["dangling_symlinks"].Status != doctorStatusWarn || !strings.Contains(strings.Join(byID["dangling_symlinks"].Details, "\n"), brokenLink) {
		t.Errorf("dangling_symlinks missed %q: %+v", brokenLink, byID["dangling_symlinks"])
	}
	if byID["dead_channels"].Status != doctorStatusWarn || !strings.Contains(strings.Join(byID["dead_channels"].Details, "\n"), "job-404") {
		t.Errorf("dead_channels missed job-404: %+v", byID["dead_channels"])
	}
	if byID["gate_rerank_health"].Status != doctorStatusFail {
		t.Errorf("gate_rerank_health status = %q, want fail (rerank enabled & ready=false): %+v", byID["gate_rerank_health"].Status, byID["gate_rerank_health"])
	}
	if byID["config_schema_drift"].Status != doctorStatusWarn {
		t.Errorf("config_schema_drift status = %q, want warn (saved != applied): %+v", byID["config_schema_drift"].Status, byID["config_schema_drift"])
	}
	if byID["binary_launchagent_alignment"].Status != doctorStatusFail {
		t.Errorf("binary_launchagent_alignment status = %q, want fail (missing binary + label mismatch): %+v", byID["binary_launchagent_alignment"].Status, byID["binary_launchagent_alignment"])
	}

	// Verify JSON serialization is valid and contains summary counts.
	rawJSON, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal report JSON: %v", err)
	}
	if !strings.Contains(string(rawJSON), `"config_schema_drift"`) {
		t.Fatalf("JSON output missing expected check ID: %s", string(rawJSON))
	}
}

func TestRunDoctorFix_ReversibleBackupAndNoDestructiveDeletion(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(filepath.Join(dataDir, "crons"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Create a dangling symlink to confirm --fix does NOT silently delete it.
	brokenLink := filepath.Join(dataDir, "dangling.sock")
	if err := os.Symlink(filepath.Join(dir, "gone"), brokenLink); err != nil {
		t.Fatal(err)
	}

	// Create dead-channel cron job + healthy cron job.
	cronPath := filepath.Join(dataDir, "crons", "jobs.json")
	jobs := []core.CronJob{
		{ID: "dead-1", Project: "demo", SessionKey: "discord:111", Enabled: true, LastError: "HTTP 404 Not Found: Unknown Channel"},
		{ID: "healthy-1", Project: "demo", SessionKey: "discord:222", Enabled: true, LastError: ""},
	}
	raw, _ := json.Marshal(jobs)
	if err := os.WriteFile(cronPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(dir, "config.toml")
	cfgContent := `
language = "en"
data_dir = "` + filepath.ToSlash(dataDir) + `"

[[projects]]
name = "demo"

[projects.agent]
type = "claudecode"

[[projects.platforms]]
type = "discord"
`
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0o600); err != nil {
		t.Fatal(err)
	}

	origProcs := doctorListProcesses
	doctorListProcesses = func() ([]doctorProcInfo, error) { return nil, nil }
	t.Cleanup(func() { doctorListProcesses = origProcs })

	report := runDoctorDiagnostics(doctorOptions{
		ConfigPath:      cfgPath,
		DataDir:         dataDir,
		Fix:             true,
		LaunchAgentsDir: filepath.Join(dir, "no-launch-agents"),
	})

	// 1. Dangling symlink must still exist (never silently deleted).
	if _, err := os.Lstat(brokenLink); err != nil {
		t.Fatalf("dangling symlink was unexpectedly removed by --fix: %v", err)
	}

	// 2. Dead cron job must be disabled (not deleted), healthy job untouched, and backup created.
	updatedRaw, err := os.ReadFile(cronPath)
	if err != nil {
		t.Fatal(err)
	}
	var updated []core.CronJob
	if err := json.Unmarshal(updatedRaw, &updated); err != nil {
		t.Fatal(err)
	}
	if len(updated) != 2 {
		t.Fatalf("expected 2 jobs preserved, got %d", len(updated))
	}
	if updated[0].Enabled {
		t.Fatal("expected dead-1 cron job to be disabled by --fix")
	}
	if !updated[1].Enabled {
		t.Fatal("expected healthy-1 cron job to remain enabled")
	}

	// Confirm reversible backup file exists alongside crons/jobs.json.
	matches, _ := filepath.Glob(cronPath + ".bak.*")
	if len(matches) != 1 {
		t.Fatalf("expected 1 reversible backup file for crons/jobs.json, got %v", matches)
	}

	// Confirm report records the applied fix explicitly.
	foundFix := false
	for _, c := range report.Checks {
		if c.ID == "dead_channels" && len(c.FixApplied) > 0 {
			foundFix = true
		}
	}
	if !foundFix {
		t.Fatalf("expected dead_channels check to report FixApplied; got %+v", report.Checks)
	}
}
