package core

// Every role gets its own memory wiki and nightly reflection by default (user 2026-10-22 「每个角色单独一个 wiki，
// 建几个开几个，做成默认」「夜间反思也要，这个是rsi」), whatever CLI runs it; the role turns either off when its user
// asks in chat (「插件默认全开，别人可关」「用户直接跟机器人说，就可以关了」). The programs are the author's own
// (bridge/contrib/wiki, README there): this file only does README steps 2–3 for the wizard —
//   - the programs go to <data_dir>/wiki (unless the config already has an agent.closed hook to a sub-wiki.sh: then
//     that setup is used as it is);
//   - no main wiki yet (FindWiki): one is made from the template, holding the shared programs (setup_wiki.py --main;
//     「记忆就是我们的llmwiki……当然也能独立」);
//   - the role is added to bots.json (kind = its agent type, so export.py reads its own sessions) and its wiki is
//     made (setup_wiki.py <project>); the agent.closed hook is added once; the persona gets a short section saying
//     where the wiki is and how to turn it off.
//   - the lead (pl.fallback, by project: two roles on one model are two projects) has no wiki of her own: the main
//     wiki is hers, as ~/wiki is 橘's (review k597g-G16). Only one this wizard made for her (mainWikiLead) is written
//     to: bots.json points her at it. A main wiki the user had is searched and indexed, never written to.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// RoleWikiFS holds bridge/contrib/wiki (and contrib/hooks/dshlog.py, which export.py reads DSH logs with), embedded by
// package ccconnect and set by main. nil (tests, library users) = no role wikis.
var RoleWikiFS fs.FS

// WizardHookStore is a WizardStore that can add a global [[hooks]] entry (config.toml).
type WizardHookStore interface {
	EnsureHook(event, command string) (added bool, err error)
}

// WizardMemoryIndexStore is a WizardStore that can set a project's memory_index (config.toml) when it has none.
type WizardMemoryIndexStore interface {
	SetMemoryIndex(project, path string) (set bool, err error)
}

// RoleWikiDir is where the wizard installs the wiki programs.
func RoleWikiDir(dataDir string) string {
	dir := filepath.Join(dataDir, "wiki")
	// #1497: when the main wiki is <data>/wiki (an isolated data dir), installing the programs there
	// first would make setup_wiki.py refuse to create it. Every other install keeps <data>/wiki.
	if main, _ := FindWiki(); main != "" && filepath.Clean(main) == filepath.Clean(dir) {
		return filepath.Join(dataDir, "wiki-programs")
	}
	return dir
}

// InstallRoleWikiPrograms writes the embedded programs into RoleWikiDir (replacing older copies; bots.json and
// transcripts are left alone).
func InstallRoleWikiPrograms(dataDir string) (string, error) {
	if RoleWikiFS == nil {
		return "", errors.New("the wiki programs are not built into this binary")
	}
	dir := RoleWikiDir(dataDir)
	n := 0
	put := func(p, rel string) error {
		b, err := fs.ReadFile(RoleWikiFS, p)
		if err != nil {
			return err
		}
		dst := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		n++
		return AtomicWriteFile(dst, b, 0o755)
	}
	err := fs.WalkDir(RoleWikiFS, "contrib/wiki", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel := strings.TrimPrefix(p, "contrib/wiki/")
		if b := path.Base(rel); strings.HasPrefix(b, "test_") || b == "bots.json" || strings.HasPrefix(rel, "transcripts/") ||
			strings.Contains(rel, "__pycache__") {
			return nil
		}
		return put(p, rel)
	})
	if err == nil {
		err = put("contrib/hooks/dshlog.py", "dshlog.py")
	}
	if err == nil && n == 0 {
		err = errors.New("no wiki programs are built into this binary")
	}
	return dir, err
}

