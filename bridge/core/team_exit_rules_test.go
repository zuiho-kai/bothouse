package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core/team"
	teamrules "github.com/chenhg5/cc-connect/core/team_rules"
)

// The workspace exit rules are one file (team_rules/team-exit-rules.json);
// DSH collab runs the same cases in team-exit.test.mjs, so a rule judged differently on either side
// fails one of them.
type teamExitCases struct {
	Evidence []struct {
		Body string   `json:"body"`
		Want []string `json:"want"`
	} `json:"evidence"`
	Judge []struct {
		Name    string `json:"name"`
		Reply   string `json:"reply"`
		Known   []int  `json:"known"`
		Bounces int    `json:"bounces"`
		Want    struct {
			Kind     string   `json:"kind"`
			ID       int      `json:"id"`
			Line     string   `json:"line"`
			Problems []string `json:"problems"`
			Legacy   bool     `json:"legacy"`
		} `json:"want"`
	} `json:"judge"`
	Split []struct {
		Body string `json:"body"`
		Want struct {
			Summary string `json:"summary"`
			Detail  string `json:"detail"`
		} `json:"want"`
	} `json:"split"`
	Pick []struct {
		Name  string `json:"name"`
		Named int    `json:"named"`
		Items []struct {
			ID    int    `json:"id"`
			Here  bool   `json:"here"`
			Bound string `json:"bound"`
		} `json:"items"`
		Want int `json:"want"`
	} `json:"pick"`
	Bounce []struct {
		Kind     string   `json:"kind"`
		Problems []string `json:"problems"`
		Want     string   `json:"want"`
	} `json:"bounce"`
}

// exitRuleText resolves a case's rule key ("ask.missing_category", "headline.unknown_id:9").
func exitRuleText(t *testing.T, ref string) string {
	t.Helper()
	key, id, _ := strings.Cut(ref, ":")
	var doc map[string]map[string]any
	b := teamrules.ExitRules
	_ = json.Unmarshal(b, &doc)
	group, name, _ := strings.Cut(key, ".")
	text, ok := doc[group][name].(string)
	if !ok {
		t.Fatalf("case names rule %q, not in %s", ref, teamExitRulesFile)
	}
	return strings.NewReplacer("{id}", id, "{hits}", id).Replace(text)
}

func TestTeamExitSharedCases(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("team_rules", "testdata", "team-exit-cases.json"))
	if os.IsNotExist(err) {
		t.Skipf("source tree not present: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	var cases teamExitCases
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	texts := func(refs []string) []string {
		var out []string
		for _, r := range refs {
			out = append(out, exitRuleText(t, r))
		}
		return out
	}
	for _, c := range cases.Evidence {
		if got, want := team.AskEvidenceProblems(c.Body), texts(c.Want); !reflect.DeepEqual(got, want) {
			t.Errorf("evidence %q = %q, want %q", c.Body, got, want)
		}
	}
	for _, c := range cases.Judge {
		kind, body, ok := team.ParseExitKind(c.Reply)
		if !ok {
			if c.Want.Kind != "" {
				t.Errorf("judge %s: no mark read, want %q", c.Name, c.Want.Kind)
			}
			continue
		}
		if kind != c.Want.Kind {
			t.Errorf("judge %s: kind %q, want %q", c.Name, kind, c.Want.Kind)
			continue
		}
		known := func(id int) bool {
			for _, k := range c.Known {
				if k == id {
					return true
				}
			}
			return false
		}
		v := team.JudgeExit(kind, body, false, known, c.Bounces)
		want := team.ExitVerdict{ID: c.Want.ID, Line: c.Want.Line, Problems: texts(c.Want.Problems), Legacy: c.Want.Legacy}
		if !reflect.DeepEqual(v, want) {
			t.Errorf("judge %s: %+v, want %+v", c.Name, v, want)
		}
	}
	for _, c := range cases.Split {
		if s, d := team.ExitSplit(c.Body); s != c.Want.Summary || d != c.Want.Detail {
			t.Errorf("split %q = %q / %q, want %q / %q", c.Body, s, d, c.Want.Summary, c.Want.Detail)
		}
	}
	for _, c := range cases.Pick {
		var items []team.ExitTaskCand
		for _, it := range c.Items {
			items = append(items, team.ExitTaskCand{ID: it.ID, Here: it.Here, Bound: it.Bound})
		}
		if got := team.ExitTaskPick(c.Named, items); got != c.Want {
			t.Errorf("pick %s: %d, want %d", c.Name, got, c.Want)
		}
	}
	for _, c := range cases.Bounce {
		if got := team.ExitBounceText(c.Kind, c.Problems); got != c.Want {
			t.Errorf("bounce %s:\n got %s\nwant %s", c.Kind, got, c.Want)
		}
	}
}

// The exit code holds no formats or texts of its own: they are read from the rules file.
func TestTeamExitRulesNotHardcoded(t *testing.T) {
	var doc struct {
		Headline map[string]string `json:"headline"`
		Ask      map[string]string `json:"ask"`
	}
	b := teamrules.ExitRules
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, m := range []map[string]string{doc.Headline, doc.Ask} {
		for k, v := range m {
			if !strings.HasSuffix(k, "_re") {
				texts = append(texts, strings.SplitN(v, "（", 2)[0])
			}
		}
	}
	files := []string{"team_exit.go", "team_exit_headline.go", "team_ask_evidence.go", filepath.Join("team", "exit_rules.go")}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range texts {
			if strings.Contains(string(src), s) {
				t.Errorf("%s: writes 「%s」 itself; read it from %s", f, s, teamExitRulesFile)
			}
		}
	}
}

