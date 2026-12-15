package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// admissionQuotaScope checks the requested target even before an idle turn can
// apply its queued switch. It does not mutate a running conversation.
func (e *Engine) admissionQuotaScope(agent Agent, keys ...string) quotaScope {
	if agent == e.agent {
		for i := len(keys) - 1; i >= 0; i-- {
			if keys[i] != "" {
				agent, _ = e.sessionContextForKey(keys[i])
				break
			}
		}
	}
	model := modelOf(agent)
	for _, key := range keys {
		if m := e.sessionModelFor(key); m != "" {
			model = m
		}
	}
	e.modelSwitchMu.Lock()
	for _, key := range keys {
		if p, ok := e.pendingSwitch[key]; ok && p.Model != "" {
			model = p.Model
		}
	}
	e.modelSwitchMu.Unlock()
	scope := e.quotaScopeFor(agent, model)
	e.capMu.Lock()
	legacy := e.quotaUntil.After(time.Now())
	e.capMu.Unlock()
	if !legacy {
		return scope
	}
	verified := e.quotaVerified(scope.key())
	if verified {
		return scope
	}
	// Migration cannot guess which old model exhausted the role-level record.
	// Only a measured target report can release this target from that record.
	ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
	defer cancel()
	var report *UsageReport
	var err error
	if r, ok := agent.(ModelUsageReporter); ok {
		report, err = r.GetUsageForModel(ctx, model)
	} else if r, ok := agent.(UsageReporter); ok && model == modelOf(agent) {
		report, err = r.GetUsage(ctx)
	}
	if err != nil || report == nil {
		return scope
	}
	scope = e.quotaScopeFor(agent, model)
	if report.QuotaGroup != "" {
		scope.Group = report.QuotaGroup
	}
	measured := false
	for _, b := range report.Buckets {
		if report.QuotaGroup != "" && b.QuotaGroup != report.QuotaGroup {
			continue
		}
		if b.LimitReached {
			e.observeQuotaUsageFor(report, "", scope)
			return scope
		}
		for _, w := range b.Windows {
			if !quotaWindowApplies(w, scope) {
				continue
			}
			if w.UsedPercent >= 100 {
				e.observeQuotaUsageFor(report, "", scope)
				return scope
			}
			measured = true
		}
	}
	if measured {
		key := scope.key()
		e.quotaVerifiedMu.Lock()
		if e.quotaState.Verified == nil {
			e.quotaState.Verified = map[string]bool{}
		}
		e.quotaState.Verified[key] = true
		e.quotaVerifiedMu.Unlock()
		e.updateQuotaState(e.saveQuotaLocked)
		e.recordQuotaProbeFor(scope, "available")
	}
	return scope
}

// QuotaScopeProvider supplies provider evidence, not a guess based on different
// model IDs. Empty Group means the sharing boundary is unknown: use the whole
// account conservatively. Account must identify the credential source, not a role.
// Account "unknown" means identity resolution failed: retain the provider's
// known cooldowns until an account can be attributed again.
type QuotaScopeProvider interface {
	QuotaScope(model string) (account, group string)
}

type cachedQuotaScopeProvider interface {
	CachedQuotaScope(model string) (account, group string)
}

type quotaAccountRefresher interface {
	RefreshQuotaAccount()
}

// quotaScope is captured before a turn/probe; a later switch must not attribute
// its delayed result to the new provider. Only its digest is persisted.
type quotaScope struct {
	Provider string
	Account  string
	Group    string
}

func quotaWindowApplies(window UsageWindow, scope quotaScope) bool {
	// An account-only scope has no proven model boundary (for example a
	// provider default alias). It cannot discard a possibly applicable limit.
	return scope.Group == "account" || window.QuotaGroup == "" || window.QuotaGroup == "account" || window.QuotaGroup == scope.Group
}

func (s quotaScope) accountScope() quotaScope {
	s.Group = "account"
	return s
}

