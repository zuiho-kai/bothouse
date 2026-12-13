package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

func TestInboxReportsOnlyVerifiedResultsAndAcceptanceExceptions(t *testing.T) {
	fixture := newInboxFixture(t)
	row, err := json.Marshal(map[string]any{"id": 71, "what": "持续事项", "who": "负责人", "chat": "discord:chat1", "post": "https://example.com/tasks/71"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixture.e.team.dir, team.TaskBoardFile), append(row, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, record := range []*pendingReport{
		{Key: "verified", Held: true, Board: 71, Platform: "discord", Chat: "chat1", Body: "可用成果", Verdict: "逐项核实通过", CreatedAt: now, DeliveredAt: now},
		{Key: "held", Held: true, Board: 71, CreatedAt: now, Body: "未核实内容"},
		{Key: "unchecked", Held: true, Board: 71, DeliveredAt: now, Verdict: leadUncheckedMark},
		{Key: "rejected", Held: true, Board: 71, DeliveredAt: now, Verdict: "退回", Rejected: true},
		{Key: "waiting", Held: true, Board: 71, DeliveredAt: now, Verdict: "收到", Waiting: true},
		{Key: "exception", Held: true, Board: 71, Platform: "discord", Chat: "chat1", Exception: "acceptance_timeout", CreatedAt: now, LastError: "private error"},
	} {
		if retained, err := fixture.e.rememberReportErr(record); err != nil || !retained {
			t.Fatalf("record %s was not retained: %v", record.Key, err)
		}
	}
	items := fixture.list()
	if len(items) != 2 {
		t.Fatalf("inbox = %+v, want one verified result and one exception", items)
	}
	for _, item := range items {
		if item.BoardID != 71 || item.TaskURL != "https://example.com/tasks/71" || item.Who != "负责人" {
			t.Fatalf("missing original task identity: %+v", item)
		}
		if item.Kind == "result" && item.Text != "可用成果" {
			t.Fatalf("unexpected result: %+v", item)
		}
		if item.Kind == "exception" && (item.Text == "" || item.Text == "private error") {
			t.Fatalf("exception leaked implementation details: %+v", item)
		}
	}
}

func TestInboxAcceptedResultSurvivesDedupeWindowAndRestart(t *testing.T) {
	fixture := newInboxFixture(t)
	old := time.Now().Add(-2 * teamReportDedupe)
	record := &pendingReport{Key: "durable", Held: true, Board: 72, Platform: "discord", Chat: "chat1", Body: "成果", Verdict: "通过", CreatedAt: old, DeliveredAt: old}
	if retained, err := fixture.e.rememberReportErr(record); err != nil || !retained {
		t.Fatalf("result was not saved: %v", err)
	}
	fixture.e.teamExit.mu.Lock()
	fixture.e.teamExit.reportsLoaded = false
	fixture.e.teamExit.reports = nil
	fixture.e.teamExit.mu.Unlock()
	items := inboxReports([]*Engine{fixture.e, fixture.e})
	if len(items) != 1 || items[0].ID != "result:durable" {
		t.Fatalf("result lost or duplicated after restart: %+v", items)
	}
}

func TestInboxAcceptanceExceptionDeduplicatesAndResolves(t *testing.T) {
	fixture := newInboxFixture(t)
	record := &pendingReport{Key: "resolve", Held: true, Board: 73, CreatedAt: time.Now()}
	if retained, err := fixture.e.rememberReportErr(record); err != nil || !retained {
		t.Fatalf("report was not saved: %v", err)
	}
	for repeat := 0; repeat < 2; repeat++ {
		if !reportAcceptanceException(fixture.e, record.Key, "acceptance_timeout") {
			t.Fatal("exception was not retained")
		}
	}
	if items := inboxReports([]*Engine{fixture.e}); len(items) != 1 || items[0].Kind != "exception" {
		t.Fatalf("repeated exception = %+v", items)
	}
	if !fixture.e.endHeldReportAs(record.Key, "需要返工", true) {
		t.Fatal("report was not rejected")
	}
	if items := inboxReports([]*Engine{fixture.e}); len(items) != 0 {
		t.Fatalf("resolved exception remained visible: %+v", items)
	}
}

func TestInboxOwnerFailureRemainsUntilTaskContinues(t *testing.T) {
	fixture := newInboxFixture(t)
	now, none := time.Now(), ""
	item := teamTaskBoardItem{ID: 74, What: "接续工作", Who: "负责人", Chat: "discord:chat1", Post: "https://example.com/tasks/74", Paused: "12-14 00:00", PausedAt: now.Add(-2 * time.Minute).Format(time.RFC3339Nano), PauseWhy: "等待内部接续", WaitKind: &none}
	writeItem := func() {
		body, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(fixture.e.team.dir, team.TaskBoardFile), append(body, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeItem()
	if err := recordChatStopException(fixture.e, item, item.Chat, "内部负责人无法唤醒", now); err != nil {
		t.Fatal(err)
	}
	items := inboxReports([]*Engine{fixture.e, fixture.e})
	if len(items) != 1 || items[0].Kind != "exception" || items[0].BoardID != 74 || items[0].TaskURL != item.Post {
		t.Fatalf("unresolved owner failure = %+v", items)
	}
	item.Paused, item.PausedAt = "", ""
	writeItem()
	if items := inboxReports([]*Engine{fixture.e}); len(items) != 0 {
		t.Fatalf("resolved owner failure remained: %+v", items)
	}
}
