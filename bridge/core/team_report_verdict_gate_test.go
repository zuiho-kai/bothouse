package core

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVerdictGateProblem(t *testing.T) {
	rec := &pendingReport{Board: 46}
	cases := []struct {
		name    string
		verdict string
		want    string // substring of the refusal, "" for accepted
	}{
		{"checked against the user's goal", "逐条：修汇报做到了，线上日志有 report posted", ""},
		{"all items done", "逐条都做到了，用户原话要的结果在日志里", ""},
		{"absolved unread", "没看的部分：无。逐条都做到了", ""},
		{"only numbers checked", "只核了数字表，未读 summary 全文", "没看完/没核"},
		{"goal not met", "结论没过关、最近差 1 个点、建议换路，放行", "目标没达到"},
		{"left to the user", "逐条做完了，等用户定下一步", "决定留给了别人"},
		{"left to the lead and user", "等主角色和用户定", "决定留给了别人"},
		{"not done", "第 3 条没做到，先放行", "目标没达到"},
		// #2208: honest notes that a check/step/gate did not pass are not "the goal was missed".
		{"#2208 pass verdict", "逐条：①「有什么问题吗」——非作者逐行看完 7 个文件，对照 #2422 三条完成标准逐条核，没找到要修的问题；②「有问题就修」——没有要修的；③「符合目标就合」——CI 重跑后检查全部通过（我刚核过，没有未通过项），PR 已在 01:43 合进 develop（GitHub 记录 16:43 UTC，在用户放行之后）。疑点判定：合并闸门登记要线上入口的证据，这次没装线上，登记不上符合预期，不影响合并；本地两个 core 失败是本机环境问题，CI 干净环境里 core-1、core-2 都过了。", ""},
		{"gate record not passed", "逐条都做到了；合并闸门登记未通过，要线上证据，不影响合并", ""},
		{"tests failing on develop too", "逐条做到了，有 2 个用例未通过，develop 原样也不过", ""},
		{"goal not passed", "用户要的效果未通过，先放行", "目标没达到"},
		{"one item left undone", "逐条：用户原话 ①做到 ②做到 ③没做到，③已另开 #47 接着做", "目标没达到"},
		// #2404: a verdict that cites the board's section name is not handing the
		// decision to the user. Only what the verdict itself says is read.
		{"quoted board section", "逐条都做到了；任务板的分栏名是「等你定」，那是引用，这件我已核完", ""},
		{"quoted deferral is a citation", "逐条都做到了，交回里那句「等用户定」是转述别人，不是我的结论", ""},
		{"circled board label", "①等你定 这一栏说的是别人的活，这件逐条都做到了", ""},
		{"quoted unmet word is a citation", "交回里写着「没过关」，但那是上一轮的事；这一轮逐条都做到了", ""},
		{"real deferral outside the quote", "「等你定」只是分栏名；这件事下一步等用户定", "决定留给了别人"},
		{"real deferral in the same sentence", "「等你定」是分栏名，这件也等你定下一步", "决定留给了别人"},
		{"unclosed quote keeps its words", "他说「等你定", "决定留给了别人"},
		// #2758 / #2764: unnumbered "I'll finish the rest myself" is refused; numbered/backlog/dropped passes.
		{"unnumbered self-hold refused", "逐条都过了，剩两件小的我自己收", "剩余项"},
		{"numbered self-hold passes", "逐条都过了，剩两件小的已开卡 #2799 我自己收", ""},
		{"dropped self-hold passes", "逐条都过了，那两件小改写明放弃不再我自己收", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := verdictGateProblem(rec, tc.verdict)
			if tc.want == "" {
				if got != "" {
					t.Fatalf("verdict %q refused: %s", tc.verdict, got)
				}
				return
			}
			if !strings.Contains(got, tc.want) {
				t.Fatalf("verdict %q: got %q, want %q", tc.verdict, got, tc.want)
			}
		})
	}
}

// A progress report (等外部) is not final: its verifier may report a partial check.
func TestVerdictGateSkipsProgressAndBatch(t *testing.T) {
	for _, rec := range []*pendingReport{{Board: 46, Waiting: true}, {Board: 46, Batch: true}} {
		if got := verdictGateProblem(rec, "没过关，等用户定"); got != "" {
			t.Fatalf("progress/batch report refused: %s", got)
		}
	}
}

// The refused pass keeps the report held: nothing reaches the chat and the lead can still ask or
// send the work back in the same turn.
func TestHeldReportPassRefusedWhenVerdictSaysUnchecked(t *testing.T) {
	e, p, _, item := heldFixture(t)
	holdForTest(t, e, p, item, "")
	if w := verdictCall(t, e, 46, "pass", "只核了数字表，未读 summary 全文"); w.Code != http.StatusConflict {
		t.Fatalf("unchecked pass = %d %s", w.Code, w.Body)
	}
	if got := p.sentTo("discord:chat1"); len(got) != 0 {
		t.Fatalf("posted on a refused pass: %q", got)
	}
	rec := e.heldReportFor(46)
	if rec == nil || !rec.Held {
		t.Fatalf("refused pass ended the held report: %+v", rec)
	}
	if w := verdictCall(t, e, 46, "pass", "逐条：修汇报做到了，线上日志有 report posted"); w.Code != http.StatusOK {
		t.Fatalf("valid pass after refusal = %d %s", w.Code, w.Body)
	}
	if got := p.sentTo("discord:chat1"); len(got) != 1 {
		t.Fatalf("valid pass posted %d times", len(got))
	}
}

