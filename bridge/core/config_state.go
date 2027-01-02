package core

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"slices"
	"sync"
	"time"
)

// ComputeConfigHash returns the lowercase SHA-256 hex digest of raw config bytes.
func ComputeConfigHash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ComputeConfigFileHash reads path and returns its SHA-256 hex digest.
func ComputeConfigFileHash(path string) (string, error) {
	if path == "" {
		return "", os.ErrNotExist
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return ComputeConfigHash(raw), nil
}

// ConfigStateSnapshot captures the running vs saved configuration hash state.
type ConfigStateSnapshot struct {
	AppliedConfigHash    string   `json:"applied_config_hash"`
	SavedConfigHash      string   `json:"saved_config_hash"`
	ConfigDrift          bool     `json:"config_drift"`
	ConfigReloadError    string   `json:"config_reload_error,omitempty"`
	ConfigPendingRestart []string `json:"config_pending_restart,omitempty"`
	AppliedAt            string   `json:"applied_at,omitempty"`
}

// ConfigRuntimeState tracks the last applied config hash, reload errors, and
// restart-required keys so status endpoints and diagnostics can detect drift.
type ConfigRuntimeState struct {
	mu             sync.RWMutex
	appliedHash    string
	reloadErr      string
	pendingRestart []string
	appliedAt      time.Time
}

func NewConfigRuntimeState() *ConfigRuntimeState {
	return &ConfigRuntimeState{}
}

func (s *ConfigRuntimeState) SetAppliedHash(hash string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.appliedHash = hash
	s.reloadErr = ""
	s.pendingRestart = nil
	if hash != "" {
		s.appliedAt = time.Now().UTC()
	}
}

func (s *ConfigRuntimeState) RecordReloadSuccess(hash string, pendingRestart []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if hash != "" {
		s.appliedHash = hash
		s.appliedAt = time.Now().UTC()
	}
	s.reloadErr = ""
	if len(pendingRestart) > 0 {
		s.pendingRestart = slices.Clone(pendingRestart)
	} else {
		s.pendingRestart = nil
	}
}

func (s *ConfigRuntimeState) RecordReloadError(errMsg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadErr = errMsg
}

func (s *ConfigRuntimeState) ClearReloadError() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadErr = ""
}

func (s *ConfigRuntimeState) Snapshot(configPath string) ConfigStateSnapshot {
	savedHash := ""
	if configPath != "" {
		if h, err := ComputeConfigFileHash(configPath); err == nil {
			savedHash = h
		}
	}

	s.mu.RLock()
	appliedHash := s.appliedHash
	reloadErr := s.reloadErr
	pending := slices.Clone(s.pendingRestart)
	appliedAt := s.appliedAt
	s.mu.RUnlock()

	drift := false
	if savedHash != "" && appliedHash != "" && savedHash != appliedHash {
		drift = true
	}
	if reloadErr != "" || len(pending) > 0 {
		drift = true
	}

	snap := ConfigStateSnapshot{
		AppliedConfigHash:    appliedHash,
		SavedConfigHash:      savedHash,
		ConfigDrift:          drift,
		ConfigReloadError:    reloadErr,
		ConfigPendingRestart: pending,
	}
	if !appliedAt.IsZero() {
		snap.AppliedAt = appliedAt.Format(time.RFC3339)
	}
	return snap
}
