"""#2075 交活指定模型：_model 核对/下发、任务板显示。假桥，不碰真桥。"""
import json, os, stat, sys, tempfile, unittest
from pathlib import Path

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
