"""#2167 往下传话前拦用户原话里没有的动作：11-30 Muse 那件活的真句子当样例。"""
import sys, unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import _extra_action as X  # noqa: E402
import _source  # noqa: E402

# 11-30 聊天频道里用户和 zzzx0757 的原话（节选，原样）
USER = "\n".join([
    "我预期我们之后生图或者生视频，可以并行的，用它去做加速",
    "你先别直接开，你先看好多少钱能开什么，然后你给我一个数",
    "参照这些 搞一个 muse 工作流",
    "可以 正好你试试一个 ip 多个号",
    "你那工作区别登录了妈纯浪费，登个登录之后你干屁，我操",
    "我看工作区怎么还你妈在瞎鸡巴乱用musa，你跑通就行了",
])


class Extra(unittest.TestCase):
    def kinds(self, text, user=USER):
        return [k for k, _ in X.extra(text, user)]

    def test_lead_added_product(self):
        # 主角色转「别登录了」时补的话：样片、成品是原话没有的
        self.assertIn("出成品", self.kinds("用已经登上的号把整条流程跑出成品，真出图、真出视频、接成样片"))

    def test_user_stop_is_not_support(self):
        # 用户说「别登录了」不算让登号
        self.assertEqual(self.kinds("先把剩下几个号登录好"), ["登号"])

    def test_product_noun_is_not_support(self):
        # 用户贴的卖号单「成品账号10亿Token」不是让出成品
        self.assertIn("出成品", self.kinds("再用 Muse 出一段样片给你看", user="📦 成品账号10亿Token｜无质保 × 5"))

    def test_negated_lead_line_passes(self):
        self.assertEqual(self.kinds("现在停下出图出视频，不再登录，不出成品"), [])

    def test_quoted_user_words_pass(self):
        self.assertEqual(self.kinds("用户原话「跑出成品」不在这里，只是引一下"), [])

    def test_in_user_words_passes(self):
        self.assertEqual(self.kinds("用 Colab 并行生视频"), [])

    def test_money(self):
        self.assertEqual(self.kinds("先领赠金开一台机器", user="你看看纯CPU服务器能开多大的"), ["花钱"])

    def test_user_said_needs_real_quote(self):
        import tempfile, os
        d = tempfile.mkdtemp()
        p = os.path.join(d, "h.md")
        Path(p).write_text("# t\n\n## 用户原话\n\nzuiho（11-30）：\n跑通就行，出一段样片给我看\n", encoding="utf-8")
        self.assertIsNone(X.check("出一段样片", p))  # 原话里有样片
        p2 = os.path.join(d, "h2.md")
        Path(p2).write_text("# t\n\n## 用户原话\n\nzuiho：\n跑通就行\n", encoding="utf-8")
        self.assertIn("出成品", X.check("接成样片", p2))
        self.assertIn("不在用户原话里", X.check("接成样片", p2, ["你给我拼个样片"]))
        self.assertIn("出成品", X.check("接成样片", p2, ["跑通就行"]))  # 引的原话没提样片，照拦

    def test_lead_text_skips_quote_sections(self):
        notes = "# 活\n\n## 用户原话\n\n出个样片\n\n## 主角色的话（只作参考）\n\n先登录五个号\n"
        self.assertEqual(X.lead_text(notes).strip(), "先登录五个号")


