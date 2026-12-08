"""board add --depends-on / board depends（#2619 前置依赖）：python3 -I test_board_depends.py
桥 core/team_lead_autowake.go wakeDepsReady 读 depends_on；这里只验命令写的字段和拒绝的情况。"""
import json, os, subprocess, sys, tempfile, unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
CHAT = "discord:100"


def run(d, *args):
    # 假桥（不问在跑的桥）和临时数据目录，同 test_board_resume.py
    bridge = Path(d, "no-bridge")
    if not bridge.exists():
        bridge.write_text("#!/bin/sh\nprintf '{}\\n'\n")
        bridge.chmod(0o755)
        Path(d, "setup").mkdir()
    env = {k: v for k, v in os.environ.items()
           if k not in ("CC_SESSION_KEY", "CC_SESSION", "CC_DATA_DIR", "BOTHOUSE_DATA_DIR", "BOARD_PR_REPO")}
    env.update(BOARD_DIR=d, GATE_SETUP_DIR=str(Path(d, "setup")), CC_BIN=str(bridge), CC_SESSION_KEY=CHAT, CC_PROJECT="lead")
    return subprocess.run([sys.executable, "-I", str(HERE / "board.py"), *args], env=env, capture_output=True, text=True)


def row(d, nid):
    for line in Path(d, "board.jsonl").read_text().splitlines():
        it = json.loads(line)
        if it["id"] == nid:
            return it


class Depends(unittest.TestCase):
    def setUp(self):
        self.d = tempfile.mkdtemp()
        for name in ("审计A", "审计B"):
            self.assertEqual(run(self.d, "add", name, "-", "在做", "lead", "--short", name).returncode, 0)

    def test_add_stores_and_lists(self):
        p = run(self.d, "add", "合稿", "-", "待前置", "lead", "--short", "报告合稿", "--depends-on", "2,#1")
        self.assertEqual(p.stdout.strip(), "#3", p.stderr)
        self.assertEqual(row(self.d, 3)["depends_on"], [1, 2])
        self.assertIn("前置 #1、#2", run(self.d, "list").stdout)
        self.assertNotIn("depends_on", row(self.d, 1))  # 不写前置的条目不带这个字段

    def test_refuses_self_cycle_missing(self):
        run(self.d, "add", "合稿", "-", "待前置", "lead", "--short", "报告合稿", "--depends-on", "1,2")
        for args, want in ((("3", "3"), "不能依赖自己"), (("1", "3"), "成环"), (("3", "1,99"), "没有这些编号")):
            p = run(self.d, "depends", *args)
            self.assertNotEqual(p.returncode, 0)
            self.assertIn(want, p.stderr)
        self.assertEqual(row(self.d, 3)["depends_on"], [1, 2])
        self.assertNotEqual(run(self.d, "add", "x", "-", "s", "lead", "--short", "x", "--depends-on", "abc").returncode, 0)

    def test_depends_on_closed_item_and_clear(self):
        self.assertEqual(run(self.d, "done", "1", "0").returncode, 0)
        p = run(self.d, "depends", "2", "1")  # 已收口的也能当前置
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(row(self.d, 2)["depends_on"], [1])
        self.assertEqual(run(self.d, "depends", "2", "none").returncode, 0)
        self.assertNotIn("depends_on", row(self.d, 2))


if __name__ == "__main__":
    unittest.main()
