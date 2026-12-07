package antigravity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// Quota for the official Antigravity account login.
//
// agy has no usage subcommand and its stream-json output carries no quota
// data. The CLI itself polls the Cloud Code backend for it (agy log lines
// "Cache(retrieveUserQuotaSummary)" against
// https://daily-cloudcode-pa.googleapis.com/v1internal:retrieveUserQuotaSummary),
// which returns, per model group, a 5h and a weekly bucket with a
// remainingFraction. We call the same endpoint.
//
// Credentials: agy authenticates through the macOS keychain (log lines
// "keyringAuth: loaded token" / "ChainedAuth: authenticated via keyring"),
// which we do not touch (reading another app's keychain item opens a prompt).
// When the keychain write fails, agy falls back to a token file; that file is
// what we read, at ~/.gemini/jetski-standalone-oauth-token for agy 1.5.10
// (checked 2026-11-18 on this machine: the binary carries that name and no
// longer contains "antigravity-oauth-token") and at
// ~/.gemini/antigravity-cli/antigravity-oauth-token for older versions. The
// file holds a refresh token for the same account; we exchange it for an
// access token in memory and never write anything back. The OAuth client id
// comes from the file's id_token audience and the client secret is read out of
// the agy binary, so no credential is stored in this repository.

const (
	antigravityQuotaURL = "https://daily-cloudcode-pa.googleapis.com/v1internal:retrieveUserQuotaSummary"
	googleTokenURL      = "https://oauth2.googleapis.com/token"
	// The backend answers 403 without this user agent (checked 2026-10-15:
	// same token and body, Python default UA -> 403, "antigravity" -> 200).
	antigravityUserAgent = "antigravity"
	// Upper bound for one background quota fetch. Source: measured 2026-10-15
	// on this machine, token refresh ~0.4s + quota call 0.8-1.2s; the bound
	// only keeps a hung request from blocking later refreshes.
	antigravityQuotaFetchTimeout = 20 * time.Second
)

// Google installed-app client secrets are "GOCSPX-" + 28 chars.
// 实测: both GOCSPX secrets in the agy 1.3.5 binary have that shape.
const googleClientSecretBody = 28

var googleClientSecretRe = regexp.MustCompile(fmt.Sprintf(`GOCSPX-[A-Za-z0-9_-]{%d}`, googleClientSecretBody))

// googleClientSecretLen is the full match length, used as chunk carry-over
// when scanning the binary.
var googleClientSecretLen = len("GOCSPX-") + googleClientSecretBody

var googleClientIDRe = regexp.MustCompile(`[0-9]{10,}-[A-Za-z0-9_-]+\.apps\.googleusercontent\.com`)

// googleClientIDLen bounds the chunk carry-over. Source: agy 1.5.20's three
// embedded client ids are 72-73 bytes; this leaves room for a longer numeric id.
const googleClientIDLen = 128

// quotaState caches the last quota report and the in-memory access token.
// The zero value is ready to use.
type quotaState struct {
	mu           sync.Mutex
	report       *core.UsageReport
	cacheModel   string
	inflight     chan struct{}
	lastErr      error
	token        string
	tokenExp     time.Time
	tokenAccount string
	clientID     string
	secret       string
	binSecret    map[string][]string // binary path -> client secret candidates
	binClientID  map[string][]string // binary path -> OAuth client id candidates

	// test hooks
	httpClient *http.Client
	tokenURL   string
	quotaURL   string
	homeDir    string
	binaryPath string
	now        func() time.Time
	// usageCLI runs `agy usage --json`; nil means exec the real binary.
	usageCLI func(ctx context.Context, cmd string) ([]byte, error)
}

