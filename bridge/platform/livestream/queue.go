// Package livestream filters and queues viewer events before an adapter sends
// them to an agent. Each queue belongs to one livestream room.
package livestream

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

type Kind uint8

const (
	Chat Kind = iota
	PaidChat
	Gift
)

// Message is a viewer event normalized by a livestream adapter.
type Message struct {
	ID         string
	ViewerID   string
	ViewerName string
	Text       string
	Kind       Kind
}

// Entry retains the first message. Count includes the original and any merged repeats.
type Entry struct {
	Message
	Count int
}

type Config struct {
	Capacity        int           // Maximum number of pending entries. Must be positive.
	ViewerCooldown  time.Duration // Minimum gap between queued chat messages from one viewer.
	DuplicateWindow time.Duration // Merge matching chat from one viewer within this time of its first arrival.
	BlockedTerms    []string      // Case-insensitive substrings tested after collapsing whitespace.
}

type EnqueueResult uint8

const (
	InvalidMessage EnqueueResult = iota
	Blocked
	Merged
	CoolingDown
	Full
	Queued
	QueuedAfterEviction
)

type pending struct {
	entry      Entry
	normalized string
	queuedAt   time.Time
}

// Queue permits concurrent producers and consumption. Consumers call Pop when
// ready to handle another entry. Entries leave in FIFO order within each priority.
type Queue struct {
	config Config
	now    func() time.Time

	mu          sync.Mutex
	pending     []pending
	cooldownEnd map[string]time.Time
	nextCleanup time.Time
}

// NewQueue creates a room queue. Zero durations disable their respective rules.
func NewQueue(cfg Config) (*Queue, error) {
	if cfg.Capacity <= 0 {
		return nil, fmt.Errorf("livestream queue capacity must be positive: %d", cfg.Capacity)
	}
	if cfg.ViewerCooldown < 0 || cfg.DuplicateWindow < 0 {
		return nil, fmt.Errorf("livestream queue windows must be nonnegative")
	}
	terms := make([]string, 0, len(cfg.BlockedTerms))
	for _, term := range cfg.BlockedTerms {
		if term = normalizeText(term); term != "" {
			terms = append(terms, term)
		}
	}
	cfg.BlockedTerms = terms
	return newQueue(cfg), nil
}

func newQueue(cfg Config) *Queue {
	return &Queue{
		config:      cfg,
		now:         time.Now,
		cooldownEnd: make(map[string]time.Time),
	}
}

// Push filters all viewer events. Only ordinary chat is merged or subject to
// viewer cooldowns. On overflow, a new entry can replace the oldest ordinary
// chat, and a queue filled with priority entries rejects further arrivals.
func (q *Queue) Push(message Message) EnqueueResult {
	normalized := normalizeText(message.Text)
	if strings.TrimSpace(message.ViewerID) == "" || message.Kind > Gift || (normalized == "" && message.Kind != Gift) {
		return InvalidMessage
	}
	for _, term := range q.config.BlockedTerms {
		if strings.Contains(normalized, term) {
			return Blocked
		}
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	now := q.now()
	if message.Kind == Chat {
		for i := len(q.pending) - 1; i >= 0; i-- {
			item := &q.pending[i]
			if now.Sub(item.queuedAt) >= q.config.DuplicateWindow {
				break
			}
			if item.entry.Kind == Chat && item.entry.ViewerID == message.ViewerID && item.normalized == normalized {
				item.entry.Count++
				return Merged
			}
		}
		if now.Before(q.cooldownEnd[message.ViewerID]) {
			return CoolingDown
		}
	}

	result := Queued
	if len(q.pending) == q.config.Capacity {
		oldestChat := slices.IndexFunc(q.pending, func(item pending) bool { return item.entry.Kind == Chat })
		if oldestChat == -1 {
			return Full
		}
		q.pending = slices.Delete(q.pending, oldestChat, oldestChat+1)
		result = QueuedAfterEviction
	}
	q.pending = append(q.pending, pending{
		entry:      Entry{Message: message, Count: 1},
		normalized: normalized,
		queuedAt:   now,
	})
	if message.Kind == Chat && q.config.ViewerCooldown > 0 {
		if !now.Before(q.nextCleanup) {
			for viewer, until := range q.cooldownEnd {
				if !now.Before(until) {
					delete(q.cooldownEnd, viewer)
				}
			}
			q.nextCleanup = now.Add(q.config.ViewerCooldown)
		}
		q.cooldownEnd[message.ViewerID] = now.Add(q.config.ViewerCooldown)
	}
	return result
}

// Pop takes the oldest paid chat or gift first, then the oldest ordinary chat.
func (q *Queue) Pop() (Entry, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.pending) == 0 {
		return Entry{}, false
	}
	index := slices.IndexFunc(q.pending, func(item pending) bool { return item.entry.Kind != Chat })
	if index == -1 {
		index = 0
	}
	entry := q.pending[index].entry
	q.pending = slices.Delete(q.pending, index, index+1)
	return entry, true
}

func normalizeText(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(text), " "))
}

func (q *Queue) empty() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.pending) == 0
}