func TestJargonProductNamesAndLinks(t *testing.T) {
	for _, text := range []string{"DeepSeek 与 OpenClaw 并排图已补", "邀请：https://discord.gg/fooBar，文档 https://example.com/a-b/file.md#123"} {
		if got := team.JargonProblems(text); len(got) != 0 {
			t.Errorf("%q: %v", text, got)
		}
	}
}

func TestJargonStillRejectsInternalIdentifiers(t *testing.T) {
	for _, text := range []string{"fooBar", "~/x/y", "#123", "https://discord.gg/ok 后面 fooBar"} {
		if got := team.JargonProblems(text); len(got) == 0 {
			t.Errorf("%q was allowed", text)
		}
	}
}

// TestSelfRouteProblems verifies that delegatable user hand-offs bounce while genuinely human-only
// and decision asks pass.
func TestSelfRouteProblems(t *testing.T) {
	back := []string{
		// Asking the user to run a local shell script via sudo.
		"[ask] #101 背景：成员隔离要做到系统拦截，代码已写完推上去，只差在本机真测一遍，这一步要你的管理员密码。\n做了什么：角色可以换一个单独的系统账号跑。\n要你做的：在本机终端跑一次 sudo zsh ~/.bothouse/roles/worker/notes/runs/101/setup-testuser.sh，输一次密码。跑完回我一句「好了」。\n我加的：新增三条命令。\n自验：本机单测过\n类别：权限确认",
		// Plain reply asking the user to copy files into a test directory.
		"请把更新后的规则文件和 gate 放进 /tmp/iso.O9CP9P/home/.bothouse/collaboration/。或者让我切到 iso.usWPPc 那份，我一收到确认就重交",
		"[report] #1 背景：x\n做了什么：y\n要你做的：把新包拷到 /Applications 里替换一下\n给你的：无\n我加的：无",
		"[report] #102 背景：桥配置改好了。\n已改好。\n要你做的：你现在重启一下桥。\n给你的：无\n我加的：无\n细节：\n入口自验：\n```\nok\n```\n用户原话逐条：\n- 「你现在就重启吧」—— 做到",
		"[report] #102 背景：桥配置改好了。\n已改好。\n要你做的：\n1. 重启一下桥\n给你的：无\n我加的：无",
		"【结论】改好了。\n【要你做的】在设置里打开辅助功能权限。",
	}
	for _, s := range back {
		if p := team.SelfRouteProblems(s); p == nil {
			t.Errorf("should go back: %q", s)
		} else if !strings.Contains(p[0], "换路") || !strings.Contains(p[0], "自己") {
			t.Errorf("reason must name another route: %q", p[0])
		}
	}
	pass := []string{
		"[report] #1 背景：x\n做了什么：已在本机跑过 sudo 以外的隔离测试\n要你做的：没有（命令我已跑完）\n给你的：无\n我加的：无",
		"[ask] #2 背景：x\n做了什么：y\n要你做的：手机上扫码登录一下站点，我好发布\n我加的：无",
		"[ask] #3 背景：x\n做了什么：y\n要你做的：确认付款 ¥320 下单打板\n我加的：无",
		"[ask] #4 背景：x\n做了什么：y\n要你做的：定方向：A 继续修旧版，B 换新框架；我推荐 B\n我加的：无",
		"[ask] #5 背景：x\n做了什么：y\n要你做的：同意发到公开平台吗\n我加的：无",
		"[ask] #6 背景：x\n做了什么：y\n要你做的：删掉旧的三个分支和 2 TB 缓存，删了恢复不了，同意吗\n我加的：无",
		"【结论】我已经在终端里跑过了，结果正常。\n【要你做的】没有。",
		"我把文件放进测试目录了，重启后生效。",
		// Action after 「我就」 is the agent's own next step.
		"[ask] #7 背景：x\n做了什么：y\n要你做的：看一眼发版说明，回「发」我就合主干、打标签、等出包，再实装一次插件核体积和耗时。\n我加的：无",
		// Negated restart phrase.
		"[ask] #9 背景：x\n做了什么：y\n要你做的：在个人设置里生成令牌私信发我。我存进本机文件，接上就生效，不用再重启。\n我加的：无",
		// Noun usage ("装法上") is not an install hand-off.
		"[ask] #8 背景：x\n做了什么：y\n要你做的：二选一。A：照现在这样。B：做系统层面的拦截。我把成员命令也接到这种装法上。我推荐 B。\n我加的：无",
		// Quoted 「要你做的」 inside details scope list is not the report's section.
		"[report] #103 背景：x\n做了什么：y\n要你做的：没有\n给你的：无\n我加的：无\n细节：\n交接范围逐项：\n- 改：汇报和提问里「要你做的」出现让用户放文件、跑命令、改设置这类话，程序打回让它自己找路 —— 上一棒已做",
		// Quoted nested reply inside 「用户原话逐条」 containing 「要你做的：」 and 「你现在就重启吧」.
		"[report] #104 背景：你问要不要开公网。\n已上线。\n要你做的：没有\n给你的：https://app.example.com\n我加的：无\n细节：\n入口自验：\n```\n200 OK\n```\n用户原话逐条：\n- 「[replying to helper: 没口令只看到「需要访问口令」。 要你做的：手机第一次打开要带上口令。 给你的：https://alt.example.com] 口令是什么」—— 无关\n- 「网关离线 还有这个 你现在就重启吧」—— 无关",
		// Report without a 「细节：」 heading; quoted lines after 「我加的：」 must not be scanned.
		"[report] #104 背景：你问要不要开公网。\n已上线。\n要你做的：没有\n给你的：https://app.example.com\n我加的：无\n用户原话逐条：\n- 「[replying to helper: 要你做的：手机打开]」—— 无关\n- 「你现在就重启吧」—— 无关",
		// 「背景」 quotes 「要你做的：重启」 while the real 「要你做的」 says 没有.
		"[report] #102 背景：修交回检查把「要你做的：重启」误判的问题。\n已修好。\n要你做的：没有\n给你的：无\n我加的：无",
		// Fenced code block in 「细节」 contains a line starting with 「要你做的：重启」.
		"[report] #102 背景：修误判。\n已修好。\n要你做的：没有\n给你的：无\n我加的：无\n细节：\n入口自验：\n```\n要你做的：重启\n```",
		// Non-empty 「要你做的」 must stop at 「给你的：」 and not scan the give line.
		"[report] #2 背景：选路线。\n两种方案都测了。\n要你做的：定方向：A 还是 B\n给你的：/Users/x/重启说明.md\n我加的：无",
	}
	for _, s := range pass {
		if p := team.SelfRouteProblems(s); p != nil {
			t.Errorf("should pass: %q → %v", s, p)
		}
	}
	if p := team.ReportPreflight(back[0], ""); !strings.Contains(strings.Join(p, "；"), "换路") {
		t.Errorf("preflight misses the self-route check: %v", p)
	}
	// ReportPreflight passes when 「用户原话逐条」 quotes a restart while 「要你做的」 is 没有,
	// and blocks when 「要你做的」 actually asks the user to restart.
	quotedRestartReport := "[report] #104 背景：你问要不要开公网。\n已上线。\n要你做的：没有\n给你的：https://app.example.com\n我加的：无\n细节：\n入口自验：\n```\n200 OK\n```\n用户原话逐条：\n- 「[replying to helper: 没口令只看到「需要访问口令」。 要你做的：手机第一次打开要带上口令。] 口令是什么」—— 无关\n- 「还有这个 你现在就重启吧」—— 无关"
	if p := team.ReportPreflight(quotedRestartReport, ""); p != nil {
		t.Errorf("preflight false-positived on quoted restart in details: %v", p)
	}
	realRestartReport := "[report] #102 背景：桥配置改好了。\n已改好。\n要你做的：你现在重启一下桥。\n给你的：无\n我加的：无\n细节：\n入口自验：\n```\nok\n```\n用户原话逐条：\n- 「你现在就重启吧」—— 做到"
	if p := team.ReportPreflight(realRestartReport, ""); !strings.Contains(strings.Join(p, "；"), "换路") {
		t.Errorf("preflight failed to block real restart hand-off: %v", p)
	}
	if got := team.UserTodo(quotedRestartReport); got != "" {
		t.Errorf("UserTodo leaked details/quotes: %q", got)
	}
	if got := team.UserTodo("[report] #2 背景：选路线。\n测了。\n要你做的：定方向：A 还是 B\n给你的：https://example.com/a\n我加的：无"); got != "定方向：A 还是 B" {
		t.Errorf("UserTodo bled into 给你的: %q", got)
	}
}

