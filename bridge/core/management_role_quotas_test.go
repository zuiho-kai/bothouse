package core

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/chenhg5/cc-connect/tests/testutil"
)

func TestRoleQuotaSnapshotBatchesMembersAndDeduplicatesRole(t *testing.T) {
	testutil.SetHome(t, t.TempDir())
	var memberCalls, balanceCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Collab-Local") != "local-secret" || r.URL.Path != "/collab/api/panel/member-quotas" {
			t.Errorf("invalid Channels request: %s", r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		memberCalls.Add(1)
		ids := r.URL.Query()["member"]
		slices.Sort(ids)
		if !slices.Equal(ids, []string{"empty", "helper"}) {
			t.Errorf("batched member IDs = %v", ids)
		}
		_, _ = io.WriteString(w, `{"quotas":{"helper":{"windows":[{"name":"weekly","remaining_percent":76}]},"empty":null}}`)
	}))
	defer upstream.Close()
	writeDSHLocalOwner(t, upstream.URL, "local-secret", os.Getpid())

	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/usage/token":
			balanceCalls.Add(1)
			_, _ = io.WriteString(w, `{"code":true,"data":{"user_quota":{"total_available":425}}}`)
		case "/api/status":
			_, _ = io.WriteString(w, `{"success":true,"data":{"quota_per_unit":100}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()
	agent := &balanceTestAgent{provider: &ProviderConfig{APIKey: "fixture-key", BaseURL: provider.URL + "/v1"}}
	engine := NewEngine("relay", agent, nil, "", LangEnglish)
	t.Cleanup(func() { _ = engine.Stop() })
	panel := NewManagementServer(0, "panel-secret", nil)
	panel.RegisterEngine("relay", engine)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/roles/quotas?role=relay&role=relay&member=helper&member=empty&member=helper", nil)
	req.Header.Set("Authorization", "Bearer panel-secret")
	rec := httptest.NewRecorder()
	panel.buildHandler(http.NewServeMux()).ServeHTTP(rec, req)

	var body struct {
		Data struct {
			Roles   map[string]roleQuotaResult
			Members map[string]roleQuotaResult
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("HTTP %d: %s (%v)", rec.Code, rec.Body.String(), err)
	}
	if memberCalls.Load() != 1 || balanceCalls.Load() != 1 {
		t.Fatalf("quota requests = %d to Channels and %d to provider, want 1 each", memberCalls.Load(), balanceCalls.Load())
	}
	relay := body.Data.Roles["relay"].Quota
	helper := body.Data.Members["helper"].Quota
	empty, ok := body.Data.Members["empty"]
	if relay == nil || relay.Balance == nil || relay.Balance.Amount != 4.25 ||
		helper == nil || len(helper.Windows) != 1 || helper.Windows[0].RemainingPercent != 76 ||
		!ok || empty.Quota != nil || empty.Failed {
		t.Fatalf("incorrect quotas: %s", rec.Body.String())
	}
}

func TestRoleQuotaSnapshotSupportsOlderChannels(t *testing.T) {
	testutil.SetHome(t, t.TempDir())
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/collab/api/members/legacy/quota" {
			_, _ = io.WriteString(w, `{"quota":{"kind":"api","balance":{"amount":0,"currency":"USD"}}}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer upstream.Close()
	writeDSHLocalOwner(t, upstream.URL, "local-secret", os.Getpid())
	panel := NewManagementServer(0, "", nil)
	got := panel.dshMemberQuotas(t.Context(), []string{"legacy", "missing"})
	legacy := got["legacy"]
	if legacy.Failed || legacy.Quota == nil || legacy.Quota.Balance == nil || legacy.Quota.Balance.Amount != 0 {
		t.Fatalf("legacy member: %+v", legacy)
	}
	if missing := got["missing"]; !missing.Failed || missing.Quota != nil {
		t.Fatalf("missing member: %+v", missing)
	}
}
