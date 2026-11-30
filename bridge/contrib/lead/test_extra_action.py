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
        self.assertIn("出成品", X.check("接成样片", p2))
        self.assertIn("不在用户原话里", X.check("接成样片", p2, ["你给我拼个样片"]))
        self.assertIn("出成品", X.check("接成样片", p2, ["跑通就行"]))  # 引的原话没提样片，照拦

    def test_lead_text_skips_quote_sections(self):
        notes = "# 活\n\n## 用户原话\n\n出个样片\n\n## 主角色的话（只作参考）\n\n先登录五个号\n"
        self.assertEqual(X.lead_text(notes).strip(), "先登录五个号")


if __name__ == "__main__":
    unittest.main()
