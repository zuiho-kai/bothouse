"""th 回归：任务文件缺节不派；派活上板、认领工作区、开工提示只给任务文件和一条交回命令；
交回首行自动带任务号。桥是假脚本，任务板和数据目录都在临时目录里。"""
import json, subprocess, sys, tempfile, unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
TASK = "## 用户原话\n把列表接口改成分页\n\n## 验收标准\n1. curl 返回 page 字段\n"


class ThTest(unittest.TestCase):
    def setUp(self):
        self.root = root = Path(tempfile.mkdtemp())
        for d in ("setup", "board", "data", "bin"):
            (root / d).mkdir()
        self.calls = root / "calls.jsonl"
        fake = root / "bin" / "cc-connect"
        fake.write_text(f"#!{sys.executable}\nimport json,sys\na=sys.argv[1:]\n"
                        f"open({str(self.calls)!r},'a').write(json.dumps({{'argv':a,'stdin':sys.stdin.read() if a[:2]==['workspace','exit'] else ''}})+'\\n')\n"
                        "if a[:2]==['workspace','list']: print(json.dumps({'parent':'test:100','pool':[{'id':'900','name':'工作区1','open':0}]}))\n"
                        "else: print('ok')\n")
        fake.chmod(0o755)
        self.env = {"PATH": f"{root / 'bin'}:/usr/bin:/bin", "HOME": str(root), "GATE_SETUP_DIR": str(root / "setup"),
                    "BOARD_DIR": str(root / "board"), "BOTHOUSE_DATA_DIR": str(root / "data"), "CC_DATA_DIR": str(root / "data"),
                    "CC_BIN": str(fake), "CC_PROJECT": "lead-proj", "CC_SESSION_KEY": "test:100"}

    def th(self, *args, stdin=None):
        return subprocess.run([sys.executable, "-I", str(HERE / "th"), *args], input=stdin, capture_output=True, text=True,
                              env=self.env, cwd=self.root, timeout=30)

    def bridge_calls(self):
        return [json.loads(l) for l in self.calls.read_text(encoding="utf-8").splitlines()] if self.calls.exists() else []

    def board(self):
        f = self.root / "board" / "board.jsonl"
        return [json.loads(l) for l in f.read_text(encoding="utf-8").splitlines() if l.strip()] if f.exists() else []

    def test_give_refuses_a_task_file_without_acceptance(self):
        p = self.root / "t.md"
        p.write_text("## 用户原话\n改分页\n", encoding="utf-8")
        r = self.th("give", "--notes", str(p), "改分页")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("验收标准", r.stderr)
        self.assertEqual(self.board(), [])
        self.assertEqual(self.bridge_calls(), [])

    def test_give_puts_the_task_on_the_board_and_wakes_the_workspace(self):
        p = self.root / "t.md"
        p.write_text(TASK, encoding="utf-8")
        r = self.th("give", "--notes", str(p), "--short", "列表分页", "列表接口改分页")
        self.assertEqual(r.returncode, 0, r.stderr)
        items = self.board()
        self.assertEqual(len(items), 1)
        it = items[0]
        self.assertEqual(it["ws"], "test:900")
        calls = [c["argv"] for c in self.bridge_calls()]
        claim = next(a for a in calls if a[:2] == ["workspace", "claim"])
        self.assertIn(str(it["id"]), claim)
        timer = next(a for a in calls if a[:2] == ["timer", "add"])
        prompt = timer[timer.index("--prompt") + 1]
        self.assertIn("--handoff", timer)
        self.assertIn(f"th back --id {it['id']} --file", prompt)
        self.assertIn("把列表接口改成分页", prompt)
        for old in ("ws-up", "骨架", "旧定案", "我加的"):
            self.assertNotIn(old, prompt)

    def test_back_sends_the_report_with_its_task_number_first(self):
        r = self.th("back", "--id", "7", "--file", "-", stdin="分页做好了\n1 curl 返回 page：见 /tmp/out.txt\n")
        self.assertEqual(r.returncode, 0, r.stderr)
        call = next(c for c in self.bridge_calls() if c["argv"][:2] == ["workspace", "exit"])
        self.assertTrue(call["stdin"].startswith("#7 分页做好了"))

    def test_again_refuses_work_still_running_and_clears_the_pause_of_stopped_work(self):
        p = self.root / "t.md"
        p.write_text(TASK, encoding="utf-8")
        self.assertEqual(self.th("give", "--notes", str(p), "列表接口改分页").returncode, 0)
        nid = self.board()[0]["id"]
        r = self.th("again", str(nid), "再加一个总数字段")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("还在工作区里做着", r.stderr)
        f = self.root / "board" / "board.jsonl"
        rows = self.board()
        rows[0].update(paused="12-07 20:00", pause_why="等用户")
        f.write_text("".join(json.dumps(x, ensure_ascii=False) + "\n" for x in rows), encoding="utf-8")
        r = self.th("again", str(nid), "再加一个总数字段")
        self.assertEqual(r.returncode, 0, r.stderr)
        it = self.board()[0]
        self.assertNotIn("paused", it)
        self.assertEqual(it["status"], "已交接")
        self.assertIn("## 接着做", p.read_text(encoding="utf-8"))
        self.assertIn("再加一个总数字段", p.read_text(encoding="utf-8"))
        timers = [c["argv"] for c in self.bridge_calls() if c["argv"][:2] == ["timer", "add"]]
        self.assertEqual(len(timers), 2)
        self.assertIn("再加一个总数字段", timers[1][timers[1].index("--prompt") + 1])

    def test_back_leaves_a_blank_line_after_the_one_line_conclusion(self):
        self.th("back", "--id", "7", "--file", "-", stdin="分页做好了\n1 curl 返回 page\n")
        call = next(c for c in self.bridge_calls() if c["argv"][:2] == ["workspace", "exit"])
        self.assertEqual(call["stdin"].split("\n")[:2], ["#7 分页做好了", ""])

    def test_short_without_a_value_does_not_eat_the_next_flag(self):
        r = self.th("give", "--short", "--notes", "x.md", "改分页")
        self.assertNotEqual(r.returncode, 0)
        self.assertEqual(self.board(), [])
        r = self.th("give", "改分页", "--notes", "x.md", "--short")
        self.assertIn("--short 后面要有值", r.stderr)


if __name__ == "__main__":
    unittest.main()