// shippedSubWikiSums: subWikiSum of every contrib/wiki/sub-wiki.py a build has shipped (the develop history and the
// release tags), this build's included. Add a line whenever sub-wiki.py changes: TestShippedSubWikiSums says which.
var shippedSubWikiSums = []string{
	"b899d4b21ee7ee2b3bb48a310e3d4ad1289b9553b39449866dd19dc829230e73",
	"fbbdacba5fa0c7dd02bfb0859337b905a8cacb685757e91b6dfffe6d40ff4255",
	"eb42de85a7490c22e4c8a71fa1c3b1b8b88e49e738283559f26554b2d1b4d46b",
	"baf643694bcb1fb22ded8dd3e2dc22e53c622646eeed59abf0e5f590e0d40150",
	"5f7035527c42047458e4e3c974ba66a53f142a8d6653a6e51f2a24d9505c7961",
	"cec1f8e1a0b0c995eef56aeb29ceb96d2ff7db9ca78fc8e35944cda81f62a8e9",
	"4f2b0d40bc4056ec15aba34e352d16d32fee17f9f350fec0459598657b4c57d0",
	"2a2bcdac4a59c9d297e26be9cf4ccaca2cd0ee03cb8fa41d5c1bdd952982e8a9",
	"485c8ca05e81e3f01964d94b5ca6d24775b5200b4021ec119ffbf4ce1cdb8eda",
	"1b759cb4f0cc7d6cb65021d43767434d2fca3543f13393c99a641188615fb154",
	"bf0523df6c09a883c893ea13fa2186092a799c87e2f60e20b26cc1293dc274cb",
	"b6c68baf8ee11a36d653fb6c27e8be1a5ed95072dc3330f5de162b69cb74594a", // #1957: no console window on Windows
	"e0bd341ea9f0466d6123b872d696c3839f42a102ff8456b7ba85ac628a9dfe11", // #1929: role nightly passes run concurrently
	"c91877075d4042766b56f01f9f8f36c1eb6749b71eebd868f5086e8bead5699b", // #2740: kill guard, exact-pid kills only
}

