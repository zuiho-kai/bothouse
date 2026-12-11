package core

// The memory wiki (bridge/contrib/wiki, llm-wiki) in the setup wizard: when ~/wiki (or $WIKI_DIR) holds
// bin/ingest.py, the wizard
//   - registers the wiki's three scheduled runs as cc-connect cron jobs (muted: nothing is posted), and
//   - lets the user pick the model of the three kinds of work (daily ingest, night review, page split),
//     written to the wiki's config.json (*_engine keys of ingest.py DEFAULTS).
// User 2026-10-22: 「半个小时的总结，还有夜间总结，这两个有吗」「别人也能开包就用」;
// 「记忆总结用什么模型，拆页程序是不是也有，记忆复核模型配置也要加上，但是不要反人类，要清晰，简单」.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	ccconnect "github.com/chenhg5/cc-connect"
)

// WizardWiki: the model of each kind of wiki work ("" = leave as it is). Values are WikiEngines ids.
type WizardWiki struct {
	Daily string `json:"daily,omitempty"` // every 30 minutes: new sessions into the wiki (ingest_engine)
	Night string `json:"night,omitempty"` // every night: review the day, reflect, weekly lint (night/review/dream/lint_engine)
	Split string `json:"split,omitempty"` // a page or domain that is full is split (split_engine)
}

// WikiEngine is one model ingest.py can run (its engine names: haiku | sonnet | opus | codex[:effort] | agy).
type WikiEngine struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	AgentType string `json:"agent_type"` // the CLI it needs (core/setup_detect.go cliSpecs)
}

// WikiEngines: the engines of ingest.py (bridge/contrib/wiki/llmwiki/ingest.py, "Engines:" comment above MODELS)
// that run on a CLI the wizard knows. gemini is left out (ingest.py: "dead relay, kept"); claude (= WIKI_CLAUDE_MODEL)
// is the same as sonnet by default. codex:high = ingest.py's own default effort for night and split.
var WikiEngines = []WikiEngine{
	{"haiku", "Claude Haiku", "claudecode"},
	{"sonnet", "Claude Sonnet", "claudecode"},
	{"opus", "Claude Opus", "claudecode"},
	{"codex:high", "Codex (GPT)", "codex"},
	{"agy", "Gemini (Antigravity)", "antigravity"},
	{"dsh", "DSH (DeepSeek Harness)", "dsh"},
}

// wikiDefaults: ingest.py DEFAULTS (ingest_engine, night_engine, split_engine), used when config.json has no value.
var wikiDefaults = WizardWiki{Daily: "haiku", Night: "codex:high", Split: "codex:high"}

// wikiNightKeys: the passes of the night item. lint gets codex:max for codex (ingest.py DEFAULTS lint_engine).
var wikiNightKeys = []string{"night_engine", "review_engine", "dream_engine", "lint_engine"}

// WikiSetup is what the wizard shows about the wiki (GET /setup/state "wiki").
type WikiSetup struct {
	Dir      string       `json:"dir"`
	Engines  []WikiEngine `json:"engines"`
	Defaults WizardWiki   `json:"defaults"` // ingest.py's own
	Current  WizardWiki   `json:"current"`  // in effect now (config.json, else the defaults)
}

// FindWiki: $WIKI_DIR, else mainWikiDefault (~/wiki, or <data>/wiki for an isolated data dir).
func FindWiki() (string, bool) {
	dir := os.Getenv("WIKI_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", false
		}
		dir = mainWikiDefault(home)
	}
	if !fileExists(filepath.Join(dir, "bin", "ingest.py")) {
		return dir, false
	}
	return dir, true
}

