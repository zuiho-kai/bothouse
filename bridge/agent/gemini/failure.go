package gemini

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

const (
	maxPlainLines = 20 // non-JSON stdout lines kept for the error
	maxErrorLines = 3  // lines of CLI output in the error
)

// cliNotices start the lines Gemini CLI prints on stderr on every run; they are not errors.
var cliNotices = []string{"YOLO mode is enabled", "Approval mode overridden", "Ripgrep is not available", "[STARTUP]"}

// fatalMarkers: API errors that no retry gets past. Gemini CLI retries every 5xx up to ten times with
// backoff (minutes), and API relays answer 503 for a model they do not have.
var fatalMarkers = []string{"API key not valid", "API_KEY_INVALID", "invalid_api_key", "failed with status 401"}

// fatalModelMarker ends the turn only when the line names the session's model: the CLI also calls
// helper models, and gets by without them.
const fatalModelMarker = "model_not_found"

var (
	retryLine = regexp.MustCompile(`^Attempt \d+ failed\b.*?Retrying with backoff\.\.\.\s*`)
	// stack frames and the property dump Node prints after an error
	traceLine = regexp.MustCompile(`^(at .*[:(].*|(status|code): .*|[{}])$`)
)

// fatalRetry returns the error in a "retrying" line that retrying cannot fix, else "".
func fatalRetry(line, model string) string {
	line = strings.TrimSpace(line)
	prefix := retryLine.FindString(line)
	if prefix == "" {
		return ""
	}
	fatal := slices.ContainsFunc(fatalMarkers, func(m string) bool { return strings.Contains(line, m) })
	if !fatal && model != "" && strings.Contains(line, fatalModelMarker) {
		quoted, _ := json.Marshal(model) // the name sits inside a JSON string
		fatal = strings.Contains(line, strings.Trim(string(quoted), `"`)) || strings.Contains(line, model)
	}
	if !fatal {
		return ""
	}
	if msg := line[len(prefix):]; msg != "" {
		return msg
	}
	return line
}

// stderrWatch keeps the CLI's stderr and calls stop on an error the CLI would retry in vain. Once the
// model has answered something this turn it only records: the account and model evidently work.
type stderrWatch struct {
	model     string
	stop      func()
	answering atomic.Bool

	mu      sync.Mutex
	buf     bytes.Buffer
	scanned int // bytes of buf already checked, whole lines
	fatal   string
}

func (w *stderrWatch) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Write(p)
	for {
		rest := w.buf.Bytes()[w.scanned:]
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			return len(p), nil
		}
		w.scanned += i + 1
		if w.fatal == "" && !w.answering.Load() {
			if w.fatal = fatalRetry(string(rest[:i]), w.model); w.fatal != "" {
				w.stop()
			}
		}
	}
}

func (w *stderrWatch) result() (fatal, text string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.fatal, w.buf.String()
}

// errorLines is the last few lines of CLI output that are neither notices nor a stack trace, as one line.
func errorLines(output string) string {
	var kept []string
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || traceLine.MatchString(line) ||
			slices.ContainsFunc(cliNotices, func(n string) bool { return strings.HasPrefix(line, n) }) {
			continue
		}
		kept = append(kept, strings.TrimSuffix(line, " {"))
	}
	return strings.Join(kept[max(0, len(kept)-maxErrorLines):], " ")
}

// turnError says why the CLI ended without an answer.
func turnError(stderr *stderrWatch, plain []string, scanErr, waitErr error) error {
	fatal, text := stderr.result()
	if fatal != "" {
		return errors.New(fatal)
	}
	if msg := errorLines(text); msg != "" {
		return errors.New(msg)
	}
	if msg := errorLines(strings.Join(plain, "\n")); msg != "" {
		return errors.New(msg)
	}
	if scanErr != nil {
		return fmt.Errorf("read stdout: %w", scanErr)
	}
	if waitErr != nil {
		return fmt.Errorf("gemini exited without answering: %w", waitErr)
	}
	return errors.New("gemini exited without answering")
}
