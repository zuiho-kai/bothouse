package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

var _ core.ModelProber = (*Agent)(nil)

// ProbeModel asks the agent's upstream (BalanceProvider: the bridge provider, or the
// model_provider in CODEX_HOME/config.toml, e.g. CC Switch at 127.0.0.1:15721/v1) for one
// tiny response with model. Only a "no such model" answer counts; a 400 for the probe's
// shape, auth trouble or a timeout all mean "can't tell", and the switch goes ahead.
func (a *Agent) ProbeModel(ctx context.Context, model string) (bool, string) {
	pc := a.BalanceProvider()
	if pc == nil || strings.TrimSpace(pc.BaseURL) == "" {
		return false, ""
	}
	base := strings.TrimRight(strings.TrimSpace(pc.BaseURL), "/")
	if !strings.HasSuffix(base, "/v1") {
		base += "/v1"
	}
	body, _ := json.Marshal(map[string]any{"model": model, "input": "hi", "max_output_tokens": 16, "stream": false})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/responses", bytes.NewReader(body))
	if err != nil {
		return false, ""
	}
	req.Header.Set("Content-Type", "application/json")
	if pc.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+pc.APIKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, ""
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	if resp.StatusCode < 400 {
		return false, ""
	}
	detail := string(raw)
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &e) == nil && e.Error.Message != "" {
		detail = e.Error.Message
	}
	if !core.IsModelNotFoundError(string(raw)) {
		return false, ""
	}
	if r := []rune(detail); len(r) > 300 {
		detail = string(r[:300]) + "…"
	}
	return true, detail
}
