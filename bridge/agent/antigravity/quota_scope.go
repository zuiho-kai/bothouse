package antigravity

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

var _ core.SessionScopedUsageCapability = (*Agent)(nil)

// Source: the native quota decoder and recorded retrieveUserQuotaSummary
// fixtures in usage(_cloud)_test.go. Gemini Flash/Pro share a pool; Claude/GPT
// share another. Argon is separate only when the provider advertises it.
func quotaGroupForModel(model string, argon bool) string {
	model, _, _ = strings.Cut(strings.TrimSpace(model), "[")
	switch {
	case argon && strings.HasPrefix(model, "gemini-4-argon"):
		return "gemini-argon-"
	case strings.HasPrefix(model, "gemini-"):
		return "gemini-"
	case isThirdPartyModel(model):
		return "3p-"
	default:
		return ""
	}
}

// UsageScopedToSession implements core.SessionScopedUsageCapability. A running
// session holds its own transport (native stream listener or the classic cloud
// token) and reports that account/model, so a footer read after a queued
// provider switch still describes the session's creation scope.
func (a *Agent) UsageScopedToSession() bool { return true }

func (a *Agent) QuotaScope(model string) (string, string) {
	model = a.usageModel(model)
	a.mu.RLock()
	q := a.quota
	a.mu.RUnlock()
	argon := false
	if q != nil {
		q.mu.Lock()
		if q.cached != nil {
			for _, group := range q.cached.QuotaGroups {
				argon = argon || group == "gemini-argon-"
			}
		}
		q.mu.Unlock()
	}
	a.cloudQuota.mu.Lock()
	home := a.cloudQuota.homeDir
	if r := a.cloudQuota.report; r != nil {
		for _, b := range r.Buckets {
			argon = argon || b.QuotaGroup == "gemini-argon-"
		}
	}
	a.cloudQuota.mu.Unlock()
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	account := cloudQuotaAccount(home)
	return account, quotaGroupForModel(model, argon)
}

func cloudQuotaAccount(home string) string {
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	// Same lookup as the quota fetch (usage_cloud.go readQuotaToken): the
	// attribution key must come from the credential the fetch would use.
	raw, _ := readQuotaToken(home)
	return quotaTokenAccount(raw, dir)
}

func quotaTokenAccount(raw []byte, fallback string) string {
	// Stable OAuth subject, not the rotating access token. This is only an
	// identity hint for local quota attribution, never authentication.
	if len(raw) > 0 {
		var token struct {
			IDToken      string `json:"id_token"`
			IDTokenEmail string `json:"id_token_email"`
			Token        struct {
				RefreshToken string `json:"refresh_token"`
			} `json:"token"`
		}
		if json.Unmarshal(raw, &token) == nil {
			parts := strings.Split(token.IDToken, ".")
			if len(parts) == 3 {
				payload, err := base64.RawURLEncoding.DecodeString(parts[1])
				var claims struct {
					Subject string `json:"sub"`
				}
				if err == nil && json.Unmarshal(payload, &claims) == nil && claims.Subject != "" {
					return claims.Subject
				}
			}
			// agy 1.5.x file credentials often carry only the account email, not
			// the full id_token. Hash it: the identity must be stable across the
			// hourly access-token refresh without putting the address into reports.
			if email := strings.ToLower(strings.TrimSpace(token.IDTokenEmail)); email != "" {
				return fmt.Sprintf("email:%x", sha256.Sum256([]byte(email)))
			}
			// A refresh token normally survives access-token refreshes. It is still
			// only an identity key here; the secret itself is neither logged nor stored.
			if token.Token.RefreshToken != "" {
				return fmt.Sprintf("refresh:%x", sha256.Sum256([]byte(token.Token.RefreshToken)))
			}
		}
		// Without a stable identifier, hide old data on any credential change rather
		// than treating every account in one directory as the same account.
		return fmt.Sprintf("credential:%x", sha256.Sum256(raw))
	}
	return fallback
}

// quotaTokenFileIdentity is the credential identity a file-backed agy process
// will use, or "" when no readable file credential exists.
func quotaTokenFileIdentity(home string) string {
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	raw, err := readQuotaToken(home)
	if err != nil {
		return ""
	}
	return quotaTokenAccount(raw, "")
}
