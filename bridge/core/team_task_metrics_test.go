package core

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

func TestTeamTaskMetricsManagement(t *testing.T) {
	fixture := newInboxFixture(t)
	engine := fixture.e
	start := time.Now().UTC().Add(-time.Hour)
	notes := filepath.Join(t.TempDir(), "handoff.md")
	if err := os.WriteFile(notes, []byte("## 用户原话\n> 请修复导出\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeBoardRows(t, engine.team.dir, team.TaskBoardFile, map[string]any{
		"id": 7, "what": "修复导出", "status": "在做", "who": "owner", "chat": "test:room", "sk": "test:room",
		"dispatcher": engine.name, "where": notes, "at": start.Format("01-02 15:04"),
	})
	if err := AppendStreamEvent(engine.dataDir, StreamEvent{Type: StreamEventMessage, Project: engine.name,
		Source: "bridge", SessionKey: "test:room", Time: start, Text: withLatestMark("请修复导出"),
		Data: map[string]any{"human": true, "trigger": TurnTriggerUser}}); err != nil {
		t.Fatal(err)
	}
	logTeamTaskTransition(engine.dataDir, TeamTask{}, TeamTask{ID: 7, State: TeamTaskDispatched, Since: start.Add(time.Minute)})
	recordTeamTaskRequest(engine.dataDir, engine.team.dir, 7, start.Add(time.Minute))
	writeBoardRows(t, engine.team.dir, "board-events.jsonl", map[string]any{"id": "7", "kind": "rejected", "ts": start.Add(2 * time.Minute)})
	for range 2 {
		recordTeamTaskRework(engine.dataDir, 7, "round-one", start.Add(2*time.Minute))
		recordTeamTaskInterruption(engine.dataDir, 7, "notice", start.Add(3*time.Minute))
	}
	for _, report := range []*pendingReport{
		{Key: "waiting", Board: 7, Held: true, Waiting: true, Verdict: "pass", Body: "wait", DeliveredAt: start.Add(time.Minute)},
		{Key: "result", Board: 7, Held: true, Verdict: "pass", Body: "done", DeliveredAt: start.Add(4 * time.Minute)},
	} {
		if ok, err := engine.rememberReportErr(report); !ok || err != nil {
			t.Fatalf("save report: %v", err)
		}
	}
	for _, path := range []string{"/api/v1/team/board", "/api/v1/team/inbox"} {
		response := fixture.do(http.MethodGet, path, "")
		var envelope struct {
			Data struct {
				Items []struct{ Metrics teamTaskMetrics }
			}
		}
		if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil || len(envelope.Data.Items) != 1 {
			t.Fatalf("%s: %v %s", path, err, response.Body.String())
		}
		got := envelope.Data.Items[0].Metrics
		if got.Interruptions == nil || *got.Interruptions != 1 || got.Reworks == nil || *got.Reworks != 1 || got.TimeToUsable == nil || *got.TimeToUsable != 240000 {
			t.Fatalf("%s: %s", path, response.Body.String())
		}
	}
}

func TestTaskRequestBeyondPreview(t *testing.T) {
	fixture := newInboxFixture(t)
	engine := fixture.e
	notes := filepath.Join(t.TempDir(), "handoff.md")
	if err := os.WriteFile(notes, []byte("## 用户原话\n> 请补配色说明\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeBoardRows(t, engine.team.dir, team.TaskBoardFile, map[string]any{
		"id": 7, "what": "配色", "status": "在做", "chat": "test:room", "dispatcher": engine.name, "where": notes,
	})
	start := time.Now().UTC().Add(-time.Minute)
	text := withLatestMark("前一次") + strings.Repeat("旧", streamEventMaxText) + "\n" + withLatestMark("请补配色说明")
	if err := AppendStreamEvent(engine.dataDir, StreamEvent{Type: StreamEventMessage, Project: engine.name,
		Source: "bridge", SessionKey: "test:room", Time: start, Text: text,
		Data: map[string]any{"human": true, "trigger": TurnTriggerUser}}); err != nil {
		t.Fatal(err)
	}
	stream, err := os.ReadFile(EventStreamPath(engine.dataDir))
	if err != nil || strings.Contains(string(stream), "请补配色说明") {
		t.Fatalf("expected bounded preview: %v", err)
	}
	recordTeamTaskRequest(engine.dataDir, engine.team.dir, 7, time.Now())
	got := readTeamTaskMetrics([]*Engine{engine})[7]
	if got == nil || !got.RequestedAt.Equal(start) {
		t.Fatalf("request time lost: %+v", got)
	}
}

func TestTeamTaskMetricsUnknownHistory(t *testing.T) {
	fixture := newInboxFixture(t)
	recordTeamTaskInterruption(fixture.e.dataDir, 8, "notice", time.Now())
	got := readTeamTaskMetrics([]*Engine{fixture.e})[8]
	if got == nil || got.Reworks != nil || got.TimeToUsable != nil || !got.RequestedAt.IsZero() {
		t.Fatalf("inferred missing history: %+v", got)
	}
}
