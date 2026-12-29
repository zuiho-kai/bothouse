package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Per-task workspace routing: when [[workspace_routing.lanes]] is configured, each task
// handed to a team workspace is routed either to a configured split lane or directly to
// the primary model based on the handoff document (override directive, direct tool
// keywords, presence of an automated test/build check, estimated material size, lane
// context ceilings, and lane concurrency limits). When no lanes are configured, tasks
// always run directly on the primary model.

const (
	// routeBytesPerToken approximates UTF-8 bytes per token for source-file size estimation.
	routeBytesPerToken = 3
	// routeClassAny denotes that any eligible configured lane may handle the split task.
	routeClassAny = "any"
)

// WorkspaceRouteLane configures one named split execution lane for team workspaces.
type WorkspaceRouteLane struct {
	Name             string
	Provider         string
	Model            string
	MaxContextTokens int // 0 = no context limit enforced by router
	MaxConcurrency   int // 0 = unlimited; N = at most N concurrent workspace tasks on this lane
}

// WorkspaceRoutingConfig controls automatic task routing across named workspace lanes.
// When Lanes is empty, all workspace tasks run directly on the primary model.
type WorkspaceRoutingConfig struct {
	Lanes              []WorkspaceRouteLane
	DirectToolKeywords []string // case-insensitive keywords that keep a task on the primary model
	SmallTaskTokens    int      // tasks at or below this estimated token count run directly (0 = disabled)
	StartTokens        int      // base prompt token overhead added when comparing against lane MaxContextTokens
	gen                uint64   // bumped on each SetWorkspaceRouting to invalidate cached routes
}

// NormalizeWorkspaceRouting trims fields, drops lanes without a provider, and defaults blank lane names to the provider name.
func NormalizeWorkspaceRouting(cfg WorkspaceRoutingConfig) WorkspaceRoutingConfig {
	out := WorkspaceRoutingConfig{
		SmallTaskTokens: cfg.SmallTaskTokens,
		StartTokens:     cfg.StartTokens,
	}
	for _, kw := range cfg.DirectToolKeywords {
		if kw = strings.TrimSpace(kw); kw != "" {
			out.DirectToolKeywords = append(out.DirectToolKeywords, kw)
		}
	}
	for _, l := range cfg.Lanes {
		prov := strings.TrimSpace(l.Provider)
		if prov == "" {
			continue
		}
		name := strings.TrimSpace(l.Name)
		if name == "" {
			name = prov
		}
		out.Lanes = append(out.Lanes, WorkspaceRouteLane{
			Name:             name,
			Provider:         prov,
			Model:            strings.TrimSpace(l.Model),
			MaxContextTokens: l.MaxContextTokens,
			MaxConcurrency:   l.MaxConcurrency,
		})
	}
	return out
}

var (
	routeOverrideRe = regexp.MustCompile(`(?i)(?:执行路由|route)\s*[:：]\s*([^\s,;；，。]+)`)
	routeTestRe     = regexp.MustCompile(`(?i)测试|单测|\btests?\b|pytest|go test|npm test|编译|go build|go vet|make build`)
	routePathRe     = regexp.MustCompile(`(?:~/|/)[\w./@+-]+|[\w.-]+(?:/[\w.@+-]+)+\.\w+`)
)

type workspaceRoute struct {
	cheap    bool
	class    string   // routeClassAny or the explicitly requested lane name
	wantLane string   // non-empty when the handoff explicitly names one lane
	eligible []string // lane names whose context ceiling fits the task
	lane     string   // selected lane name after availability/concurrency check
	provider string   // selected provider name
	model    string   // selected model name
	reason   string
	task     int
}

type routeCacheEntry struct {
	handoff string
	stamp   string // handoff file size and mtime when the route was decided
	task    int
	gen     uint64 // workspaceRoutingGen when cached
	route   workspaceRoute
}

func routeHandoffStamp(path string) string {
	if path == "" {
		return ""
	}
	fi, err := os.Stat(path)
	if err != nil {
		return "missing"
	}
	return fmt.Sprintf("%d:%d", fi.Size(), fi.ModTime().UnixNano())
}

// workspaceRouteForced tracks tasks moved to the primary model after a split lane failed.
var workspaceRouteForced = struct {
	sync.Mutex
	m map[int]string
}{m: map[int]string{}}

func forceWorkspaceRouteDirect(task int, reason string) {
	if task <= 0 {
		return
	}
	workspaceRouteForced.Lock()
	workspaceRouteForced.m[task] = reason
	workspaceRouteForced.Unlock()
}

func forcedWorkspaceRoute(task int) (string, bool) {
	workspaceRouteForced.Lock()
	defer workspaceRouteForced.Unlock()
	r, ok := workspaceRouteForced.m[task]
	return r, ok
}

