package core

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLivestreamModelSettings(t *testing.T) {
	m := NewManagementServer(0, "fixture", nil)
	saves := 0
	m.SetLivestreamModels(LivestreamModelActions{
		Catalog: func(context.Context, int) ([]string, error) { return nil, errors.New("private details") },
		Test: func(_ context.Context, name string, port int) (string, error) {
			if name != "manual" || port != 8080 {
				t.Error("sample parameters changed")
			}
			return "Sample", nil
		},
		Save: func(project, kind, id, name string, port int) error {
			saves++
			if project != "host" || kind != "twitch_channel" || id != "42" || name != "manual" || port != 8080 {
				t.Error("incorrect room or settings")
			}
			return nil
		},
	})
	handler := m.buildHandler(http.NewServeMux())
	call := func(body string, auth bool, status int, contains string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/livestreams/model", strings.NewReader(body))
		if auth {
			req.Header.Set("Authorization", "Bearer fixture")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != status || !strings.Contains(rec.Body.String(), contains) || strings.Contains(rec.Body.String(), "private details") {
			t.Fatalf("%d %s", rec.Code, rec.Body.String())
		}
	}
	call(`{"action":"catalog","port":11434}`, false, 401, "")
	call(`{"action":"catalog","port":11434}`, true, 502, "")
	for _, body := range []string{
		`{"action":"catalog","port":0}`,
		`{"action":"save","port":65536,"model":"x"}`,
		`{"action":"test","port":11434,"model":"  "}`,
		`{"action":"test","port":11434,"model":"x:cloud"}`,
		`{"action":"save","port":11434,"model":"${secret:fixture}","project":"host","kind":"twitch_channel","id":"42"}`,
		`{"action":"test","port":11434,"model":"https://example.invalid"}`,
		`{"action":"save","port":11434,"model":"x"}`,
	} {
		call(body, true, 400, "")
	}
	call(`{"action":"test","port":8080,"model":"manual"}`, true, 200, "Sample")
	if saves != 0 {
		t.Fatal("probe modified settings")
	}
	call(`{"action":"save","project":"host","kind":"twitch_channel","id":"42","port":8080,"model":" manual "}`, true, 200, "restart_required")
	if saves != 1 {
		t.Fatal("expected exactly one write")
	}
}
