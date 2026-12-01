"""往下传话前拦用户原话里没有的动作。"""
import sys, unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import _extra_action as X  # noqa: E402

# 虚构样例：提到能力、询价、叫停、只要求跑通
USER = "\n".join([
    "以后生图或者生视频可以并行",
    "先别直接开，先看要多少钱",
    "照这些搭一个流程",
    "可以 正好试试多个号",
    "别登录了浪费，登录完又没用",
    "跑通就行",
])


class Extra(unittest.TestCase):
    def kinds(self, text, user=USER):
        return [k for k, _ in X.extra(text, user)]

    def test_lead_added_product(self):
        # 主角色补的话：样片、成品是原话没有的
        self.assertIn("出成品", self.kinds("用已经登上的号把整条流程跑出成品，真出图、真出视频、接成样片"))

    def test_user_stop_is_not_support(self):
        # 用户说「别登录了」不算让登号
        self.assertEqual(self.kinds("先把剩下几个号登录好"), ["登号"])

    def test_product_noun_is_not_support(self):
        # 商品名里带「成品」不是让出成品
        self.assertIn("出成品", self.kinds("再用工具甲出一段样片给你看", user="成品套装 3 件"))

    def test_negated_lead_line_passes(self):
        self.assertEqual(self.kinds("现在停下出图出视频，不再登录，不出成品"), [])

    def test_quoted_user_words_pass(self):
        self.assertEqual(self.kinds("用户原话「跑出成品」不在这里，只是引一下"), [])

    def test_in_user_words_passes(self):
        self.assertEqual(self.kinds("用云端并行生视频"), [])

    def test_money(self):
        self.assertEqual(self.kinds("先领赠金开一台机器", user="看看能开多大的机器"), ["花钱"])

    def test_user_said_needs_real_quote(self):
        import tempfile, os
        d = tempfile.mkdtemp()
        p = os.path.join(d, "h.md")
        Path(p).write_text("# t\n\n## 用户原话\n\n甲（01-02）：\n跑通就行，出一段样片给我看\n", encoding="utf-8")
        self.assertIsNone(X.check("出一段样片", p))  # 原话里有样片
        p2 = os.path.join(d, "h2.md")
        Path(p2).write_text("# t\n\n## 用户原话\n\n甲：\n跑通就行\n", encoding="utf-8")
        self.assertIsNone(X.check("接成样片", p2))  # #2415：出成品只标记，不退回
        self.assertIn("不在用户原话里", X.check("先登录五个号", p2, ["你给我拼个样片"]))
        self.assertIn("登号", X.check("先登录五个号", p2, ["跑通就行"]))  # 引的原话没提登录，照拦

    def test_only_account_and_cost_block(self):
        # #2415：只有账号和花费两类退回，其余原话外动作只标记放行
        import tempfile, os, io, contextlib
        p = os.path.join(tempfile.mkdtemp(), "h.md")
        Path(p).write_text("# t\n\n## 用户原话\n\n甲：\n跑通就行\n", encoding="utf-8")
        for text, kind in (("先登录五个号", "登号"), ("充值开一台机器", "花钱"),
                           ("换绑几个号", "登号"), ("下一单订阅", "花钱")):
            with self.subTest(text=text):
                err = X.check(text, p)
                self.assertIsNotNone(err)
                self.assertIn(kind, err)
        for text in ("接成样片", "批量跑一遍", "先生成视频再出图"):
            with self.subTest(text=text):
                err = io.StringIO()
                with contextlib.redirect_stderr(err):
                    self.assertIsNone(X.check(text, p))
                self.assertIn("标记", err.getvalue())
                self.assertIn("不退回", err.getvalue())

    def test_block_list_covers_only_account_and_cost(self):
        self.assertEqual(set(X.BLOCK), {"登号", "花钱"})
        self.assertTrue(set(X.BLOCK) <= {k for k, _ in X.KINDS})

    def test_user_words_still_authorize_blocked_kinds(self):
        # 这两类只认本任务原话和 --user-said：原话里有就能过
        import tempfile, os
        p = os.path.join(tempfile.mkdtemp(), "h.md")
        Path(p).write_text("# t\n\n## 用户原话\n\n甲：\n把五个号都登录好，再充值\n", encoding="utf-8")
        self.assertIsNone(X.check("先登录五个号", p))
        self.assertIsNone(X.check("充值开机器", p))

    def test_lead_text_skips_quote_sections(self):
        notes = "# 活\n\n## 用户原话\n\n出个样片\n\n## 主角色的话（只作参考）\n\n先登录五个号\n"
        self.assertEqual(X.lead_text(notes).strip(), "先登录五个号")

    def test_long_negation_and_prohibition_clauses_pass(self):
        # 跨越顿号、较长定语的否定/禁止条款应整体豁免，不得误拦
        for text in (
            "只补定向检查，不重跑全仓回归、全矩阵或真实付费外部上游。",
            "禁止付费生成或自动登录外部账号。",
            "严禁调用真实付费接口，切勿批量修改线上配置。",
            "不得把上线部署或批量运行当本任务执行。",
            "- 不做：不调用外部付费接口；不执行批量脚本。",
            "真实付费上游不调用，批量任务禁止执行。",
        ):
            with self.subTest(text=text):
                self.assertEqual(self.kinds(text, user="帮我看一下设置在哪"), [])

    def test_negation_with_positive_pivot_still_blocks(self):
        # 前半句否定后在同句转向实际执行，或用「别的/不仅/未来」，仍必须拦截
        self.assertIn("花钱", self.kinds("不看说明直接付费开通", user="先看看文档"))
        self.assertIn("登号", self.kinds("没问清楚就去登录账号", user="先看看文档"))
        self.assertIn("登号", self.kinds("别的号也要登录好", user="先看看文档"))
        self.assertIn("花钱", self.kinds("不仅检查页面，还要立即充值", user="先看看文档"))
        self.assertIn("批量", self.kinds("不做改动，直接批量跑一遍", user="先看看文档"))

    def test_readonly_review_subjects_and_static_nouns_pass(self):
        # 只读审稿/核查描述既有的配置、页面、规则与逻辑，不构成新增执行指令
        for text in (
            "固定审阅 base a1b2c3 到 head d4e5f6，核对批量及单条配置、计费与退款逻辑。",
            "检查登录页按钮状态和登号规则边界，仅输出审稿意见。",
            "调研付费开关与并发上限配置实现，只列阻断项。",
            "审阅范围：批量配置、付费校验、登录权限。",
            "对批量配置与付费保护逻辑做只读审稿。",
            "核对后台登录页与后端并发配置，排查为什么登录失败。",
            "核对已更新的登录页，检查是否开通功能。",
        ):
            with self.subTest(text=text):
                self.assertEqual(self.kinds(text, user="这个设置在哪没找到"), [])

    def test_readonly_plus_execution_still_blocks(self):
        # 只读核对之后转向实际执行，或对接口/流程发起测试运行，仍必须拦截
        self.assertIn("登号", self.kinds("核对完登录页后再去登录账号", user="检查页面"))
        self.assertIn("花钱", self.kinds("查看余额并立即充值", user="检查余额"))
        self.assertIn("花钱", self.kinds("审阅完毕后去付费测试", user="审阅代码"))
        self.assertIn("批量", self.kinds("批量把这批配置改一下并跑一遍", user="看看配置"))
        self.assertIn("花钱", self.kinds("调用真实付费接口验证结果", user="看看接口代码"))
        self.assertIn("登号", self.kinds("把登录流程实际跑一遍", user="看看流程"))

    def test_static_suffix_requires_readonly_context_and_rejects_action_verbs(self):
        # 静态后缀不得脱离只读语境单独豁免，且动宾更新/修改/开通组合不得误判为静态核查对象
        self.assertIn("批量", self.kinds("批量更新配置", user="请只读审稿"))
        self.assertIn("批量", self.kinds("批量修改配置", user="请只读审稿"))
        self.assertIn("批量", self.kinds("批量设置参数", user="请只读审稿"))
        self.assertIn("花钱", self.kinds("开通功能", user="请只读审稿"))
        self.assertIn("批量", self.kinds("核对批量更新配置", user="请只读审稿"))
        self.assertIn("花钱", self.kinds("审阅：开通功能", user="请只读审稿"))

    def test_readonly_scope_does_not_swallow_subsequent_execution(self):
        # 只读动词作用域不得吞掉核对之后的非静态执行动作
        hits = self.kinds("核对登录后充值", user="请只读审稿")
        self.assertIn("登号", hits)
        self.assertIn("花钱", hits)
        self.assertIn("花钱", self.kinds("核对登录页后充值", user="请只读审稿"))
        self.assertIn("花钱", self.kinds("检查余额后开通功能", user="请只读审稿"))

    def test_header_scope_bounded_by_sentence_and_transition(self):
        # 否定或只读标题的作用域不得越过句号或转向执行标记
        self.assertIn("花钱", self.kinds("禁止：调用外部接口。然后充值", user="请只读审稿"))
        self.assertIn("批量", self.kinds("禁止：调用外部接口。批量更新配置", user="请只读审稿"))
        self.assertIn("花钱", self.kinds("禁止：调用外部接口，然后充值", user="请只读审稿"))
        self.assertIn("登号", self.kinds("禁止：调用外部接口；立即登录", user="请只读审稿"))
        self.assertIn("花钱", self.kinds("不做：付费生成，改为开通", user="请只读审稿"))
        self.assertIn("花钱", self.kinds("审阅范围：批量配置。然后充值", user="请只读审稿"))
        self.assertIn("花钱", self.kinds("审阅范围：批量配置。开通功能", user="请只读审稿"))
        self.assertEqual(self.kinds("禁止：直接充值", user="请只读审稿"), [])

    def test_readonly_diagnostics_and_post_nominal_or_question_pass(self):
        # 非疑问句式只读排查、静态对象后的名词修饰、疑问谓语及其「后的」静态修饰应放行
        for text in (
            "检查登录失败原因",
            "排查登录失败原因",
            "排查登录卡死",
            "核对登录失败的原因",
            "排查付费失败原因",
            "检查登录是否成功",
            "排查登录为什么失败",
            "核对登录页的更新记录",
            "检查登录流程是否需要更新",
            "检查登录页的测试按钮",
            "核对登录接口的调用情况",
            "检查是否需要开通功能",
            "排查为什么登录页需要更新",
            "检查登录流程是否需要更新后的状态",
            "检查登录流程是否需要更新后核对配置",
            "检查登录流程是否最后需要更新",
            "核对最后登录失败原因",
        ):
            with self.subTest(text=text):
                self.assertEqual(self.kinds(text, user="请只读审稿"), [])

    def test_readonly_post_execution_pivots_and_bare_actions_still_block(self):
        # 静态对象、排查语境或疑问谓语后经时序连接词转向独立执行，或无只读对象的裸动作指令，仍必须拦截
        self.assertIn("批量", self.kinds("核对批量设置参数", user="请只读审稿"))
        self.assertIn("登号", self.kinds("检查登录流程并实际跑一遍", user="请只读审稿"))
        self.assertIn("登号", self.kinds("检查登录流程是否需要更新并立即重跑", user="请只读审稿"))
        self.assertIn("登号", self.kinds("检查登录流程是否需要更新后实际跑一遍", user="请只读审稿"))
        self.assertIn("登号", self.kinds("检查登录流程是否需要更新之后实际跑一遍", user="请只读审稿"))
        self.assertIn("批量", self.kinds("核对批量配置是否需要更新之后实际执行", user="请只读审稿"))
        self.assertIn("登号", self.kinds("检查登录流程是否需要更新以后实际跑一遍", user="请只读审稿"))
        self.assertIn("登号", self.kinds("检查登录流程是否需要更新完就跑一遍", user="请只读审稿"))
        self.assertIn("登号", self.kinds("检查登录是否需要更新后实际跑一遍", user="请只读审稿"))
        self.assertIn("花钱", self.kinds("检查是否需要开通功能之后实际执行", user="请只读审稿"))
        self.assertIn("登号", self.kinds("排查为什么登录页需要更新后实际跑一遍", user="请只读审稿"))
        self.assertIn("登号", self.kinds("排查登录卡死后立即重跑", user="请只读审稿"))
        self.assertIn("花钱", self.kinds("核对登录页的更新并充值", user="请只读审稿"))
        self.assertIn("花钱", self.kinds("核对登录页的更新记录后立即充值", user="请只读审稿"))
        self.assertIn("花钱", self.kinds("审阅：充值", user="请只读审稿"))
        hits = self.kinds("核对登录并充值", user="请只读审稿")
        self.assertIn("登号", hits)
        self.assertIn("花钱", hits)