var workspaceRouteCache = struct {
	sync.Mutex
	m map[string]routeCacheEntry
}{m: map[string]routeCacheEntry{}}

func (e *Engine) workspaceRoutingConfig() (WorkspaceRoutingConfig, uint64) {
	e.sessionModelsMu.RLock()
	defer e.sessionModelsMu.RUnlock()
	return e.workspaceRouting, e.workspaceRouting.gen
}

// workspaceRouteFor decides (and caches per handoff stamp and routing generation) whether the
// workspace task bound to sessionKey runs directly on the primary model or on a configured split lane.
func (e *Engine) workspaceRouteFor(sessionKey string) workspaceRoute {
	cfg, gen := e.workspaceRoutingConfig()
	if len(cfg.Lanes) == 0 {
		return workspaceRoute{reason: "no workspace routing lanes configured, running direct"}
	}
	handoff, task := "", 0
	if it := e.workspaceBoardItem(sessionKey, 0); it != nil {
		handoff, task = strings.TrimSpace(it.Where), it.ID
	}
	key := teamChatKey(sessionKey)
	stamp := routeHandoffStamp(handoff)
	workspaceRouteCache.Lock()
	if c, ok := workspaceRouteCache.m[key]; ok && c.gen == gen && c.handoff == handoff && c.task == task && c.stamp == stamp {
		workspaceRouteCache.Unlock()
		return c.route
	}
	workspaceRouteCache.Unlock()

	var r workspaceRoute
	if why, ok := forcedWorkspaceRoute(task); ok {
		r = workspaceRoute{reason: why}
	} else {
		r = decideWorkspaceRoute(handoff, cfg)
	}
	r.task = task

	path, model := "direct", e.leadModelName()
	if r.cheap {
		e.resolveRouteLane(&r, key, cfg)
		if r.cheap && r.lane != "" {
			path, model = "split", r.model
		} else {
			r.cheap = false
		}
	}

	workspaceRouteCache.Lock()
	workspaceRouteCache.m[key] = routeCacheEntry{handoff: handoff, stamp: stamp, task: task, gen: gen, route: r}
	workspaceRouteCache.Unlock()
	slog.Info("workspace route: task routed", "session", sessionKey, "task", task, "route", path, "lane", r.lane, "class", r.class, "model", model, "reason", r.reason, "handoff", handoff)
	e.appendRouteLog(routeLogLine{Event: "route", Task: task, Session: key, Route: path, Lane: r.lane, Class: r.class, Model: model, Reason: r.reason, Handoff: handoff})
	return r
}

// routeProbe answers whether a split lane's provider is reachable right now; stubbed in tests.
var routeProbe = probeRouteProvider

// resolveRouteLane picks the first reachable, non-saturated candidate lane in configured order.
func (e *Engine) resolveRouteLane(r *workspaceRoute, key string, cfg WorkspaceRoutingConfig) {
	candidates := selectCandidateLanes(r, cfg.Lanes)
	if len(candidates) == 0 {
		r.cheap = false
		r.reason += "; no matching lane configured, running direct"
		return
	}
	var down []string
	for _, lane := range candidates {
		if lane.MaxConcurrency > 0 && e.laneActiveCount(lane.Name, key) >= lane.MaxConcurrency {
			down = append(down, lane.Name+" (busy)")
			continue
		}
		if lane.Provider == "" {
			down = append(down, lane.Name)
			continue
		}
		if routeProbe(e.routeProviderConfig(lane.Provider), lane.Model) {
			r.lane = lane.Name
			r.provider = lane.Provider
			r.model = lane.Model
			if len(down) > 0 {
				r.reason += "; fallback to " + lane.Name + " (" + strings.Join(down, ", ") + " unavailable)"
			} else {
				r.reason += "; lane " + lane.Name
			}
			return
		}
		down = append(down, lane.Name)
	}
	r.cheap = false
	r.reason += "; no eligible lane available (" + strings.Join(down, ", ") + "), running direct"
}

func selectCandidateLanes(r *workspaceRoute, lanes []WorkspaceRouteLane) []WorkspaceRouteLane {
	if r.wantLane != "" {
		for _, l := range lanes {
			if strings.EqualFold(l.Name, r.wantLane) {
				return []WorkspaceRouteLane{l}
			}
		}
		return nil
	}
	if len(r.eligible) == 0 {
		return lanes
	}
	allowed := make(map[string]bool, len(r.eligible))
	for _, name := range r.eligible {
		allowed[strings.ToLower(name)] = true
	}
	var out []WorkspaceRouteLane
	for _, l := range lanes {
		if allowed[strings.ToLower(l.Name)] {
			out = append(out, l)
		}
	}
	return out
}

