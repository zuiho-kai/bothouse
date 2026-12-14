package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	status, raw, err := a.postResponses(ctx, model, 16)
	if err != nil || status < 400 {
		return false, ""
	}
	detail := raw
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(raw), &e) == nil && e.Error.Message != "" {
		detail = e.Error.Message
	}
	if !core.IsModelNotFoundError(raw) {
		return false, ""
	}
	if r := []rune(detail); len(r) > 300 {
		detail = string(r[:300]) + "…"
	}
	return true, detail
}

var _ core.UpstreamPinger = (*Agent)(nil)

// PingUpstream sends one request with a one-word input to the same upstream ProbeModel uses.
// maxOutput sets what a prepaid relay pre-deducts for it; the reply itself is a few tokens.
func (a *Agent) PingUpstream(ctx context.Context, model string, maxOutput int) (int, string, error) {
	return a.postResponses(ctx, model, maxOutput)
}

// postResponses posts {"input":"hi"} to <base>/v1/responses and returns the status and up to
// 8 KiB of the body.
func (a *Agent) postResponses(ctx context.Context, model string, maxOutput int) (int, string, error) {
	pc := a.BalanceProvider()
	if pc == nil || strings.TrimSpace(pc.BaseURL) == "" {
		return 0, "", errors.New("codex: no upstream base URL")
	}
	base := strings.TrimRight(strings.TrimSpace(pc.BaseURL), "/")
	if !strings.HasSuffix(base, "/v1") {
		base += "/v1"
	}
	req := map[string]any{"input": "hi", "max_output_tokens": maxOutput, "stream": false}
	if model != "" {
		req["model"] = model
	}
	body, _ := json.Marshal(req)
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/responses", bytes.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	hreq.Header.Set("Content-Type", "application/json")
	if pc.APIKey != "" {
		hreq.Header.Set("Authorization", "Bearer "+pc.APIKey)
	}
	resp, err := http.DefaultClient.Do(hreq)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	return resp.StatusCode, string(raw), nil
}
