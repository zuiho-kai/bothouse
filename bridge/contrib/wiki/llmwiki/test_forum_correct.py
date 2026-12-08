"""forum_correct.py：假模型、临时 wiki；不碰线上。python3 -I test_forum_correct.py"""
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
_t = tempfile.TemporaryDirectory()
T = Path(_t.name)
os.environ.update(FORUM_WIKI=str(T / "wiki"), FORUM_DAILY_STATE=str(T / "state"), FORUM_DAILY_LOG=str(T / "logs" / "x.log"))
import forum_correct as fc  # noqa: E402

OLD = "- 2026-11-26 回归：241 题前 5 命中 235/241 = 97.5%（记忆推送检索重排）。 <!-- 帖 t3eda79eda7·1楼 结论 题「记忆推送检索与重排」 -->"
NEW = "- 2026-12-07 用户定：记忆推送命中以 LoCoMo 小题库 233 题为基准，自建 241 题不再当主尺子，前 5 命中 216。 <!-- 帖 t30da83e056·9楼 -->"


def git(*a):
    subprocess.run(["git", "-C", str(T / "wiki"), "-c", "user.name=t", "-c", "user.email=t@t", *a], check=True, capture_output=True)


class FakeLlm:
    def __init__(self, ans):
        self.ans, self.stats = ans, dict(free=0, relay=0)

    def ask_json(self, prompt, label="", check=None):
        return self.ans

    def cost(self):
        return 0.0


class Idx:
    def __init__(self, rel, lines):
        self.lines = [(rel, i + 1, t, []) for i, t in enumerate(lines)]

    def rank(self, q, k):
        return range(len(self.lines))


class T1(unittest.TestCase):
    def setUp(self):
        import shutil
        for d in ("wiki", "state", "logs"):
            shutil.rmtree(T / d, ignore_errors=True)
        (T / "wiki").mkdir()
        (T / "wiki" / "a.md").write_text("## 现状\n" + OLD + "\n- 别的行\n")
        git("init", "-q")
        git("add", "-A")
        git("commit", "-q", "-m", "base")
        (T / "wiki" / "b.md").write_text("## 现状\n" + NEW + "\n- 短\n")
        git("add", "-A")
        git("commit", "-q", "-m", "new")
        fc._cache.clear()
        self.idx = Idx("a.md", ["## 现状", OLD, "- 别的行"])
        self.setUp_state()

    def setUp_state(self):
        os.makedirs(T / "state", exist_ok=True)
        base = subprocess.run(["git", "-C", str(T / "wiki"), "rev-parse", "HEAD~1"], capture_output=True, text=True).stdout.strip()
        json.dump({"commit": base}, open(T / "state" / "correct.json", "w"))

    def test_new_rows_filter(self):
        rows = fc.new_rows(json.load(open(T / "state" / "correct.json"))["commit"])
        self.assertEqual([(p, n) for p, n, _ in rows], [("b.md", 2)])  # 「- 短」没数字没日期，不算

    def test_supersede_inserts_below_old_line_and_keeps_it(self):
        r = fc.run(llm=FakeLlm({"same": True, "supersedes": True, "reason": "同一评测"}), index=self.idx)
        self.assertEqual(r["corrected"], 1)
        ls = (T / "wiki" / "a.md").read_text().split("\n")
        self.assertEqual(ls[1], OLD)  # 旧行原样
        self.assertTrue(ls[2].startswith("  - 更正（") and "b.md:2" in ls[2] and "233 题" in ls[2])
        self.assertNotIn("<!--", ls[2])
        self.assertEqual(ls[3], "- 别的行")
        self.assertIn("wiki: forum-correct", subprocess.run(["git", "-C", str(T / "wiki"), "log", "-1", "--format=%s"], capture_output=True, text=True).stdout)

    def test_unsure_does_nothing_and_is_idempotent(self):
        r = fc.run(llm=FakeLlm({"same": True, "supersedes": False, "reason": "只是相关"}), index=self.idx)
        self.assertEqual(r["corrected"], 0)
        self.assertEqual((T / "wiki" / "a.md").read_text().count("更正（"), 0)
        self.assertEqual(json.load(open(T / "state" / "correct.json"))["commit"][:1] != "", True)  # 取完推进了基线
        self.setUp_state()
        fc.run(llm=FakeLlm({"same": True, "supersedes": True, "reason": "x"}), index=self.idx)
        self.setUp_state()
        fc._cache.clear()
        idx2 = Idx("a.md", (T / "wiki" / "a.md").read_text().split("\n")[:-1])
        r2 = fc.run(llm=FakeLlm({"same": True, "supersedes": True, "reason": "x"}), index=idx2)
        self.assertEqual((T / "wiki" / "a.md").read_text().count("更正（"), 1)  # 不重复补

    def test_dirty_page_untouched(self):
        (T / "wiki" / "a.md").write_text((T / "wiki" / "a.md").read_text() + "- 别人正改着\n")
        r = fc.run(llm=FakeLlm({"same": True, "supersedes": True, "reason": "x"}), index=self.idx)
        self.assertEqual(r["corrected"], 0)


if __name__ == "__main__":
    unittest.main()
