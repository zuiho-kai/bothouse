package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

func TestAccountBalanceCanonicalPathRedirect(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("account credentials followed a cross-origin redirect")
	}))
	defer other.Close()
	for _, sameOrigin := range []bool{true, false} {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/usage/token":
				target := other.URL
				if sameOrigin {
					target = "/api/usage/token/"
				}
				http.Redirect(w, r, target, http.StatusMovedPermanently)
			case "/api/usage/token/":
				if r.Header.Get("Authorization") != "Bearer fixture-key" {
					t.Error("canonical path lost authentication")
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": true, "data": map[string]any{"user_quota": map[string]any{"total_available": 100}}})
			case "/api/status":
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"quota_per_unit": 100}})
			}
		}))
		e := &Engine{agent: &balanceTestAgent{provider: &ProviderConfig{APIKey: "fixture-key", BaseURL: upstream.URL}}}
		q := accountBalance(context.Background(), e)
		upstream.Close()
		if sameOrigin && (q.Balance == nil || q.Balance.Amount != 1) {
			t.Fatal("same-origin canonical redirect hid the account balance")
		}
		if !sameOrigin && q.Balance != nil {
			t.Fatal("cross-origin redirect was accepted")
		}
	}
}

func TestAccountBalanceIgnoresUnboundAccountReader(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/user/self":
			t.Error("queried an account without proving ownership of the active key")
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"quota": 9999}})
		case "/api/usage/token":
			data := map[string]any{"total_available": 999999}
			switch r.Header.Get("Authorization") {
			case "Bearer first":
				data["user_quota"] = map[string]any{"total_available": 100}
			case "Bearer second":
				data["user_quota"] = map[string]any{"total_available": 0}
			case "Bearer unknown":
			default:
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": true, "data": data})
		case "/api/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"quota_per_unit": 100}})
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "account-token")
	if err := os.WriteFile(tokenFile, []byte("other-account-token"), 0600); err != nil {
		t.Fatal(err)
	}
	conf, _ := json.Marshal(map[string]relayBalanceConf{"fixture": {BaseURL: upstream.URL, TokenFile: tokenFile, UserID: "42"}})
	if err := os.WriteFile(filepath.Join(dir, relayBalanceFile), conf, 0600); err != nil {
		t.Fatal(err)
	}
	a := &balanceTestAgent{provider: &ProviderConfig{BaseURL: upstream.URL + "/v1"}}
	e := &Engine{name: "fixture", agent: a, dataDir: dir}
	for _, tc := range []struct {
		key    string
		amount *float64
	}{
		{"first", balanceAmount(1)}, {"second", balanceAmount(0)}, {"unknown", nil}, {"", nil},
	} {
		a.provider.APIKey = tc.key
		q := accountBalance(context.Background(), e)
		if tc.amount == nil {
			if q.Balance != nil {
				t.Errorf("key %q displayed an unproven account balance", tc.key)
			}
		} else if q.Balance == nil || q.Balance.Amount != *tc.amount || q.Balance.Currency != "USD" {
			t.Errorf("key %q did not display its own account balance: %+v", tc.key, q.Balance)
		}
	}
}

func TestAccountBalanceDiscardsResultAfterCredentialSwitch(t *testing.T) {
	for _, change := range []string{"key", "key-in-place", "upstream", "subscription"} {
		t.Run(change, func(t *testing.T) {
			a := &balanceTestAgent{}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/usage/token":
					if r.Header.Get("Authorization") != "Bearer first" {
						t.Error("request did not use captured credentials")
					}
					switch change {
					case "key":
						a.provider = &ProviderConfig{APIKey: "second", BaseURL: a.provider.BaseURL}
					case "key-in-place":
						a.provider.APIKey = "second"
					case "upstream":
						a.provider = &ProviderConfig{APIKey: "first", BaseURL: "https://other.example/v1"}
					case "subscription":
						a.provider = nil
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"code": true, "data": map[string]any{"user_quota": map[string]any{"total_available": 100}}})
				case "/api/status":
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"quota_per_unit": 100}})
				}
			}))
			defer upstream.Close()
			a.provider = &ProviderConfig{APIKey: "first", BaseURL: upstream.URL + "/v1"}
			q := accountBalance(context.Background(), &Engine{agent: a})
			if q != nil && q.Balance != nil {
				t.Fatal("previous account balance survived a credential switch")
			}
		})
	}
}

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
	if q := accountBalance(context.Background(), e); q.Balance == nil || q.Balance.Amount != 1 {
		t.Fatal(q)
	}
	a.provider.APIKey = "second"
	if q := accountBalance(context.Background(), e); q.Balance == nil || q.Balance.Amount != 0 {
		t.Fatal(q)
	}
	a.provider.APIKey = "unavailable"
	if q := accountBalance(context.Background(), e); q.Balance != nil {
		t.Fatal(q)
	}
	a.provider = nil
	if q := accountBalance(context.Background(), e); q != nil {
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
