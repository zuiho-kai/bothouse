"""#1893 冲突检查：一道检查要求写的行，交给同产物的其它检查，互相否定就算冲突。

用临时总表，不依赖本机的 ~/wiki；样例不调模型（判官只看规则表放行表）。
"""
import importlib.util
import os
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
FIXTURE_TOML = """
[[check]]
id = "handoff-static"
artifact = "交接"
runner = "handoff-static"
requires = [
  { name = "用户视角走查", rule = "user_view_walk", re = "^\\\\s*[-*]?\\\\s*用户视角走查\\\\s*[:：]\\\\s*\\\\S", sample = \"\"\"- 改：页面
- 用户视角走查：按第一次打开的用户逐页截图（含空状态、长内容、窄窗口）\"\"\" },
]
[[check]]
id = "added-judge"
artifact = "交接"
runner = "added-judge"
"""


def load_conflict_check():
    from importlib.machinery import SourceFileLoader
    loader = SourceFileLoader("conflict_check", str(HERE / "conflict-check"))
    spec = importlib.util.spec_from_loader("conflict_check", loader)
    mod = importlib.util.module_from_spec(spec)
    loader.exec_module(mod)
    return mod


class ConflictCheck(unittest.TestCase):
    def setUp(self):
        fh = tempfile.NamedTemporaryFile("w", suffix=".toml", delete=False, encoding="utf-8")
        fh.write(FIXTURE_TOML)
        fh.close()
        self.rules = Path(fh.name)
        self.old_env = os.environ.get("HOUSE_RULES")
        os.environ["HOUSE_RULES"] = str(self.rules)
        self.cc = load_conflict_check()

    def tearDown(self):
        os.environ.pop("HOUSE_RULES", None)
        if self.old_env is not None:
            os.environ["HOUSE_RULES"] = self.old_env
        self.rules.unlink()

    def test_mandated_line_is_not_a_conflict(self):
        # 11-23 那次：走查行是规则表强制要写的，判官也放行 → 不算冲突
        entries = self.cc.registry()
        (rows, bad), _group = self.cc.artifact_rows(entries, "交接")
        self.assertEqual(bad, 0, rows)
        self.assertTrue(any("用户视角走查" in r["needs"] for r in rows), rows)

    def test_invented_setting_is_a_conflict(self):
        # 一道检查把原话里没有的设定当必写项：判官不放行 → 必须报冲突
        entries = [
            {"id": "handoff-static", "artifact": "交接", "runner": "handoff-static",
             "requires": [{"name": "顺便换字体", "handoff_rule": "", "re": "手写体",
                           "sample": "- 改：表格\n- 顺便把字体换成手写体"}]},
            {"id": "added-judge", "artifact": "交接", "runner": "added-judge"},
        ]
        (rows, bad), _group = self.cc.artifact_rows(entries, "交接")
        self.assertEqual(bad, 1, rows)
        self.assertIn("判官", rows[0]["why"])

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
