"""Deadline regressions on isolated state and model processes; no live wiki."""
import os
from pathlib import Path
import sqlite3
import socket
import shutil
import subprocess
import sys
import tempfile
import time
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))
ROOT = Path(tempfile.mkdtemp(prefix="wiki-deadline-"))
os.environ["WIKI_DIR"] = str(ROOT)
os.environ["WIKI_BRIDGE_CONFIG"] = str(ROOT / "missing.toml")
os.environ["AGENT_SESSIONS_DIR"] = str(ROOT / "sessions")
import ingest as I


class Deadline(unittest.TestCase):
    def nightly_with(self, env, clock, stages, until=None):
        """Run nightly() on a fake clock; each stage records its name and may move the clock. Returns the stages run."""
        import argparse
        import manuals
        from contextlib import ExitStack
        seen = []

        def stage(name):
            def call(*args, **kwargs):
                seen.append(name)
                stages.get(name, lambda: None)()
            return call

        with ExitStack() as stack:
            stack.enter_context(patch.dict(os.environ, env))
            stack.enter_context(patch.object(I, "log"))
            stack.enter_context(patch.object(I.time, "time", side_effect=lambda: clock[0]))
            stack.enter_context(patch.object(I, "NIGHT_BUDGET", 60))
            stack.enter_context(patch.object(I, "WIKI", I.WIKI))
            stack.enter_context(patch.object(I, "state"))
            stack.enter_context(patch.object(I, "run", side_effect=stage("ingest")))
            for name in ("split_pass", "dream", "review", "scold_pass", "restate_pass"):
                stack.enter_context(patch.object(I, name, side_effect=stage(name)))
            stack.enter_context(patch.object(manuals, "role_project", return_value=""))
            stack.enter_context(patch.object(manuals, "WIKI", manuals.WIKI))
            stack.enter_context(patch.object(manuals, "run", side_effect=stage("manuals")))
            I.nightly(argparse.Namespace())
            if until:
                until()
        return seen

    def test_nightly_starts_no_stage_after_its_deadline(self):
        clock = [1000.0]

        def ingest():
            self.assertEqual(float(os.environ["WIKI_STOP_AT"]), 1060.0)
            # the night's deadline is the hard one for every model call inside nightly, owned by nobody's group
            self.assertEqual(float(os.environ["CC_JOB_DEADLINE"]), 1060.0)
            self.assertEqual(os.environ[I.budget.FALLBACK_ENV], os.environ["CC_JOB_DEADLINE"])
            clock[0] = 1061.0

        seen = self.nightly_with(dict(CC_JOB_DEADLINE="", WIKI_STOP_AT=""), clock, {"ingest": ingest},
                                 until=lambda: self.assertEqual(os.environ["CC_JOB_DEADLINE"], ""))
        # #2607: only dream still runs, for the reflection in it; its own batches check the deadline themselves
        self.assertEqual(seen, ["ingest", "dream"])

    def test_reflection_has_no_time_limit(self):
        """#2607 用户「没有限制」: the night's cap, stop_at and fallback window never cut it; a scheduler's own does."""
        with patch.dict(os.environ, {"CC_JOB_DEADLINE": "1", I.budget.FALLBACK_ENV: "1", "WIKI_STOP_AT": "1"}):
            self.assertTrue(I.budget.stopped())
            with I.budget.unlimited() as free:
                self.assertTrue(free)
                self.assertFalse(I.budget.stopped())
                self.assertIsNone(I.round_remaining())
            self.assertTrue(I.budget.stopped())
            self.assertEqual(os.environ["WIKI_STOP_AT"], "1")
        with patch.dict(os.environ, {"CC_JOB_DEADLINE": "1", I.budget.FALLBACK_ENV: ""}), I.budget.unlimited() as free:
            self.assertFalse(free)

    def test_nightly_review_past_deadline_skips_only_restate(self):
        # #2287: the scold count runs right after dream, so a review that eats the night no longer starves it
        clock = [1000.0]
        seen = self.nightly_with(dict(CC_JOB_DEADLINE="", WIKI_STOP_AT=""), clock,
                                 {"review": lambda: clock.__setitem__(0, 1060.0)})
        self.assertEqual(seen, ["ingest", "split_pass", "dream", "scold_pass", "manuals", "review"])

    def test_nightly_all_stages_run_within_deadline(self):
        seen = self.nightly_with(dict(CC_JOB_DEADLINE="", WIKI_STOP_AT=""), [1000.0], {})
        self.assertEqual(seen, ["ingest", "split_pass", "dream", "scold_pass", "manuals", "review", "restate_pass"])

    def test_scold_miss_two_nights_alerts_once(self):
        """#2287: two nights in a row without the scold count written alert once; a written night resets the streak."""
        db = sqlite3.connect(":memory:")
        db.execute("create table alerts(kind text primary key, day text)")
        sent = []
        with patch.object(I, "state", return_value=db), patch.object(I, "scold_home", return_value=True), \
                patch.object(I, "log"), patch.object(I, "DREAM_NOTIFY", "maomao discord:1"), \
                patch.object(I, "REPO", ROOT), patch.object(I, "HOME", ROOT), \
                patch.object(I.subprocess, "run", side_effect=lambda cmd, **kw: sent.append(cmd) or
                             subprocess.CompletedProcess(cmd, 0, "", "")):
            I.scold_watch({"ok": False, "why": "dream 用完了当晚时间，挨骂计数没开跑"})
            self.assertEqual(sent, [])  # one night: only counted
            I.scold_watch({"ok": False, "why": "没跑到挨骂计数这一步"})
            self.assertEqual(len(sent), 1)
            self.assertIn("连续 2 晚", sent[0][-1])
            I.scold_watch({"ok": False, "why": "again"})
            self.assertEqual(len(sent), 1)  # alert() once per kind a day
            I.scold_watch({"ok": True, "why": ""})
            self.assertIsNone(db.execute("select value from meta where key='scold_miss'").fetchone())
            I.scold_watch({"ok": None, "why": "不是本机主 wiki"})  # a sub-wiki night counts nothing
            self.assertIsNone(db.execute("select value from meta where key='scold_miss'").fetchone())

    def test_nightly_records_a_scold_stage_that_never_ran(self):
        """A night that stops before the scold step still counts as a miss (scold_watch gets the reason)."""
        clock = [1000.0]
        got = []
        with patch.object(I, "scold_watch", side_effect=lambda s: got.append(dict(s))):
            seen = self.nightly_with(dict(CC_JOB_DEADLINE="", WIKI_STOP_AT=""), clock,
                                     {"dream": lambda: clock.__setitem__(0, 1060.0)})
        self.assertEqual(seen, ["ingest", "split_pass", "dream"])
        self.assertEqual(got[0]["ok"], False)
        self.assertIn("dream", got[0]["why"])

    def test_nightly_fix_round_timeout_capped_by_deadline(self):
        """A model call inside nightly (the review fix round's codex 3600 s) gets at most what is left of the night."""
        clock = [1000.0]
        timeouts = []

        def fix_round():
            clock[0] = 1050.0
            with patch.object(I.budget.subprocess, "Popen") as popen:
                proc = popen.return_value.__enter__.return_value
                proc.communicate.side_effect = lambda data, timeout: timeouts.append(timeout) or ("", "")
                proc.returncode = 0
                self.assertEqual(I.engine_run(["codex"], timeout=3600, capture_output=True, text=True).returncode, 0)

        self.nightly_with(dict(CC_JOB_DEADLINE="", WIKI_STOP_AT=""), clock, {"review": fix_round})
        self.assertEqual(timeouts, [1060.0 - 1050.0 - I.budget.CLEANUP_TIMEOUT])

    def test_nightly_preserves_earlier_soft_and_scheduler_deadlines(self):
        inside = {}

        def ingest():
            inside.update(deadline=os.environ["CC_JOB_DEADLINE"], fallback=os.environ.get(I.budget.FALLBACK_ENV))

        self.nightly_with(dict(CC_JOB_DEADLINE="1030", WIKI_STOP_AT="1020"), [1000.0], {"ingest": ingest},
                          until=lambda: (self.assertEqual(os.environ["WIKI_STOP_AT"], "1020"),
                                         self.assertEqual(os.environ["CC_JOB_DEADLINE"], "1030")))
        # capped to the earlier soft stop for the night; the scheduler still owns the process group
        self.assertEqual(float(inside["deadline"]), 1020.0)
        self.assertIsNone(inside["fallback"])

    def test_cap_keeps_an_earlier_deadline(self):
        with patch.dict(os.environ, CC_JOB_DEADLINE="1010"):
            os.environ.pop(I.budget.FALLBACK_ENV, None)
            with I.budget.cap(1060):
                self.assertEqual(os.environ["CC_JOB_DEADLINE"], "1010")
                self.assertTrue(I.budget.scheduler_deadline())
            self.assertEqual(os.environ["CC_JOB_DEADLINE"], "1010")

    def test_free_ask_stops_at_deadline(self):
        import forum_rules
        with patch.dict(os.environ, FORUM_THREADS_BASE="http://127.0.0.1:9/v1", FORUM_THREADS_MODEL="dummy-model"), \
                patch("urllib.request.build_opener") as opener:
            with self.assertRaises(TimeoutError):
                forum_rules.free_ask("{}", deadline=time.time() - 1)
            opener.return_value.open.assert_not_called()
            opener.return_value.open.side_effect = TimeoutError("slow pool")
            with patch.object(forum_rules.time if hasattr(forum_rules, "time") else time, "sleep"):
                with self.assertRaises(TimeoutError):
                    forum_rules.free_ask("{}", timeout=600, tries=3, deadline=time.time() + 30)
            waits = [c.kwargs["timeout"] for c in opener.return_value.open.call_args_list]
            self.assertTrue(waits and all(w <= 30 for w in waits), waits)

    def test_ingest_free_ask_uses_the_hard_deadline(self):
        with patch.dict(os.environ, CC_JOB_DEADLINE=str(time.time() + 100), WIKI_STOP_AT=str(time.time() - 1)), \
                patch.object(I.forum_rules, "free_ask", return_value="{}") as ask:
            I.free_ask("p")
        self.assertLessEqual(ask.call_args.kwargs["deadline"], time.time() + 100)
        with patch.dict(os.environ, CC_JOB_DEADLINE="", WIKI_STOP_AT=""), \
                patch.object(I.forum_rules, "free_ask", return_value="{}") as ask:
            I.free_ask("p")
        self.assertIsNone(ask.call_args.kwargs["deadline"])

    def test_real_sub_wiki_entry_yields_then_resumes_other_roles(self):
        root = Path(tempfile.mkdtemp(prefix="entry-", dir=ROOT))
        (root / "llmwiki").mkdir()
        source = Path(__file__).resolve().parent
        shutil.copy2(source.parent / "sub-wiki.py", root / "sub-wiki.py")
        shutil.copy2(source / "budget.py", root / "llmwiki" / "budget.py")
        roles = [root / "first", root / "second"]
        for role in roles:
            (role / "bin").mkdir(parents=True)
            (role / "bin" / "ingest.py").write_text(r'''import os, sys, time
from pathlib import Path
root = Path(os.environ['WIKI_DIR'])
if not (root / 'checkpoint').exists():
    with (root / 'calls').open('a') as f:
        f.write(os.environ.get('CC_JOB_DEADLINE', '') + '\n')
    (root / 'checkpoint').write_text('accepted')
    if os.environ.get('CC_JOB_DEADLINE'):
        sys.path.insert(0, str(root.parent / 'llmwiki'))
        import budget
        time.sleep(max(0, budget.remaining()) + 0.01)
''')
        rows = "\n".join(f"{r.name} {r.name} {r}" for r in roles)
        (root / "export.py").write_text("import sys\nif '--list' in sys.argv: print(" + repr(rows) + ")\n")
        env = dict(os.environ, WIKI_STOP_AT="", CC_JOB_DEADLINE=str(time.time() + 3))
        command = [sys.executable, "-I", str(root / "sub-wiki.py"), "pending"]
        first = subprocess.run(command, env=env, capture_output=True, text=True, timeout=5)
        self.assertEqual(first.returncode, 0, first.stderr)
        self.assertEqual((roles[0] / "checkpoint").read_text(), "accepted")
        self.assertFalse((roles[1] / "checkpoint").exists(), "next role started after budget expired")
        self.assertEqual((roles[0] / "calls").read_text().strip(), env["CC_JOB_DEADLINE"])
        second = subprocess.run(command, env=dict(env, CC_JOB_DEADLINE=""),
                                capture_output=True, text=True, timeout=5)
        self.assertEqual(second.returncode, 0, second.stderr)
        self.assertEqual((roles[1] / "checkpoint").read_text(), "accepted")
        self.assertEqual(len((roles[0] / "calls").read_text().splitlines()), 1)

    def test_soft_stop_does_not_interrupt_a_running_batch_call(self):
        with patch.dict(os.environ, WIKI_STOP_AT=str(time.time() - 1), CC_JOB_DEADLINE=""):
            result = I.engine_run([sys.executable, "-c", "print('accepted')"],
                                  timeout=3, capture_output=True, text=True)
        self.assertEqual(result.returncode, 0)
        self.assertEqual(result.stdout.strip(), "accepted")

    def test_timeout_reclaims_descendants_even_after_model_parent_exits(self):
        helper = ROOT / "model-tree.py"
        helper.write_text('''import json, os, signal, socket, subprocess, sys, time
from pathlib import Path
sys.path.insert(0, sys.argv[1])
import filelock
root = Path(sys.argv[2])
if sys.argv[3] != 'child':
    p = subprocess.Popen([sys.executable, __file__, sys.argv[1], sys.argv[2], 'child'])
    if sys.argv[3] == 'orphan':
        until = time.monotonic() + 3
        while not (root / 'ready.json').exists() and time.monotonic() < until:
            time.sleep(0.01)
        sys.exit(0)
    p.wait()
else:
    signal.signal(signal.SIGTERM, signal.SIG_IGN)
    with (root / 'model.lock').open('a') as lock:
        filelock.lock(lock, False)
        with socket.socket() as s:
            s.bind(('127.0.0.1', 0))
            s.listen()
            (root / 'ready.json').write_text(json.dumps({'port': s.getsockname()[1], 'pid': os.getpid()}))
            until = time.monotonic() + 3
            while time.monotonic() < until:
                with (root / 'writes').open('a') as f:
                    f.write('x')
                time.sleep(0.01)
''')
        import json
        for mode in ("parent", "orphan"):
            with self.subTest(mode=mode):
                root = Path(tempfile.mkdtemp(prefix=mode + "-", dir=ROOT))
                unrelated = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(3)"])
                try:
                    with patch.dict(os.environ, CC_JOB_DEADLINE=str(time.time() + 2.5)):
                        result = I.engine_run([sys.executable, str(helper), str(Path(I.__file__).parent),
                                               str(root), mode], timeout=4, capture_output=True, text=True)
                    self.assertEqual(result.returncode, 124)
                    ready = json.loads((root / "ready.json").read_text())
                    before = (root / "writes").read_bytes()
                    time.sleep(0.05)
                    self.assertEqual((root / "writes").read_bytes(), before, "timed-out child kept writing")
                    with socket.socket() as s:
                        self.assertNotEqual(s.connect_ex(("127.0.0.1", ready["port"])), 0)
                    with (root / "model.lock").open("a") as lock:
                        I.filelock.lock(lock, False)
                    self.assertIsNone(unrelated.poll(), "pre-existing process was killed")
                finally:
                    if unrelated.poll() is None:
                        unrelated.kill()
                    unrelated.wait(timeout=3)

    def test_dsh_shares_the_remaining_budget_and_reaps_its_tree(self):
        """#1562 shape ①: the dsh stream used to run on its own 3600s timer, so the 90-minute window never reached it.
        Its model child and that child's own child must both stop when the deadline cuts the call."""
        root = Path(tempfile.mkdtemp(prefix="dsh-", dir=ROOT))
        beat = root / "beat"
        grandchild_src = repr("import time\nend = time.monotonic() + 15\nwhile time.monotonic() < end: open("
                              + repr(str(root / "grandchild")) + ", 'a').write('x'); time.sleep(0.05)")
        beat_path = repr(str(beat))
        child = f"""import subprocess, sys, time
# the grandchild keeps no pipe of its own (a shared stdout would hide the EOF) and stops by itself at 15s, so a
# run that fails to reap it cannot hang the suite
p = subprocess.Popen([sys.executable, "-c", {grandchild_src}], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
end = time.monotonic() + 15
while time.monotonic() < end:
    open({beat_path}, 'a').write('x')
    time.sleep(0.05)
"""
        started = time.monotonic()
        with patch.dict(os.environ, CC_JOB_DEADLINE=str(time.time() + 2.2), WIKI_STOP_AT=""):
            r = I._dsh_stream([sys.executable, "-c", child], "task", timeout=3600)
        self.assertEqual(r["rc"], 124)
        self.assertLess(time.monotonic() - started, 4, "dsh ran past the job's deadline")
        sizes = [(beat.stat().st_size, (root / "grandchild").stat().st_size)]
        time.sleep(0.4)
        self.assertEqual(sizes[0], (beat.stat().st_size, (root / "grandchild").stat().st_size),
                         "dsh's model child or its grandchild outlived the deadline")

    def test_expired_budget_does_not_start_dsh(self):
        with patch.dict(os.environ, CC_JOB_DEADLINE=str(time.time() - 1), WIKI_STOP_AT=""), \
                patch.object(I.subprocess, "Popen") as popen:
            r = I._dsh_stream(["fake-dsh"], "task", timeout=3600)
        self.assertEqual(r["rc"], 124)
        popen.assert_not_called()

    @unittest.skipIf(os.name == "nt", "the dsh stream uses a POSIX process group")
    def test_dsh_finishes_tree_cleanup_before_return_and_rollback(self):
        """#648: EOF/parent exit must not let candidate saving race timeout cleanup."""
        import json
        import signal
        import threading

        root = Path(tempfile.mkdtemp(prefix="dsh-rollback-", dir=ROOT))
        # The product now freezes a real Git baseline before it invokes a model.
        (root / "README.md").write_text("# Synthetic deadline fixture\n")
        (root / ".gitignore").write_text("*\n!README.md\n")
        subprocess.run(["git", "init", "-q", str(root)], check=True)
        subprocess.run(["git", "add", "README.md"], cwd=root, check=True)
        subprocess.run(["git", "-c", "user.name=Synthetic Fixture", "-c", "user.email=fixture@example.invalid",
                        "commit", "-qm", "synthetic deadline baseline"], cwd=root, check=True)
        subprocess.run(["git", "config", "user.name", "Synthetic Fixture"], cwd=root, check=True)
        subprocess.run(["git", "config", "user.email", "fixture@example.invalid"], cwd=root, check=True)
        helper = root / "model.py"
        helper.write_text('''import os, signal, subprocess, sys, time
from pathlib import Path
sys.path.insert(0, sys.argv[1])
import filelock
root = Path(sys.argv[2])
signal.alarm(15)  # bounded fake model even if the test fails
if sys.argv[3:4] != ['child']:
    sys.stdin.read()
    (root / 'README.md').write_text('# Interrupted synthetic output\\n')
    (root / 'parent.pid').write_text(str(os.getpid()))
    subprocess.Popen([sys.executable, __file__, sys.argv[1], sys.argv[2], 'child'],
                     stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    while not (root / 'ready').exists():
        time.sleep(0.01)
    while True:
        time.sleep(0.01)
else:
    signal.signal(signal.SIGTERM, signal.SIG_IGN)
    with (root / 'model.lock').open('a') as lock:
        filelock.lock(lock, False)
        (root / 'ready').write_text(str(os.getpid()))
        while True:
            with (root / 'writes').open('a') as f:
                f.write('x')
            time.sleep(0.01)
''')
        real_stream, real_killpg, real_timer = I._dsh_stream, os.killpg, threading.Timer
        real_save = I.save_block_candidate
        release_cleanup = threading.Event()
        timers, snapshots, thread_errors = [], {}, []

        def timer(*args, **kw):
            t = real_timer(*args, **kw)
            timers.append(t)
            return t

        def killpg(pid, sig):
            real_killpg(pid, sig)
            if sig == signal.SIGTERM:
                # Pin the reviewer's scheduling window: the parent exits while the timeout thread is paused.
                release_cleanup.wait(0.2)

        def snapshot(where):
            with (root / "model.lock").open("a") as lock:
                try:
                    I.filelock.lock(lock, False)
                    free = True
                except BlockingIOError:
                    free = False
            snapshots[where] = dict(lock_free=free, cleanup_done=not timers[0].is_alive(),
                                    writes=(root / "writes").stat().st_size)

        def stream(*args, **kw):
            result = real_stream(*args, **kw)
            snapshots["rc"] = result["rc"]
            snapshot("stream_return")  # no wait after return before checking the lock
            return result

        def retain(*args):
            snapshot("candidate_save")  # actual _one_pass interrupted-output boundary
            return real_save(*args)

        def run(args):
            self.assertFalse(I._model_pass("timeout-reap", "task", engine="dsh"))

        try:
            with patch.multiple(I, WIKI=root, WORK=root, REPO=root, HOME=root, LOG=root / "ingest.log",
                                USAGE=root / "usage.tsv", LOCK=root / ".ingest.lock", QUEUE=root / "queue",
                                MIRROR_TO=None, pull=lambda: None, prepare=lambda: None, push=lambda: None,
                                sync_work=lambda: None, save_block_candidate=retain, run=run, _dsh_stream=stream), \
                    patch.dict(I.CFG, dsh_cmd=[sys.executable, str(helper), str(Path(I.__file__).parent), str(root)],
                               dsh_patch=""), \
                    patch.object(I, "dsh_env", return_value={"PATH": os.defpath}), \
                    patch.object(threading, "Timer", side_effect=timer), patch.object(os, "killpg", side_effect=killpg), \
                    patch.object(threading, "excepthook", side_effect=lambda args: thread_errors.append(str(args.exc_value))), \
                    patch.object(sys, "argv", [str(Path(I.__file__)), "--pending"]), \
                    patch.object(I, "ROUND_SECONDS", 2), \
                    patch.dict(os.environ, CC_JOB_DEADLINE=str(time.time() + 6), WIKI_STOP_AT="", WIKI_INGEST=""):
                I.main()  # real ingest entry, dsh runner, stream and failed-pass path; no live data/model
                snapshot("ingest_return")
                with (root / ".ingest.lock").open("a") as lock:
                    I.filelock.lock(lock, False)
                snapshots["ingest_lock_free"] = True
            print("DSH return/candidate boundary: " + json.dumps(snapshots, sort_keys=True), flush=True)
            self.assertEqual(thread_errors, [], "timeout callback crashed instead of completing cleanup")
            self.assertEqual(snapshots["rc"], 124)
            for where in ("stream_return", "candidate_save", "ingest_return"):
                self.assertTrue(snapshots[where]["cleanup_done"], where + ": timeout callback still running")
                self.assertTrue(snapshots[where]["lock_free"], where + ": TERM-ignoring grandchild still holds lock")
            self.assertEqual(snapshots["stream_return"]["writes"], snapshots["ingest_return"]["writes"])
        finally:
            release_cleanup.set()
            for t in timers:
                t.join()

    def test_dsh_without_deadline_keeps_its_own_call_timeout(self):
        with patch.dict(os.environ, CC_JOB_DEADLINE="", WIKI_STOP_AT=""):
            r = I._dsh_stream([sys.executable, "-c", "import sys; print('{\"type\": \"final\", \"text\": \"ok\"}')"],
                              "task", timeout=30)
        self.assertEqual(r["rc"], 0)
        self.assertEqual(r["final"], "ok")

    def test_no_deadline_falls_back_to_the_job_window_and_reaches_the_child(self):
        """#1562 shape ②: the installed bridge passes no CC_JOB_DEADLINE, and two role-wiki runs then had no ceiling."""
        root = Path(tempfile.mkdtemp(prefix="fallback-", dir=ROOT))
        (root / "llmwiki").mkdir()
        source = Path(__file__).resolve().parent
        shutil.copy2(source.parent / "sub-wiki.py", root / "sub-wiki.py")
        shutil.copy2(source / "budget.py", root / "llmwiki" / "budget.py")
        role = root / "first"
        (role / "bin").mkdir(parents=True)
        (role / "bin" / "ingest.py").write_text(
            "import os\nopen(os.environ['WIKI_DIR'] + '/deadline', 'w').write(os.environ.get('CC_JOB_DEADLINE', 'missing'))\n")
        rows = f"{role.name} {role.name} {role}"
        (root / "export.py").write_text("import sys\nif '--list' in sys.argv: print(" + repr(rows) + ")\n")
        env = {k: v for k, v in os.environ.items() if k not in ("CC_JOB_DEADLINE", "WIKI_STOP_AT")}
        env["WIKI_BOTS"] = ""
        run = subprocess.run([sys.executable, "-I", str(root / "sub-wiki.py"), "pending"], env=env,
                             capture_output=True, text=True, timeout=10)
        self.assertEqual(run.returncode, 0, run.stderr)
        got = (root / "first" / "deadline").read_text()
        self.assertNotEqual(got, "missing", "no CC_JOB_DEADLINE reached the role ingest")
        self.assertNotEqual(got, "")
        left = float(got) - time.time()
        self.assertGreater(left, I.budget.FALLBACK_WINDOW - 60)
        self.assertLessEqual(left, I.budget.FALLBACK_WINDOW + 1)

    @unittest.skipIf(os.name == "nt", "process groups are POSIX")
    def test_fallback_window_timeout_leaves_unrelated_group_members_alone(self):
        """PR #1594 审查 D: a run with no scheduler deadline (hand-run ingest, pre-#1467 bridge) shares its process group
        with unrelated processes. The fallback window must bound time only; sweeping the group killed them (-9)."""
        child = ROOT / "fallback-child.py"
        child.write_text(
            "import os, sys\nsys.path.insert(0, sys.argv[1])\nimport budget, subprocess\n"
            "budget.window(5)\n"  # minus the 2s cleanup reserve: the sleep gets about 3s, then times out
            "try:\n    budget.run(['sleep', '30'])\nexcept subprocess.TimeoutExpired:\n    sys.exit(124)\n")
        env = {k: v for k, v in os.environ.items() if k not in ("CC_JOB_DEADLINE", "CC_JOB_DEADLINE_FALLBACK")}
        # Same group as this test (no start_new_session), no deadline: the shape of a hand run.
        run = subprocess.Popen([sys.executable, "-I", str(child), str(Path(I.__file__).parent)], env=env)
        time.sleep(1)
        unrelated = subprocess.Popen(["sleep", "20"])
        try:
            self.assertEqual(run.wait(timeout=15), 124)
            time.sleep(0.2)
            self.assertIsNone(unrelated.poll(), f"unrelated process in the same group was killed (rc={unrelated.returncode})")
        finally:
            for p in (run, unrelated):
                if p.poll() is None:
                    p.kill()
                p.wait(timeout=3)

    def test_fallback_marks_its_deadline_so_only_a_scheduler_deadline_sweeps(self):
        env = {k: v for k, v in os.environ.items() if k not in ("CC_JOB_DEADLINE", "CC_JOB_DEADLINE_FALLBACK")}
        with patch.dict(os.environ, env, clear=True):
            I.budget._fallback_end = None
            I.budget.window(5)
            self.assertFalse(I.budget.scheduler_deadline())
            os.environ["CC_JOB_DEADLINE"] = str(time.time() + 60)  # a scheduler that passes its own deadline
            self.assertTrue(I.budget.scheduler_deadline())
        I.budget._fallback_end = None

    def test_fallback_keeps_a_real_deadline_and_an_explicit_unlimited_run(self):
        for deadline in (str(time.time() + 60), ""):
            with patch.dict(os.environ, CC_JOB_DEADLINE=deadline):
                I.budget._fallback_end = None
                self.assertIsNone(I.budget.window(5))
                self.assertEqual(os.environ["CC_JOB_DEADLINE"], deadline)
        I.budget._fallback_end = None

    def test_run_that_ends_at_the_deadline_releases_the_lock(self):
        """A run stopped by the job's window must leave .ingest.lock free for the next hourly job."""
        root = Path(tempfile.mkdtemp(prefix="lock-", dir=ROOT))
        lock = root / "lock"
        real_lock = I.filelock.lock

        def expire(a, engines=None):
            os.environ["CC_JOB_DEADLINE"] = str(time.time() - 1)

        with patch.multiple(I, LOCK=lock, QUEUE=root / "queue", MIRROR_TO=None, pull=lambda: None,
                            prepare=lambda: None, push=lambda: None, run=expire), \
                patch.object(sys, "argv", ["ingest.py", "--pending"]), \
                patch.dict(os.environ, WIKI_STOP_AT="", CC_JOB_DEADLINE=str(time.time() + 5)):
            I.main()
            with open(lock, "w") as f:  # the same call the next job makes: would raise BlockingIOError
                real_lock(f, False)

    def test_expired_budget_does_not_start_model(self):
        with patch.dict(os.environ, CC_JOB_DEADLINE=str(time.time() - 1)), \
                patch.object(I.subprocess, "run") as run, patch.object(I.subprocess, "Popen") as popen:
            result = I.engine_run(["fake-model"], timeout=3600, capture_output=True, text=True)
        self.assertEqual(result.returncode, 124)
        run.assert_not_called()
        popen.assert_not_called()

    def test_remaining_budget_caps_a_model_call(self):
        started = time.monotonic()
        with patch.dict(os.environ, CC_JOB_DEADLINE=str(time.time() + 2.2)):
            result = I.engine_run([sys.executable, "-c", "import time; time.sleep(2)"],
                                  timeout=3, capture_output=True, text=True)
        self.assertEqual(result.returncode, 124)
        self.assertLess(time.monotonic() - started, 1.5)

    def test_failed_tree_lookup_still_reaps_model_parent(self):
        started = time.monotonic()
        with patch.dict(os.environ, CC_JOB_DEADLINE=str(time.time() + 2.2)), \
                patch.object(I.budget, "processes", side_effect=[[], subprocess.TimeoutExpired("ps", 2)]):
            result = I.engine_run([sys.executable, "-c", "import time; time.sleep(3)"],
                                  timeout=3, capture_output=True, text=True)
        self.assertEqual(result.returncode, 124)
        self.assertLess(time.monotonic() - started, 1.5)

    def test_prelaunch_snapshot_failure_runs_child_without_crashing(self):
        env = {k: v for k, v in os.environ.items() if k != I.budget.FALLBACK_ENV}
        env["CC_JOB_DEADLINE"] = str(time.time() + 10)
        for err in (subprocess.TimeoutExpired("ps", 2), OSError("ps failed")):
            with self.subTest(err=type(err).__name__):
                with patch.dict(os.environ, env, clear=True), \
                        patch.object(I.budget, "processes", side_effect=err):
                    result = I.budget.run([sys.executable, "-c", "print('ok')"],
                                          capture_output=True, text=True, timeout=3)
                self.assertEqual(result.returncode, 0)
                self.assertEqual(result.stdout.strip(), "ok")

    @unittest.skipIf(os.name == "nt", "process groups are POSIX")
    def test_prelaunch_snapshot_failure_timeout_reaps_descendants_only(self):
        """A failed pre-launch group snapshot must not treat before as empty and sweep pre-existing group members."""
        helper = ROOT / "snapshot-fail-tree.py"
        helper.write_text('''import os, subprocess, sys, time
from pathlib import Path
sys.path.insert(0, sys.argv[1])
import filelock
root = Path(sys.argv[2])
if sys.argv[3] != 'child':
    p = subprocess.Popen([sys.executable, __file__, sys.argv[1], sys.argv[2], 'child'])
    p.wait()
else:
    with (root / 'model.lock').open('a') as lock:
        filelock.lock(lock, False)
        (root / 'ready').write_text(str(os.getpid()))
        time.sleep(10)
''')
        real_processes = I.budget.processes
        env = {k: v for k, v in os.environ.items() if k != I.budget.FALLBACK_ENV}
        env["CC_JOB_DEADLINE"] = str(time.time() + 10)
        for err in (subprocess.TimeoutExpired("ps", 2), OSError("ps failed")):
            with self.subTest(err=type(err).__name__):
                root = Path(tempfile.mkdtemp(prefix="snapfail-", dir=ROOT))
                unrelated = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(10)"])
                calls = 0

                def fake_processes(e=err):
                    nonlocal calls
                    calls += 1
                    if calls == 1:
                        raise e
                    return real_processes()

                try:
                    with patch.dict(os.environ, env, clear=True), \
                            patch.object(I.budget, "processes", side_effect=fake_processes):
                        with self.assertRaises(subprocess.TimeoutExpired):
                            I.budget.run([sys.executable, str(helper), str(Path(I.__file__).parent),
                                          str(root), "parent"], timeout=2.5, capture_output=True, text=True)
                    self.assertTrue((root / "ready").exists(), "child tree never started")
                    grandchild_pid = int((root / "ready").read_text())
                    with (root / "model.lock").open("a") as lock:
                        I.filelock.lock(lock, False)
                    until = time.monotonic() + 0.5
                    while time.monotonic() < until:
                        try:
                            os.kill(grandchild_pid, 0)
                        except ProcessLookupError:
                            break
                        time.sleep(0.01)
                    with self.assertRaises(ProcessLookupError):
                        os.kill(grandchild_pid, 0)
                    self.assertIsNone(unrelated.poll(), "pre-existing group member was killed")
                finally:
                    if unrelated.poll() is None:
                        unrelated.kill()
                    unrelated.wait(timeout=3)

    def test_expired_batch_retains_checkpoint_and_does_not_count_failure(self):
        db = sqlite3.connect(":memory:")
        db.executescript("CREATE TABLE ingested(id TEXT PRIMARY KEY, offset INT, at REAL);"
                         "CREATE TABLE fails(id TEXT PRIMARY KEY, n INT, offset INT);"
                         "CREATE TABLE reviewed(id TEXT PRIMARY KEY, offset INT, at REAL);"
                         "CREATE TABLE pending_parts(id TEXT PRIMARY KEY, end INT, chunk TEXT, part INT);")
        db.execute("INSERT INTO pending_parts VALUES ('resume', 100, 'accepted-prefix pending-tail', 1)")
        item = dict(id="resume", end=100, _chunk="accepted-prefix pending-tail", _part=1,
                    path=ROOT / "resume.jsonl", title="t", cwd="/test", date="2026-11-10", text="pending-tail")
        with patch.dict(os.environ, WIKI_STOP_AT=str(time.time() - 1)), \
                patch.object(I, "model_pass", return_value=False) as model, \
                patch.object(I, "candidates_note", return_value=""), \
                patch.object(I, "reject_streaks"), patch.object(I, "log"):
            I.ingest_batches(db, [item], ["fake"], pending=True)
        model.assert_not_called()
        self.assertEqual(db.execute("SELECT part FROM pending_parts").fetchone(), (1,))
        self.assertFalse(db.execute("SELECT * FROM ingested").fetchall())
        self.assertFalse(db.execute("SELECT * FROM fails").fetchall())
        db.close()

    def test_budget_expires_during_batch_without_advancing_or_counting_failure(self):
        db = sqlite3.connect(":memory:")
        db.executescript("CREATE TABLE ingested(id TEXT PRIMARY KEY, offset INT, at REAL);"
                         "CREATE TABLE fails(id TEXT PRIMARY KEY, n INT, offset INT);"
                         "CREATE TABLE reviewed(id TEXT PRIMARY KEY, offset INT, at REAL);"
                         "CREATE TABLE pending_parts(id TEXT PRIMARY KEY, end INT, chunk TEXT, part INT);")
        db.execute("INSERT INTO pending_parts VALUES ('resume', 100, 'accepted-prefix pending-tail', 1)")
        db.execute("INSERT INTO fails (id, n) VALUES ('resume', 1)")
        item = dict(id="resume", end=100, _chunk="accepted-prefix pending-tail", _part=1,
                    path=ROOT / "resume.jsonl", title="t", cwd="/test", date="2026-11-10", text="pending-tail")
        def timeout(*args, **kwargs):
            os.environ["CC_JOB_DEADLINE"] = str(time.time() - 1)
            return False
        with patch.dict(os.environ, WIKI_STOP_AT="", CC_JOB_DEADLINE=""), \
                patch.object(I, "model_pass", side_effect=timeout) as model, \
                patch.object(I, "candidates_note", return_value=""), \
                patch.object(I, "reject_streaks"), patch.object(I, "log"):
            I.ingest_batches(db, [item], ["fake"], pending=True)
        model.assert_called_once()
        self.assertEqual(db.execute("SELECT part FROM pending_parts").fetchone(), (1,))
        self.assertEqual(db.execute("SELECT n FROM fails").fetchone(), (1,))
        self.assertFalse(db.execute("SELECT * FROM ingested").fetchall())
        db.close()


    def test_main_wiki_session_run_gets_the_session_window(self):
        """12-01: a hook-started --session on the main wiki had no deadline, took the whole queue and held
        .ingest.lock 2.5h. Every entry without a scheduler deadline now arms a fallback; --session gets 30 min."""
        seen = []

        class Stop(Exception):
            pass

        def window(seconds=None):
            seen.append(seconds)
            raise Stop

        env = {k: v for k, v in os.environ.items() if k not in ("CC_JOB_DEADLINE", "WIKI_INGEST")}
        with patch.dict(os.environ, env, clear=True), patch.object(I, "ROLE_WIKI", False), \
                patch.object(I.budget, "window", window), patch.object(sys, "argv", ["ingest.py", "--session", "abc"]):
            with self.assertRaises(Stop):
                I.main()
        self.assertEqual(seen, [I.budget.FALLBACK_NIGHT_WINDOW])


    def test_main_wiki_nightly_gets_the_night_budget(self):
        """12-02 #2213: the main wiki's launchd --nightly (no scheduler deadline) got the 30-minute fallback after
        #2470, so dream and reflect found 0 s left at 03:30. Main-wiki --nightly/--lint fall back to NIGHT_BUDGET;
        a role wiki's nightly keeps its cron's 30 minutes."""
        class Stop(Exception):
            pass

        def run(argv, role):
            seen = []

            def window(seconds=None):
                seen.append(seconds)
                raise Stop

            env = {k: v for k, v in os.environ.items() if k not in ("CC_JOB_DEADLINE", "WIKI_INGEST")}
            with patch.dict(os.environ, env, clear=True), patch.object(I, "ROLE_WIKI", role), \
                    patch.object(I.budget, "window", window), patch.object(sys, "argv", ["ingest.py", *argv]):
                with self.assertRaises(Stop):
                    I.main()
            return seen

        self.assertEqual(run(["--nightly"], False), [I.NIGHT_BUDGET])
        self.assertEqual(run(["--lint"], False), [I.NIGHT_BUDGET])
        self.assertEqual(run(["--nightly"], True), [I.budget.FALLBACK_NIGHT_WINDOW])

    @unittest.skipIf(os.name == "nt", "the dsh stream uses a POSIX process group")
    def test_dsh_stop_handles_process_snapshot_error_on_sigkill(self):
        import threading
        child = (
            "import signal, time; signal.signal(signal.SIGTERM, signal.SIG_IGN); "
            "print('ready', flush=True); time.sleep(10)"
        )
        for err in (subprocess.TimeoutExpired(["ps"], 1), OSError("ps unavailable")):
            with self.subTest(err=type(err).__name__):
                thread_errors = []
                old_hook = threading.excepthook
                threading.excepthook = lambda args: thread_errors.append(args.exc_value)
                try:
                    with patch.object(I.budget, "CLEANUP_TIMEOUT", 0.1), \
                            patch.object(I.budget, "processes", side_effect=err):
                        r = I._dsh_stream([sys.executable, "-c", child], "task", timeout=0.2)
                finally:
                    threading.excepthook = old_hook
                self.assertEqual(r["rc"], 124)
                self.assertEqual(thread_errors, [])


if __name__ == "__main__":
    print(f"Isolated artifacts: {ROOT}", flush=True)
    unittest.main()
