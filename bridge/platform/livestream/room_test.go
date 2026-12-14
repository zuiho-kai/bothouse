package livestream

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

type fixtureSource func(context.Context, func(), func(Message)) error

func (fixtureSource) Name() string { return "fixture" }
func (fixtureSource) Room() string { return "123" }

func (f fixtureSource) Run(ctx context.Context, ready func(), emit func(Message)) error {
	return f(ctx, ready, emit)
}

type roomLifecycle struct {
	ready       chan core.Platform
	unavailable chan error
}

func (l roomLifecycle) OnPlatformReady(p core.Platform) {
	l.ready <- p
}

func (l roomLifecycle) OnPlatformUnavailable(_ core.Platform, err error) {
	l.unavailable <- err
}

func TestRoomDrainsAdmittedMessagesWhenSessionIsIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := fixtureSource(func(_ context.Context, ready func(), emit func(Message)) error {
			ready()
			emit(Message{ID: "unlisted", ViewerID: "stranger", Text: "not admitted", Kind: Gift})
			emit(Message{ID: "first", ViewerID: "trusted", ViewerName: "Viewer", Text: "/status"})
			emit(Message{ID: "repeat", ViewerID: "trusted", ViewerName: "New name", Text: "/STATUS"})
			emit(Message{ID: "cooldown", ViewerID: "trusted", Text: "other chat"})
			emit(Message{ID: "blocked", ViewerID: "trusted", Text: "blocked PHRASE", Kind: PaidChat})
			emit(Message{ID: "paid", ViewerID: "trusted", ViewerName: "Viewer", Text: "priority chat", Kind: PaidChat})
			return nil
		})
		room := NewRoom(src, Options{
			Queue:   Config{Capacity: 8, ViewerCooldown: 5 * time.Second, DuplicateWindow: 2 * time.Second, BlockedTerms: []string{"blocked phrase"}},
			Viewers: map[string]struct{}{"trusted": {}},
		})
		lifecycle := roomLifecycle{ready: make(chan core.Platform, 1), unavailable: make(chan error, 1)}
		room.SetLifecycleHandler(lifecycle)
		var busy atomic.Bool
		busy.Store(true)
		room.SetRoomSessionBusy(func(key string) bool {
			if key != "fixture:123" {
				t.Errorf("busy session = %q, want fixture:123", key)
			}
			return busy.Load()
		})
		messages := make(chan *core.Message, 8)
		if err := room.Start(func(p core.Platform, msg *core.Message) {
			if p != room {
				t.Errorf("handler platform = %v, want room", p)
			}
			messages <- msg
		}); err != nil {
			t.Fatal(err)
		}
		defer room.Stop()
		time.Sleep(time.Second)
		synctest.Wait()
		if len(messages) != 0 || len(lifecycle.unavailable) != 0 {
			t.Fatal("room dispatched or completed before the busy session became idle")
		}
		if len(lifecycle.ready) != 1 || <-lifecycle.ready != room {
			t.Fatal("room did not report ready")
		}

		busy.Store(false)
		time.Sleep(time.Second)
		synctest.Wait()
		if len(messages) != 2 {
			t.Fatalf("dispatched %d messages, want 2", len(messages))
		}
		for _, want := range []struct{ id, text, extra string }{
			{"paid", "priority chat", ""},
			{"first", "/status", "The viewer sent this message 2 times."},
		} {
			msg := <-messages
			if msg.MessageID != want.id || msg.Content != want.text || msg.ExtraContent != want.extra ||
				msg.SessionKey != "fixture:123" || msg.ChannelID != "123" || msg.Platform != "fixture" ||
				msg.UserID != "trusted" || msg.UserName != "Viewer" || !msg.Guest || !msg.GroupChat || !msg.Mentioned {
				t.Errorf("message = %+v, want %+v from trusted viewer", msg, want)
			}
		}
		if len(lifecycle.unavailable) != 1 || <-lifecycle.unavailable != nil {
			t.Fatal("normal stream end did not report unavailability")
		}
	})
}

