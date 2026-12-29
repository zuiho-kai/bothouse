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
	Disabled        [3]bool
	Priority        [3]string
	PaidCooldown    time.Duration
	GiftCooldown    time.Duration
	Capacity        int           // Maximum number of pending entries. Must be positive.
	ViewerCooldown  time.Duration // Minimum gap between queued chat messages from one viewer.
	DuplicateWindow time.Duration // Merge matching chat from one viewer within this time of its first arrival.
	BlockedTerms    []string      // Case-insensitive substrings tested after collapsing whitespace.
}

// Zero-value settings preserve the original paid/gift tier above ordinary chat.
func (cfg *Config) priority(kind Kind) int {
	switch cfg.Priority[kind] {
	case "low":
		return 0
	case "normal":
		return 1
	case "high":
		return 2
	}
	if kind == Chat {
		return 1
	}
	return 2
}

func (cfg *Config) cooldown(kind Kind) time.Duration {
	return [...]time.Duration{cfg.ViewerCooldown, cfg.PaidCooldown, cfg.GiftCooldown}[kind]
}

type viewerKey struct {
	id   string
	kind Kind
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
	cooldownEnd map[viewerKey]time.Time
	nextCleanup time.Time
}

// NewQueue creates a room queue. Zero durations disable their respective rules.
func NewQueue(cfg Config) (*Queue, error) {
	if cfg.Capacity <= 0 {
		return nil, fmt.Errorf("livestream queue capacity must be positive: %d", cfg.Capacity)
	}
	if cfg.ViewerCooldown < 0 || cfg.PaidCooldown < 0 || cfg.GiftCooldown < 0 || cfg.DuplicateWindow < 0 {
		return nil, fmt.Errorf("livestream queue windows must be nonnegative")
	}
	cfg.BlockedTerms = normalizedTerms(cfg.BlockedTerms)
	return newQueue(cfg), nil
}

func normalizedTerms(input []string) []string {
	terms := make([]string, 0, len(input))
	for _, term := range input {
		if term = normalizeText(term); term != "" {
			terms = append(terms, term)
		}
	}
	return terms
}

func newQueue(cfg Config) *Queue {
	return &Queue{
		config:      cfg,
		now:         time.Now,
		cooldownEnd: make(map[viewerKey]time.Time),
	}
}

func (cfg *Config) blocked(kind Kind, text string) bool {
	if cfg.Disabled[kind] {
		return true
	}
	for _, term := range cfg.BlockedTerms {
		if strings.Contains(text, term) {
			return true
		}
	}
	return false
}

// applyFilters keeps pending entries in arrival order. When shrinking, drop
// the oldest entries of the lowest priority first, in at most three passes.
func (q *Queue) applyFilters(cfg Config) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	for key := range q.cooldownEnd {
		if cfg.cooldown(key.kind) != q.config.cooldown(key.kind) {
			delete(q.cooldownEnd, key)
		}
	}
	q.config = cfg
	before := len(q.pending)
	q.pending = slices.DeleteFunc(q.pending, func(p pending) bool { return cfg.blocked(p.entry.Kind, p.normalized) })
	for priority := 0; len(q.pending) > cfg.Capacity && priority <= 2; priority++ {
		excess := len(q.pending) - cfg.Capacity
		q.pending = slices.DeleteFunc(q.pending, func(p pending) bool {
			if excess == 0 || cfg.priority(p.entry.Kind) != priority {
				return false
			}
			excess--
			return true
		})
	}
	return before - len(q.pending)
}

// The pending slice stays in arrival order for repeat detection and FIFO ties.
func (q *Queue) lowest() int {
	index := 0
	for i, item := range q.pending {
		if q.config.priority(item.entry.Kind) < q.config.priority(q.pending[index].entry.Kind) {
			index = i
		}
	}
	return index
}

func (q *Queue) Push(message Message) EnqueueResult {
	normalized := normalizeText(message.Text)
	if strings.TrimSpace(message.ViewerID) == "" || message.Kind > Gift || (normalized == "" && message.Kind != Gift) {
		return InvalidMessage
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.config.blocked(message.Kind, normalized) {
		return Blocked
	}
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
	}
	key := viewerKey{message.ViewerID, message.Kind}
	if now.Before(q.cooldownEnd[key]) {
		return CoolingDown
	}
	result := Queued
	if len(q.pending) == q.config.Capacity {
		index := q.lowest()
		victim := q.pending[index].entry.Kind
		incoming, lowest := q.config.priority(message.Kind), q.config.priority(victim)
		// Preserve rolling ordinary chat, but never displace an equal-priority paid message or gift.
		if incoming < lowest || (incoming == lowest && (message.Kind != Chat || victim != Chat)) {
			return Full
		}
		q.pending = slices.Delete(q.pending, index, index+1)
		result = QueuedAfterEviction
	}
	q.pending = append(q.pending, pending{
		entry:      Entry{Message: message, Count: 1},
		normalized: normalized,
		queuedAt:   now,
	})
	if cooldown := q.config.cooldown(message.Kind); cooldown > 0 {
		if !now.Before(q.nextCleanup) {
			for viewer, until := range q.cooldownEnd {
				if !now.Before(until) {
					delete(q.cooldownEnd, viewer)
				}
			}
			q.nextCleanup = now.Add(cooldown)
		}
		q.cooldownEnd[key] = now.Add(cooldown)
	}
	return result
}

// Pop takes the oldest message in the highest available priority.
func (q *Queue) Pop() (Entry, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.pending) == 0 {
		return Entry{}, false
	}
	index := 0
	for i, item := range q.pending {
		if q.config.priority(item.entry.Kind) > q.config.priority(q.pending[index].entry.Kind) {
			index = i
		}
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
