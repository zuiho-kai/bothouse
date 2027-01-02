package core

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagementStatus_ExposesSavedAppliedHashAndConfigDrift(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	v1 := "language = \"en\"\n"
	if err := os.WriteFile(cfgPath, []byte(v1), 0o600); err != nil {
		t.Fatal(err)
	}

	m := NewManagementServer(0, "tok", nil)
	m.SetConfigFilePath(cfgPath)
	hashV1 := ComputeConfigHash([]byte(v1))
	m.SetAppliedConfigHash(hashV1)

	getStatus := func() map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/status", nil)
		rec := httptest.NewRecorder()
		m.handleStatus(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status code = %d, body = %s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode status: %v", err)
		}
		return env.Data
	}

	// Initially saved == applied -> no drift.
	st := getStatus()
	if got := st["applied_config_hash"]; got != hashV1 {
		t.Fatalf("applied_config_hash = %v, want %q", got, hashV1)
	}
	if got := st["saved_config_hash"]; got != hashV1 {
		t.Fatalf("saved_config_hash = %v, want %q", got, hashV1)
	}
	if drift, _ := st["config_drift"].(bool); drift {
		t.Fatalf("config_drift = true, want false when saved == applied")
	}

	// Modify file on disk without applying -> drift becomes true.
	v2 := "language = \"zh\"\n"
	if err := os.WriteFile(cfgPath, []byte(v2), 0o600); err != nil {
		t.Fatal(err)
	}
	hashV2 := ComputeConfigHash([]byte(v2))
	st = getStatus()
	if got := st["applied_config_hash"]; got != hashV1 {
		t.Fatalf("applied_config_hash = %v, want %q", got, hashV1)
	}
	if got := st["saved_config_hash"]; got != hashV2 {
		t.Fatalf("saved_config_hash = %v, want %q", got, hashV2)
	}
	if drift, _ := st["config_drift"].(bool); !drift {
		t.Fatalf("config_drift = false, want true after disk edit")
	}
}

func TestManagementReload_RejectsInvalidConfigAndPreservesHealthyState(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	v1 := "language = \"en\"\n"
	if err := os.WriteFile(cfgPath, []byte(v1), 0o600); err != nil {
		t.Fatal(err)
	}
	hashV1 := ComputeConfigHash([]byte(v1))

	reloads := 0
	e := NewEngine("demo", &stubAgent{}, nil, "", LangEnglish)
	e.SetConfigReloadFunc(func() (*ConfigReloadResult, error) {
		reloads++
		return &ConfigReloadResult{}, nil
	})

	m := NewManagementServer(0, "tok", nil)
	m.RegisterEngine("demo", e)
	m.SetConfigFilePath(cfgPath)
	m.SetAppliedConfigHash(hashV1)

	var validateErr error
	m.SetConfigValidator(func(path string) error {
		return validateErr
	})

	// Write invalid config to disk and trigger /reload.
	bad := "language = \"invalid\"\n"
	if err := os.WriteFile(cfgPath, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	validateErr = errors.New("config schema validation failed: language: unsupported value")

	req := httptest.NewRequest(http.MethodPost, "/api/v1/reload", nil)
	rec := httptest.NewRecorder()
	m.handleReload(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid reload status = %d, want 400; body=%s", rec.Code, rec.Body.String())
	}
	if reloads != 0 {
		t.Fatalf("engine reload ran %d times on invalid config, want 0", reloads)
	}
	if !strings.Contains(rec.Body.String(), "language") {
		t.Fatalf("error response missing field detail: %s", rec.Body.String())
	}

	snap := m.ConfigStateSnapshot()
	if snap.AppliedConfigHash != hashV1 {
		t.Fatalf("applied hash changed on failed reload: got %q, want %q", snap.AppliedConfigHash, hashV1)
	}
	if !snap.ConfigDrift {
		t.Fatal("expected ConfigDrift = true after failed reload")
	}
	if !strings.Contains(snap.ConfigReloadError, "language") {
		t.Fatalf("expected ConfigReloadError to record schema failure, got %q", snap.ConfigReloadError)
	}

	// Fix config on disk and reload -> applied hash catches up, drift clears.
	v2 := "language = \"zh\"\n"
	if err := os.WriteFile(cfgPath, []byte(v2), 0o600); err != nil {
		t.Fatal(err)
	}
	validateErr = nil

	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/reload", nil)
	rec2 := httptest.NewRecorder()
	m.handleReload(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("valid reload status = %d, want 200; body=%s", rec2.Code, rec2.Body.String())
	}
	if reloads != 1 {
		t.Fatalf("engine reload ran %d times, want 1", reloads)
	}
	snap = m.ConfigStateSnapshot()
	hashV2 := ComputeConfigHash([]byte(v2))
	if snap.AppliedConfigHash != hashV2 || snap.SavedConfigHash != hashV2 {
		t.Fatalf("hashes after valid reload: applied=%q saved=%q want=%q", snap.AppliedConfigHash, snap.SavedConfigHash, hashV2)
	}
	if snap.ConfigDrift {
		t.Fatal("expected ConfigDrift = false after clean reload")
	}
	if snap.ConfigReloadError != "" {
		t.Fatalf("expected empty ConfigReloadError, got %q", snap.ConfigReloadError)
	}
}

// reloadRunning applies the same per-engine config reload as /api/v1/reload, so
// it must also refresh applied_config_hash / pending_restart; otherwise every
// management-driven save leaves config_drift stuck on.
func TestReloadRunning_UpdatesAppliedHashAndClearsDrift(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	raw := "language = \"en\"\n"
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	m := NewManagementServer(0, "tok", nil)
	m.SetConfigFilePath(cfgPath)

	eng := NewEngine("demo", &stubAgent{}, nil, "", LangEnglish)
	t.Cleanup(func() { _ = eng.Stop() })
	eng.SetConfigReloadFunc(func() (*ConfigReloadResult, error) {
		return &ConfigReloadResult{}, nil
	})
	m.RegisterEngine("demo", eng)

	if _, err := m.reloadRunning(); err != nil {
		t.Fatalf("reloadRunning: %v", err)
	}
	snap := m.ConfigStateSnapshot()
	wantHash, err := ComputeConfigFileHash(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if snap.AppliedConfigHash != wantHash {
		t.Fatalf("applied_config_hash = %q, want %q", snap.AppliedConfigHash, wantHash)
	}
	if snap.ConfigDrift {
		t.Fatal("config_drift = true right after reloadRunning applied the on-disk config")
	}
	if len(snap.ConfigPendingRestart) != 0 {
		t.Fatalf("config_pending_restart = %v, want empty", snap.ConfigPendingRestart)
	}
}
