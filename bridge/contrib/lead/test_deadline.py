"""#2470 定时+事件触发的统一规则：第一次检查按历史、按倍数往后延、有事件就延后。"""
import os
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import _deadline as d


class DeadlineTest(unittest.TestCase):
    def test_signature_groups_same_kind(self):
        self.assertEqual(d.signature(["go", "test", "./..."]), "go test")
        self.assertEqual(d.signature(["/bin/sh", "-c", "cd /x && FOO=1 python3 -I /a/replay.py --n 3; echo exit=$?"]),
                         "python3 replay.py")
        self.assertEqual(d.signature(["sh", "-c", "sleep 30; gh pr checks 12 --watch"]), "gh pr")
        self.assertEqual(d.signature(["perl", "-e", "alarm shift; exec @ARGV", "600", "make", "dshbundle"]), "make dshbundle")
        self.assertEqual(d.signature(["timeout", "60", "npm", "test"]), "npm test")

    def test_first_check_is_history_median_with_slack(self):
        self.assertEqual(d.first_check([])[0], 300)  # 没有历史：5 分钟，不是一小时
        self.assertEqual(d.first_check([120, 180, 600])[0], 270)  # 中位 3 分钟 ×1.5

    def test_reported_eta_wins_and_is_held_between_3_and_30_minutes(self):
        # 用户 12-07「让模型按预估时间…不超过30分钟，最短3分钟」
        self.assertEqual(d.first_check([120, 180, 600], 12)[0], 720)  # 报了就用报的，不看历史
        self.assertEqual(d.first_check([], 1)[0], 180)
        self.assertEqual(d.first_check([], 90)[0], 1800)
        self.assertIn("夹到 30 分钟", d.first_check([], 90)[1])
        self.assertEqual(d.first_check([30, 40, 50])[0], 180)  # 没报：历史短也不低于 3 分钟
        self.assertEqual(d.first_check([3000, 4000])[0], 1800)  # 没报：历史长也不超过 30 分钟

    def test_history_reads_same_kind_successes_newest_first(self):
        root = Path(tempfile.mkdtemp(prefix="dl-"))
        for i, (cmd, rc, secs) in enumerate([("go test ./...", "0", 100), ("go test ./x", "1", 5),
                                              ("go build", "0", 7), ("go test ./y", "0", 200)]):
            r = root / f"r{i}"
            r.mkdir()
            (r / "cmd").write_text(cmd + "\n")
            (r / "exit").write_text(rc + "\n")
            os.utime(r / "cmd", (1000 + i, 1000 + i))
            os.utime(r / "exit", (1000 + i + secs, 1000 + i + secs))
            os.utime(r, (1000 + i, 1000 + i))
        self.assertEqual(d.history(root, "go test"), [200, 100])

    def test_backoff_doubles_up_to_cap(self):
        self.assertEqual([d.next_interval(x) for x in (60, 300, 600, 1800)], [120, 600, 600, 1800])

    def test_wait_left_restarts_from_last_event(self):
        # 心跳式：到点前有事件，从事件起再等满；满了（差一分钟以内）才叫
        self.assertEqual(d.wait_left(last_event=1000, delay=600, now=1300), 300)
        self.assertEqual(d.wait_left(last_event=1000, delay=600, now=1550), 0)


if __name__ == "__main__":
    unittest.main()
