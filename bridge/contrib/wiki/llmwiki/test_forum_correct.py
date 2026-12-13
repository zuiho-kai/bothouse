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


OLD_Q = "241 题前 5 命中 235/241 = 97.5%"
NEW_Q = "不再当主尺子，前 5 命中 216"


def good(**kw):
    """第一次调用的完整合格回答；kw 改个别字段。"""
    a = {"old_quote": OLD_Q, "new_quote": NEW_Q, "same_object": True, "same_attribute": True, "old_type": "状态或数字",
         "new_type": "实测结果", "overrides": True, "confidence": 90, "reason": "同一评测"}
    a.update(kw)
    return a


class FakeLlm:
    """第一次调用（label=更正）回 ans，复核（label=更正复核）回 ans2；记下调用次数。"""

    def __init__(self, ans, ans2=None):
        self.ans, self.ans2, self.stats, self.calls = ans, ans2 or {"contradicts": True, "reason": "旧数字不成立"}, dict(free=0, relay=0), []

    def ask_json(self, prompt, label="", check=None):
        self.calls.append(label)
        a = self.ans2 if label == "更正复核" else self.ans
        if check and check(a):
            raise ValueError(check(a))
        return a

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
        r = fc.run(llm=FakeLlm(good()), index=self.idx)
        self.assertEqual(r["corrected"], 1)
        ls = (T / "wiki" / "a.md").read_text().split("\n")
        self.assertEqual(ls[1], OLD)  # 旧行原样
        self.assertTrue(ls[2].startswith("  - 更正（") and "b.md:2" in ls[2] and "233 题" in ls[2])
        self.assertNotIn("<!--", ls[2])
        self.assertEqual(ls[3], "- 别的行")
        self.assertIn("wiki: forum-correct", subprocess.run(["git", "-C", str(T / "wiki"), "log", "-1", "--format=%s"], capture_output=True, text=True).stdout)

    def test_unsure_does_nothing_and_is_idempotent(self):
        r = fc.run(llm=FakeLlm(good(overrides=False)), index=self.idx)
        self.assertEqual(r["corrected"], 0)
        self.assertEqual((T / "wiki" / "a.md").read_text().count("更正（"), 0)
        self.assertEqual(json.load(open(T / "state" / "correct.json"))["commit"][:1] != "", True)  # 取完推进了基线
        self.setUp_state()
        fc.run(llm=FakeLlm(good()), index=self.idx)
        self.setUp_state()
        fc._cache.clear()
        idx2 = Idx("a.md", (T / "wiki" / "a.md").read_text().split("\n")[:-1])
        r2 = fc.run(llm=FakeLlm(good()), index=idx2)
        self.assertEqual((T / "wiki" / "a.md").read_text().count("更正（"), 1)  # 不重复补

    def test_incomplete_judgment_keeps_baseline(self):
        base = fc.load_state()
        over = FakeLlm(good())
        over.cost = lambda: fc.MAX_COST + 1
        for llm in (over, FakeLlm({})):
            with self.subTest(llm=llm):
                result = fc.run(llm=llm, index=self.idx)
                self.assertEqual((result["judged"], fc.load_state()), (0, base))
        self.assertEqual(over.calls, [])
        result = fc.run(llm=FakeLlm(good(overrides=False)), index=self.idx)
        self.assertEqual(result["judged"], 1)
        self.assertNotEqual(fc.load_state(), base)

    def test_dirty_page_untouched(self):
        (T / "wiki" / "a.md").write_text((T / "wiki" / "a.md").read_text() + "- 别人正改着\n")
        r = fc.run(llm=FakeLlm(good()), index=self.idx)
        self.assertEqual(r["corrected"], 0)


