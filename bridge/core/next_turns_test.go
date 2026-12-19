package core

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// Model and shell invocations share this one IPC boundary. Its replies must never
// inject model instructions or add a second platform answer to native turns.
type nativeTurnQueue struct {
	mu        sync.Mutex
	calls     []NextRequest
	duplicate bool
	fail      string
}

func (q *nativeTurnQueue) Call(r NextRequest) (NextReply, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.calls = append(q.calls, r)
	if r.Op == q.fail {
		return NextReply{}, errors.New("offline")
	}
	return NextReply{OK: true, Run: !q.duplicate, ID: fmt.Sprint(len(q.calls)), Revision: 1, Text: "wrong input", Reply: "duplicate reply"}, nil
}

func (q *nativeTurnQueue) snapshot() []NextRequest {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]NextRequest(nil), q.calls...)
}

func (q *nativeTurnQueue) check(t *testing.T, pairs ...string) {
	t.Helper()
	calls := q.snapshot()
	if len(calls) != 2*len(pairs) {
		t.Fatalf("got %d IPC requests, want %d", len(calls), 2*len(pairs))
	}
	seen := map[string]bool{}
	for i, pair := range pairs {
		a, b := calls[2*i], calls[2*i+1]
		if a.Op != "open" || a.Event == "" || seen[a.Event] || a.Project != "role" || a.Agent == "" ||
			b.Op != "finish" || b.Project != a.Project || b.ID != fmt.Sprint(2*i+1) || b.Revision != 1 || a.Kind+"/"+b.Status != pair {
			t.Fatalf("bad native run %d, want %s: %#v / %#v", i, pair, a, b)
		}
		seen[a.Event] = true
	}
	for _, r := range calls {
		if r.Session != "" || r.User != "" || r.Text != "" || r.Result != "" || strings.Contains(fmt.Sprint(r), "private") {
			t.Fatalf("unexpected private data in native %s", r.Op)
		}
	}
}

