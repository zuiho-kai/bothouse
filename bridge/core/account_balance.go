package core

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// APIBalanceProvider resolves the configured API credentials. A nil result
// keeps the subscription quota path; credentials never leave the server.
type APIBalanceProvider interface {
	BalanceProvider() *ProviderConfig
}

type AccountBalance struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
}

func apiBalanceProvider(agent Agent) *ProviderConfig {
	if p, ok := agent.(APIBalanceProvider); ok {
		return p.BalanceProvider()
	}
	if p, ok := agent.(ProviderSwitcher); ok {
		if active := p.GetActiveProvider(); active != nil && (active.APIKey != "" || active.BaseURL != "") {
			return active
		}
	}
	return nil
}

func (e *Engine) accountBalance(ctx context.Context) *RoleQuota {
	provider := apiBalanceProvider(e.agent)
	if provider == nil {
		return nil
	}
	client := &http.Client{Timeout: relayTimeoutBalance, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		// Source: net/http's default redirect limit. Keep credentials on the
		// original origin while allowing the provider's canonical-path redirect.
		if len(via) >= 10 || req.URL.Scheme != via[0].URL.Scheme || req.URL.Host != via[0].URL.Host {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	guard := &relayBalanceGuard{dataDir: e.dataDir, client: client}
	conf, configured := guard.confs()[e.name]
	// A saved account reader belongs to this project and upstream. Do not
	// carry its balance to another upstream after a provider switch.
	root := strings.TrimSuffix(strings.TrimRight(provider.BaseURL, "/"), "/v1")
	if configured && root != "" && strings.TrimRight(conf.BaseURL, "/") == root {
		quota := &RoleQuota{Kind: "api"}
		if amount, err := guard.fetch(ctx, conf); err == nil {
			quota.Balance = &AccountBalance{Amount: amount, Currency: "USD"}
		}
		return quota
	}
	return fetchAccountBalance(ctx, provider, client)
}

func fetchAccountBalance(ctx context.Context, provider *ProviderConfig, client *http.Client) *RoleQuota {
	quota := &RoleQuota{Kind: "api"}
	// Source: https://api-docs.deepseek.com/api/get-user-balance — the
	// account endpoint explicitly supplies total_balance and currency.
	base, err := url.Parse(provider.BaseURL)
	if err != nil || base.Host == "" || (base.Scheme != "https" && base.Scheme != "http") || provider.APIKey == "" {
		return quota
	}
	if base.Host != "api.deepseek.com" {
		// Source: new-api controller/token.go GetTokenUsage exposes user_quota
		// only when allowed. Top-level total_available is the TOKEN limit.
		g := &relayBalanceGuard{client: client}
		root := strings.TrimSuffix(strings.TrimRight(provider.BaseURL, "/"), "/v1")
		var usage struct {
			Code bool `json:"code"`
			Data struct {
				User *struct {
					Available *float64 `json:"total_available"`
				} `json:"user_quota"`
			} `json:"data"`
		}
		if g.getJSON(ctx, root+"/api/usage/token", provider.APIKey, "", &usage) != nil || !usage.Code || usage.Data.User == nil || usage.Data.User.Available == nil {
			return quota
		}
		var status struct {
			Success bool `json:"success"`
			Data    struct {
				PerUnit float64 `json:"quota_per_unit"`
			} `json:"data"`
		}
		if g.getJSON(ctx, root+"/api/status", "", "", &status) != nil || !status.Success || status.Data.PerUnit <= 0 {
			return quota
		}
		// new-api common.QuotaPerUnit defines quota units per USD, independent
		// of the site's CNY/TOKENS presentation setting.
		quota.Balance = &AccountBalance{Amount: *usage.Data.User.Available / status.Data.PerUnit, Currency: "USD"}
		return quota
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.deepseek.com/user/balance", nil)
	if err != nil {
		return quota
	}
	req.Header.Set("Authorization", "Bearer "+provider.APIKey)
	resp, err := client.Do(req)
	if err != nil {
		return quota
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return quota
	}
	var body struct {
		Balances []struct {
			Currency string `json:"currency"`
			Total    string `json:"total_balance"`
		} `json:"balance_infos"`
	}
	if json.NewDecoder(resp.Body).Decode(&body) != nil || len(body.Balances) != 1 {
		return quota
	}
	value := body.Balances[0]
	amount, err := strconv.ParseFloat(value.Total, 64)
	if err == nil && !math.IsNaN(amount) && !math.IsInf(amount, 0) && (value.Currency == "USD" || value.Currency == "CNY") {
		quota.Balance = &AccountBalance{Amount: amount, Currency: value.Currency}
	}
	return quota
}