func (s quotaScope) key() string {
	b, _ := json.Marshal(s)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// Provider guards cover all accounts at one endpoint. Determining the
// endpoint must not itself run an account query.
func quotaProvider(agent Agent, model string) (string, *ProviderConfig) {
	if agent == nil {
		return "unconfigured", nil
	}
	if sw, ok := agent.(ProviderSwitcher); ok {
		if p := sw.GetActiveProvider(); p != nil {
			return agent.Name() + "/" + p.BaseURL, p
		}
	}
	var parts []string
	if json.Unmarshal([]byte(model), &parts) == nil && len(parts) == 2 {
		return agent.Name() + "/" + parts[0], nil
	}
	return agent.Name(), nil
}

func (e *Engine) quotaScopeFor(agent Agent, model string) quotaScope {
	if agent == nil {
		agent = e.agent
	}
	provider, p := quotaProvider(agent, model)
	return resolveQuotaScope(agent, model, provider, p, false)
}

func resolveQuotaScope(agent Agent, model, provider string, p *ProviderConfig, cached bool) quotaScope {
	home, _ := os.UserHomeDir()
	s := quotaScope{Provider: provider, Account: home, Group: "account"}
	var account, group string
	if resolver, ok := agent.(cachedQuotaScopeProvider); ok && cached {
		account, group = resolver.CachedQuotaScope(model)
	} else if resolver, ok := agent.(QuotaScopeProvider); ok {
		account, group = resolver.QuotaScope(model)
	}
	if account != "" {
		s.Account = account
	}
	if group != "" {
		s.Group = group
	}
	// A config with no credentials uses the CLI login above. Hashing an
	// empty entry would give every login the previous account's cooldown.
	if p != nil && (p.APIKey != "" || p.BaseURL != "" || len(p.Env) != 0 || len(p.CodexHTTPHeaders) != 0) {
		identity, _ := json.Marshal(struct {
			Key     string
			Env     map[string]string
			Headers map[string]string
		}{p.APIKey, p.Env, p.CodexHTTPHeaders})
		s.Account = string(identity)
		// A native-login model pool says nothing about a third-party API key.
		s.Group = "account"
	}
	return s
}

// Multiple conversations/roles can consume one account. Serialize read/merge/
// write in the bridge process so a shorter concurrent deadline cannot win.
var quotaDomainsMu sync.Mutex

func (e *Engine) domainUntilLocked(key string) time.Time {
	until, _ := domainRecordLocked(e.dataDir, e.quotaDomains, key)
	return until
}

func domainRecordLocked(dir string, domains map[string]time.Time, key string) (time.Time, bool) {
	until, found := domains[key]
	if dir == "" {
		return until, found
	}
	b, err := os.ReadFile(filepath.Join(dir, "quota-domains", key+".json"))
	if err == nil {
		var saved time.Time
		if err = json.Unmarshal(b, &saved); err == nil {
			until = saved
		}
	}
	if err != nil && !os.IsNotExist(err) {
		slog.Error("quota domain: read failed", "error", err)
	}
	return until, found || !os.IsNotExist(err)
}

func (e *Engine) saveDomainLocked(key string, until time.Time) {
	if e.quotaDomains == nil {
		e.quotaDomains = map[string]time.Time{}
	}
	e.quotaDomains[key] = until
	if e.dataDir == "" {
		return
	}
	path := filepath.Join(e.dataDir, "quota-domains", key+".json")
	b, err := json.Marshal(until)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0700)
	}
	if err == nil {
		err = AtomicWriteFile(path, b, 0600)
	}
	if err != nil {
		slog.Error("quota domain: persist failed", "error", err)
	}
}

// quotaCoolingFor answers "is this scope cooling down right now", reading the clock
// itself. A caller that also prints how long is left must use quotaCoolingForAt with
// one instant: checking a few microseconds early and formatting a few microseconds
// late turned a deadline that had just passed into 「大约还要 0s」
// (复核 2026-11-06 观察①：20 万次里 7 次).
func (e *Engine) quotaCoolingFor(scope quotaScope) time.Time {
	return e.quotaCoolingForAt(scope, time.Now())
}

// quotaCoolingForAt is quotaCoolingFor with the clock supplied by the caller, so the
// "is it still cooling" decision and the text derived from it come from one instant.
func (e *Engine) quotaCoolingForAt(scope quotaScope, now time.Time) time.Time {
	if until := e.quotaCoolingDeadlineFor(scope); until.After(now) {
		return until
	}
	return time.Time{}
}

