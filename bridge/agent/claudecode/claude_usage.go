package claudecode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/charmbracelet/x/ansi"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/creack/pty"
)

const (
	claudeUsageSessionWindowSeconds = 5 * 60 * 60
	claudeUsageWeekWindowSeconds    = 7 * 24 * 60 * 60
	claudeUsagePollInterval         = 100 * time.Millisecond
	claudeUsageStableFor            = 450 * time.Millisecond
	claudeUsageActionGap            = 250 * time.Millisecond
)

var (
	// Claude Code 2.1.335 draws the idle input box as "❯" + U+00A0 + placeholder
	// text ("Claude Code"). Go's \s is ASCII-only, so the old "^[>❯]\s*$" never
	// matched it and the probe typed nothing until the timeout. A menu cursor
	// ("❯ 1. Yes", "❯ No, exit") uses a plain space, so U+00A0 keeps menus out.
	claudeUsagePromptRe     = regexp.MustCompile("(?m)^[>❯](?:\\s*|\\x{00A0}.*)$")
	claudeUsagePercentRe    = regexp.MustCompile(`(?i)\b(\d{1,3})\s*%\s*used\b`)
	claudeUsageResetLineRe  = regexp.MustCompile(`(?i)^resets\s+(.+?)\s*$`)
	claudeUsageParenTZRe    = regexp.MustCompile(`^(.*?)\s*\(([^()]+)\)\s*$`)
	claudeUsageWhitespaceRe = regexp.MustCompile(`[ \t]+`)
	claudeUsageRuleLineRe   = regexp.MustCompile(`^[\p{Zs}\-─━_=]{4,}$`)
)

type claudeUsageProbeState struct {
	promptResponses int
	sentWake        bool
	sentUsage       bool
	sentEnterRetry  bool
	sentUsageRetry  bool
	lastActionAt    time.Time
	usageSentAt     time.Time
}

func (a *Agent) GetUsage(ctx context.Context) (*core.UsageReport, error) {
	if _, err := exec.LookPath("claude"); err != nil {
		return nil, fmt.Errorf("claudecode: 'claude' CLI not found in PATH")
	}

	screen, err := a.runClaudeUsageProbe(ctx)
	if err != nil {
		return nil, err
	}
	report, err := parseClaudeUsageReport(screen, time.Now())
	if err != nil {
		return nil, err
	}
	// Use the CLI's account query in the same environment as the usage probe.
	if status, err := readAuthStatus(core.MergeEnv(os.Environ(), a.usageProbeEnv()), claudeUsageProbeDir(a.ccDataDir)); err == nil && status.LoggedIn {
		report.Email = status.Email
	}
	return report, nil
}

