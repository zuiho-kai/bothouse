#!/usr/bin/env python3 -I
"""The ingest lock never waits for ever, and a stuck holder is reported; native log roots on a mount are not read.

2026-11-30: an ingest run sat 18 h in readdir() on a dead NAS share (sources.json had gained the root
/Volumes/personal_folder/ClaudeArchive/projects), holding the wiki's .ingest.lock; every later run waited or skipped
without a word. 用户「整理锁加超时，占锁太久的报警并跳过这一轮；整理程序不进挂载盘」.

  python3 -I contrib/wiki/llmwiki/test_ingest_lock.py
"""
from unittest import mock
import io, json, os, subprocess, sys, tempfile, time, unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
os.environ["AGENT_SESSIONS_DIR"] = tempfile.mkdtemp(prefix="sessionlog-locktest-")
os.environ["WIKI_BRIDGE_CONFIG"] = "/nonexistent-bridge-config"
os.environ["WIKI_CC_CONNECT"] = "/nonexistent-cc-connect"
import filelock
import ingest as I
import sessionlog

HOLD = """import sys; sys.path.insert(0, %r); import filelock, time
f = open(sys.argv[1], "w"); filelock.lock(f); print("held", flush=True); time.sleep(60)"""


class Held:
    """Another process holding the lock file `path` (an ingest run that does not let go)."""

    def __init__(self, path):
        self.p = subprocess.Popen([sys.executable, "-I", "-c", HOLD % str(HERE), str(path)], stdout=subprocess.PIPE,
                                  text=True)
        assert self.p.stdout.readline().strip() == "held"
        self.pid = self.p.pid

    def close(self):
        self.p.kill()
        self.p.wait()
        self.p.stdout.close()


class LockTest(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp(prefix="ingest-lock-"))
        self.keep = {k: getattr(I, k) for k in ("LOCK", "LOG", "STATE", "LOCK_WAIT", "LOCK_STUCK")}
        I.LOCK = self.tmp / ".ingest.lock"
        I.LOG, I.STATE = self.tmp / "ingest.log", self.tmp / "s.sqlite"
        self.held = Held(I.LOCK)

    def tearDown(self):
        self.held.close()
        for k, v in self.keep.items():
            setattr(I, k, v)
        subprocess.run(["rm", "-rf", str(self.tmp)])

    def logged(self):
        return I.LOG.read_text() if I.LOG.exists() else ""

    def test_filelock_timeout(self):
        t = time.monotonic()
        with open(I.LOCK, "w") as f, self.assertRaises(TimeoutError):
            filelock.lock(f, timeout=0.5)
        self.assertLess(time.monotonic() - t, 5)

    def test_waiter_skips_round_after_lock_wait(self):
        """A nightly-style waiter gives up after LOCK_WAIT, logs it and raises BlockingIOError (round skipped)."""
        I.LOCK_WAIT = 1
        with open(I.LOCK, "w") as f, self.assertRaises(BlockingIOError):
            I.take_lock(f, True, "nightly")
        self.assertIn("lock: nightly waited", self.logged())
        self.assertIn("skipping this round", self.logged())

    def test_stuck_holder_alerted(self):
        """A holder past LOCK_STUCK: logged and alerted once per holder, the round skipped at once (no wait)."""
        I.holder().write_text(json.dumps({"pid": self.held.pid, "since": time.time() - 9 * 3600,
                                        "argv": ["--session", "0aa094a7"]}))
        I.LOCK_WAIT = 30  # would be waited out if the stuck holder were not noticed first
        with mock.patch.object(I, "alert") as alert, mock.patch.object(I, "state", return_value=None), \
                open(I.LOCK, "w") as f:
            t = time.monotonic()
            with self.assertRaises(BlockingIOError):
                I.take_lock(f, True, "nightly")
            self.assertLess(time.monotonic() - t, 5)
        self.assertEqual(alert.call_args[0][1], [f"lock_stuck:{self.held.pid}"])
        self.assertIn("整理锁", alert.call_args[0][2])
        self.assertIn(f"lock STUCK: pid {self.held.pid} (--session 0aa094a7)", self.logged())

    def test_young_or_gone_holder_not_alerted(self):
        for since, pid in ((time.time() - 3600, self.held.pid), (time.time() - 20 * 3600, 2 ** 22 + 12345)):
            I.holder().write_text(json.dumps({"pid": pid, "since": since, "argv": []}))
            with mock.patch.object(I, "alert") as alert, open(I.LOCK, "w") as f:
                with self.assertRaises(BlockingIOError):
                    I.take_lock(f, False, "--pending")
            alert.assert_not_called()
        self.assertNotIn("STUCK", self.logged())

    def test_taker_records_itself(self):
        self.held.close()
        self.held = Held(self.tmp / "other.lock")
        with open(I.LOCK, "w") as f:
            I.take_lock(f, True, "--pending")
            h = json.loads(I.holder().read_text())
        self.assertEqual(h["pid"], os.getpid())
        self.assertLess(time.time() - h["since"], 60)
        self.assertEqual(I.holder(), self.tmp / ".ingest.running")  # beside LOCK, never the real wiki's

    def test_selffix_done_gives_up(self):
        """--selffix-done used to wait for ever behind a stuck run (pid 88824, 2026-11-30); now it exits 1."""
        I.LOCK_WAIT = 1
        out = io.StringIO()
        with mock.patch.object(sys, "argv", ["ingest.py", "--selffix-done"]), mock.patch.dict(os.environ, {"WIKI_INGEST": ""}), \
                mock.patch("sys.stdout", out), self.assertRaises(SystemExit) as e:
            os.environ.pop("WIKI_INGEST", None)
            I.main()
        self.assertEqual(e.exception.code, 1)
        self.assertIn("still holds the lock", out.getvalue())


