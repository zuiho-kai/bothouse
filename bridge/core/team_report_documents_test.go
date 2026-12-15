package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type documentReceiver struct {
	*reportTestPlatform
	dir      string
	attempts int
	failure  error
}

func (receiver *documentReceiver) SendFile(_ context.Context, reply any, file FileAttachment) error {
	receiver.attempts++
	if reply != "discord:chat1" {
		return errors.New("wrong chat")
	}
	if receiver.failure != nil {
		return receiver.failure
	}
	return os.WriteFile(filepath.Join(receiver.dir, file.FileName), file.Data, 0o600)
}

const readableCard = "<!doctype html><title>周六提词卡</title><h1>现场送、快递寄、线上认捐</h1>"

func holdDocument(t *testing.T, direct bool) (*Engine, *documentReceiver, string) {
	t.Helper()
	engine, platform, _, item := heldFixture(t)
	receiver := &documentReceiver{reportTestPlatform: platform, dir: t.TempDir()}
	engine.platforms = []Platform{receiver}
	engine.platformReady = map[Platform]bool{receiver: true}
	if direct {
		engine.sessions.MarkDirect(exitChatKey)
	}
	root := t.TempDir()
	engine.agent = &stubWorkDirAgent{workDir: root}
	item.Bound = time.Now().Add(-time.Minute).Format(time.RFC3339Nano)
	item.Where = filepath.Join(root, "task.md")
	writeReviewBoard(t, engine, *item)
	path := filepath.Join(root, "card.html")
	if err := os.WriteFile(path, []byte(readableCard), 0o600); err != nil {
		t.Fatal(err)
	}
	head := "周六提词卡已完成。"
	body := "#46 " + head + "\n\n1. 离线显示已验证。成品 `" + path + "` 可单独打开。证据 /tmp/check.html\n```\n成品 /tmp/other.md\n```"
	engine.holdReportForLead(engine.ctx, receiver, "chat1", "ws1", "作者", body, exitWSKey, item.ID, head, "", "", item)
	if engine.heldReportFor(item.ID) == nil || receiver.attempts != 0 {
		t.Fatal("document must wait for acceptance")
	}
	return engine, receiver, path
}

func TestPrivateDocumentDelivery(t *testing.T) {
	engine, receiver, _ := holdDocument(t, true)
	broker := newRoleEventBroker()
	engine.roleEvents.Store(broker)
	events, unsubscribe := broker.subscribe()
	defer unsubscribe()
	receiver.failure = errors.New("gateway rejected file")
	pass := func(want int) {
		t.Helper()
		response := verdictCall(t, engine, 46, "pass", "逐条已核，提词卡三种方式齐全")
		if response.Code != want {
			t.Fatalf("pass returned %d, want %d: %s", response.Code, want, response.Body)
		}
	}
	pass(http.StatusBadGateway)
	report := assertHeldReportException(t, engine, 46, "delivery_failed")
	if !strings.Contains(report.LastError, "gateway rejected file") || len(receiver.sentTo("discord:chat1")) != 0 {
		t.Fatal("failed delivery must not announce completion")
	}
	receiver.failure = nil
	receiver.failSends = 1
	pass(http.StatusBadGateway)
	if len(events) != 0 {
		t.Fatal("announced delivery before the receipt was sent")
	}
	pass(http.StatusOK)
	pass(http.StatusNotFound)
	if len(events) != 1 {
		t.Fatalf("got %d events, want one delivery", len(events))
	}
	if event := <-events; event.Category != "delivery" || event.Type != "celebrate" || event.Text != "" || event.SessionKey != "discord:chat1" {
		t.Fatalf("unexpected delivery event: %+v", event)
	}
	data, err := os.ReadFile(filepath.Join(receiver.dir, "card.html"))
	if err != nil || string(data) != readableCard || receiver.attempts != 2 || len(receiver.sentTo("discord:chat1")) != 1 {
		t.Fatalf("received %q, attempts %d, read error %v", data, receiver.attempts, err)
	}
}