// laneActiveCount returns how many other workspaces currently hold an open task on laneName.
func (e *Engine) laneActiveCount(laneName, excludeKey string) int {
	workspaceRouteCache.Lock()
	held := map[string]int{}
	for k, c := range workspaceRouteCache.m {
		if k != excludeKey && c.route.cheap && strings.EqualFold(c.route.lane, laneName) && c.task > 0 {
			held[k] = c.task
		}
	}
	workspaceRouteCache.Unlock()
	if len(held) == 0 {
		return 0
	}
	dir := e.teamStatusDir()
	if dir == "" {
		return 0
	}
	items := readTeamTaskBoard(dir)
	active := 0
	for k, task := range held {
		if it := lastBoundItem(items, k); it != nil && it.ID == task {
			active++
		}
	}
	return active
}

func routeLaneName(lane string) string {
	if strings.TrimSpace(lane) == "" {
		return "split lane"
	}
	return lane
}

func (e *Engine) routeProviderConfig(name string) ProviderConfig {
	if ps, ok := e.agent.(ProviderSwitcher); ok {
		for _, p := range ps.ListProviders() {
			if p.Name == name {
				return p
			}
		}
	}
	return ProviderConfig{Name: name}
}

// probeRouteProvider sends a minimal /v1/messages health probe to the lane's provider.
func probeRouteProvider(p ProviderConfig, model string) bool {
	if p.BaseURL == "" {
		return false
	}
	if model == "" {
		model = p.Model
	}
	body, _ := json.Marshal(map[string]any{"model": model, "max_tokens": 1, "messages": []map[string]string{{"role": "user", "content": "ok"}}})
	req, err := http.NewRequest(http.MethodPost, strings.TrimRight(p.BaseURL, "/")+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return false
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("anthropic-version", "2023-06-01")
	key := p.APIKey
	if key == "" {
		key = "x"
	}
	req.Header.Set("x-api-key", key)
	req.Header.Set("authorization", "Bearer "+key)
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		slog.Warn("workspace route: provider probe failed", "provider", p.Name, "error", err)
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode/100 != 2 {
		slog.Warn("workspace route: provider probe failed", "provider", p.Name, "status", resp.StatusCode)
		return false
	}
	return true
}

func cachedWorkspaceRoute(sessionKey string) (workspaceRoute, bool) {
	workspaceRouteCache.Lock()
	defer workspaceRouteCache.Unlock()
	c, ok := workspaceRouteCache.m[teamChatKey(sessionKey)]
	return c.route, ok
}

func (e *Engine) leadModelName() string {
	if ms, ok := e.agent.(ModelSwitcher); ok && ms.GetModel() != "" {
		return ms.GetModel()
	}
	return "lead model"
}

// decideWorkspaceRoute inspects handoff file path against cfg and decides direct vs split.
func decideWorkspaceRoute(path string, cfg WorkspaceRoutingConfig) workspaceRoute {
	if len(cfg.Lanes) == 0 {
		return workspaceRoute{reason: "no workspace routing lanes configured, running direct"}
	}
	if path == "" || !filepath.IsAbs(path) {
		return workspaceRoute{reason: "no handoff file, running direct"}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return workspaceRoute{reason: "handoff file unreadable, running direct"}
	}
	text := string(b)
	secs := routeSections(text)
	for name, body := range secs {
		lowName := strings.ToLower(name)
		if strings.Contains(name, "原话") || strings.Contains(lowName, "quoted") {
			continue // ignore directives inside quoted user words
		}
		if m := routeOverrideRe.FindStringSubmatch(body); m != nil {
			target := strings.TrimSpace(m[1])
			low := strings.ToLower(target)
			switch low {
			case "direct", "直接写":
				return workspaceRoute{cheap: false, reason: "handoff override: direct"}
			case "split", "拆开":
				return workspaceRoute{cheap: true, class: routeClassAny, reason: "handoff override: split"}
			default:
				for _, l := range cfg.Lanes {
					if strings.EqualFold(l.Name, target) {
						return workspaceRoute{cheap: true, class: l.Name, wantLane: l.Name, reason: "handoff override: lane " + l.Name}
					}
				}
				return workspaceRoute{cheap: false, reason: fmt.Sprintf("handoff override references unknown lane %q, running direct", target)}
			}
		}
	}

	scope := secs["范围"] + "\n" + secs["scope"]
	var doLines []string
	for _, ln := range strings.Split(scope, "\n") {
		if strings.Contains(ln, "不改") || strings.Contains(strings.ToLower(ln), "do not touch") {
			continue
		}
		if strings.TrimSpace(ln) != "" {
			doLines = append(doLines, ln)
		}
	}
	work := secs["总目标"] + "\n" + secs["goal"] + "\n" + strings.Join(doLines, "\n")
	workLower := strings.ToLower(work)
	for _, kw := range cfg.DirectToolKeywords {
		if kw != "" && strings.Contains(workLower, strings.ToLower(kw)) {
			return workspaceRoute{reason: fmt.Sprintf("matched direct_tool_keyword %q, running direct", kw)}
		}
	}

	verify := work + "\n" + secs["验收"] + "\n" + secs["verification"]
	if !routeTestRe.MatchString(verify) {
		return workspaceRoute{reason: "no automated test or build check in handoff, running direct"}
	}

	material := scope + "\n" + secs["参照实现"] + "\n" + secs["reference"] + "\n" + secs["总目标"] + "\n" + secs["goal"]
	total := routeMaterialTokens(material, text)
	if cfg.SmallTaskTokens > 0 && total <= cfg.SmallTaskTokens {
		return workspaceRoute{reason: fmt.Sprintf("small task (~%d tokens <= %d), running direct", total, cfg.SmallTaskTokens)}
	}

	var eligible []string
	for _, l := range cfg.Lanes {
		if l.MaxContextTokens <= 0 || total+cfg.StartTokens <= l.MaxContextTokens {
			eligible = append(eligible, l.Name)
		}
	}
	if len(eligible) == 0 {
		return workspaceRoute{reason: fmt.Sprintf("material (~%d + %d start tokens) exceeds all configured lane context limits, running direct", total, cfg.StartTokens)}
	}
	return workspaceRoute{
		cheap:    true,
		class:    routeClassAny,
		eligible: eligible,
		reason:   fmt.Sprintf("split (~%d tokens, eligible lanes: %s)", total, strings.Join(eligible, ", ")),
	}
}

// routeSections extracts the body of each markdown heading, keyed by heading text.
// Common Chinese and English section prefixes are aggregated under normalized keys.
func routeSections(text string) map[string]string {
	type sec struct{ name, body string }
	var ordered []sec
	out := map[string]string{}
	cur := ""
	for _, ln := range strings.Split(text, "\n") {
		if strings.HasPrefix(ln, "#") {
			cur = strings.TrimSpace(strings.TrimLeft(ln, "#"))
			ordered = append(ordered, sec{name: cur})
			continue
		}
		if cur != "" {
			out[cur] += ln + "\n"
			ordered[len(ordered)-1].body += ln + "\n"
		}
	}
	for _, short := range []string{"范围", "总目标", "验收", "参照实现"} {
		if _, ok := out[short]; ok {
			continue
		}
		var b strings.Builder
		for _, s := range ordered {
			if strings.Contains(s.name, short) {
				b.WriteString(s.body)
			}
		}
		if b.Len() > 0 {
			out[short] = b.String()
		}
	}
	for _, short := range []string{"scope", "goal", "verification", "reference"} {
		if _, ok := out[short]; ok {
			continue
		}
		var b strings.Builder
		for _, s := range ordered {
			if strings.Contains(strings.ToLower(s.name), short) {
				b.WriteString(s.body)
			}
		}
		if b.Len() > 0 {
			out[short] = b.String()
		}
	}
	return out
}

// routeMaterialTokens estimates the token count of files referenced by material.
func routeMaterialTokens(material, whole string) int {
	var bases []string
	for _, p := range routePathRe.FindAllString(whole, -1) {
		if d := routeExpand(p); d != "" {
			if fi, err := os.Stat(d); err == nil && fi.IsDir() {
				bases = append(bases, d)
			}
		}
	}
	seen := map[string]bool{}
	total := 0
	for _, p := range routePathRe.FindAllString(material, -1) {
		cands := []string{routeExpand(p)}
		if !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "~") {
			cands = cands[:0]
			for _, b := range bases {
				cands = append(cands, filepath.Join(b, routeStripLine(p)))
			}
		}
		for _, c := range cands {
			if c == "" {
				continue
			}
			fi, err := os.Stat(c)
			if err != nil || !fi.Mode().IsRegular() {
				continue
			}
			if !seen[c] {
				seen[c] = true
				total += int(fi.Size()) / routeBytesPerToken
			}
			break
		}
	}
	return total
}

func routeExpand(p string) string {
	p = routeStripLine(strings.TrimRight(p, ".,;)）"))
	if strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		return filepath.Join(home, p[2:])
	}
	if filepath.IsAbs(p) {
		return p
	}
	return ""
}

func routeStripLine(p string) string {
	if i := strings.LastIndex(p, ":"); i > 0 && strings.Trim(p[i+1:], "0123456789") == "" {
		return p[:i]
	}
	return p
}
