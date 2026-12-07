package core

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"
)

// Line health guard (#2349). A config edit or a new bridge build that leaves a whole role unable
// to answer used to sit unnoticed: 12-04 19:19–19:33 every Claude session of one role answered
// "Not logged in" 19 times after a config edit and nobody was told; 10-12 two roles could not start
// for three hours after a config change. What was missing every time is the same: nothing checked
// that the roles still answer after a change, nothing put the last working config back, nobody was
// told. The guard does those three things for any cause and any agent type:
//   - the config the bridge started with becomes the last good one (<config>.last-good) once a turn
//     succeeds and no role has failed fatally since start;
//   - a role's first fatal failure (not logged in, bad key, agent cannot start) is told to the owner
//     privately, once per role per start;
//   - when the started config differs from the last good one, that one is put back (the failing copy
//     kept as <config>.bad-<time>) and the bridge restarts on it.
// A config that does not load at all is handled at startup by LoadLastGoodConfigFallback.

const (
	lineHealthGoodSuffix    = ".last-good"
	lineHealthVersionSuffix = ".last-good.version"
)

var lineHealth = struct {
	sync.Mutex
	path       string // config file the bridge runs with; "" disables snapshot and revert (tests)
	boot       []byte // its content at start
	good       []byte // last good content; nil when none recorded yet
	goodVer    string // bridge version that last ran the good config
	fatal      bool   // a role failed fatally since start
	told       map[string]bool
	reverted   bool
	startNote  string // startup fallback notice waiting for a platform (LoadLastGoodConfigFallback)
	restartReq func(RestartRequest)
}{told: map[string]bool{}, restartReq: requestRestart}

// InitLineHealth records the config the bridge starts with. Called once from main after the config loaded.
func InitLineHealth(configPath string) {
	boot, err := os.ReadFile(configPath)
	if err != nil {
		slog.Warn("line health: cannot read config, guard off", "path", configPath, "error", err)
		return
	}
	good, _ := os.ReadFile(configPath + lineHealthGoodSuffix)
	ver, _ := os.ReadFile(configPath + lineHealthVersionSuffix)
	lineHealth.Lock()
	defer lineHealth.Unlock()
	lineHealth.path, lineHealth.boot, lineHealth.good = configPath, boot, good
	lineHealth.goodVer = strings.TrimSpace(string(ver))
	lineHealth.fatal, lineHealth.reverted = false, false
	lineHealth.told = map[string]bool{}
}

// LoadLastGoodConfigFallback: the config at path does not load (loadErr). When a last good copy
// exists and load accepts it, keep the failing file as <path>.bad-<time>, put the good one back and
// return true; the owner is told once a platform is up (FlushLineHealthStartNote).
func LoadLastGoodConfigFallback(path string, loadErr error, load func(string) error) bool {
	good, err := os.ReadFile(path + lineHealthGoodSuffix)
	if err != nil || len(good) == 0 {
		return false
	}
	if load(path+lineHealthGoodSuffix) != nil {
		return false
	}
	bad, err := keepBadConfig(path)
	if err != nil {
		slog.Error("line health: cannot keep the failing config, not replacing it", "error", err)
		return false
	}
	if err := writeFileAtomic(path, good); err != nil {
		slog.Error("line health: cannot put the last good config back", "error", err)
		return false
	}
	slog.Warn("line health: config did not load, last good config put back", "error", loadErr, "bad_copy", bad)
	lineHealth.Lock()
	lineHealth.startNote = fmt.Sprintf("⚠️ 桥自检：配置文件读不进去（%s），桥差点起不来。已自动换回上次能用的配置；读不进去的那份留在 %s。",
		truncateStr(loadErr.Error(), 200), bad)
	lineHealth.Unlock()
	return true
}

// FlushLineHealthStartNote sends the startup fallback notice through the first engine that can
// reach its owner privately. Called from main once the platforms are up.
func FlushLineHealthStartNote(engines []*Engine) {
	lineHealth.Lock()
	note := lineHealth.startNote
	lineHealth.startNote = ""
	lineHealth.Unlock()
	if note == "" {
		return
	}
	for _, e := range engines {
		if e != nil && tellOwner(e, "", note) == nil {
			return
		}
	}
	slog.Error("line health: startup notice reached nobody", "notice", note)
}

// lineFatalMarkers: answers that mean the role cannot work at all until someone fixes its setup,
// as opposed to one failed turn. Lower case. Sources: Claude Code "Not logged in · Please run
// /login" (12-04 log), error kind authentication_failed; the usual API key / OAuth refusals.
var lineFatalMarkers = []string{
	"not logged in",
	"please run /login",
	"authentication_failed",
	"invalid api key",
	"invalid x-api-key",
	"oauth token has expired",
	"oauth token revoked",
	"failed to authenticate",
	"executable file not found",
}

// lineFatalReason: the reason text when ev ends a turn with a fatal failure, else "". Only failed
// results and errors count: a successful reply that merely talks about logins is not a failure.
func lineFatalReason(ev Event) string {
	var text string
	switch {
	case ev.Error != nil:
		text = ev.Error.Error()
	case ev.Type == EventError:
		text = ev.Content
	case ev.Type == EventResult:
		if failed, _ := ev.Metadata[MetaResultIsError].(bool); !failed {
			return ""
		}
		text = ev.Content
	default:
		return ""
	}
	lower := strings.ToLower(text)
	for _, m := range lineFatalMarkers {
		if strings.Contains(lower, m) {
			return strings.TrimSpace(text)
		}
	}
	return ""
}