func (a *Agent) runClaudeUsageProbe(ctx context.Context) (string, error) {
	probeCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	workDir := claudeUsageProbeDir(a.ccDataDir)
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return "", fmt.Errorf("claudecode: create usage probe dir: %w", err)
	}

	args := []string{
		"--tools", "",
		"--permission-mode", "plan",
		"--no-chrome",
	}
	cmd := exec.CommandContext(probeCtx, "claude", args...)
	cmd.Dir = workDir

	env := filterEnv(os.Environ(), "CLAUDECODE")
	env = append(env, "DISABLE_TELEMETRY=true")
	env = append(env, "DISABLE_COST_WARNINGS=true")
	if extra := a.usageProbeEnv(); len(extra) > 0 {
		env = core.MergeEnv(env, extra)
	}
	cmd.Env = env

	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 40, Cols: 120})
	if err != nil {
		return "", fmt.Errorf("claudecode: start claude usage probe: %w", err)
	}

	var waitErr error
	processDone := make(chan struct{})
	go func() {
		waitErr = cmd.Wait()
		close(processDone)
	}()

	terminal := newClaudeUsageTerminal()
	readDone := make(chan error, 1)
	// readerExited is closed when the reader goroutine returns. The main loop
	// may already have consumed readDone (pty EOF before the process exits),
	// so cleanup must not wait on readDone again — that deadlocked the reply
	// footer and hung the whole turn (maomao fork, 2026-10-12).
	readerExited := make(chan struct{})
	go func() {
		defer close(readerExited)
		buf := make([]byte, 4096)
		for {
			n, err := ptmx.Read(buf)
			if n > 0 {
				terminal.Write(buf[:n])
			}
			if err != nil {
				if errors.Is(err, io.EOF) || errors.Is(err, os.ErrClosed) {
					readDone <- nil
				} else {
					readDone <- err
				}
				return
			}
		}
	}()

	defer func() {
		if err := ptmx.Close(); err != nil {
			slog.Warn("claudeSession: close ptmx", "error", err)
		}
		cancel()
		// Wait for reader goroutine to finish so it is never leaked.
		<-readerExited
		select {
		case <-processDone:
		case <-time.After(2 * time.Second):
			if cmd.Process != nil {
				if err := cmd.Process.Kill(); err != nil {
					slog.Warn("claudeSession: kill process", "error", err)
				}
			}
			<-processDone
		}
	}()

	ticker := time.NewTicker(claudeUsagePollInterval)
	defer ticker.Stop()

	var (
		state       claudeUsageProbeState
		lastScreen  string
		lastChange  = time.Now()
		usageScreen string
	)

	for {
		select {
		case <-probeCtx.Done():
			if usageScreen != "" {
				return usageScreen, nil
			}
			if screenErr := detectClaudeUsageOutputError(lastScreen, stderr.String()); screenErr != nil {
				return "", screenErr
			}
			// Log what the panel looked like: a renamed block header used to fail silently here.
			slog.Warn("claudecode: /usage panel not recognised before timeout", "screen", lastScreen)
			return "", fmt.Errorf("claudecode: timed out waiting for Claude Code /usage panel: %w", probeCtx.Err())
		case err := <-readDone:
			if err != nil {
				return "", fmt.Errorf("claudecode: read Claude Code /usage output: %w", err)
			}
		case <-processDone:
			if usageScreen != "" {
				return usageScreen, nil
			}
			if screenErr := detectClaudeUsageOutputError(lastScreen, stderr.String()); screenErr != nil {
				return "", screenErr
			}
			if waitErr != nil {
				slog.Warn("claudecode: /usage probe exited early", "error", waitErr, "stderr", stderr.String(), "screen", lastScreen)
				return "", fmt.Errorf("claudecode: Claude Code exited before /usage rendered: %w", waitErr)
			}
			return "", fmt.Errorf("claudecode: Claude Code exited before /usage rendered")
		case <-ticker.C:
			screen := normalizeClaudeUsageText(terminal.String())
			if screen != lastScreen {
				lastScreen = screen
				lastChange = time.Now()
			}
			if usageReady(lastScreen) {
				usageScreen = lastScreen
			}
			if screenErr := detectClaudeUsageOutputError(lastScreen, stderr.String()); screenErr != nil {
				return "", screenErr
			}
			if usageScreen != "" && time.Since(lastChange) >= claudeUsageStableFor {
				return usageScreen, nil
			}
			if action := nextClaudeUsageProbeAction(lastScreen, &state, time.Now()); action != "" {
				if _, err := io.WriteString(ptmx, action); err != nil {
					return "", fmt.Errorf("claudecode: write Claude Code /usage probe input: %w", err)
				}
			}
		}
	}
}

// claudeUsageProbeDir is a fixed, empty directory the probe runs in. Claude
// Code asks to trust every new folder and records each accepted one in
// ~/.claude.json, so a fresh temp dir per probe would show the trust dialog
// every time and grow that file without bound. A stable dir is trusted once.
func claudeUsageProbeDir(ccDataDir string) string {
	if ccDataDir == "" {
		return filepath.Join(os.TempDir(), "bothouse-claude-usage")
	}
	return filepath.Join(ccDataDir, "claude-usage-probe")
}

func (a *Agent) usageProbeEnv() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.runtimeEnvLocked()
}

