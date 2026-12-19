"""Exercise the two real bundle renames, with a simulated launchd job and health API."""
import importlib.util
import os
from pathlib import Path
import sys
import tempfile
import unittest
from unittest import mock

spec = importlib.util.spec_from_file_location("switch", Path(__file__).with_name("next-mac-switch.py"))
switch = importlib.util.module_from_spec(spec)
spec.loader.exec_module(switch)

SHA = "a" * 40
OLD = "bbbbb1234"


@unittest.skipUnless(sys.platform == "darwin", "uses macOS renamex_np and ditto")
class SwitchTest(unittest.TestCase):
    def setUp(self):
        self.base = Path(tempfile.mkdtemp(prefix="Next switch "))
        self.app = self.base / "Bothouse.app"
        self.app.mkdir()
        (self.app / "commit").write_text(OLD)
        self.root = self.base / "releases" / f"{SHA}-1-1"
        self.root.parent.mkdir(mode=0o700)
        self.root.mkdir(mode=0o700)
        (self.root / "VERSION").write_text(SHA + "\n")
        stamp = self.root / "install-approved-sha"
        stamp.write_text(SHA)
        stamp.chmod(0o600)
        self.candidate = self.root / self.app.name
        self.candidate.mkdir()
        (self.candidate / "commit").write_text(SHA)
        self.active = OLD
        self.pid = 32
        self.events = []
        self.node_ready = True
        self.gated = False
        self.original = switch.command
        patch = mock.patch.multiple(switch, BASE=self.base, APP=self.app, DATA=self.base,
                                    command=self.command, check=self.check, worker=lambda: self.pid,
                                    START_TIMEOUT=.05, IDLE_TIMEOUT=.05)
        patch.start()
        self.addCleanup(patch.stop)

    def command(self, *args):
        if args[0] == "/usr/bin/ditto":
            return self.original(*args)
        if args[0] == "/bin/launchctl":
            self.assertEqual(args[1:], ("kill", "SIGHUP", switch.SERVICE))
            self.active = (self.app / "commit").read_text()
            self.events.append(self.active)
            self.pid += 1
        elif args[1] == "--version":
            if args[0].name == "node":
                return "v24.16.0"
            return "commit:  " + (args[0].parents[2] / "commit").read_text()
        return ""

    def check(self, phase, proof, commit=None):
        if phase == "before":
            if self.gated:
                return 3, {}
            proof.write_text("proof")
        else:
            self.assertEqual(proof.read_text(), "proof")
            self.assertEqual(commit, self.active)
        return 0, dict(commit=self.active, next_run_at=0, next_ready=self.active == SHA and self.node_ready,
                       projects=9, connected=6, enabled=55, scheduled=36)

    def test_only_the_approved_workflow(self):
        with mock.patch.dict(os.environ, GITHUB_ACTIONS="true", GITHUB_REF="refs/heads/main",
                             GITHUB_REPOSITORY="zuiho-kai/bothouse", GITHUB_EVENT_NAME="workflow_dispatch",
                             GITHUB_SHA=SHA, GITHUB_RUN_ID="1", GITHUB_RUN_ATTEMPT="1"):
            self.assertEqual(switch.authorize(self.root, SHA, "install"), "1-1")
            with self.assertRaises(FileNotFoundError):
                switch.authorize(self.root, SHA, "rollback")
            os.environ["GITHUB_REF"] = "refs/heads/develop"
            with self.assertRaises(switch.Refused):
                switch.authorize(self.root, SHA, "install")

    def test_return_to_exact_application(self):
        inode = self.app.stat().st_ino
        switch.switch(self.root, SHA, "install", "1-1")
        self.assertEqual((self.app / "commit").read_text(), SHA)
        switch.switch(self.root, SHA, "rollback", "2-1")
        self.assertEqual(self.app.stat().st_ino, inode)
        self.assertEqual(self.events, [SHA, OLD])

    def test_reject_wrong_commit_before_exchange(self):
        (self.candidate / "commit").write_text(OLD)
        with self.assertRaisesRegex(switch.Refused, "wrong app commit"):
            switch.switch(self.root, SHA, "install", "1-1")
        self.assertFalse(self.events)

    def test_inflight_work_never_signalled(self):
        self.gated = True
        with mock.patch.object(switch.time, "sleep", side_effect=TimeoutError):
            with self.assertRaises(TimeoutError):
                switch.switch(self.root, SHA, "install", "1-1")
        self.assertFalse(self.events)
        self.assertEqual((self.app / "commit").read_text(), OLD)

    def test_wait_for_a_clock_tick_before_switching(self):
        first = dict(next_run_at=110)
        second = dict(next_run_at=170)
        with mock.patch.object(switch, "check", side_effect=[(0, first), (0, second)]), \
                mock.patch.object(switch.time, "time", return_value=100), \
                mock.patch.object(switch.time, "sleep") as sleep:
            _, info = switch.idle(self.base)
            self.assertEqual(info, second)
            sleep.assert_called_once_with(12)

    def test_unhealthy_node_rolls_back_and_rechecks(self):
        self.node_ready = False
        with self.assertRaisesRegex(switch.Refused, "restored and verified"):
            switch.switch(self.root, SHA, "install", "1-1")
        self.assertEqual(self.events, [SHA, OLD])
        self.assertEqual((self.app / "commit").read_text(), OLD)


if __name__ == "__main__":
    unittest.main()