// quotaCoolingDeadlineFor is the single read of "how long is this scope still
// cooling for". It takes the latest of the three records admission has always
// consulted: the exact domain, the provider guard an unresolved identity falls
// back to, and the legacy role-level deadline (exempt for a scope a positive
// probe verified).
//
// Both admission (quotaCoolingForAt) and the takeover hold in quotaTick call it.
// The hold used to read only the first of the three, so it could hand the lead
// back while admission still reported a cooldown: an identity lookup that failed
// leaves this scope's own domain empty, and a peer with a known identity then
// pushes the same pool past this role's deadline, which raises only the guard
// (#269).
//
// It only reads. Refreshing and persisting a caller's own deadline stays with
// that caller, so this stays a query. The caller must not hold quotaDomainsMu,
// quotaVerifiedMu or capMu.
func (e *Engine) quotaCoolingDeadlineFor(scope quotaScope) time.Time {
	quotaDomainsMu.Lock()
	until := e.domainUntilLocked(scope.key())
	if account := e.domainUntilLocked(scope.accountScope().key()); account.After(until) {
		until = account
	}
	if scope.Account == "unknown" {
		// An identity lookup failure is not evidence of a different allowance.
		// This persisted guard also covers a restart with no identity cache.
		guard := quotaScope{Provider: scope.Provider}.key()
		if known := e.domainUntilLocked(guard); known.After(until) {
			until = known
		}
	}
	quotaDomainsMu.Unlock()
	// Old role-only records have no trustworthy model/account attribution.
	// Retain them until expiry; a positive target probe may exempt only its scope.
	exempt := e.quotaVerified(scope.key())
	e.capMu.Lock()
	if !exempt && e.quotaUntil.After(until) {
		until = e.quotaUntil
	}
	e.capMu.Unlock()
	return until
}

// extendDomainLocked keeps both admission views in sync for every extension.
// The caller holds quotaDomainsMu; clearing an exact domain is separate.
func (e *Engine) extendDomainLocked(scope quotaScope, until time.Time) time.Time {
	key := scope.key()
	if old := e.domainUntilLocked(key); old.After(until) {
		until = old
	}
	e.saveDomainLocked(key, until)
	// Only unresolved identities consult this summary. Known independent
	// accounts and pools continue to use their own exact domain above.
	guard := quotaScope{Provider: scope.Provider}.key()
	if old := e.domainUntilLocked(guard); until.After(old) {
		e.saveDomainLocked(guard, until)
	}
	return until
}

// quotaWindowLabel names the allowance a usage window measures, so the cooldown
// log says whether a 5-hour or a weekly limit ran out (11-11 17:15 a role went
// into a two-day cooldown and nobody could tell which window it came from).
func quotaWindowLabel(w UsageWindow) string {
	switch {
	case w.WindowSeconds == 5*3600:
		return "5h"
	case w.WindowSeconds == 7*24*3600:
		return "weekly"
	case w.WindowSeconds > 0:
		return (time.Duration(w.WindowSeconds) * time.Second).String()
	case w.Name != "":
		return w.Name
	}
	return "unknown"
}