class MountTest(unittest.TestCase):
    def test_on_mount(self):
        self.assertTrue(sessionlog.on_mount("/Volumes/personal_folder/ClaudeArchive/projects"))
        self.assertTrue(sessionlog.on_mount("/Volumes/x/"))
        self.assertFalse(sessionlog.on_mount("~/.claude/projects"))
        self.assertFalse(sessionlog.on_mount("/Users/someone/Volumes/x"))
        d = Path(tempfile.mkdtemp(prefix="mountlink-"))
        try:
            (d / "nas").symlink_to("/Volumes/nonexistent-share/projects")  # never followed: only its text is read
            self.assertTrue(sessionlog.on_mount(d / "nas"))
            self.assertFalse(sessionlog.on_mount(d))
        finally:
            subprocess.run(["rm", "-rf", str(d)])

    def test_sync_skips_mounted_root(self):
        """sources.json as on 2026-11-29: the live root and the NAS archive root. Only the live one is read; the NAS
        path is never listed (glob there would block in readdir on a dead share)."""
        store = Path(tempfile.mkdtemp(prefix="sessionlog-mount-"))
        live = store / "live"
        (live / "p").mkdir(parents=True)
        (live / "p" / "s1.jsonl").write_text(json.dumps({"type": "user", "timestamp": "2026-11-29T00:00:00Z",
                                                         "message": {"content": "hi"}}) + "\n")
        (store / "sources.json").write_text(json.dumps({"readers": [
            {"reader": "claudecode", "role": "橘", "roots": [str(live), "/Volumes/personal_folder/ClaudeArchive/projects"],
             "hosts": "/Volumes/personal_folder/hosts"},
            {"reader": "codex", "role": "龙娘", "homes": ["/Volumes/personal_folder/.codex"]}]}))
        real_glob = Path.glob

        def glob(self, pattern):
            assert not str(self).startswith("/Volumes/"), f"listed a mounted volume: {self}"
            return real_glob(self, pattern)

        err = io.StringIO()
        try:
            with mock.patch.object(Path, "glob", glob), mock.patch("sys.stderr", err):
                sessionlog.sync(root=store)
            self.assertTrue((store / "claudecode" / "native" / "s1.jsonl").exists())
            self.assertIn("not reading /Volumes/personal_folder/ClaudeArchive/projects", err.getvalue())
        finally:
            subprocess.run(["rm", "-rf", str(store)])

    def test_sync_lock_times_out(self):
        """A stuck sync holding .sync.lock: the next sync raises TimeoutError (an OSError, which
        ingest.sync_sessions logs and reads on) instead of waiting for ever."""
        store = Path(tempfile.mkdtemp(prefix="sessionlog-synclock-"))
        held = Held(store / ".sync.lock")
        try:
            with mock.patch.object(sessionlog, "SYNC_WAIT", 0.5), self.assertRaises(OSError):
                sessionlog.sync(root=store)
        finally:
            held.close()
            subprocess.run(["rm", "-rf", str(store)])


if __name__ == "__main__":
    unittest.main()