func nextClaudeUsageProbeAction(screen string, state *claudeUsageProbeState, now time.Time) string {
	if now.Sub(state.lastActionAt) < claudeUsageActionGap {
		return ""
	}

	if action := promptActionForScreen(screen); action != "" && state.promptResponses < 6 {
		state.promptResponses++
		state.lastActionAt = now
		return action
	}

	if usageReady(screen) {
		return ""
	}

	// Never type into the trust dialog: wait until its options render (or
	// the response budget runs out and the probe times out), because any
	// stray Enter confirms the default "No, exit".
	if claudeTrustDialogVisible(screen) {
		return ""
	}

	// Nothing rendered yet: a wake Enter now could land on the trust dialog
	// as soon as it mounts.
	if !claudeUsagePromptRe.MatchString(screen) {
		return ""
	}

	if !state.sentWake {
		state.sentWake = true
		state.lastActionAt = now
		return "\r"
	}

	if !state.sentUsage {
		state.sentUsage = true
		state.usageSentAt = now
		state.lastActionAt = now
		return "/usage\r"
	}

	if !state.sentEnterRetry && now.Sub(state.usageSentAt) >= 900*time.Millisecond {
		state.sentEnterRetry = true
		state.lastActionAt = now
		return "\r"
	}

	if !state.sentUsageRetry && now.Sub(state.usageSentAt) >= 1500*time.Millisecond {
		state.sentUsageRetry = true
		state.lastActionAt = now
		return "/usage\r"
	}

	return ""
}

func promptActionForScreen(screen string) string {
	lower := strings.ToLower(screen)
	if lower == "" {
		return ""
	}
	if claudeTrustDialogVisible(screen) {
		return trustDialogAction(screen)
	}
	if (strings.Contains(lower, "telemetry") || strings.Contains(lower, "help improve") || strings.Contains(lower, "usage data")) &&
		(strings.Contains(lower, "2. no") || strings.Contains(lower, "2. disable") || strings.Contains(lower, "2. don't")) {
		return "\x1b[B\r"
	}
	return ""
}

func claudeTrustDialogVisible(screen string) bool {
	lower := strings.ToLower(screen)
	// A title or a negative option still identifies the dialog, but cannot
	// authorize an Enter through the generic confirmation fallback.
	return strings.Contains(lower, "quick safety check") || strings.Contains(trustDialogLetters(screen), "trustthisfolder")
}