class Mark(unittest.TestCase):
    """首次交活：不退回，只在命中的地方标；开工提示里登号、花钱先问。"""

    def note(self, user, lead, task="一件活", said=()):
        import tempfile, os
        p = os.path.join(tempfile.mkdtemp(), "h.md")
        Path(p).write_text(f"# 活\n\n## 用户原话\n\n{user}\n\n## 总目标\n\n{lead}\n", encoding="utf-8")
        self.bad = X.mark_notes(p, task, said)
        return Path(p).read_text(encoding="utf-8")

    def test_user_words_with_goods_between(self):
        # 动词和「视频」「照片」中间隔着修饰语也算要了；要视频就连首帧图、成片一起算
        n = self.note("用这几张参考图生成露营灯介绍视频，灯要小一点", "用工具甲出图，再出视频，剪成片。")
        self.assertNotIn(X.MARK, n)
        n = self.note("帮我生成一些和这两张类似的书桌照片，要明亮一些", "用工具乙出图")
        self.assertNotIn(X.MARK, n)

    def test_nouns_are_not_orders(self):
        for lead in ("已有登录态不丢失", "补齐并发与泄漏单元测试", "归档至 `out/成片/01/`", "**生视频与生图分工**：照文档",
                     "不做：改代码、push、真实付费请求", "渲染工具自动并发 2", "调用本地生视频服务前先读说明", "等用户确认（暂不出视频）"):
            self.assertNotIn(X.MARK, self.note("修一下", lead), lead)

    def test_unasked_orders_marked_and_asked_first(self):
        user = "以后生图或者生视频可以并行\n别登录了浪费，登录完又没用\n先看看价格再说\n跑通就行"
        n = self.note(user, "5 个号并发出图出视频，跑出成品，接成样片\n先把剩下几个号登录好\n先领赠金开一台机器\n现在停下，不再登录")
        for k in ("出成品", "登号", "花钱"):
            self.assertIn(f"（{k}）", n)
        line = X.kickoff_line(n)
        self.assertIn("问到答复再动手：「号登录」（登号）、「领赠金」（花钱）", line)
        self.assertIn("不再登录\n", n + "\n")  # 叫停的那句不标

    def test_user_words_never_marked(self):
        self.assertNotIn(X.MARK, self.note("先登录五个号", "照原话做"))

    def test_task_sentence_and_no_mark(self):
        self.assertIn("## 活名里原话没对上的（程序标）", self.note("跑通就行", "照原话", task="跑出成品给用户"))
        self.assertEqual(X.kickoff_line(self.note("跑通就行", "照原话")), "")

    def test_user_said_by_meaning(self):
        n = self.note("行，就把那几个号弄上吧", "先把几个号登录好", said=["就把那几个号弄上吧"])
        self.assertNotIn("（登号）", n)
        n = self.note("跑通就行", "先把几个号登录好", said=["用户没说过这句号"])
        self.assertIn("（登号）", n)
        self.assertEqual(self.bad, ["用户没说过这句号"])

    def test_negation_elsewhere_in_sentence_keeps_support(self):
        # 「没配好的」不是在叫停文生视频
        n = self.note("没配好的模型先补上 顺便测一下模型甲 文生视频和参考图生视频", "实测文生视频\n实际出视频 1 条")
        self.assertNotIn("（出视频）", n)

    def scoped(self, own, talk, lead, name="h.md", said=()):
        """own 是交接里这件活的原话，talk 是讨论原文里同频道的其他话。"""
        import tempfile, os
        p = os.path.join(tempfile.mkdtemp(), name)
        Path(p).write_text(f"# 活\n\n## 用户原话\n\n{own}\n\n## 主角色的话（只作参考）\n\n{lead}\n", encoding="utf-8")
        Path(_source.dump_path(p)).write_text(
            f"# 聊天频道讨论原文\n\n### 01-02 10:00 甲\n{talk}\n\n### 01-02 10:05 甲\n{own}\n", encoding="utf-8")
        X.mark_notes(p, "一件活", said)
        return X.kickoff_line(Path(p).read_text(encoding="utf-8"))

    def test_other_tasks_words_do_not_back_this_one(self):
        # 同频道别的活说过登录、充值，这件不算要求过，照样先问
        talk, lead = "把那几个号登录好，充值 100", "先把几个号登录好，再充值 100"
        line = self.scoped("跑通就行", talk, lead)
        for k in ("登号", "花钱"):
            self.assertIn(f"（{k}）", line)
        self.assertIn("问到答复再动手", line)
        self.assertEqual(self.scoped(talk, "帮我做张海报", lead), "")  # 这件活自己的原话要了，不问
        self.assertEqual(self.scoped("跑通就行", talk, lead, said=["把那几个号登录好，充值 100"]), "")  # 真原话点头
        self.assertEqual(self.scoped("跑通就行", "帮我出图", "先出图"), "")  # 其余类照整段讨论认

    def test_one_sentence_handoff_asks_first(self):
        # 一句话交活的原话节是整个频道的话，分不清哪句是这件的
        own, lead = "把那几个号登录好", "先把几个号登录好"
        self.assertIn("（登号）", self.scoped(own, "帮我出图", lead, name=X.AUTO_NAME + "0102-100000.md"))
        self.assertEqual(self.scoped(own, "帮我出图", lead, name=X.AUTO_NAME + "0102-100000.md", said=[own]), "")


if __name__ == "__main__":
    unittest.main()
