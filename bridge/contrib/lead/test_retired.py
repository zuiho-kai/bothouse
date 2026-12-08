"""四个停用的旧命令：各跑一次，非零退出，告诉改用 th 的哪条。"""
import subprocess, sys, unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent


class RetiredTest(unittest.TestCase):
    def test_each_names_its_th_command(self):
        for args, use in ((["ws-handoff", "a.md", "任务"], "th give --notes"), (["ws-handoff", "--resume", "12", "话"], "th again <编号>"),
                          (["ws-up", "--report", "-"], "th back --id"), (["ws-up", "--notes", "a.md", "问题", "--ask"], "th ask --id"),
                          (["ws-forward", "--id", "12", "话"], "th say <编号>"), (["ws-pass", "--id", "12", "--verdict", "x"], "th ok <编号>")):
            r = subprocess.run([sys.executable, "-I", str(HERE / args[0]), *args[1:]], stdin=subprocess.DEVNULL,
                               capture_output=True, text=True, encoding="utf-8", timeout=30)
            self.assertNotEqual(r.returncode, 0, args)
            self.assertIn(f"{args[0]} 已停用，改用 {use}", r.stderr, args)
            self.assertEqual(r.stdout, "", args)


if __name__ == "__main__":
    unittest.main()
