"""safe-restart 换新：判断新进程用「HUP 前不在 keeper 子进程集合里的 pid」，不比 pid 大小。
12-08 13:34:52 keeper 8431 下有 22252（更早的退休 worker）、92350（旧）、24540（新）：pid 回绕后新的比旧的小，
旧写法（取最大 pid 比较）永远等不到，90 秒后写「没看到新进程」。用假 keeper 和假 pgrep，不碰线上。"""
import os, subprocess, tempfile, time, unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent

FAKE_PGREP = """#!/bin/sh
[ "$1" = "-P" ] && cat "$FAKE_KIDS" 2>/dev/null
exit 0
"""
# 假 keeper：收到 HUP 后多出一个 pid 比旧的小的新子进程
FAKE_KEEPER = """#!/bin/sh
trap 'printf "22252\\n92350\\n24540\\n" > "$FAKE_KIDS"' HUP
while :; do sleep 1; done
"""


class SafeRestartSwapDetectTest(unittest.TestCase):
    def setUp(self):
        self.d = Path(tempfile.mkdtemp())
        (self.d / "bin").mkdir()
        for name, body in (("pgrep", FAKE_PGREP), ("keeper.sh", FAKE_KEEPER)):
            f = self.d / "bin" / name
            f.write_text(body)
            f.chmod(0o755)
        (self.d / "data" / "logs").mkdir(parents=True)
        (self.d / "data" / "run" / "handover").mkdir(parents=True)
        (self.d / "data" / "logs" / "bothouse.log").write_text("start\n")
        self.kids = self.d / "kids"
        self.kids.write_text("22252\n92350\n")
        (self.d / "data" / "run" / "handover" / "22252.json").write_text(
            '{"pid":22252,"since":"2020-01-01T00:00:00Z","busy":[{"project":"p","interactive_key":"discord:9"}]}')
        self.env = {"PATH": "%s:/usr/bin:/bin" % (self.d / "bin"), "HOME": str(self.d), "CC_BIN": "/bin/true",
                    "CC_LAUNCHD_LABEL": "x.test", "CC_DATA_DIR": str(self.d / "data"), "FAKE_KIDS": str(self.kids)}
        self.keeper = subprocess.Popen([str(self.d / "bin" / "keeper.sh")], env=self.env)
        (self.d / "data" / "run" / "keeper.pid").write_text(str(self.keeper.pid))

    def tearDown(self):
        self.keeper.kill()
        self.keeper.wait()

    def test_new_worker_with_smaller_pid_is_seen_and_old_retirees_are_listed(self):
        time.sleep(0.5)  # keeper 先装好 HUP 处理
        r = subprocess.run(["sh", str(HERE / "safe-restart"), "测试", "无"], capture_output=True, text=True, env=self.env)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("22252", r.stdout)
        self.assertIn("discord:9", r.stdout)
        out = self.d / "data" / "logs" / "safe-restart.log"
        end = time.time() + 30
        while time.time() < end and not (out.exists() and "换新完成" in out.read_text()):
            time.sleep(0.5)
        text = out.read_text()
        self.assertIn("换新完成", text)
        self.assertIn("新进程 24540", text)
        self.assertNotIn("没看到新进程", text)
        self.assertIn("更早的退休 worker 还没退", text)


if __name__ == "__main__":
    unittest.main()
