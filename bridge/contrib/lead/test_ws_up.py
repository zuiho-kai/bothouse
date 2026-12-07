"""ws-up / ws-handoff 记来源 / ws-forward --notes：全在临时目录里跑，cc-connect 用假脚本记参数，不发真实消息。"""
import json, os, subprocess, sys, tempfile, unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent


class WsUpTest(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp())
        self.setup = self.tmp / "setup"
        self.setup.mkdir()
        bindir = self.tmp / "bin"
        bindir.mkdir()
        self.calls = self.tmp / "calls.jsonl"
        fake = bindir / "cc-connect"
        # report check（ws-up --ask 的换路检查）不记进 calls：只记发出去的命令
        fake.write_text(f"#!{sys.executable}\nimport json,sys\n"
                        "if sys.argv[1:3] == ['report', 'check']: sys.exit(0)\n"
                        f"open({str(self.calls)!r},'a').write(json.dumps(sys.argv[1:])+'\\n')\nprint('timer-1')\n")
        fake.chmod(0o755)
        self.env = {"PATH": f"{bindir}:/usr/bin:/bin", "HOME": str(self.tmp), "GATE_SETUP_DIR": str(self.setup),
                    "BOTHOUSE_DATA_DIR": str(self.tmp / "data"), "CC_BIN": str(fake), "CC_PROJECT": "lead-proj",
                    "WS_CHANNEL": "900"}
        self.last = self.setup / "ws-handoff-last.json"

    def run_tool(self, name, *args, key, var="CC_SESSION_KEY"):
        return subprocess.run([sys.executable, "-I", str(HERE / name), *args], capture_output=True, text=True,
                              env={**self.env, var: key})

    def handoff(self, *args, key):
        """ws-handoff 原样跑；桥（timer/workspace/send）是假脚本，不读平台 token、不走网络。"""
        drv = ("import sys; from importlib.machinery import SourceFileLoader as L; "
               "m = L('ws_handoff', sys.argv[1]).load_module(); m.main(sys.argv[2:])")
        return subprocess.run([sys.executable, "-I", "-c", drv, str(HERE / "ws-handoff"), *args, "--short", ("测" + "".join(args[1:2]))[:10]], capture_output=True,
                              text=True, env={**self.env, "CC_SESSION_KEY": key})

    def timers(self):
        calls = [json.loads(l) for l in self.calls.read_text().splitlines()] if self.calls.exists() else []
        return [c for c in calls if c[-1:] != ["--help"]]  # 查命令支不支持某参数的探测不算发出去的命令

    def write_last(self, tasks, **top):
        """归属只按任务号查任务板（board.owner_chat，11-25 #2010）：记录里有 chat 的，任务板上补一条带这个 chat 的条目。"""
        team = self.setup / "team"
        team.mkdir(exist_ok=True)
        rows = team / "board.jsonl"
        have = {json.loads(l)["id"] for l in rows.read_text().splitlines() if l.strip()} if rows.exists() else set()
        add = []
        for n, (k, v) in enumerate(tasks.items()):
            if not isinstance(v, dict) or not v.get("chat"):
                continue
            if not v.get("board"):
                v["board"] = [9000 + n]
            for i in v["board"]:
                if i not in have:
                    have.add(i)
                    add.append(json.dumps({"id": i, "what": v.get("task") or "t", "where": v.get("file") or k.split("@")[0],
                                           "ws": "test:" + str(v.get("channel")), "chat": v["chat"]}, ensure_ascii=False))
        if add:
            with rows.open("a", encoding="utf-8") as f:
                f.write("".join(a + "\n" for a in add))
        self.last.write_text(json.dumps({**top, "tasks": tasks}, ensure_ascii=False), encoding="utf-8")

    def test_report_uses_active_board_task_when_notes_cache_is_missing_or_reused(self):
        notes, draft = self.tmp / "notes.md", self.tmp / "report.md"
        notes.write_text("# task\n")
        draft.write_text("[report] #830 背景：分批交回。\n")
        team = self.setup / "team"
        team.mkdir(exist_ok=True)
        (team / "board.jsonl").write_text(json.dumps(dict(
            id=830, where=str(notes), ws="test:900", chat="test:100")) + "\n")
        for tasks in ({}, {str(notes): dict(channel="900", chat="test:100", board=[810]),
                              str(notes) + "@ws900@task830": dict(file=str(notes), channel="900", chat="test:100", board=[830])}):
            with self.subTest(tasks=tasks):
                self.write_last(tasks)
                r = self.run_tool("ws-up", "--notes", str(notes), "--report", str(draft), key="test:900")
                self.assertEqual(r.returncode, 0, r.stderr)
                exit_ = next(c for c in reversed(self.timers()) if c[:2] == ["workspace", "exit"])
                self.assertIn(str(draft), exit_)

    def test_batch_report_names_nonterminal_exit_kind(self):
        self.write_last({"/n/a.md": {"channel": "900", "chat": "test:100", "board": [830]}})
        draft = self.tmp / "report.md"
        draft.write_text("[report] #830 背景：交第一批。\n")
        r = self.run_tool("ws-up", "--notes", "/n/a.md", "--report", str(draft), "--batch", key="test:900")
        self.assertEqual(r.returncode, 0, r.stderr)
        exit_ = next(c for c in self.timers() if c[:2] == ["workspace", "exit"])
        self.assertEqual(exit_[exit_.index("--kind") + 1], "batch")

    def test_reports_to_source_chat_with_lead_identity(self):
        self.write_last({"/n/a.md": {"channel": "900", "chat": "test:100", "task": "A"}})
        r = self.run_tool("ws-up", "问题：选哪个？\n选项与推荐：A 或 B，推荐 A", "--ask", key="test:900")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(r.stdout.strip(), "timer-1")
        argv = self.timers()[0]
        self.assertEqual(argv[argv.index("-s") + 1], "test:100")
        self.assertEqual(argv[argv.index("-p") + 1], "lead-proj")
        prompt = argv[argv.index("--prompt") + 1]
        self.assertIn("【工作区提问，先由你定】\n问题：选哪个？\n选项与推荐：A 或 B，推荐 A", prompt)
        self.assertIn("ws-forward --notes /n/a.md", prompt)
        self.assertIn("ws-forward --notes /n/a.md --ask-user <方向|花钱|成品|权限>", prompt)
        self.assertIn("不是用户说的", prompt)

    def test_report_sends_its_files_before_the_handback(self):
        """#1729：--report 带的 --file/--image 以前被丢掉，成品只剩草稿里一条本机路径。现在先发到工作区（桥随交回
        贴到聊天频道），再交回；草稿里有链接时文档不发、图照发（同提问那条路）。"""
        self.write_last({"/n/a.md": {"channel": "900", "chat": "test:100", "task": "A", "board": [1]}})
        draft, doc, shot = self.tmp / "d.md", self.tmp / "审查报告.pdf", self.tmp / "s.png"
        draft.write_text("[report] #1 背景：审查做完了\n", encoding="utf-8")
        doc.write_bytes(b"%PDF"); shot.write_bytes(b"png")
        r = self.run_tool("ws-up", "--notes", "/n/a.md", "--report", str(draft), "--file", str(doc), "--image", str(shot), key="test:900")
        self.assertEqual(r.returncode, 0, r.stderr)
        sent, exit_ = self.timers()[:2]
        self.assertEqual(sent[0], "send")
        self.assertEqual(sent[sent.index("-s") + 1], "test:900")
        self.assertIn(str(doc), sent)
        self.assertIn(str(shot), sent)
        self.assertEqual(exit_[:2], ["workspace", "exit"])
        self.calls.unlink()
        draft.write_text("[report] #1 背景：审查做完了，全文 https://example.com/r\n", encoding="utf-8")
        r = self.run_tool("ws-up", "--notes", "/n/a.md", "--report", str(draft), "--file", str(doc), "--image", str(shot), key="test:900")
        self.assertEqual(r.returncode, 0, r.stderr)
        sent = self.timers()[0]
        self.assertNotIn(str(doc), sent)
        self.assertIn(str(shot), sent)
        self.assertIn("文档附件不发", r.stderr)

    def test_report_bounced_when_compare_hits_what_user_named(self):
        """#2225 用户 12-01「你都知道问题了，你妈还搞」：交回前就和原件比，差别落在用户点名的东西上当场退回，
        不交给验收人；差别没落在点名的东西上才交回。"""
        import hashlib
        self.write_last({"/n/a.md": {"channel": "900", "chat": "test:100", "task": "A", "board": [1]}})
        made, orig, draft = self.tmp / "made.md", self.tmp / "orig.md", self.tmp / "d.md"
        made.write_text("标题：求助 H3 生成视频", encoding="utf-8"); orig.write_text("标题：5090 跑 H3 爆显存", encoding="utf-8")
        draft.write_text("[report] #1 背景：样板做完了\n", encoding="utf-8")
        (self.setup / "team" / "deliver").mkdir(parents=True, exist_ok=True)

        def rec(said):
            (self.setup / "team" / "deliver" / "1.json").write_text(json.dumps({
                "id": "1", "title": "A", "chat": "test:100", "stage": "样", "product": str(made), "refs": [str(orig)],
                "approvals": [], "compares": [{"product": str(made), "sha256": hashlib.sha256(made.read_bytes()).hexdigest(),
                                               "against": str(orig), "diffs": ["标题硬塞关键词", "作者全一样"],
                                               "said": said, "at": "2026-12-01T15:13:00+09:00"}]},
                ensure_ascii=False), encoding="utf-8")
        rec(["标题要像贴吧那样", ""])
        r = self.run_tool("ws-up", "--notes", "/n/a.md", "--report", str(draft), key="test:900")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("标题硬塞关键词", r.stderr)
        self.assertNotIn("作者全一样", r.stderr)
        self.assertFalse(any(c[:2] == ["workspace", "exit"] for c in self.timers()))  # 没交到验收人
        r = self.run_tool("ws-up", "--notes", "/n/a.md", "--report", str(draft), "--failed", key="test:900")
        self.assertEqual(r.returncode, 0, r.stderr)  # 交失败不比
        self.calls.unlink()
        rec(["", ""])
        r = self.run_tool("ws-up", "--notes", "/n/a.md", "--report", str(draft), key="test:900")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertTrue(any(c[:2] == ["workspace", "exit"] for c in self.timers()))

    def test_ask_is_stored_once_and_goes_to_the_lead_first(self):
        """提问原文按任务编号只存一份（asks/<编号>.md），任务板行只留短标题和去向；暂停原因只写「等主角色定」，
        不算等用户（11-17 #1727：原文塞进暂停原因被截成半句，帖子还直接标了「等你」）。"""
        team = self.setup / "team"
        team.mkdir(exist_ok=True)
        (team / "board.jsonl").write_text(json.dumps(
            {"id": 7, "what": "出样片", "status": "在做：Bash sed -n '1,20...", "ws": "test:900", "chat": "test:100"},
            ensure_ascii=False) + "\n", encoding="utf-8")
        self.write_last({"/n/a.md": {"channel": "900", "chat": "test:100", "task": "A", "board": [7]}})
        ask = "自验：" + "跑过了。" * 100 + "\n背景：样片做完了\n问题：选 A 还是 B？\n选项：\n- A 快\n- B 稳\n推荐：A，交期近"
        r = self.run_tool("ws-up", ask, "--ask", key="test:900")
        self.assertEqual(r.returncode, 0, r.stderr)
        row = json.loads((team / "board.jsonl").read_text(encoding="utf-8").splitlines()[0])
        self.assertEqual(row["pause_why"], "等主角色定")
        self.assertEqual(row["wait_kind"], "lead")
        self.assertEqual((row["ask"]["title"], row["ask"]["to"]), ("选 A 还是 B？", "lead"))
        stored = (team / "asks" / "7.md").read_text(encoding="utf-8").strip()
        # 固定顺序、自验放最后、一个字不少
        self.assertEqual(stored, "问题：选 A 还是 B？\n背景：样片做完了\n选项与推荐：\n- A 快\n- B 稳\n推荐：A，交期近\n自验：" + "跑过了。" * 100)
        argv = next(t for t in self.timers() if "--prompt" in t)
        self.assertIn(stored, argv[argv.index("--prompt") + 1])
        # #2410：上一个提问还没答，同一件活不重发；回显上次几点问了什么
        n = len(self.timers())
        r = self.run_tool("ws-up", "问题：补一句？\n推荐：补", "--ask", key="test:900")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("上次的提问还没答", r.stderr)
        self.assertIn("选 A 还是 B？", r.stderr)
        self.assertEqual(len(self.timers()), n)
        # 答复到了（ask 清掉、暂停解除）就能再问
        row["paused"] = ""
        row.pop("pause_why"), row.pop("ask")
        (team / "board.jsonl").write_text(json.dumps(row, ensure_ascii=False) + "\n", encoding="utf-8")
        r = self.run_tool("ws-up", "问题：补一句？\n推荐：补", "--ask", key="test:900")
        self.assertEqual(r.returncode, 0, r.stderr)

    def _ask_board(self, nid=7):
        team = self.setup / "team"
        team.mkdir(exist_ok=True)
        (team / "board.jsonl").write_text(json.dumps(
            {"id": nid, "what": "查定时超时", "short": "定时超时", "status": "在做", "ws": "test:900", "chat": "test:100"},
            ensure_ascii=False) + "\n", encoding="utf-8")
        self.write_last({"/n/a.md": {"channel": "900", "chat": "test:100", "task": "A", "board": [nid]}})
        return team

    def test_ask_reaches_user_only_in_plain_words(self):
        """#1827 用户 11-20「怎么你们两个傻逼都不说人话，根本看不懂」「以后规避这种问题」：工作区带技术词的提问
        先到主角色、不发到用户频道；主角色用技术词转发被拒，大白话才发得出，任务帖读的也换成大白话。"""
        team = self._ask_board()
        ask = ("问题：要不要让 grok 的定时任务跳过代理连接日志？\n背景：proxy log 堵塞导致 timeout，"
               "见 ~/.bothouse/logs/bothouse.log\n选项与推荐：\n- A 静音内核日志\n- B 不动\n推荐：A\n自验：无")
        r = self.run_tool("ws-up", ask, "--ask", key="test:900")
        self.assertEqual(r.returncode, 0, r.stderr)
        sent = self.timers()
        self.assertFalse([c for c in sent if c[0] == "send" and "test:100" in c], "提问不该直接发到用户频道")
        timer = next(c for c in sent if "--prompt" in c)
        self.assertEqual(timer[timer.index("-s") + 1], "test:100")
        self.assertIn("【工作区提问，先由你定】", timer[timer.index("--prompt") + 1])
        self.calls.unlink()
        for jargon in (ask, "定时任务卡在 paused 状态，我推荐重启", "日志在 ~/.bothouse/logs 里，推荐 A",
                       "报错 proxy connection timeout，推荐静音", "我推荐" + "让它跳过那段日志。" * 40):
            r = self.run_tool("ws-forward", "--id", "7", "--ask-user", "权限", jargon, key="test:100")
            self.assertNotEqual(r.returncode, 0, jargon)
            self.assertIn("没转给用户", r.stderr)
        self.assertEqual(self.timers(), [], "技术词转发不该发出任何消息")
        r = self.run_tool("ws-forward", "--id", "7", "--ask-user", "权限", key="test:100")
        self.assertNotEqual(r.returncode, 0)  # 不写大白话也不行：原文不再原样发
        plain = "Grok 每小时那条定时消息老是超时。\n原因是电脑上一个网络工具的记录写太多卡住了。\n可以把那份记录关掉，或者先不管。\n我推荐关掉，不影响别的。"
        r = self.run_tool("ws-forward", "--id", "7", "--ask-user", "权限", plain, key="test:100")
        self.assertEqual(r.returncode, 0, r.stderr)
        send = next(c for c in self.timers() if c[0] == "send")
        self.assertEqual(send[send.index("-s") + 1], "test:100")
        msg = send[send.index("--message") + 1]
        self.assertIn(plain, msg)
        self.assertNotIn("proxy", msg)
        self.assertEqual((team / "asks" / "7.md").read_text(encoding="utf-8").strip(), plain)
        self.assertIn("proxy log", (team / "asks" / "7.raw.md").read_text(encoding="utf-8"))
        row = json.loads((team / "board.jsonl").read_text(encoding="utf-8").splitlines()[0])
        self.assertEqual(row["ask"]["title"], "Grok 每小时那条定时消息老是超时。")

    def test_ask_user_runs_revert_gate_before_sending(self):
        """#2469 用户 12-07「这种傻逼问题之后自己修」：14:47「要不要把被测试改脏的桥配置恢复原样」经 --ask-user 先发到了频道，
        收尾检查才判出能撤回。发出前过同一个判断：能撤回的不发；真要用户点头的（往配置加用户没要的新角色）照发。"""
        self._ask_board()
        ask = "问题：要不要把被测试改过的配置恢复原样？\n背景：测试改了配置\n选项与推荐：\n推荐：恢复\n自验：无"
        r = self.run_tool("ws-up", ask, "--ask", key="test:900")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.calls.unlink()
        verdict = self.tmp / "verdict"
        fake = self.tmp / "bin" / "claude"  # 假判断模型：读 verdict 文件，回 claude -p --output-format json 的样子
        fake.write_text(f"#!{sys.executable}\nimport json,sys\nsys.stdin.read()\n"
                        f"v=open({str(verdict)!r}).read().strip()\n"
                        "print(json.dumps({'result': json.dumps({'verdict': v, 'question': '要不要恢复配置', "
                        "'answer': '自己按备份撤回测试写进去的几处', 'basis': '测试误改，能改回'}, ensure_ascii=False), "
                        "'total_cost_usd': 0}))\n")
        fake.chmod(0o755)
        restore = ("主角色被自动换掉那件，原因查到了。\n另一个工作区测试没隔离干净，改了你的桥配置。\n"
                   "做法一：用备份原样盖回去。\n做法二：配置不动。\n推荐做法一。")
        verdict.write_text("reversible")
        r = self.run_tool("ws-forward", "--id", "7", "--ask-user", "权限", restore, key="test:100")
        self.assertNotEqual(r.returncode, 0, r.stderr)
        self.assertIn("这事能撤回", r.stderr)
        self.assertEqual([c for c in self.timers() if c[0] == "send"], [], "能撤回的提问不该发到用户频道")
        # 判断器漏了：话里写明为什么撤不回，照发
        r = self.run_tool("ws-forward", "--id", "7", "--ask-user", "权限", restore + "\n这一步撤不回：会删掉你刚加的角色。",
                          key="test:100")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.calls.unlink()
        new_role = ("你要的出图队友。\n要往桥配置里加一个新角色，连到频道里说话。\n"
                    "做法一：新加。\n做法二：先不加。\n推荐做法一。")
        verdict.write_text("pass")
        r = self.run_tool("ws-forward", "--id", "7", "--ask-user", "权限", new_role, key="test:100")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertTrue([c for c in self.timers() if c[0] == "send"], "真要用户点头的照发")

    def test_internal_ask_goes_to_lead_never_user(self):
        """#1827：任务状态转不过去（paused → failed）这类桥内部问题只给主角色处理，转用户被拒。"""
        self._ask_board()
        ask = ("问题：任务已暂停，补交原结果被桥拒绝，请处理交回状态。\n背景：补交上一轮结果\n"
               "选项与推荐：\n推荐：由主角色恢复可交回状态\n自验：Error: workspace exit: team task #7: paused → failed: "
               "team task: transition not allowed")
        r = self.run_tool("ws-up", ask, "--ask", key="test:900")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("桥内部问题", r.stderr)
        timer = next(c for c in self.timers() if "--prompt" in c)
        prompt = timer[timer.index("--prompt") + 1]
        self.assertIn("【工作区报了个桥内部问题，你来处理，不转给用户】", prompt)
        self.assertNotIn("--ask-user <", prompt)
        self.calls.unlink()
        r = self.run_tool("ws-forward", "--id", "7", "--ask-user", "权限", "龙娘那件活交不上来，我推荐让她重交。", key="test:100")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("桥内部问题", r.stderr)
        self.assertEqual(self.timers(), [])

    def test_ask_without_question_or_recommendation_goes_back(self):
        self.write_last({"/n/a.md": {"channel": "900", "chat": "test:100", "task": "A"}})
        for text, miss in (("选哪个？", "缺「问题：」"), ("问题：选哪个？\n选项：A 或 B", "缺「推荐」")):
            r = self.run_tool("ws-up", text, "--ask", key="test:900")
            self.assertNotEqual(r.returncode, 0)
            self.assertIn(miss, r.stderr)
        self.assertEqual(self.timers(), [])

    def test_ask_says_queued_not_delivered(self):
        # #1492 L4：timer 刚排上、主角色那一轮还没跑，不能说「已报回」「已交给」
        self.write_last({"/n/a.md": {"channel": "900", "chat": "test:100", "task": "A"}})
        r = self.run_tool("ws-up", "问题：选哪个？\n选项与推荐：A 或 B，推荐 A", "--ask", key="test:900")
        self.assertEqual(r.returncode, 0, r.stderr)
        said = " ".join(t[t.index("--message") + 1] for t in self.timers() if t[:1] == ["send"])
        for text in (said, r.stderr):
            self.assertIn("提问已排队", text)
            self.assertNotIn("已报回聊天频道", text)
            self.assertNotIn("已交给聊天频道", text)

    def test_progress_does_not_wake_chat_1188(self):
        """#1188：不带 --ask 的进度只记任务板、在工作区说一句，不建 timer 叫醒聊天频道的主角色。"""
        self.write_last({"/n/a.md": {"channel": "900", "chat": "test:100", "task": "A"}})
        r = self.run_tool("ws-up", "部署阶段完成", key="test:900")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual([t for t in self.timers() if t[:2] == ["timer", "add"]], [])
        said = [t for t in self.timers() if t[:1] == ["send"]]
        self.assertEqual([t[t.index("-s") + 1] for t in said], ["test:900"])  # 只发在工作区
        self.assertIn("没叫醒聊天频道", r.stderr)

    def test_falls_back_to_cc_session_under_dsh(self):
        """DSH 删掉 CC_SESSION_KEY，只剩 CC_SESSION 时也要认出当前工作区。"""
        self.write_last({"/n/a.md": {"channel": "900", "chat": "test:100", "task": "A"}})
        r = self.run_tool("ws-up", "问题：选哪个？\n选项与推荐：A 或 B，推荐 A", "--ask", key="test:900", var="CC_SESSION")
        self.assertEqual(r.returncode, 0, r.stderr)
        argv = self.timers()[0]
        self.assertEqual(argv[argv.index("-s") + 1], "test:100")

    def test_missing_image_refused(self):
        self.write_last({"/n/a.md": {"channel": "900", "chat": "test:100", "task": "A"}})
        r = self.run_tool("ws-up", "缺图", "--image", str(self.tmp / "nope.png"), key="test:900")
        self.assertNotEqual(r.returncode, 0)

    def test_not_this_workspaces_task_says_stop(self):  # #2137：不再叫交回被拒的工作区去聊天频道直接说
        self.write_last({"/n/a.md": {"channel": "901", "chat": "test:100", "task": "A"}})
        r = self.run_tool("ws-up", "进度", key="test:900")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("停手", r.stderr)
        self.assertNotIn("直接跟用户说", r.stderr)

    def test_ask_mode(self):
        self.write_last({"/n/a.md": {"channel": "900", "chat": "test:100", "task": "A"}})
        r = self.run_tool("ws-up", "问题：选哪个？\n选项与推荐：A 或 B，推荐 A", "--ask", key="test:900")
        self.assertEqual(r.returncode, 0, r.stderr)
        argv = self.timers()[0]
        self.assertIn("【工作区提问，先由你定】\n问题：选哪个？", argv[argv.index("--prompt") + 1])
        self.assertEqual(argv[argv.index("--desc") + 1], "工作区提问")

    def test_ask_does_not_claim_it_reached_the_chat(self):
        # #1492：timer 只是排给主角色那一轮，转出去之前不能在工作区说「已报回聊天频道」
        self.write_last({"/n/a.md": {"channel": "900", "chat": "test:100", "task": "A"}})
        r = self.run_tool("ws-up", "问题：选哪个？\n选项与推荐：A 或 B，推荐 A", "--ask", key="test:900")
        self.assertEqual(r.returncode, 0, r.stderr)
        said = " ".join(" ".join(t) for t in self.timers() if t[:1] == ["send"])
        self.assertNotIn("已报回聊天频道", said)
        self.assertIn("转出", said)

    def test_report_auto_attaches_named_deliverables(self):
        """#1097（11-24「你没发我定稿啊 为什么会这样」）：汇报正文写了路径、这件活期间写出的成品自动当 --file 带上，
        不看正文怎么措辞；交接副产物、绑定前的旧文件、git 仓库里的、临时目录里的不带。"""
        import time
        notes = self.tmp / "rlt.handoff.md"
        notes.write_text("# task\n")
        scratch = self.tmp / "scratch"
        repo = self.tmp / "repo"
        for d in (scratch, repo / ".git", self.tmp / "out"):
            d.mkdir(parents=True)
        old = self.tmp / "out" / "old.md"
        old.write_text("旧")
        os.utime(old, (time.time() - 3600, time.time() - 3600))
        bound = time.strftime("%Y-%m-%dT%H:%M:%S+00:00", time.gmtime(time.time() - 60))
        final, raw, tmpdoc, wiki = (self.tmp / "out" / "final-drafts.md", self.tmp / "rlt.handoff.原话.md",
                                    scratch / "log.md", repo / "page.md")
        for f in (final, raw, tmpdoc, wiki):
            f.write_text("x")
        team = self.setup / "team"
        team.mkdir(exist_ok=True)
        (team / "board.jsonl").write_text(json.dumps(dict(id=1095, where=str(notes), ws="test:900", chat="test:100",
                                                          bound=bound)) + "\n")
        self.write_last({str(notes): dict(channel="900", chat="test:100", board=[1095])})
        draft = self.tmp / "report.md"
        draft.write_text(f"[report] #1095 背景：两份英文定稿和中文对照已写好。\n细节：\n- 定稿：{final}\n"
                         f"- 原话 {raw}\n- 旧稿 {old}\n- 草稿 {tmpdoc}\n- wiki {wiki}\n")
        self.env["TMPDIR"] = str(scratch)
        r = self.run_tool("ws-up", "--notes", str(notes), "--report", str(draft), key="test:900")
        self.assertEqual(r.returncode, 0, r.stderr)
        send = next(c for c in self.timers() if c[:1] == ["send"] and "📎 随交回带上的成品" in c)
        self.assertEqual([send[i + 1] for i, a in enumerate(send) if a == "--file"], [str(final)])
        self.assertIn("自动随交回带上", r.stderr)

        # 话里有链接：沿用 11-10 规则，文档不发
        draft.write_text(f"[report] #1095 背景：定稿在 https://example.com/pr/1 。\n细节：\n- {final}\n")
        self.calls.unlink()
        r = self.run_tool("ws-up", "--notes", str(notes), "--report", str(draft), key="test:900")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertFalse([c for c in self.timers() if c[:1] == ["send"] and "--file" in c])

    def test_ask_handing_user_a_command_goes_back(self):
        """11-10 #1359：提问让用户在终端跑 sudo，桥的同一份规则（report check --self-route）判退回，不交出去。"""
        fake = Path(self.env["CC_BIN"])
        fake.write_text(f"#!{sys.executable}\nimport json,sys\n"
                        "if sys.argv[1:4] == ['report', 'check', '--self-route']:\n"
                        "    sys.stdin.read(); print('不通过，桥会退回：'); print('- 「要你做的」让用户自己动手（终端），先换路'); sys.exit(1)\n"
                        f"open({str(self.calls)!r},'a').write(json.dumps(sys.argv[1:])+'\\n')\nprint('timer-1')\n")
        self.write_last({"/n/a.md": {"channel": "900", "chat": "test:100", "task": "A"}})
        r = self.run_tool("ws-up", "问题：要你做的：在本机终端跑一次 sudo zsh x.sh\n推荐：跑", "--ask", key="test:900")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("换路", r.stderr)
        self.assertEqual(self.timers(), [])

    def test_multiple_chats_needs_notes(self):
        self.write_last({"/n/a.md": {"channel": "900", "chat": "test:100", "task": "A"},
                         "/n/b.md": {"channel": "900", "chat": "test:200", "task": "B"}})
        r = self.run_tool("ws-up", "x", key="test:900")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("--notes /n/a.md", r.stderr)
        self.assertEqual(self.timers(), [])
        r = self.run_tool("ws-up", "--notes", "/n/b.md", "问题：选哪个？\n选项与推荐：A 或 B，推荐 A", "--ask", key="test:900")
        self.assertEqual(r.returncode, 0, r.stderr)
        argv = self.timers()[0]
        self.assertEqual(argv[argv.index("-s") + 1], "test:200")

    def test_rejects_unknown_notes_and_non_workspace(self):
        self.write_last({"/n/a.md": {"channel": "900", "chat": "test:100", "task": "A"}})
        self.assertNotEqual(self.run_tool("ws-up", "--notes", "/n/z.md", "x", key="test:900").returncode, 0)
        r = self.run_tool("ws-up", "x", key="test:555")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("现在没有这件活", r.stderr)
        self.assertEqual(self.timers(), [])

    def test_usage_errors_do_not_send(self):
        self.write_last({"/n/a.md": {"channel": "900", "chat": "test:100", "task": "A"}})
        for args in (["--help"], [], ["--notes"], ["-x"], ["a", "b"]):
            self.run_tool("ws-up", *args, key="test:900")
        self.assertEqual(self.timers(), [])

    def test_handoff_says_where_notes_go(self):
        """#597 G36：v0.1.24 网页验收里主角色把交接写到 /tmp 根下（隔离目录外）。用法和手册都写明默认位置
        notes/<名>.md（当前目录 = 角色目录，在数据目录下），同本机做法。"""
        for args in ([], [str(self.tmp / "nope.md"), "任务"]):
            r = self.handoff(*args, key="test:100")
            self.assertNotEqual(r.returncode, 0)
            self.assertIn("notes/<名>.md", r.stderr, args)
        for name, want in (("PLAYBOOK.zh-CN.md", "notes/<名>.md"), ("PLAYBOOK.md", "notes/<name>.md")):
            text = (HERE / name).read_text(encoding="utf-8")
            sec = text[text.index("## 5."):text.index("ws-handoff <")]
            self.assertIn(want, sec, name)
        self.assertEqual(self.timers(), [])

    def test_handoff_records_chat_and_forward_by_notes(self):
        notes = []
        for n in ("a", "b"):
            p = self.tmp / f"{n}.md"
            p.write_text("# 用户原话\n# 总目标\n# 范围\n改：x\n不改：无\n# 已查过什么\n无（没查过）\n# 进度\n# 相关改动\n冲突：无\n# 规矩\n# 参照实现\n- bridge/contrib/lead/ws-up:1\n", encoding="utf-8")
            notes.append(str(p))
        self.assertEqual(self.handoff(notes[0], "A", key="test:100").returncode, 0)
        self.env["WS_CHANNEL"] = "901"
        self.assertEqual(self.handoff(notes[1], "B", key="test:200").returncode, 0)
        last = json.loads(self.last.read_text(encoding="utf-8"))
        self.assertEqual(last["file"], notes[1])
        self.assertEqual(last["tasks"][notes[0]], {"channel": "900", "chat": "test:100", "task": "A", "board": [1],
                                                  "ws_key": "test:900", "project": "lead-proj"})  # 配的工作区沿用聊天频道的平台
        # 工作区 900 报回交 a 进来的聊天频道
        self.assertEqual(self.run_tool("ws-up", "done", key="test:900").returncode, 0)
        rows = [json.loads(line) for line in (self.setup / "team" / "board.jsonl").read_text().splitlines()]
        self.assertIsNotNone(rows[0].get("progress_at"))
        self.assertEqual([t for t in self.timers() if "工作区上报" in t], [])  # #1188：进度不叫醒聊天频道
        sent = [t for t in self.timers() if t[:1] == ["send"]][-1]  # 工作区短消息走桥 send，不读平台 token
        self.assertEqual(sent[sent.index("-s") + 1], "test:900")
        # 答复按 --notes 转回 a 所在工作区，而不是最近一次交接
        r = self.run_tool("ws-forward", "--notes", notes[0], "用户说选 A", key="test:100")
        self.assertEqual(r.returncode, 0, r.stderr)
        argv = [t for t in self.timers() if "工作区转交" in t][-1]  # 之后还有聊天频道的兜底重挂
        self.assertEqual(argv[argv.index("-s") + 1], "test:900")
        self.assertIn("用户说选 A", Path(notes[0]).read_text(encoding="utf-8"))
        self.assertNotIn("用户说选 A", Path(notes[1]).read_text(encoding="utf-8"))
        self.assertNotIn("--inject-if-busy", argv)
        # 用户改了要求（桥自动转话带 --interrupt）：插进工作区当前这一轮，提示先停旧做法
        r = self.run_tool("ws-forward", "--interrupt", "--notes", notes[0], "验收改成选免费模型就不显示按钮", key="test:100")
        self.assertEqual(r.returncode, 0, r.stderr)
        argv = [t for t in self.timers() if "工作区转交" in t][-1]
        self.assertEqual(argv[argv.index("-s") + 1], "test:900")
        self.assertIn("--inject-if-busy", argv)
        self.assertEqual(argv[argv.index("--delay") + 1], "1s")
        self.assertTrue(argv[argv.index("--prompt") + 1].startswith("打断：用户改了要求"))
        self.assertIn("验收改成选免费模型就不显示按钮", Path(notes[0]).read_text(encoding="utf-8"))

    def test_report_collapses_duplicate_cache_records_and_keeps_notes_ref_on_retry(self):
        notes, draft = self.tmp / "notes.md", self.tmp / "report.md"
        notes.write_text("# task\n", encoding="utf-8")
        draft.write_text("[report] #831 背景：b。\n做了\n要你做的：没有\n给你的：无\n我加的：无\n细节：\n入口自验：已看\n", encoding="utf-8")
        self.write_last({
            str(notes): dict(channel="900", chat="test:100", board=[831]),
            str(notes) + "@ws900": dict(file=str(notes), channel="900", chat="test:100", board=[831]),
        })
        r = self.run_tool("ws-up", "--notes", str(notes), "--report", str(draft), key="test:900")
        self.assertEqual(r.returncode, 0, r.stderr)

        # When report check fails with a disambiguated @ws record, the retry hint must keep @ws.
        fake = Path(self.env["CC_BIN"])
        fake.write_text(f"#!{sys.executable}\nimport sys\n"
                        "if sys.argv[1:3] == ['report', 'check']: print('bad draft'); sys.exit(1)\n"
                        "sys.exit(0)\n")
        fake.chmod(0o755)
        r = self.run_tool("ws-up", "--notes", str(notes) + "@ws900", "--report", str(draft), key="test:900")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn(f"--notes {notes}@ws900", r.stderr)

    def test_stale_workspace_ask_and_report_blocked_when_task_moved(self):
        notes, draft = self.tmp / "notes.md", self.tmp / "report.md"
        notes.write_text("# task\n", encoding="utf-8")
        draft.write_text("[report] #840 背景：b。\n做了\n要你做的：没有\n给你的：无\n我加的：无\n细节：\n入口自验：已看\n", encoding="utf-8")
        team = self.setup / "team"
        team.mkdir(exist_ok=True)
        # Task moved to ws901 on the board while ws900 still has a stale entry in ws-handoff-last.json.
        (team / "board.jsonl").write_text(json.dumps(dict(
            id=840, where=str(notes), ws="test:901", chat="test:100")) + "\n")
        self.last.write_text(json.dumps({"tasks": {
            str(notes) + "@ws900@task840": dict(file=str(notes), channel="900", chat="test:100", board=[840]),
            str(notes) + "@ws901@task840": dict(file=str(notes), channel="901", chat="test:100", board=[840]),
        }}, ensure_ascii=False), encoding="utf-8")

        r = self.run_tool("ws-up", "--notes", str(notes), "问题：继续？\n选项与推荐：A 或 B，推荐 A\n自验：无", "--ask", key="test:900")
        self.assertNotEqual(r.returncode, 0)
        self.assertEqual(self.timers(), [])

        # Even if board.jsonl has ws cleared while bridge state shows the task is running in ws901,
        # stale ws900 must not exit/park the task.
        (team / "board.jsonl").write_text(json.dumps(dict(
            id=840, where=str(notes), ws="", ws_was="test:901", paused="12-02 01:00", pause_why="等主角色定",
            chat="test:100")) + "\n")
        (self.tmp / "data").mkdir(parents=True, exist_ok=True)
        (self.tmp / "data" / "team_workspaces.json").write_text(json.dumps({
            "tasks": {"840": {"state": "working", "ws": "test:901"}}
        }), encoding="utf-8")
        r2 = self.run_tool("ws-up", "--notes", str(notes) + "@ws900@task840", "--report", str(draft), key="test:900")
        self.assertNotEqual(r2.returncode, 0)
        self.assertIn("停手", r2.stderr)
        self.assertFalse(any(c[:2] == ["workspace", "exit"] for c in self.timers()))



