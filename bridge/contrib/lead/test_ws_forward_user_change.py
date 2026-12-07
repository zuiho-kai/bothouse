"""ws-forward: a user's changed requirement is not a failed review round (fake bridge, real scripts)."""
import json
from pathlib import Path
import subprocess
import sys
import unittest

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import _source  # noqa: E402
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

    def send(self, notes, text, *flags, code=0):
        r = subprocess.run([sys.executable, "-I", str(HERE / "ws-forward"), "--interrupt", *flags, "--notes", notes, text],
                           capture_output=True, text=True, env={**self.env, "CC_SESSION_KEY": "test:100"})
        self.assertEqual(r.returncode, code, r.stderr)
        return r.stderr

    def user_added(self, notes, *texts):
        Path(notes[:-3] + ".原话.md").write_text(
            "# 讨论原文\n\n### 01-02 08:00 用户A\n底色用绿的\n\n# 追加：01-02 08:30 之后聊天频道里新说的\n\n"
            + "".join(f"### 01-02 09:01 用户A\n{t}\n\n" for t in texts), encoding="utf-8")

    def returned_task(self, name, reply):
        """交接里写着「底色用绿的」、已打回一次又交回的活；之后用户在聊天频道说了 reply。"""
        self.pool([{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0}])
        notes = self.note(name)
        p = Path(notes)
        p.write_text(p.read_text(encoding="utf-8").replace("# 用户原话\n", "# 用户原话\n「底色用绿的」\n"), encoding="utf-8")
        self.handoff(notes, name, force=True)
        self.user_added(notes, reply)
        self.returned_again(notes)
        return notes

    def assert_change(self):
        it = self.items()[-1]
        self.assertEqual(it["reject_reasons"], ["第一次：缺截图"])
        self.assertNotIn("rework_cap", it)
        self.assertNotIn("paused", it)
        self.assertEqual(it.get("ws"), "test:1")  # 已接回工作区

    def assert_second_reject(self, said):
        it = self.items()[-1]
        self.assertEqual(it["reject_reasons"], ["第一次：缺截图", said])
        # #2483：理由不同的第二次打回不锁死等用户，换干净工作区接着做（同一理由、没实质改动才转用户，见 gate/test_board_same_reason.py）
        self.assertNotIn("rework_cap", it)
        self.assertNotIn("paused", it)
        self.assertTrue(it.get("ws"))  # 已接回工作区（换路时挑干净的那个，见 test_reroute_opens_a_clean_workspace_2483）

    def test_quoted_reply(self):
        """同样引用户的新消息：没做到原要求计次停下，写明 --user-change 才不计、续回工作区。"""
        for n, (reply, said, flags) in enumerate((
                ("底色用绿的，还是没做对", "打回：用户指出「底色用绿的」，这次仍没做到", ()),
                ("底色用绿的，还是没做对", "打回：用户说「底色用绿的，还是没做对」", ()),
                ("底色换成蓝的，标题放大一点", "用户新修改：「底色换成蓝的」，照这个重出", ("--user-change",)),
                ("底色换成蓝的", "用户改成蓝色底，照这个重出", ("--user-change",)))):
            with self.subTest(said):
                self.send(self.returned_task(f"q{n}", reply), said, *flags)
                self.assert_change() if flags else self.assert_second_reject(said)

    def test_bridge_relayed_reply(self):
        """桥原样转来的回复没人判过：活已交回就不转、条目不动；主角色看内容转，没做到计次，改要求不计。"""
        for n, (reply, said, flags) in enumerate((
                ("底色用绿的，还是没做对", "打回：用户说「底色用绿的」，底色仍不是绿的", ()),  # 打回要引原话（_bounce.py）
                ("底色换成蓝的", "底色换成蓝的", ("--user-change",)))):
            for prefix in _source.BRIDGE_RAW:
                with self.subTest(prefix + reply):
                    notes = self.returned_task(f"b{n}{_source.BRIDGE_RAW.index(prefix)}", reply)
                    before = self.items()
                    self.assertIn("--user-change", self.send(notes, prefix + reply, code=1))
                    self.assertEqual(self.items(), before)
                    self.send(notes, said, *flags)
                    self.assert_change() if flags else self.assert_second_reject(said)

    def test_change_then_reject_counts(self):
        """改过要求之后没做到，照样计次。"""
        notes = self.returned_task("c", "底色换成蓝的")
        self.send(notes, "底色换成蓝的", "--user-change")
        self.assert_change()
        self.returned_again(notes)
        self.send(notes, "打回：「底色换成蓝的」没做")
        self.assert_second_reject("打回：「底色换成蓝的」没做")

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

    def test_active_reclaimed_task_with_stale_returned_at_does_not_hit_rework_cap(self):
        """Active task in bridge workspace_state with stale returned_at forwards directly without counting a rework round."""
        self.pool([{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0}])
        notes = self.note("reclaimed")
        self.handoff(notes, "reclaimed", force=True)
        rows = self.items()
        nid = rows[-1]["id"]
        rows[-1].update(
            ws="test:1",
            bound="2026-01-02T10:00:00+00:00",
            returned_at="2026-01-02T09:00:00+00:00",
            reject_reasons=["第一次：缺截图"],
        )
        (self.tmp / "board" / "board.jsonl").write_text("".join(json.dumps(r, ensure_ascii=False) + "\n" for r in rows))
        (self.tmp / "setup" / "team_workspaces.json").write_text(json.dumps({
            "tasks": {str(nid): {"id": nid, "state": "dispatched", "ws": "test:1", "since": "2026-01-02T10:00:00+00:00"}}
        }))
        self.send(notes, "归属已恢复，继续交回")
        it = self.items()[-1]
        self.assertEqual(it["reject_reasons"], ["第一次：缺截图"])
        self.assertNotIn("rework_cap", it)
        self.assertNotIn("paused", it)
        argv = [c for c in map(json.loads, Path(str(self.fake) + ".calls").read_text().splitlines())
                if c[:2] == ["timer", "add"] and "工作区转交" in c][-1]
        self.assertEqual(argv[argv.index("-s") + 1], "test:1")

    def test_real_second_return_in_bridge_still_hits_rework_cap(self):
        """Real returned state in bridge still increments reject_reasons; past REWORK_CAP a different reason reroutes (#2483)."""
        self.pool([{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0}])
        notes = self.note("realcap")
        self.handoff(notes, "realcap", force=True)
        rows = self.items()
        nid = rows[-1]["id"]
        rows[-1].pop("ws", None)
        rows[-1].update(
            bound="2026-01-02T10:00:00+00:00",
            returned_at="2026-01-02T10:05:00+00:00",
            reject_reasons=["第一次：缺截图"],
        )
        (self.tmp / "board" / "board.jsonl").write_text("".join(json.dumps(r, ensure_ascii=False) + "\n" for r in rows))
        (self.tmp / "setup" / "team_workspaces.json").write_text(json.dumps({
            "tasks": {str(nid): {"id": nid, "state": "returned", "since": "2026-01-02T10:05:00+00:00"}}
        }))
        self.send(notes, "打回：仍未修复")
        self.assert_second_reject("打回：仍未修复")

    def test_reroute_opens_a_clean_workspace_2483(self):
        """#2483：理由不同的第二次打回，不回上一轮的工作区（那里会接回旧会话），换一个空的开新会话。"""
        notes = self.returned_task("reroute", "底色用绿的，还是没做对")
        rows = self.items()
        rows[-1]["ws_was"] = "test:1"
        (self.tmp / "board" / "board.jsonl").write_text("".join(json.dumps(r, ensure_ascii=False) + "\n" for r in rows))
        self.pool([{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0},
                   {"id": "2", "name": "工作区2", "owner": "", "open": 0, "parked": 0}])
        err = self.send(notes, "打回：用户说「底色用绿的」，底色仍不是绿的")
        print(err)
        it = self.items()[-1]
        self.assertEqual(it["reject_reasons"], ["第一次：缺截图", "打回：用户说「底色用绿的」，底色仍不是绿的"])
        self.assertNotIn("rework_cap", it)
        self.assertEqual(it.get("ws"), "test:2")
        self.assertIn("换路重开", err)
        self.assertIn("没回原工作区 1", err)

    def test_bridge_returned_with_since_before_bound_reconciles_end_to_end(self):
        """Bridge state=returned with since < bound still reconciles board.returned and runs reject instead of dead-exiting."""
        self.pool([{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0}])
        notes = self.note("sincebeforebound")
        self.handoff(notes, "sincebeforebound", force=True)
        rows = self.items()
        nid = rows[-1]["id"]
        rows[-1].pop("returned_at", None)
        rows[-1].update(
            ws="test:1",
            bound="2026-01-02T10:00:00+00:00",
            reject_reasons=["第一次：缺截图"],
        )
        (self.tmp / "board" / "board.jsonl").write_text("".join(json.dumps(r, ensure_ascii=False) + "\n" for r in rows))
        (self.tmp / "setup" / "team_workspaces.json").write_text(json.dumps({
            "tasks": {str(nid): {"id": nid, "state": "returned", "since": "2026-01-02T09:50:00+00:00"}}
        }))
        self.send(notes, "打回：仍未修复")
        self.assert_second_reject("打回：仍未修复")


if __name__ == "__main__":
    unittest.main()