// subWikiSum: sha256 of a sub-wiki.py with LF line endings (a checkout with core.autocrlf has CRLF).
func subWikiSum(b []byte) string {
	h := sha256.Sum256(bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")))
	return hex.EncodeToString(h[:])
}

// RefreshRoleWikiHookScript (#1943): the sub-wiki.py in the data dir is a copy from the day the wizard installed it,
// and the agent.closed hook and the wiki cron jobs run that copy, so a fix in a new build never reached an existing
// install. On start, a copy that is exactly a version some build shipped (shippedSubWikiSums) is replaced by this
// build's; any other content is the user's own edit and is left alone. Both places InstallRoleWikiPrograms writes to
// are looked at (RoleWikiDir). Returns the scripts it replaced.
func RefreshRoleWikiHookScript(dataDir string) ([]string, error) {
	if RoleWikiFS == nil || dataDir == "" {
		return nil, nil
	}
	want, err := fs.ReadFile(RoleWikiFS, "contrib/wiki/sub-wiki.py")
	if err != nil {
		return nil, err
	}
	unlock, err := lockWikiSetup(dataDir)
	if err != nil {
		return nil, err
	}
	defer unlock()
	var done []string
	for _, d := range []string{"wiki", "wiki-programs"} {
		p := filepath.Join(dataDir, d, "sub-wiki.py")
		have, err := os.ReadFile(p)
		if err != nil || bytes.Equal(have, want) || !slices.Contains(shippedSubWikiSums, subWikiSum(have)) {
			continue // not installed there, already this build's, or edited by the user
		}
		if err := AtomicWriteFile(p, want, 0o755); err != nil {
			return done, err
		}
		done = append(done, p)
	}
	return done, nil
}

// roleWikiEngines: the wiki passes run on the role's own CLI (a machine with only that CLI still runs its wiki), or
// on the models picked in the wizard. Keys are ingest.py DEFAULTS; the IDs are WikiEngines.
func roleWikiEngines(agentType string, picks *WizardWiki, clis []LocalCLI) map[string]string {
	has := func(t string) bool {
		for _, c := range clis {
			if c.AgentType == t && c.Supported {
				return true
			}
		}
		return false
	}
	var daily, night string
	pick := func(t string) bool {
		for _, e := range WikiEngines {
			if e.AgentType == t {
				switch t {
				case "claudecode":
					daily, night = "haiku", "sonnet" // ingest.py DEFAULTS ingest_engine / fallback_engine
				default:
					daily, night = e.ID, e.ID
				}
				return true
			}
		}
		return false
	}
	if !pick(agentType) {
		for _, t := range []string{"claudecode", "codex", "dsh", "antigravity"} {
			if has(t) && pick(t) {
				break
			}
		}
	}
	split := night
	if picks != nil {
		if picks.Daily != "" {
			daily = picks.Daily
		}
		if picks.Night != "" {
			night = picks.Night
		}
		if picks.Split != "" {
			split = picks.Split
		}
	}
	if daily == "" {
		return nil
	}
	m := map[string]string{"ingest_engine": daily, "fallback_engine": daily, "split_engine": split}
	for _, k := range wikiNightKeys {
		m[k] = night
		if k == "lint_engine" && strings.HasPrefix(night, "codex") {
			m[k] = "codex:max" // 来源：ingest.py DEFAULTS lint_engine
		}
	}
	return m
}

// roleWikiConfig is what setup_wiki.py writes into the role wiki's config.json (WIKI_ENGINES): the engines, and for
// the dsh engine how to start the user's dsh (dshLaunch) with the role's wizard-picked API, if any.
func roleWikiConfig(dataDir string, r plannedRole, picks *WizardWiki, clis []LocalCLI) map[string]any {
	e := roleWikiEngines(r.AgentType, picks, clis)
	if e == nil {
		return nil
	}
	out := map[string]any{}
	usesDSH := false
	for k, v := range e {
		out[k] = v
		usesDSH = usesDSH || v == "dsh"
	}
	if d := wizardDSH(clis); usesDSH && d.Path != "" {
		cmd, args := dshLaunch(d.Path)
		out["dsh_cmd"] = append([]string{cmd}, args[:len(args)-2]...) // without "--profile acp": the engine boots headless
		if r.AgentType == "dsh" && r.Provider != nil {
			out["dsh_patch"], out["dsh_env_file"] = DSHPatchPath(dataDir, r.project), DSHEnvPath(dataDir, r.project)
		}
	}
	return out
}

// wikiMarker starts the wiki section of a role's persona.
const wikiMarker, wikiMarkerEnd = "<!-- conest:wiki -->", "<!-- /conest:wiki -->"

func wikiSection(lang, wiki, export, bot string) string {
	sw := "python3 -X utf8 -I " + wikiQuote(export) + " --switch " + bot
	return tr3(lang,
		"## 记忆 wiki\n"+
			"你有一本自己的记忆 wiki：`"+wiki+"`。你的会话和日记会自动整理进去，每天夜里还会做一次反思。想查以前的事先在里面找："+
			"`python3 -X utf8 -I "+wikiQuote(filepath.Join(wiki, "bin", "search.py"))+" <关键词>`。\n"+
			"要记的事（教训、用户定的事、谁是谁）写进这本 wiki：先读它的 `CLAUDE.md` 看格式，改对应的主题页，同步 `MEMORY.md` 和 `log.md`，用 `git` 提交。不写进 CLI 自带的记忆目录（如 Claude Code 的 `~/.claude/projects/*/memory`），那里队友看不到，这本 wiki 也搜不到。\n"+
			"用户让你关掉或打开它时，直接运行，不用再问：\n"+
			"- 关掉记忆 wiki（不再整理，也不反思）：`"+sw+" wiki off`\n"+
			"- 只关夜间反思：`"+sw+" dream off`\n"+
			"- 重新打开：把 off 换成 on。\n",
		"## 記憶 wiki\n"+
			"あなたには自分の記憶 wiki があります：`"+wiki+"`。会話と日記は自動で整理され、毎晩ふり返りも行います。昔のことはまずここで探します："+
			"`python3 -X utf8 -I "+wikiQuote(filepath.Join(wiki, "bin", "search.py"))+" <キーワード>`。\n"+
			"覚えておくこと（教訓、ユーザーが決めたこと、誰が誰か）はこの wiki に書きます：まず `CLAUDE.md` で書式を見て、該当するトピックのページを直し、`MEMORY.md` と `log.md` も合わせ、`git` でコミットします。CLI 付属のメモリ（Claude Code の `~/.claude/projects/*/memory` など）には書きません。チームから見えず、この wiki の検索にも出ません。\n"+
			"ユーザーにオフ／オンを頼まれたら、聞き返さずに実行します：\n"+
			"- 記憶 wiki を止める（整理もふり返りもしない）：`"+sw+" wiki off`\n"+
			"- 夜のふり返りだけ止める：`"+sw+" dream off`\n"+
			"- 戻すときは off を on に。\n",
		"## Memory wiki\n"+
			"You have a memory wiki of your own: `"+wiki+"`. Your sessions and diary are distilled into it, and every night it reflects on the day. Look there first for anything from before: "+
			"`python3 -X utf8 -I "+wikiQuote(filepath.Join(wiki, "bin", "search.py"))+" <words>`.\n"+
			"Write what you need to remember (lessons, what your user decided, who is who) into this wiki: read its `CLAUDE.md` for the format first, edit the matching topic page, update `MEMORY.md` and `log.md`, and commit with `git`. Do not write it into the memory your CLI keeps on its own (such as Claude Code's `~/.claude/projects/*/memory`): your team cannot see it there, and this wiki's search does not find it.\n"+
			"When your user asks you to turn it off or on, just run it, no need to ask back:\n"+
			"- turn the memory wiki off (no distilling, no reflection): `"+sw+" wiki off`\n"+
			"- turn only the nightly reflection off: `"+sw+" dream off`\n"+
			"- turn it back on: the same with on.\n")
}

// leadWikiSection: wikiSection for the lead, whose wiki is the main one the team shares. own = it is hers (bots.json
// points her at it: sessions distilled, the switch works); else it is the user's, which she only searches.
func leadWikiSection(lang, wiki, export, bot string, own bool) string {
	search := "python3 -X utf8 -I " + wikiQuote(filepath.Join(wiki, "bin", "search.py"))
	if own || sharedSearch(wiki) {
		search += " --root " + wikiQuote(wiki) // the shared search.py defaults to ~/wiki
	}
	search += " "
	if !own {
		return tr3(lang,
			"## 记忆 wiki\n"+
				"团队共用的主 wiki：`"+wiki+"`，是用户原有的，你只查不写（会话不会自动整理进去）。想查以前的事先在里面找：`"+search+"<关键词>`。\n",
			"## 記憶 wiki\n"+
				"チームのメイン wiki：`"+wiki+"`。ユーザーが元から使っているもので、読むだけで書き込みません（会話は自動では整理されません）。昔のことはまずここで探します：`"+search+"<キーワード>`。\n",
			"## Memory wiki\n"+
				"The team's main wiki: `"+wiki+"`. It is your user's own: you search it but do not write to it (your sessions are not distilled into it). Look there first for anything from before: `"+search+"<words>`.\n")
	}
	sw := "python3 -X utf8 -I " + wikiQuote(export) + " --switch " + bot
	return tr3(lang,
		"## 记忆 wiki\n"+
			"团队共用的主 wiki 就是你的记忆：`"+wiki+"`。你的会话和日记会自动整理进去，每天夜里还会做一次反思。想查以前的事先在里面找："+
			"`"+search+"<关键词>`。\n"+
			"要记的事（教训、用户定的事、谁是谁）写进这本 wiki：先读它的 `CLAUDE.md` 看格式，改对应的主题页，同步 `MEMORY.md` 和 `log.md`，用 `git` 提交。不写进 CLI 自带的记忆目录（如 Claude Code 的 `~/.claude/projects/*/memory`），那里队友看不到，这本 wiki 也搜不到。\n"+
			"用户让你关掉或打开它时，直接运行，不用再问：\n"+
			"- 关掉记忆 wiki（不再整理，也不反思）：`"+sw+" wiki off`\n"+
			"- 只关夜间反思：`"+sw+" dream off`\n"+
			"- 重新打开：把 off 换成 on。\n",
		"## 記憶 wiki\n"+
			"チームのメイン wiki があなたの記憶です：`"+wiki+"`。会話と日記は自動で整理され、毎晩ふり返りも行います。昔のことはまずここで探します："+
			"`"+search+"<キーワード>`。\n"+
			"覚えておくこと（教訓、ユーザーが決めたこと、誰が誰か）はこの wiki に書きます：まず `CLAUDE.md` で書式を見て、該当するトピックのページを直し、`MEMORY.md` と `log.md` も合わせ、`git` でコミットします。CLI 付属のメモリ（Claude Code の `~/.claude/projects/*/memory` など）には書きません。チームから見えず、この wiki の検索にも出ません。\n"+
			"ユーザーにオフ／オンを頼まれたら、聞き返さずに実行します：\n"+
			"- 記憶 wiki を止める（整理もふり返りもしない）：`"+sw+" wiki off`\n"+
			"- 夜のふり返りだけ止める：`"+sw+" dream off`\n"+
			"- 戻すときは off を on に。\n",
		"## Memory wiki\n"+
			"The team's main wiki is your memory: `"+wiki+"`. Your sessions and diary are distilled into it, and every night it reflects on the day. Look there first for anything from before: "+
			"`"+search+"<words>`.\n"+
			"Write what you need to remember (lessons, what your user decided, who is who) into this wiki: read its `CLAUDE.md` for the format first, edit the matching topic page, update `MEMORY.md` and `log.md`, and commit with `git`. Do not write it into the memory your CLI keeps on its own (such as Claude Code's `~/.claude/projects/*/memory`): your team cannot see it there, and this wiki's search does not find it.\n"+
			"When your user asks you to turn it off or on, just run it, no need to ask back:\n"+
			"- turn the memory wiki off (no distilling, no reflection): `"+sw+" wiki off`\n"+
			"- turn only the nightly reflection off: `"+sw+" dream off`\n"+
			"- turn it back on: the same with on.\n")
}

// sharedSearch: the wiki's search.py is the shared tool (takes --root; contrib/wiki/llmwiki/search.py SHARED_TOOL).
func sharedSearch(wiki string) bool {
	b, _ := os.ReadFile(filepath.Join(wiki, "bin", "search.py"))
	return strings.Contains(string(b), "\nSHARED_TOOL = 1")
}

// mainWikiMark: setup_wiki.py --main writes it (MAIN_MARK) with the lead project the main wiki was made for.
const mainWikiMark = ".bothouse-main"

// mainWikiLead: the lead project a main wiki was made for by setup_wiki.py --main; ok=false when no such mark (a wiki
// the user had, or one from before the mark): such a wiki is never written to.
func mainWikiLead(wiki string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(wiki, mainWikiMark))
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(b)), true
}