FAKE_POOL = r"""
import json, sys
st_path, calls = sys.argv[0] + ".json", sys.argv[0] + ".calls"
a = sys.argv[1:]
open(calls, "a").write(json.dumps(a) + "\n")
st = json.load(open(st_path))
def save(): json.dump(st, open(st_path, "w"))
if a[:2] == ["timer", "add"]:
    if st.get("timer_fail"):
        print("bridge down", file=sys.stderr); sys.exit(1)
    print("timer-1"); sys.exit(0)
if a[0] != "workspace":
    sys.exit(1)
if a[1] == "transition":  # board reject / done 先改桥里的状态（board.task_state）
    print(json.dumps({"known": False})); sys.exit(0)
sk = a[a.index("--session-key") + 1]
plat, chat = sk.split(":")[0], sk
ws = {w["id"]: w for w in st["ws"]}
if a[1] == "list":
    print(json.dumps({"parent": chat, "pool": st["ws"]}))
elif a[1] == "claim":
    w = ws[a[-1]]  # 真桥是 Go flag：工作区 id 在旗标后，写在 id 后的旗标会被丢掉
    if w["owner"] not in ("", chat):
        print("claimed by another chat", file=sys.stderr); sys.exit(1)
    w["owner"], w["open"] = chat, w["open"] + 1; save()
elif a[1] == "new":
    n = len(st["ws"]) + 1
    w = {"id": str(n), "name": f"工作区{n}", "owner": "", "open": 0, "parked": 0}
    st["ws"].append(w); save(); print(json.dumps({"workspace": w}))
elif a[1] == "park":
    if st.get("park_fail"):
        print("dial tcp 127.0.0.1:9820: connection refused", file=sys.stderr); sys.exit(1)
    w = ws.get(sk.split(":")[1])
    if not w or not w["owner"] or not w["open"] or ("--chat" in a and a[a.index("--chat") + 1].split(":u")[0] != w["owner"]):
        print("workspace is not owned by any chat channel", file=sys.stderr); sys.exit(1)
    w["open"], w["parked"] = w["open"] - 1, w["parked"] + 1
    if not w["open"]:
        w["owner"] = ""
    save(); print(json.dumps({"freed": not w["open"]}))
"""


