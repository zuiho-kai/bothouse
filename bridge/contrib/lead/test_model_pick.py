"""#2075 交活指定模型：_model 核对/下发、ws-forward 换模型、接回照任务板再切、任务板显示。假桥，不碰真桥。"""
import contextlib, io, json, os, stat, sys, tempfile, types, unittest
from pathlib import Path
from unittest.mock import Mock

# 先隔离再导入（审稿 #2076 第 4 条）：_team / board / datadir 一载就按环境解析并缓存数据目录、任务板目录，
# 会话里带着的 CC_DATA_DIR、BOARD_DIR 指着线上。导入任何被测模块前全指到临时目录。
_ISO = tempfile.mkdtemp(prefix="model-pick-")
for _k in ("BOTHOUSE_DATA_DIR", "GATE_SETUP_DIR", "CC_DATA_DIR"):
    os.environ[_k] = _ISO
os.environ["BOARD_DIR"] = os.path.join(_ISO, "team")
os.environ["BOTHOUSE_TEST"] = "1"
os.environ.pop("GATE_TEAM", None)

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(HERE.parent / "gate"))
import _model  # noqa: E402
import test_ws_forward_routing as fr  # noqa: E402
from test_ws_forward_routing import functions  # noqa: E402

LIST = {"agent": "claudecode", "model": "opus", "models": [{"Name": "opus"}, {"Name": "claude-fable-5-2"}],
        "efforts": ["low", "medium", "high"]}


