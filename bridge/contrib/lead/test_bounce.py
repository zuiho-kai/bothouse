"""打回要引用户原话或验收标准；同一理由第二次打回转用户定（用户 12-01「打回要立规矩」）。真脚本、假桥。"""
import json
from pathlib import Path
import subprocess
import sys
import unittest

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import _bounce  # noqa: E402
import test_ws_forward_user_change as uc  # noqa: E402  借它的假桥、交回待验收的活


class Basis(unittest.TestCase):
    def test_accept_text_reads_accept_sections_and_lines(self):
        notes = "# 总目标\n做 x\n## 验收标准\n- 入口自验附截图\n## 进度\n验收标准：日志里有 report posted\n别的\n"
        got = _bounce.accept_text(notes)
        self.assertIn("入口自验附截图", got)
        self.assertIn("日志里有 report posted", got)
        self.assertNotIn("做 x", got)
        self.assertNotIn("别的", got)

    def test_cited_ignores_punctuation_and_needs_four_chars(self):
        basis = "用户原话：底色用绿的，标题放大一点！"
        self.assertEqual(_bounce.cited("打回：用户说「底色用绿的 标题放大一点」没做", basis), "底色用绿的 标题放大一点")
        self.assertIsNone(_bounce.cited("打回：「绿的」不对", basis))  # 两个字到处都有，不算引了原话
        self.assertIsNone(_bounce.cited("打回：「四段里的视频两个字删掉」", basis))  # 不在原话里

    def test_no_basis_in_old_handoff_does_not_block(self):
        self.assertIsNone(_bounce.problem("打回：措辞改一下", "/nonexistent/handoff.md"))


class ForwardBounce(unittest.TestCase):
    for _n in ("setUp", "tearDown", "pool", "note", "handoff", "items", "send", "user_added", "returned_task", "returned_again"):
        locals()[_n] = getattr(uc.UserChange, _n)

    def test_bounce_without_user_words_is_refused_before_anything_moves(self):
        # #2167 那种：内容合格，只因检查程序误拦让工作区改字眼
        notes = self.returned_task("w", "底色用绿的，还是没做对")
        before = self.items()
        err = self.send(notes, "打回（内容合格，只是放行检查仍误拦）：四段里凡是带「视频」两个字的都删掉，重交即可", code=1)
        self.assertIn(_bounce.NO_BASIS, err)
        self.assertEqual(self.items(), before)  # 没记退回、没续做

    def test_bounce_citing_accept_standard_goes_through(self):
        notes = self.returned_task("a", "底色用绿的，还是没做对")
        p = Path(notes)
        p.write_text(p.read_text(encoding="utf-8") + "## 验收标准\n- 入口自验附截图\n", encoding="utf-8")
        self.send(notes, "打回：验收标准「入口自验附截图」，交回没附截图")
        it = self.items()[-1]
        self.assertEqual(it["reject_reasons"][-1], "打回：验收标准「入口自验附截图」，交回没附截图")

    def test_user_change_is_not_a_bounce(self):
        notes = self.returned_task("c", "底色换成蓝的")
        self.send(notes, "用户改成蓝色底，照这个重出", "--user-change")

    def test_same_reason_twice_goes_to_user(self):
        notes = self.returned_task("s", "底色用绿的，还是没做对")
        rows = self.items()
        rows[-1]["reject_reasons"] = ["打回：用户原话「底色用绿的」，底色是灰的"]
        (self.tmp / "board" / "board.jsonl").write_text("".join(json.dumps(r, ensure_ascii=False) + "\n" for r in rows))
        Path(notes).with_suffix(".report.md").write_text("[report] #9 底色改成了浅绿灰\n", encoding="utf-8")
        err = self.send(notes, "打回：「底色用绿的」还是没做到")
        it = self.items()[-1]
        self.assertEqual(it["ask"]["to"], "user")
        self.assertEqual(it["wait_kind"], "user")
        self.assertNotIn("ws", it)  # 没续回工作区
        calls = [json.loads(l) for l in Path(str(self.fake) + ".calls").read_text().splitlines()]
        asks = [c for c in calls if c[:1] == ["send"] and "--ask-user" in c]
        self.assertEqual(len(asks), 1, calls[-5:])
        msg = asks[0][asks[0].index("--message") + 1]
        self.assertIn("两次打回同一个理由：「底色用绿的」", msg)
        self.assertIn("工作区交的是：底色改成了浅绿灰", msg)
        self.assertFalse(any("--resume" in c for c in calls if isinstance(c, list)), err)
        # 用户答了照提问接回（桥 resumeAskedTask 调 ws-handoff --resume）；理由不同的第二次退回照旧拒
        r = subprocess.run([sys.executable, "-I", str(HERE / "ws-handoff"), "--resume", str(it["id"]), "接着改"],
                           capture_output=True, text=True, env={**self.env, "CC_SESSION_KEY": "test:100"})
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertNotIn("不再续做", r.stderr)
        self.assertIn("用户答复", Path(notes).read_text(encoding="utf-8"))


if __name__ == "__main__":
    unittest.main()