class ReviewGateTest(unittest.TestCase):
    """#1223：ws-up 带图先到主角色会话（用户未见），主角色 ws-pass 发给用户；有参考时要附并排图。全在临时 HOME 里跑，桥是假脚本。"""
    run_tool, timers, write_last = WsUpTest.run_tool, WsUpTest.timers, WsUpTest.write_last

    # 参考材料怎么认由本机规则文件定（产品规则里没有 ref_local），这里叠加一份本机同款
    REF_LOCAL = {'id': 'ref_local', 'type': 'ref_local', 'tier': 'fact', '_doc': '#1223 用户 11-08「整个参考信息全给他」：交接里有参考链接，就要有落地到 ~/work/ref/ 的本地图或视频（文件真存在），不让接手方只拿链接。', 'skip_heading_re': '程序', 'link_re': 'https?://(?:[A-Za-z0-9-]+\\.)*(?:x\\.com|twitter\\.com|bilibili\\.com|b23\\.tv|youtube\\.com|youtu\\.be|pixiv\\.net|pximg\\.net)(?:/[^\\s<>()（）「」"\'`，,、；;]*)?|https?://[^\\s<>()（）「」"\'`，,、；;]+?\\.(?:png|jpe?g|webp|gif|avif|mp4|mov|webm|mkv)(?:\\?[^\\s<>()（）「」"\'`，,、；;]*)?(?=$|[\\s<>()（）「」"\'`，,、；;])', 'hint_re': '参考图|参考视频|风格参考|参考片', 'url_re': 'https?://[^\\s<>()（）「」"\'`，,、；;]+', 'local_re': '(?:~|/Users/[^/\\s]+)/work/ref/[^\\s<>()（）「」"\'`，,、；;]+', 'media_re': '\\.(png|jpe?g|webp|gif|avif|mp4|mov|webm|mkv)$', 'msg': "交接里有参考链接（{links}），但没有落地的本地参考图或视频：接手方不一定会打开链接，打开了也可能拿不到。先下载到 ~/work/ref/<活名>/，交接里写完整本地路径（文件要真存在）再交。做法：\n- 图片/视频直链：curl -L -x http://127.0.0.1:7890 -o ~/work/ref/<活名>/ref.png '<链接>'\n- X 帖子：curl -s -x http://127.0.0.1:7890 https://api.fxtwitter.com/<用户名>/status/<帖子号> 取 JSON，tweet.media.photos[].url / tweet.media.videos[].url 是原图、原视频，再用上一行下载\n- B 站/YouTube 视频：yt-dlp --proxy http://127.0.0.1:7890 -o ~/work/ref/<活名>/ref.mp4 '<链接>'\n- 视频要抽帧：ffmpeg -i ref.mp4 -vf fps=1 ~/work/ref/<活名>/frame%d.png，挑能看出画法的帧写进交接\n示例：\n## 参考图\n- https://x.com/a/status/1 → ~/work/ref/crayon-ref/frame2.png", 'missing_msg': '交接里写的本地参考路径不存在：{items}。先下载落地再交（做法同上：curl -x 代理、api.fxtwitter.com 取 X 媒体、视频用 ffmpeg 抽帧）。'}

    def setUp(self):
        WsUpTest.setUp(self)
        rules = self.tmp / "handoff-rules.local.json"
        rules.write_text(json.dumps({"checks": [self.REF_LOCAL]}, ensure_ascii=False), encoding="utf-8")
        self.env["HANDOFF_RULES_LOCAL"] = str(rules)
        self.ref = self.tmp / "work" / "ref" / "t"
        self.ref.mkdir(parents=True)
        (self.ref / "frame.png").write_bytes(b"x")
        self.shot = self.tmp / "shot.png"
        self.shot.write_bytes(b"y")
        self.side = self.tmp / "side.png"
        self.side.write_bytes(b"z")
        self.plain = self.tmp / "plain.md"
        self.plain.write_text("## 用户原话\n- 「改个按钮」\n", encoding="utf-8")
        self.refd = self.tmp / "ref.md"
        self.refd.write_text("## 用户原话\n- 「照这个画」\n## 参考图\n- https://x.com/a/status/1 → ~/work/ref/t/frame.png\n",
                             encoding="utf-8")

    def task(self, notes):
        self.write_last({str(notes): {"channel": "900", "chat": "test:100", "task": "画表盘皮肤", "file": str(notes)}})

    def sends(self):
        return [a for a in self.timers() if a and a[0] == "send" and a[a.index("-s") + 1] == "test:100"]

    def test_image_goes_to_lead_not_user(self):
        self.task(self.refd)
        r = self.run_tool("ws-up", "--image", str(self.shot), "两款皮肤并排", key="test:900")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.sends(), [])  # 没往用户频道发附件
        tm = [a for a in self.timers() if a[:2] == ["timer", "add"]]
        self.assertEqual(len(tm), 1)
        self.assertEqual(tm[0][tm[0].index("-s") + 1], "test:100")
        prompt = tm[0][tm[0].index("--prompt") + 1]
        self.assertTrue(prompt.startswith("【待主角色验收，用户未见】"))
        self.assertIn(str(self.shot), prompt)
        self.assertIn(str(self.ref / "frame.png"), prompt)
        self.assertIn("ws-pass", prompt)
        self.assertIn("ws-forward", prompt)

    def test_direct_removed(self):  # #2137：附件没有直发聊天频道的路
        self.task(self.plain)
        r = self.run_tool("ws-up", "--direct", "--image", str(self.shot), "进度截图", key="test:900")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("--direct 已取消", r.stderr)
        self.assertEqual(self.sends(), [])

    def test_text_only_unchanged(self):
        self.task(self.plain)
        r = self.run_tool("ws-up", "进度一半", key="test:900")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.timers(), [a for a in self.timers() if a and a[0] == "send" and a[a.index("-s") + 1] == "test:900"])

