"""Exercise the two real bundle renames, with a simulated launchd job and health API."""
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

spec = importlib.util.spec_from_file_location("switch", Path(__file__).with_name("next-mac-switch.py"))
switch = importlib.util.module_from_spec(spec)
spec.loader.exec_module(switch)

SHA = "a" * 40
OLD = "bbbbb1234"
NODE_BUILD = "4537064776ece4d9610b15a4e5366a558e76a0b7"


@unittest.skipUnless(sys.platform == "darwin", "uses macOS libproc")
class ShellTest(unittest.TestCase):
    def test_finished_scheduled_shell_does_not_hide_a_manual_replacement_or_poll(self):
        def shell(group=0):
            return subprocess.Popen(["/bin/sleep", ".3"], stdin=subprocess.DEVNULL,
                                    process_group=group, stdout=subprocess.PIPE, stderr=subprocess.PIPE)

        with shell() as job:
            approved = [job.pid]
            self.assertFalse(switch.shell_running(os.getpid(), approved))
        with shell() as replacement:
            self.assertTrue(switch.shell_running(os.getpid(), approved))
            with shell(None):
                self.assertTrue(switch.shell_running(os.getpid(), [replacement.pid]))

    def test_silent_cron_and_poll_must_finish_but_idle_agent_can_stay(self):
        root = Path(tempfile.mkdtemp(prefix="Next jobs "))
        pipes = dict(stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        with subprocess.Popen(["/bin/cat"], stdin=subprocess.PIPE, process_group=0, **pipes) as agent, \
                mock.patch.object(switch, "worker", return_value=os.getpid()), \
                mock.patch.object(switch, "check", return_value=(0, {"next_run_at": 0})), \
                mock.patch.object(switch, "IDLE_TIMEOUT", 3):
            # Normal cron, same-group poll, and a cron redirecting both streams.
            redirected = dict(stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            for group, streams in ((0, pipes), (None, pipes), (0, redirected)):
                with self.subTest(group=group, streams=streams), subprocess.Popen(
                    ["/bin/sh", "-c", "exec /bin/sleep .3"], stdin=subprocess.DEVNULL,
                    process_group=group, **streams,
                ) as job, mock.patch.object(switch.time, "sleep", side_effect=lambda _: job.wait()) as wait:
                    self.assertFalse(switch.shell_running(os.getpid(), [job.pid]))
                    switch.idle(root)
                    wait.assert_called_once()
                    self.assertEqual(job.poll(), 0)
                    self.assertIsNone(agent.poll())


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
        self.core = self.candidate / "Contents/Resources/next/core.js"
        self.core.parent.mkdir(parents=True)
        self.core.write_text("fixture")
        self.active = OLD
        self.pid = 32
        self.retain_old = False
        self.children = [self.pid]
        self.handover = self.base / "run/handover"
        self.handover.mkdir(parents=True)
        (self.base / "run/keeper.pid").write_text("20")
        self.lock = self.base / ".config.toml.lock"
        self.lock.write_text(str(self.pid))
        self.events = []
        self.next_ready = True
        self.runtime = "in_process"
        self.probe = dict(next_ready=True, next_runtime="in_process", next_clock=True)
        self.gated = False
        self.original = switch.command
        self.real_check = switch.check
        patch = mock.patch.multiple(switch, BASE=self.base, APP=self.app, DATA=self.base,
                                    command=self.command, check=self.check, shell_running=lambda pid, scheduled=(): False,
                                    START_TIMEOUT=.05, IDLE_TIMEOUT=.05)
        patch.start()
        self.addCleanup(patch.stop)

    def command(self, *args):
        if args[0] == "/usr/bin/ditto":
            return self.original(*args)
        if args[0] == "/usr/bin/pgrep":
            return "\n".join(map(str, self.children))
        if args[:2] == ("/bin/launchctl", "print"):
            return f"pid = 20\nprogram = {self.app / switch.PROGRAM}"
        if args[0] == "/bin/launchctl":
            self.assertEqual(args[1:], ("kill", "SIGHUP", switch.SERVICE))
            self.active = (self.app / "commit").read_text()
            self.events.append(self.active)
            if self.retain_old:
                (self.handover / f"{self.pid}.json").write_text(
                    json.dumps({"pid": self.pid, "released": True, "busy": [{}]}))
            else:
                self.children.clear()
            self.pid += 1
            self.children.append(self.pid)
            self.lock.write_text(str(self.pid))
        elif args[1] == "--version":
            if args[0].name == "node":
                return "v24.16.0"
            return "commit:  " + (args[0].parents[2] / "commit").read_text()
        elif args[1] == "next-self-check":
            self.assertEqual(args[0].name, "bothouse")
            return json.dumps(self.probe)
        return ""

    def check(self, phase, proof, commit=None):
        if phase == "before":
            if self.gated:
                return 3, {}
            proof.write_text("proof")
        else:
            self.assertEqual(proof.read_text(), "proof")
            if commit != self.active:
                return 2, dict(commit=self.active, reason="binary_mismatch")
        runtime = self.runtime if self.active == SHA else "node" if self.active == NODE_BUILD else "none"
        ready = self.next_ready if self.active == SHA else self.active == NODE_BUILD
        return 0, dict(commit=self.active, next_run_at=0, next_ready=ready, next_runtime=runtime,
                       next_clock=runtime == "in_process",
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

    def test_return_to_previous_node_app_with_original_backup_record(self):
        self.active = NODE_BUILD
        (self.app / "commit").write_text(self.active)
        node = self.app / "Contents/Resources/bin/node"
        node.parent.mkdir(parents=True)
        node.write_text("node")
        child = self.app / "Contents/Resources/next/runtime/serve.mjs"
        child.parent.mkdir(parents=True)
        child.write_text("legacy queue")
        inode = self.app.stat().st_ino
        switch.switch(self.root, SHA, "install", "1-1")
        record = self.base / "backups" / SHA / "previous.json"
        saved = json.loads(record.read_text())
        self.assertEqual(saved.pop("next_runtime"), "node")
        record.write_text(json.dumps(saved))
        with mock.patch.object(switch, "command", wraps=self.command) as calls:
            switch.switch(self.root, SHA, "rollback", "2-1")
        self.assertTrue(any(c.args[1] == "--check" and c.args[0].name == "node"
                            for c in calls.call_args_list))
        self.assertEqual(self.app.stat().st_ino, inode)
        self.assertEqual(self.events, [SHA, NODE_BUILD])

    def test_missing_core_cannot_be_installed(self):
        self.core.rename(self.core.with_suffix(".missing"))
        with self.assertRaisesRegex(switch.Refused, "core"):
            switch.switch(self.root, SHA, "install", "1-1")
        self.assertFalse(self.events)

    def test_mixed_app_cannot_be_installed(self):
        node = self.core.parent.parent / "bin/node"
        node.parent.mkdir()
        node.write_text("legacy")
        with self.assertRaisesRegex(switch.Refused, "Node"):
            switch.switch(self.root, SHA, "install", "1-1")
        self.assertFalse(self.events)

    def test_reject_failed_self_check_before_exchange(self):
        for i, key in enumerate(self.probe):
            with self.subTest(key=key), mock.patch.dict(self.probe, {key: False}):
                with self.assertRaisesRegex(switch.Refused, "self-check"):
                    switch.switch(self.root, SHA, "install", f"1-{i}")
        self.assertFalse(self.events)

    def test_legacy_worker_is_not_a_healthy_new_install(self):
        self.runtime = "node"
        with self.assertRaisesRegex(switch.Refused, "restored and verified"):
            switch.switch(self.root, SHA, "install", "1-1")
        self.assertEqual(self.events, [SHA, OLD])

    def rollback_from_new_main(self, route):
        main = "c" * 40
        release = self.root.parent / f"{main}-2-1"
        release.mkdir(mode=0o700)
        (release / "VERSION").write_text(main + "\n")
        stamp = release / "rollback-approved-sha"
        stamp.write_text(main)
        stamp.chmod(0o600)
        if route:
            request = self.base / "rollback-approved-route"
            request.write_text(f"{main} {route}\n")
            request.chmod(0o600)
        with mock.patch.dict(os.environ, GITHUB_ACTIONS="true", GITHUB_REF="refs/heads/main",
                             GITHUB_REPOSITORY="zuiho-kai/bothouse", GITHUB_EVENT_NAME="workflow_dispatch",
                             GITHUB_SHA=main, GITHUB_RUN_ID="2", GITHUB_RUN_ATTEMPT="1"):
            switch.main(release, main, "rollback")
        return release

    def test_approved_rollback_after_main_advanced(self):
        inode = self.app.stat().st_ino
        switch.switch(self.root, SHA, "install", "1-1")
        release = self.rollback_from_new_main(f"{SHA} {OLD}")
        self.assertEqual(self.app.stat().st_ino, inode)
        self.assertEqual(self.events, [SHA, OLD])
        self.assertFalse((self.base / "rollback-approved-route").exists())
        self.assertTrue((release / "rollback-approved-route").is_file())
        evidence = self.base / "backups" / ("c" * 40) / "rollback-2-1"
        self.assertEqual(len(list(evidence.glob("before-*.json"))), 1)

    def test_new_main_requires_explicit_source_and_predecessor(self):
        switch.switch(self.root, SHA, "install", "1-1")
        with self.assertRaisesRegex(switch.Refused, "rollback route"):
            self.rollback_from_new_main(f"{SHA} ffffffff7")
        self.assertEqual(self.events, [SHA])

    def test_new_main_alone_cannot_approve_rollback(self):
        switch.switch(self.root, SHA, "install", "1-1")
        with self.assertRaisesRegex(switch.Refused, "missing rollback route"):
            self.rollback_from_new_main(None)
        self.assertEqual(self.events, [SHA])

    def test_same_main_does_not_accept_short_running_commit(self):
        self.active = SHA[:9]
        with self.assertRaisesRegex(switch.Refused, "full commit"):
            switch.switch(self.root, SHA, "rollback", "2-1")
        self.assertFalse(self.events)

    def test_only_released_children_can_finish_after_the_handover(self):
        self.children.append(31)
        note = self.handover / "31.json"
        for entry in ({"pid": 32, "released": True}, {"pid": 31, "released": False}):
            note.write_text(json.dumps(entry))
            with self.assertRaises(switch.Refused):
                switch.worker(allow_retiring=True)
        note.write_text(json.dumps({"pid": 31, "released": True}))
        with self.assertRaises(switch.Refused):
            switch.worker()
        self.assertEqual(switch.worker(allow_retiring=True), 32)
        self.lock.write_text("99")
        with self.assertRaises(switch.Refused):
            switch.worker(allow_retiring=True)

    def test_overlap_and_health_failure_signal_the_new_lock_holder(self):
        self.retain_old, self.next_ready = True, False
        with self.assertRaisesRegex(switch.Refused, "restored and verified"):
            switch.switch(self.root, SHA, "install", "1-1")
        self.assertEqual(self.events, [SHA, OLD])
        self.assertEqual(self.active, OLD)
        self.assertEqual((self.app / "commit").read_text(), OLD)

    def test_overlap_can_be_healthy_while_the_old_worker_finishes(self):
        self.retain_old = True
        switch.switch(self.root, SHA, "install", "1-1")
        self.assertEqual(self.events, [SHA])
        self.assertEqual(self.children, [32, 33])

    def test_recovery_during_lock_exchange_rechecks_the_runtime(self):
        self.next_ready = False
        original = switch.worker
        started = []

        def observed(*args):
            if args[:2] == ("/bin/launchctl", "kickstart"):
                started.append(args)
                return ""
            return self.command(*args)

        def lock_owner(allow_retiring=False):
            if (self.active == SHA and (self.app / "commit").read_text() == OLD
                    and not started):
                raise ValueError("instance lock empty during handoff")
            return original(allow_retiring)

        with mock.patch.multiple(switch, command=observed, worker=lock_owner):
            with self.assertRaisesRegex(switch.Refused, "restored and verified"):
                switch.switch(self.root, SHA, "install", "1-1")
        self.assertEqual(started, [("/bin/launchctl", "kickstart", switch.SERVICE)])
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

    def test_shell_started_after_preflight_prevents_exchange(self):
        with mock.patch.object(switch, "shell_running", side_effect=[False, True]):
            with self.assertRaisesRegex(switch.Refused, "shell"):
                switch.switch(self.root, SHA, "install", "1-1")
        self.assertFalse(self.events)
        self.assertEqual((self.app / "commit").read_text(), OLD)

    def test_force_hands_over_with_busy_shell(self):
        with mock.patch.object(switch, "FORCE", True), mock.patch.object(switch, "shell_running", return_value=True):
            switch.switch(self.root, SHA, "install", "1-1")
        self.assertEqual(self.events, [SHA])

    @mock.patch.dict(os.environ, MODE="install")
    def test_clock_handover_does_not_wait_for_cron_shell_or_imminent_tick(self):
        def checked(phase, proof, commit=None):
            code, info = self.check(phase, proof, commit)
            if phase == "before":
                info.update(next_runtime="in_process", next_ready=True, next_clock=True, scheduled_shell_pids=[44],
                            next_run_at=int(switch.time.time()) + 1)
            return code, info

        with mock.patch.object(switch, "authorize", return_value="1-1"), \
                mock.patch.object(switch, "check", side_effect=checked), \
                mock.patch.object(switch, "shell_running", side_effect=lambda pid, scheduled: scheduled != [44]), \
                mock.patch.object(switch.time, "sleep", side_effect=AssertionError("unexpected wait")):
            switch.main(self.root, SHA)
        self.assertEqual(self.events, [SHA])
        self.assertFalse((self.base / "run/next-clock-hold").exists())

    @mock.patch.dict(os.environ, MODE="install")
    def test_unknown_shell_prevents_exchange_even_with_clock_handover(self):
        old = dict(next_runtime="in_process", next_clock=True, next_run_at=0, scheduled_shells=1)
        with mock.patch.object(switch, "shell_running", return_value=True) as running:
            with self.assertRaisesRegex(switch.Refused, "shell"):
                switch.exchange(self.candidate, self.root / "proof", old, SHA, "in_process")
            running.assert_called_once_with(self.pid, ())
        self.assertFalse(self.events)

    @mock.patch.dict(os.environ, MODE="install")
    def test_clock_handover_still_waits_for_interactive_work(self):
        with mock.patch.object(switch, "check", return_value=(3, dict(next_clock=True, reason="in_flight"))), \
                mock.patch.object(switch.time, "sleep", side_effect=TimeoutError) as wait:
            with self.assertRaises(TimeoutError):
                switch.switch(self.root, SHA, "install", "1-1")
        wait.assert_called_once()
        self.assertFalse(self.events)

    def test_force_passes_busy_flag_without_skipping_preflight(self):
        result = subprocess.CompletedProcess([], 0, b'{}')
        with mock.patch.dict(os.environ, MODE='install'), mock.patch.object(switch, 'FORCE', True), \
                mock.patch.object(switch.subprocess, "run", return_value=result) as invoke:
            self.real_check("before", self.root / "proof")
            self.assertEqual(invoke.call_args.args[0][-2:], ["--handover", "--allow-busy"])
            self.real_check("after", self.root / "proof", SHA)
            self.assertNotIn("--allow-busy", invoke.call_args.args[0])

    def test_rollback_keeps_shell_and_deadline_guards(self):
        old = dict(next_runtime="in_process", next_clock=True, next_run_at=110, scheduled_shell_pids=[44])
        with mock.patch.dict(os.environ, MODE="rollback"):
            self.assertEqual(switch.handover_limits(old), ((), 110))

    def test_lease_is_removed_after_refusal(self):
        hold = self.base / "run/next-clock-hold"
        def busy(*args):
            self.assertEqual(json.loads(hold.read_bytes())["pid"], self.pid)
            raise switch.Refused("busy")
        with mock.patch.object(switch, "authorize", return_value="1-1"), mock.patch.object(switch, "switch", busy):
            with self.assertRaisesRegex(switch.Refused, "busy"):
                switch.main(self.root, SHA)
        self.assertFalse(hold.exists())

    @mock.patch.object(switch, "IDLE_TIMEOUT", 120)
    def test_wait_for_a_clock_tick_before_switching(self):
        first = dict(next_run_at=110)
        second = dict(next_run_at=170)
        with mock.patch.object(switch, "check", side_effect=[(0, first), (0, second)]), \
                mock.patch.object(switch.time, "time", return_value=100), \
                mock.patch.object(switch.time, "sleep") as sleep:
            _, info = switch.idle(self.base)
            self.assertEqual(info, second)
            sleep.assert_called_once_with(12)

    def test_unhealthy_core_rolls_back_and_rechecks(self):
        self.next_ready = False
        with self.assertRaisesRegex(switch.Refused, "restored and verified"):
            switch.switch(self.root, SHA, "install", "1-1")
        self.assertEqual(self.events, [SHA, OLD])
        self.assertEqual((self.app / "commit").read_text(), OLD)


if __name__ == "__main__":
    unittest.main()
