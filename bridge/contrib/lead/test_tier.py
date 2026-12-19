"""换人接手长程目标的档位对照（_tier.py，#2839）：目标的头一步不写；换了派活人或执行人的那一步，对照行进开工提示、
任务板目标条目和派活输出；两边一样只写不提示；三种 CLI 报法（有思考档、写在模型名里、没单独设）都不留空。
桥是假脚本，任务板和数据目录都在临时目录里。"""
import datetime, json, subprocess, sys, tempfile, unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import _tier  # noqa: E402

TASK = "## 用户原话\n把出图再提速\n\n## 验收标准\n1. 整批耗时下降\n\n## 停止条件\n交回即可\n"
STATUS = {  # 假桥按 --project 回的 model list：三种 CLI 各一种报法
    "codex-proj": {"agent": "codex", "model": "gpt-sol", "effort": "medium", "efforts": ["low", "medium", "high"]},
    "agy-proj": {"agent": "antigravity", "model": "gemini-hydrogen-xhigh", "effort_in_model": True},
    "cc-proj": {"agent": "claudecode", "model": "claude-opus", "efforts": ["low", "high"]},
}


class TierLineTest(unittest.TestCase):
    def run_handover(self, goal, nid, by, who, steps, snaps):
        saved = []
        text, diff = _tier.on_handover(goal, nid, by, who, "ws:1", steps.get, lambda g, rec, line: saved.append((rec, line)),
                                       lambda p: p, lambda w: None, snap=lambda p, s: dict(snaps[p]))
        return text, diff, saved

    def test_first_step_only_records(self):
        text, diff, saved = self.run_handover({"id": 7, "goal_steps": []}, 1, "a", "a", {},
                                              {"a": {"agent": "codex", "model": "m", "effort": "high", "why": ""}})
        self.assertEqual((text, diff), ("", []))
        self.assertEqual(saved[0][0]["model"], "m")

    def test_same_people_again_is_silent(self):
        goal = {"id": 7, "goal_steps": [1], "goal_tiers": [{"sid": 1, "by": "a", "who": "a", "model": "m", "effort": "high"}]}
        text, diff, _ = self.run_handover(goal, 2, "a", "a", {}, {"a": {"agent": "codex", "model": "other", "effort": "low", "why": ""}})
        self.assertEqual((text, diff), ("", []))

    def test_new_dispatcher_same_tier_writes_line_without_alert(self):
        goal = {"id": 7, "goal_steps": [1], "goal_tiers": [{"sid": 1, "by": "a", "who": "w", "agent": "codex", "model": "m", "effort": "high"}]}
        text, diff, saved = self.run_handover(goal, 2, "b", "w", {}, {"w": {"agent": "codex", "model": "m", "effort": "high", "why": ""}})
        self.assertEqual(diff, [])
        self.assertIn("【接手对照】长程目标 #7", text)
        self.assertTrue(text.endswith("｜一样"))
        self.assertEqual(saved[0][1], text)

    def test_old_step_without_record_uses_current_settings_and_says_so(self):
        steps = {1: {"dispatcher": "a", "executor": "w", "ws_was": "ws:9"}}
        snaps = {"w": {"agent": "antigravity", "model": "g-xhigh", "effort": "", "why": "写在模型名里"},
                 "b": {"agent": "claudecode", "model": "opus", "effort": "", "why": "没单独设，跟 CLI 自己的默认"}}
        text, diff, _ = self.run_handover({"id": 7, "goal_steps": [1]}, 2, "b", "b", steps, snaps)
        self.assertEqual(diff, ["模型", "执行人"])
        self.assertIn("思考档 拿不到（写在模型名里）", text)
        self.assertIn("思考档 拿不到（没单独设，跟 CLI 自己的默认）", text)
        self.assertIn("当时没记，按现在的设置", text)
        self.assertIn("桥不自动改设置", text)

    def test_effort_counts_only_when_both_sides_report_it(self):
        a = {"by": "a", "who": "w", "model": "m", "effort": "low"}
        self.assertEqual(_tier.differs(a, dict(a, effort="high")), ["思考档"])
        self.assertEqual(_tier.differs(a, dict(a, effort="")), [])
        self.assertTrue(_tier.line(7, a, dict(a, effort=""), lambda p: p).endswith("｜模型、执行人一样，思考档比不了（有一边拿不到）"))

    def test_old_step_dispatched_model_wins_over_session_now(self):
        # #2496 真实形状：彩虹猫的上一步 #2772 是 th give --model gemini-4-neon-xhigh 派的，工作区放回后会话换回了别的模型
        steps = {1: {"dispatcher": "c", "who": "工作区8彩虹猫", "ws_was": "ws:8", "model": "gemini-4-neon-xhigh"},
                 2: {"dispatcher": "l", "who": "工作区8龙娘", "ws_was": "ws:8"}}
        snaps = {"c": {"agent": "antigravity", "model": "claude-sonnet-5-5-medium", "effort": "", "why": "写在模型名里"},
                 "l": {"agent": "codex", "model": "gpt-6.2-astra", "effort": "high", "why": ""}}
        text, diff, saved = self.run_handover({"id": 7, "goal_steps": [1]}, 2, "l", "l", steps,
                                              snaps)
        self.assertIn("模型 gemini-4-neon-xhigh（派活指定），思考档 拿不到（写在模型名里），CLI antigravity｜", text)
        self.assertNotIn("claude-sonnet", text)
        self.assertNotIn("当时没记", text)

    def test_current_step_dispatched_model_is_recorded(self):
        steps = {2: {"model": "gpt-6.2-sol", "effort": "xhigh"}}
        goal = {"id": 7, "goal_steps": [1], "goal_tiers": [{"sid": 1, "by": "a", "who": "a", "model": "m", "effort": "high"}]}
        _, _, saved = self.run_handover(goal, 2, "b", "b", steps, {"b": {"agent": "codex", "model": "gpt-6.2-astra", "effort": "high", "why": ""}})
        self.assertEqual((saved[0][0]["model"], saved[0][0]["effort"]), ("gpt-6.2-sol", "xhigh"))

    def test_snapshot_keeps_channel_model_not_task_tier(self):
        # 频道单配 gemini、角色干活档是 claude-sonnet：桥报的 model 就是这一会话实际起的模型，不再换成干活档
        st = {"agent": "antigravity", "model": "gemini-4-hydrogen-xhigh", "effort_in_model": True,
              "auto_chat": "claude-sonnet-5-5-medium", "auto_task": "claude-sonnet-5-5-medium"}
        orig = _tier._bridge.run
        _tier._bridge.run = lambda *a, **k: subprocess.CompletedProcess(a, 0, json.dumps(st), "")
        try:
            got = _tier.snapshot("caihongmao", "discord:ws5")
        finally:
            _tier._bridge.run = orig
        self.assertEqual(got["model"], "gemini-4-hydrogen-xhigh")
        self.assertEqual(got["why"], "写在模型名里")


