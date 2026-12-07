package codex

import (
	"context"
	"crypto/sha256"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// codexModelsURL is the model catalog Codex itself refreshes models_cache.json
// from when logged in with ChatGPT. Tests point it at httptest servers.
var codexModelsURL = "https://chatgpt.com/backend-api/codex/models"

// codexModelsHTTPClient is swapped in tests; production uses a short timeout so
// /model list never hangs on the network.
var codexModelsHTTPClient = &http.Client{Timeout: 10 * time.Second}

// codexModelsClientVersion is sent as client_version. The endpoint hides
// models whose minimal_client_version is newer than this, and the installed
// CLI lags behind (0.163 hid gpt-6.2-sol, minimal 0.166, while the account
// already ran it). The bridge lists what the account offers, so ask with a
// version that never clips the catalog. The parameter is required.
const codexModelsClientVersion = "99.0.0"

const liveModelCatalogTTL = time.Minute

type liveModelCatalog struct {
	key       [sha256.Size]byte
	models    []core.ModelOption
	expiresAt time.Time
}

// fetchModelsFromChatGPT reads the live model catalog for the ChatGPT login in
// this agent's CODEX_HOME/auth.json. models_cache.json only refreshes when the
// CLI itself talks to ChatGPT, which a custom model_provider never does, so it
// goes stale. A successful result is reused for one minute.
func (a *Agent) fetchModelsFromChatGPT(ctx context.Context) []core.ModelOption {
	if ctx.Err() != nil {
		return nil
	}
	tokens, err := a.readOAuthTokens(os.ReadFile)
	if err != nil {
		return nil
	}
	home, _ := a.usageCodexHome()
	key := sha256.Sum256([]byte(codexModelsURL + "\x00" + home + "\x00" + tokens.AccountID + "\x00" + tokens.AccessToken))

	a.mu.RLock()
	cached := a.liveModels
	a.mu.RUnlock()
	if cached.key == key && time.Now().Before(cached.expiresAt) {
		return append([]core.ModelOption(nil), cached.models...)
	}

	q := url.Values{"client_version": {codexModelsClientVersion}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, codexModelsURL+"?"+q.Encode(), nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Authorization", "Bearer "+tokens.AccessToken)
	req.Header.Set("ChatGPT-Account-Id", tokens.AccountID)
	req.Header.Set("User-Agent", "codex-cli")

	resp, err := codexModelsHTTPClient.Do(req)
	if err != nil {
		slog.Warn("codex: live model catalog request failed", "error", err)
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		slog.Warn("codex: live model catalog returned non-200", "status", resp.StatusCode)
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil
	}
	models := parseCodexModelsJSON(body)
	if len(models) == 0 {
		slog.Warn("codex: live model catalog returned no listed models")
		return nil
	}

	a.mu.Lock()
	a.liveModels = liveModelCatalog{key: key, models: append([]core.ModelOption(nil), models...), expiresAt: time.Now().Add(liveModelCatalogTTL)}
	a.mu.Unlock()
	return models
}
