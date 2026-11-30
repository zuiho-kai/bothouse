package acp

import (
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

// backendErrorForRPC reads the provider failure an ACP server attaches to a JSON-RPC
// error's data. Grok Build answers a spent balance with -32603 "Internal error" and
// data {"message":"API error (status 402 Payment Required): Grok Build usage balance
// exhausted","http_status":402}; without this the chat only showed "Internal error"
// (#2145). Returns nil when the error carries no such detail.
func (s *acpSession) backendErrorForRPC(err error) *core.BackendUnavailableError {
	var rpcErr *rpcErrPayload
	if !errors.As(err, &rpcErr) || len(rpcErr.Data) == 0 {
		return nil
	}
	var data struct {
		Message    string `json:"message"`
		HTTPStatus int    `json:"http_status"`
	}
	if json.Unmarshal(rpcErr.Data, &data) != nil || strings.TrimSpace(data.Message) == "" {
		return nil
	}
	backend := &core.BackendUnavailableError{
		Provider:    s.providerName(),
		Kind:        core.BackendErrorInternal,
		Detail:      strings.TrimSpace(data.Message),
		UsedPercent: -1,
	}
	lower := strings.ToLower(data.Message)
	switch {
	case data.HTTPStatus == 402 || strings.Contains(lower, "balance exhausted") || strings.Contains(lower, "payment required"):
		backend.Kind = core.BackendErrorQuota
	case data.HTTPStatus == 401:
		backend.Kind = core.BackendErrorAuth
	}
	slog.Warn("acp: rpc error carries provider detail", "detail", backend.Detail, "http_status", data.HTTPStatus, "kind", backend.Kind)
	return backend
}

func (s *acpSession) providerName() string {
	if s.cmd != nil && s.cmd.Path != "" {
		return filepath.Base(s.cmd.Path)
	}
	return "agent"
}