class Strict(unittest.TestCase):
    O = "- 2026-11-26 回归：241 题前 5 命中 235/241 = 97.5%。｜源：转述 · 工作区"
    N = "- 2026-12-07 自建 241 题不再当主尺子，前 5 命中 216。｜源：亲验 · runs/1"

    def j(self, ans, ans2=None, old=None, od="2026-11-26", new=None, nd="2026-12-07"):
        llm = FakeLlm(ans, ans2)
        return fc.judge(llm, old or self.O, od, new or self.N, nd, "b.md"), llm

    def test_all_pass(self):
        v, llm = self.j(good())
        self.assertTrue(v["ok"])
        self.assertEqual(llm.calls, ["更正", "更正复核"])

    def test_quote_not_in_text_rejected(self):
        v, llm = self.j(good(old_quote="这句话原文里没有的话"))
        self.assertFalse(v["ok"])
        self.assertEqual(v["stage"], "引文")
        self.assertEqual(llm.calls, ["更正"])  # 没过就不花复核

    def test_different_object_or_attribute_rejected(self):
        self.assertEqual(self.j(good(same_object=False))[0]["stage"], "同一对象属性")
        self.assertEqual(self.j(good(same_attribute=False))[0]["stage"], "同一对象属性")

    def test_old_user_complaint_or_event_never_superseded(self):
        v, _ = self.j(good(old_type="历史事件或用户原话"))
        self.assertFalse(v["ok"])
        self.assertEqual(v["stage"], "类型")

    def test_new_speculation_or_todo_rejected(self):
        self.assertEqual(self.j(good(new_type="推测或设想"))[0]["stage"], "类型")
        self.assertEqual(self.j(good(new_type="待办计划"))[0]["stage"], "类型")
        v, _ = self.j(good(new_quote="不再当主尺子，前 5 命中 216，尚未复测"))
        self.assertEqual(v["stage"], "引文")  # 引文不在原文里，先挡在引文关
        n2 = "- 2026-12-07 自建 241 题不再当主尺子，前 5 命中 216，计划下周复测。｜源：亲验 · runs/1"
        v, _ = self.j(good(new_quote="不再当主尺子，前 5 命中 216，计划下周复测"), new=n2)
        self.assertEqual(v["stage"], "新句像待办或推测")

    def test_date_order(self):
        v, llm = self.j(good(), nd="2026-11-26")
        self.assertEqual(v["stage"], "日期")
        self.assertEqual(llm.calls, [])  # 日期不对连模型都不问
        self.assertEqual(self.j(good(), nd="2026-11-01")[0]["stage"], "日期")

    def test_source_rank(self):
        low = "- 2026-12-07 自建 241 题不再当主尺子，前 5 命中 216。｜源：推论"
        v, llm = self.j(good(), new=low)
        self.assertEqual(v["stage"], "来源")
        self.assertEqual(llm.calls, [])
        hi_old = "- 2026-11-26 回归：241 题前 5 命中 235/241 = 97.5%。｜源：原话 · 2026-11-26"
        v, _ = self.j(good(), old=hi_old, new="- 2026-12-07 自建 241 题不再当主尺子，前 5 命中 216。｜源：转述 · 工作区")
        self.assertEqual(v["stage"], "来源")  # 转述不盖原话
        self.assertEqual(fc.src_rank("x"), 2)

    def test_low_confidence_rejected(self):
        self.assertEqual(self.j(good(confidence=79))[0]["stage"], "置信")
        self.assertTrue(self.j(good(confidence=80))[0]["ok"])

    def test_second_check_veto(self):
        v, llm = self.j(good(), {"contradicts": False, "reason": "只是另一次测量"})
        self.assertFalse(v["ok"])
        self.assertEqual(v["stage"], "复核")

    def test_run_dry_writes_nothing_and_outputs_verdicts(self):
        out = str(T / "out.jsonl")
        before = (T / "wiki" / "a.md").read_text()
        r = fc.run(llm=FakeLlm(good()), index=self.idx_for_run(), dry=True, out=out, max_pairs=5)
        self.assertEqual((T / "wiki" / "a.md").read_text(), before)
        self.assertFalse(os.path.exists(fc.JSONL))
        rec = [json.loads(x) for x in open(out)]
        self.assertEqual(len(rec), r["judged"])
        self.assertIn(rec[0]["verdict"], ("更正", "不更正"))

    def setUp(self):
        T1.setUp(self)

    def idx_for_run(self):
        return self.idx

    def setUp_state(self):
        T1.setUp_state(self)


if __name__ == "__main__":
    unittest.main()