// recordQuotaWindowFor is recordQuotaFor with the source of the deadline named:
// which window (5h, weekly, …) or which signal (error text, capacity backoff).
func (e *Engine) recordQuotaWindowFor(scope quotaScope, until time.Time, session, window string) {
	if window == "" {
		window = "unspecified"
	}
	if !until.After(time.Now()) {
		return
	}
	key := scope.key()
	quotaDomainsMu.Lock()
	e.extendDomainLocked(scope, until)
	quotaDomainsMu.Unlock()
	if session != "" {
		session = teamChatKey(session)
	}
	// Admission reads the domain written above. quotaState only drives
	// quotaTick, so it may be applied after quotaTick releases quotaMu.
	e.updateQuotaState(func() {
		// A deferred update can land after a newer one: take the domain's
		// current deadline, which only an exact recovery clears.
		quotaDomainsMu.Lock()
		latest := e.domainUntilLocked(key)
		quotaDomainsMu.Unlock()
		if !latest.After(time.Now()) {
			return
		}
		prevUntil := e.quotaState.Until
		e.quotaState.Scope = key
		e.quotaState.Until = latest
		e.quotaState.ProbeRound = 0
		e.quotaState.NextProbeAt = time.Time{}
		previous := e.quotaState.ProbeStatus
		e.quotaState.ProbeStatus = "exhausted"
		e.quotaState.ProbeScope = key
		if session != "" {
			e.quotaState.Session = session
		}
		e.saveQuotaLocked()
		// The recorded status is the log's own subject, not a hidden field: an
		// operator diagnosing a cooldown can tell a provider-reported exhaustion
		// (this path) from a probe that could not measure anything ("unknown")
		// or one that measured a reset ("available"). Only the transition is
		// logged, so repeated exhaustion reports do not repeat the line.
		// A later report that moves the deadline (a weekly window after a 5h one)
		// is logged too, with the window that moved it.
		if previous != e.quotaState.ProbeStatus || !prevUntil.Equal(latest) {
			slog.Info("quota cooldown: provider reported exhaustion",
				"project", e.name, "probe_status", e.quotaState.ProbeStatus,
				"provider", scope.Provider, "account", scope.Account, "group", scope.Group,
				"window", window, "reset_at", until, "cooling_until", e.quotaState.Until)
		}
	})
}

// quotaAnswered holds the scopes a real turn has answered under since their last
// quota error. The usage panel can show a window at 100% while the provider keeps
// answering; the answer is the truth, the panel reading is not (11-16: every
// reply cleared the cooldown and the footer's panel read recorded it again one
// second later, six times, each one moving the lead and the work away).
// Entries follow the cooldown domains: shared by every engine on one data
// directory, per engine without one.
var (
	quotaAnsweredMu sync.Mutex
	quotaAnswered   = map[quotaAnsweredKey]bool{}
)

type quotaAnsweredKey struct {
	dir    string
	engine *Engine
	scope  string
}

func (e *Engine) quotaAnsweredKeys(scope quotaScope) [2]quotaAnsweredKey {
	k := quotaAnsweredKey{dir: e.dataDir}
	if e.dataDir == "" {
		k.engine = e
	}
	own, account := k, k
	own.scope, account.scope = scope.key(), scope.accountScope().key()
	return [2]quotaAnsweredKey{own, account}
}

// setQuotaAnswered records (true) or forgets (false) that scope and its account
// were answered by a real turn.
func (e *Engine) setQuotaAnswered(scope quotaScope, answered bool) {
	quotaAnsweredMu.Lock()
	defer quotaAnsweredMu.Unlock()
	for _, k := range e.quotaAnsweredKeys(scope) {
		if answered {
			quotaAnswered[k] = true
		} else {
			delete(quotaAnswered, k)
		}
	}
}

// quotaAnsweredFor reports whether a real turn answered under scope or its
// account and no quota error has come since.
func (e *Engine) quotaAnsweredFor(scope quotaScope) bool {
	quotaAnsweredMu.Lock()
	defer quotaAnsweredMu.Unlock()
	for _, k := range e.quotaAnsweredKeys(scope) {
		if quotaAnswered[k] {
			return true
		}
	}
	return false
}

