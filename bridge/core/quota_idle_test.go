package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type countingQuotaAgent struct {
	stubModelModeAgent
	calls   atomic.Int32
	account atomic.Value // login name read by the team writer
}

func (a *countingQuotaAgent) QuotaScope(string) (string, string) {
	a.calls.Add(1)
	return a.account.Load().(string), "account"
}

func readTeamQuota(t *testing.T, dir, name string) teamFile {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name+teamStatusFileExt))
	if err != nil {
		t.Fatal(err)
	}
	var f teamFile
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

// #3495: an unresolved Claude login runs a subprocess on every scope lookup.
// Exercise both real tickers, including the initial quota tick, without a CLI.
func TestIdleTeamSkipsQuotaLookups(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		// A prior cooldown leaves files behind even after expiry.
		peer := &Engine{dataDir: dir}
		quotaDomainsMu.Lock()
		peer.extendDomainLocked(quotaScope{Provider: "stub", Account: "old"}, time.Now().Add(-time.Hour))
		peer.extendDomainLocked(quotaScope{Provider: "other", Account: "active"}, time.Now().Add(time.Hour))
		quotaDomainsMu.Unlock()
		rm := &RelayManager{} // no unrelated balance watcher in the synctest clock
		var agents []*countingQuotaAgent
		for _, name := range []string{"one", "two"} {
			a := &countingQuotaAgent{}
			a.account.Store("unknown")
			e := NewEngine(name, a, nil, "", LangEnglish)
			defer e.cancel()
			e.dataDir = dir
			e.SetRelayManager(rm)
			e.SetTeam(dir, name, false)
			e.startQuotaCooling()
			agents = append(agents, a)
		}
		time.Sleep(10*teamPollInterval + time.Millisecond)
		synctest.Wait()
		for _, name := range []string{"one", "two"} {
			if f := readTeamQuota(t, dir, name); f.QuotaStatus != "unknown" || !f.CoolingUntil.IsZero() {
				t.Fatalf("unexpected idle heartbeat: %+v", f)
			}
		}
		if n := agents[0].calls.Load() + agents[1].calls.Load(); n != 0 {
			t.Fatalf("two idle roles, ten poll intervals: %d account lookups, want 0", n)
		}
	})
}

func TestTeamQuotaFollowsSharedCooldownAndLoginSwitch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		a := &countingQuotaAgent{}
		a.account.Store("first")
		e := NewEngine("reader", a, nil, "", LangEnglish)
		defer e.cancel()
		e.dataDir = dir
		e.SetTeam(dir, e.name, false)
		tick := func() teamFile {
			time.Sleep(teamPollInterval)
			synctest.Wait()
			return readTeamQuota(t, dir, e.name)
		}
		if f := tick(); f.QuotaStatus != "unknown" {
			t.Fatalf("before peer cooldown: %+v", f)
		}
		peer := NewEngine("peer", a, nil, "", LangEnglish)
		defer peer.cancel()
		peer.dataDir = dir
		scope := peer.quotaScopeFor(a, "")
		until := time.Now().Add(time.Hour)
		quotaDomainsMu.Lock()
		peer.extendDomainLocked(scope, until)
		quotaDomainsMu.Unlock()
		if f := tick(); f.QuotaStatus != "exhausted" || !f.CoolingUntil.Equal(until) {
			t.Fatalf("same account missed peer cooldown: %+v", f)
		}
		// Clearing only the unresolved guard must not clear the exact hold.
		quotaDomainsMu.Lock()
		peer.saveDomainLocked(quotaScope{Provider: scope.Provider}.key(), time.Time{})
		quotaDomainsMu.Unlock()
		if f := tick(); !f.CoolingUntil.Equal(until) {
			t.Fatalf("cleared guard hid a known hold: %+v", f)
		}
		a.account.Store("second")
		if f := tick(); f.QuotaStatus != "unknown" || !f.CoolingUntil.IsZero() {
			t.Fatalf("new login inherited previous cooldown: %+v", f)
		}
	})
}

type cachedCountingQuotaAgent struct {
	countingQuotaAgent
	refreshes atomic.Int32
}

func (agent *cachedCountingQuotaAgent) RefreshQuotaAccount() {
	agent.refreshes.Add(1)
}

func TestQuotaErrorRefreshDoesNotMovePreviousAccountHold(t *testing.T) {
	agent := &cachedCountingQuotaAgent{}
	agent.account.Store("first")
	engine := NewEngine("switch", agent, nil, "", LangEnglish)
	engine.dataDir = t.TempDir()
	t.Cleanup(engine.cancel)
	t.Cleanup(engine.waitQuotaUpdates)
	first := engine.quotaScopeFor(agent, "")
	agent.account.Store("second")
	engine.observeQuotaEventFor(Event{Type: EventError, Metadata: WithQuotaExhausted(nil, time.Now().Add(time.Hour).Format(time.RFC3339))}, "discord:one", nil, first)
	engine.waitQuotaUpdates()
	if agent.refreshes.Load() != 1 || engine.quotaCoolingFor(first).IsZero() || !engine.quotaCooling().IsZero() {
		t.Fatalf("refreshes=%d old=%v current=%v", agent.refreshes.Load(), engine.quotaCoolingFor(first), engine.quotaCooling())
	}
}

func (a *cachedCountingQuotaAgent) CachedQuotaScope(string) (string, string) {
	return a.account.Load().(string), "account"
}

func TestQuotaHeartbeatReusesKnownScopeWithoutQuery(t *testing.T) {
	now := time.Now()
	agent := &cachedCountingQuotaAgent{}
	agent.account.Store("known")
	engine := NewEngine("known", agent, nil, "", LangEnglish)
	defer engine.cancel()
	engine.SetRelayManager(&RelayManager{})
	scope := engine.quotaScopeFor(agent, "")
	engine.quotaState.ProbeStatus, engine.quotaState.ProbeScope = "available", scope.key()
	for range 30 {
		if _, status := teamQuotaAvailability(engine, now, time.Time{}, time.Time{}); status != "available" {
			t.Fatalf("heartbeat lost the cached observation: %s", status)
		}
		engine.quotaTick(now)
	}
	if got := agent.calls.Load(); got != 1 {
		t.Fatalf("idle ticks performed %d extra account lookups", got-1)
	}
}
