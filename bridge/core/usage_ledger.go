package core

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TokenPrice is an estimate per million tokens, in the configured currency.
// Input excludes cache reads and writes; reasoning is included in output.
type TokenPrice struct {
	Input      float64 `json:"input" toml:"input"`
	Output     float64 `json:"output" toml:"output"`
	CacheRead  float64 `json:"cache_read" toml:"cache_read"`
	CacheWrite float64 `json:"cache_write" toml:"cache_write"`
}

// Validate rejects prices that cannot be used for finite, nonnegative estimates.
func (p TokenPrice) Validate() error {
	for _, v := range []float64{p.Input, p.Output, p.CacheRead, p.CacheWrite} {
		if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("token prices must be finite and nonnegative")
		}
	}
	return nil
}

type UsageRecord struct {
	SessionID  string    `json:"session_id,omitempty"`
	Member     string    `json:"member,omitempty"`
	Time       time.Time `json:"time"`
	Role       string    `json:"role"`
	Model      string    `json:"model"`
	Input      int64     `json:"input_tokens"`
	Output     int64     `json:"output_tokens"`
	CacheRead  int64     `json:"cache_read_tokens"`
	CacheWrite int64     `json:"cache_write_tokens"`
	Known      bool      `json:"usage_known"`
	// Key identifies one model response in its source log (for example
	// "claudecode:<message.id>"). Upsert replaces a record with the same key,
	// so re-reading a log never counts a response twice.
	Key string `json:"key,omitempty"`
}
type UsageAggregate struct {
	Member     string `json:"member,omitempty"`
	Date       string `json:"date,omitempty"`
	Hour       int    `json:"hour"`
	Role       string `json:"role,omitempty"`
	Model      string `json:"model,omitempty"`
	Input      int64  `json:"input_tokens"`
	Output     int64  `json:"output_tokens"`
	CacheRead  int64  `json:"cache_read_tokens"`
	CacheWrite int64  `json:"cache_write_tokens"`
	Total      int64  `json:"total_tokens"`
	Responses  int64  `json:"responses"` // model requests in the CLI logs
	// Replies counts the role's replies posted to chat (bridge session
	// history); filled by the usage API for daily, hourly and roles rows.
	Replies       int64    `json:"replies"`
	Unknown       int64    `json:"unknown_usage_responses"`
	EstimatedCost *float64 `json:"estimated_cost,omitempty"`
	Unpriced      int64    `json:"unpriced_responses"`
}
type usageDay struct {
	Records []UsageRecord    `json:"records"`
	Buckets []UsageAggregate `json:"buckets"`
}
type UsageLedger struct {
	mu     sync.Mutex // serializes writers only; readers rely on atomic rename
	dir    string
	prices map[string]TokenPrice
	turns  usageTurnsCache
}

// UsagePricesWithDefaults returns the built-in rates (defaultUsagePrices) overlaid
// with the configured ones; a configured model always wins.
func UsagePricesWithDefaults(configured map[string]TokenPrice) map[string]TokenPrice {
	p := make(map[string]TokenPrice, len(defaultUsagePrices)+len(configured))
	for k, v := range defaultUsagePrices {
		p[k] = v
	}
	for k, v := range configured {
		p[k] = v
	}
	return p
}

// priceSuffixes are trailing id segments that name a variant of a priced model
// without changing its rate (date stamps, preview/trial markers, provider
// variants, agent effort tiers). They are trimmed only when the remaining id
// has a price. The effort tiers (-medium/-high/-low/-max/-minimal/-xhigh/
// -none/-thinking/-1m) come from the Devin CLI catalog, which appends the
// effort or variant tier to the base model id ("claude-fable-5-2-medium",
// "swe-2-high"); the tokens are still the base model's (#2071).
var priceSuffixes = []string{"-trial", "-preview", "-latest", "-exp", "-free", "-n",
	"-minimal", "-xhigh", "-medium", "-high", "-low", "-none", "-max", "-thinking", "-1m"}