class WsPoolTest(unittest.TestCase):
    """没配 WS_CHANNEL：走桥的共享池（list/claim/new/park），假桥把池子记在 JSON 里。"""

    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp())
        (self.tmp / "setup").mkdir()
        self.fake = self.tmp / "bothouse"
        self.fake.write_text(f"#!{sys.executable}\n" + FAKE_POOL)
        self.fake.chmod(0o755)
        self.env = {"PATH": "/usr/bin:/bin", "HOME": str(self.tmp), "GATE_SETUP_DIR": str(self.tmp / "setup"),
                    "BOARD_DIR": str(self.tmp / "board"), "CC_BIN": str(self.fake), "CC_PROJECT": "lead-proj"}
        self.pool([])

    def pool(self, ws=None):
        f = Path(str(self.fake) + ".json")
        if ws is not None:
            f.write_text(json.dumps({"ws": ws}))
        return {w["name"]: w for w in json.loads(f.read_text())["ws"]}

    def note(self, n):
        p = self.tmp / f"{n}.md"
        p.write_text("# 用户原话\n# 总目标\n# 范围\n改：x\n不改：无\n# 已查过什么\n无（没查过）\n# 进度\n# 相关改动\n冲突：无\n# 规矩\n# 参照实现\n- bridge/contrib/lead/ws-up:1\n", encoding="utf-8")
        return str(p)

    def handoff(self, notes, task, chat="test:100", force=False):
        r = subprocess.run([sys.executable, "-I", str(HERE / "ws-handoff"), notes, task, "--short", ("测" + task)[:10],
                            *(["--force"] if force else [])], capture_output=True, text=True,
                           env={**self.env, "CC_SESSION_KEY": chat})
        self.assertEqual(r.returncode, 0, r.stderr)
        argv = [c for c in map(json.loads, Path(str(self.fake) + ".calls").read_text().splitlines())
                if c[:2] == ["timer", "add"] and "--desc" in c and c[c.index("--desc") + 1].startswith("工作区接手")][-1]
        return argv[argv.index("-s") + 1]

    def board(self, *args):
        r = subprocess.run([str(HERE / "board"), *args], capture_output=True, text=True, env=self.env)
        return r.returncode, r.stdout + r.stderr

    def items(self):
        f = self.tmp / "board" / "board.jsonl"
        return [json.loads(l) for l in f.read_text().splitlines()] if f.exists() else []

    def test_fills_to_busy_then_next(self):  # 方案 9：满 3 件后第 4 件落到下一个，不全进同一个
        self.pool([{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0}])
        got = [self.handoff(self.note(f"n{k}"), f"T{k}") for k in range(5)]
        self.assertEqual(got, ["test:1", "test:1", "test:1", "test:2", "test:2"])
        self.assertNotIn("工作区3", self.pool())
        self.assertEqual([i["ws"] for i in self.items()], got)  # 每块都上板、绑工作区

    def test_same_notes_twice_both_bound(self):  # 方案 10：同一交接文件连交 2 件，带 --force 两条都在
        self.pool([{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0}])
        n = self.note("a")
        self.handoff(n, "A")
        r = subprocess.run([sys.executable, "-I", str(HERE / "ws-handoff"), n, "B", "--short", "测试"],
                           capture_output=True, text=True, env={**self.env, "CC_SESSION_KEY": "test:100"})
        self.assertNotEqual(r.returncode, 0)  # 防重复派：已有进行中的就拒（10-31）
        self.assertIn("--force", r.stderr)
        self.handoff(n, "B", force=True)
        records = json.loads((self.tmp / "setup" / "ws-handoff-last.json").read_text())["tasks"]
        self.assertEqual(len(records), 2)
        self.assertEqual([r["board"] for r in records.values()], [[1], [2]])
        self.assertEqual([r["task"] for r in records.values()], ["A", "B"])
        self.assertEqual([i["what"] for i in self.items()], ["A", "B"])

    def test_three_handoffs_balance_existing_workspaces(self):
        self.pool([{"id": str(i), "name": f"工作区{i}", "owner": "", "open": 0} for i in range(1, 4)])
        got = [self.handoff(self.note(str(i)), str(i)) for i in range(3)]
        self.assertEqual(got, ["test:1", "test:2", "test:3"])
        self.assertEqual([w["open"] for w in self.pool().values()], [1, 1, 1])

    def test_ask_pauses_bound_task_and_reuses_workspace(self):
        self.pool([{"id": "1", "name": "工作区1", "owner": "", "open": 0}])
        note = self.note("question")
        self.handoff(note, "A")
        r = subprocess.run([sys.executable, "-I", str(HERE / "ws-up"), "--notes", note, "问题：Choose A/B\n推荐：A", "--ask"],
                           capture_output=True, text=True, env={**self.env, "CC_SESSION_KEY": "test:1"})
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertTrue(self.items()[0].get("paused"))
        self.assertEqual(self.handoff(self.note("next"), "Next"), "test:1")

    def test_stale_bound_task_pauses_but_future_check_stays(self):
        import time
        self.pool([{"id": str(i), "name": f"工作区{i}", "owner": "", "open": 0} for i in range(1, 3)])
        self.handoff(self.note("old"), "Old")
        self.handoff(self.note("scheduled"), "Scheduled")
        rows = self.items()
        for row in rows:
            row["at"] = time.strftime("%m-%d %H:%M", time.localtime(time.time() - 7200))
            row["progress_at"] = time.time() - 7200
        rows[1]["next_ts"] = time.time() + 3600
        (self.tmp / "board" / "board.jsonl").write_text("".join(json.dumps(r) + "\n" for r in rows))
        self.assertEqual(self.board("refresh")[0], 0)
        self.assertTrue(self.items()[0].get("paused"))
        self.assertFalse(self.items()[1].get("paused"))

    def test_paused_old_workspace_reused(self):  # 方案 11：暂停放回的旧号 + 一个满的：新活落到旧号，不新建
        self.pool([{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0},
                   {"id": "2", "name": "工作区2", "owner": "test:100", "open": 3, "parked": 0}])
        self.assertEqual(self.handoff(self.note("old"), "旧活"), "test:1")
        code, out = self.board("pause", "1", "等用户")
        self.assertEqual(code, 0, out)
        self.assertIn("工作区已放回池子", out)
        self.assertEqual(self.pool()["工作区1"]["owner"], "")
        self.assertEqual(self.handoff(self.note("new"), "新活", chat="test:200"), "test:1")
        self.assertNotIn("工作区3", self.pool())

    def test_pause_keeps_just_handed_task(self):  # 审查第二轮：先交 B，再停旧活，B 照旧占着，别的频道不挑它
        self.pool([{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0}])
        self.handoff(self.note("x"), "旧活 X")
        self.handoff(self.note("b"), "新活 B")
        code, out = self.board("pause", "1")
        self.assertEqual(code, 0, out)
        self.assertNotIn("放回池子", out)
        w = self.pool()["工作区1"]
        self.assertEqual((w["owner"], w["open"]), ("test:100", 1))
        self.assertEqual(self.handoff(self.note("c"), "C", chat="test:200"), "test:2")

    def forward(self, notes, text):
        r = subprocess.run([sys.executable, "-I", str(HERE / "ws-forward"), "--notes", notes, text], capture_output=True,
                           text=True, env={**self.env, "CC_SESSION_KEY": "test:100"})
        self.assertEqual(r.returncode, 0, r.stderr)
        argv = [c for c in map(json.loads, Path(str(self.fake) + ".calls").read_text().splitlines())
                if c[:2] == ["timer", "add"] and "工作区转交" in c][-1]
        return argv[argv.index("--prompt") + 1]

    def test_forward_lands_in_section_and_wakes_with_text(self):  # 10-28 #696：节后有「## 检查点」时转话落进检查点
        notes = self.note("x")
        self.handoff(notes, "X")
        with open(notes, "a", encoding="utf-8") as fh:
            fh.write("\n## 转交结果\n- 15:59 接着做\n\n## 检查点\n- 16:00 跑了一半\n")
        prompt = self.forward(notes, "用户说先别做")
        text = Path(notes).read_text(encoding="utf-8")
        sec = text[text.index("## 转交结果"):text.index("## 检查点")]
        self.assertIn("用户说先别做", sec)
        self.assertLess(sec.index("接着做"), sec.index("用户说先别做"))
        self.assertNotIn("用户说先别做", text[text.index("## 检查点"):])
        self.assertIn("用户原话是准绳，主角色的话只作参考：", prompt)
        self.assertIn("主角色的话（只作参考）：用户说先别做", prompt)
        self.assertNotIn("按这条做", prompt)
        self.assertNotIn("接着推进", prompt)

    def test_forward_wakes_as_delivery_not_status_poll(self):
        """#75：转交通知是一次性投递，不是状态轮询 —— 桥的防循环按 Forward 放行（core/anti_spin.go）。
        不能拿 --handoff 顶替：那条路这一轮以 handoff 身份跑并跳过注入，紧急转交会失效。"""
        notes = self.note("x")
        self.handoff(notes, "X")
        self.forward(notes, "用户说先别做")
        argv = [c for c in map(json.loads, Path(str(self.fake) + ".calls").read_text().splitlines())
                if c[:2] == ["timer", "add"] and "工作区转交" in c][-1]
        self.assertIn("--forward", argv)
        self.assertNotIn("--handoff", argv)
        self.assertEqual(argv[argv.index("--delay") + 1], "1s")
        self.assertEqual(argv[argv.index("-s") + 1], "test:1")  # 还是叫醒原来那个工作区：归属没变

        r = subprocess.run([sys.executable, "-I", str(HERE / "ws-forward"), "--interrupt", "--notes", notes, "验收改成别的"],
                           capture_output=True, text=True, env={**self.env, "CC_SESSION_KEY": "test:100"})
        self.assertEqual(r.returncode, 0, r.stderr)
        argv = [c for c in map(json.loads, Path(str(self.fake) + ".calls").read_text().splitlines())
                if c[:2] == ["timer", "add"] and "工作区转交" in c][-1]
        self.assertIn("--forward", argv)
        self.assertIn("--inject-if-busy", argv)
        self.assertEqual(argv[argv.index("--delay") + 1], "1s")
        self.assertEqual(argv[argv.index("-s") + 1], "test:1")

    def test_forward_after_return_goes_to_free_workspace(self):
        """#1154：交回后原工作区被别的聊天频道领走，再转话不发去旧工作区，改派空着的。"""
        self.pool([{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0}])
        notes = self.note("x")
        self.assertEqual(self.handoff(notes, "X"), "test:1")
        f = self.tmp / "board" / "board.jsonl"
        rows = self.items()
        rows[0].pop("ws", None); rows[0]["returned_at"] = "2026-11-06T09:00:00+00:00"  # 交回待验收：工作区已让出
        f.write_text("".join(json.dumps(r, ensure_ascii=False) + "\n" for r in rows))
        self.pool([{"id": "1", "name": "工作区1", "owner": "test:200", "open": 1, "parked": 0},
                   {"id": "2", "name": "工作区2", "owner": "", "open": 0, "parked": 0}])
        r = subprocess.run([sys.executable, "-I", str(HERE / "ws-forward"), "--notes", notes, "截图发上来"],
                           capture_output=True, text=True, env={**self.env, "CC_SESSION_KEY": "test:100"})
        self.assertEqual(r.returncode, 0, r.stderr)
        timers = [c for c in map(json.loads, Path(str(self.fake) + ".calls").read_text().splitlines()) if c[:2] == ["timer", "add"]]
        self.assertFalse([c for c in timers if c[c.index("-s") + 1] == "test:1" and "工作区转交" in c])
        self.assertEqual(self.items()[0].get("ws"), "test:2")
        self.assertIn("截图发上来", Path(notes).read_text(encoding="utf-8"))
        self.assertEqual(self.items()[0].get("reject_reasons"), ["截图发上来"])  # #1492 L2：打回记上任务板、算返工

    def test_forward_without_board_item_refuses_other_chat_workspace(self):
        """#1155：任务板上查不到这件活、原工作区眼下在做别的聊天频道的活时，不转过去。"""
        self.pool([{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0}])
        a, b = self.note("a"), self.note("b")
        self.assertEqual(self.handoff(a, "A"), "test:1")
        (self.tmp / "board" / "board.jsonl").write_text("")  # A 从任务板上没了
        self.pool([{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0}])
        self.assertEqual(self.handoff(b, "B", chat="test:200"), "test:1")  # 工作区1 改归 test:200
        before = Path(a).read_text(encoding="utf-8")
        r = subprocess.run([sys.executable, "-I", str(HERE / "ws-forward"), "--notes", a, "截图发上来"],
                           capture_output=True, text=True, env={**self.env, "CC_SESSION_KEY": "test:100"})
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("别的聊天频道", r.stderr)
        timers = [c for c in map(json.loads, Path(str(self.fake) + ".calls").read_text().splitlines()) if c[:2] == ["timer", "add"]]
        self.assertFalse([c for c in timers if "工作区转交" in c])
        self.assertEqual(Path(a).read_text(encoding="utf-8"), before)

    def test_new_handoff_skips_workspace_of_other_chat(self):
        """#1155：派新活跳过别的聊天频道占着的工作区，有空的用空的，全占着才新建。"""
        self.pool([{"id": "1", "name": "工作区1", "owner": "test:200", "open": 1, "parked": 0},
                   {"id": "2", "name": "工作区2", "owner": "", "open": 0, "parked": 0}])
        self.assertEqual(self.handoff(self.note("a"), "A"), "test:2")
        self.assertEqual(self.handoff(self.note("b"), "B"), "test:3")  # 1 归别的频道、2 在忙：新建 3

    def test_forward_failure_records_undelivered(self):
        """#75：叫不醒就不算送到 —— timer 失败时交接里要留下「没送到」的事实，退出码非 0。"""
        notes = self.note("x")
        self.handoff(notes, "X")
        f = Path(str(self.fake) + ".json")
        f.write_text(json.dumps({"ws": [{"id": "1", "name": "工作区1", "owner": "test:100", "open": 1, "parked": 0}],
                                 "timer_fail": True}))
        r = subprocess.run([sys.executable, "-I", str(HERE / "ws-forward"), "--notes", notes, "用户说先别做"],
                           capture_output=True, text=True, env={**self.env, "CC_SESSION_KEY": "test:100"})
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("timer add 失败", r.stderr)
        text = Path(notes).read_text(encoding="utf-8")
        self.assertIn("用户说先别做", text)
        self.assertIn("没送到工作区", text)

    def test_pause_writes_stop_into_section_and_forward_says_stop(self):
        notes = self.note("x")
        self.handoff(notes, "X")
        with open(notes, "a", encoding="utf-8") as fh:
            fh.write("\n## 转交结果\n- 15:59 接着做\n\n## 检查点\n- 16:00 跑了一半\n")
        code, out = self.board("pause", "1", "用户说先别做")
        self.assertEqual(code, 0, out)
        text = Path(notes).read_text(encoding="utf-8")
        sec = text[text.index("## 转交结果"):text.index("## 检查点")]
        self.assertIn("已暂停（#1）：用户说先别做。停手", sec)
        prompt = self.forward(notes, "再说一遍：别跑评测")
        self.assertIn("已暂停（#1）：停手，不要再起后台命令", prompt)
        self.assertIn("原文：主角色的话（只作参考）：再说一遍：别跑评测", prompt)  # 停手那句是程序写的照旧；主角色转的话标参考（#1956）

    def test_forward_creates_section_when_missing(self):
        notes = self.note("y")
        self.handoff(notes, "Y")
        self.forward(notes, "第一条")
        self.assertTrue(Path(notes).read_text(encoding="utf-8").endswith("\n## 转交结果\n- " + Path(notes).read_text(encoding="utf-8").rsplit("- ", 1)[1]))
        self.assertIn("第一条", Path(notes).read_text(encoding="utf-8").split("## 转交结果")[1])

    def test_manual_item_in_workspace_does_not_park(self):  # 没绑工作区的条目（工作区里手动 add 的）暂停不动桥
        self.pool([{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0}])
        self.handoff(self.note("x"), "X")
        r = subprocess.run([str(HERE / "board"), "add", "顺手的事", "-", "s", "工作区1主角色", "--short", "测试"], capture_output=True,
                           text=True, env={**self.env, "CC_SESSION_KEY": "test:1"})
        self.assertEqual(r.returncode, 0, r.stderr)
        self.board("pause", "2")
        self.assertEqual(self.pool()["工作区1"]["open"], 1)

    def test_who_moved_out_parks(self):  # 「谁」改走（如改成待接手）：它那件交接放回
        self.pool([{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0}])
        self.handoff(self.note("x"), "X")
        code, out = self.board("update", "1", "等人接", "-", "待接手")
        self.assertEqual(code, 0, out)
        self.assertEqual(self.pool()["工作区1"]["owner"], "")
        self.assertNotIn("ws", self.items()[0])

    def test_migrates_unbound_once(self):  # 升级前没绑编号的旧交接：名下没有在做条目的工作区放回，有的不动；只迁一次
        self.pool([{"id": "1", "name": "工作区1", "owner": "test:100", "open": 2, "parked": 0},
                   {"id": "2", "name": "工作区2", "owner": "test:100", "open": 1, "parked": 0},
                   {"id": "3", "name": "工作区3", "owner": "test:100", "open": 3, "parked": 0}])
        r = subprocess.run([str(HERE / "board"), "add", "还在做", "-", "s", "工作区2主角色", "--short", "测试"], capture_output=True,
                           text=True, env={**self.env, "CC_SESSION_KEY": "test:2"})
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.handoff(self.note("a"), "A"), "test:1")
        p = self.pool()
        self.assertEqual((p["工作区1"]["open"], p["工作区1"]["parked"]), (1, 2))
        self.assertEqual(p["工作区2"]["open"], 1)
        self.assertEqual(p["工作区3"]["open"], 0)  # 只剩旧交接、板上没在做的：放回
        p3 = {**p["工作区3"], "owner": "test:100", "open": 3}
        self.pool([p["工作区1"], p["工作区2"], p3])
        self.handoff(self.note("b"), "B")
        self.assertEqual(self.pool()["工作区3"]["open"], 3)  # 迁过一次就不再迁
    def test_migration_keeps_working_workspaces(self):  # 审查 pr261-code.md 第 3 条：在做的工作区一个都不放
        self.pool([{"id": "1", "name": "工作区1", "owner": "test:100", "open": 1, "parked": 0},
                   {"id": "2", "name": "工作区2", "owner": "test:100", "open": 1, "parked": 0},
                   {"id": "3", "name": "工作区3", "owner": "test:100", "open": 1, "parked": 0},
                   {"id": "4", "name": "工作区4", "owner": "test:300", "open": 1, "parked": 0}])
        # 工作区1 只剩一条 later 回查条目（等 CI，带 next）
        r = subprocess.run([str(HERE / "board"), "add", "等 CI", "-", "s", "工作区1主角色", "--short", "测试", "--next", "23:59"],
                           capture_output=True, text=True, env={**self.env, "CC_SESSION_KEY": "test:1", "BOARD_LATER": "1"})
        self.assertEqual(r.returncode, 0, r.stderr)
        # 工作区2：聊天频道 add 的条目（条目频道是聊天频道），工作区只把「谁」改成「工作区2…」
        r = subprocess.run([str(HERE / "board"), "add", "旧活", "-", "s", "橘", "--short", "测试"], capture_output=True, text=True,
                           env={**self.env, "CC_SESSION_KEY": "test:100"})
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.board("update", "2", "做着", "-", "工作区2橘")[0], 0)
        self.handoff(self.note("a"), "A")
        p = self.pool()
        self.assertEqual((p["工作区1"]["open"], p["工作区1"]["owner"]), (1, "test:100"))
        self.assertEqual((p["工作区2"]["open"], p["工作区2"]["owner"]), (1, "test:100"))
        self.assertEqual(p["工作区3"]["open"], 1)  # 只剩旧交接、板上没在做的：放回后被 A 领走
        self.assertEqual(p["工作区3"]["parked"], 1)
        self.assertEqual((p["工作区4"]["open"], p["工作区4"]["owner"]), (1, "test:300"))  # 别的聊天频道的不碰

