package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type balanceTestAgent struct {
	stubAgent
	provider *ProviderConfig
}

func (a *balanceTestAgent) BalanceProvider() *ProviderConfig { return a.provider }

func TestAccountBalance(t *testing.T) {
	for _, tc := range []struct {
		name       string
		account    any
		conversion float64
		success    bool
		amount     *float64
	}{
		{"positive", float64(1234), 100, true, balanceAmount(12.34)},
		{"zero", float64(0), 100, true, balanceAmount(0)},
		{"token-limit-only", nil, 100, true, nil},
		{"missing-conversion", float64(1234), 0, true, nil},
		{"provider-error", float64(1234), 100, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				switch r.URL.Path {
				case "/api/usage/token":
					if r.Header.Get("Authorization") != "Bearer fixture-key" {
						t.Error("wrong saved key")
					}
					data := map[string]any{"total_available": 999999}
					if tc.account != nil {
						data["user_quota"] = map[string]any{"total_available": tc.account}
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"code": tc.success, "data": data})
				case "/api/status":
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"quota_per_unit": tc.conversion}})
				default:
					t.Errorf("unexpected endpoint %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer upstream.Close()
			agent := &balanceTestAgent{provider: &ProviderConfig{APIKey: "fixture-key", BaseURL: upstream.URL + "/v1"}}
			e := NewEngine("fixture", agent, nil, "", LangEnglish)
			t.Cleanup(func() { _ = e.Stop() })
			m := NewManagementServer(0, "test-token", nil)
			m.RegisterEngine("fixture", e)
			if q := m.bridgeRoles(context.Background())[0].Quota; q == nil || q.Kind != "api" || requests != 0 {
				t.Fatalf("roles must identify API without upstream requests: %+v requests=%d", q, requests)
			}
			handler := m.buildHandler(http.NewServeMux())
			req := httptest.NewRequest(http.MethodGet, "/api/v1/roles/fixture/balance", nil)
			req.Header.Set("Authorization", "Bearer test-token")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			var body struct{ Data struct{ Quota *RoleQuota } }
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			q := body.Data.Quota
			if w.Code != http.StatusOK || q == nil || q.Kind != "api" {
				t.Fatalf("balance response = %s", w.Body)
			}
			if tc.amount == nil {
				if q.Balance != nil {
					t.Fatalf("unavailable account must be unknown: %+v", q)
				}
			} else if q.Balance == nil || q.Balance.Amount != *tc.amount || q.Balance.Currency != "USD" {
				t.Fatalf("wrong balance %+v", q.Balance)
			}
		})
	}
}
func balanceAmount(n float64) *float64 { return &n }

func TestAccountBalanceKeySwitchAndUnavailable(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/status" {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"quota_per_unit": 100}})
			return
		}
		var amount float64
		switch r.Header.Get("Authorization") {
		case "Bearer first":
			amount = 100
		case "Bearer second":
			amount = 0
		default:
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": true, "data": map[string]any{"user_quota": map[string]any{"total_available": amount}}})
	}))
	defer upstream.Close()
	a := &balanceTestAgent{provider: &ProviderConfig{APIKey: "first", BaseURL: upstream.URL}}
	e := &Engine{agent: a}
	if q := e.accountBalance(context.Background()); q.Balance == nil || q.Balance.Amount != 1 {
		t.Fatal(q)
	}
	a.provider.APIKey = "second"
	if q := e.accountBalance(context.Background()); q.Balance == nil || q.Balance.Amount != 0 {
		t.Fatal(q)
	}
	a.provider.APIKey = "unavailable"
	if q := e.accountBalance(context.Background()); q.Balance != nil {
		t.Fatal(q)
	}
	a.provider = nil
	if q := e.accountBalance(context.Background()); q != nil {
		t.Fatal("subscription must keep quota path")
	}
}

type balanceTransport func(*http.Request) (*http.Response, error)

func (f balanceTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAccountBalanceDeepSeek(t *testing.T) {
	for _, value := range []string{"12.34", "0", "NaN"} {
		client := &http.Client{Transport: balanceTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != "https://api.deepseek.com/user/balance" || r.Header.Get("Authorization") != "Bearer fixture" {
				t.Fatal("wrong account request")
			}
			body, _ := json.Marshal(map[string]any{"balance_infos": []any{map[string]any{"currency": "CNY", "total_balance": value}}})
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
		})}
		quota := fetchAccountBalance(context.Background(), &ProviderConfig{BaseURL: "https://api.deepseek.com/v1", APIKey: "fixture"}, client)
		if value == "NaN" {
			if quota.Balance != nil {
				t.Fatal("invalid balance accepted")
			}
			continue
		}
		if quota.Balance == nil || quota.Balance.Currency != "CNY" || (value == "0" && quota.Balance.Amount != 0) || (value == "12.34" && quota.Balance.Amount != 12.34) {
			t.Fatal("balance lost")
		}
	}
}