// mainWikiDefault (#1497): a data dir other than ~/.bothouse / ~/.cc-connect (BOTHOUSE_DATA_DIR
// pointed elsewhere) keeps its main wiki in <data>/wiki, so a second instance does not share ~/wiki.
// The default data dir (launchd also passes it as BOTHOUSE_DATA_DIR) keeps ~/wiki. A custom data
// dir set up by an older release, whose config.toml already names ~/wiki, keeps it (no move).
func mainWikiDefault(home string) string {
	legacy := filepath.Join(home, "wiki")
	if os.Getenv(ccconnect.DataDirEnv) == "" {
		return legacy
	}
	data := filepath.Clean(ccconnect.DataDir(home))
	for _, name := range []string{".bothouse", ".cc-connect"} {
		if data == filepath.Join(home, name) {
			return legacy
		}
	}
	cur := filepath.Join(data, "wiki")
	if fileExists(filepath.Join(cur, "bin", "ingest.py")) {
		return cur
	}
	if b, err := os.ReadFile(filepath.Join(data, "config.toml")); err == nil && strings.Contains(string(b), filepath.Join(legacy, "MEMORY.md")) {
		return legacy
	}
	return cur
}

// LoadWikiSetup: nil when there is no wiki.
func LoadWikiSetup() *WikiSetup {
	dir, ok := FindWiki()
	if !ok {
		return nil
	}
	return &WikiSetup{Dir: dir, Engines: WikiEngines, Defaults: wikiDefaults, Current: wikiCurrent(dir)}
}

func wikiCurrent(dir string) WizardWiki {
	cur := wikiDefaults
	keys, vals, _ := readOrderedJSON(filepath.Join(dir, "config.json"))
	for i, k := range keys {
		var s string
		if json.Unmarshal(vals[i], &s) != nil {
			continue
		}
		switch k {
		case "ingest_engine":
			cur.Daily = s
		case "night_engine":
			cur.Night = s
		case "split_engine":
			cur.Split = s
		}
	}
	return cur
}

func validWikiEngine(id string) bool {
	for _, e := range WikiEngines {
		if e.ID == id {
			return true
		}
	}
	return false
}

func (w WizardWiki) validate() error {
	for _, v := range []string{w.Daily, w.Night, w.Split} {
		if v != "" && !validWikiEngine(v) {
			ids := make([]string, len(WikiEngines))
			for i, e := range WikiEngines {
				ids[i] = e.ID
			}
			return fmt.Errorf("wiki: unknown model %q (want one of %s)", v, strings.Join(ids, ", "))
		}
	}
	return nil
}

// ApplyWikiModels writes the picked models into <dir>/config.json, keeping its other keys and their order.
// A pick equal to what is in effect writes nothing. Returns the keys written.
func ApplyWikiModels(dir string, w WizardWiki) ([]string, error) {
	if err := w.validate(); err != nil {
		return nil, err
	}
	cur := wikiCurrent(dir)
	set := map[string]string{}
	if w.Daily != "" && w.Daily != cur.Daily {
		set["ingest_engine"] = w.Daily
	}
	if w.Night != "" && w.Night != cur.Night {
		for _, k := range wikiNightKeys {
			v := w.Night
			if k == "lint_engine" && strings.HasPrefix(v, "codex") {
				v = "codex:max" // 来源：ingest.py DEFAULTS lint_engine
			}
			set[k] = v
		}
	}
	if w.Split != "" && w.Split != cur.Split {
		set["split_engine"] = w.Split
	}
	if len(set) == 0 {
		return nil, nil
	}
	path := filepath.Join(dir, "config.json")
	keys, vals, err := readOrderedJSON(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("wiki config.json: %w", err)
	}
	var written []string
	for _, k := range append([]string{"ingest_engine"}, append(wikiNightKeys, "split_engine")...) {
		v, ok := set[k]
		if !ok {
			continue
		}
		raw, _ := json.Marshal(v)
		found := false
		for i := range keys {
			if keys[i] == k {
				vals[i], found = raw, true
			}
		}
		if !found {
			keys, vals = append(keys, k), append(vals, raw)
		}
		written = append(written, k)
	}
	var b bytes.Buffer
	b.WriteString("{\n")
	for i, k := range keys {
		kb, _ := json.Marshal(k)
		fmt.Fprintf(&b, "  %s: %s", kb, bytes.TrimSpace(vals[i]))
		if i < len(keys)-1 {
			b.WriteString(",")
		}
		b.WriteString("\n")
	}
	b.WriteString("}\n")
	return written, AtomicWriteFile(path, b.Bytes(), 0o644)
}

