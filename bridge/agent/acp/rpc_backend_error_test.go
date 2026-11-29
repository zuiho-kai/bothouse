package acp

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

// #2145: Grok Build reports a spent balance as -32603 with the real reason in data.
func TestRPCErrorDataBecomesQuotaError(t *testing.T) {
	line := `{"code":-32603,"message":"Internal error","data":{"message":"API error (status 402 Payment Required): Grok Build usage balance exhausted","http_status":402}}`
	var payload rpcErrPayload
	if err := json.Unmarshal([]byte(line), &payload); err != nil {
		t.Fatal(err)
	}
	s := &acpSession{}
	got := s.backendErrorForRPC(&payload)
	if got == nil || got.Kind != core.BackendErrorQuota {
		t.Fatalf("got %+v, want quota", got)
	}
	var backend *core.BackendUnavailableError
	if !errors.As(error(got), &backend) {
		t.Fatal("not a BackendUnavailableError")
	}
	plain := &rpcErrPayload{Code: -32603, Message: "Internal error"}
	if s.backendErrorForRPC(plain) != nil {
		t.Fatal("error without data must stay as is")
	}
}