// usagePriceProviders are live price sources registered by agent packages from
// init(). An agent that can enumerate its own catalog (the Devin CLI's
// `models list --format json` names every variant's rate, including paid tiers
// like -lightning/-fast/-priority that no suffix rule can derive) reports its
// rates this way instead of growing hand-keyed default rows (#2071 follow-up).
// Providers run when the static table misses and must be safe for concurrent
// use; they are consulted with the raw model id and every stripped form of it.
//
// A nil value means the catalog lists the id but gives no usable rate (a paid
// tier with no cost summary). Such an id is authoritative too: lookup reports
// it unpriced instead of stripping suffixes down to a base model's estimate —
// "swe-2-max" listed as paid must never be charged at "swe-2"'s $0 (#2073).
var usagePriceProviders []func() map[string]*TokenPrice
var usagePriceProvidersMu sync.RWMutex

// RegisterUsagePriceProvider adds a live price source. Call it once from an
// agent package's init(); fn may compute lazily and should cache.
func RegisterUsagePriceProvider(fn func() map[string]*TokenPrice) {
	usagePriceProvidersMu.Lock()
	defer usagePriceProvidersMu.Unlock()
	usagePriceProviders = append(usagePriceProviders, fn)
}

// providerPrices queries every registered source for id; the first source
// listing it wins. listed reports whether any source knows the id; ok whether
// that source also gave a rate.
func providerPrices(id string) (p TokenPrice, ok, listed bool) {
	usagePriceProvidersMu.RLock()
	defer usagePriceProvidersMu.RUnlock()
	for _, fn := range usagePriceProviders {
		if v, found := fn()[id]; found {
			if v == nil {
				return TokenPrice{}, false, true
			}
			return *v, true, true
		}
	}
	return TokenPrice{}, false, false
}

// lookupPrice finds the rate for a model id. Logs record ids exactly as the
// caller wrote them ("xiao/gpt-6-astra", "gemini-4-argon-trial"), while the price
// tables key on the bare model name, so an exact match is tried first and then
// the provider prefix and variant suffixes are trimmed. At every step a live
// catalog's answer for that exact id — a rate or "listed, price unknown" — is
// final and beats any estimate from a shorter id.
func lookupPrice(prices map[string]TokenPrice, model string) (TokenPrice, bool) {
	if p, ok := prices[model]; ok {
		return p, true
	}
	// Live catalogs key on the exact variant id ("swe-2-max" ≠ "swe-2"), so the
	// full id is priced before any base-model estimate — a tier can flip from
	// free to paid at any time and the estimate would hide it (#2071 review).
	if p, ok, listed := providerPrices(model); listed {
		return p, ok
	}
	base := model
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	}
	if p, ok := prices[base]; ok {
		return p, true
	}
	if p, ok, listed := providerPrices(base); listed {
		return p, ok
	}
	for changed := true; changed; {
		changed = false
		for _, suf := range priceSuffixes {
			if strings.HasSuffix(base, suf) && len(base) > len(suf) {
				base = strings.TrimSuffix(base, suf)
				changed = true
				if p, ok, listed := providerPrices(base); listed {
					return p, ok
				}
				if p, ok := prices[base]; ok {
					return p, true
				}
			}
		}
	}
	return TokenPrice{}, false
}

// familyPrice prices a model the table does not list yet at the newest earlier version of the
// same family: "claude-mythos-5-2" at "claude-mythos-5-1" (#2330). Each new Claude version came
// out before its price row: claude-fable-5-2 (#1747), Gemini 4 (#2024) and claude-mythos-5-2
// were each charged at the table's highest rate meanwhile, and the 12-04 timer turn on
// mythos-5-2 was stopped at 6.46 USD that the previous version's rate puts at 1.73. Only ids
// of the form <name>-<n>[-<n>...] are matched, against rows of the same name with a lower
// version; anything else stays unpriced.
func familyPrice(prices map[string]TokenPrice, model string) (TokenPrice, string, bool) {
	name, ver, ok := splitModelVersion(model)
	if !ok {
		return TokenPrice{}, "", false
	}
	var best []int
	bestID := ""
	for id := range prices {
		n, v, ok := splitModelVersion(id)
		if !ok || n != name || compareVersion(v, ver) >= 0 {
			continue
		}
		if best == nil || compareVersion(v, best) > 0 || (compareVersion(v, best) == 0 && id < bestID) {
			best, bestID = v, id
		}
	}
	if bestID == "" {
		return TokenPrice{}, "", false
	}
	return prices[bestID], bestID, true
}