class HandoffAlignTest(WsPoolTest):
    """#597 G25：产品 ws-handoff 对齐本机：claim 带任务简称、叫醒插进正在跑的那一轮且算交接轮（开进度卡）、
    开工提示带任务板编号和 ws-up、叫醒失败撤掉刚登记的交接和任务板。"""

    def calls(self):
        return [json.loads(l) for l in Path(str(self.fake) + ".calls").read_text().splitlines()]

    def test_claim_title_before_id(self):
        self.pool([{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0}])
        self.handoff(self.note("a"), "改登录页")
        c = [c for c in self.calls() if c[:2] == ["workspace", "claim"]][-1]
        self.assertEqual(c[-1], "1")
        self.assertEqual(c[c.index("--title") + 1], "改登录页")
        self.assertEqual(c[c.index("--session-key") + 1], "test:100")

    def test_timer_queues_and_marks_handoff(self):
        self.pool([{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0}])
        self.handoff(self.note("a"), "改登录页")
        t = [c for c in self.calls() if c[:2] == ["timer", "add"] and "--handoff" in c][-1]  # 后面还挂了兜底的定时
        self.assertNotIn("--inject-if-busy", t)  # 忙时排队、轮到时自己开卡，不插进别的活那一轮
        self.assertIn("--handoff", t)
        # #597 G36：任务写进 --desc，桥拿它当这一轮的任务名（谁在干啥），不把开工提示当任务名
        self.assertEqual(t[t.index("--desc") + 1], "工作区接手：改登录页")
        prompt = t[t.index("--prompt") + 1]
        nid = self.items()[0]["id"]
        self.assertIn(f"#{nid}", prompt)
        self.assertIn("ws-up", prompt)
        self.assertIn("--ask", prompt)
        # #1628：开工提示不再要 board update、开工必搜、五段式说明、单独跑 report check；交回一次调用（草稿走标准输入）
        self.assertNotIn(f"board update {nid}", prompt)
        self.assertNotIn("动手前先自己搜", prompt)
        self.assertNotIn("五段式", prompt)
        self.assertNotIn("report check", prompt)
        self.assertIn("--report - <<'EOF'", prompt)

    def test_success_tells_lead_to_end_turn(self):
        # #597 G31：交出后主角色本轮就收手，不 sleep、不查任务板等工作区；stdout 第一行仍是 timer id
        self.pool([{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0}])
        r = subprocess.run([sys.executable, "-I", str(HERE / "ws-handoff"), self.note("a"), "改登录页", "--short", "改登录页"],
                           capture_output=True, text=True, env={**self.env, "CC_SESSION_KEY": "test:100"})
        self.assertEqual(r.returncode, 0, r.stderr)
        lines = r.stdout.strip().splitlines()
        self.assertGreaterEqual(len(lines), 2)
        self.assertNotIn("本轮", lines[0])
        self.assertIn("已交给工作区1", lines[1])
        self.assertIn("本轮到此结束", lines[1])
        self.assertIn("[report]", lines[1])

    def test_timer_failure_rolls_back(self):
        f = Path(str(self.fake) + ".json")
        f.write_text(json.dumps({"ws": [{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0}],
                                 "timer_fail": True}))
        r = subprocess.run([sys.executable, "-I", str(HERE / "ws-handoff"), self.note("a"), "改登录页", "--short", "改登录页"],
                           capture_output=True, text=True, env={**self.env, "CC_SESSION_KEY": "test:100"})
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("timer add 失败", r.stderr)
        self.assertEqual(self.items(), [])  # 任务板撤掉
        w = self.pool()["工作区1"]
        self.assertEqual((w["open"], w["owner"]), (0, ""))  # 刚 claim 的那件放回
        self.assertFalse((self.tmp / "setup" / "ws-handoff-last.json").exists())

    def test_timer_failure_park_failed_says_not_parked(self):
        # 桥没响应：timer add 和紧跟的 workspace park 都失败，交接还在桥里，不能说撤掉了（审稿 pr410 必须改 2）
        f = Path(str(self.fake) + ".json")
        f.write_text(json.dumps({"ws": [{"id": "1", "name": "工作区1", "owner": "", "open": 0, "parked": 0}],
                                 "timer_fail": True, "park_fail": True}))
        r = subprocess.run([sys.executable, "-I", str(HERE / "ws-handoff"), self.note("a"), "改登录页", "--short", "改登录页"],
                           capture_output=True, text=True, env={**self.env, "CC_SESSION_KEY": "test:100"})
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("timer add 失败", r.stderr)
        self.assertRegex(r.stderr, r"任务板已撤，交接没放回（[^）]*connection refused[^）]*）")
        self.assertIn("桥恢复后跑 workspace park", r.stderr)
        self.assertNotIn("和这件交接", r.stderr)
        self.assertEqual(self.items(), [])  # 任务板照样撤掉
        w = self.pool()["工作区1"]
        self.assertEqual((w["open"], w["owner"]), (1, "test:100"))  # 交接确实还在桥里


