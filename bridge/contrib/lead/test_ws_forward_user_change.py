"""ws-forward: a user's changed requirement is not a failed review round (fake bridge, real scripts)."""
import json
from pathlib import Path
import subprocess
import sys
import unittest

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import test_ws_up  # noqa: E402  只借它的假桥和临时目录


class UserChange(unittest.TestCase):
    for _n in ("setUp", "tearDown", "pool", "note", "handoff", "items", "forward"):
        if hasattr(test_ws_up.WsPoolTest, _n):
            locals()[_n] = getattr(test_ws_up.WsPoolTest, _n)

    def returned_again(self, notes):
        """交回待验收、已有一次真打回的条目。"""
        rows = self.items()
        rows[-1].pop("ws", None)
        rows[-1].update(returned_at="2026-01-02T09:00:00+00:00", reject_reasons=["第一次：缺截图"])
        (self.tmp / "board" / "board.jsonl").write_text("".join(json.dumps(r, ensure_ascii=False) + "\n" for r in rows))
        self.pool([{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0}])

    def send(self, notes, text):
        r = subprocess.run([sys.executable, "-I", str(HERE / "ws-forward"), "--interrupt", "--notes", notes, text],
                           capture_output=True, text=True, env={**self.env, "CC_SESSION_KEY": "test:100"})
        self.assertEqual(r.returncode, 0, r.stderr)

    def user_added(self, notes, *texts):
        Path(notes[:-3] + ".原话.md").write_text(
            "# 讨论原文\n\n### 01-02 08:00 用户A\n做一张海报，底色用绿的\n\n# 追加：01-02 08:30 之后聊天频道里新说的\n\n"
            + "".join(f"### 01-02 09:01 用户A\n{t}\n\n" for t in texts), encoding="utf-8")

    def test_user_change_after_return_is_not_a_failed_round(self):
        """交回后用户改了要求：退回续做，不算返工、不触上限；原话全文进交接，同一句再引就算真打回。"""
        self.pool([{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0}])
        notes = self.note("x")
        self.handoff(notes, "X")
        self.user_added(notes, "底色换成蓝的，标题放大一点")
        self.returned_again(notes)
        self.send(notes, "用户新修改：「底色换成蓝的」，照这个重出")
        it = self.items()[0]
        self.assertEqual(it["reject_reasons"], ["第一次：缺截图"])
        self.assertNotIn("rework_cap", it)
        self.assertNotIn("paused", it)
        self.assertEqual(it.get("ws"), "test:1")  # 已接回工作区
        text = Path(notes).read_text(encoding="utf-8")
        self.assertIn("底色换成蓝的，标题放大一点", text)
        self.assertNotIn("两轮未过", text)
        self.returned_again(notes)
        self.send(notes, "打回：「标题放大一点」没做")
        self.assertTrue(self.items()[0]["rework_cap"])

    def test_real_second_reject_still_stops(self):
        """引交活时就有的原话、引的不是新原话、没引用户原话，都还是打回。"""
        for n, said in enumerate(("打回：「底色用绿的」没做", "打回：「底色换成白的」没做", "打回：还是缺截图")):
            with self.subTest(said):
                self.pool([{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0}])
                notes = self.note(f"x{n}")
                self.handoff(notes, f"X{n}", force=True)
                self.user_added(notes, "别的事先放着")
                self.returned_again(notes)
                self.send(notes, said)
                it = self.items()[-1]
                self.assertEqual(it["reject_reasons"], ["第一次：缺截图", said])
                self.assertTrue(it["rework_cap"])
                self.assertIn("两轮未过", it["pause_why"])

    def test_forward_by_notes_follows_same_task_across_workspaces(self):
        """一件活续做换过工作区，留下两条同编号记录：按任务号认，不当成两件活退出。"""
        self.pool([{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0}])
        notes = self.note("x")
        self.handoff(notes, "X")
        last = next(self.tmp.rglob("ws-handoff-last.json"))
        rec = json.loads(last.read_text(encoding="utf-8"))
        rec["tasks"][notes + "@ws2"] = {**rec["tasks"][notes], "channel": "2", "ws_key": "test:2", "file": notes}
        last.write_text(json.dumps(rec, ensure_ascii=False), encoding="utf-8")
        rows = self.items()
        rows[0]["ws"] = "test:2"
        (self.tmp / "board" / "board.jsonl").write_text("".join(json.dumps(r, ensure_ascii=False) + "\n" for r in rows))
        self.forward(notes, "标题放大")
        argv = [c for c in map(json.loads, Path(str(self.fake) + ".calls").read_text().splitlines())
                if c[:2] == ["timer", "add"] and "工作区转交" in c][-1]
        self.assertEqual(argv[argv.index("-s") + 1], "test:2")


if __name__ == "__main__":
    unittest.main()