// splitModelVersion splits "claude-mythos-5-2" into "claude-mythos" and [5 2]. A trailing
// date stamp ("-20251101") counts as a version segment too. ok is false when the id has no
// numeric segments after a name.
func splitModelVersion(id string) (string, []int, bool) {
	if i := strings.LastIndex(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	parts := strings.Split(id, "-")
	k := len(parts)
	for k > 0 {
		if _, err := strconv.Atoi(parts[k-1]); err != nil {
			break
		}
		k--
	}
	if k == 0 || k == len(parts) {
		return "", nil, false
	}
	ver := make([]int, 0, len(parts)-k)
	for _, s := range parts[k:] {
		n, _ := strconv.Atoi(s)
		ver = append(ver, n)
	}
	return strings.Join(parts[:k], "-"), ver, true
}

func compareVersion(a, b []int) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return len(a) - len(b)
}

// syntheticModel is what Claude Code logs for messages it makes up locally
// (no model call, zero tokens); they are left out of every query.
const syntheticModel = "<synthetic>"

func NewUsageLedger(dataDir string, prices map[string]TokenPrice) *UsageLedger {
	p := make(map[string]TokenPrice, len(prices))
	for k, v := range prices {
		p[k] = v
	}
	return &UsageLedger{dir: filepath.Join(dataDir, "usage"), prices: p}
}

func (l *UsageLedger) readDay(date string) (usageDay, error) {
	var day usageDay
	b, err := os.ReadFile(filepath.Join(l.dir, date+".json"))
	if os.IsNotExist(err) {
		return day, nil
	}
	if err != nil {
		return day, err
	}
	err = json.Unmarshal(b, &day)
	return day, err
}

// Upsert writes records grouped by local date. A record whose Key matches an
// existing record of that day replaces it, keeping the larger value of each
// token field (a log can repeat one response with partial then final usage).
// Records without a Key are always appended.
func (l *UsageLedger) Upsert(records []UsageRecord) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	byDate := map[string][]UsageRecord{}
	var dates []string
	for _, r := range records {
		if r.Time.IsZero() {
			return fmt.Errorf("usage record without time")
		}
		if r.Input < 0 || r.Output < 0 || r.CacheRead < 0 || r.CacheWrite < 0 {
			return fmt.Errorf("negative token usage")
		}
		date := r.Time.Format("2006-01-02")
		if _, ok := byDate[date]; !ok {
			dates = append(dates, date)
		}
		byDate[date] = append(byDate[date], r)
	}
	for _, date := range dates {
		day, err := l.readDay(date)
		if err != nil {
			return fmt.Errorf("read usage: %w", err)
		}
		index := map[string]int{}
		for i, r := range day.Records {
			if r.Key != "" {
				index[r.Key] = i
			}
		}
		for _, r := range byDate[date] {
			if i, ok := index[r.Key]; ok && r.Key != "" {
				old := day.Records[i]
				r.Input = max(r.Input, old.Input)
				r.Output = max(r.Output, old.Output)
				r.CacheRead = max(r.CacheRead, old.CacheRead)
				r.CacheWrite = max(r.CacheWrite, old.CacheWrite)
				r.Known = r.Known || old.Known
				day.Records[i] = r
				continue
			}
			if r.Key != "" {
				index[r.Key] = len(day.Records)
			}
			day.Records = append(day.Records, r)
		}
		day.Buckets = l.aggregate(day.Records, "buckets")
		if err := l.writeDay(date, day); err != nil {
			return err
		}
	}
	return nil
}