// Every cloudUsage call starts (or joins) one
// background fetch with its own timeout. With a cached report it returns
// that immediately (stale by at most one call); only a cold start waits, up
// to ctx, and a fetch that outlives ctx still fills the cache. Call rate is
// bounded by the engine's reply-footer usage cache.
//
// cloudUsage serves the classic (non stream_json) transport, where no agy
// process stays up to answer the native quota RPC (usage.go). model == ""
// means the configured model, overridden by a --model in cmd.
func (a *Agent) cloudUsage(ctx context.Context, model string) (*core.UsageReport, error) {
	a.mu.RLock()
	usingProvider := a.activeIdx >= 0 && a.activeIdx < len(a.providers)
	cmd := a.cmd
	extra := append([]string(nil), a.cliExtraArgs...)
	if model == "" {
		model = a.model
		if m := modelFromArgs(extra); m != "" {
			model = m
		}
	}
	a.mu.RUnlock()
	if usingProvider {
		// API-key / relay provider: the account quota does not apply.
		return nil, errors.New("antigravity: quota only available for account login")
	}

	q := &a.cloudQuota
	account := cloudQuotaAccount(q.homeDir)
	q.mu.Lock()
	done := q.inflight
	if done == nil {
		done = make(chan struct{})
		q.inflight = done
		go q.refresh(cmd, model, done)
	}
	if q.report != nil && q.cacheModel == model && q.report.AccountID == account {
		// Warm cache: answer now, the refresh above lands for the next call,
		// so a reply never waits on the network once we have a snapshot.
		cached := cloneReport(q.report)
		q.mu.Unlock()
		return cached, nil
	}
	q.mu.Unlock()

	// Cold start: wait for the first fetch, bounded by ctx.
	select {
	case <-done:
	case <-ctx.Done():
	}

	account = cloudQuotaAccount(q.homeDir)
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.report != nil && q.cacheModel == model && q.report.AccountID == account {
		return cloneReport(q.report), nil
	}
	if q.lastErr == nil && ctx.Err() == nil && (q.cacheModel != model || q.report == nil || q.report.AccountID != account) {
		q.mu.Unlock()
		r, err := a.cloudUsage(ctx, model)
		q.mu.Lock()
		return r, err
	}
	if q.lastErr != nil {
		return nil, q.lastErr
	}
	return nil, ctx.Err()
}

// CachedUsage returns the last quota snapshot without waiting (nil before the
// first fetch lands) and starts a background refresh if none is running.
func (a *Agent) CachedUsage() *core.UsageReport {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // never wait: a cold start returns nil now and fills the cache for the next reply
	r, _ := a.cloudUsage(ctx, "")
	return r
}

func (q *quotaState) refresh(cmd, model string, done chan struct{}) {
	ctx, cancel := context.WithTimeout(context.Background(), antigravityQuotaFetchTimeout)
	defer cancel()
	report, err := q.fetch(ctx, cmd, model)
	q.mu.Lock()
	if err == nil {
		q.report = report
		q.cacheModel = model
		q.lastErr = nil
	} else {
		q.lastErr = err
	}
	q.inflight = nil
	q.mu.Unlock()
	close(done)
}

func (q *quotaState) fetch(ctx context.Context, cmd, model string) (*core.UsageReport, error) {
	home := q.homeDir
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		home = h
	}
	cliDir := filepath.Join(home, ".gemini", "antigravity-cli")
	// agy 1.5.x keeps its login in the macOS keychain and writes no token
	// file, so the file path below never worked on this machine (12-03: every
	// probe failed with "read token file"). `agy usage --json` asks the same
	// quota endpoint with agy's own login. A test that points homeDir at a fake
	// home cannot use the real agy (it reads the real home), so it skips this
	// unless it injects usageCLI.
	var cliErr error
	if q.usageCLI != nil || q.homeDir == "" {
		report, err := q.fetchViaCLI(ctx, cmd, model)
		if err == nil {
			report.AccountID = cloudQuotaAccount(q.homeDir)
			return report, nil
		}
		cliErr = err
	}
	report, err := q.fetchViaFile(ctx, cmd, model, home, cliDir)
	if err != nil && cliErr != nil {
		return nil, fmt.Errorf("%w; %v", cliErr, err)
	}
	return report, err
}

