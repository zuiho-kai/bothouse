package livestream

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestQueueFiltersAllMessageKinds(t *testing.T) {
	terms := []string{"  BLOCK  this ", "屏蔽词", " "}
	queue := newTestQueue(t, Config{Capacity: 3, BlockedTerms: terms, ViewerCooldown: time.Minute})
	terms[0] = "mutated"

	for _, kind := range []Kind{Chat, PaidChat, Gift} {
		assertPush(t, queue, Message{ViewerID: "viewer", Text: "Please bLoCk\t THIS here", Kind: kind}, Blocked)
	}
	assertPush(t, queue, Message{ViewerID: "viewer", Text: "含有屏蔽词", Kind: Chat}, Blocked)
	assertPush(t, queue, Message{ViewerID: "viewer", Text: " "}, InvalidMessage)
	assertPush(t, queue, Message{Text: "Hi"}, InvalidMessage)
	assertPush(t, queue, Message{ViewerID: "viewer", Text: "Hi", Kind: Gift + 1}, InvalidMessage)

	message := Message{ViewerID: "viewer", Text: "Hi!"}
	assertPush(t, queue, message, Queued)
	assertPop(t, queue, Entry{Message: message, Count: 1})
	assertEmpty(t, queue)
}

func TestQueueMergesDuplicatesAndEnforcesViewerCooldown(t *testing.T) {
	queue := newTestQueue(t, Config{Capacity: 4, ViewerCooldown: 5 * time.Second, DuplicateWindow: 2 * time.Second})
	now := time.Unix(100, 0)
	queue.now = func() time.Time { return now }
	first := Message{ID: "first", ViewerID: "alex", ViewerName: "Alex", Text: "Hello  there!"}
	repeat := Message{ID: "repeat", ViewerID: "alex", ViewerName: "new display name", Text: "  HELLO\tthere!  "}
	otherViewer := Message{ViewerID: "sam", Text: repeat.Text}
	otherText := Message{ViewerID: "alex", Text: "One more thing"}
	assertPush(t, queue, first, Queued)

	now = now.Add(time.Second)
	assertPush(t, queue, repeat, Merged)
	assertPush(t, queue, otherViewer, Queued)
	assertPush(t, queue, otherText, CoolingDown)
	now = now.Add(time.Second)
	assertPush(t, queue, repeat, CoolingDown)
	assertPop(t, queue, Entry{Message: first, Count: 2})
	assertPop(t, queue, Entry{Message: otherViewer, Count: 1})

	now = now.Add(3 * time.Second)
	assertPush(t, queue, otherText, Queued)
	assertPop(t, queue, Entry{Message: otherText, Count: 1})
	assertEmpty(t, queue)
}

func TestQueuePriorityAndOverflow(t *testing.T) {
	queue := newTestQueue(t, Config{Capacity: 3, ViewerCooldown: time.Minute})
	first := Message{ViewerID: "first", Text: "Older chat"}
	second := Message{ViewerID: "second", Text: "Newer chat"}
	paid := Message{ViewerID: "first", Text: "Paid question", Kind: PaidChat}
	gift := Message{ViewerID: "first", Kind: Gift}
	assertPush(t, queue, first, Queued)
	assertPush(t, queue, paid, Queued)
	assertPush(t, queue, second, Queued)
	assertPush(t, queue, gift, QueuedAfterEviction)
	assertPush(t, queue, paid, QueuedAfterEviction)
	assertPush(t, queue, Message{ViewerID: "third", Text: "Ordinary chat"}, Full)
	assertPush(t, queue, gift, Full)

	assertPop(t, queue, Entry{Message: paid, Count: 1})
	assertPop(t, queue, Entry{Message: gift, Count: 1})
	assertPop(t, queue, Entry{Message: paid, Count: 1})
	assertEmpty(t, queue)
}

func TestQueueDropsOldestOrdinaryChatAndKeepsFIFO(t *testing.T) {
	queue := newTestQueue(t, Config{Capacity: 3})
	paid := Message{ViewerID: "viewer", Text: "Paid message", Kind: PaidChat}
	first := Message{ViewerID: "viewer", Text: "First"}
	second := Message{ViewerID: "viewer", Text: "Second"}
	third := Message{ViewerID: "viewer", Text: "Third"}
	assertPush(t, queue, first, Queued)
	assertPush(t, queue, paid, Queued)
	assertPush(t, queue, second, Queued)
	assertPush(t, queue, third, QueuedAfterEviction)
	assertPop(t, queue, Entry{Message: paid, Count: 1})
	assertPop(t, queue, Entry{Message: second, Count: 1})
	assertPop(t, queue, Entry{Message: third, Count: 1})
	assertEmpty(t, queue)
}