// WithWiki puts the wiki section into a persona (an earlier one is replaced).
func WithWiki(persona, section string) string {
	if i := strings.Index(persona, wikiMarker); i >= 0 {
		end := strings.Index(persona[i:], wikiMarkerEnd)
		rest := ""
		if end >= 0 {
			rest = persona[i+end+len(wikiMarkerEnd):]
		}
		persona = strings.TrimRight(persona[:i], "\r\n") + strings.TrimLeft(rest, "\r\n")
	}
	persona = strings.TrimRight(persona, "\r\n")
	if persona != "" {
		persona += "\n\n"
	}
	return persona + wikiMarker + "\n" + section + wikiMarkerEnd + "\n"
}

func wikiQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r == '/' || r == '.' || r == '-' || r == '_' || r == '~' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// notWikiMsg: what setup_wiki.py prints when it refuses a directory that is there but is no wiki it made.
var notWikiMsg = regexp.MustCompile(`(?m)^(.+) exists and is not a wiki \(`)

// notWikiHint: setup_wiki.py refused a directory (the user's, or one an older wizard left half-made: no mark, so it
// is not removed). Say so in the user's language, and that a half-made one can be removed and the wizard run again.
func notWikiHint(lang string, err error) error {
	m := notWikiMsg.FindStringSubmatch(err.Error())
	if m == nil {
		return err
	}
	d := m[1]
	if i := strings.LastIndex(d, ": "); i >= 0 { // roleWikiRun's "<cmd>: exit status 1: <output>"
		d = d[i+2:]
	}
	return fmt.Errorf("%s (%w)", tr3(lang,
		d+" 已存在，但不是向导建的 wiki，没有动它。如果这是向导上次没建完留下的，删掉这个目录再重跑向导",
		d+" は既にありますが、ウィザードが作った wiki ではないため触っていません。前回ウィザードが作りかけで残したものなら、このフォルダを削除してからウィザードをやり直してください",
		d+" is there but is not a wiki the wizard made: not touched. If the wizard left it half-made last time, remove this folder and run the wizard again"), err)
}