# #2167 交回的四段原文（只取四段，后面的材料里有账号，不进仓库）。讲规矩的举例、「…会被拦」不算要做的动作。
REPORT_2167 = """[report] #2167 背景：用户骂完那件多账号工作流的活，批了橘复盘的三条通用修法「可以先试一下」：按原话最小意思做、验收只要最少证据、往下传话前程序比对用户原话拦多出来的动作。
三条都已上线：守则里「授权做到底」那条改成按原话最小意思做、原话外花钱耗额度动账号先问、验收只要成了的最少证据；派活、转话、答提问、开工复述四处往下传前程序对原话，多出来的动作（比如生成图片视频、登号、批量、花钱）会被拦。
要你做的：没有。另报一个事故：我实测时有一条多写了动作的开工复述没被拦，真发进了聊天频道，原因是卖号单里的一个词被当成用户要过这个动作，已修好重装。
给你的：无
我加的：用户点过头时可以引他那句原话放行，引的话程序会核是不是真在原话里；多出来的动作只认六类，词表认不出的照旧漏。"""


class ExamplesAndRules(unittest.TestCase):
    USER = "反思复盘一下什么问题？\n再思考一下，根因，更通用的\n可以先试一下"

    def test_2167_report_passes(self):
        self.assertEqual(X.extra(REPORT_2167, self.USER), [])

    def test_example_and_rule_description_pass(self):
        for text in ("多出来的动作（比如生成图片视频、登号、批量、花钱）会被拦",
                     "像是登号、花钱这类，例如充值，都得先问",
                     "原话外的出视频会被拦下，改检查程序"):
            self.assertEqual(X.extra(text, self.USER), [], text)

    def test_real_actions_next_to_examples_still_block(self):
        self.assertEqual([k for k, _ in X.extra("再用 Muse 出一段样片给你看效果，比如三十秒", self.USER)], ["出成品"])
        self.assertEqual([k for k, _ in X.extra("顺手把号登上，比如第一个号", self.USER)], ["登号"])


if __name__ == "__main__":
    unittest.main()
