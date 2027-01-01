package codex

import "testing"

func TestBillingUsageExcludesHistoryAndDuplicateNotifications(t *testing.T) {
	s := &appServerSession{}
	s.threadID.Store("thread")
	s.resetBillingTurn()
	var n appServerThreadTokenUsageNotification
	n.TokenUsage.Total = codexTokenUsage{InputTokens: 10000, OutputTokens: 1000, CachedInputTokens: 8000, CacheWriteInputTokens: 500, ReasoningOutputTokens: 400}
	n.TokenUsage.Last = codexTokenUsage{InputTokens: 100, OutputTokens: 10, CachedInputTokens: 80, CacheWriteInputTokens: 6, ReasoningOutputTokens: 4}
	s.updateBilling(n)
	s.updateBilling(n)
	n.TokenUsage.Total.InputTokens += 200
	n.TokenUsage.Total.OutputTokens += 20
	n.TokenUsage.Total.CachedInputTokens += 160
	n.TokenUsage.Total.CacheWriteInputTokens += 8
	n.TokenUsage.Total.ReasoningOutputTokens += 6
	s.updateBilling(n)
	e := s.billingResult()
	if !e.UsageKnown || e.InputTokens != 46 || e.OutputTokens != 30 || e.CacheReadInputTokens != 240 || e.CacheCreationInputTokens != 14 || e.ReasoningOutputTokens != 10 {
		t.Fatalf("%+v", e)
	}
	s.resetBillingTurn()
	n.TokenUsage.Total.InputTokens += 50
	n.TokenUsage.Total.OutputTokens += 5
	s.updateBilling(n)
	e = s.billingResult()
	if e.InputTokens != 50 || e.OutputTokens != 5 {
		t.Fatalf("second turn %+v", e)
	}
}