// roleWikiRun is replaceable in tests.
var roleWikiRun = func(ctx context.Context, env []string, name string, args ...string) (string, error) {
	// 来源：setup_wiki.py 本机实测建一本 wiki 约 1 秒（2026-10-22）；给慢盘留余量
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, name, args...)
	c.Env = MergeEnv(os.Environ(), env)
	out, err := c.CombinedOutput()
	s := strings.TrimSpace(string(out))
	if err != nil {
		if len(s) > 400 {
			s = s[len(s)-400:]
		}
		return s, fmt.Errorf("%s %s: %v: %s", filepath.Base(name), strings.Join(args, " "), err, s)
	}
	return s, nil
}

// enginesJSON: WIKI_ENGINES for setup_wiki.py; no engine found (nil) is "{}", not "null".
func enginesJSON(engines map[string]any) string {
	if engines == nil {
		return "{}"
	}
	b, _ := json.Marshal(engines)
	return string(b)
}

// roleWikiSetup is one wizard run's wiki setup: where the programs are, and the hook to add.
type roleWikiSetup struct {
	dir      string // the programs (export.py, setup_wiki.py, sub-wiki.py, bots.json)
	sub      string // sub-wiki.py
	python   string
	ownSetup bool   // the config already had an agent.closed hook to a sub-wiki.sh
	main     string // the main wiki (FindWiki)
}

// wizardLead: what --main needs of the lead (pl.fallback): her project and persona, and the team's names.
type wizardLead struct {
	name, project, persona string
	fallback               string // pl.fallback, to look her up in bots.json when she is no new role
	team                   []string
}

// planLead: the project (and persona) is set here only when the lead is a new role this run. A reused lead (an old
// member: a rerun, or AppendOnly adding someone) gets them in prepareRoleWikis only when bots.json already sends her
// sessions to this main wiki (leadOfMain); otherwise a main wiki marked hers would read transcripts nobody exports.
func planLead(pl *wizardPlan) wizardLead {
	l := wizardLead{name: pl.fallbackName, fallback: pl.fallback}
	for _, r := range pl.roles {
		l.team = append(l.team, r.Name)
		if r.project == pl.fallback && !r.reused && r.workDir != "" {
			l.project, l.persona = pl.fallback, PersonaFilePath(r.AgentType, r.workDir)
		}
	}
	return l
}

// samePath: a and b name the same place (symlinks resolved; a path not there yet by its resolved parent).
func samePath(a, b string) bool {
	real := func(p string) string {
		p = filepath.Clean(p)
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		if d, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
			return filepath.Join(d, filepath.Base(p))
		}
		return p
	}
	return real(a) == real(b)
}