func TestLoadExitRulesFile(t *testing.T) {
	t.Cleanup(team.ResetExitRules)

	dir := t.TempDir()
	// Partial override: raise max_sentences from 2 to 4 and customize self_route message while keeping all other defaults.
	overridePath := filepath.Join(dir, "exit-rules-override.json")
	overrideJSON := `{"length":{"max_sentences":4},"self_route":{"msg":"CUSTOM_SELF_ROUTE:{hit}"}}`
	if err := os.WriteFile(overridePath, []byte(overrideJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := team.LoadExitRulesFile(overridePath); err != nil {
		t.Fatalf("LoadExitRulesFile: %v", err)
	}
	threeSentences := "背景：第一句。第二句。第三句。\n做了什么：完成了。\n要你做的：没有。\n我加的：无"
	if p := team.LengthProblems(threeSentences); len(p) != 0 {
		t.Fatalf("expected 3 sentences to pass with max_sentences=4, got %v", p)
	}
	if p := team.SelfRouteProblems("[report] #1 背景：x\n做了什么：y\n要你做的：你现在重启一下桥。\n给你的：无\n我加的：无"); len(p) != 1 || !strings.HasPrefix(p[0], "CUSTOM_SELF_ROUTE:") {
		t.Fatalf("expected custom self_route message, got %v", p)
	}

	// Invalid JSON, bad regex, or missing file must return an error without breaking active rules.
	badJSON := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(badJSON, []byte("{not-json"), 0o600)
	if err := team.LoadExitRulesFile(badJSON); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
	badRegex := filepath.Join(dir, "bad-regex.json")
	_ = os.WriteFile(badRegex, []byte(`{"headline_re":"[unclosed"}`), 0o600)
	if err := team.LoadExitRulesFile(badRegex); err == nil {
		t.Fatal("expected error for invalid regex")
	}
	for name, payload := range map[string]string{
		"empty-kinds.json":  `{"kinds":[]}`,
		"short-parts.json":  `{"length":{"parts":["背景","做了什么"]}}`,
		"empty-regex.json":  `{"headline_re":""}`,
		"empty-sr-re.json":  `{"self_route":{"hand_re":""}}`,
	} {
		p := filepath.Join(dir, name)
		_ = os.WriteFile(p, []byte(payload), 0o600)
		if err := team.LoadExitRulesFile(p); err == nil {
			t.Fatalf("expected validation error for %s", name)
		}
	}
	if err := team.LoadExitRulesFile(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("expected error for missing file")
	}
	if team.ActiveExitRules().Length.MaxSentences != 4 {
		t.Fatalf("active rules mutated after failed load: max_sentences=%d", team.ActiveExitRules().Length.MaxSentences)
	}

	// Empty path resets to embedded defaults (max_sentences = 2).
	if err := team.LoadExitRulesFile(""); err != nil {
		t.Fatalf("reset via empty path: %v", err)
	}
	if p := team.LengthProblems(threeSentences); len(p) == 0 {
		t.Fatal("expected 3 sentences to fail after resetting to embedded default max_sentences=2")
	}
}

// teamExitRulesFile is the embedded source of workspace [ask]/[report] validation rules,
// covered by the shared cases in team_rules/testdata/team-exit-cases.json.
const teamExitRulesFile = "team_rules/team-exit-rules.json"
