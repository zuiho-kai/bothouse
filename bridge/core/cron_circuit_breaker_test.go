package core

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestCronProjectNotFoundCircuitBreaks(t *testing.T) {
	dir := t.TempDir()
	store, err := NewCronStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	job := &CronJob{
		ID:          "missing-proj-1",
		Project:     "ghost-project",
		SessionKey:  "test:ch1",
		CronExpr:    "*/5 * * * *",
		Prompt:      "ping",
		Enabled:     true,
		Description: "missing project job",
		CreatedAt:   time.Now(),
	}
	if err := store.Add(job); err != nil {
		t.Fatal(err)
	}

	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("other", &stubAgent{}, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })
	cs := NewCronScheduler(store)
	cs.RegisterEngine("other", e)

	for i := 0; i < 6; i++ {
		snap := store.Get(job.ID)
		_ = cs.runJobWithWait(context.Background(), snap, false)
	}
	after := store.Get(job.ID)
	if !after.CircuitBroken {
		t.Fatalf("job should be circuit-broken after repeated project-not-found failures; got FailStreak=%d CircuitBroken=%v", after.FailStreak, after.CircuitBroken)
	}
	if after.FailStreak != cronProjectNotFoundTripStreak {
		t.Fatalf("FailStreak = %d, want %d (runs after circuit break must be skipped)", after.FailStreak, cronProjectNotFoundTripStreak)
	}

	// Registering the missing project and enabling/updating clears the breaker.
	cs.RegisterEngine("ghost-project", e)
	if ok := store.SetEnabled(job.ID, true); !ok {
		t.Fatal("SetEnabled returned false")
	}
	reset := store.Get(job.ID)
	if reset.CircuitBroken || reset.FailStreak != 0 || !reset.NextRetryAt.IsZero() {
		t.Fatalf("SetEnabled(true) did not clear circuit breaker state: %+v", reset)
	}
}

type cronTestPlatform struct {
	stubPlatformEngine
}

func (p *cronTestPlatform) Send(_ context.Context, _ any, _ string) error { return nil }
func (p *cronTestPlatform) ReconstructReplyCtx(_ string) (any, error)     { return "ctx", nil }

func TestCronConsecutiveFailuresBackoffAndCircuitBreak(t *testing.T) {
	dir := t.TempDir()
	store, err := NewCronStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	job := &CronJob{
		ID:          "bad-exec-1",
		Project:     "worker",
		SessionKey:  "test:ch1",
		CronExpr:    "*/5 * * * *",
		Exec:        "exit 1",
		Enabled:     true,
		Description: "always fails",
		CreatedAt:   time.Now(),
	}
	if err := store.Add(job); err != nil {
		t.Fatal(err)
	}

	p := &cronTestPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	e := NewEngine("worker", &stubAgent{}, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })
	cs := NewCronScheduler(store)
	cs.RegisterEngine("worker", e)

	// Drive consecutive failures up to backoff start.
	for i := 0; i < cronBackoffStartStreak; i++ {
		_ = cs.runJobWithWait(context.Background(), store.Get(job.ID), false)
	}
	afterBackoffStart := store.Get(job.ID)
	if afterBackoffStart.FailStreak != cronBackoffStartStreak {
		t.Fatalf("FailStreak after %d failures = %d, want %d", cronBackoffStartStreak, afterBackoffStart.FailStreak, cronBackoffStartStreak)
	}
	if afterBackoffStart.NextRetryAt.IsZero() || !afterBackoffStart.NextRetryAt.After(time.Now()) {
		t.Fatalf("expected NextRetryAt in the future after %d consecutive failures, got %v", cronBackoffStartStreak, afterBackoffStart.NextRetryAt)
	}

	// An immediate scheduled trigger while in backoff must be skipped.
	_ = cs.runJobWithWait(context.Background(), store.Get(job.ID), false)
	if got := store.Get(job.ID).FailStreak; got != cronBackoffStartStreak {
		t.Fatalf("scheduled trigger during backoff incremented FailStreak to %d, want %d", got, cronBackoffStartStreak)
	}

	// Advance past backoff window until circuit breaker trips at cronCircuitBreakStreak.
	for store.Get(job.ID).FailStreak < cronCircuitBreakStreak {
		cur := store.Get(job.ID)
		cur.NextRetryAt = time.Now().Add(-time.Minute)
		_ = cs.runJobWithWait(context.Background(), cur, false)
	}
	tripped := store.Get(job.ID)
	if !tripped.CircuitBroken {
		t.Fatalf("expected CircuitBroken=true at FailStreak=%d", tripped.FailStreak)
	}
	// Further scheduled triggers are skipped.
	_ = cs.runJobWithWait(context.Background(), store.Get(job.ID), false)
	if got := store.Get(job.ID).FailStreak; got != cronCircuitBreakStreak {
		t.Fatalf("FailStreak grew past circuit breaker to %d, want %d", got, cronCircuitBreakStreak)
	}

	// Updating the command resets the breaker so the fixed job runs again.
	if ok := store.Update(job.ID, "exec", "true"); !ok {
		t.Fatal("Update exec failed")
	}
	updated := store.Get(job.ID)
	if updated.CircuitBroken || updated.FailStreak != 0 || !updated.NextRetryAt.IsZero() {
		t.Fatalf("Update did not clear circuit breaker state: %+v", updated)
	}
	_ = cs.runJobWithWait(context.Background(), updated, false)
	final := store.Get(job.ID)
	if final.FailStreak != 0 || strings.TrimSpace(final.LastError) != "" {
		t.Fatalf("fixed job should succeed cleanly; got FailStreak=%d LastError=%q", final.FailStreak, final.LastError)
	}
}
