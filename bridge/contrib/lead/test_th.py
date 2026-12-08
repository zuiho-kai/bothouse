"""th 回归：任务文件缺节不派；派活上板、认领工作区、开工提示只给任务文件和一条交回命令；
交回首行自动带任务号。桥是假脚本，任务板和数据目录都在临时目录里。"""
import datetime, json, subprocess, sys, tempfile, unittest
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
                        "elif a[:2]==['model','list']: print(json.dumps({'models':[{'Name':'opus-x'},{'Name':'haiku-y'}]}))\n"
                        "elif a[:2]==['model','set']: print(json.dumps({'ok':True}))\n"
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

    def test_give_refuses_inside_a_workspace_session(self):
        """工作区会话里交新活会把归属记成工作区频道：拒绝，不上板、不认领、不叫醒；聊天频道照常。"""
        p = self.root / "t.md"
        p.write_text(TASK, encoding="utf-8")
        (self.root / "data" / "team_workspaces.json").write_text(
            json.dumps({"parents": {"test:100": [{"id": "900", "name": "工作区1"}]}, "handoffs": {"test:901": []}}))
        for key in ("test:900", "test:901", "test:900:u1"):
            self.env["CC_SESSION_KEY"] = key
            r = self.th("give", "--notes", str(p), "列表接口改分页")
            self.assertNotEqual(r.returncode, 0, key)
            self.assertIn('th again <编号> "<要补的话>"', r.stderr)
            self.assertIn("回聊天频道交", r.stderr)
            self.assertEqual(self.board(), [])
            self.assertEqual(self.bridge_calls(), [])
        self.env["CC_SESSION_KEY"] = "test:100"
        self.assertEqual(self.th("give", "--notes", str(p), "列表接口改分页").returncode, 0)
        self.assertEqual(self.board()[0]["chat"], "test:100")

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
        self.assertIn(f"th say {nid}", r.stderr)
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

    def give_one(self, *extra):
        p = self.root / "t.md"
        p.write_text(TASK, encoding="utf-8")
        r = self.th("give", "--notes", str(p), *extra, "列表接口改分页")
        return p, r

    def chat_history(self):
        now = datetime.datetime.now().astimezone()
        hist = [{"timestamp": (now - datetime.timedelta(minutes=5)).isoformat(), "role": "user", "content": "分页要带总数，别忘了"}]
        (self.root / "data" / "sessions").mkdir(parents=True, exist_ok=True)
        (self.root / "data" / "sessions" / "lead-proj_a.json").write_text(json.dumps(
            {"user_sessions": {"test:100": ["s1"]}, "sessions": {"s1": {"history": hist}}}), encoding="utf-8")
        return now

    def test_give_attaches_the_chat_source_to_the_task_file(self):
        self.chat_history()
        p, r = self.give_one()
        self.assertEqual(r.returncode, 0, r.stderr)
        text = p.read_text(encoding="utf-8")
        self.assertIn("## 原话出处（程序附）", text)
        self.assertIn("分页要带总数", Path(p.with_suffix("").as_posix() + ".原话.md").read_text(encoding="utf-8"))
        timer = next(c["argv"] for c in self.bridge_calls() if c["argv"][:2] == ["timer", "add"])
        self.assertIn("原话出处（程序附）", timer[timer.index("--prompt") + 1])

    def test_give_still_wakes_the_workspace_when_the_export_fails(self):
        p, r = self.give_one()  # 没有会话记录文件，导出不出东西
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(len(self.board()), 1)
        self.assertTrue(any(c["argv"][:2] == ["timer", "add"] for c in self.bridge_calls()))

    def test_again_continues_a_closed_task_with_the_same_file_and_owner(self):
        p, r = self.give_one("--short", "列表分页")
        self.assertEqual(r.returncode, 0, r.stderr)
        old = self.board()[0]
        (self.root / "board" / "board.jsonl").write_text("", encoding="utf-8")
        (self.root / "board" / "board-done.jsonl").write_text(json.dumps(dict(old, done_at="12-08 10:00", status="已完成"), ensure_ascii=False) + "\n", encoding="utf-8")
        r = self.th("again", str(old["id"]), "再加一个总数字段")
        self.assertEqual(r.returncode, 0, r.stderr)
        rows = self.board()
        self.assertEqual(len(rows), 1)
        new = rows[0]
        self.assertNotEqual(new["id"], old["id"])
        self.assertEqual((new["where"], new["chat"], new["short"], new["ws"]), (old["where"], old["chat"], "列表分页", "test:900"))
        self.assertIn("再加一个总数字段", p.read_text(encoding="utf-8"))
        timers = [c["argv"] for c in self.bridge_calls() if c["argv"][:2] == ["timer", "add"]]
        self.assertIn(f"th back --id {new['id']} --file", timers[-1][timers[-1].index("--prompt") + 1])
        self.assertEqual(self.th("again", "999", "x").returncode, 1)

    def test_give_with_model_checks_the_list_and_switches_the_workspace(self):
        p, r = self.give_one("--model", "opus-x")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.board()[0]["model"], "opus-x")
        sets = [c["argv"] for c in self.bridge_calls() if c["argv"][:2] == ["model", "set"]]
        self.assertEqual(len(sets), 1)
        self.assertIn("opus-x", sets[0])
        self.assertIn("--handoff", sets[0])
        self.assertNotIn("--effort", sets[0])

    def test_give_with_a_model_not_in_the_list_gives_nothing(self):
        p, r = self.give_one("--model", "nope")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("opus-x", r.stderr)
        self.assertEqual(self.board(), [])
        self.assertFalse(any(c["argv"][:2] == ["timer", "add"] for c in self.bridge_calls()))

    def test_say_forwards_a_line_to_the_working_workspace_only(self):
        p, r = self.give_one()
        nid = self.board()[0]["id"]
        r = self.th("say", str(nid), "分页大小默认 20")
        self.assertEqual(r.returncode, 0, r.stderr)
        timers = [c["argv"] for c in self.bridge_calls() if c["argv"][:2] == ["timer", "add"]]
        self.assertEqual(timers[-1][timers[-1].index("-s") + 1], "test:900")
        self.assertIn("--forward", timers[-1])
        self.assertIn("分页大小默认 20", timers[-1][timers[-1].index("--prompt") + 1])
        self.assertIn("分页大小默认 20", p.read_text(encoding="utf-8"))
        self.assertNotEqual(self.th("say", "999", "x").returncode, 0)
        self.assertNotEqual(self.th("say", str(nid)).returncode, 0)

    def test_say_passes_a_user_reply_from_the_bridge_as_the_users_words(self):
        # core/reply_task.go replyForwardPrefix：桥原样转来的用户回复不标成主角色的话
        src = (HERE.parent.parent / "core" / "reply_task.go").read_text(encoding="utf-8")
        prefix = src.split('const replyForwardPrefix = "', 1)[1].split('"', 1)[0]
        p, r = self.give_one()
        r = self.th("say", str(self.board()[0]["id"]), prefix + "验收改成不显示按钮")
        self.assertEqual(r.returncode, 0, r.stderr)
        timer = [c["argv"] for c in self.bridge_calls() if c["argv"][:2] == ["timer", "add"]][-1]
        self.assertIn("--inject-if-busy", timer)
        self.assertTrue(timer[timer.index("--prompt") + 1].endswith("\n" + prefix + "验收改成不显示按钮"))
        self.assertIn("验收改成不显示按钮", p.read_text(encoding="utf-8"))

    def test_ask_sends_the_question_to_the_lead_and_frees_the_workspace(self):
        p, r = self.give_one()
        nid = self.board()[0]["id"]
        r = self.th("ask", "--id", str(nid), "--file", "-", stdin="分页大小用多少？\n默认 20 还是 50\n")
        self.assertEqual(r.returncode, 0, r.stderr)
        timers = [c["argv"] for c in self.bridge_calls() if c["argv"][:2] == ["timer", "add"]]
        ask = timers[-1]
        self.assertEqual(ask[ask.index("-s") + 1], "test:100")
        self.assertIn("分页大小用多少", ask[ask.index("--prompt") + 1])
        self.assertIn(f"th again {nid}", ask[ask.index("--prompt") + 1])
        it = self.board()[0]
        self.assertTrue(it.get("paused"))
        self.assertTrue(any(c["argv"][:2] == ["workspace", "park"] for c in self.bridge_calls()))
        again = self.th("ask", "--id", str(nid), "--file", "-", stdin="再问一次\n")
        self.assertNotEqual(again.returncode, 0)
        self.assertEqual(self.th("again", str(nid), "用 20").returncode, 0)


if __name__ == "__main__":
    unittest.main()