// trustDialogLetters keeps only ASCII letters so option text survives rendering
// noise. On 2026-11-01 the probe captured
// "Yes, IGtrust this folder", which never matched "yes, i trust this folder".
// The extra G's origin is unconfirmed; only this observed affirmative variant
// is accepted by trustDialogYesLine.
func trustDialogLetters(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// trustDialogYesLine accepts only the affirmative option, including the
// observed IGtrust rendering. Titles and negative statements are not options.
func trustDialogYesLine(screen string) bool {
	for _, line := range strings.Split(screen, "\n") {
		switch trustDialogLetters(line) {
		case "yesitrustthisfolder", "yesigtrustthisfolder":
			return true
		}
	}
	return false
}

// trustDialogAction answers the folder-trust dialog with "Yes, I trust this
// folder". Claude Code 2.1.301 puts the ❯ cursor on "No, exit" by default, so
// a bare Enter quits the probe with exit status 1; older versions defaulted
// to Yes. Move the cursor from wherever it is onto the Yes option, then Enter.
func trustDialogAction(screen string) string {
	cursor, yes, no := -1, -1, -1
	options := 0
	interrupted := false
	for _, line := range strings.Split(screen, "\n") {
		trimmed := strings.TrimSpace(line)
		isYes := trustDialogYesLine(trimmed)
		isNo := trustDialogLetters(trimmed) == "noexit"
		selected := strings.HasPrefix(trimmed, "❯") || strings.HasPrefix(trimmed, ">")
		if !isYes && !isNo {
			if selected {
				return "" // Unknown or partially rendered selected option.
			}
			if options > 0 && trimmed != "" {
				interrupted = true
			}
			continue
		}
		// Never infer arrow distances across an unknown line or duplicate
		// options left by an incomplete redraw.
		if interrupted || (isYes && yes >= 0) || (isNo && no >= 0) {
			return ""
		}
		if isYes {
			yes = options
		} else {
			no = options
		}
		if selected {
			if cursor >= 0 {
				return ""
			}
			cursor = options
		}
		options++
	}
	if yes < 0 || no < 0 {
		// Wait for both known options; a partial menu can shift their positions.
		return ""
	}
	if cursor < 0 {
		// No visible cursor: Ink lists put it on the first option.
		cursor = 0
	}
	var b strings.Builder
	for i := cursor; i < yes; i++ {
		b.WriteString("\x1b[B")
	}
	for i := cursor; i > yes; i-- {
		b.WriteString("\x1b[A")
	}
	b.WriteString("\r")
	return b.String()
}

func usageReady(screen string) bool {
	// Claude Code 2.1.335 paints the cached numbers first and shows "Refreshing
	// usage…" for about half a second; the figures and reset time change when it
	// ends (seen: 1:59pm -> 2pm). A snapshot taken before that is stale.
	if strings.Contains(strings.ToLower(screen), "refreshing usage") {
		return false
	}
	// Both windows must be complete before retaining a panel snapshot.
	_, err := parseClaudeUsageReport(screen, time.Now())
	return err == nil
}

func normalizeClaudeUsageText(raw string) string {
	raw = strings.ReplaceAll(raw, "\r", "\n")
	lines := strings.Split(raw, "\n")

	out := make([]string, 0, len(lines))
	lastBlank := false
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			if !lastBlank {
				out = append(out, "")
				lastBlank = true
			}
			continue
		}
		line = claudeUsageWhitespaceRe.ReplaceAllString(line, " ")
		if claudeUsageRuleLineRe.MatchString(line) {
			continue
		}
		out = append(out, line)
		lastBlank = false
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func parseClaudeUsageReport(text string, now time.Time) (*core.UsageReport, error) {
	text = normalizeClaudeUsageText(text)
	if text == "" {
		return nil, fmt.Errorf("claudecode: Claude Code /usage produced empty output")
	}
	if err := detectClaudeUsageOutputError(text, ""); err != nil {
		return nil, err
	}

	report := &core.UsageReport{
		Provider: "claudecode",
	}

	lines := strings.Split(text, "\n")
	var windows []core.UsageWindow
	var hasWeek bool
	for i, line := range lines {
		header := strings.ToLower(strings.TrimSpace(line))
		if !strings.HasPrefix(header, "current ") {
			continue
		}
		seconds := 0
		switch {
		case header == "current session":
			seconds = claudeUsageSessionWindowSeconds
		case header == "current week" || strings.HasPrefix(header, "current week ("):
			seconds = claudeUsageWeekWindowSeconds
			hasWeek = true
		}
		window, err := parseClaudeUsageWindow(lines[i:], seconds, now)
		if err != nil {
			return nil, err
		}
		// An expired measurement says nothing about the new window's balance.
		if window.ResetAtUnix == 0 || window.ResetAtUnix > now.Unix() {
			windows = append(windows, window)
		}
	}
	// Claude Code 2.1.33x leaves out the Current session block (only "Current week (all models)" and per-model
	// weeks), so a week block alone is a complete panel; requiring both kept every probe timing out and the
	// reply footer on 「额度查询中」 (#2279). The session block renders above the weeks, so it is already in.
	if !hasWeek {
		return nil, fmt.Errorf("claudecode: missing Current week block in Claude Code /usage output")
	}

	report.Buckets = []core.UsageBucket{{
		Name:    "Usage",
		Allowed: true,
		Windows: windows,
	}}
	return report, nil
}

func parseClaudeUsageWindow(lines []string, windowSeconds int, now time.Time) (core.UsageWindow, error) {
	header := strings.TrimSpace(lines[0])
	var (
		usedPercent *int
		resetRaw    string
	)
	for i := 1; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "current ") || strings.HasPrefix(lower, "extra usage") {
			break
		}
		if usedPercent == nil {
			if m := claudeUsagePercentRe.FindStringSubmatch(line); len(m) == 2 {
				v, _ := strconv.Atoi(m[1])
				usedPercent = &v
				continue
			}
		}
		if resetRaw == "" {
			if m := claudeUsageResetLineRe.FindStringSubmatch(line); len(m) == 2 {
				resetRaw = strings.TrimSpace(m[1])
			}
		}
	}

	if usedPercent == nil {
		return core.UsageWindow{}, fmt.Errorf("claudecode: missing usage percentage in %s block", header)
	}

	window := core.UsageWindow{
		QuotaGroup:    "account", // Existing session/total-week panels cover all models.
		Name:          header,
		UsedPercent:   *usedPercent,
		WindowSeconds: windowSeconds,
	}
	// Decode the provider's model selector at the parsing boundary. Consumers
	// receive a stable pool key and never infer ownership from the UI name.
	lowerHeader := strings.ToLower(header)
	if model, ok := strings.CutPrefix(lowerHeader, "current week ("); ok {
		model = strings.TrimSpace(strings.TrimSuffix(model, ")"))
		// The provider suffix "only" qualifies the window, not the model ID.
		model = strings.TrimSuffix(model, " only")
		if model != "all models" {
			window.QuotaGroup = claudeModelQuotaGroup(model)
		}
	}

	if resetRaw != "" {
		resetAt, err := parseClaudeUsageResetTime(resetRaw, now, windowSeconds)
		if err == nil {
			resetAfter := int(resetAt.Sub(now).Round(time.Second).Seconds())
			if resetAfter < 0 {
				resetAfter = 0
			}
			window.ResetAfterSeconds = resetAfter
			window.ResetAtUnix = resetAt.Unix()
		}
	}

	return window, nil
}