func (l *UsageLedger) writeDay(date string, day usageDay) error {
	if err := os.MkdirAll(l.dir, 0700); err != nil {
		return err
	}
	b, err := json.Marshal(day)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(l.dir, ".usage-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp, filepath.Join(l.dir, date+".json"))
}
type usageAggKey struct {
	date   string
	hour   int
	role   string
	model  string
	member string
}

func (l *UsageLedger) aggregate(records []UsageRecord, group string) []UsageAggregate {
	buckets := map[usageAggKey]*UsageAggregate{}
	for _, r := range records {
		b := UsageAggregate{Hour: -1}
		switch group {
		case "daily":
			b.Date = r.Time.Format("2006-01-02")
		case "hourly":
			b.Hour = r.Time.Hour()
		case "roles":
			b.Role = r.Role
		case "models":
			b.Model = r.Model
		case "members":
			b.Member = r.Member
		default:
			b.Date = r.Time.Format("2006-01-02")
			b.Hour = r.Time.Hour()
			b.Role = r.Role
			b.Model = r.Model
		}
		key := usageAggKey{date: b.Date, hour: b.Hour, role: b.Role, model: b.Model, member: b.Member}
		dst := buckets[key]
		if dst == nil {
			dst = &b
			buckets[key] = dst
		}
		dst.Input += r.Input
		dst.Output += r.Output
		dst.CacheRead += r.CacheRead
		dst.CacheWrite += r.CacheWrite
		dst.Total += r.Input + r.Output + r.CacheRead + r.CacheWrite
		dst.Responses++
		if !r.Known {
			dst.Unknown++
		}
		if price, ok := lookupPrice(l.prices, r.Model); ok && r.Known {
			cost := (float64(r.Input)*price.Input + float64(r.Output)*price.Output + float64(r.CacheRead)*price.CacheRead + float64(r.CacheWrite)*price.CacheWrite) / 1e6
			if dst.EstimatedCost == nil {
				dst.EstimatedCost = new(float64)
			}
			*dst.EstimatedCost += cost
		} else {
			dst.Unpriced++
		}
	}
	out := make([]UsageAggregate, 0, len(buckets))
	for _, v := range buckets {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Date != b.Date {
			return a.Date < b.Date
		}
		if a.Hour != b.Hour {
			return a.Hour < b.Hour
		}
		if a.Role != b.Role {
			return a.Role < b.Role
		}
		if a.Model != b.Model {
			return a.Model < b.Model
		}
		return a.Member < b.Member
	})
	return out
}

func (l *UsageLedger) QueryMember(from, to time.Time, group, role, model, member string) ([]UsageAggregate, error) {
	needTurns := group == "members" || member != ""
	var turns map[string][]usageTurn
	if needTurns {
		var err error
		turns, err = l.turns.load(filepath.Join(l.dir, "turns"))
		if err != nil {
			return nil, err
		}
	}
	records := []UsageRecord{}
	// Step over calendar days, not over 24-hour spans from the clock time of
	// `from`: a range that starts late in the evening (23:30 → 01:30) used to
	// step from 23:30 to 23:30 the next day, past `to`, and never read the day
	// that holds the actual records.
	first := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, from.Location())
	last := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, to.Location())
	for d := first; !d.After(last); d = d.AddDate(0, 0, 1) {
		day, err := l.readDay(d.Format("2006-01-02"))
		if err != nil {
			return nil, err
		}
		for _, r := range day.Records {
			if r.Model != syntheticModel && (role == "" || role == r.Role) && (model == "" || model == r.Model) {
				if needTurns {
					r.Member = usageMember(r, turns)
					if member != "" && member != r.Member {
						continue
					}
				}
				records = append(records, r)
			}
		}
	}
	rows := l.aggregate(records, group)
	if group == "members" {
		sort.SliceStable(rows, func(i, j int) bool {
			if rows[i].Total == rows[j].Total {
				return rows[i].Member < rows[j].Member
			}
			return rows[i].Total > rows[j].Total
		})
	}
	return rows, nil
}

// Query uses local calendar dates, inclusively. Missing dates have no buckets.
// It takes no lock: Record replaces day files by rename, so a read sees either
// the old or the new file, and queries never hold up writes.
func (l *UsageLedger) Query(from, to time.Time, group, role, model string) ([]UsageAggregate, error) {
	return l.QueryMember(from, to, group, role, model, "")
}

// Record appends one record synchronously.
func (l *UsageLedger) Record(r UsageRecord) error {
	if r.Time.IsZero() {
		r.Time = time.Now()
	}
	return l.Upsert([]UsageRecord{r})
}
