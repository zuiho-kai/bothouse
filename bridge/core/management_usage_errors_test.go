package core

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHandleUsageErrorsReturnJSON(t *testing.T) {
	ledger := NewUsageLedger(t.TempDir(), nil)
	corruptLedger := NewUsageLedger(t.TempDir(), nil)
	if err := os.Mkdir(corruptLedger.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(corruptLedger.dir, "2020-01-01.json"), []byte("invalid JSON"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name   string
		query  string
		ledger *UsageLedger
		status int
		msg    string
	}{
		{"range_too_long", "?from=2020-01-01", ledger, http.StatusBadRequest, "date range must be at most one year"},
		{"invalid_from", "?from=abc", ledger, http.StatusBadRequest, "invalid from date"},
		{"invalid_to", "?to=abc", ledger, http.StatusBadRequest, "invalid to date"},
		{"ledger_unavailable", "", nil, http.StatusServiceUnavailable, "usage ledger unavailable"},
		{"ledger_read_error", "?from=2020-01-01&to=2020-01-01", corruptLedger, http.StatusInternalServerError, "cannot read usage ledger"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &ManagementServer{usageLedger: tc.ledger}
			req := httptest.NewRequest(http.MethodGet, "/api/v1/usage/daily"+tc.query, nil)
			rec := httptest.NewRecorder()
			m.handleUsage(rec, req)

			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d", rec.Code, tc.status)
			}
			if got := rec.Header().Get("Content-Type"); !strings.Contains(got, "application/json") {
				t.Fatalf("Content-Type = %q, want application/json (body: %q)", got, rec.Body.String())
			}
			var body struct {
				OK    *bool  `json:"ok"`
				Error string `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if body.OK == nil || *body.OK || body.Error != tc.msg {
				t.Fatalf("body = %s, want ok=false and error=%q", rec.Body, tc.msg)
			}
		})
	}
}
