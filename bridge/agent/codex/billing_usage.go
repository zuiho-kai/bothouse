package codex

import "github.com/chenhg5/cc-connect/core"

func (s *appServerSession) resetBillingTurn() {
	s.billingMu.Lock()
	defer s.billingMu.Unlock()
	s.billingTurn = codexTokenUsage{}
	s.billingKnown = false
}

// Total is cumulative across the thread, Last covers only the latest model call.
// On resume, exclude history before the first observed call. Subsequent updates
// use cumulative differences, so duplicate notifications cannot double count.
func (s *appServerSession) updateBilling(n appServerThreadTokenUsageNotification) {
	s.billingMu.Lock()
	defer s.billingMu.Unlock()
	total := n.TokenUsage.Total
	delta := n.TokenUsage.Last
	if old := s.billingTotal; old != nil {
		delta.InputTokens = max(0, total.InputTokens-old.InputTokens)
		delta.OutputTokens = max(0, total.OutputTokens-old.OutputTokens)
		delta.CachedInputTokens = max(0, total.CachedInputTokens-old.CachedInputTokens)
		delta.CacheWriteInputTokens = max(0, total.CacheWriteInputTokens-old.CacheWriteInputTokens)
		delta.ReasoningOutputTokens = max(0, total.ReasoningOutputTokens-old.ReasoningOutputTokens)
	}
	s.billingTotal = &total
	s.billingTurn.InputTokens += delta.InputTokens
	s.billingTurn.OutputTokens += delta.OutputTokens
	s.billingTurn.CachedInputTokens += delta.CachedInputTokens
	s.billingTurn.CacheWriteInputTokens += delta.CacheWriteInputTokens
	s.billingTurn.ReasoningOutputTokens += delta.ReasoningOutputTokens
	s.billingKnown = true
}

func (s *appServerSession) billingResult() core.Event {
	s.billingMu.Lock()
	defer s.billingMu.Unlock()
	evt := core.Event{Type: core.EventResult, SessionID: s.CurrentSessionID(), Done: true}
	if s.billingKnown {
		s.billingTurn.applyBilling(&evt)
	}
	return evt
}

// Codex reports inclusive totals. Next adds the two cache buckets to the
// uncached input, while reasoning stays a breakdown of output.
func (u codexTokenUsage) applyBilling(evt *core.Event) {
	evt.InputTokens = max(0, u.InputTokens-u.CachedInputTokens-u.CacheWriteInputTokens)
	evt.CacheReadInputTokens = u.CachedInputTokens
	evt.CacheCreationInputTokens = u.CacheWriteInputTokens
	evt.OutputTokens = u.OutputTokens
	evt.ReasoningOutputTokens = u.ReasoningOutputTokens
	evt.UsageKnown = true
}
