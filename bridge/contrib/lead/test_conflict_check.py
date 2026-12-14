"""#2182 冲突检查：规矩原文互查（同一类会话收到的几处规矩说反了就报）。"""
import importlib.util
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent

def load_conflict_check():
    from importlib.machinery import SourceFileLoader
    loader = SourceFileLoader("conflict_check", str(HERE / "conflict-check"))
    spec = importlib.util.spec_from_loader("conflict_check", loader)
    mod = importlib.util.module_from_spec(spec)
    loader.exec_module(mod)
    return mod


class ConflictCheck(unittest.TestCase):
    def setUp(self):
        self.cc = load_conflict_check()

    def test_workspace_start_prompt_is_checked_too(self):
        # 工作区开工提示也是规矩原文：从 th 里取，取不到等于没查
        self.assertIn("你是工作区频道里的主角色", self.cc.kickoff_text())

    # #2182：规矩原文互查。工作区一句「不拆给队友」和派活方式相反，要报出处；改成收口的说法就放行。
    STANCE = {"id": "ws-dispatch", "to": ["workspace"], "says": "工作区能把一部分分给别的成员",
              "deny": ["不拆给(队友|别人)", "不再拆(给|$)", "不给队友派活"]}

    def test_reversed_rule_is_reported(self):
        src = {"workspace": [("人设.md", "## 干活\n- 工作区接到的活自己直接做，不再拆。别的照旧"),
                             ("桥", "- 派活方式：混合。其他成员更合适就派给成员。")]}
        rows, bad = self.cc.stance_rows([self.STANCE], lambda aud: src.get(aud, []))
        self.assertEqual(bad, 1, rows)
        self.assertIn("人设.md:2", rows[0]["why"])

    def test_agreed_wording_passes(self):
        src = {"workspace": [("桥", "- 这件活由你收口：哪块更适合别的成员，照派活方式派出去。不再转交别的工作区"),
                             ("人设.md", "- 队友被直接派的活只接 5 分钟内能完的")]}
        rows, bad = self.cc.stance_rows([self.STANCE], lambda aud: src.get(aud, []))
        self.assertEqual(bad, 0, rows)

    def test_missing_bridge_text_is_an_error_not_a_pass(self):
        rows, bad = self.cc.stance_rows([self.STANCE], lambda aud: [("错误", "bothouse rules show 退出 2")])
        self.assertEqual(bad, 1, rows)

    # #2451：桥自带的产品默认被本机守则有意覆盖（守则里有 house 那句）→ 列「覆盖」不算冲突；守则里那句没了就算冲突。
    REVIEW = {"id": "review-merge", "says": "不派代码审查", "deny": ["非作者只读审"], "house": "不派代码审查"}

    def test_bridge_default_overridden_by_house_rules_passes(self):
        src = {"lead": [("桥 rules show lead team", "- 先跑 core 测试，留一名非作者只读审再合。"),
                        ("/d/rules/house.lead.md", "- [R-review] 不派代码审查和方案审稿。")]}
        rows, bad = self.cc.stance_rows([dict(self.REVIEW, to=["lead"])], lambda aud: src.get(aud, []))
        self.assertEqual(bad, 0, rows)
        self.assertTrue(rows and rows[0]["ok"] and "覆盖" in rows[0]["why"], rows)

    def test_override_gone_or_outside_bridge_is_a_conflict(self):
        no_house = {"lead": [("桥 rules show lead team", "- 留一名非作者只读审再合。")]}
        rows, bad = self.cc.stance_rows([dict(self.REVIEW, to=["lead"])], lambda aud: no_house.get(aud, []))
        self.assertEqual(bad, 1, rows)
        in_playbook = {"lead": [("/d/PLAYBOOK.zh-CN.md", "- 留一名非作者只读审再合。"),
                                ("/d/rules/house.lead.md", "- 不派代码审查。")]}
        rows, bad = self.cc.stance_rows([dict(self.REVIEW, to=["lead"])], lambda aud: in_playbook.get(aud, []))
        self.assertEqual(bad, 1, rows)


if __name__ == "__main__":
    unittest.main()