func TestRoomAllowsPublicViewerWithAnIdentity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		room := NewRoom(fixtureSource(func(_ context.Context, ready func(), emit func(Message)) error {
			ready()
			emit(Message{ID: "anonymous", Text: "anonymous gift", Kind: Gift})
			emit(Message{ID: "public", ViewerID: "viewer", Text: "hello"})
			return nil
		}), Options{Queue: Config{Capacity: 2}, AllowAll: true})
		messages := make(chan *core.Message, 2)
		if err := room.Start(func(_ core.Platform, msg *core.Message) { messages <- msg }); err != nil {
			t.Fatal(err)
		}
		defer room.Stop()
		time.Sleep(time.Second)
		synctest.Wait()
		if len(messages) != 1 || (<-messages).MessageID != "public" {
			t.Fatal("public room must admit an identified viewer and discard the anonymous event")
		}
	})
}

func TestRoomReconnectBackoffAndPermanentFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		transient := errors.New("temporary failure")
		permanent := errors.New("invalid credentials")
		var attempts []time.Duration
		start := time.Now()
		src := fixtureSource(func(_ context.Context, ready func(), _ func(Message)) error {
			attempts = append(attempts, time.Since(start))
			switch len(attempts) {
			case 1:
				return RetryAfter(transient, 7*time.Second)
			case 2:
				return transient
			case 3:
				ready()
				return transient
			}
			return Permanent(permanent)
		})
		room := NewRoom(src, Options{Queue: Config{Capacity: 1}, Reconnect: true})
		lifecycle := roomLifecycle{ready: make(chan core.Platform, 4), unavailable: make(chan error, 5)}
		room.SetLifecycleHandler(lifecycle)
		if err := room.Start(func(core.Platform, *core.Message) {}); err != nil {
			t.Fatal(err)
		}
		defer room.Stop()
		time.Sleep(time.Minute)
		synctest.Wait()
		if want := []time.Duration{0, 7 * time.Second, 17 * time.Second, 22 * time.Second}; !slices.Equal(attempts, want) {
			t.Fatalf("attempts = %v, want %v", attempts, want)
		}
		if len(lifecycle.ready) != 1 || len(lifecycle.unavailable) != 4 {
			t.Fatalf("ready = %d, unavailable = %d", len(lifecycle.ready), len(lifecycle.unavailable))
		}
		for _, want := range []error{transient, transient, transient, permanent} {
			if got := <-lifecycle.unavailable; !errors.Is(got, want) {
				t.Errorf("unavailable = %v, want %v", got, want)
			}
		}
	})
}

func TestRoomStopCancelsSourceAndAllowsRestart(t *testing.T) {
	started := make(chan struct{}, 1)
	stopped := make(chan struct{}, 1)
	room := NewRoom(fixtureSource(func(ctx context.Context, ready func(), _ func(Message)) error {
		ready()
		started <- struct{}{}
		<-ctx.Done()
		stopped <- struct{}{}
		return ctx.Err()
	}), Options{Queue: Config{Capacity: 1}})
	lifecycle := roomLifecycle{ready: make(chan core.Platform, 1), unavailable: make(chan error, 1)}
	room.SetLifecycleHandler(lifecycle)
	for range 2 {
		if err := room.Start(func(core.Platform, *core.Message) {}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("room did not start")
		}
		if err := room.Start(func(core.Platform, *core.Message) {}); err == nil {
			t.Error("started an already running room")
		}
		if err := room.Stop(); err != nil {
			t.Fatal(err)
		}
		if len(stopped) != 1 || len(lifecycle.ready) != 1 || len(lifecycle.unavailable) != 0 {
			t.Fatal("Stop did not wait for source cancellation or reported unexpected unavailability")
		}
		<-stopped
		<-lifecycle.ready
	}
}

func TestRoomSingleBroadcastDoesNotReconnectAfterError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		failure := errors.New("source failed")
		attempts := 0
		room := NewRoom(fixtureSource(func(context.Context, func(), func(Message)) error {
			attempts++
			return failure
		}), Options{Queue: Config{Capacity: 1}})
		room.SetRoomSessionBusy(func(string) bool { return true })
		lifecycle := roomLifecycle{ready: make(chan core.Platform, 1), unavailable: make(chan error, 2)}
		room.SetLifecycleHandler(lifecycle)
		if err := room.Start(func(core.Platform, *core.Message) {}); err != nil {
			t.Fatal(err)
		}
		defer room.Stop()
		time.Sleep(time.Minute)
		synctest.Wait()
		if attempts != 1 || len(lifecycle.ready) != 0 || len(lifecycle.unavailable) != 1 || <-lifecycle.unavailable != failure {
			t.Fatalf("single broadcast did not stop after one attempt, attempts = %d", attempts)
		}
	})
}
