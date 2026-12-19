package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

type wholeTestChannel struct {
	stubPlatformEngine
	mu     sync.Mutex
	keys   []string
	body   string
	target string
}

func (channel *wholeTestChannel) PrepareTaskText(text string) []string { return []string{text} }
func (channel *wholeTestChannel) SendTaskTextPart(_ context.Context, target, key, text string) (string, error) {
	channel.mu.Lock()
	defer channel.mu.Unlock()
	channel.keys = append(channel.keys, key)
	if len(channel.keys) == 1 {
		return "", ErrTaskTextNotAccepted
	}
	channel.body, channel.target = text, target
	return "received-42", nil
}

func TestWholeTaskReceiptAndRestart(t *testing.T) {
	data, dir := t.TempDir(), t.TempDir()
	channel := &wholeTestChannel{stubPlatformEngine: stubPlatformEngine{n: "room"}}
	start := func() *Engine {
		engine := NewEngine("lead", &acceptRestoreAgent{defaultModel: "judge"}, []Platform{channel}, "", LangChinese)
		t.Cleanup(engine.cancel)
		engine.SetDataDir(data)
		engine.SetTeam(dir, "lead", true)
		engine.markPlatformReady(channel)
		return engine
	}
	engine := start()
	root := teamTaskBoardItem{ID: 3, What: "交付两项", Chat: "room:main", Goal: true, WholeTask: true, GoalOwner: "lead", GoalVersion: 1, GoalSteps: []int{1, 2}, DependsOn: []int{1, 2}}
	writeReviewBoard(t, engine, root)
	var done []byte
	for _, id := range root.GoalSteps {
		child := teamTaskBoardItem{ID: id, Chat: root.Chat, Bound: "bound", DoneAt: "01-01 12:00", ReviewAccepted: "yes"}
		if receipt := newGoalReceipt(engine, &child, &pendingReport{}); receipt != nil {
			t.Fatal("ordinary child asked to close parent")
		}
		line, err := json.Marshal(child)
		if err != nil {
			t.Fatal(err)
		}
		done = append(append(done, line...), '\n')
		if err := os.WriteFile(filepath.Join(dir, team.TaskBoardDoneFile), done, 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, ready := wholeEvidence(engine, &root); ready {
			t.Fatal("missing handback treated as accepted")
		}
		childReport := &pendingReport{Key: reportKey("room", "main", "", "step", id, ""), Board: id, Held: true, HeldBound: "bound", Chat: "main", Platform: "room", WorkModel: "worker", Body: "交回材料", Verdict: "实测符合", DeliveredAt: time.Now()}
		if added, err := engine.rememberReportErr(childReport); err != nil || !added {
			t.Fatal(err)
		}
	}
	body, worker, ready := wholeEvidence(engine, &root)
	if !ready || strings.Count(body, "实测符合") != 2 || worker != "worker" {
		t.Fatal(body, worker, ready)
	}
	writeReviewBoard(t, engine, root, teamTaskBoardItem{ID: 1, ReviewRejected: "返工"})
	if _, ready := wholeSteps(dir, &root); ready {
		t.Fatal("reopened child ignored")
	}
	writeReviewBoard(t, engine, root)
	report := &pendingReport{Key: "aggregate", Board: 3, Held: true, Whole: true, Chat: "main", Platform: "room", Session: root.Chat, JobID: "review", CreatedAt: time.Now(), Body: body}
	report.Closure = newGoalReceipt(engine, &root, report)
	report.Closure.Worker = worker
	engine.noteScheduledTurn(report.JobID, root.Chat)
	decision := &goalDecision{Result: "final", Required: []string{"R1", "#1", "#2"}, Stages: map[string]string{"R1": "验收记录", "#1": "入口一", "#2": "入口二"}, WholeSummary: &wholeSummary{Changed: "两项", Before: "未接入", After: "已接入", Verified: "两项通过", Effective: "本机安装，未发布"}}
	check := func() error {
		return checkGoalDecision(engine, report, "lead", root.Chat, "核验完成", "", decision)
	}
	if check() == nil {
		t.Fatal("open dispatch approved")
	}
	decision.WholeSummary.Dispatched = true
	if err := check(); err != nil {
		t.Fatal(err)
	}
	if added, err := engine.rememberReportErr(report); err != nil || !added {
		t.Fatal(err)
	}
	if err := engine.deliverHeldReport(report.Key, "核验完成", false); err == nil || finalGoalReady(dir, &root) {
		t.Fatal("failed delivery released goal")
	}
	root.UserPaused = true
	writeReviewBoard(t, engine, root)
	engine = start()
	engine.recoverPendingReports(false)
	if len(channel.keys) != 1 {
		t.Fatal("paused report retried")
	}
	root.UserPaused = false
	writeReviewBoard(t, engine, root)
	var group sync.WaitGroup
	for range 4 {
		group.Add(1)
		go func() { defer group.Done(); engine.recoverPendingReports(false) }()
	}
	group.Wait()
	proof, err := readGoalReceipt(dir, 3)
	if err != nil || proof == nil || proof.WholeReceipt != "received-42" || !finalGoalReady(dir, &root) {
		t.Fatalf("%+v %v", proof, err)
	}
	if len(channel.keys) != 2 || channel.keys[0] != channel.keys[1] || channel.target != root.Chat || !strings.Contains(channel.body, "之前：未接入") || !strings.Contains(channel.body, "本机安装，未发布") {
		t.Fatal(channel.keys, channel.target, channel.body)
	}
	root.GoalVersion++
	if finalGoalReady(dir, &root) {
		t.Fatal("supplement reused stale receipt")
	}
}