// fetchViaCLI reads the quota from `agy usage --json` (agy >= 1.5.23). The
// payload is the same per-group 5h/weekly buckets the cloud endpoint returns,
// under command.data.groups with snake_case keys.
func (q *quotaState) fetchViaCLI(ctx context.Context, cmd, model string) (*core.UsageReport, error) {
	run := q.usageCLI
	if run == nil {
		run = func(ctx context.Context, cmd string) ([]byte, error) {
			if cmd == "" {
				cmd = "agy"
			}
			return exec.CommandContext(ctx, cmd, "usage", "--json").Output()
		}
	}
	out, err := run(ctx, cmd)
	if err != nil {
		return nil, fmt.Errorf("antigravity: agy usage: %w", err)
	}
	var resp struct {
		Status  string `json:"status"`
		Command struct {
			Data struct {
				Groups []struct {
					Name        string `json:"name"`
					Description string `json:"description"`
					Buckets     []struct {
						ID                string   `json:"id"`
						Window            string   `json:"window"`
						ResetTime         string   `json:"reset_time"`
						RemainingFraction *float64 `json:"remaining_fraction"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out), &resp); err != nil {
		return nil, fmt.Errorf("antigravity: decode agy usage: %w", err)
	}
	var payload cloudQuotaSummary
	for _, g := range resp.Command.Data.Groups {
		pg := cloudQuotaGroup{DisplayName: g.Name, Description: g.Description}
		for _, b := range g.Buckets {
			pg.Buckets = append(pg.Buckets, cloudQuotaBucket{BucketID: b.ID, Window: b.Window, ResetTime: b.ResetTime, RemainingFraction: b.RemainingFraction})
		}
		payload.Groups = append(payload.Groups, pg)
	}
	report := mapQuotaSummary(payload, model, q.clock())
	if len(report.Buckets) == 0 {
		return nil, fmt.Errorf("antigravity: agy usage has no buckets (status %q)", resp.Status)
	}
	return report, nil
}

// fetchViaFile is the older path: refresh token from agy's fallback token
// file, then call the quota endpoint directly.
func (q *quotaState) fetchViaFile(ctx context.Context, cmd, model, home, cliDir string) (*core.UsageReport, error) {
	projectRaw, err := os.ReadFile(filepath.Join(cliDir, "cache", "default_project_id.txt"))
	if err != nil {
		return nil, fmt.Errorf("antigravity: read project id: %w", err)
	}
	project := strings.TrimSpace(string(projectRaw))
	if project == "" {
		return nil, errors.New("antigravity: empty project id")
	}

	raw, err := readQuotaToken(home)
	if err != nil {
		return nil, err
	}
	account := quotaTokenAccount(raw, cliDir)
	token, err := q.accessToken(ctx, raw, account, cmd)
	if err != nil {
		return nil, err
	}

	body, _ := json.Marshal(map[string]string{"project": project})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, q.quotaEndpoint(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", antigravityUserAgent)
	resp, err := q.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("antigravity: quota request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		if resp.StatusCode == http.StatusUnauthorized {
			q.setToken("", time.Time{}, account)
		}
		return nil, fmt.Errorf("antigravity: quota status %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var payload cloudQuotaSummary
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("antigravity: decode quota: %w", err)
	}
	report := mapQuotaSummary(payload, model, q.clock())
	report.AccountID = account
	if len(report.Buckets) == 0 {
		return nil, errors.New("antigravity: quota response has no buckets")
	}
	return report, nil
}

type cloudQuotaSummary struct {
	Groups []cloudQuotaGroup `json:"groups"`
}

type cloudQuotaGroup struct {
	DisplayName string             `json:"displayName"`
	Description string             `json:"description"`
	Buckets     []cloudQuotaBucket `json:"buckets"`
}

type cloudQuotaBucket struct {
	BucketID          string   `json:"bucketId"`
	Window            string   `json:"window"`
	ResetTime         string   `json:"resetTime"`
	RemainingFraction *float64 `json:"remainingFraction"`
}

// mapQuotaSummary turns the per-group 5h/weekly buckets into a UsageReport.
// The group that serves the current model goes first, because the footer
// shows the first bucket that has windows.
func mapQuotaSummary(payload cloudQuotaSummary, model string, now time.Time) *core.UsageReport {
	argon := false
	for _, g := range payload.Groups {
		for _, b := range g.Buckets {
			argon = argon || strings.HasPrefix(b.BucketID, "gemini-argon-")
		}
	}
	report := &core.UsageReport{Provider: "antigravity", ObservedAt: now, QuotaGroup: quotaGroupForModel(model, argon)}
	preferred := -1
	wantThirdParty := isThirdPartyModel(model)
	for i, g := range payload.Groups {
		text := strings.ToLower(g.DisplayName + " " + g.Description)
		thirdParty := strings.Contains(text, "claude") || strings.Contains(text, "gpt")
		if preferred < 0 && thirdParty == wantThirdParty {
			preferred = i
		}
	}
	order := make([]int, 0, len(payload.Groups))
	if preferred >= 0 {
		order = append(order, preferred)
	}
	for i := range payload.Groups {
		if i != preferred {
			order = append(order, i)
		}
	}
	for _, i := range order {
		g := payload.Groups[i]
		group := ""
		for _, b := range g.Buckets {
			if b.BucketID != "" {
				group = strings.TrimSuffix(b.BucketID, b.Window)
				break
			}
		}
		var windows []core.UsageWindow
		limitReached := false
		for _, b := range g.Buckets {
			if b.RemainingFraction == nil {
				continue
			}
			remaining := clampPercent(int(math.Round(*b.RemainingFraction * 100)))
			w := core.UsageWindow{
				Name:          b.Window,
				UsedPercent:   100 - remaining, // percent scale
				WindowSeconds: quotaWindowSeconds(b.Window),
			}
			if t, err := time.Parse(time.RFC3339, b.ResetTime); err == nil {
				w.ResetAtUnix = t.Unix()
				if d := int(t.Sub(now).Seconds()); d > 0 {
					w.ResetAfterSeconds = d
				}
			}
			if remaining == 0 {
				limitReached = true
			}
			windows = append(windows, w)
		}
		if group != "" {
			report.QuotaGroups = append(report.QuotaGroups, group)
		}
		if len(windows) == 0 {
			continue
		}
		report.Buckets = append(report.Buckets, core.UsageBucket{
			Name:         g.DisplayName,
			QuotaGroup:   group,
			Allowed:      !limitReached,
			LimitReached: limitReached,
			Windows:      windows,
		})
	}
	return report
}

func clampPercent(p int) int {
	if p < 0 {
		return 0
	}
	if p > 100 { // percent scale
		return 100 // percent scale
	}
	return p
}

// quotaWindowSeconds maps the backend's window names (observed values: "5h",
// "weekly") to the durations core uses to recognise 5h / 7d windows.
func quotaWindowSeconds(window string) int {
	switch strings.ToLower(strings.TrimSpace(window)) {
	case "5h":
		return 5 * 3600 // window name "5h"
	case "weekly":
		return 7 * 24 * 3600 // window name "weekly"
	}
	return 0
}

func isThirdPartyModel(model string) bool {
	m := strings.ToLower(model)
	return strings.Contains(m, "claude") || strings.Contains(m, "gpt")
}

// modelFromArgs returns the model a cmd pins with --model/-m (both the
// separate and the "=" form), "" when none. hasModelFlag accepts the same forms.
func modelFromArgs(args []string) string {
	for i, arg := range args {
		if (arg == "--model" || arg == "-m") && i+1 < len(args) {
			return strings.TrimSpace(args[i+1])
		}
		for _, prefix := range []string{"--model=", "-m="} {
			if v, ok := strings.CutPrefix(arg, prefix); ok {
				return strings.TrimSpace(v)
			}
		}
	}
	return ""
}

// quotaTokenFiles are the file-backed credentials agy writes, in the order we
// look for them. agy 1.5.10 keeps its fallback file at
// <home>/.gemini/jetski-standalone-oauth-token (checked 2026-11-18 on this
// machine: `strings` on the agy binary shows that name once and
// "antigravity-oauth-token" not at all, and its log authenticates via the
// keyring); older versions wrote <home>/.gemini/antigravity-cli/antigravity-oauth-token,
// which stays as the compatibility fallback.
func quotaTokenFiles(home string) []string {
	return []string{
		filepath.Join(home, ".gemini", "jetski-standalone-oauth-token"),
		filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token"),
	}
}

// readQuotaToken returns the first credential file that exists. When none
// does, the error names every path that was tried, so a moved credential is
// visible in the quota error instead of a bare "no such file".
func readQuotaToken(home string) ([]byte, error) {
	files := quotaTokenFiles(home)
	var tried []string
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err == nil {
			return raw, nil
		}
		tried = append(tried, err.Error())
	}
	return nil, fmt.Errorf("antigravity: read token file: %s", strings.Join(tried, "; "))
}

// accessToken returns a usable access token: the one in the token file if it
// has not expired, otherwise a fresh one from the refresh token (memory only).
func (q *quotaState) accessToken(ctx context.Context, raw []byte, account, cmd string) (string, error) {
	now := q.clock()
	q.mu.Lock()
	if q.tokenAccount == account && q.token != "" && now.Add(time.Minute).Before(q.tokenExp) {
		t := q.token
		q.mu.Unlock()
		return t, nil
	}
	known := q.secret
	q.mu.Unlock()

	var file struct {
		Token struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			Expiry       string `json:"expiry"`
		} `json:"token"`
		IDToken string `json:"id_token"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return "", fmt.Errorf("antigravity: parse token file: %w", err)
	}
	if exp, err := time.Parse(time.RFC3339Nano, file.Token.Expiry); err == nil && file.Token.AccessToken != "" && now.Add(time.Minute).Before(exp) {
		q.setToken(file.Token.AccessToken, exp, account)
		return file.Token.AccessToken, nil
	}
	if file.Token.RefreshToken == "" {
		return "", errors.New("antigravity: token file has no refresh_token")
	}
	q.mu.Lock()
	knownClientID := q.clientID
	q.mu.Unlock()
	clientIDs := []string{}
	if knownClientID != "" {
		clientIDs = append(clientIDs, knownClientID)
	}
	if aud := idTokenAudience(file.IDToken); aud != "" && aud != knownClientID {
		clientIDs = append(clientIDs, aud)
	}
	// agy 1.5.x file credentials can omit id_token entirely (only id_token_email
	// remains). The installed-application client ids are public metadata embedded
	// in the same binary as the client secrets; try them instead of declaring the
	// credential unreadable once the hourly access token expires.
	moreIDs, idScanErr := q.clientIDCandidates(cmd)
	for _, id := range moreIDs {
		duplicate := false
		for _, existing := range clientIDs {
			duplicate = duplicate || existing == id
		}
		if !duplicate {
			clientIDs = append(clientIDs, id)
		}
	}
	if len(clientIDs) == 0 {
		if idScanErr != nil {
			return "", idScanErr
		}
		return "", errors.New("antigravity: cannot determine OAuth client id")
	}

	var candidates []string
	if known != "" {
		candidates = append(candidates, known)
	}
	more, scanErr := q.secretCandidates(cmd)
	for _, s := range more {
		if s != known {
			candidates = append(candidates, s)
		}
	}
	if len(candidates) == 0 {
		if scanErr != nil {
			return "", scanErr
		}
		return "", errors.New("antigravity: no OAuth client secret found in agy binary")
	}

	var lastErr error
	for _, clientID := range clientIDs {
		for _, secret := range candidates {
			tok, exp, err := q.refreshToken(ctx, clientID, secret, file.Token.RefreshToken)
			if err != nil {
				lastErr = err
				if ctx.Err() != nil {
					break
				}
				continue
			}
			q.mu.Lock()
			q.secret = secret
			q.clientID = clientID
			q.mu.Unlock()
			q.setToken(tok, exp, account)
			return tok, nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return "", lastErr
}

func (q *quotaState) setToken(tok string, exp time.Time, account string) {
	q.mu.Lock()
	q.token = tok
	q.tokenExp = exp
	q.tokenAccount = account
	q.mu.Unlock()
}

func (q *quotaState) refreshToken(ctx context.Context, clientID, secret, refresh string) (string, time.Time, error) {
	form := url.Values{
		"client_id":     {clientID},
		"client_secret": {secret},
		"refresh_token": {refresh},
		"grant_type":    {"refresh_token"},
	}
	endpoint := q.tokenURL
	if endpoint == "" {
		endpoint = googleTokenURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", time.Time{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := q.client().Do(req)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("antigravity: token refresh: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return "", time.Time{}, fmt.Errorf("antigravity: token refresh status %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", time.Time{}, fmt.Errorf("antigravity: decode token: %w", err)
	}
	if out.AccessToken == "" {
		return "", time.Time{}, errors.New("antigravity: token refresh returned no access_token")
	}
	return out.AccessToken, q.clock().Add(time.Duration(out.ExpiresIn) * time.Second), nil
}

// clientIDCandidates scans the agy binary once (per path) for Google's public
// installed-application OAuth client ids.
func (q *quotaState) clientIDCandidates(cmd string) ([]string, error) {
	path := q.binaryPath
	if path == "" {
		p, err := exec.LookPath(cmd)
		if err != nil {
			return nil, fmt.Errorf("antigravity: locate %q: %w", cmd, err)
		}
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = real
		}
		path = p
	}
	q.mu.Lock()
	if s, ok := q.binClientID[path]; ok {
		q.mu.Unlock()
		return s, nil
	}
	q.mu.Unlock()

	found, err := scanFileForPattern(path, googleClientIDRe, googleClientIDLen)
	if err != nil {
		return nil, err
	}
	q.mu.Lock()
	if q.binClientID == nil {
		q.binClientID = map[string][]string{}
	}
	q.binClientID[path] = found
	q.mu.Unlock()
	return found, nil
}

// secretCandidates scans the agy binary once (per path) for Google OAuth
// client secrets.
func (q *quotaState) secretCandidates(cmd string) ([]string, error) {
	path := q.binaryPath
	if path == "" {
		p, err := exec.LookPath(cmd)
		if err != nil {
			return nil, fmt.Errorf("antigravity: locate %q: %w", cmd, err)
		}
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = real
		}
		path = p
	}
	q.mu.Lock()
	if s, ok := q.binSecret[path]; ok {
		q.mu.Unlock()
		return s, nil
	}
	q.mu.Unlock()

	found, err := scanFileForPattern(path, googleClientSecretRe, googleClientSecretLen)
	if err != nil {
		return nil, err
	}
	q.mu.Lock()
	if q.binSecret == nil {
		q.binSecret = map[string][]string{}
	}
	q.binSecret[path] = found
	q.mu.Unlock()
	return found, nil
}

// scanFileForPattern streams a large file (agy is ~180MB) and returns unique
// matches in first-seen order. maxMatch bytes are carried over between reads
// so a match split across two reads is still found.
func scanFileForPattern(path string, re *regexp.Regexp, maxMatch int) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const chunk = 4 << 20 // read size only, not a policy value (any size works; 实测 not needed)
	r := bufio.NewReaderSize(f, chunk)
	tmp := make([]byte, chunk)
	buf := make([]byte, 0, chunk+maxMatch)
	seen := map[string]bool{}
	var out []string
	for {
		n, err := io.ReadFull(r, tmp)
		buf = append(buf, tmp[:n]...)
		for _, m := range re.FindAll(buf, -1) {
			s := string(m)
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return out, nil
			}
			return out, err
		}
		if len(buf) > maxMatch {
			buf = append(buf[:0], buf[len(buf)-maxMatch:]...)
		}
	}
}

func idTokenAudience(idToken string) string {
	parts := strings.Split(idToken, ".")
	if len(parts) < 2 {
		return ""
	}
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return ""
	}
	var claims struct {
		Aud any `json:"aud"`
	}
	if json.Unmarshal(data, &claims) != nil {
		return ""
	}
	switch v := claims.Aud.(type) {
	case string:
		return v
	case []any:
		if len(v) > 0 {
			if s, ok := v[0].(string); ok {
				return s
			}
		}
	}
	return ""
}

func (q *quotaState) client() *http.Client {
	if q.httpClient != nil {
		return q.httpClient
	}
	return http.DefaultClient
}

func (q *quotaState) quotaEndpoint() string {
	if q.quotaURL != "" {
		return q.quotaURL
	}
	return antigravityQuotaURL
}

func (q *quotaState) clock() time.Time {
	if q.now != nil {
		return q.now()
	}
	return time.Now()
}

func cloneReport(r *core.UsageReport) *core.UsageReport {
	if r == nil {
		return nil
	}
	out := *r
	out.Buckets = make([]core.UsageBucket, len(r.Buckets))
	for i, b := range r.Buckets {
		b.Windows = append([]core.UsageWindow(nil), b.Windows...)
		out.Buckets[i] = b
	}
	if r.Credits != nil {
		c := *r.Credits
		out.Credits = &c
	}
	return &out
}
