"""用户原话清单（_said.py，用户 12-01 16:25「以后打回也就是在原画后面加」）：清单只取用户自己的话、打回挂行、新原话加行。"""
import os
from pathlib import Path
import sys
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
_ISO = tempfile.mkdtemp(prefix="said-test-")  # 不碰线上数据目录：队友名单等都从空的临时目录读
for _k in ("BOTHOUSE_DATA_DIR", "CC_DATA_DIR", "BOARD_DIR", "GATE_TEAM"):
    os.environ.pop(_k, None)
os.environ.update(HOME=_ISO, GATE_SETUP_DIR=_ISO)
import _said  # noqa: E402

NOTES = """# 论坛样板

## 用户原话

zuiho_kai（12-01 14:58，原样）：
[回复 Claude橘：你说得对，两次理由不一样，是程序判错了。

**现象**
两次打回…] 修

zuiho_kai（12-01 14:29，原样）：
回答输入框可以保留

## 交回骨架
```
[report] #9 背景：（待填）
用户原话逐条：
- 「旧行」—— （待填：做到没有、证据；和这件活无关写「无关」）
```
"""
DUMP = """# 讨论原文

### 12-01 14:58 zuiho_kai
[回复 Claude橘：你说得对，两次理由不一样，是程序判错了。

**现象**
两次打回…] 修

### 12-01 14:29 zuiho_kai
回答输入框可以保留
"""


class Said(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.TemporaryDirectory()
        self.p = Path(self.dir.name) / "handoff-x.md"
        self.p.write_text(NOTES, encoding="utf-8")
        Path(self.dir.name, "handoff-x.原话.md").write_text(DUMP, encoding="utf-8")

    def tearDown(self):
        self.dir.cleanup()

    def use_rows(self):
        text = self.p.read_text(encoding="utf-8").replace(
            "- 「旧行」—— （待填：做到没有、证据；和这件活无关写「无关」）", "\n".join(_said.lines(_said.rows(str(self.p)))))
        self.p.write_text(text, encoding="utf-8")

    def test_rows_keep_only_users_own_words(self):
        self.assertEqual(_said.rows(str(self.p)), ["修", "回答输入框可以保留"])  # 被回复的那段（「现象**」）不进行

    def test_bounce_must_hang_on_a_row(self):
        self.use_rows()
        got, bad = _said.hang("打回：我看了两张图。\n①「回答输入框可以保留」：输入框没了\n另：顺手把投票也查一下", str(self.p))
        self.assertIn("没挂上", bad)
        self.assertIn("另：顺手把投票也查一下", bad)
        got, bad = _said.hang("打回：我看了两张图。\n①「回答输入框可以保留」：输入框没了", str(self.p))
        self.assertIsNone(bad)
        self.assertEqual([k for k, _ in got], [1])
        self.assertTrue(_said.attach(str(self.p), got))
        self.assertTrue(_said.checklist(str(self.p))[1][2][0].startswith("- 打回"))

    def test_later_words_become_new_rows(self):
        self.use_rows()
        self.assertEqual(_said.add_rows(str(self.p), ["修", "标题要短"]), 1)
        self.assertEqual([q for _, q, _ in _said.checklist(str(self.p))], ["修", "回答输入框可以保留", "标题要短"])

    def test_no_checklist_falls_back(self):
        self.p.write_text("# x\n", encoding="utf-8")
        self.assertEqual(_said.hang("打回：随便", str(self.p)), (None, None))


if __name__ == "__main__":
    unittest.main()
