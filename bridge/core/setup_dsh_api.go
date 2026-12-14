package core

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// DSHAPIRequest is the body of POST /setup/dsh/api: the channel page's 「接 API」 form for a DSH CLI that has no
// login. Same shape as cc-switch's provider (base_url + api key) and Codex's model_providers entry:
// Mode "official" = DeepSeek's own API (key only), "relay" = a relay (its Anthropic endpoint + key).
type DSHAPIRequest struct {
	Mode    string `json:"mode"`
	APIKey  string `json:"api_key"`
	BaseURL string `json:"base_url,omitempty"`
}

// DSHAPIResult says what was written, never the key.
type DSHAPIResult struct {
	Mode    string `json:"mode"`
	BaseURL string `json:"base_url,omitempty"`
	Login   string `json:"login"`
}

// ConfigureDSHAPI points the user's own DSH home at an API. A DSH CLI member of a channel runs the user's dsh with
// the user's DSH_HOME (bridge/agent/dsh/dsh.go), and dshLogin reads that home, so the key goes where ConfigureDSH
// puts it ($DSH_HOME/.credentials.yaml refs.DEEPSEEK_API_KEY, llm-deepseek's default apiKeyEnv) and a relay's
// address goes to llm-deepseek's baseURL in the acp profile's overlay (the layer dshHomeLayers ranks highest, the
// profile the member starts with). llm-deepseek's own model catalog stays: no model name is asked for.
func ConfigureDSHAPI(req DSHAPIRequest) (DSHAPIResult, error) {
	res := DSHAPIResult{Mode: req.Mode}
	key := strings.TrimSpace(req.APIKey)
	if key == "" {
		return res, fmt.Errorf("API Key 不能为空")
	}
	if strings.ContainsAny(key, "\r\n") {
		return res, fmt.Errorf("API Key 不能有换行")
	}
	var base any // nil: back to DeepSeek's own endpoint
	switch req.Mode {
	case "official":
	case "relay":
		b := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
		u, err := url.Parse(b)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return res, fmt.Errorf("中转站地址要写成 https://… 的 Anthropic 接口根地址（不带账号密码和问号）")
		}
		base, res.BaseURL = b, b
	default:
		return res, fmt.Errorf("mode must be official or relay")
	}
	home := DSHHome("")
	if err := os.MkdirAll(home, 0o700); err != nil {
		return res, err
	}
	if err := writeDSHCredential(filepath.Join(home, ".credentials.yaml"), dshDefaultKeyEnv, key); err != nil {
		return res, fmt.Errorf("save key: %w", err)
	}
	// a later layer's config replaces the entry's whole config (dshAttachmentPatch), so the key variable is named here
	// too: an older layer's apiKeyEnv (say RELAY_API_KEY) would otherwise not find the key just saved.
	patch := filepath.Join(home, "profiles", "acp", "cordis.patch.yml")
	for _, kv := range []struct {
		k string
		v any
	}{{"apiKeyEnv", dshDefaultKeyEnv}, {"baseURL", base}} {
		if err := setDSHPatchConfig(patch, "llm-deepseek", kv.k, kv.v); err != nil {
			return res, fmt.Errorf("profile patch: %w", err)
		}
	}
	userHome, _ := os.UserHomeDir()
	res.Login = dshLogin(userHome)
	return res, nil
}