func parseClaudeUsageResetTime(raw string, now time.Time, windowSeconds int) (time.Time, error) {
	label := strings.TrimSpace(raw)
	loc := now.Location()
	if m := claudeUsageParenTZRe.FindStringSubmatch(label); len(m) == 3 {
		label = strings.TrimSpace(m[1])
		tzName := strings.TrimSpace(m[2])
		tzLoc, err := time.LoadLocation(tzName)
		if err != nil {
			return time.Time{}, fmt.Errorf("unknown timezone %q", tzName)
		}
		loc = tzLoc
	}

	nowInLoc := now.In(loc)
	for _, layout := range []string{"3:04pm", "3pm"} {
		parsed, err := time.ParseInLocation(layout, label, loc)
		if err != nil {
			continue
		}
		resetAt := time.Date(nowInLoc.Year(), nowInLoc.Month(), nowInLoc.Day(), parsed.Hour(), parsed.Minute(), 0, 0, loc)
		// Source: the provider panel's window length disambiguates a clock
		// without a date. Tomorrow is possible only within that window.
		window := time.Duration(windowSeconds) * time.Second
		if !resetAt.After(nowInLoc) && resetAt.AddDate(0, 0, 1).Sub(nowInLoc) <= window {
			resetAt = resetAt.AddDate(0, 0, 1)
		} else if resetAt.Sub(nowInLoc) > window {
			resetAt = resetAt.AddDate(0, 0, -1)
		}
		return resetAt, nil
	}

	for _, layout := range []string{"Jan 2, 3:04pm", "Jan 2, 3pm", "Jan 2 at 3:04pm", "Jan 2 at 3pm"} {
		parsed, err := time.ParseInLocation(layout, label, loc)
		if err != nil {
			continue
		}
		resetAt := time.Date(nowInLoc.Year(), parsed.Month(), parsed.Day(), parsed.Hour(), parsed.Minute(), 0, 0, loc)
		// Source: a weekly panel may cross New Year, but cannot reset a year away.
		if !resetAt.After(nowInLoc) && resetAt.AddDate(1, 0, 0).Sub(nowInLoc) <= time.Duration(windowSeconds)*time.Second {
			resetAt = resetAt.AddDate(1, 0, 0)
		}
		return resetAt, nil
	}

	return time.Time{}, fmt.Errorf("unsupported reset time %q", raw)
}

func detectClaudeUsageOutputError(screen, stderr string) error {
	joined := strings.ToLower(strings.TrimSpace(screen + "\n" + stderr))
	switch {
	case joined == "":
		return nil
	case strings.Contains(joined, "unknown command") && strings.Contains(joined, "/usage"):
		return fmt.Errorf("claudecode: this Claude Code version does not support /usage; please upgrade Claude Code")
	case strings.Contains(joined, "auth login") || strings.Contains(joined, "not logged in") || strings.Contains(joined, "sign in"):
		return fmt.Errorf("claudecode: Claude Code is not logged in for /usage; run `claude auth login`")
	case strings.Contains(joined, "/usage") && (strings.Contains(joined, "not available") || strings.Contains(joined, "not supported") || strings.Contains(joined, "subscription")):
		return fmt.Errorf("claudecode: current Claude account does not support /usage")
	default:
		return nil
	}
}

type claudeUsageTerminal struct {
	mu     sync.RWMutex
	lines  [][]rune
	row    int
	col    int
	parser *ansi.Parser
}