// readOrderedJSON reads a JSON object's top-level keys in file order.
func readOrderedJSON(path string) ([]string, []json.RawMessage, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, nil, fmt.Errorf("%s: not a JSON object", path)
	}
	var keys []string
	var vals []json.RawMessage
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, nil, err
		}
		k, _ := t.(string)
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, nil, err
		}
		keys, vals = append(keys, k), append(vals, v)
	}
	return keys, vals, nil
}

// ── scheduled runs ─────────────────────────────────────────────

// WizardCron is where the wizard adds cron jobs: the running scheduler, cc-connect's socket, or the job file.
type WizardCron interface {
	List() ([]*CronJob, error)
	Add(job *CronJob) error
	SetExec(id, exec string) error
}

type schedulerCron struct{ cs *CronScheduler }

func (c schedulerCron) List() ([]*CronJob, error) { return c.cs.Store().List(), nil }
func (c schedulerCron) Add(j *CronJob) error      { return c.cs.AddJob(j) }
func (c schedulerCron) SetExec(id, exec string) error {
	return c.cs.UpdateJob(id, "exec", exec)
}

// CronOfScheduler: WizardCron on a running scheduler (jobs start without a restart).
func CronOfScheduler(cs *CronScheduler) WizardCron { return schedulerCron{cs} }

// CronOfStore: a WizardCron straight on the store (before the scheduler starts, which then loads its jobs).
func CronOfStore(s *CronStore) WizardCron { return storeCron{s} }

type storeCron struct{ s *CronStore }

func (c storeCron) List() ([]*CronJob, error) { return c.s.List(), nil }
func (c storeCron) Add(j *CronJob) error      { return c.s.Add(j) }
func (c storeCron) SetExec(id, exec string) error {
	if !c.s.Update(id, "exec", exec) {
		return fmt.Errorf("cron job %s: exec not updated", id)
	}
	return nil
}

// wikiCronJob: one of the wiki's runs. Schedules and names: bridge/contrib/wiki/README.md step 4 (the author's
// launchd setup moved to cc-connect cron); the same description means the same job (no duplicates).
type wikiCronJob struct{ desc, expr, arg string }

var wikiCronJobs = []wikiCronJob{
	{"wiki ingest", "*/30 * * * *", "pending"},
	{"wiki nightly + 反思", "0 3 * * 1-6", "nightly"},
	{"wiki weekly lint", "0 3 * * 0", "lint"},
}

func isSystemCronDescription(desc string) bool {
	if desc == moodCronDesc || desc == forumCronDesc || desc == threadsCronDesc || desc == reflectorCronDesc {
		return true
	}
	for _, job := range wikiCronJobs {
		if desc == job.desc {
			return true
		}
	}
	return false
}

// SubWikiScriptFromHooks: the sub-wiki.py of an agent.closed hook command (README step 3), "" if none. A hook
// from before sub-wiki.py (to sub-wiki.sh, now a one-line forwarder) gives the sub-wiki.py next to it.
func SubWikiScriptFromHooks(commands []string) string {
	for _, c := range commands {
		for _, f := range strings.Fields(c) {
			f = strings.Trim(f, `"'`)
			if strings.HasSuffix(f, "sub-wiki.sh") {
				f = strings.TrimSuffix(f, ".sh") + ".py"
			}
			if strings.HasSuffix(f, "sub-wiki.py") && fileExists(f) {
				return f
			}
		}
	}
	return ""
}

// wikiPython: the Python the wiki commands run: the one the role wikis were set up with in this run
// (ProductPython), else FindPython, else "python3".
func wikiPython() string {
	if p := lastProductPython(); p != "" {
		return p
	}
	if p, err := FindPython(); err == nil {
		return p
	}
	return "python3"
}