func TestNextNativeQueuedCronAndChat(t *testing.T) {
	p := &stubCronReplyTargetPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	as := newCapModeSession("cap", "ok", "answer")
	e := NewEngine("role", &resultAgent{session: as}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	q := &nativeTurnQueue{}
	e.next = q
	key := "test:private-channel"
	session, state := busySessionWithLiveState(t, e, p, key, as)
	job := &CronJob{ID: "private-cron", SessionKey: key, Prompt: "定时活 private", Mode: "plan"}
	if err := e.ExecuteCronJob(job); err != nil {
		t.Fatal(err)
	}
	if !e.queueMessageForBusySession(p, &Message{SessionKey: key, Platform: p.Name(), UserID: "private-person", Content: "private-chat", ReplyCtx: "r"}, key) {
		t.Fatal("chat not queued")
	}
	q.check(t) // enqueued does not mean executed
	e.drainPendingMessages(state, session, e.sessions, key)
	q.check(t, "cron/done", "chat/done")
	if got := as.logged(); got != "mode:plan,send:cron,send:cron,mode:default,send:user" {
		t.Fatalf("mode/send order: %s", got)
	}
	out := joined(&p.stubPlatformEngine)
	if strings.Count(out, "reply:ok") != 1 || strings.Count(out, "reply:answer") != 1 || strings.Contains(out, "duplicate reply") {
		t.Fatalf("delivery changed: %s", out)
	}
}

func TestNextNativeClaim(t *testing.T) {
	for _, mode := range []string{"success", "offline", "finish", "duplicate", "failure"} {
		t.Run(mode, func(t *testing.T) {
			p := &stubCronReplyTargetPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
			as := newCapModeSession("answer")
			if mode == "failure" {
				as.script = []string{"empty-stream"}
			}
			e := NewEngine("role", &resultAgent{session: as}, []Platform{p}, "", LangEnglish)
			defer e.Stop()
			q := &nativeTurnQueue{fail: mode, duplicate: mode == "duplicate"}
			if mode == "offline" {
				q.fail = "open"
			}
			e.next = q
			e.SetPaused(true)
			sendRetryTestMessage(e, p, "private-id", "private-prompt")
			e.SetPaused(false)
			q.check(t)
			sendRetryTestMessage(e, p, "private-id", "private-prompt")
			waitFor(t, "native turn released", func() bool { return !e.sessions.GetOrCreateActive("test:c1").Busy() })
			n := 1
			if q.duplicate {
				n = 0
			}
			if as.sends() != n {
				t.Fatalf("got %d sends, want %d", as.sends(), n)
			}
			switch mode {
			case "duplicate", "offline":
				if got := q.snapshot(); len(got) != 1 || got[0].Op != "open" {
					t.Fatalf("unexpected calls: %+v", got)
				}
			case "failure":
				q.check(t, "chat/failed")
			default:
				q.check(t, "chat/done")
			}
			if n == 1 && (!strings.Contains(as.sentPrompts()[0], "private-prompt") || strings.Contains(as.sentPrompts()[0], "wrong input")) {
				t.Fatal("native prompt changed")
			}
			if out := joined(&p.stubPlatformEngine); mode != "failure" && (strings.Count(out, "reply:answer") != n || strings.Contains(out, "duplicate reply")) {
				t.Fatalf("unexpected platform reply: %s", out)
			}
		})
	}
}

func TestNextNativeScheduledShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell builtins")
	}
	p := &stubCronReplyTargetPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	as := newCapModeSession("one")
	e := NewEngine("role", &resultAgent{session: as}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	q := &nativeTurnQueue{}
	e.next = q
	job := &CronJob{ID: "private-id", SessionKey: "test:private", Exec: "printf private", Mute: true}
	if err := e.ExecuteCronJob(job); err != nil {
		t.Fatal(err)
	}
	job.Poll = true
	job.Exec = "true"
	if err := e.ExecuteCronJob(job); err != nil {
		t.Fatal(err)
	}
	job.Exec = "printf private"
	if err := e.ExecuteCronJob(job); err != nil {
		t.Fatal(err)
	}
	job.Exec = "echo private >&2; exit 7"
	if err := e.ExecuteCronJob(job); err == nil {
		t.Fatal("shell failure swallowed")
	}
	if err := e.ExecuteTimerJob(&TimerJob{ID: "private-id", SessionKey: job.SessionKey, Exec: "printf private", Mute: true}); err != nil {
		t.Fatal(err)
	}
	q.check(t, "shell/done", "shell/done", "shell/done", "cron/done", "shell/failed", "shell/done")
	if as.sends() != 1 || len(p.getSent()) != 0 {
		t.Fatalf("model runs=%d, platform sent=%v", as.sends(), p.getSent())
	}
}

type blockedTurnQueue struct {
	nativeTurnQueue
	waiting, release chan struct{}
}

func (q *blockedTurnQueue) Call(r NextRequest) (NextReply, error) {
	v, err := q.nativeTurnQueue.Call(r)
	if r.Op == "open" && v.ID == "1" {
		close(q.waiting)
		<-q.release
	}
	return v, err
}

func TestNextNativeStopDuringClaim(t *testing.T) {
	q := &blockedTurnQueue{waiting: make(chan struct{}), release: make(chan struct{})}
	p := &stubPlatformEngine{n: "test"}
	as := &cancellableRetrySession{&capacityScriptSession{events: make(chan Event, 8), script: []string{"active", "excess"}}}
	e := NewEngine("role", &resultAgent{session: as}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	e.next = q
	sendRetryTestMessage(e, p, "item1", "first")
	select {
	case <-q.waiting:
	case <-time.After(5 * time.Second):
		close(q.release)
		t.Fatal("native turn was not claimed")
	}
	sendRetryTestMessage(e, p, "item2", "/stop")
	close(q.release)
	session := e.sessions.GetOrCreateActive("test:c1")
	waitFor(t, "release cancelled turn", func() bool { return !session.Busy() })
	if as.sends() != 0 {
		t.Fatalf("cancelled prompt sent %d times", as.sends())
	}
	sendRetryTestMessage(e, p, "item3", "last")
	waitFor(t, "next turn live", func() bool { return !session.Busy() && strings.Contains(joined(p), "reply:active") })
	q.check(t, "chat/cancelled", "chat/done")
}
