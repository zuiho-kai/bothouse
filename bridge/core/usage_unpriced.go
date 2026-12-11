package core

import (
	"log/slog"
	"sort"
	"time"
)

// unpricedLookback is how far back "in use" reaches when the bridge starts.
// 沿用已有配置：用量页默认看最近 7 天，这里取同一窗口。
const unpricedLookback = 7 * 24 * time.Hour

// UnpricedModel is a model in use that the price table has no row for.
type UnpricedModel struct {
	Model     string
	Responses int64  // responses in the ledger over the lookback; 0 = only configured
	PricedAs  string // the earlier version of its family whose rate stands in; "" = no rate at all
}

// UnpricedModels lists the models in use without a price row: those the ledger recorded
// between from and to, and the configured ones (a role's model, per-chat models, workspace
// and fallback models), which may not have run yet. A model the family rule prices at its
// previous version is listed too, with that version named.
func (l *UsageLedger) UnpricedModels(from, to time.Time, configured []string) []UnpricedModel {
	seen := map[string]int64{}
	for _, m := range configured {
		if m != "" {
			seen[m] += 0
		}
	}
	first := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, from.Location())
	for d := first; !d.After(to); d = d.AddDate(0, 0, 1) {
		day, err := l.readDay(d.Format("2006-01-02"))
		if err != nil {
			continue
		}
		for _, r := range day.Records {
			if r.Model != "" && r.Model != syntheticModel {
				seen[r.Model]++
			}
		}
	}
	var out []UnpricedModel
	for m, n := range seen {
		if _, ok := lookupPrice(l.prices, m); ok {
			continue
		}
		_, from, _ := familyPrice(l.prices, m)
		out = append(out, UnpricedModel{Model: m, Responses: n, PricedAs: from})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Model < out[j].Model })
	return out
}

// ReportUnpricedModels logs, once as the bridge starts, the models in use that have no
// price (#2838). Before, such a model was only found when a turn on it was charged at a
// guessed rate: gpt-6.2 ran for three days and had 16 turns stopped before anyone looked.
// It returns what it reported.
func ReportUnpricedModels(l *UsageLedger, configured []string, now time.Time) []UnpricedModel {
	if l == nil {
		return nil
	}
	list := l.UnpricedModels(now.Add(-unpricedLookback), now, configured)
	if len(list) == 0 {
		slog.Info("usage prices: every model in use has a price")
		return nil
	}
	var none, standIn []string
	for _, u := range list {
		if u.PricedAs == "" {
			none = append(none, u.Model)
		} else {
			standIn = append(standIn, u.Model+"="+u.PricedAs)
		}
	}
	slog.Warn("usage prices: models in use without a price; their cost is not shown and does not count towards a spend cap; add them to [usage_prices]",
		"no_price", none, "priced_as_previous_version", standIn, "count", len(list))
	return list
}