// recoverQuotaFor ends scope's cooldown because a real turn under it just got an
// answer. It clears the records admission reads, so the next message is not
// turned away; quotaTick sees those records clear and finishes the recovery
// (lead, notice). The answer is also remembered (quotaAnswered), so a usage
// panel still reading 100% does not record the cooldown again; only a quota
// error from the provider does, and it forgets the answer first. The answer
// also supplies positive availability evidence when the scope was not cooling.
func (e *Engine) recoverQuotaFor(scope quotaScope) {
	now := time.Now()
	key := scope.key()
	e.setQuotaAnswered(scope, true)
	quotaDomainsMu.Lock()
	cooling := false
	if e.domainUntilLocked(key).After(now) {
		e.saveDomainLocked(key, time.Time{})
		cooling = true
	}
	if account := scope.accountScope().key(); account != key && e.domainUntilLocked(account).After(now) {
		e.saveDomainLocked(account, time.Time{})
		cooling = true
	}
	if scope.Account == "unknown" {
		// An unresolved identity is held by the provider guard; the answer
		// came from that same unresolved account, so the guard ends with it.
		guard := quotaScope{Provider: scope.Provider}.key()
		if e.domainUntilLocked(guard).After(now) {
			e.saveDomainLocked(guard, time.Time{})
			cooling = true
		}
	}
	quotaDomainsMu.Unlock()
	e.capMu.Lock()
	legacy := e.quotaUntil.After(now)
	e.capMu.Unlock()
	if legacy && !e.quotaVerified(key) {
		// The role-level record cannot name the account it came from; an
		// answer exempts this scope the same way a positive probe does.
		e.quotaVerifiedMu.Lock()
		if e.quotaState.Verified == nil {
			e.quotaState.Verified = map[string]bool{}
		}
		e.quotaState.Verified[key] = true
		e.quotaVerifiedMu.Unlock()
		cooling = true
	}
	if cooling {
		slog.Info("quota cooldown: provider answered, cooldown cleared", "project", e.name)
	}
	e.recordQuotaProbeFor(scope, "available")
}

// recordQuotaProbeFor keeps evidence in the existing quota record. ProbeScope
// is separate from Scope: Scope owns a pending takeover, which an answer under
// another model/account must not relabel. No deadline is invented for unknown
// usage or exhaustion without a provider reset.
func (e *Engine) recordQuotaProbeFor(scope quotaScope, status string) {
	e.updateQuotaState(func() {
		key := scope.key()
		if status == "available" && (!e.quotaCoolingFor(scope).IsZero() ||
			(e.quotaState.Scope == key && e.quotaState.Until.After(time.Now()))) {
			// The takeover tick finishes a pending recovery. Until then its
			// existing exhausted verdict must survive a peer extending the pool.
			return
		}
		if e.quotaState.ProbeScope == key && e.quotaState.ProbeStatus == status {
			return
		}
		e.quotaState.ProbeScope, e.quotaState.ProbeStatus = key, status
		if status != "exhausted" {
			e.quotaState.CronTrialAt = time.Time{} // the next exhausted period starts its trial interval afresh
		}
		e.saveQuotaLocked()
	})
}

// #3495: launching a CLI to identify an account cannot change the team
// status without a probe, a legacy hold or a possible shared cooldown.
// extendDomainLocked raises the provider guard on every extension, including
// a peer's. A cleared guard (zero) can still hide a known account's hold
// after an unresolved login answered, so only skip absent or expired guards.
func teamQuotaAvailability(e *Engine, now, capacity, legacy time.Time) (time.Time, string) {
	e.quotaMu.Lock()
	status := e.quotaState.ProbeStatus
	e.quotaMu.Unlock()
	model := modelOf(e.agent)
	provider, p := quotaProvider(e.agent, model)
	quotaDomainsMu.Lock()
	guard, found := domainRecordLocked(e.dataDir, e.quotaDomains, quotaScope{Provider: provider}.key())
	quotaDomainsMu.Unlock()
	if legacy.After(now) || status == "available" || status == "exhausted" || (found && (guard.IsZero() || guard.After(now))) {
		return e.quotaAvailabilityFor(resolveQuotaScope(e.agent, model, provider, p, true), now)
	}
	if capacity.After(now) {
		return capacity, "exhausted"
	}
	return unprobedQuotaAvailability(e.agent)
}

// quotaAvailabilityFor is the shared dispatch predicate for team publication
// and automatic selection. Passing a reset deadline does not prove recovery.
func (e *Engine) quotaAvailabilityFor(scope quotaScope, now time.Time) (time.Time, string) {
	until := e.quotaCoolingForAt(scope, now)
	e.capMu.Lock()
	if e.capUntil.After(now) && e.capUntil.After(until) {
		until = e.capUntil
	}
	e.capMu.Unlock()
	if !until.IsZero() {
		return until, "exhausted"
	}
	e.quotaMu.Lock()
	status, evidence := e.quotaState.ProbeStatus, e.quotaState.ProbeScope
	if evidence == "" {
		evidence = e.quotaState.Scope // legacy probe records already carried Scope
	}
	e.quotaMu.Unlock()
	if evidence == scope.key() && (status == "available" || status == "exhausted") {
		return time.Time{}, status
	}
	return unprobedQuotaAvailability(e.agent)
}