func TestQueueCustomPriorityAndCooldown(t *testing.T) {
	cfg, err := ParseQueueOptions("twitch", map[string]any{
		"chat_priority": "normal", "paid_priority": "low", "gift_priority": "high", "queue_capacity": 3,
		"paid_cooldown": "5s", "gift_cooldown": "2s", "viewer_cooldown": "0s",
	})
	if err != nil {
		t.Fatal(err)
	}
	q := newTestQueue(t, cfg)
	now := time.Now()
	q.now = func() time.Time { return now }
	chat := Message{ViewerID: "a", Text: "ordinary"}
	paid := Message{ViewerID: "a", Text: "paid", Kind: PaidChat}
	gift := Message{ViewerID: "a", Text: "gift", Kind: Gift}
	assertPush(t, q, paid, Queued)
	assertPush(t, q, chat, Queued)
	assertPush(t, q, gift, Queued)
	assertPush(t, q, paid, CoolingDown)
	assertPush(t, q, gift, CoolingDown)
	now = now.Add(2 * time.Second)
	next := gift
	next.Text = "second"
	assertPush(t, q, next, QueuedAfterEviction)
	now = now.Add(3 * time.Second)
	assertPush(t, q, paid, Full)
	got := q.snapshot()
	if len(got) != 3 || got[0].Text != "gift" || got[1].Text != "second" || got[2].Text != "ordinary" {
		t.Fatalf("monitor order %+v", got)
	}
	for _, m := range []Message{gift, next, chat} {
		assertPop(t, q, Entry{Message: m, Count: 1})
	}
	assertPush(t, q, paid, Queued)
}

func TestQueueEqualPrioritiesFollowArrival(t *testing.T) {
	q := newTestQueue(t, Config{Capacity: 3, Priority: [3]string{"normal", "normal", "normal"}})
	messages := []Message{{ViewerID: "v", Text: "first"}, {ViewerID: "v", Kind: Gift}, {ViewerID: "v", Kind: PaidChat, Text: "third"}}
	for _, m := range messages {
		assertPush(t, q, m, Queued)
	}
	for _, m := range messages {
		assertPop(t, q, Entry{Message: m, Count: 1})
	}
	for key, value := range map[string]any{"gift_priority": "invalid", "paid_disabled": "no", "chat_disabled": 1, "paid_cooldown": "-1s", "gift_cooldown": "later"} {
		if _, err := ParseQueueOptions("test", map[string]any{key: value}); err == nil {
			t.Errorf("accepted invalid %s", key)
		}
	}
}

func TestQueueConcurrentChatBurst(t *testing.T) {
	const capacity = 8
	const viewers = 100
	queue := newTestQueue(t, Config{Capacity: capacity, ViewerCooldown: time.Minute})
	paid := Message{ViewerID: "supporter", Text: "A question", Kind: PaidChat}
	assertPush(t, queue, paid, Queued)
	var producers sync.WaitGroup
	for i := range viewers {
		producers.Go(func() {
			message := Message{ViewerID: fmt.Sprint(i), Text: "Hi"}
			if got := queue.Push(message); got != Queued && got != QueuedAfterEviction {
				t.Errorf("first chat from viewer %d returned %v", i, got)
			}
			if got := queue.Push(message); got != CoolingDown {
				t.Errorf("immediate repeat from viewer %d returned %v, want cooldown", i, got)
			}
		})
	}
	producers.Wait()
	assertPop(t, queue, Entry{Message: paid, Count: 1})
	for i := 1; i < capacity; i++ {
		if entry, ok := queue.Pop(); !ok || entry.Kind != Chat || entry.Count != 1 {
			t.Fatalf("entry %d = %+v, %t, want a single chat", i, entry, ok)
		}
	}
	assertEmpty(t, queue)
}

func TestQueueRejectsInvalidConfig(t *testing.T) {
	for _, cfg := range []Config{{}, {Capacity: 1, ViewerCooldown: -1}, {Capacity: 1, DuplicateWindow: -1}} {
		if _, err := NewQueue(cfg); err == nil {
			t.Errorf("NewQueue(%+v) succeeded, want configuration error", cfg)
		}
	}
}

func newTestQueue(t *testing.T, config Config) *Queue {
	t.Helper()
	queue, err := NewQueue(config)
	if err != nil {
		t.Fatal(err)
	}
	return queue
}

func assertPush(t *testing.T, queue *Queue, message Message, want EnqueueResult) {
	t.Helper()
	if got := queue.Push(message); got != want {
		t.Fatalf("Push(%+v) = %v, want %v", message, got, want)
	}
}

func assertPop(t *testing.T, queue *Queue, want Entry) {
	t.Helper()
	if got, ok := queue.Pop(); !ok || got != want {
		t.Fatalf("Pop() = %+v, %t, want %+v", got, ok, want)
	}
}

func assertEmpty(t *testing.T, queue *Queue) {
	t.Helper()
	if entry, ok := queue.Pop(); ok {
		t.Fatalf("Pop() = %+v, want empty queue", entry)
	}
}
