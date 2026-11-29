package antigravity

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func writeQuotaAccount(t *testing.T, home, account string) {
	t.Helper()
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(filepath.Join(dir, "cache"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cache", "default_project_id.txt"), []byte("fixture-project"), 0600); err != nil {
		t.Fatal(err)
	}
	claims, _ := json.Marshal(map[string]string{"sub": account})
	token, _ := json.Marshal(map[string]any{"id_token": "x." + base64.RawURLEncoding.EncodeToString(claims) + ".y", "token": map[string]string{"access_token": account, "expiry": time.Now().Add(time.Hour).Format(time.RFC3339Nano)}})
	if err := os.WriteFile(filepath.Join(dir, "antigravity-oauth-token"), token, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestClassicQuota_CacheAndSessionAccountIsolation(t *testing.T) {
	home := t.TempDir()
	writeQuotaAccount(t, home, "account-a")
	a := &Agent{cmd: "unused", model: "gemini-fixture", activeIdx: -1}
	a.cloudQuota.homeDir = home
	a.cloudQuota.inflight = make(chan struct{}) // Hold refresh: this test performs no network I/O.
	a.cloudQuota.report = &core.UsageReport{AccountID: "account-a", ObservedAt: time.Now(), Buckets: []core.UsageBucket{{Windows: []core.UsageWindow{{UsedPercent: 100}}}}}
	a.cloudQuota.cacheModel = a.model
	session, err := a.StartSession(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	cached := session.(core.CachedUsageReporter)
	if cached.CachedUsage() == nil {
		t.Fatal("account A lost its own cache")
	}
	a.model = "claude-fixture"
	if cached.CachedUsage() == nil {
		t.Fatal("session quota model followed a later agent model switch")
	}
	a.model = "gemini-fixture"
	writeQuotaAccount(t, home, "account-b")
	if got := a.CachedUsage(); got != nil {
		t.Fatalf("account B inherited account A report: %+v", got)
	}
	a.cloudQuota.report = &core.UsageReport{AccountID: "account-b", ObservedAt: time.Now()}
	if got := cached.CachedUsage(); got != nil {
		t.Fatal("old account A session read account B cache")
	}
}

func TestClassicQuota_TokenCacheFollowsAccount(t *testing.T) {
	home := t.TempDir()
	writeQuotaAccount(t, home, "account-a")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		want := "Bearer account-a"
		if calls.Add(1) == 2 {
			want = "Bearer account-b"
		}
		if r.Header.Get("Authorization") != want {
			t.Error("request used another account's fixture credential")
		}
		_, _ = io.WriteString(w, sampleQuotaSummary)
	}))
	defer srv.Close()
	q := &quotaState{homeDir: home, quotaURL: srv.URL}
	if _, err := q.fetch(context.Background(), "unused", "gemini-fixture"); err != nil {
		t.Fatal(err)
	}
	writeQuotaAccount(t, home, "account-b")
	report, err := q.fetch(context.Background(), "unused", "gemini-fixture")
	if err != nil {
		t.Fatal(err)
	}
	if q.token != "account-b" {
		t.Error("account B quota request reused account A access token")
	}
	if report.AccountID != "account-b" {
		t.Fatal("report did not retain the account that supplied its credential")
	}
}

func TestClassicQuota_AccountChangesDuringFetch(t *testing.T) {
	home := t.TempDir()
	writeQuotaAccount(t, home, "account-a")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer account-a" {
			t.Error("unexpected source credential")
		}
		writeQuotaAccount(t, home, "account-b")
		_, _ = io.WriteString(w, sampleQuotaSummary)
	}))
	defer srv.Close()
	q := &quotaState{homeDir: home, quotaURL: srv.URL}
	report, err := q.fetch(context.Background(), "unused", "gemini-fixture")
	if err != nil {
		t.Fatal(err)
	}
	if report.AccountID != "account-a" {
		t.Fatal("inflight response was relabeled with the replacement credential")
	}
}

func TestClassicQuota_MissingSubjectStillSeparatesCredentials(t *testing.T) {
	a := quotaTokenAccount([]byte(`{"token":{"access_token":"fixture-a"}}`), "same-directory")
	b := quotaTokenAccount([]byte(`{"token":{"access_token":"fixture-b"}}`), "same-directory")
	if a == b {
		t.Fatal("credentials without an OAuth subject shared one account identity")
	}
}

func TestQuotaTokenAccountStableAcrossAccessTokenRefresh(t *testing.T) {
	before := []byte(`{"id_token_email":"Person@Example.com","token":{"access_token":"access-a","refresh_token":"refresh-a","expiry":"2026-11-30T05:00:00Z"}}`)
	after := []byte(`{"id_token_email":"person@example.com","token":{"access_token":"access-b","refresh_token":"refresh-a","expiry":"2026-11-30T06:00:00Z"}}`)
	if quotaTokenAccount(before, "") != quotaTokenAccount(after, "") {
		t.Fatal("ordinary access-token refresh changed the account identity")
	}
	other := []byte(`{"id_token_email":"other@example.com","token":{"access_token":"access-b","refresh_token":"refresh-a"}}`)
	if quotaTokenAccount(before, "") == quotaTokenAccount(other, "") {
		t.Fatal("different login emails shared one account identity")
	}
	refreshA := []byte(`{"token":{"access_token":"access-a","refresh_token":"refresh-a"}}`)
	refreshA2 := []byte(`{"token":{"access_token":"access-b","refresh_token":"refresh-a"}}`)
	refreshB := []byte(`{"token":{"access_token":"access-b","refresh_token":"refresh-b"}}`)
	if quotaTokenAccount(refreshA, "") != quotaTokenAccount(refreshA2, "") {
		t.Fatal("same refresh token changed identity across access-token refresh")
	}
	if quotaTokenAccount(refreshA, "") == quotaTokenAccount(refreshB, "") {
		t.Fatal("different refresh tokens shared one account identity")
	}
}
