"""Exercise the real CLI in an isolated HOME; never contact the live bridge."""
import json
import os
import pty
import select
from pathlib import Path
import signal
import subprocess
import sys
import tempfile
import time
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
from _killguard import KillRefused, guarded_kill  # noqa: E402  #2740

HERE = Path(__file__).resolve().parent


class BgrunTest(unittest.TestCase):
    def setUp(self):
        self.home = Path(tempfile.mkdtemp(prefix="bgrun-", dir=os.environ.get("BGRUN_TEST_ROOT")))
        self.calls = self.home / "calls"
        bridge = self.home / "bridge"
        bridge.write_text(f"#!{sys.executable}\nimport json,sys\n"
                          f"with open({str(self.calls)!r}, 'a') as f: print(json.dumps(sys.argv[1:]), file=f)\n")
        bridge.chmod(0o755)
        self.env = {"PATH": "/usr/bin:/bin", "HOME": str(self.home),
                    "CC_BIN": str(bridge), "CC_PROJECT": "isolated",
                    "CC_SESSION": "test:workspace"}
        self.groups = []

    def tearDown(self):
        # A detached supervisor is the subject of the test; explicitly reclaim it.
        for path in (self.home / ".bothouse/runs").glob("*/pid"):
            self.groups.append(int(path.read_text()))
        for pgid in self.groups:
            try:
                guarded_kill(pgid, signal.SIGKILL, group=True)
            except ProcessLookupError:
                pass
            except KillRefused:
                pass  # a test wrote its own pid as a fake live run: not ours to reclaim

    def run_cli(self, *command):
        return subprocess.run([str(HERE / "bgrun"), "probe", "10", *command],
                              env=self.env, capture_output=True, text=True, timeout=10)

    def run_dir(self):
        runs = list((self.home / ".bothouse/runs").iterdir())
        self.assertEqual(len(runs), 1)
        return runs[0]

    def wait_file(self, path):
        deadline = time.monotonic() + 5
        while time.monotonic() < deadline:
            if path.exists() and path.read_text():
                return path.read_text()
            time.sleep(0.02)
        self.fail(f"missing receipt: {path}")

    def test_survives_launching_process_group_shutdown(self):
        # The launcher shares its process group with the caller, like an agent tool.
        starter = subprocess.Popen(["/bin/sh", "-c",
                                    '"$@"; echo launcher-ready; read ignored',
                                    "launcher", str(HERE / "bgrun"), "probe", "10",
                                    "/bin/sh", "-c", "sleep 0.5; echo survived"],
                                   env=self.env, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                   stderr=subprocess.PIPE, text=True, start_new_session=True)
        self.groups.append(starter.pid)
        try:
            output = starter.stdout.readline()
            self.assertIn("运行号", output)
            self.assertEqual(starter.stdout.readline().strip(), "launcher-ready")
            guarded_kill(starter.pid, signal.SIGTERM, group=True)
            starter.wait(timeout=3)
            run = self.run_dir()
            self.assertEqual(self.wait_file(run / "exit").strip(), "0")
            self.assertEqual((run / "log").read_text().strip(), "survived")
            self.wait_file(self.calls)
            argv = json.loads(self.calls.read_text().splitlines()[0])
            self.assertEqual(argv[:6], ["timer", "add", "-p", "isolated", "-s", "test:workspace"])
            self.assertIn("--inject-if-busy", argv)
            self.assertEqual((run / "session").read_text().strip(), "test:workspace")
        finally:
            if starter.poll() is None:
                guarded_kill(starter.pid, signal.SIGKILL, group=True)
                starter.wait()
            for stream in (starter.stdin, starter.stdout, starter.stderr):
                stream.close()

    def test_records_commit_of_the_tested_code(self):
        # #2408: the run says which commit it tested; a sh -c 'cd <repo> && …' run counts the cd'd repo
        repo = self.home / "repo"
        repo.mkdir()
        git = ["git", "-C", str(repo), "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"]
        subprocess.run(git + ["init", "-q"], check=True)
        (repo / "a").write_text("1\n")
        subprocess.run(git + ["add", "a"], check=True)
        subprocess.run(git + ["commit", "-q", "-m", "one"], check=True)
        head = subprocess.run(git + ["rev-parse", "HEAD"], capture_output=True, text=True).stdout.strip()
        (repo / "a").write_text("2\n")
        result = self.run_cli("sh", "-c", f"cd {repo} && true")
        self.assertEqual(result.returncode, 0, result.stderr)
        state = json.loads((self.run_dir() / "git").read_text())
        self.assertEqual(state, {"dir": str(repo.resolve()), "head": head, "dirty": True})

    def test_no_commit_record_outside_git(self):
        result = subprocess.run([str(HERE / "bgrun"), "probe", "10", "true"], cwd=self.home,
                                env=self.env, capture_output=True, text=True, timeout=10)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertFalse((self.run_dir() / "git").exists())

    def test_immediate_failure_is_not_reported_as_started(self):
        result = self.run_cli("/bin/sh", "-c", "echo intentional-failure >&2; exit 7")
        self.assertNotEqual(result.returncode, 0, result.stdout)
        self.assertNotIn("运行号", result.stdout)
        self.assertIn("intentional-failure", result.stderr)
        self.assertEqual(self.wait_file(self.run_dir() / "exit").strip(), "7")
        self.wait_file(self.calls)

    def test_missing_executable_has_synchronous_error(self):
        result = self.run_cli(str(self.home / "missing-command"))
        self.assertNotEqual(result.returncode, 0, result.stdout)
        self.assertNotIn("运行号", result.stdout)
        self.assertIn("missing-command", result.stderr)
        self.wait_file(self.calls)

    def test_survives_controlling_terminal_close(self):
        pid, master = pty.fork()
        if pid == 0:
            os.execve("/bin/sh", ["sh", "-c", '"$@"; exec sleep 5', "launcher",
                                 str(HERE / "bgrun"), "pty", "10", "/bin/sh", "-c",
                                 "sleep 0.5; echo terminal-closed"], self.env)
        self.groups.append(pid)
        try:
            self.assertTrue(select.select([master], [], [], 5)[0], "no startup response")
            self.assertIn("运行号", os.read(master, 8192).decode())
        finally:
            os.close(master)
            os.waitpid(pid, 0)
        run = self.run_dir()
        self.assertEqual(self.wait_file(run / "exit").strip(), "0")
        self.assertEqual((run / "log").read_text().strip(), "terminal-closed")
        self.wait_file(self.calls)

    def test_uses_bridge_resolved_directory(self):
        self.env["CC_RUNS_DIR"] = str(self.home / "bridge-data/runs")
        result = self.run_cli("/bin/echo", "shared-directory")
        self.assertEqual(result.returncode, 0, result.stderr)
        run = next(Path(self.env["CC_RUNS_DIR"]).iterdir())
        self.assertEqual(self.wait_file(run / "exit").strip(), "0")
        self.wait_file(self.calls)
        self.assertFalse((self.home / ".bothouse/runs").exists())

    def stall_run(self, script, seconds=20):
        self.env["BGRUN_STALL_SECS"] = "1"
        result = subprocess.run([str(HERE / "bgrun"), "stall", str(seconds), "/bin/sh", "-c", script],
                                env=self.env, capture_output=True, text=True, timeout=5)
        self.assertEqual(result.returncode, 0, result.stderr)
        run = self.run_dir()
        deadline = time.monotonic() + seconds + 5
        while time.monotonic() < deadline and not (run / "exit").exists():
            time.sleep(0.1)
        time.sleep(0.3)
        calls = [json.loads(l) for l in self.calls.read_text().splitlines()] if self.calls.exists() else []
        return run, [c for c in calls if "--desc" in c and c[c.index("--desc") + 1].startswith("bgrun 疑似卡住")]

    def test_running_but_silent_wakes_once(self):
        # #2231：进程活着、日志不涨，没人被叫醒；现在叫醒一次，写 stalled 给桥的看门看
        run, stalls = self.stall_run("echo start; sleep 4; echo end")
        self.assertEqual(len(stalls), 1, stalls)
        prompt = stalls[0][stalls[0].index("--prompt") + 1]
        self.assertIn("一点没长", prompt)
        self.assertIn("kill -TERM", prompt)
        self.assertIn("疑似卡住", (run / "log").read_text())

    def test_output_rate_collapse_wakes(self):
        # 12-01 投票：十分钟三千行掉到五十行，日志还在长，也算卡住
        run, stalls = self.stall_run(
            "i=0; while [ $i -lt 30 ]; do printf '%0200d\\n' $i; i=$((i+1)); sleep 0.1; done;"
            " j=0; while [ $j -lt 5 ]; do echo x; j=$((j+1)); sleep 1; done")
        self.assertEqual(len(stalls), 1, stalls)
        self.assertIn("之前最快时", stalls[0][stalls[0].index("--prompt") + 1])

    def test_steady_slow_output_is_not_stalled(self):
        run, stalls = self.stall_run("i=0; while [ $i -lt 10 ]; do echo $i; i=$((i+1)); sleep 0.3; done")
        self.assertEqual(stalls, [])
        self.assertFalse((run / "stalled").exists())

    def test_output_elsewhere_wakes_after_expected_time(self):
        # #2470：12-07 #2449 回放把输出写进别的文件，log 一直空，旧规则「从没长过不算卡」让它挂了一小时没人管。
        # 过了预计用时还一点没出，叫醒负责人看一眼（只叫一次，不杀）。
        run, stalls = self.stall_run("exec >/dev/null 2>&1; sleep 4")
        self.assertEqual(len(stalls), 1, stalls)
        self.assertIn("结果写在别的文件里", stalls[0][stalls[0].index("--prompt") + 1])
        self.assertEqual((run / "exit").read_text().strip(), "0")

    def test_first_check_follows_history(self):
        # #2470：第一次检查按同类命令的历史用时（中位 ×1.5），不是一小时起步；没有历史用 5 分钟
        runs = self.home / ".bothouse/runs"
        for i, secs in enumerate((100, 120, 140)):
            old = runs / f"0101-00000{i}-old-{i}"
            old.mkdir(parents=True)
            (old / "cmd").write_text("go test ./...\n")
            (old / "exit").write_text("0\n")
            os.utime(old / "cmd", (1000, 1000))
            os.utime(old / "exit", (1000 + secs, 1000 + secs))
        result = self.run_cli("/bin/sh", "-c", "cd /tmp && go test ./... >/dev/null 2>&1; true")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("第一次检查在 3.0 分钟后", result.stdout)
        self.assertIn("同类最近 3 次用时中位 2.0 分钟", result.stdout)
        fresh = self.run_cli("/bin/echo", "never-seen")
        self.assertIn("没有同类历史，用默认 5 分钟", fresh.stdout)

    def test_reported_eta_sets_first_check_and_can_change(self):
        # 用户 12-07「让模型按预估时间…不超过30分钟，最短3分钟，设置巡查时间，后续可以改」
        result = self.run_cli("--eta", "8", "/bin/sh", "-c", "sleep 3")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("第一次检查在 8.0 分钟后（你报的预计 8 分钟）", result.stdout)
        run = self.run_dir()
        self.assertEqual((run / "expect").read_text().splitlines()[0], "480")
        changed = subprocess.run([str(HERE / "bgrun"), "eta", run.name, "45"], env=self.env,
                                 capture_output=True, text=True, timeout=10)
        self.assertEqual(changed.returncode, 0, changed.stderr)
        self.assertIn("改在 30.0 分钟后", changed.stdout)
        self.assertEqual((run / "expect").read_text().splitlines()[0], "1800")
        bad = self.run_cli("--eta", "abc", "/bin/echo", "x")
        self.assertEqual(bad.returncode, 2)

    def test_changed_eta_moves_the_running_check(self):
        # 跑着改预计用时：巡查从改的那一刻按新时间算。测试设 1 秒首检，起跑后马上改成 30 秒，4 秒的安静命令不该被叫醒
        self.env["BGRUN_STALL_SECS"] = "1"
        result = subprocess.run([str(HERE / "bgrun"), "stall", "20", "/bin/sh", "-c", "echo a; sleep 4; echo b"],
                                env=self.env, capture_output=True, text=True, timeout=5)
        self.assertEqual(result.returncode, 0, result.stderr)
        run = self.run_dir()
        (run / "expect").write_text("30\n测试改\n")
        deadline = time.monotonic() + 10
        while time.monotonic() < deadline and not (run / "exit").exists():
            time.sleep(0.1)
        time.sleep(0.3)
        calls = [json.loads(l) for l in self.calls.read_text().splitlines()] if self.calls.exists() else []
        self.assertEqual([c for c in calls if "--desc" in c and c[c.index("--desc") + 1].startswith("bgrun 疑似卡住")], [])

    def fail_run(self, script):
        run, _ = self.stall_run(script)
        calls = [json.loads(l) for l in self.calls.read_text().splitlines()] if self.calls.exists() else []
        return run, calls

    def test_mostly_failing_output_wakes_and_records_blocker(self):
        # #2301：12-03 论坛全量刷了一千多行 429，日志照长不算卡，跑到被杀才有人看
        run, calls = self.fail_run(
            "i=0; while [ $i -lt 12 ]; do echo 'ds 失败 HTTP Error 429: Too Many Requests'; i=$((i+1)); done; sleep 3")
        vents = [c for c in calls if c[:1] == ["vent"]]
        wakes = [c for c in calls if "--desc" in c and c[c.index("--desc") + 1].startswith("bgrun 失败过半")]
        self.assertEqual(len(vents), 1, calls)
        self.assertIn("失败行 12/12", vents[0][1])
        self.assertIn("429", vents[0][1])
        self.assertEqual(len(wakes), 1, calls)
        self.assertIn("不要只换参数", wakes[0][wakes[0].index("--prompt") + 1])
        end = [c for c in calls if "--desc" in c and c[c.index("--desc") + 1].startswith("bgrun 结束")]
        self.assertIn("过半，已自动记一条卡点", end[0][end[0].index("--prompt") + 1])
        self.assertTrue((run / "failing").exists())

    def test_unit_test_failures_are_not_blockers(self):
        run, calls = self.fail_run(
            "i=0; while [ $i -lt 12 ]; do echo \"FAIL: test_x$i (test_mod.T.test_x$i)\"; i=$((i+1)); done; sleep 2")
        self.assertEqual([c for c in calls if c[:1] == ["vent"]], [])
        self.assertFalse((run / "failing").exists())
        end = [c for c in calls if "--desc" in c and c[c.index("--desc") + 1].startswith("bgrun 结束")]
        self.assertIn("失败行 0/12", end[0][end[0].index("--prompt") + 1])

    def test_fast_failing_run_records_blocker_at_end(self):
        # 看门还没数到就结束的，结束叫醒时补记卡点
        result = self.run_cli("/bin/sh", "-c", "i=0; while [ $i -lt 10 ]; do echo 'connect: Connection refused'; i=$((i+1)); done; sleep 0.5; exit 1")
        self.assertEqual(result.returncode, 0, result.stderr)
        calls = self.wait_calls(2)
        self.assertEqual(len([c for c in calls if c[:1] == ["vent"]]), 1, calls)
        end = [c for c in calls if "--desc" in c][0]
        self.assertIn("失败行 10/10，过半", end[end.index("--prompt") + 1])

    def test_until_waits_without_waking_then_runs(self):
        gate = self.home / "gate"
        result = subprocess.run([str(HERE / "bgrun"), "probe", "10", "--until", f"test -e {gate}", "echo", "ran"],
                                env={**self.env, "BGRUN_WAIT_POLL": "0.1"}, capture_output=True, text=True, timeout=10)
        self.assertEqual(result.returncode, 0, result.stderr)
        run = self.run_dir()
        time.sleep(0.6)
        self.assertFalse((run / "exit").exists())
        self.assertTrue((run / "waiting").exists())
        self.assertFalse(self.calls.exists())
        gate.write_text("")
        self.assertEqual(self.wait_file(run / "exit").strip(), "0")
        self.assertFalse((run / "waiting").exists())
        self.wait_file(self.calls)
        self.assertIn("ran", (run / "log").read_text())

    def test_script_that_gave_up_waiting_is_started_again(self):
        script = ("if [ -e \"$HOME/turn\" ]; then echo ran; else touch \"$HOME/turn\"; "
                  "sleep 0.3; echo 'ERROR: waited 9s; aborting without stealing NPU'; exit 124; fi")
        result = subprocess.run([str(HERE / "bgrun"), "probe", "10", "/bin/sh", "-c", script],
                                env={**self.env, "BGRUN_WAIT_POLL": "0.1"}, capture_output=True, text=True, timeout=10)
        self.assertEqual(result.returncode, 0, result.stderr)
        run = self.run_dir()
        self.assertEqual(self.wait_file(run / "exit").strip(), "0")
        self.wait_file(self.calls)
        self.assertEqual(len(self.calls.read_text().splitlines()), 1)
        self.assertIn("接着等", (run / "log").read_text())

    def test_timeout_writes_exit_and_wakes(self):
        result = subprocess.run([str(HERE / "bgrun"), "timeout", "1", "/bin/sh", "-c", "sleep 10"],
                                env=self.env, capture_output=True, text=True, timeout=5)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.wait_file(self.run_dir() / "exit").strip(), "142")
        self.wait_file(self.calls)
        self.assertIn("没等到（超时），转查原因", json.dumps([json.loads(l) for l in self.calls.read_text().splitlines()], ensure_ascii=False))

    def test_zero_timeout_retains_unlimited_contract(self):
        result = subprocess.run([str(HERE / "bgrun"), "no-timeout", "0", "/bin/sh", "-c", "sleep 0.2; echo done"],
                                env=self.env, capture_output=True, text=True, timeout=5)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.wait_file(self.run_dir() / "exit").strip(), "0")
        self.wait_file(self.calls)

    def wait_calls(self, n):
        deadline = time.monotonic() + 6
        while time.monotonic() < deadline:
            if self.calls.exists() and len(self.calls.read_text().splitlines()) >= n:
                return [json.loads(l) for l in self.calls.read_text().splitlines()]
            time.sleep(0.05)
        self.fail(f"expected {n} wake calls")

    def test_two_successes_in_one_session_wake_once(self):
        # #1972: the first success waits for the other run of the same session; the last one wakes for both.
        self.assertEqual(self.run_cli("/bin/sh", "-c", "sleep 0.3").returncode, 0)
        self.assertEqual(self.run_cli("/bin/sh", "-c", "sleep 1.5").returncode, 0)
        calls = self.wait_calls(1)
        time.sleep(1.0)
        calls = [json.loads(l) for l in self.calls.read_text().splitlines()]
        self.assertEqual(len(calls), 1)
        prompt = calls[0][calls[0].index("--prompt") + 1]
        self.assertIn("先结束的", prompt)
        self.assertFalse(list((self.home / ".bothouse/runs").glob("*/wake-held")))

    def test_success_with_restart_wake_armed_does_not_wake(self):
        # #2500: safe-restart already armed the post-restart wake, so a clean success is not woken again.
        self.assertEqual(self.run_cli("/bin/sh", "-c", "echo '重启后叫醒已挂上：看线上'").returncode, 0)
        self.assertEqual(self.run_cli("/bin/sh", "-c", "sleep 0.3; echo '重启后叫醒已挂上：看线上'; exit 3").returncode, 0)
        calls = self.wait_calls(1)
        time.sleep(1.0)
        calls = [json.loads(l) for l in self.calls.read_text().splitlines()]
        self.assertEqual(len(calls), 1)
        self.assertIn("退出码 3", calls[0][calls[0].index("--prompt") + 1])

    def test_safe_restart_prints_the_line_bgrun_reads(self):
        # #2500: a #2481 merge dropped this line from safe-restart once and the skip went dead unnoticed.
        self.assertIn('ARMED="重启后叫醒已挂上：', (HERE / "safe-restart").read_text())

    def test_failure_wakes_at_once(self):
        # A non-zero exit is not held even while another run of the session is still going.
        self.assertEqual(self.run_cli("/bin/sh", "-c", "sleep 2").returncode, 0)
        self.assertEqual(self.run_cli("/bin/sh", "-c", "sleep 0.3; exit 4").returncode, 0)
        calls = self.wait_calls(1)
        self.assertIn("退出码 4", calls[0][calls[0].index("--prompt") + 1])
        self.assertEqual(len(self.wait_calls(2)), 2)

    def test_wake_tail_is_capped_but_short_log_is_verbatim(self):
        # 12-08: one 77k-char log line put 111k chars into a running session.
        self.assertEqual(self.run_cli("/bin/sh", "-c", "sleep 0.3; head -c 80000 /dev/zero | tr '\\0' x; echo; echo done; exit 3").returncode, 0)
        prompt = (lambda c: c[0][c[0].index("--prompt") + 1])(self.wait_calls(1))
        self.assertLess(len(prompt), 3500)
        self.assertIn("本行共 80000 字，已截", prompt)
        self.assertIn("/log 末尾", prompt)
        self.assertTrue(prompt.rstrip().count("done") >= 1)

    def test_wake_short_log_text_unchanged(self):
        self.assertEqual(self.run_cli("/bin/sh", "-c", "sleep 0.3; echo one; echo two; exit 3").returncode, 0)
        prompt = (lambda c: c[0][c[0].index("--prompt") + 1])(self.wait_calls(1))
        self.assertIn("末尾：\none\ntwo\n\n", prompt)

    def test_wake_entry_for_other_launchers(self):
        # #1972：本机 zsh 版 bgrun 结束时调 bgrun --wake <运行目录> <退出码>，同样按会话攒着
        root = self.home / ".bothouse/runs"
        live, done = root / "a", root / "b"
        for d in (live, done):
            d.mkdir(parents=True)
            (d / "session").write_text("test:workspace\n")
            (d / "log").write_text("")
        (live / "pid").write_text(f"{os.getpid()}\n")
        (done / "exit").write_text("0\n")
        env = dict(self.env, CC_SESSION_KEY="test:workspace")
        subprocess.run([str(HERE / "bgrun"), "--wake", str(done), "0"], env=env, check=True, timeout=10)
        self.assertTrue((done / "wake-held").exists())
        self.assertFalse(self.calls.exists())
        (live / "exit").write_text("0\n")
        subprocess.run([str(HERE / "bgrun"), "--wake", str(live), "0"], env=env, check=True, timeout=10)
        calls = self.wait_calls(1)
        self.assertIn("先结束的：运行号 b", calls[0][calls[0].index("--prompt") + 1])

    def runs(self):
        return sorted((self.home / ".bothouse/runs").iterdir())

    def test_then_chains_without_waking_between_steps(self):
        result = self.run_cli("--then", "echo two", "--then", "echo three", "/bin/sh", "-c", "echo one")
        self.assertEqual(result.returncode, 0, result.stderr)
        run = self.run_dir()
        self.assertEqual(self.wait_file(run / "exit").strip(), "0")
        log = (run / "log").read_text()
        self.assertLess(log.index("one"), log.index("two"))
        self.assertLess(log.index("two"), log.index("three"))
        self.assertIn("第 3/3 步", log)
        self.assertEqual(len(self.wait_calls(1)), 1)  # one wake for the whole chain

    def test_then_stops_at_first_failure(self):
        self.run_cli("--then", "exit 3", "--then", "echo never", "/bin/sh", "-c", "echo one")
        run = self.run_dir()
        self.assertEqual(self.wait_file(run / "exit").strip(), "3")
        self.assertNotIn("never", (run / "log").read_text())
        self.assertIn("退出码 3", self.wait_calls(1)[0][-1])

    def test_trailing_then_is_refused_not_swallowed(self):
        # #2241 复现：`sh -c '…' --then 'gh pr merge …'` 里 --then 被 sh 当 $0，
        # 合并那步整条没跑、退出码还是 0，被当成成功。这种写法现在当场报错、整条不跑。
        result = self.run_cli("/bin/sh", "-c", "exit 0", "--then", "exit 3")
        self.assertNotEqual(result.returncode, 0, result.stdout)
        self.assertIn("--then 写在命令后面", result.stderr)
        self.assertIn("整条没跑", result.stderr)
        self.assertFalse((self.home / ".bothouse/runs").exists())

    def test_double_dash_keeps_literal_then_for_command(self):
        # 命令自己要用 --then 这个词时用 -- 隔开，别被当成 bgrun 的接续选项。
        result = self.run_cli("--", "/bin/sh", "-c", "printf '%s' \"$*\"", "sh", "--then", "literal")
        self.assertEqual(result.returncode, 0, result.stderr)
        run = self.run_dir()
        self.assertEqual(self.wait_file(run / "exit").strip(), "0")
        self.assertEqual((run / "log").read_text().strip(), "--then literal")
        self.assertFalse((run / "chain.json").exists())

    def test_after_waits_for_another_run(self):
        self.run_cli("/bin/sh", "-c", "sleep 0.5; echo first")
        first = self.run_dir()
        time.sleep(1.1)  # run names are per-second
        self.run_cli("--after", first.name, "/bin/sh", "-c", "echo second")
        second = [r for r in self.runs() if r != first][0]
        self.assertEqual(self.wait_file(second / "exit").strip(), "0")
        self.assertTrue((first / "exit").exists())
        self.assertLess((first / "exit").stat().st_mtime, (second / "exit").stat().st_mtime + 0.01)
        self.assertIn("已成功结束", (second / "log").read_text())

    def test_after_dead_run_without_exit_does_not_run(self):
        dead = self.home / ".bothouse/runs" / "0101-000000-dead-1"
        dead.mkdir(parents=True)
        (dead / "pid").write_text("999999\n")
        self.run_cli("--after", dead.name, "/bin/sh", "-c", "echo never")
        run = [r for r in self.runs() if r != dead][0]
        self.assertEqual(self.wait_file(run / "exit").strip(), "1")
        log = (run / "log").read_text()
        self.assertIn("已死、没写退出码", log)
        self.assertNotIn("never", log)

    def test_after_unknown_run_is_refused(self):
        result = self.run_cli("--after", "nope", "/bin/true")
        self.assertEqual(result.returncode, 2)
        self.assertIn("不存在", result.stderr)

    def test_supervisor_sigterm_writes_exit_and_wakes(self):
        env = dict(self.env, CC_HANDOFF="handoff-42")
        result = subprocess.run([str(HERE / "bgrun"), "probe", "10", "/bin/sh", "-c", "sleep 30"],
                                env=env, capture_output=True, text=True, timeout=10)
        self.assertEqual(result.returncode, 0, result.stderr)
        run = self.run_dir()
        pid = int(self.wait_file(run / "pid"))
        time.sleep(0.3)
        guarded_kill(pid, signal.SIGTERM)
        self.assertEqual(self.wait_file(run / "exit").strip(), "143")
        self.assertIn("退出码 143", self.wait_calls(1)[0][-1])
        self.assertEqual((run / "project").read_text().strip(), "isolated")
        self.assertEqual((run / "handoff").read_text().strip(), "handoff-42")
        self.assertEqual(self.wait_file(run / "wake-sent").strip(), "143")

    def test_failed_wake_does_not_mark_wake_sent_and_stops_when_already_recovered(self):
        bridge = Path(self.env["CC_BIN"])
        bridge.write_text(f"#!{sys.executable}\nimport sys\n"
                          f"with open({str(self.calls)!r}, 'a') as f: print('called', file=f)\n"
                          f"sys.exit(1)\n")
        bridge.chmod(0o755)
        self.run_cli("/bin/sh", "-c", "sleep 0.2")
        run = self.run_dir()
        self.assertEqual(self.wait_file(run / "exit").strip(), "0")
        self.wait_file(self.calls)
        self.assertFalse((run / "wake-sent").exists())
        # Bridge startup recovery writes wake-sent; retry loop must stop without extra calls.
        (run / "wake-sent").write_text("recovered\n")
        deadline = time.monotonic() + 7
        while time.monotonic() < deadline:
            if not (run / "wake").exists():
                time.sleep(0.05)
                continue
            try:
                os.kill(int((run / "pid").read_text().strip()), 0)
                time.sleep(0.05)
            except (ProcessLookupError, OSError, ValueError):
                break
        self.assertLess(len(self.calls.read_text().splitlines()), 3)


if __name__ == "__main__":
    unittest.main()