// cmdQuote quotes for the shell cron jobs and hooks run in: POSIX sh, or PowerShell on Windows (engine.go
// runs cron exec with powershell.exe there, and hooks with the default shell, also powershell.exe). Both
// shells take single quotes; PowerShell escapes an embedded ' as ”.
func cmdQuote(s string) string {
	if runtime.GOOS == "windows" {
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// shellRun: the command line that runs program prog with args in that shell. PowerShell needs the call
// operator & to run a quoted path; sh does not.
func shellRun(prog string, args ...string) string {
	cmd := cmdQuote(prog)
	if runtime.GOOS == "windows" {
		cmd = "& " + cmd
	}
	for _, a := range args {
		cmd += " " + a
	}
	return cmd
}

// subWikiCommand: `<python> <sub-wiki.py> <mode>`, the same on Mac, Linux and Windows.
func subWikiCommand(py, sub, mode string) string {
	return shellRun(py, "-X", "utf8", "-I", cmdQuote(sub), mode)
}

// wikiExec: the main wiki's ingest.py, then the role wikis' sub-wiki.py. dir "" = no main part (a main wiki the
// wizard did not make is never written to: rolewiki.go mainWikiLead).
func wikiExec(dir, sub, arg string) string {
	py := wikiPython()
	if dir == "" {
		return subWikiCommand(py, sub, arg)
	}
	cmd := shellRun(py, "-X", "utf8", "-I", cmdQuote(filepath.Join(dir, "bin", "ingest.py")), "--"+arg)
	if home, _ := os.UserHomeDir(); dir != filepath.Join(home, "wiki") {
		if runtime.GOOS == "windows" {
			cmd = "$env:WIKI_DIR=" + cmdQuote(dir) + "; " + cmd
		} else {
			cmd = "WIKI_DIR=" + cmdQuote(dir) + " " + cmd
		}
	}
	if sub != "" {
		cmd += "; " + subWikiCommand(py, sub, arg)
	}
	return cmd
}

// AddWikiCronJobs adds the wiki's runs that are not there yet (by description). Muted: nothing goes to the channel.
// dir "": no main wiki part (see wikiExec); then sub must be set.
// No time limit: the author's launchd jobs had none, and the first run may take hours (docs/ccm-and-wiki.md step 4).
func AddWikiCronJobs(c WizardCron, project, sessionKey, dir, sub string) (added, kept []string, err error) {
	jobs, err := c.List()
	if err != nil {
		return nil, nil, err
	}
	have := map[string]*CronJob{}
	for _, j := range jobs {
		have[j.Description] = j
	}
	noLimit := 0
	for _, w := range wikiCronJobs {
		if j := have[w.desc]; j != nil {
			if dir == "" { // the user's own main wiki: their job is left as it is
				kept = append(kept, w.desc)
				continue
			}
			// a job from before the role wikis (#35) runs only the main wiki: add the sub-wiki part; one from
			// before sub-wiki.py runs sub-wiki.sh with zsh or sh (no sh on Windows): rewrite it to python
			if sub != "" && !strings.Contains(j.Exec, "sub-wiki.py") {
				if err := c.SetExec(j.ID, wikiExec(dir, sub, w.arg)); err != nil {
					return added, kept, err
				}
			}
			kept = append(kept, w.desc)
			continue
		}
		j := &CronJob{ID: GenerateCronID(), Project: project, SessionKey: sessionKey, CronExpr: w.expr,
			Exec: wikiExec(dir, sub, w.arg), Description: w.desc, Enabled: true, Mute: true,
			TimeoutMins: &noLimit, CreatedAt: time.Now()}
		if err := c.Add(j); err != nil {
			return added, kept, err
		}
		added = append(added, w.desc)
	}
	return added, kept, nil
}

// cloudWebWikiSession: the session the wiki jobs are anchored to on cloud_web, which has no fixed room. They are
// muted shell jobs, so they run without a reply context (engine.go ExecuteCronJob).
const cloudWebWikiSession = "cloud_web:wiki"

// noChannelWikiSession: the session the wiki jobs are anchored to when the run has no default channel (a headless
// `setup apply` with only guild_id, as on the agentm container 2026-11-04). Muted shell jobs post nothing, so they
// need no real chat; before this the wizard skipped them and the role wikis were never ingested.
func noChannelWikiSession(platform string) string { return platform + ":wiki" }

// wizardSessionKey: the channel the wiki jobs are anchored to (cron needs one; they post nothing).
func wizardSessionKey(platform, discordChannel, feishuChat string) string {
	switch {
	case platform == "discord" && discordChannel != "":
		return "discord:" + discordChannel
	case (platform == "feishu" || platform == "lark") && feishuChat != "":
		return platform + ":" + feishuChat
	}
	return ""
}

// applyWizardWiki: step "wiki" (models) and "wiki cron" (scheduled runs) of ApplyWizard.
func applyWizardWiki(res *WizardResult, env WizardEnv, req WizardRequest, project, sessionKey string) {
	dir, ok := FindWiki()
	if !ok {
		if req.Wiki != nil && *req.Wiki != (WizardWiki{}) {
			addStep(res, "wiki", fmt.Errorf("no wiki at %s (bin/ingest.py missing): models not saved", dir), "")
		}
		if _, err := ProductPythonReady(env.DataDir); errors.Is(err, ErrPythonPending) { // #2353: made on the next apply
			addStep(res, "wiki cron", nil, pythonPendingDetail(req.Language))
			return
		}
		addStep(res, "wiki cron", nil, tr3(req.Language,
			"跳过：没有主 wiki（"+dir+" 里没有 bin/ingest.py），所以没加 wiki 整理定时",
			"スキップ：メイン wiki がない（"+dir+" に bin/ingest.py がありません）ため、wiki の定期整理を追加していません",
			"skipped: no main wiki ("+dir+" has no bin/ingest.py), so the wiki cron jobs were not added"))
		return
	}
	_, made := mainWikiLead(dir) // false: the user's own main wiki, searched, never written (G16)
	if req.Wiki != nil {
		if !made {
			if *req.Wiki != (WizardWiki{}) {
				addStep(res, "wiki", nil, tr3(req.Language,
					"跳过：主 wiki "+dir+" 不是向导建的（只查不写），模型没写进它的 config.json",
					"スキップ：メイン wiki "+dir+" はウィザードが作ったものではない（検索のみ・書き込まない）ため、モデルを config.json に保存していません",
					"skipped: the main wiki "+dir+" was not made by the wizard (searched, never written), so the models were not saved to its config.json"))
			}
		} else if keys, err := ApplyWikiModels(dir, *req.Wiki); err != nil {
			addStep(res, "wiki", err, "")
		} else if len(keys) > 0 {
			addStep(res, "wiki", nil, filepath.Join(dir, "config.json")+": "+strings.Join(keys, ", "))
		}
	}
	if sessionKey == "" {
		sessionKey = noChannelWikiSession(req.Platform)
	}
	mainDir := dir
	if !made {
		if env.WikiSubScript == "" {
			addStep(res, "wiki cron", nil, tr3(req.Language,
				"跳过：主 wiki "+dir+" 不是向导建的（只查不写），没加 wiki 整理定时",
				"スキップ：メイン wiki "+dir+" はウィザードが作ったものではない（検索のみ・書き込まない）ため、wiki の定期整理を追加していません",
				"skipped: the main wiki "+dir+" was not made by the wizard (searched, never written), so the wiki cron jobs were not added"))
			return
		}
		mainDir = "" // the role wikis' runs only
	}
	c := env.Cron
	if c == nil {
		st, err := NewCronStore(env.DataDir)
		if err != nil {
			addStep(res, "wiki cron", err, "")
			return
		}
		c = storeCron{st}
	}
	added, kept, err := AddWikiCronJobs(c, project, sessionKey, mainDir, env.WikiSubScript)
	detail := ""
	if len(added) > 0 {
		detail = "added: " + strings.Join(added, ", ")
	}
	if len(kept) > 0 {
		if detail != "" {
			detail += "; "
		}
		detail += "already there: " + strings.Join(kept, ", ")
	}
	addStep(res, "wiki cron", err, detail)
	if mainDir != "" && env.DataDir != "" {
		ok, ferr := AddForumCronJob(c, project, sessionKey, filepath.Join(env.DataDir, "gate"), mainDir)
		fd := "already there: " + forumCronDesc
		if ok {
			fd = "added: " + forumCronDesc
		}
		addStep(res, "forum cron", ferr, fd)
		ok, ferr = AddReflectorCronJob(c, project, sessionKey, filepath.Join(env.DataDir, "gate"), env.DataDir, mainDir)
		rd := "already there: " + reflectorCronDesc
		if ok {
			rd = "added: " + reflectorCronDesc
		}
		addStep(res, "forum reflector cron", ferr, rd)
		ok, ferr = AddThreadsCronJob(c, project, sessionKey, filepath.Join(env.DataDir, "gate"), mainDir)
		td := "already there: " + threadsCronDesc
		if ok {
			td = "added: " + threadsCronDesc
		}
		addStep(res, "forum threads cron", ferr, td)
	}
}

// forumCronDesc: the nightly memory-forum settlement (contrib/gate/score_night.py). The same description means
// the same job (no duplicates).
const forumCronDesc = "记忆论坛夜间结算"

// AddForumCronJob adds the nightly run of the gate's score_night.py unless it is there: it reads the gate's push
// log, turns a cited entry into one success (the user's next message is not a correction) or one failure (it is),
// and moves lines a correction overturns into the page's 「## 历史」 (the main wiki's bin/invalidate.py). Only for
// a main wiki the wizard made (that one is written; the user's own is never written). 05:30 = the author's launchd
// job (com.zuiho.gate-exp-score), after the wiki's 03:00 nightly. Muted: nothing goes to the channel.
func AddForumCronJob(c WizardCron, project, sessionKey, gateDir, wikiDir string) (bool, error) {
	jobs, err := c.List()
	if err != nil {
		return false, err
	}
	for _, j := range jobs {
		if j.Description == forumCronDesc {
			return false, nil
		}
	}
	cmd := shellRun(wikiPython(), "-X", "utf8", "-I", cmdQuote(filepath.Join(gateDir, "score_night.py")))
	if runtime.GOOS == "windows" {
		cmd = "$env:GATE_DEFAULT_BOT=" + cmdQuote(project) + "; $env:GATE_WIKI=" + cmdQuote(wikiDir) + "; " + cmd
	} else {
		cmd = "GATE_DEFAULT_BOT=" + cmdQuote(project) + " GATE_WIKI=" + cmdQuote(wikiDir) + " " + cmd
	}
	noLimit := 0
	j := &CronJob{ID: GenerateCronID(), Project: project, SessionKey: sessionKey, CronExpr: "30 5 * * *",
		Exec: cmd, Description: forumCronDesc, Enabled: true, Mute: true, TimeoutMins: &noLimit, CreatedAt: time.Now()}
	return true, c.Add(j)
}

// threadsCronDesc: the nightly memory-forum threading (contrib/gate/forum_threads.py assign). Same description = same job.
const threadsCronDesc = "记忆论坛夜间归帖"

// AddThreadsCronJob adds the nightly `forum_threads.py assign` unless it is there: the 06:00 sweep puts every wiki line
// that has no thread tag yet into a thread of its topic, with the same placement function ingest uses
// (forum_rules.plan: join a thread of the same object, unsure → the overview thread, a new name → a new thread).
// 06:00 = the author's launchd job (com.zuiho.gate-exp-threads), after the 05:30 settlement. It asks the free model pool
// (forum_rules.FREE_BASE, user 11-25 「用ds去做，不要钱」); topics it could not place wait for the next night. Muted.
// User 11-24 「1+2」: agentm and every install thread nightly; 11-30 「定时总结也要改」.
func AddThreadsCronJob(c WizardCron, project, sessionKey, gateDir, wikiDir string) (bool, error) {
	jobs, err := c.List()
	if err != nil {
		return false, err
	}
	for _, j := range jobs {
		if j.Description == threadsCronDesc {
			return false, nil
		}
	}
	cmd := shellRun(wikiPython(), "-X", "utf8", "-I", cmdQuote(filepath.Join(gateDir, "forum_threads.py")), "assign")
	if runtime.GOOS == "windows" {
		cmd = "$env:GATE_WIKI=" + cmdQuote(wikiDir) + "; " + cmd
	} else {
		cmd = "GATE_WIKI=" + cmdQuote(wikiDir) + " " + cmd
	}
	noLimit := 0
	j := &CronJob{ID: GenerateCronID(), Project: project, SessionKey: sessionKey, CronExpr: "0 6 * * *",
		Exec: cmd, Description: threadsCronDesc, Enabled: true, Mute: true, TimeoutMins: &noLimit, CreatedAt: time.Now()}
	return true, c.Add(j)
}

const reflectorCronDesc = "记忆论坛每轮反思"

// AddReflectorCronJob checks for ended turns once a minute using the existing muted cron store.
func AddReflectorCronJob(c WizardCron, project, sessionKey, gateDir, dataDir, wikiDir string) (bool, error) {
	jobs, err := c.List()
	if err != nil {
		return false, err
	}
	for _, j := range jobs {
		if j.Description == reflectorCronDesc {
			return false, nil
		}
	}
	cmd := shellRun(wikiPython(), "-X", "utf8", "-I", cmdQuote(filepath.Join(gateDir, "reflector.py")))
	if runtime.GOOS == "windows" {
		cmd = "$env:GATE_DEFAULT_BOT=" + cmdQuote(project) + "; $env:GATE_WIKI=" + cmdQuote(wikiDir) +
			"; $env:CODEMAP_DIR=" + cmdQuote(filepath.Join(dataDir, "codemaps")) + "; " + cmd
	} else {
		cmd = "GATE_DEFAULT_BOT=" + cmdQuote(project) + " GATE_WIKI=" + cmdQuote(wikiDir) +
			" CODEMAP_DIR=" + cmdQuote(filepath.Join(dataDir, "codemaps")) + " " + cmd
	}
	noLimit := 0
	j := &CronJob{ID: GenerateCronID(), Project: project, SessionKey: sessionKey, CronExpr: "* * * * *",
		Exec: cmd, Description: reflectorCronDesc, Enabled: true, Mute: true, TimeoutMins: &noLimit, CreatedAt: time.Now()}
	return true, c.Add(j)
}

// wikiCronEnsuredFile marks a data dir whose wizard install has had its wiki and forum cron jobs checked once on
// start (EnsureWizardWikiCron). Once only: a job the user deleted on purpose afterwards stays deleted.
const wikiCronEnsuredFile = ".wiki-cron-ensured-v1"

func allExist(paths ...string) bool {
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			return false
		}
	}
	return true
}

