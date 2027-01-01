package core

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Exercise the actual management handler and the local CLI's timer endpoint.
// Do not start a bot or fire timers in this permissions and persistence check.
func TestTimerRoutesApplyOnlyToNewIndependentPrompts(t *testing.T) {
	dir := t.TempDir()
	setup := func(token string) (*APIServer, http.Handler) {
		store, err := NewTimerStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		ts := NewTimerScheduler(store)
		t.Cleanup(ts.Stop)
		m := NewManagementServer(0, token, nil)
		m.SetTimerScheduler(ts)
		for _, role := range []string{"original", "worker"} {
			e := NewEngine(role, &stubModelModeAgent{model: "selected"}, nil, "", LangEnglish)
			useManagementCronTargetPlatform(e)
			t.Cleanup(func() { _ = e.Stop() })
			ts.RegisterEngine(role, e)
			m.RegisterEngine(role, e)
		}
		return &APIServer{timer: ts}, m.buildHandler(http.NewServeMux())
	}
	api, h := setup("test-token")
	request := func(method, body string, auth bool, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1/timer/routes", strings.NewReader(body))
		if auth {
			r.Header.Set("Authorization", "Bearer test-token")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != want {
			t.Fatalf("%s: got %d: %s, want %d", method, rec.Code, rec.Body.String(), want)
		}
		return rec.Body.String()
	}
	add := func(req TimerAddRequest) TimerJob {
		t.Helper()
		body, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		api.handleTimerAdd(rec, httptest.NewRequest("POST", "/timer/add", bytes.NewReader(body)))
		var job TimerJob
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &job) != nil {
			t.Fatalf("timer add: %d %s", rec.Code, rec.Body.String())
		}
		return job
	}
	minutes := 13
	req := TimerAddRequest{Project: "original", SessionKey: "test:room", Delay: "1h", SessionMode: "new-per-run", Prompt: "check", Model: "old", Mute: true, TimeoutMins: &minutes}
	original := add(req)
	rule := `{"project":"original","session_key":"test:room","model":"old","target_project":"worker","target_model":"selected"}`
	rules := `{"routes":[` + rule + `,` + strings.Replace(rule, `"old"`, `""`, 1) + `]}`
	request("PUT", rules, false, 401)
	request("PUT", rules, true, 200)
	if got := request("PUT", `{"routes":[],"unexpected":true}`, true, 400); !strings.Contains(got, "unexpected") {
		t.Fatalf("missing unknown field in error: %s", got)
	}
	if got := request("PUT", `{"routes":null}`, true, 400); !strings.Contains(got, "expected a routes array") {
		t.Fatalf("missing array validation error: %s", got)
	}
	request("PUT", `{"routes":[]} {}`, true, 400)
	request("PUT", `{"routes":[]} !`, true, 400)
	request("PUT", strings.Replace(rules, "worker", "missing", 1), true, 400)
	request("PUT", strings.Replace(rules, `"old"`, `""`, 1), true, 400)
	request("PUT", strings.Replace(rules, `"model":"old",`, "", 1), true, 400)
	request("PUT", strings.Replace(rules, "selected", "unavailable", 1), true, 400)
	request("PUT", strings.Replace(rules, "test:room", "test:no-context", 1), true, 400)
	api.timer.Stop()
	api, h = setup("")
	request("PUT", rules, false, http.StatusForbidden)
	request("PUT", `{"routes":[]}`, true, http.StatusForbidden)
	api.timer.Stop()
	api, h = setup("test-token")
	if !strings.Contains(request("GET", "", true, 200), rule) {
		t.Fatal("route did not survive restart")
	}
	if saved := api.timer.Store().Get(original.ID); saved == nil || saved.Project != "original" || saved.Model != "old" {
		t.Fatal("pending timer changed")
	}
	got := add(req)
	if got.Project != "worker" || got.Model != "selected" || !got.OwnerOnly || got.SessionKey != req.SessionKey || got.Prompt != req.Prompt || got.TimeoutMins == nil || *got.TimeoutMins != minutes || !got.Mute {
		t.Fatalf("route changed scope or was ignored: %+v", got)
	}
	req.Model = ""
	req.Delay = "2h"
	if got := add(req); got.Project != "worker" || got.Model != "selected" {
		t.Fatal("explicit default route ignored")
	}
	req.Delay, req.SessionMode = "5h", ""
	if got := add(req); got.Project != "original" {
		t.Fatal("inherited shared session moved")
	}
	api.timer.SetDefaultSessionMode("new_per_run")
	req.Delay = "6h"
	if got := add(req); got.Project != "worker" || got.Model != "selected" || !got.UsesNewSessionPerRun() {
		t.Fatal("inherited independent session was not routed and saved as independent")
	}
	req.Delay = "3h"
	req.SessionMode = "reuse"
	if got := add(req); got.Project != "original" || got.Model != "" {
		t.Fatal("shared session moved")
	}
	req.SessionMode = "new_per_run"
	req.SessionKey = "test:other"
	if got := add(req); got.Project != "original" {
		t.Fatal("other chat moved")
	}
	req.SessionKey = "test:room"
	req.Model = "different"
	if got := add(req); got.Project != "original" {
		t.Fatal("other model moved")
	}
	req.Model = ""
	req.Delay = "4h"
	req.Handoff = true
	if got := add(req); got.Project != "original" {
		t.Fatal("handoff moved")
	}
	req.Handoff = false
	shell := req
	shell.Exec, shell.Prompt = "echo ok", ""
	if got := add(shell); got.Project != "original" {
		t.Fatal("shell moved")
	}
	other := req
	other.Project = "worker"
	if got := add(other); got.Model != "" {
		t.Fatal("other project moved")
	}
	request("PUT", `{"routes":[]}`, true, 200)
	if got := add(req); got.Project != "original" {
		t.Fatal("route still active after removal")
	}
}