func verdictScopeCall(t *testing.T, e *Engine, board int, action, verdict string, scopeChecked bool, unverified string) *httptest.ResponseRecorder {
	t.Helper()
	s := &APIServer{engines: map[string]*Engine{e.name: e}}
	b, _ := json.Marshal(map[string]any{
		"board":         board,
		"action":        action,
		"verdict":       verdict,
		"scope_checked": scopeChecked,
		"unverified":    unverified,
	})
	w := httptest.NewRecorder()
	s.handleTeamReportVerdict(w, httptest.NewRequest(http.MethodPost, "/team/report/verdict", bytes.NewReader(b)))
	return w
}

func TestVerdictGateExplicitScopeDeclarations(t *testing.T) {
	t.Run("default refuses incomplete wording without explicit declaration", func(t *testing.T) {
		e, p, _, item := heldFixture(t)
		holdForTest(t, e, p, item, "")
		if w := verdictScopeCall(t, e, 46, "pass", "只核了数字表，未读 summary 全文", false, ""); w.Code != http.StatusConflict {
			t.Fatalf("status = %d %s, want 409", w.Code, w.Body)
		} else if !strings.Contains(w.Body.String(), "--scope-checked") || !strings.Contains(w.Body.String(), "--unverified") {
			t.Fatalf("conflict hint = %q, want --scope-checked and --unverified guidance", w.Body.String())
		}
	})

	t.Run("scope_checked allows root-cause wording in verdict", func(t *testing.T) {
		for _, verdict := range []string{
			"逐条：已修复未核对输入边界导致的缺陷，单测通过",
			"逐条：已修复「未验/没核」字眼误拒缺陷，单测通过",
		} {
			e, p, _, item := heldFixture(t)
			holdForTest(t, e, p, item, "")
			if w := verdictScopeCall(t, e, 46, "pass", verdict, true, ""); w.Code != http.StatusOK {
				t.Fatalf("verdict %q status = %d %s, want 200", verdict, w.Code, w.Body)
			}
			if got := p.sentTo("discord:chat1"); len(got) != 1 {
				t.Fatalf("verdict %q posted = %d, want 1", verdict, len(got))
			}
		}
	})

	t.Run("unverified carries out-of-scope note without blocking pass", func(t *testing.T) {
		e, p, _, item := heldFixture(t)
		holdForTest(t, e, p, item, "")
		rec := e.heldReportFor(46)
		if w := verdictScopeCall(t, e, 46, "pass", "逐条：单测与接口校验已通过", false, "生产环境部署与全仓回归未查（不属本轮范围）"); w.Code != http.StatusOK {
			t.Fatalf("status = %d %s, want 200", w.Code, w.Body)
		}
		if got := p.sentTo("discord:chat1"); len(got) != 1 {
			t.Fatalf("posted = %d, want 1", len(got))
		}
		tv, ok := taskVerdictSince(e.dataDir, 46, rec.CreatedAt)
		if !ok || !strings.Contains(tv.Verdict, "生产环境部署与全仓回归未查") {
			t.Fatalf("stored verdict = %+v (ok=%v), want unverified note persisted", tv, ok)
		}
	})

	t.Run("scope_checked does not bypass unmet or deferred checks", func(t *testing.T) {
		for _, bad := range []string{"第 2 条没做到，放行", "逐条做完了，等用户定"} {
			e, p, _, item := heldFixture(t)
			holdForTest(t, e, p, item, "")
			if w := verdictScopeCall(t, e, 46, "pass", bad, true, ""); w.Code != http.StatusConflict {
				t.Fatalf("verdict %q with scope_checked = %d %s, want 409", bad, w.Code, w.Body)
			}
			if got := p.sentTo("discord:chat1"); len(got) != 0 {
				t.Fatalf("posted on refused verdict %q", bad)
			}
		}
	})

	t.Run("unverified does not exempt incomplete wording in verdict", func(t *testing.T) {
		e, p, _, item := heldFixture(t)
		holdForTest(t, e, p, item, "")
		if w := verdictScopeCall(t, e, 46, "pass", "只核了数字表，未读 summary 全文", false, "生产环境未测"); w.Code != http.StatusConflict {
			t.Fatalf("status = %d %s, want 409", w.Code, w.Body)
		}
		if got := p.sentTo("discord:chat1"); len(got) != 0 {
			t.Fatalf("posted on refused verdict")
		}
	})

	t.Run("unverified does not hide unmet or deferred claims", func(t *testing.T) {
		for _, bad := range []string{"第 2 条没做到", "是否保留旧接口等用户定"} {
			e, p, _, item := heldFixture(t)
			holdForTest(t, e, p, item, "")
			if w := verdictScopeCall(t, e, 46, "pass", "逐条：单测已通过", false, bad); w.Code != http.StatusConflict {
				t.Fatalf("unverified %q = %d %s, want 409", bad, w.Code, w.Body)
			}
			if got := p.sentTo("discord:chat1"); len(got) != 0 {
				t.Fatalf("posted on refused unverified %q", bad)
			}
		}
	})
}