func TestPrivateDocumentUnconfirmed(t *testing.T) {
	engine, receiver, _ := holdDocument(t, true)
	receiver.failure = context.DeadlineExceeded
	for range 2 {
		if response := verdictCall(t, engine, 46, "pass", "已核三种方式齐全"); response.Code != http.StatusBadGateway {
			t.Fatalf("unconfirmed post = %d", response.Code)
		}
	}
	if receiver.attempts != 1 || len(receiver.sentTo("discord:chat1")) != 0 {
		t.Fatal("lost receipt was retried or reported as success")
	}
}

func TestExplicitPrivateDocumentReceipt(t *testing.T) {
	engine, receiver, path := holdDocument(t, true)
	server := &APIServer{engines: map[string]*Engine{engine.name: engine}}
	key := engine.heldReportFor(46).Key
	engine.teamExit.mu.Lock()
	report := engine.loadReportsLocked()[key]
	report.Headline = "preview failed"
	report.Body = "preview failed\n\nChecked `" + path + "`"
	report.DocumentRoot = ""
	engine.teamExit.mu.Unlock()
	pass := func(sum string, want int) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"board": 46, "action": "pass", "verdict": "已核三种方式齐全", "carried": true, "document_paths": []string{path}, "carried_sums": []string{sum}})
		if err != nil {
			t.Fatal(err)
		}
		response := httptest.NewRecorder()
		server.handleTeamReportVerdict(response, httptest.NewRequest(http.MethodPost, "/team/report/verdict", bytes.NewReader(body)))
		if response.Code != want || (want == http.StatusOK && !strings.Contains(response.Body.String(), `"documents_delivered":true`)) {
			t.Fatalf("unexpected verdict %d: %s", response.Code, response.Body)
		}
	}
	pass("wrong", http.StatusConflict)
	sum := mediaSum([]byte(readableCard))
	receiver.failure = errors.New("refused")
	pass(sum, http.StatusBadGateway)
	if len(receiver.sentTo("discord:chat1")) != 0 {
		t.Fatal("announced completion before receipt")
	}
	receiver.failure = nil
	receiver.failSends = 1
	pass(sum, http.StatusBadGateway)
	pass(sum, http.StatusOK)
	pass(sum, http.StatusOK)
	messages := receiver.sentTo("discord:chat1")
	if receiver.attempts != 2 || len(messages) != 1 || strings.Contains(messages[0], "preview failed") || !strings.Contains(messages[0], filepath.Base(path)) || strings.Contains(messages[0], filepath.Dir(path)) {
		t.Fatalf("attempts %d, messages %v", receiver.attempts, messages)
	}
}

func TestApprovedDocumentWithAliasedWorkspaceRoot(t *testing.T) {
	engine, _, path := holdDocument(t, true)
	alias := filepath.Join(t.TempDir(), "workspace")
	if err := os.Symlink(filepath.Dir(path), alias); err != nil {
		t.Skipf("cannot create workspace alias: %v", err)
	}
	report := engine.heldReportFor(46)
	report.PrivateRoot = alias
	report.Body = "Checked `" + filepath.Join(alias, filepath.Base(path)) + "`"
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := approvePrivateDocuments(engine, report, []string{canonical}, []string{mediaSum([]byte(readableCard))}); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateDocumentBoundaries(t *testing.T) {
	engine, receiver, path := holdDocument(t, false)
	if response := verdictCall(t, engine, 46, "pass", "已核三种方式齐全"); response.Code != http.StatusOK || receiver.attempts != 0 {
		t.Fatal("a group must not receive a private document")
	}
	if _, err := readReportDocument(t.TempDir(), path, time.Time{}, time.Now()); err == nil {
		t.Fatal("accepted a document from another workspace")
	}
	if _, err := readReportDocument(filepath.Dir(path), path, time.Now().Add(time.Minute), time.Now().Add(time.Hour)); err == nil {
		t.Fatal("accepted a stale document")
	}
}
