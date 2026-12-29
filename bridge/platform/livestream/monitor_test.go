package livestream

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestFailedReplyKeepsChatConnected(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		room := NewRoom(fixtureSource(func(ctx context.Context, ready func(), emit func(Message)) error {
			ready()
			emit(Message{ViewerID: "first", Text: "hello"})
			emit(Message{ViewerID: "next", Text: "@main second"})
			emit(Message{ViewerID: "last", Text: "@unknown hello"})
			<-ctx.Done()
			return ctx.Err()
		}), Options{AllowAll: true, Queue: Config{Capacity: 3}, PublicPets: []string{"main"}})
		attempts := 0
		if err := startFixture(t, room, func(context.Context, PublicReply) error {
			attempts++
			if attempts == 1 {
				return errors.New("delivery failed")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		defer room.Stop()
		time.Sleep(time.Second)
		synctest.Wait()
		if s := room.LivestreamStatus(); s.State != "connected" || s.Received != 3 || s.Dropped != 1 || s.Failed != 1 || s.Replied != 1 || s.Current != nil {
			t.Fatalf("bad status %+v", s)
		}
		if attempts != 2 {
			t.Fatalf("got %d reply attempts, want 2", attempts)
		}
	})
}

func TestMonitorRefreshPreservesPriorityQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts, active := 0, 0
		room := NewRoom(fixtureSource(func(ctx context.Context, ready func(), emit func(Message)) error {
			attempts++
			active++
			defer func() { active-- }()
			if active != 1 {
				t.Error("overlapping subscriptions")
			}
			ready()
			if attempts == 1 {
				emit(Message{ViewerID: "private", Text: "not admitted"})
				emit(Message{ViewerID: "ok", Text: "blocked"})
				emit(Message{ViewerID: "ok", Text: "ordinary"})
				emit(Message{ViewerID: "ok", Text: "ordinary"})
				emit(Message{ViewerID: "ok", Text: "priority", Kind: PaidChat})
			}
			<-ctx.Done()
			return ctx.Err()
		}), Options{Viewers: map[string]struct{}{"ok": {}}, Queue: Config{Capacity: 2, BlockedTerms: []string{"blocked"}, DuplicateWindow: time.Second}})
		if err := startFixture(t, room, func(ctx context.Context, _ PublicReply) error { <-ctx.Done(); return ctx.Err() }); err != nil {
			t.Fatal(err)
		}
		defer room.Stop()
		synctest.Wait()
		s := room.LivestreamStatus()
		if s.Received != 5 || s.LastEvent == 0 || s.Dropped != 2 || s.Merged != 1 || s.Capacity != 2 || len(s.Pending) != 2 || s.Pending[0].Text != "priority" || s.Pending[1].Count != 2 {
			t.Fatalf("queue %+v", s)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if err := room.RefreshLivestream(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		s = room.LivestreamStatus()
		if attempts != 2 || s.Refreshes != 1 || s.State != "connected" || s.Received != 5 || s.Current == nil || s.Current.Kind != "paid" || len(s.Pending) != 1 || s.Pending[0].Text != "ordinary" {
			t.Fatalf("after refresh %+v", s)
		}
		room.ReportPollRetry(errors.New("sensitive URL"))
		if s := room.LivestreamStatus(); s.State != "connecting" || s.Problem != "network" {
			t.Fatal(s)
		}
		room.ReportPollRetry(nil)
		if s := room.LivestreamStatus(); s.State != "connected" || s.Problem != "" {
			t.Fatal(s)
		}
	})
}

func TestLiveFiltersApplyDuringActiveReply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var emit func(Message)
		room := NewRoom(fixtureSource(func(ctx context.Context, ready func(), send func(Message)) error {
			ready()
			emit = send
			<-ctx.Done()
			return ctx.Err()
		}), Options{AllowAll: true, Queue: Config{Capacity: 6}})
		release := make(chan struct{})
		if err := startFixture(t, room, func(ctx context.Context, _ PublicReply) error {
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}); err != nil {
			t.Fatal(err)
		}
		defer room.Stop()
		synctest.Wait()
		emit(Message{ViewerID: "v", Text: "active"})
		time.Sleep(time.Second)
		synctest.Wait()
		emit(Message{ViewerID: "v", Text: "normal"})
		emit(Message{ViewerID: "v", Text: "paid", Kind: PaidChat})
		emit(Message{ViewerID: "v", Text: "Block ME", Kind: Gift})
		emit(Message{ViewerID: "v", Text: "first gift", Kind: Gift})
		f := room.options.Queue.Filters()
		f.BlockedTerms = []string{"block   me"}
		f.Chat.Disabled = true
		f.Paid.Priority = "low"
		f.QueueCapacity = 2
		room.ApplyLivestreamFilters(*f)
		emit(Message{ViewerID: "v", Text: "disabled"})
		s := room.LivestreamStatus()
		if s.Current == nil || s.Current.Text != "active" || s.Capacity != 2 || s.Dropped != 3 || len(s.Pending) != 2 || s.Pending[0].Text != "first gift" || s.Pending[1].Text != "paid" {
			t.Fatalf("after applying filters %+v", s)
		}
		f.QueueCapacity = 1
		f.Gift.Cooldown = "5s"
		room.ApplyLivestreamFilters(*f)
		s = room.LivestreamStatus()
		if s.Dropped != 4 || len(s.Pending) != 1 || s.Pending[0].Text != "first gift" {
			t.Fatalf("capacity reduction %+v", s)
		}
		close(release)
		time.Sleep(time.Second)
		synctest.Wait()
		if s = room.LivestreamStatus(); s.Replied != 2 || s.Failed != 0 || s.Current != nil || len(s.Pending) != 0 {
			t.Fatalf("expected active reply and surviving gift to finish %+v", s)
		}
		emit(Message{ViewerID: "v", Text: "new gift", Kind: Gift})
		time.Sleep(time.Second)
		synctest.Wait()
		emit(Message{ViewerID: "v", Text: "during cooldown", Kind: Gift})
		time.Sleep(time.Second)
		synctest.Wait()
		if s = room.LivestreamStatus(); s.Replied != 3 || s.Dropped != 5 {
			t.Fatalf("gift cooldown %+v", s)
		}
	})
}

func TestRefreshTerminalListenerAndStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		waiting, release := make(chan struct{}), make(chan struct{})
		room := NewRoom(fixtureSource(func(ctx context.Context, ready func(), _ func(Message)) error {
			attempts++
			if attempts == 1 {
				return Permanent(errors.New("secret"))
			}
			ready()
			<-ctx.Done()
			close(waiting)
			<-release
			return ctx.Err()
		}), Options{Queue: Config{Capacity: 1}, Reconnect: true})
		if err := startFixture(t, room, discardBroadcast); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s := room.LivestreamStatus(); s.State != "disconnected" || s.Problem != "network" {
			t.Fatal(s)
		}
		if err := room.RefreshLivestream(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s := room.LivestreamStatus(); attempts != 2 || s.State != "connected" || s.Problem != "" {
			t.Fatal(s)
		}
		done := make(chan error, 1)
		go func() { done <- room.Stop() }()
		<-waiting
		// The worker is still exiting. A poll must not block or let refresh
		// start another subscription during shutdown.
		room.LivestreamStatus()
		if room.RefreshLivestream() == nil || room.Start(nil) == nil {
			t.Error("allowed a restart during shutdown")
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if room.RefreshLivestream() == nil {
			t.Fatal("restarted a stopped platform")
		}
		if s := room.LivestreamStatus(); s.State != "disconnected" || s.Current != nil {
			t.Fatalf("after stop: %+v", s)
		}
	})
}