class ThGoalHandoverTest(unittest.TestCase):
    def setUp(self):
        self.root = root = Path(tempfile.mkdtemp())
        for d in ("setup", "board", "data", "bin"):
            (root / d).mkdir()
        self.calls = root / "calls.jsonl"
        fake = root / "bin" / "cc-connect"
        fake.write_text(f"#!{sys.executable}\nimport json,sys,os\na=sys.argv[1:]\n"
                        f"open({str(self.calls)!r},'a').write(json.dumps({{'argv':a}})+'\\n')\n"
                        f"st={STATUS!r}\n"
                        "if a[:2]==['workspace','list']: print(json.dumps({'parent':'test:100','pool':[{'id':'900','name':'工作区1','open':0}]}))\n"
                        "elif a[:2]==['workspace','check']: print(json.dumps({'allowed':True,'message':'current task verified'}))\n"
                        "elif a[:2]==['model','list']: print(json.dumps(dict(st[a[a.index('--project')+1]], models=[{'Name':'gemini-flash'}])))\n"
                        "elif a[:2]==['model','set']: print(json.dumps({'ok':True}))\n"
                        "else: print('ok')\n")
        fake.chmod(0o755)
        self.env = {"PATH": f"{root / 'bin'}:/usr/bin:/bin", "HOME": str(root), "GATE_SETUP_DIR": str(root / "setup"),
                    "BOARD_DIR": str(root / "board"), "BOTHOUSE_DATA_DIR": str(root / "data"), "CC_DATA_DIR": str(root / "data"),
                    "CC_BIN": str(fake), "CC_SESSION_KEY": "test:100"}

    def th(self, project, *args):
        if args[0] == 'give':
            words = '请优化出图速度，' + args[-1]
            Path(args[args.index('--notes') + 1]).write_text(TASK.replace('把出图再提速', words))
            event = dict(source='bridge', type='message', project=project, session_key='test:100',
                         time=datetime.datetime.now().astimezone().isoformat(), text=words,
                         data={'human': True, 'trigger': 'user'})
            (self.root / 'data' / 'events.jsonl').write_text(json.dumps(event))
        return subprocess.run([sys.executable, "-I", str(HERE / "th"), *args], capture_output=True, text=True,
                              env=dict(self.env, CC_PROJECT=project), cwd=self.root, timeout=30)

    def give(self, project, name, gid):
        p = self.root / f"{name}.md"
        p.write_text(TASK, encoding="utf-8")
        r = self.th(project, "give", "--goal", str(gid), "--notes", str(p), name)
        self.assertEqual(r.returncode, 0, r.stderr)
        prompt = [c["argv"] for c in (json.loads(l) for l in self.calls.read_text(encoding="utf-8").splitlines())
                  if c["argv"][:2] == ["timer", "add"]][-1]
        return r, prompt[prompt.index("--prompt") + 1]

    def goal(self):
        f = self.root / "board" / "board.jsonl"
        return next(i for i in (json.loads(l) for l in f.read_text(encoding="utf-8").splitlines() if l.strip()) if i.get("goal"))

    def test_line_reaches_first_turn_board_and_dispatcher_for_each_cli(self):
        r = self.th("agy-proj", "goal", "长期优化出图速度")
        self.assertEqual(r.returncode, 0, r.stderr)
        gid = self.goal()["id"]
        r, prompt = self.give("agy-proj", "先量基线", gid)
        self.assertNotIn("接手对照", prompt + r.stdout)
        self.assertEqual(self.goal()["goal_tiers"][0]["model"], "gemini-hydrogen-xhigh")

        r, prompt = self.give("codex-proj", "换个调度器试试", gid)
        line = self.goal()["tier_line"]
        self.assertIn(line, prompt)
        self.assertIn(line, r.stdout)
        self.assertIn("和前任不一样的：模型、执行人。", r.stdout)
        self.assertIn("不一样：模型、执行人；思考档比不了（有一边拿不到）。", line)
        self.assertIn("前任：agy-proj派、agy-proj做，模型 gemini-hydrogen-xhigh，思考档 拿不到（写在模型名里），CLI antigravity", line)
        self.assertIn("现任：codex-proj派、codex-proj做，模型 gpt-sol，思考档 medium，CLI codex", line)
        self.assertTrue(prompt.startswith("你是工作区频道里的主角色，从主频道接手一整块大活：换个调度器试试（任务板 #"))
        shown = subprocess.run([sys.executable, "-I", str(HERE.parent / "gate" / "board.py"), "list", "--all"],
                               capture_output=True, text=True, env=dict(self.env, CC_PROJECT="codex-proj"), cwd=self.root, timeout=30)
        self.assertIn(line, shown.stdout)

        r, prompt = self.give("cc-proj", "合并两版", gid)
        line = self.goal()["tier_line"]
        self.assertIn("前任：codex-proj派、codex-proj做，模型 gpt-sol，思考档 medium，CLI codex｜", line)
        self.assertIn("思考档 拿不到（没单独设，跟 CLI 自己的默认），CLI claudecode", line)
        self.assertIn(line, prompt)
        p = self.root / "指定模型.md"
        p.write_text(TASK, encoding="utf-8")
        r = self.th("agy-proj", "give", "--goal", str(gid), "--model", "gemini-flash", "--notes", str(p), "收尾对比两版")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.goal()["goal_tiers"][-1]["model"], "gemini-flash")  # 这件活指定的模型，不是角色默认的
        sets = [c for c in (json.loads(l) for l in self.calls.read_text(encoding="utf-8").splitlines()) if c["argv"][:2] == ["model", "set"]]
        self.assertEqual(len(sets), 1)  # 只有 --model 那一次是派活人自己要切的；对照本身不改任何设置


if __name__ == "__main__":
    unittest.main()
