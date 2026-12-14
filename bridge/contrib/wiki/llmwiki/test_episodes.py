"""存来龙去脉（episodes.py，#2428）：切段写情节、出处引文、路由不通只跳过、lint 不查 episodes/、两份检索都搜得到。"""
import os, sys, tempfile, unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path[:0] = [str(HERE), str(HERE.parent.parent / "gate")]
import episodes, search, lint, wiki_search  # noqa: E402

TEXT = "zuiho_kai: 我要搬去东京了。工作调动\n\nCLAUDE: 好的，什么时候？\n\n[Bash] ls\n\nzuiho_kai: 下周看「急」房"


def fake(cut=2):
    calls = []

    def ask(t):
        calls.append(t)
        if "<messages>" in t:
            return '{"reasoning": "x", "boundaries": [%d]}' % cut
        return '{"title": "搬家", "content": "瑞凤因为工作调动要搬去东京，下周看房。"}'
    return ask, calls


class Episodes(unittest.TestCase):
    def setUp(self):
        self.w = Path(tempfile.mkdtemp())
        (self.w / "MEMORY.md").write_text("- [misc](misc/README.md) — m\n")
        (self.w / "misc").mkdir()
        (self.w / "misc/README.md").write_text("# misc\n")
        self.it = {"id": "a1b2c3d4-chan", "date": "2026-12-07", "text": TEXT}

    def test_writes_one_line_per_segment_with_cite(self):
        ask, calls = fake()
        files = episodes.run(self.w, [self.it], ask, lambda m: None)
        self.assertEqual(files, ["episodes/2026-12.md"])
        rows = (self.w / files[0]).read_text().splitlines()
        self.assertEqual(len(rows), 2)  # 边界 [2]：两段
        self.assertEqual(len(calls), 3)  # 1 次切段 + 2 次写情节
        self.assertTrue(rows[0].startswith("- 12-07 a1b2c3d4「我要搬去东京了。」 [来龙去脉] 搬家: "))
        self.assertIn("「下周看」", rows[1])  # 引文在「前截住
        self.assertNotIn("[Bash]", calls[0])  # 工具行不进模型

    def test_route_down_skips_quietly(self):
        logs = []

        def down(t):
            raise OSError("connection refused")
        self.assertEqual(episodes.run(self.w, [self.it], down, logs.append), [])
        self.assertFalse((self.w / "episodes").exists())
        self.assertIn("skipped", logs[0])

    def test_bad_answer_skips(self):
        self.assertEqual(episodes.run(self.w, [self.it], lambda t: "没有 JSON", lambda m: None), [])

    def test_searchable_and_not_linted(self):
        ask, _ = fake()
        episodes.run(self.w, [self.it], ask, lambda m: None)
        self.assertIn("episodes/2026-12.md", [r for r, _ in search._pages(self.w)])
        self.assertIn("episodes/2026-12.md", [r for r, _ in wiki_search._pages(self.w)])
        errs, _, _ = lint.check(self.w)
        self.assertFalse([e for e in errs if "episodes" in e], errs)

    def test_windows_follow_hard_limits(self):
        msgs = [("a", "x")] * (episodes.WINDOW_MSGS + 1)
        self.assertEqual([len(w) for w in episodes.windows(msgs)], [episodes.WINDOW_MSGS, 1])


if __name__ == "__main__":
    unittest.main()