func newClaudeUsageTerminal() *claudeUsageTerminal {
	t := &claudeUsageTerminal{lines: [][]rune{nil}, parser: ansi.NewParser()}
	// Keep decoder state across PTY reads, including split CSI/OSC and UTF-8.
	t.parser.SetHandler(ansi.Handler{
		Print:   t.writeRune,
		Execute: t.executeControl,
		HandleCsi: func(cmd ansi.Cmd, params ansi.Params) {
			if cmd.Prefix() != 0 || cmd.Intermediate() != 0 {
				return
			}
			values := make([]string, len(params))
			for i, p := range params {
				values[i] = strconv.Itoa(p.Param(0))
			}
			t.applyCSI(strings.Join(values, ";"), cmd.Final())
		},
	})
	return t
}

func (t *claudeUsageTerminal) Write(p []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.parser.Parse(p)
}

func (t *claudeUsageTerminal) executeControl(b byte) {
	switch b {
	case '\r':
		t.col = 0
	case '\n':
		t.row++
		t.ensureRow(t.row)
	case '\b':
		if t.col > 0 {
			t.col--
		}
	case '\t':
		// Source: preserve the existing probe renderer's four-column tabs.
		advance := 4 - (t.col % 4)
		for j := 0; j < advance; j++ {
			t.writeRune(' ')
		}
	}
}

func (t *claudeUsageTerminal) String() string {
	t.mu.RLock()
	defer t.mu.RUnlock()

	lines := make([]string, 0, len(t.lines))
	for _, line := range t.lines {
		lines = append(lines, strings.TrimRight(string(line), " "))
	}
	return strings.Join(lines, "\n")
}

func (t *claudeUsageTerminal) applyCSI(params string, final byte) {
	switch final {
	case 'A', 'B', 'C', 'D':
		n := parseCSIInt(params, 1)
		switch final {
		case 'A':
			t.row -= n
			if t.row < 0 {
				t.row = 0
			}
		case 'B':
			t.row += n
			t.ensureRow(t.row)
		case 'C':
			t.col += n
		case 'D':
			t.col -= n
			if t.col < 0 {
				t.col = 0
			}
		}
	case 'G':
		// Cursor horizontal absolute. Claude Code 2.1.301 positions every
		// word with it instead of printing spaces.
		t.col = parseCSIInt(params, 1) - 1
	case 'd':
		t.row = parseCSIInt(params, 1) - 1
		t.ensureRow(t.row)
	case 'H', 'f':
		row, col := parseCSICursor(params)
		if row < 0 {
			row = 0
		}
		if col < 0 {
			col = 0
		}
		t.row, t.col = row, col
		t.ensureRow(t.row)
	case 'J':
		if params == "2" || params == "" {
			t.lines = [][]rune{nil}
			t.row, t.col = 0, 0
		}
	case 'K':
		t.ensureRow(t.row)
		switch params {
		case "", "0":
			if t.col < len(t.lines[t.row]) {
				t.lines[t.row] = t.lines[t.row][:t.col]
			}
		case "2":
			t.lines[t.row] = nil
			t.col = 0
		}
	default:
	}
}

func (t *claudeUsageTerminal) writeRune(r rune) {
	if t.row >= maxTerminalRows || t.col >= maxTerminalCols {
		return
	}
	t.ensureCell(t.row, t.col)
	if t.row < len(t.lines) && t.col < len(t.lines[t.row]) {
		t.lines[t.row][t.col] = r
	}
	t.col++
}

const maxTerminalRows = 500
const maxTerminalCols = 500

func (t *claudeUsageTerminal) ensureRow(row int) {
	if row >= maxTerminalRows {
		return
	}
	for len(t.lines) <= row {
		t.lines = append(t.lines, nil)
	}
}

func (t *claudeUsageTerminal) ensureCell(row, col int) {
	if row >= maxTerminalRows || col >= maxTerminalCols {
		return
	}
	t.ensureRow(row)
	for len(t.lines[row]) <= col {
		t.lines[row] = append(t.lines[row], ' ')
	}
}

func parseCSIInt(raw string, fallback int) int {
	raw = strings.TrimPrefix(raw, "?")
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

func parseCSICursor(raw string) (int, int) {
	raw = strings.TrimPrefix(raw, "?")
	if raw == "" {
		return 0, 0
	}
	parts := strings.Split(raw, ";")
	row := parseCSIInt(parts[0], 1) - 1
	col := 0
	if len(parts) > 1 {
		col = parseCSIInt(parts[1], 1) - 1
	}
	return row, col
}