func unprobedQuotaAvailability(agent Agent) (time.Time, string) {
	// A backend that says it cannot report usage (DSH and other ACP agents) never gets a probe, so "unknown"
	// would stay forever and no lead would hand it work (#1662). Only a real failure (cooling above) says otherwise.
	if c, ok := agent.(UsageCapability); ok && !c.SupportsUsageReporting() {
		return time.Time{}, "available"
	}
	return time.Time{}, "unknown"
}

func (e *Engine) quotaVerified(key string) bool {
	e.quotaVerifiedMu.Lock()
	defer e.quotaVerifiedMu.Unlock()
	return e.quotaState.Verified[key]
}

// updateQuotaState runs fn under quotaMu without waiting for it. The caller may
// hold a task lock that quotaTick (holding quotaMu) is waiting for; blocking here
// deadlocked the bridge on 2026-11-04. When quotaMu is busy, fn runs as soon as
// it is free, in a separate goroutine.
func (e *Engine) updateQuotaState(fn func()) {
	if e.quotaMu.TryLock() {
		defer e.quotaMu.Unlock()
		fn()
		return
	}
	e.quotaUpdates.Add(1)
	go func() {
		defer e.quotaUpdates.Done()
		e.quotaMu.Lock()
		defer e.quotaMu.Unlock()
		fn()
	}()
}

// The session's effective model includes CLI-pinned and per-channel overrides.
func (e *Engine) quotaScopeOfSession(agent Agent, session AgentSession) quotaScope {
	model := modelOf(agent)
	if getter, ok := session.(interface{ GetModel() string }); ok && getter.GetModel() != "" {
		model = getter.GetModel()
	}
	return e.quotaScopeFor(agent, model)
}

// quotaProbeExhausted reports whether the recorded verdict for scope is
// "exhausted", whether or not a reset time came with it. quotaCoolingFor only
// sees a deadline; a provider that gives none (Grok) leaves the verdict alone.
func quotaProbeExhausted(e *Engine, scope quotaScope) bool {
	e.quotaMu.Lock()
	defer e.quotaMu.Unlock()
	return e.quotaState.ProbeStatus == "exhausted" && e.quotaState.ProbeScope == scope.key()
}

// cronQuotaTrialInterval: how often a role that cannot be probed gets one
// scheduled run through an exhausted verdict, to find out if quota is back.
const cronQuotaTrialInterval = time.Hour

// cronQuotaTrial decides, for a prompt cron job held by an exhausted verdict of
// scope, whether this run is the trial. Only an agent quotaTick cannot probe gets
// one (the same test quotaTick uses): a role with no usage query has no other way
// to learn the quota is back. The check and the stamp are one step under quotaMu,
// so jobs due in the same minute release one run, not one each. The stamp is in
// the saved record, so a restart does not release a trial early. The first held
// call only starts the interval: the turn that found the quota gone is just now.
// An answered trial ends the verdict through recoverQuotaFor; a failed one leaves
// it, and the next trial is an interval later.
func cronQuotaTrial(e *Engine, scope quotaScope, now time.Time) bool {
	if _, reportsUsage := e.agent.(UsageReporter); e.quotaProbeFn != nil || (reportsUsage && usageReporterAvailable(e.agent)) {
		return false
	}
	e.quotaMu.Lock()
	defer e.quotaMu.Unlock()
	st := &e.quotaState
	if st.ProbeStatus != "exhausted" || st.ProbeScope != scope.key() {
		return false
	}
	if st.CronTrialAt.IsZero() || st.CronTrialAt.After(now) {
		st.CronTrialAt = now
		e.saveQuotaLocked()
		return false
	}
	if now.Sub(st.CronTrialAt) < cronQuotaTrialInterval {
		return false
	}
	st.CronTrialAt = now
	e.saveQuotaLocked()
	return true
}