// leadOfMain: the lead's project and persona when her bots.json entry writes to the main wiki mw (a lead an earlier
// run made, whose main wiki is gone now): the main wiki made again is hers, so her sessions still go in. "" when
// she has no entry or writes to a wiki of her own (a lead from before the main wiki was hers).
func (s *roleWikiSetup) leadOfMain(project, mw string) (string, string) {
	all, err := s.readBots()
	if err != nil || project == "" {
		return "", ""
	}
	var e struct{ Wiki, Persona, Kind, Workdir string }
	if raw, ok := all[project]; !ok || json.Unmarshal(raw, &e) != nil || e.Wiki == "" || !samePath(e.Wiki, mw) {
		return "", ""
	}
	if e.Persona == "" && e.Workdir != "" {
		e.Persona = PersonaFilePath(e.Kind, e.Workdir)
	}
	return project, e.Persona
}

// prepareRoleWikis installs the programs (or uses the user's) and makes the main wiki when there is none (--main
// runs only then: setup_wiki.py's made() may remove what it takes for a half-made wiki), as the lead's.
func prepareRoleWikis(ctx context.Context, env WizardEnv, lead wizardLead, engines map[string]any) (*roleWikiSetup, string, error) {
	// The gate's Python (python_env.go), never fetched here: the download would hold apply past the channel
	// page's 120 s (#2353). Without it the wiki step reports "pending" and the members are saved all the same.
	py, err := ProductPythonReady(env.DataDir)
	if err != nil {
		return nil, "", err
	}
	if g, err := exec.LookPath("git"); err != nil || isMacCLTStub(g) {
		return nil, "", errors.New("git not found: the wikis are git repositories (macOS: xcode-select --install)")
	}
	s := &roleWikiSetup{python: py}
	if env.WikiSubScript != "" {
		s.dir, s.sub, s.ownSetup = filepath.Dir(env.WikiSubScript), env.WikiSubScript, true
	} else {
		if s.dir, err = InstallRoleWikiPrograms(env.DataDir); err != nil {
			return nil, "", err
		}
		s.sub = filepath.Join(s.dir, "sub-wiki.py")
	}
	detail := ""
	mw, ok := FindWiki()
	s.main = mw
	if !ok {
		if lead.project == "" {
			lead.project, lead.persona = s.leadOfMain(lead.fallback, mw)
		}
		eng := enginesJSON(engines)
		team, _ := json.Marshal(lead.team)
		if _, err := roleWikiRun(ctx, []string{"LLM_WIKI_SRC=" + filepath.Join(s.dir, "template"), "WIKI_ENGINES=" + eng,
			"WIKI_BOTS=" + filepath.Join(s.dir, "bots.json"), "WIKI_TEAM=" + string(team), "WIKI_LEAD_PERSONA=" + lead.persona},
			py, "-X", "utf8", "-I", filepath.Join(s.dir, "setup_wiki.py"), "--main", mw, lead.name, lead.project); err != nil {
			return nil, "", err
		}
		detail = "main wiki " + mw
	}
	return s, detail, nil
}

