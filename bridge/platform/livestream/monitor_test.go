package livestream

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestDeliveryReceiptsAreScopedToBroadcast(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		room := &Room{}
		entry := displayEntry(Entry{Message: Message{Text: "same"}})
		result := make(chan string, 1)
		room.delivery(t.Context(), entry, "main", "accepted", func(context.Context) string { return <-result })
		snapshot := room.LivestreamStatus()
		room.delivery(t.Context(), entry, "main", "accepted", func(context.Context) string { return "played" })
		synctest.Wait()
		if rows := room.LivestreamStatus().Deliveries; rows[0].State != "played" || rows[1].State != "accepted" || snapshot.Deliveries[0].State != "accepted" {
			t.Fatalf("crossed receipts %+v", rows)
		}
		room.resetStatus(newQueue(Config{Capacity: 3}), "next")
		room.delivery(t.Context(), entry, "main", "accepted", nil)
		result <- "voiceError"
		synctest.Wait()
		if rows := room.LivestreamStatus().Deliveries; len(rows) != 1 || rows[0].State != "accepted" {
			t.Fatalf("stale receipt %+v", rows)
		}
	})
}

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
		rows := room.LivestreamStatus().Deliveries
		if len(rows) != 2 || rows[0].Message.Text != "@main second" || rows[0].State != "accepted" || rows[1].State != "stageError" {
			t.Fatalf("wrong delivery history %+v", rows)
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