class HandoffNotesCheckTest(unittest.TestCase):
    """交接文件要带参照实现（文件:行 或「无（新建）」）；写了多人改同组文件还要底分支。缺了不建定时、不上任务板。"""
    setUp, handoff, timers = WsUpTest.setUp, WsUpTest.handoff, WsUpTest.timers
    BASE = ("# 交接\n## 用户原话\n「x」\n## 总目标\n- z\n## 范围\n- 改：x\n- 不改：y\n"
            "## 已查过什么\n- dsh/collab/tasks.mjs:467 只校验 ref\n## 进度\n| a |\n## 相关改动\n- #1 已合\n冲突：无\n## 规矩\n- y\n")
    GOOD = BASE + "## 参照实现\n- bridge/contrib/lead/ws-up:120（差异：不发卡）\n"

    def check(self, text):
        drv = ("import sys; from importlib.machinery import SourceFileLoader as L; "
               "m = L('ws_handoff', sys.argv[1]).load_module(); r = m.check_notes(sys.stdin.read()); print(r or 'OK')")
        r = subprocess.run([sys.executable, "-I", "-c", drv, str(HERE / "ws-handoff")], input=text,
                           capture_output=True, text=True, env=self.env)
        self.assertEqual(r.returncode, 0, r.stderr)
        return r.stdout.strip()

    def refused(self, text):
        p = self.tmp / "n.md"
        p.write_text(text, encoding="utf-8")
        r = self.handoff(str(p), "任务", key="test:100")
        self.assertNotEqual(r.returncode, 0)
        self.assertEqual(self.timers(), [])  # 没建定时
        self.assertFalse((self.setup / "team" / "board.jsonl").exists())  # 没上任务板
        return r.stderr

    def test_missing_ref_refused(self):
        err = self.refused(self.BASE)
        self.assertIn("缺参照实现：写 文件:行，非代码活写「无（新建）」", err)
        self.assertIn(":120", err)  # 带一行示例
        # 节里只有时间、引用在别的节里，都不算
        self.assertIn("缺参照实现", self.refused(self.BASE + "## 参照实现\n- 还没找，14:30 再说\n## 其他\n- a.py:3\n"))

    def test_ref_passes(self):
        for t in (self.GOOD, self.BASE + "参照实现：bridge/contrib/lead/ws-up:120，差异：不发卡\n",
                  self.BASE + "## 3. 参照实现与差异\n看 `gate/board.py:88`\n",
                  self.BASE + "- 参照实现：无（新建）\n"):
            self.assertEqual(self.check(t), "OK", t)

    def test_multi_editor_needs_base(self):
        self.assertIn("底分支", self.refused(self.GOOD + "## 共改文件\n- agent_hooks.go\n"))
        self.assertIn("底分支", self.check(self.GOOD + "## 多人改\n- x\n底分支：\n"))
        self.assertEqual(self.check(self.GOOD + "## 共改文件\n- agent_hooks.go\n底分支：feat/approvals\n"), "OK")
        self.assertEqual(self.check(self.GOOD + "- 底分支: main\n## 多人改\n"), "OK")
        self.assertEqual(self.check(self.GOOD + "正文提到多人改，但没有这一节\n"), "OK")

    def test_new_sections_required(self):
        for sec in ("总目标", "范围", "相关改动"):
            text = self.GOOD.replace(f"## {sec}\n", "## 其他\n")
            self.assertIn(f"缺小节：{sec}", self.refused(text))

    def test_scope_lines(self):
        sc = "## 范围\n- 改：x\n- 不改：y\n"

        def with_sc(body):
            return self.GOOD.replace(sc, "## 范围\n" + body)
        # 缺改或不改行：拒，带示例；空值、别的节里的不算
        for body, miss in (("", "改：…"), ("- 改：x\n", "不改：…"), ("不改：无\n", "「改：…」"),
                           ("改：\n不改：无\n", "「改：…」"), ("修改：x\n不改：无\n", "「改：…」")):
            self.assertIn(miss, self.check(with_sc(body)), body)
        self.assertIn("「范围」节缺", self.refused(with_sc("")))
        self.assertIn("「范围」节缺", self.check(with_sc("") + "## 其他\n改：x\n不改：无\n"))
        for body in ("改：x\n不改：无\n", "* 改: a、b\n> 不改: c\n", "- 不改：进度表\n- 改：任务卡\n- 改：文案\n"):
            self.assertEqual(self.check(with_sc(body)), "OK", body)

    def test_checked_section_required(self):
        sec = "## 已查过什么\n- dsh/collab/tasks.mjs:467 只校验 ref\n"
        self.assertIn("缺小节：已查过什么", self.refused(self.GOOD.replace(sec, "")))
        self.assertIn("「已查过什么」节要写已查过的 文件:行 或文档路径", self.refused(self.GOOD.replace(sec, "## 已查过什么\n- 都看过了\n")))
        for body in ("- 无（没查过）\n", "- ~/work/codemaps/bothouse-bridge.md「编译与测试」节\n"):
            self.assertEqual(self.check(self.GOOD.replace(sec, "## 已查过什么\n" + body)), "OK", body)

    def test_conflict_line(self):
        rel = "## 相关改动\n- #1 已合\n冲突：无\n"

        def with_rel(body):
            return self.GOOD.replace(rel, "## 相关改动\n- #1 已合\n" + body)
        # 缺冲突行：拒，带示例；正文里的「无冲突」「不冲突」不算
        for body in ("", "和 #1 无冲突\n", "不冲突\n"):
            self.assertIn("缺一行「冲突：无」", self.check(with_rel(body)), body)
        self.assertIn("缺一行「冲突：无」", self.refused(with_rel("")))
        # 冲突没问用户：拒，提示在聊天频道问；不提 ws-up --ask
        err = self.refused(with_rel("冲突：#1 改了同一个函数\n"))
        self.assertIn("先在聊天频道问用户", err)
        self.assertNotIn("--ask", err)
        # 冲突行只认「相关改动」节里的
        self.assertIn("缺一行", self.check(with_rel("") + "## 其他\n冲突：无\n"))
        for body in ("冲突：无\n", "- 冲突: 无。\n", "冲突：无（已对过 #1）\n",
                     "冲突：#1 改了同一个函数（已问用户：先合 #1 再做）\n"):
            self.assertEqual(self.check(with_rel(body)), "OK", body)


if __name__ == "__main__":
    unittest.main()
