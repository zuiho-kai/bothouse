"""safe-restart：桥不归后台服务管时，重启服务换不掉它（11-21、12-07 两回：记成重启了，线上还是旧程序）。
重启后核实例锁换了进程；没换就让占锁的桥退出、由服务接管；还是没换就记「重启没成功」。"""
import os, subprocess, sys, tempfile, time, unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from _killguard import guarded_kill  # noqa: E402  #2740

HERE = Path(__file__).resolve().parent

# 假桥：`bothouse hold <锁>` 占锁待着（桌面版方式开的桥）；`bothouse daemon restart` 是后台服务：锁被活进程占着就起不来
FAKE = """#!/bin/sh
d=$(dirname "$0")
case "$1 $2" in
  "hold "*) echo $$ > "$2"; trap "exit 0" TERM; while :; do sleep 1; done ;;
  "daemon --help") exit 0 ;;
  "daemon restart")
    echo x >> "$d/restarts"
    [ -f "$d/never" ] && exit 0
    p=$(cat "$d/lock" 2>/dev/null)
    if [ -n "$p" ] && kill -0 "$p" 2>/dev/null; then exit 0; fi
    nohup "$0" hold "$d/lock" >/dev/null 2>&1 &
    echo "bothouse daemon restarted." ;;
  *) exit 1 ;;
esac
"""


class SafeRestartTakeoverTest(unittest.TestCase):
    def setUp(self):
        self.d = Path(tempfile.mkdtemp())
        self.cc = self.d / "bothouse"
        self.cc.write_text(FAKE)
        self.cc.chmod(0o755)
        (self.d / "data" / "logs").mkdir(parents=True)
        self.log = self.d / "data" / "logs" / "bothouse.log"
        self.log.write_text("start\n")
        self.out = self.d / "data" / "logs" / "safe-restart.log"
        self.old = subprocess.Popen([str(self.cc), "hold", str(self.d / "lock")])
        for _ in range(50):
            if (self.d / "lock").exists():
                break
            time.sleep(0.1)

    def tearDown(self):
        for p in {self.old.pid, self.holder()}:
            try:
                guarded_kill(p, 15)
            except (OSError, TypeError):
                pass

    def holder(self):
        try:
            return int((self.d / "lock").read_text().strip())
        except (OSError, ValueError):
            return None

    def run_it(self, wait_for, timeout=90):
        env = {"PATH": "/usr/bin:/bin", "HOME": str(self.d), "CC_BIN": str(self.cc), "CC_DATA_DIR": str(self.d / "data"),
               "CC_INSTANCE_LOCK": str(self.d / "lock")}
        r = subprocess.run(["sh", str(HERE / "safe-restart"), "测试", "无"], capture_output=True, text=True, env=env)
        self.assertEqual(r.returncode, 0, r.stderr)
        with self.log.open("a") as f:
            f.write("turn complete\n")
        end = time.time() + timeout
        while time.time() < end:
            self.old.poll()  # 回收退出的假桥：僵尸进程 kill -0 还算活着
            if self.out.exists() and wait_for in self.out.read_text():
                return self.out.read_text()
            time.sleep(1)
        self.fail("safe-restart.log 里没等到「%s」：%s" % (wait_for, self.out.read_text() if self.out.exists() else ""))

    def test_bridge_outside_the_service_is_stopped_and_the_service_takes_over(self):
        text = self.run_it("重启完成")
        self.assertIn("进程 %d 不归后台服务管" % self.old.pid, text)
        self.assertEqual(self.old.wait(timeout=5), 0)
        new = self.holder()
        self.assertNotEqual(new, self.old.pid)
        os.kill(new, 0)
        self.assertIn("新进程 %d 占上实例锁" % new, text)
        self.assertEqual(len((self.d / "restarts").read_text().split()), 2)

    def test_restart_that_brings_nothing_up_is_logged_as_failed(self):
        (self.d / "never").write_text("")
        text = self.run_it("重启没成功")
        self.assertNotIn("重启完成", text)


if __name__ == "__main__":
    unittest.main()