// observeLineHealth is fed every turn-ending event (from observeQuotaEventFor). Package functions, not
// Engine methods: the engine's method count is capped (engine_shape_test.go).
func observeLineHealth(e *Engine, ev Event, sessionKey string) {
	if reason := lineFatalReason(ev); reason != "" {
		noteLineFatal(e, sessionKey, reason)
		return
	}
	if failed, _ := ev.Metadata[MetaResultIsError].(bool); ev.Type == EventResult && ev.Done && ev.Error == nil && !failed {
		noteLineOK()
	}
}

// noteLineOK: a turn succeeded; record the started config as the last good one while no role failed.
func noteLineOK() {
	lineHealth.Lock()
	defer lineHealth.Unlock()
	if lineHealth.path == "" || lineHealth.fatal || len(lineHealth.boot) == 0 {
		return
	}
	if bytes.Equal(lineHealth.boot, lineHealth.good) && lineHealth.goodVer == CurrentVersion {
		return
	}
	if err := writeFileAtomic(lineHealth.path+lineHealthGoodSuffix, lineHealth.boot); err != nil {
		slog.Warn("line health: cannot record last good config", "error", err)
		return
	}
	_ = writeFileAtomic(lineHealth.path+lineHealthVersionSuffix, []byte(CurrentVersion+"\n"))
	lineHealth.good, lineHealth.goodVer = lineHealth.boot, CurrentVersion
	slog.Info("line health: recorded last good config", "path", lineHealth.path+lineHealthGoodSuffix, "version", CurrentVersion)
}

// noteLineFatal: role e failed fatally in sessionKey. Tells the owner once per role per start and,
// when the started config is not the last good one, puts that one back and restarts.
func noteLineFatal(e *Engine, sessionKey, reason string) {
	lineHealth.Lock()
	lineHealth.fatal = true
	first := !lineHealth.told[e.name]
	lineHealth.told[e.name] = true
	revert := lineHealth.path != "" && len(lineHealth.good) > 0 && !lineHealth.reverted &&
		!bytes.Equal(lineHealth.boot, lineHealth.good)
	if revert {
		lineHealth.reverted = true
	}
	path, good, goodVer, restart := lineHealth.path, lineHealth.good, lineHealth.goodVer, lineHealth.restartReq
	lineHealth.Unlock()
	if !first && !revert {
		return
	}
	slog.Error("line health: role cannot answer", "project", e.name, "session", sessionKey, "reason", truncateStr(reason, 200), "revert_config", revert)

	what := fmt.Sprintf("⚠️ 桥自检：%s 这条线回不了话（%s）。", e.name, truncateStr(reason, 160))
	switch {
	case revert:
		bad, err := keepBadConfig(path)
		if err == nil {
			err = writeFileAtomic(path, good)
		}
		if err != nil {
			what += fmt.Sprintf("这次启动用的配置和上次能用的不一样，但自动换回失败（%v），要人手动换回 %s。", err, path+lineHealthGoodSuffix)
			break
		}
		what += fmt.Sprintf("这次启动用的配置和上次能用的不一样，已自动换回上次能用的配置，桥马上重启；出问题的那份留在 %s。", bad)
	case path == "":
	case len(good) == 0:
		what += "还没记下过能用的配置，没法自动换回，要人看。"
	case goodVer != "" && goodVer != CurrentVersion:
		what += fmt.Sprintf("配置和上次能用时一样，但桥程序换过（上次能用是 %s，现在 %s），多半是新程序的问题，要换回旧程序。", goodVer, CurrentVersion)
	default:
		what += "配置和桥程序都和上次能用时一样，多半是登录或账号本身的问题，要人看。"
	}
	// Sent off the caller's goroutine: callers hold engine locks (the start-failure path holds interactiveMu)
	// that sending takes too. The restart waits for the notice so it is not cut off by the shutdown.
	restartAfter := revert && !strings.Contains(what, "自动换回失败")
	go func() {
		if err := tellOwner(e, sessionKey, what); err != nil {
			slog.Error("line health: owner not told", "project", e.name, "error", err, "notice", what)
		}
		if restartAfter {
			restart(RestartRequest{})
		}
	}()
}

// tellOwner sends text to the owner's private chat; when that cannot be opened, to sessionKey's chat.
func tellOwner(e *Engine, sessionKey, text string) error {
	dmKey, err := e.OpenDMSession()
	if err == nil {
		if err = e.SendToSession(dmKey, text); err == nil {
			return nil
		}
	}
	if sessionKey == "" {
		return err
	}
	if ferr := e.SendToSession(sessionOfInteractiveKey(sessionKey), text); ferr != nil {
		return errors.Join(err, ferr)
	}
	return nil
}

// keepBadConfig copies the config now at path to <path>.bad-<time> and returns that path.
func keepBadConfig(path string) (string, error) {
	cur, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	bad := path + ".bad-" + time.Now().Format("20060102-150405")
	return bad, os.WriteFile(bad, cur, 0o600)
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp-linehealth"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
