package claudecode

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// The subscription login (no API key) can list models too: the same
// /v1/models endpoint answers an OAuth bearer token with the oauth beta
// header (checked 2026-12-04 on this machine: 16 models incl.
// claude-mythos-5-2). The token is the one the Claude CLI keeps for its own
// login, read only, never refreshed or written back; when it has expired the
// CLI renews it on its next run and the list falls back until then.
const (
	oauthModelsBeta     = "oauth-2025-04-20"
	modelCatalogTTL     = time.Minute
	oauthKeychainSource = "Claude Code-credentials"
)

type modelCatalogEntry struct {
	models    []core.ModelOption
	expiresAt time.Time
}

// modelCatalogCache keeps one successful list per credential source for
// list -> set, the same one-minute window the antigravity backend uses.
var modelCatalogCache sync.Map

// oauthAccessToken returns the CLI's stored OAuth access token for configDir,
// or "" when none is usable. A custom config dir keeps .credentials.json; the
// default one keeps the login keychain item (see quota_scope.go).
var oauthAccessToken = func(ctx context.Context, configDir string) string {
	var raw []byte
	if b, err := os.ReadFile(filepath.Join(configDir, ".credentials.json")); err == nil {
		raw = b
	} else if isDefaultConfigDir(configDir) {
		out, err := exec.CommandContext(ctx, "security", "find-generic-password", "-s", oauthKeychainSource, "-w").Output()
		if err != nil {
			return ""
		}
		raw = out
	}
	var cred struct {
		OAuth struct {
			AccessToken string `json:"accessToken"`
			ExpiresAt   int64  `json:"expiresAt"` // unix ms
		} `json:"claudeAiOauth"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &cred) != nil {
		return ""
	}
	if cred.OAuth.ExpiresAt > 0 && time.Now().After(time.UnixMilli(cred.OAuth.ExpiresAt)) {
		return ""
	}
	return cred.OAuth.AccessToken
}

func (a *Agent) modelConfigDir() string {
	a.mu.RLock()
	dir := a.accountHome
	a.mu.RUnlock()
	if dir != "" {
		return dir
	}
	return claudeConfigHomeDir()
}

func cachedModelCatalog(key string) []core.ModelOption {
	if v, ok := modelCatalogCache.Load(key); ok {
		if e := v.(modelCatalogEntry); time.Now().Before(e.expiresAt) {
			return append([]core.ModelOption(nil), e.models...)
		}
	}
	return nil
}

func storeModelCatalog(key string, models []core.ModelOption) {
	modelCatalogCache.Store(key, modelCatalogEntry{models: append([]core.ModelOption(nil), models...), expiresAt: time.Now().Add(modelCatalogTTL)})
}
