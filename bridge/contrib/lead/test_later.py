"""later：挂在任务板已有条目上记「下次看」，定时挂不上就改回原值。任务板用真的 ../gate/board.py（数据放临时目录），桥用假脚本。"""
import json, os, subprocess, sys, tempfile, time, unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent

class LaterTest(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp())
        self.calls = self.tmp / "calls.jsonl"
        self.cc = self.tmp / "cc"
        self.env = {"PATH": "/usr/bin:/bin", "HOME": str(self.tmp), "GATE_SETUP_DIR": str(self.tmp / "setup"),
                    "BOARD_DIR": str(self.tmp / "board"), "CALLS": str(self.calls),
                    "CC_BIN": str(self.cc), "CC_PROJECT": "p", "CC_SESSION_KEY": "test:1"}
        r = subprocess.run(["sh", str(HERE / "board"), "add", "修登录页", "-", "在做", "码农", "--short", "修登录页"], capture_output=True,
                           text=True, env=self.env)
        self.assertEqual(r.returncode, 0, r.stderr)

    def rows(self):
        return [json.loads(l) for l in (self.tmp / "board" / "board.jsonl").read_text().splitlines()]

    def fake_cc(self, code, error=''):
        self.cc.write_text(f"#!{sys.executable}\nimport json,os,sys\n"
                           f"open(os.environ['CALLS'],'a').write(json.dumps({{'cc': sys.argv[1:]}})+'\\n')\n"
                           f"if '--prompt' in sys.argv and {error!r}:\n"
                           f"    print({error!r},file=sys.stderr)\n    sys.exit(1)\nsys.exit({code})\n")
        self.cc.chmod(0o755)

    def later(self, *args):
        return subprocess.run(["sh", str(HERE / "later"), *args], capture_output=True, text=True, env=self.env)

    def calls_(self):
        return [json.loads(l) for l in self.calls.read_text().splitlines()] if self.calls.exists() else []

    def test_needs_board_id(self):
        self.fake_cc(0)
        for args in (("10m", "事情", "到点做"), ("x", "10m", "做"), ("3", "10m")):
            r = self.later(*args)
            self.assertNotEqual(r.returncode, 0)
            self.assertIn("任务板编号", r.stderr)
        self.assertEqual(self.calls_(), [])

    def test_marks_existing_item(self):
        self.fake_cc(0)
        r = self.later("#1", "10m", "看 CI")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("任务板 #1", r.stdout)
        argv = [c["cc"] for c in self.calls_() if c["cc"][:2] == ["timer", "add"]][0]
        self.assertEqual(argv[:7], ["timer", "add", "-p", "p", "-s", "test:1", "--delay"])
        self.assertEqual(argv[argv.index("--desc") + 1], "到点回来看 #1")
        self.assertIn("看 CI", argv[argv.index("--exec") + 1])  # 到点先由 later-fire 看动静（#2470）
        self.assertIn("--silent", argv)
        rows = self.rows()
        self.assertEqual(len(rows), 1)  # 没新建回看条目
        self.assertRegex(rows[0]["next"], r"^\d\d:\d\d$")
        self.assertEqual((rows[0]["status"], rows[0]["who"]), ("在做", "码农"))  # 只改「下次看」

    def test_unknown_item_no_timer(self):
        self.fake_cc(0)
        r = self.later("9", "10m", "看")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("没有 #9", r.stderr)
        self.assertFalse([c for c in self.calls_() if c["cc"][:2] == ["timer", "add"]])

    def test_timer_fail_restores(self):
        self.fake_cc(0)
        self.assertEqual(self.later("1", "10m", "看 CI").returncode, 0)
        before = {k: self.rows()[0][k] for k in ("next", "next_ts")}
        self.fake_cc(1)
        r = self.later("1", "2h", "再看")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("改回原值", r.stderr)
        self.assertEqual({k: self.rows()[0].get(k) for k in ("next", "next_ts")}, before)

    def test_timer_fail_clears_when_none_before(self):
        self.fake_cc(1)
        self.assertNotEqual(self.later("1", "10m", "看").returncode, 0)
        self.assertNotIn("next", self.rows()[0])

    def test_limit_six_per_day_recorded_on_item(self):
        """同一角色同一件 24 小时最多挂 6 次：次数记在条目上（数据目录不是 ~/.bothouse 也生效），挂失败不占次数。"""
        self.fake_cc(1)
        self.assertNotEqual(self.later("1", "10m", "看").returncode, 0)
        self.assertNotIn("later_at", self.rows()[0])  # 定时没挂上：次数一起改回
        self.fake_cc(0)
        for _ in range(6):
            self.assertEqual(self.later("1", "10m", "看").returncode, 0)
        r = self.later("1", "10m", "看")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("已挂 6 次", r.stderr)
        self.assertEqual(len([c for c in self.calls_() if c["cc"][:2] == ["timer", "add"]]), 7)  # 第 8 次没去挂
        self.env["CC_PROJECT"] = "q"  # 别的角色不受这件的次数影响
        self.assertEqual(self.later("1", "10m", "看").returncode, 0)

    # #2470：到点先看这件活有没有动静，交回了不叫，有事件往后延，没动静才叫
    def fire_cmd(self):
        rows = self.rows()  # 条目本身是一小时前改的
        rows[0]["at"] = time.strftime("%m-%d %H:%M", time.localtime(time.time() - 3600))
        (self.tmp / "board" / "board.jsonl").write_text("".join(json.dumps(r, ensure_ascii=False) + "\n" for r in rows))
        (self.tmp / "board" / "board-events.jsonl").write_text("")  # 建条目那条事件也是一小时前的
        self.fake_cc(0)
        self.assertEqual(self.later("1", "10m", "看 CI").returncode, 0)
        return [c["cc"] for c in self.calls_() if c["cc"][:2] == ["timer", "add"]][-1][-1]

    def fire(self, cmd, shift=0, expected=0):
        # 模拟到点：把起算时刻往前挪 shift 秒，等于过了这么久
        import re
        cmd = re.sub(r" (\d{9,}) ", lambda m: f" {int(m.group(1)) - shift} ", cmd, count=1)
        self.calls.unlink(missing_ok=True)
        r = subprocess.run(["sh", "-c", cmd], capture_output=True, text=True, env=self.env)
        self.assertEqual(r.returncode, expected, r.stderr)
        return r, [c["cc"] for c in self.calls_() if c["cc"][:2] == ["timer", "add"]]

    def test_fire_quiet_wakes_with_original_prompt(self):
        cmd = self.fire_cmd()
        r, adds = self.fire(cmd, shift=600)
        self.assertEqual(r.stdout, "")
        self.assertEqual(len(adds), 1)
        self.assertIn("【later 到点】任务板 #1：看 CI", adds[0][adds[0].index("--prompt") + 1])
        self.assertIn('--silent', adds[0])
        self.assertNotIn('看 CI', adds[0][adds[0].index('--desc') + 1])

    def test_rate_limit_defers_once_and_reports_failure(self):
        cmd = self.fire_cmd()
        self.fake_cc(0, 'Error: anti-spin guard: private details')
        result, adds = self.fire(cmd, shift=600)
        self.assertEqual((result.stdout, result.stderr), ('', ''))
        self.assertEqual(len(adds), 2)
        self.assertEqual(adds[1][adds[1].index('--delay') + 1], '600s')
        self.assertIn('next', self.rows()[0])
        retry = adds[1][adds[1].index('--exec') + 1]
        result, adds = self.fire(retry, expected=75)
        self.assertEqual(len(adds), 1)
        self.assertNotIn('next', self.rows()[0])
        self.assertNotIn('private details', result.stderr)

    def nearby_timer(self, cmd):
        jobs = Path(self.env['GATE_SETUP_DIR']) / 'timers' / 'jobs.json'
        jobs.parent.mkdir(parents=True, exist_ok=True)
        jobs.write_text(json.dumps([{'id': 'second', 'session_key': 'test:1', 'project': 'p',
                                    'scheduled_at': time.strftime('%Y-%m-%dT%H:%M:%S', time.localtime(time.time()+120)),
                                    'exec': cmd}]))

    def test_merge_same_check_once(self):
        cmd = self.fire_cmd()
        self.nearby_timer(cmd)
        _, adds = self.fire(cmd, shift=600)
        self.assertEqual(len(adds), 1)
        self.assertEqual(adds[0][-1].count('看 CI'), 1)
        self.assertEqual(self.calls_()[-1]['cc'], ['timer', 'del', 'second'])

    def test_failed_merge_leaves_other_timer_intact(self):
        cmd = self.fire_cmd()
        self.nearby_timer(cmd.replace('看 CI', '看构建'))
        self.fake_cc(0, 'Error: internal details')
        result, adds = self.fire(cmd, shift=600, expected=1)
        self.assertEqual(len(adds), 1)
        self.assertIn('一起看完', adds[0][-1])
        self.assertFalse(any(call['cc'][:2] == ['timer', 'del'] for call in self.calls_()))
        self.assertIn('Error: internal details', result.stderr)

    def test_postpone_preserves_data_dir_env(self):
        self.env["BOTHOUSE_DATA_DIR"] = str(self.tmp / "data-bh")
        self.env["CC_DATA_DIR"] = str(self.tmp / "data-cc")
        cmd = self.fire_cmd()
        self.assertIn(f"BOTHOUSE_DATA_DIR={self.env['BOTHOUSE_DATA_DIR']}", cmd.replace("'", ""))
        self.assertIn(f"CC_DATA_DIR={self.env['CC_DATA_DIR']}", cmd.replace("'", ""))
        ev = Path(self.env["BOTHOUSE_DATA_DIR"]) / "team_task_events.jsonl"
        ev.parent.mkdir(parents=True, exist_ok=True)
        from datetime import datetime, timedelta
        at = (datetime.now().astimezone() - timedelta(minutes=2)).isoformat()
        ev.write_text(json.dumps({"at": at, "id": 1, "from": "dispatched", "to": "working"}) + "\n")
        _, adds = self.fire(cmd, shift=600)
        reexec = adds[0][adds[0].index("--exec") + 1]
        self.assertIn(f"BOTHOUSE_DATA_DIR={self.env['BOTHOUSE_DATA_DIR']}", reexec.replace("'", ""))
        self.assertIn(f"CC_DATA_DIR={self.env['CC_DATA_DIR']}", reexec.replace("'", ""))

    def test_fire_after_user_pause_does_not_wake(self):
        cmd = self.fire_cmd()
        item = self.rows()[0]
        item['user_paused'] = True
        (self.tmp / 'board' / 'board.jsonl').write_text(json.dumps(item) + '\n')
        _, adds = self.fire(cmd, shift=600)
        self.assertEqual(adds, [])

    def test_fire_after_handback_does_not_wake(self):
        cmd = self.fire_cmd()
        subprocess.run(["sh", str(HERE / "board"), "update", "1", "已交回：做完了"], env=self.env, capture_output=True)
        _, adds = self.fire(cmd, shift=600)
        self.assertEqual(adds, [])
        self.assertNotIn("next", self.rows()[0])  # 「下次看」也撤掉

    def test_fire_after_closed_does_not_wake(self):
        cmd = self.fire_cmd()
        (self.tmp / "board" / "board.jsonl").write_text("")
        _, adds = self.fire(cmd, shift=600)
        self.assertEqual(adds, [])

    def test_fire_after_event_postpones(self):
        cmd = self.fire_cmd()
        ev = Path(self.env["GATE_SETUP_DIR"]) / "team_task_events.jsonl"
        ev.parent.mkdir(parents=True, exist_ok=True)
        from datetime import datetime, timedelta
        at = (datetime.now().astimezone() - timedelta(minutes=2)).isoformat()
        ev.write_text(json.dumps({"at": at, "id": 1, "from": "dispatched", "to": "working"}) + "\n")
        _, adds = self.fire(cmd, shift=600)
        self.assertEqual(len(adds), 1)
        self.assertIn("--exec", adds[0])  # 没叫，改挂
        delay = int(adds[0][adds[0].index("--delay") + 1].rstrip("s"))
        self.assertTrue(400 < delay <= 480, delay)  # 从事件起再等满 10 分钟


if __name__ == "__main__":
    unittest.main()