// wikiCronPython matches the interpreter of a wiki / memory-forum job: the quoted program right before the
// arguments every one of them is built with (shellRun(py, "-X", "utf8", "-I", ...)).
var wikiCronPython = regexp.MustCompile(`'([^']+)' -X utf8 -I `)

// RefreshWikiCronPython points the wizard's wiki and memory-forum jobs at ProductPython (>=3.12) on every
// start. Jobs made before EnsureWizardWikiCron asked for it carry whatever python3 was first on PATH, and
// one gone or too old fails every run ("shell: exit code 1" every minute for the reflector, #2184). Only
// the interpreter is replaced; schedule, enabled and mute stay as the user left them. Returns the jobs changed.
func RefreshWikiCronPython(dataDir string, c WizardCron) ([]string, error) {
	if dataDir == "" || c == nil {
		return nil, nil
	}
	jobs, err := c.List()
	if err != nil {
		return nil, err
	}
	ours := map[string]bool{forumCronDesc: true, reflectorCronDesc: true, threadsCronDesc: true}
	for _, w := range wikiCronJobs {
		ours[w.desc] = true
	}
	var todo []*CronJob
	for _, j := range jobs {
		if ours[j.Description] && wikiCronPython.MatchString(j.Exec) {
			todo = append(todo, j)
		}
	}
	if len(todo) == 0 {
		return nil, nil
	}
	py, err := ProductPython(dataDir)
	if err != nil {
		return nil, err
	}
	want := cmdQuote(py) + " -X utf8 -I "
	var changed []string
	for _, j := range todo {
		exec := wikiCronPython.ReplaceAllLiteralString(j.Exec, want)
		if exec == j.Exec {
			continue
		}
		if err := c.SetExec(j.ID, exec); err != nil {
			return changed, err
		}
		changed = append(changed, j.Description)
	}
	return changed, nil
}

