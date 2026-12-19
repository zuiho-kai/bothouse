//go:build darwin && cgo && nextmac

package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func embeddedScript(t *testing.T) []byte {
	t.Helper()
	path := os.Getenv("NEXT_MAC_CORE")
	if path == "" {
		t.Skip("set NEXT_MAC_CORE to the generated application resource")
	}
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return source
}

func TestNextEmbeddedHandover(t *testing.T) {
	dir := t.TempDir()
	script := embeddedScript(t)
	// Lose a reply after SQLite has committed the answer. Retrying finish
	// must leave exactly one result, available to the original delivery.
	fault := append(script, []byte(`
		const dispatchBeforeFault = globalThis.nextDispatch;
		let lost = false;
		globalThis.nextDispatch = raw => {
			const result = dispatchBeforeFault(raw);
			if (!lost && JSON.parse(raw).op === "finish") {
				lost = true;
				throw Error("lost reply after commit");
			}
			return result;
		};
	`)...)
	q, err := OpenEmbeddedNext(dir, fault)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(q.Close)
	for name, mode := range map[string]os.FileMode{"next": 0700, "next/native.sqlite": 0600} {
		if info, err := os.Stat(filepath.Join(dir, name)); err != nil || info.Mode().Perm() != mode {
			t.Fatalf("private store %s: %v, %v", name, info, err)
		}
	}
	finish := claimNativeTestOrder(t, q)
	if reply, err := q.Call(finish); err != nil || !reply.replayed || reply.Reply != "" {
		t.Fatalf("ambiguous finish: %+v %v", reply, err)
	}
	read := NextRequest{Op: "read", Project: "test", Agent: "worker", Platform: "chat",
		Session: "room", User: "person", Event: "2", Text: "/结果 #" + finish.ID}
	if reply, err := q.Call(read); err != nil || !strings.Contains(reply.Reply, finish.Result) {
		t.Fatalf("receipt missing: %+v %v", reply, err)
	}
	for _, op := range []string{"enqueue", "open"} {
		req := NextRequest{Op: op, Project: "test", Event: op, Kind: "shell", Agent: "shell"}
		if reply, err := q.Call(req); err != nil || !reply.Run {
			t.Fatalf("%s: %+v %v", op, reply, err)
		}
	}
	q.Close()
	if _, err := q.Call(read); !errors.Is(err, errNextUnavailable) {
		t.Fatalf("closed queue accepted a read: %v", err)
	}
	reopened, err := OpenEmbeddedNext(dir, script)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	result, err := reopened.Call(NextRequest{Op: "list", Project: "test"})
	var rows []struct{ Status, Result string }
	if err != nil || json.Unmarshal(result.Rows, &rows) != nil || len(rows) != 3 {
		t.Fatalf("unexpected rows after handover: %s %v", result.Rows, err)
	}
	counts := map[string]int{}
	for _, row := range rows {
		counts[row.Status]++
		if row.Status == "done" && row.Result != finish.Result {
			t.Fatal("lost the saved result")
		}
	}
	if counts["done"] != 1 || counts["interrupted"] != 2 {
		t.Fatalf("wrong recovery states: %v", counts)
	}
}

func TestNextEmbeddedStaleReviewAcrossThreads(t *testing.T) {
	// Hold the opening thread so the subtest must submit the stale review
	// from another thread. This error path constructs a JS exception.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	q, err := OpenEmbeddedNext(t.TempDir(), embeddedScript(t))
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	finish := claimNativeTestOrder(t, q)
	command := func(event, text string) (NextReply, error) {
		return q.Call(NextRequest{Op: "command", Project: finish.Project, Agent: "worker", Platform: "chat",
			Session: "room", User: "person", Event: event, Text: text})
	}
	id := "#" + finish.ID[:8]
	if rev, err := command("2", "/改口 "+id+" 重算账单"); err != nil || !rev.Run || rev.Revision != 2 {
		t.Fatalf("revise: %+v %v", rev, err)
	}
	finish.Revision = 2
	if claim, err := q.Call(NextRequest{Op: "claim", Project: finish.Project, ID: finish.ID, Revision: 2}); err != nil || !claim.Run {
		t.Fatalf("claim v2: %+v %v", claim, err)
	}
	if result, err := q.Call(finish); err != nil || !strings.Contains(result.Reply, finish.Result) {
		t.Fatalf("finish v2: %+v %v", result, err)
	}
	t.Run("stale", func(t *testing.T) {
		reply, err := command("3", "/验收 "+id+" v1 通过 旧版")
		if err != nil || !strings.Contains(reply.Reply, "只能验收当前版本") {
			t.Fatalf("stale review: %+v %v", reply, err)
		}
	})
	reply, err := command("4", "/验收 "+id+" v2 通过 已核对")
	if err != nil || reply.ID != finish.ID || reply.Revision != 2 || !strings.Contains(reply.Reply, "已通过") {
		t.Fatalf("current review: %+v %v", reply, err)
	}
}

func TestNextEmbeddedStatus(t *testing.T) {
	q, err := OpenEmbeddedNext(t.TempDir(), embeddedScript(t))
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	clock := NewNextClock(q)
	defer clock.Close()
	m := NewManagementServer(0, "test-only", nil)
	m.SetCronScheduler(NewCronScheduler(&CronStore{}))
	m.SetTimerScheduler(NewTimerScheduler(&TimerStore{}))
	m.SetHeartbeatScheduler(NewHeartbeatScheduler(t.TempDir()))
	m.cronScheduler.UseNextClock(clock)
	m.timerScheduler.UseNextClock(clock)
	for i := range 9 {
		m.RegisterEngine(fmt.Sprint(i), &Engine{next: q})
	}
	check := func(ready, active bool) {
		t.Helper()
		w := httptest.NewRecorder()
		m.handleStatus(w, httptest.NewRequest(http.MethodGet, "/api/v1/status", nil))
		var status struct{ Data map[string]any }
		if json.Unmarshal(w.Body.Bytes(), &status) != nil || status.Data["next_ready"] != ready ||
			status.Data["next_clock"] != active || (ready && status.Data["next_runtime"] != "in_process") {
			t.Fatalf("unexpected runtime status: %s", w.Body)
		}
	}
	check(true, false)
	m.heartbeatScheduler.UseNextClock(clock)
	check(true, true)
	m.RegisterEngine("hot", &Engine{})
	check(false, false)
	m.RegisterEngine("hot", &Engine{next: q})
	check(true, true)
	clock.Close()
	check(true, false)
	q.Close()
	check(false, false)
}