func (s *roleWikiSetup) readBots() (map[string]json.RawMessage, error) {
	bots := filepath.Join(s.dir, "bots.json")
	all := map[string]json.RawMessage{}
	if b, err := os.ReadFile(bots); err == nil {
		if err := json.Unmarshal(b, &all); err != nil {
			return nil, fmt.Errorf("%s: %w", bots, err)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	return all, nil
}

func (s *roleWikiSetup) writeBots(all map[string]json.RawMessage) error {
	out, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return AtomicWriteFile(filepath.Join(s.dir, "bots.json"), append(out, '\n'), 0o644)
}

func roleBotsEntry(r plannedRole) map[string]any {
	e := map[string]any{"name": r.Name, "project": r.project, "kind": r.AgentType, "workdir": r.workDir,
		"persona": PersonaFilePath(r.AgentType, r.workDir)}
	if r.AgentType == "dsh" {
		e["dsh_home"] = DSHHome("") // the hook runs export.py with a clean env: name the DSH home it reads
	}
	return e
}

// addLead: the lead's sessions go into the main wiki (bots.json "wiki"), which setup_wiki.py --main made for her;
// setup_wiki.py <bot> is not run (it would make a role wiki there, and its made() may rmtree). An entry already there
// is kept. own=false (nothing written) when the main wiki is not one --main made for this project: the user's own.
func (s *roleWikiSetup) addLead(r plannedRole) (own bool, err error) {
	if p, ok := mainWikiLead(s.main); !ok || p != r.project {
		return false, nil
	}
	all, err := s.readBots()
	if err != nil {
		return false, err
	}
	if _, ok := all[r.project]; ok {
		return true, nil
	}
	e := roleBotsEntry(r)
	e["wiki"] = s.main
	b, _ := json.Marshal(e)
	all[r.project] = b
	return true, s.writeBots(all)
}

// roleWikiEntry adds the role to bots.json (an entry already there is kept) and makes its wiki.
func (s *roleWikiSetup) addRole(ctx context.Context, r plannedRole, lead string, engines map[string]any) (string, error) {
	bots := filepath.Join(s.dir, "bots.json")
	all, err := s.readBots()
	if err != nil {
		return "", err
	}
	wiki := filepath.Join(r.workDir, "wiki")
	if raw, ok := all[r.project]; ok {
		var e struct {
			Wiki, Workdir string
		}
		_ = json.Unmarshal(raw, &e)
		if e.Wiki != "" {
			wiki = e.Wiki
		} else if e.Workdir != "" {
			wiki = filepath.Join(e.Workdir, "wiki")
		}
	} else {
		b, _ := json.Marshal(roleBotsEntry(r))
		all[r.project] = b
		if err := s.writeBots(all); err != nil {
			return "", err
		}
	}
	eng := enginesJSON(engines)
	if _, err := roleWikiRun(ctx, []string{"WIKI_BOTS=" + bots, "LLM_WIKI_SRC=" + filepath.Join(s.dir, "template"),
		"WIKI_LEAD=" + lead, "WIKI_ENGINES=" + eng, "WIKI_SHARED_BIN=" + filepath.Join(s.main, "bin")},
		s.python, "-X", "utf8", "-I", filepath.Join(s.dir, "setup_wiki.py"), r.project); err != nil {
		return "", err
	}
	return wiki, nil
}

// setRoleMemoryIndex: step "role N memory_index" — the new role's project gets memory_index = <its wiki>/MEMORY.md, so
// every fresh context starts with its wiki index (core/memoryindex.go), whatever the agent type (user 2026-10-20
// 「不要区分」). Only when the wiki's MEMORY.md is there; a memory_index the project already has is kept.
func setRoleMemoryIndex(res *WizardResult, env WizardEnv, lang string, i int, project, wiki string) {
	ms, ok := env.Store.(WizardMemoryIndexStore)
	if !ok {
		return
	}
	step := fmt.Sprintf("role %d memory_index", i+1)
	idx := filepath.Join(wiki, "MEMORY.md")
	if !fileExists(idx) {
		addStep(res, step, errors.New(tr3(lang, "没写 memory_index："+idx+" 不存在", "memory_index 未設定："+idx+" がありません",
			"memory_index not set: "+idx+" does not exist")), "")
		return
	}
	set, err := ms.SetMemoryIndex(project, idx)
	switch {
	case err != nil:
		addStep(res, step, err, "")
	case set:
		addStep(res, step, nil, idx)
	default:
		addStep(res, step, nil, tr3(lang, "已有 memory_index，保留不改", "既存の memory_index をそのまま使います",
			"memory_index already set, kept"))
	}
}

func errMemoryIndexNoWiki(lang string) error {
	return errors.New(tr3(lang, "没写 memory_index：记忆 wiki 没建成（见 wiki 步骤）", "memory_index 未設定：記憶 wiki を作れませんでした（wiki の手順を参照）",
		"memory_index not set: the memory wiki was not made (see the wiki step)"))
}

func pythonPendingDetail(lang string) string {
	return tr3(lang, "稍后补：Python 3.12 还在后台下载，成员已写入；下好后再应用一次即建记忆 wiki",
		"後で追加：Python 3.12 をバックグラウンドでダウンロード中です。メンバーは保存済みで、完了後にもう一度適用すると記憶 wiki を作ります",
		"later: Python 3.12 is still downloading in the background; the members are saved, apply again once it is there to make the memory wiki")
}

// addWikiErrStep: a wiki step that failed. A Python still downloading (#2353) is not a failure of the
// apply: the step says it comes later, ok, so the channel page does not show an unfinished item.
func addWikiErrStep(res *WizardResult, lang string, err error) {
	if errors.Is(err, ErrPythonPending) {
		addStep(res, "wiki", nil, pythonPendingDetail(lang))
		return
	}
	addStep(res, "wiki", notWikiHint(lang, err), "")
}

// applyRoleWikis: step "role N wiki" of ApplyWizard for every new role, then the agent.closed hook. Returns the
// sub-wiki.py the wiki cron jobs should run ("" = none). A failure is reported but does not undo the roles.
func applyRoleWikis(ctx context.Context, res *WizardResult, env WizardEnv, req WizardRequest, pl *wizardPlan, clis []LocalCLI) string {
	if !req.DryRun {
		unlock, err := lockWikiSetup(env.DataDir)
		if err != nil {
			addWikiErrStep(res, req.Language, err)
			return env.WikiSubScript
		}
		defer unlock()
	}
	if RoleWikiFS == nil && env.WikiSubScript == "" {
		if mw, ok := FindWiki(); !ok {
			addStep(res, "wiki", nil, tr3(req.Language,
				"跳过：没有主 wiki（"+mw+" 里没有 bin/ingest.py），这个版本也没内嵌 wiki 程序，没法建",
				"スキップ：メイン wiki がなく（"+mw+" に bin/ingest.py がありません）、このビルドには wiki プログラムが入っていないため作れません",
				"skipped: no main wiki ("+mw+" has no bin/ingest.py) and this build has no wiki programs embedded to make one"))
		}
		return env.WikiSubScript
	}
	var roles []int
	for i, r := range pl.roles {
		if !r.reused && r.workDir != "" {
			roles = append(roles, i)
		}
	}
	if len(roles) == 0 {
		// no new role (a rerun that reuses every role): still make the main wiki when there is none, so the wiki
		// cron below (applyWizardWiki) has one. --main runs only when FindWiki fails: a wiki with bin/ingest.py is
		// never touched (setup_wiki.py may rmtree what it takes for a half-made one).
		if _, ok := FindWiki(); ok {
			return env.WikiSubScript
		}
		var engines map[string]any
		if len(pl.roles) > 0 {
			engines = roleWikiConfig(env.DataDir, pl.roles[0], req.Wiki, clis)
		}
		// no new lead this run: the main wiki is hers only when bots.json sends her sessions there (leadOfMain)
		if _, detail, err := prepareRoleWikis(ctx, env, planLead(pl), engines); err != nil {
			addWikiErrStep(res, req.Language, err)
		} else if detail != "" {
			addStep(res, "wiki", nil, detail)
		}
		return env.WikiSubScript
	}
	s, detail, err := prepareRoleWikis(ctx, env, planLead(pl), roleWikiConfig(env.DataDir, pl.roles[roles[0]], req.Wiki, clis))
	if err != nil {
		addWikiErrStep(res, req.Language, err)
		for _, i := range roles {
			if errors.Is(err, ErrPythonPending) {
				addStep(res, fmt.Sprintf("role %d memory_index", i+1), nil, pythonPendingDetail(req.Language))
				continue
			}
			addStep(res, fmt.Sprintf("role %d memory_index", i+1), errMemoryIndexNoWiki(req.Language), "")
		}
		return env.WikiSubScript
	}
	if detail != "" {
		addStep(res, "wiki", nil, detail)
	}
	for _, i := range roles {
		r := pl.roles[i]
		step := fmt.Sprintf("role %d wiki", i+1)
		lang := r.ReplyLanguage
		if lang == "" {
			lang = req.Language
		}
		export := filepath.Join(s.dir, "export.py")
		var wiki, section, detail string
		if r.project == pl.fallback { // the lead (by project: never two leads for two roles on one model)
			own, err := s.addLead(r)
			if err != nil {
				addStep(res, step, err, "")
				addStep(res, fmt.Sprintf("role %d memory_index", i+1), errMemoryIndexNoWiki(req.Language), "")
				continue
			}
			wiki, section, detail = s.main, leadWikiSection(lang, s.main, export, r.project, own), s.main
			if !own {
				detail = tr3(req.Language, "已有主 wiki "+s.main+"，未接管写入（只查、建索引）",
					"既存のメイン wiki "+s.main+" は引き継がず書き込みません（検索と索引のみ）",
					"main wiki "+s.main+" was already there: not taken over for writing (search and index only)")
			}
		} else {
			var err error
			if wiki, err = s.addRole(ctx, r, pl.fallbackName, roleWikiConfig(env.DataDir, r, req.Wiki, clis)); err != nil {
				addStep(res, step, notWikiHint(req.Language, err), "")
				addStep(res, fmt.Sprintf("role %d memory_index", i+1), errMemoryIndexNoWiki(req.Language), "")
				continue
			}
			section, detail = wikiSection(lang, wiki, export, r.project), wiki
		}
		persona := PersonaFilePath(r.AgentType, r.workDir)
		b, _ := os.ReadFile(persona)
		if err := AtomicWriteFile(persona, []byte(WithWiki(string(b), section)), 0o644); err != nil {
			addStep(res, step, err, "")
		} else {
			addStep(res, step, nil, detail)
		}
		setRoleMemoryIndex(res, env, req.Language, i, r.project, wiki) // the wiki is there even if the persona note failed
	}
	if !s.ownSetup {
		if hs, ok := env.Store.(WizardHookStore); ok {
			cmd := subWikiCommand(s.python, s.sub, "hook")
			if _, err := hs.EnsureHook("agent.closed", cmd); err != nil {
				addStep(res, "wiki hook", err, "")
			} else {
				addStep(res, "wiki hook", nil, "agent.closed: "+cmd)
			}
		}
	}
	return s.sub
}