// reflectorCronEnsuredFile: the same once-per-data-dir check for the forum reflector job added later (#1317). A separate
// mark, so installs that already had the v1 check get only the reflector, not again the wiki/forum jobs a user deleted.
const reflectorCronEnsuredFile = ".reflector-cron-ensured-v1"

// threadsCronEnsuredFile: the same once-per-data-dir check for the nightly threading job (#1891).
const threadsCronEnsuredFile = ".threads-cron-ensured-v1"

// EnsureWizardWikiCron adds, once per data dir, the wiki cron jobs and the nightly forum settlement a wizard install
// should have but lacks: installs from before the wizard added them without a default channel (agentm, 2026-11-04)
// or before the forum job existed get them on the first start of the new build, with no wizard rerun. Same rules as
// applyWizardWiki: only for a wizard install (conest-setup.json names the lead), the main wiki's part only when the
// wizard made it, else the role wikis' sub-wiki.py alone. Returns what it added.
func EnsureWizardWikiCron(dataDir string, c WizardCron, sub string) ([]string, error) {
	if dataDir == "" || c == nil {
		return nil, nil
	}
	mark, rmark := filepath.Join(dataDir, wikiCronEnsuredFile), filepath.Join(dataDir, reflectorCronEnsuredFile)
	if allExist(mark, rmark, filepath.Join(dataDir, threadsCronEnsuredFile)) {
		return nil, nil
	}
	// The jobs bake in the interpreter wikiPython gives. At bridge start nothing has asked for the product
	// Python yet, so wikiPython fell back to the first python3 on PATH, unchecked: a 3.8 there crashed
	// reflector.py every minute (#2184). The gate scripts need ProductPython's >=3.12; no jobs (and no
	// once-marks) until there is one, the next start tries again.
	if _, err := ProductPython(dataDir); err != nil {
		return nil, err
	}
	tmark := filepath.Join(dataDir, threadsCronEnsuredFile)
	_, werr := os.Stat(mark)
	_, rerr := os.Stat(rmark)
	_, terr := os.Stat(tmark)
	doWiki, doRefl, doThreads := werr != nil, rerr != nil, terr != nil
	if !doWiki && !doRefl && !doThreads {
		return nil, nil
	}
	st := LoadSetupState(dataDir)
	project, session := st.FallbackRole, ""
	switch st.Platform {
	case "cloud_web":
		project, session = st.CloudWebFallback, cloudWebWikiSession
	case "qq":
		session = cloudWebWikiSession
	default:
		session = wizardSessionKey(st.Platform, st.ChannelID, st.FeishuChatID)
		if session == "" && st.Platform != "" {
			session = noChannelWikiSession(st.Platform)
		}
	}
	if project == "" || session == "" {
		return nil, nil // not a wizard install: its cron jobs are the user's own
	}
	mainDir := ""
	if dir, ok := FindWiki(); ok {
		if _, made := mainWikiLead(dir); made {
			mainDir = dir
		}
	}
	if mainDir == "" && sub == "" {
		return nil, nil
	}
	var added []string
	if doWiki {
		a, _, err := AddWikiCronJobs(c, project, session, mainDir, sub)
		added = a
		if err != nil {
			return added, err
		}
		if mainDir != "" {
			ok, ferr := AddForumCronJob(c, project, session, filepath.Join(dataDir, "gate"), mainDir)
			if ferr != nil {
				return added, ferr
			}
			if ok {
				added = append(added, forumCronDesc)
			}
		}
		if err := os.WriteFile(mark, []byte(time.Now().Format(time.RFC3339)+"\n"), 0o644); err != nil {
			return added, err
		}
	}
	if doRefl {
		if mainDir != "" {
			ok, ferr := AddReflectorCronJob(c, project, session, filepath.Join(dataDir, "gate"), dataDir, mainDir)
			if ferr != nil {
				return added, ferr
			}
			if ok {
				added = append(added, reflectorCronDesc)
			}
		}
		if err := os.WriteFile(rmark, []byte(time.Now().Format(time.RFC3339)+"\n"), 0o644); err != nil {
			return added, err
		}
	}
	if doThreads {
		if mainDir != "" {
			ok, ferr := AddThreadsCronJob(c, project, session, filepath.Join(dataDir, "gate"), mainDir)
			if ferr != nil {
				return added, ferr
			}
			if ok {
				added = append(added, threadsCronDesc)
			}
		}
		return added, os.WriteFile(tmark, []byte(time.Now().Format(time.RFC3339)+"\n"), 0o644)
	}
	return added, nil
}
