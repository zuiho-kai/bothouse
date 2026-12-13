package core

import (
	"context"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

// ---- bridge-wide model aliases ([model_aliases] in config.toml) ----
//
// A short name the user types in /model (and `model set`, th give --model) that stands for a full
// model ID, e.g. astra = "gpt-6.3-astra". It works for every role, including agents with no
// bridge-side provider (codex on its own login / a local proxy), whose /model otherwise passes
// unknown names to the upstream as typed. When a model generation changes, only this table
// changes. An alias wins over a provider's own per-model alias and over a listed model of the
// same name.

var modelAliases atomic.Pointer[map[string]string]

// SetModelAliases replaces the alias table (keys matched case-insensitively). Each config load
// and reload calls it.
func SetModelAliases(aliases map[string]string) {
	m := make(map[string]string, len(aliases))
	for k, v := range aliases {
		k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
		if k != "" && v != "" {
			m[k] = v
		}
	}
	modelAliases.Store(&m)
}

// configuredModelAlias: the model ID input stands for in [model_aliases], if any.
func configuredModelAlias(input string) (string, bool) {
	m := modelAliases.Load()
	if m == nil {
		return "", false
	}
	target, ok := (*m)[strings.ToLower(strings.TrimSpace(input))]
	return target, ok
}

// modelNotFoundRE: the upstream has no such model. new-api relays answer a name no channel serves
// with code model_not_found and 「分组 X 下模型 Y 无可用渠道」, sent as HTTP 503, so the status
// alone made it look like a temporary failure: three re-sends and a cooldown, again and again,
// for a name that will never work (12-12: /model astra, ~20 minutes of 503s). Bare 「无可用渠道」
// is not enough: CC Switch says 「所有供应商已熔断，无可用渠道」 while its breaker is open, which
// clears in a minute and must stay retryable.
var modelNotFoundRE = regexp.MustCompile(`(?i)model_not_found|下模型\s*\S{1,80}\s*无可用渠道|模型不存在|unknown model|no such model|model\W{1,3}\S{1,80}\W{0,3} does not exist`)

func isModelNotFoundError(msg string) bool {
	return modelNotFoundRE.MatchString(msg)
}

// IsModelNotFoundError is isModelNotFoundError for agents: codex ends the turn on the first
// "will retry" notice that says the model does not exist, instead of after its own 5 re-sends.
func IsModelNotFoundError(msg string) bool { return isModelNotFoundError(msg) }

// ModelProber is optional for agents that can ask their upstream whether a model ID exists.
// /model and `model set` use it only for a name that is neither an alias nor in the agent's list,
// so listed names never pay for a probe (12-12: a codex behind CC Switch has no upstream model
// list, and a wrong name was only found after codex's silent re-sends had tripped CC Switch's
// circuit breaker for every channel).
type ModelProber interface {
	// ProbeModel sends the smallest request for model. notFound is true only when the upstream
	// says the model does not exist; any other answer or error leaves the switch to go ahead.
	ProbeModel(ctx context.Context, model string) (notFound bool, detail string)
}

// upstreamLacksModel: the agent's upstream says it has no model by this name.
func upstreamLacksModel(ctx context.Context, agent any, model string) (string, bool) {
	p, ok := agent.(ModelProber)
	if !ok || strings.TrimSpace(model) == "" {
		return "", false
	}
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	notFound, detail := p.ProbeModel(pctx, model)
	return detail, notFound
}

func modelOptionNames(options []ModelOption) string {
	names := make([]string, 0, len(options))
	for _, o := range options {
		names = append(names, o.Name)
	}
	return strings.Join(names, ", ")
}