class ModelHelperTest(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.log = Path(self.dir) / "args.jsonl"
        fake = Path(self.dir) / "cc"
        fake.write_text("#!/usr/bin/env python3\nimport json,sys\n"
                        f"open({str(self.log)!r},'a').write(json.dumps(sys.argv[1:])+'\\n')\n"
                        f"print(json.dumps({json.dumps(LIST)!r} and {LIST!r} if sys.argv[2]=='list' else "
                        "{'ok': sys.argv[3]!='bad', 'message': 'no unique model', 'candidates': [{'Name': 'opus'}, {'Name': 'claude-fable-5-2'}]}))\n"
                        "sys.exit(0 if sys.argv[2]=='list' or sys.argv[3]!='bad' else 2)\n")
        fake.chmod(fake.stat().st_mode | stat.S_IEXEC)
        self.env = {"CC_BIN": str(fake), "CC_PROJECT": "cjiang", "CC_SESSION_KEY": "discord:main"}
        self.old = {k: os.environ.get(k) for k in self.env}
        os.environ.update(self.env)

    def tearDown(self):
        for k, v in self.old.items():
            if v is None:
                os.environ.pop(k, None)
            else:
                os.environ[k] = v

    def calls(self):
        return [json.loads(x) for x in self.log.read_text().splitlines()]

    def test_parse(self):
        self.assertEqual(_model.parse(["a.md", "--model", "opus", "task", "--effort", "high"]), (["a.md", "task"], "opus", "high"))
        self.assertEqual(_model.parse(["a.md", "task"]), (["a.md", "task"], None, None))

    def test_check(self):
        self.assertIsNone(_model.check(None, None))
        self.assertIsNone(_model.check("claude-fable-5-2", "high"))
        err = _model.check("fable", None)  # 别名、近似写法不放行，列出可选项
        self.assertIn("opus、claude-fable-5-2", err)
        self.assertIn("可选：low、medium、high", _model.check("opus", "max"))
        self.assertIn("一起写", _model.check(None, "high"))
        self.assertEqual(self.calls()[0][:5], ["model", "list", "--json", "--project", "cjiang"])
        self.assertEqual(self.calls()[0][5:], ["--session-key", "discord:main"])

    def test_apply(self):
        self.assertIsNone(_model.apply("discord:ws3", "opus", "high", "deep"))
        self.assertEqual(self.calls()[-1], ["model", "set", "opus", "--handoff", "--project", "deep",
                                            "--session-key", "discord:ws3", "--json", "--effort", "high"])
        self.assertEqual(_model.apply("discord:ws3", "bad", None), "no unique model；可选：opus、claude-fable-5-2")
        self.assertIsNone(_model.apply("discord:ws3", None, None))  # 没指定：不调桥
        self.assertEqual(len(self.calls()), 2)

    def test_apply_behind_turn(self):
        """#2410：排在正跑的这一轮后面时带 --behind-turn，桥不因工作区还在跑而拒。"""
        self.assertIsNone(_model.apply("discord:ws3", "opus", None, "deep", behind_turn=True))
        self.assertEqual(self.calls()[-1], ["model", "set", "opus", "--handoff", "--project", "deep",
                                            "--session-key", "discord:ws3", "--json", "--behind-turn"])


class ForwardModelTest(unittest.TestCase):
    def setUp(self):
        p = fr.ForwardRecipientTest()  # 借它的假桥和任务板，不重跑它的用例
        p.setUp()
        self.ns, self.board, self.run, self.forward = p.ns, p.board, p.run, p.forward
        self.applied, self.checked = [], []
        self.ns["_model"] = types.SimpleNamespace(
            parse=_model.parse, label=_model.label,
            check=lambda m, e, p=None, sk=None: self.checked.append((m, e, p, sk)) or (None if m in (None, "opus") else f"模型 {m} 不在列表里"),
            apply=lambda ws, m, e, p=None: self.applied.append((ws, m, e, p)) or None)
        self.board.set_model = Mock()

    def test_live_task_switches_before_wake(self):
        timer = self.forward("--model", "opus", "--effort", "high")
        self.assertEqual(self.applied, [("discord:ws3", "opus", "high", "deep")])
        self.board.set_model.assert_called_once_with(362, "opus", "high")
        self.assertIn("timer", timer)

    def test_no_model_keeps_task_model(self):
        self.forward()
        self.assertEqual(self.applied, [])
        self.board.set_model.assert_not_called()

    def test_model_checked_against_recipient_project(self):
        # 跨项目续做（审稿 #2076 第 2 条）：发话方 gge 转给肥鱼（deep）的工作区，按 deep 的列表和工作区会话核，不按 gge
        self.forward("--model", "opus")
        self.assertEqual(self.checked, [("opus", None, "deep", "discord:ws3")])

    def test_effort_without_model_refused_before_lookup(self):
        with self.assertRaises(SystemExit) as cm, contextlib.redirect_stdout(io.StringIO()):
            self.ns["main"](["--effort", "high", "continue"])
        self.assertIn("没转", str(cm.exception))
        self.run.assert_not_called()

    def test_unknown_model_not_forwarded(self):
        with self.assertRaises(SystemExit) as cm, contextlib.redirect_stdout(io.StringIO()):
            self.ns["main"](["--model", "nope", "continue"])
        self.assertIn("不在列表里", str(cm.exception))
        self.run.assert_not_called()


class ResumeModelTest(unittest.TestCase):
    """接回（ws-handoff --resume → start）照任务板记的模型再切，切不成按叫醒失败退回。"""

    def setUp(self):
        self.item = {"id": 961, "what": "交活指定模型", "status": "暂停", "model": "opus", "effort": "high"}
        self.applied = []
        self.apply_err = None
        self.check_err = None
        self.stderr = io.StringIO()
        self.board = types.SimpleNamespace(items=lambda: [self.item], update=Mock(), rebind=Mock(), arm_guard=Mock(),
                                           _park_once=Mock(return_value=True), restore=Mock(return_value=True))
        self.run = Mock(return_value=types.SimpleNamespace(returncode=0, stdout="timer-1", stderr=""))
        import subprocess as sp
        self.ns = functions("ws-handoff", {"start"}, dict(
            board=self.board, held=lambda prev, chat: ("discord:ws5", "工作区5", "discord:main"),
            pick_pool=Mock(), own_workspace=lambda prev, nid: "", _lead_name=lambda p: "C酱", append_skeleton=Mock(), record_last=Mock(),
            timer_cmd=lambda *a: ["cc", "timer", "add"], cc_bin=lambda: "cc", GUARD=None, register_refs=Mock(),
            subprocess=types.SimpleNamespace(run=self.run, CompletedProcess=sp.CompletedProcess),
            sys=types.SimpleNamespace(exit=lambda m: (_ for _ in ()).throw(SystemExit(m)), stderr=self.stderr),
            EXIT_CONFIG=3,
            _model=types.SimpleNamespace(label=_model.label, check=lambda m, e, p=None: self.check_err,
                                         apply=lambda ws, m, e, p=None, behind_turn=False: self.applied.append((ws, m, e, p, behind_turn)) or self.apply_err)))

    def test_resume_reapplies_task_model(self):
        self.ns["start"]("/n.md", "交活指定模型", "discord:main", 961, "cjiang", "答复")
        # #2410：叫醒那一轮排在工作区正跑的这一轮后面，切模型不能因为它还在跑就拒（12-05 23:19 #2407「叫醒失败」）
        self.assertEqual(self.applied, [("discord:ws5", "opus", "high", "cjiang", True)])
        self.run.assert_called_once()

    def test_switch_failure_rolls_back(self):
        # 切不成是配置错：退出码 3，桥到点重试收到就停（#1972）
        self.apply_err = "model list unavailable"
        with self.assertRaises(SystemExit) as cm:
            self.ns["start"]("/n.md", "交活指定模型", "discord:main", 961, "cjiang", "答复")
        self.assertEqual(cm.exception.code, 3)
        self.assertIn("没切成", self.stderr.getvalue())
        self.run.assert_not_called()
        self.board._park_once.assert_called_once()
        self.board.restore.assert_called_once_with(self.item)

    def test_bad_recorded_model_stops_before_claiming(self):
        # #1972：记着的模型不在列表（11-24 的「保持现状」）：接回前同首次交活一样先核，不对就不占工作区、不动板，退出码 3
        self.check_err = "模型 保持现状 不在本项目的模型列表里"
        self.ns["held"] = Mock()
        with self.assertRaises(SystemExit) as cm:
            self.ns["start"]("/n.md", "交活指定模型", "discord:main", 961, "cjiang", "答复")
        self.assertEqual(cm.exception.code, 3)
        self.assertIn("不能用", self.stderr.getvalue())
        self.board.update.assert_not_called()
        self.board.rebind.assert_not_called()
        self.run.assert_not_called()


class HandoffJoinModelTest(unittest.TestCase):
    """审稿 #2076 第二轮：ws-handoff 并进已有任务（可能是别的项目在做）时不按发起方核模型，交给 ws-forward 按接手方核；
    新开的活照旧按本项目核，不对不交。"""

    def setUp(self):
        import re
        fd, self.path = tempfile.mkstemp(suffix=".md")
        os.close(fd)
        self.addCleanup(os.unlink, self.path)
        self.checked, self.joined = [], []
        self.ref = {"id": 362, "who": "工作区3肥鱼"}
        self.live = True
        self.ns = functions("ws-handoff", {"main"}, dict(
            re=re, os=os, sys=sys, GUARD=None, USAGE="usage", SHORT_HOW="",
            board=types.SimpleNamespace(SHORT_RUNES=20, short_problem=lambda s: None, short_of=lambda t: t,
                                        add=Mock(side_effect=AssertionError("must not put a new task on the board"))),
            _handoff_rules=types.SimpleNamespace(load=lambda: {"flags": {}}),
            check_notes=lambda n, t: None, resume_ref=lambda t, n: self.ref, in_progress=lambda x: bool(x) and self.live,
            live_dup=lambda p: None, live_overlap=lambda *a: [],
            _recall=types.SimpleNamespace(start=Mock(side_effect=AssertionError("must not get past the model check"))),
            join=lambda old, path, task, m, e: self.joined.append((old["id"], m, e)) or 0,
            _model=types.SimpleNamespace(parse=_model.parse,
                                         check=lambda m, e, *a: (_model.check(m, e) if not m else
                                                                         self.checked.append((m, e)) or (None if m == "opus" else f"模型 {m} 不在本项目的模型列表里")))))

    def main(self, *args):
        with contextlib.redirect_stderr(io.StringIO()):
            return self.ns["main"]([self.path, "续做", "--short", "续做", *args])

    def test_join_not_checked_against_caller(self):
        # 只在接手方（肥鱼 deep）可用的模型：发起方列表里没有，也照样转给 ws-forward，由它按接手方核
        self.assertEqual(self.main("--model", "deepseek-v5", "--effort", "high"), 0)
        self.assertEqual(self.joined, [(362, "deepseek-v5", "high")])
        self.assertEqual(self.checked, [])

    def test_effort_without_model_refused_before_join(self):
        # 审稿 #2076 第三轮：单写 --effort 不能在并进分支里被悄悄丢掉，分流前就拦下（不查模型列表）
        with self.assertRaises(SystemExit) as cm:
            self.main("--effort", "high")
        self.assertIn("一起写", str(cm.exception))
        self.assertEqual(self.joined, [])

    def test_new_task_checked_against_own_project(self):
        self.live = False
        self.ref = None
        with self.assertRaises(SystemExit) as cm:
            self.main("--model", "deepseek-v5")
        self.assertIn("不在本项目的模型列表里", str(cm.exception))
        self.assertEqual(self.checked, [("deepseek-v5", None)])
        self.assertEqual(self.joined, [])


class IsolationTest(unittest.TestCase):
    def test_model_import_does_not_resolve_data_dir(self):
        import subprocess as sp
        code = "import sys; sys.path.insert(0, sys.argv[1]); import _model; print('_team' in sys.modules)"
        out = sp.run([sys.executable, "-I", "-c", code, str(HERE)], capture_output=True, text=True, env=dict(os.environ))
        self.assertEqual(out.stdout.strip(), "False", out.stderr)

    def test_board_dir_isolated(self):
        import board
        self.assertTrue(str(board.DIR).startswith(_ISO), board.DIR)


class BoardShowsModelTest(unittest.TestCase):
    def test_fmt(self):
        import board
        line = board.fmt({"id": 961, "what": "交活指定模型", "status": "已交接", "who": "工作区5C酱", "at": "11-22 15:00",
                          "model": "gemini-4-neon-high"})
        self.assertIn("｜模型 gemini-4-neon-high", line)
        self.assertNotIn("模型", board.fmt({"id": 1, "what": "x", "at": ""}))


if __name__ == "__main__":
    unittest.main()
