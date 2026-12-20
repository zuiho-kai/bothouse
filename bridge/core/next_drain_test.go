package core

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type drainOrderPlatform struct {
	stubPlatformEngine
	final, release chan struct{}
}

func (p *drainOrderPlatform) NextReplyAllowed(*Message) bool { return true }
func (p *drainOrderPlatform) Reply(ctx context.Context, rc any, text string) error {
	if _, stage := NextDelivery(ctx); stage == "final" {
		close(p.final)
		select {
		case <-p.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return p.stubPlatformEngine.Reply(ctx, rc, text)
}

func TestNextDrainOrders(t *testing.T) {
	p := &drainOrderPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}, final: make(chan struct{}), release: make(chan struct{})}
	agent := newTeamRelaySession()
	e := NewEngine("role", &resultAgent{session: agent}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	q := &nativeTurnQueue{}
	e.next = q
	e.dataDir = t.TempDir()
	send := func(id, text string) {
		e.handlePlatformMessage(p, &Message{MessageID: id, Platform: p.Name(), SessionKey: "test:room", ChannelID: "room", UserID: "owner", Mentioned: true, ReplyCtx: "ctx", Content: text})
	}
	send("1", "/后台 计算")
	waitTeamRelay(t, agent.sent)
	// Do not let an unintended second admission reuse this single-use relay.
	q.mu.Lock()
	q.fail = "command"
	q.mu.Unlock()
	path := RestartDrainPath(e.dataDir)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strconv.FormatInt(time.Now().Add(time.Minute).Unix(), 10)), 0600); err != nil {
		t.Fatal(err)
	}
	send("2", "/改口 #12345678 换题")
	if len(q.snapshot()) != 2 {
		t.Fatal("the revision must not replace the running job")
	}
	waitFor(t, "drain notice", func() bool { return strings.Contains(joined(&p.stubPlatformEngine), "未接收") })
	ClearRestartDrain(e.dataDir)

	drained := make(chan struct{})
	go func() { DrainNextOrders([]*Engine{e}, 3*time.Second); close(drained) }()
	waitFor(t, "drain active", e.relaySessions.orders.draining.Load)
	send("3", "/后台 新任务")
	waitFor(t, "refuse new work", func() bool { return strings.Count(joined(&p.stubPlatformEngine), "未接收") == 2 })
	if len(q.snapshot()) != 2 || nextAdmissionHeld(e, "取消") || nextAdmissionHeld(e, "进度") {
		t.Fatal("drain should only refuse new work")
	}
	agent.events <- Event{Type: EventResult, Content: "41"}
	waitTeamRelay(t, p.final)
	select {
	case <-drained:
		t.Fatal("released during final delivery")
	default:
	}
	close(p.release)
	waitTeamRelay(t, drained)
	calls := q.snapshot()
	if len(calls) != 5 || calls[2].Op != "finish" || calls[2].Result != "41" || calls[3].Op != "current" || calls[4].Op != "received" || len(p.getSent()) != 4 {
		t.Fatalf("unexpected calls or delivery: %+v, %v", calls, p.getSent())
	}
}

func TestNextDrainBoundsPendingAdmission(t *testing.T) {
	a, b := &Engine{}, &Engine{}
	a.relaySessions.orders.mu.Lock()
	defer a.relaySessions.orders.mu.Unlock()
	drained := make(chan struct{})
	go func() { DrainNextOrders([]*Engine{a, b}, 30*time.Millisecond); close(drained) }()
	select {
	case <-drained:
		if !b.relaySessions.orders.draining.Load() {
			t.Fatal("a busy project left another one accepting orders")
		}
	case <-time.After(time.Second):
		t.Fatal("drain blocked on IPC")
	}
}
