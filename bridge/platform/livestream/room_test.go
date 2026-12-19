package livestream

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

type fixtureModel struct{}

func (fixtureModel) RoundTrip(request *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(request.Body)
	if err != nil {
		return nil, err
	}
	text := "Public response"
	if strings.Contains(string(body), `"content":"tool request"`) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"do not broadcast","tool_calls":[{}]}}]}`))}, nil
	}
	if strings.Contains(string(body), `"content":"hello"`) {
		text = "Public greeting"
	}
	if strings.Contains(string(body), "前一位主持人") {
		text = "Public co-host follow-up"
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"` + text + `"}}]}`))}, nil
}

func startFixture(t *testing.T, room *Room, broadcast Broadcast) error {
	if room.options.Broadcast == nil {
		room.options.Model = LocalModel{Name: "fixture", Port: 1234}
		room.options.Broadcast = broadcast
		original := publicHTTP
		publicHTTP = &http.Client{Transport: fixtureModel{}}
		t.Cleanup(func() { publicHTTP = original })
	}
	return room.Start(func(core.Platform, *core.Message) { t.Error("viewer reached a privileged engine") })
}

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

func (l roomLifecycle) OnPlatformReady(room core.Platform) {
	l.ready <- room
}

func (l roomLifecycle) OnPlatformUnavailable(_ core.Platform, err error) {
	l.unavailable <- err
}

func discardBroadcast(context.Context, PublicReply) error { return nil }

func TestRoomRoutesPublicMentionsToSelectedPet(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		room := NewRoom(fixtureSource(func(_ context.Context, ready func(), emit func(Message)) error {
			ready()
			emit(Message{ViewerID: "first", Text: "@other hello"})
			emit(Message{ViewerID: "second", Text: "@unknown hello"})
			emit(Message{ViewerID: "third", Text: "hello"})
			emit(Message{ViewerID: "fourth", Text: "@main, hello"})
			emit(Message{ViewerID: "fifth", Text: "@other @main @other discuss together"})
			return nil
		}), Options{Queue: Config{Capacity: 5}, AllowAll: true, PublicPets: []string{"main", "other"}})
		var pets []string
		var texts []string
		if err := startFixture(t, room, func(_ context.Context, reply PublicReply) error {
			pets = append(pets, reply.Pet)
			texts = append(texts, reply.Text)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		defer room.Stop()
		time.Sleep(time.Second)
		synctest.Wait()
		if !slices.Equal(pets, []string{"other", "main", "main", "other", "main"}) {
			t.Fatalf("public reply consumers = %q", pets)
		}
		if texts[4] != "Public co-host follow-up" {
			t.Fatalf("co-host did not receive the preceding public reply: %q", texts)
		}
	})
}

func TestRoomDrainsAdmittedMessagesToPublicBroadcast(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := fixtureSource(func(_ context.Context, ready func(), emit func(Message)) error {
			ready()
			emit(Message{ID: "unlisted", ViewerID: "stranger", Text: "not admitted", Kind: Gift})
			emit(Message{ID: "first", ViewerID: "trusted", ViewerName: "Viewer", Text: "/status"})
			emit(Message{ID: "repeat", ViewerID: "trusted", ViewerName: "New name", Text: "/STATUS"})
			emit(Message{ID: "cooldown", ViewerID: "trusted", Text: "other chat"})
			emit(Message{ID: "blocked", ViewerID: "trusted", Text: "blocked PHRASE", Kind: PaidChat})
			emit(Message{ID: "paid", ViewerID: "trusted", ViewerName: "Viewer", Text: "hello", Kind: PaidChat})
			return nil
		})
		room := NewRoom(src, Options{
			Queue:   Config{Capacity: 8, ViewerCooldown: 5 * time.Second, DuplicateWindow: 2 * time.Second, BlockedTerms: []string{"blocked phrase"}},
			Viewers: map[string]struct{}{"trusted": {}},
		})
		lifecycle := roomLifecycle{ready: make(chan core.Platform, 1), unavailable: make(chan error, 1)}
		room.SetLifecycleHandler(lifecycle)
		messages := make(chan PublicReply, 8)
		resume := make(chan struct{})
		if err := startFixture(t, room, func(ctx context.Context, reply PublicReply) error {
			messages <- reply
			select {
			case <-resume:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}); err != nil {
			t.Fatal(err)
		}
		defer room.Stop()
		time.Sleep(time.Second)
		synctest.Wait()
		if len(messages) != 1 || len(lifecycle.unavailable) != 0 {
			t.Fatal("room must wait for the current public broadcast")
		}
		if len(lifecycle.ready) != 1 || <-lifecycle.ready != room {
			t.Fatal("room did not report ready")
		}

		close(resume)
		time.Sleep(time.Second)
		synctest.Wait()
		if len(messages) != 2 {
			t.Fatalf("dispatched %d messages, want 2", len(messages))
		}
		if first := <-messages; first.Text != "Public greeting" {
			t.Errorf("expected paid greeting first, got %+v", first)
		}
		if second := <-messages; second.Text != "Public response" {
			t.Errorf("expected safe default for slash command, got %+v", second)
		}
		if len(lifecycle.unavailable) != 1 || <-lifecycle.unavailable != nil {
			t.Fatal("normal stream end did not report unavailability")
		}
	})
}

func TestRoomKeepsListeningAfterRejectedToolCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		room := NewRoom(fixtureSource(func(_ context.Context, ready func(), emit func(Message)) error {
			ready()
			emit(Message{ViewerID: "first", Text: "tool request"})
			emit(Message{ViewerID: "second", Text: "hello"})
			return nil
		}), Options{Queue: Config{Capacity: 2}, AllowAll: true})
		var replies []string
		if err := startFixture(t, room, func(_ context.Context, reply PublicReply) error {
			replies = append(replies, reply.Text)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		defer room.Stop()
		time.Sleep(time.Second)
		synctest.Wait()
		if !slices.Equal(replies, []string{"Public greeting"}) {
			t.Fatalf("public replies after rejected tool call: %q", replies)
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
		messages := make(chan PublicReply, 2)
		if err := startFixture(t, room, func(_ context.Context, reply PublicReply) error {
			messages <- reply
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		defer room.Stop()
		time.Sleep(time.Second)
		synctest.Wait()
		if len(messages) != 1 || (<-messages).Text != "Public greeting" {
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
		if err := startFixture(t, room, discardBroadcast); err != nil {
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
		if err := startFixture(t, room, discardBroadcast); err != nil {
			t.Fatal(err)
		}
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("room did not start")
		}
		if err := startFixture(t, room, discardBroadcast); err == nil {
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
		lifecycle := roomLifecycle{ready: make(chan core.Platform, 1), unavailable: make(chan error, 2)}
		room.SetLifecycleHandler(lifecycle)
		if err := startFixture(t, room, discardBroadcast); err != nil {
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
