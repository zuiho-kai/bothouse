"""#779: resume completed tasks through the board CLI, keeping the original post."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


HERE = Path(__file__).resolve().parent


class CompletedTaskResume(unittest.TestCase):
    def setUp(self):
        self.root = Path(tempfile.mkdtemp(prefix="board-resume-779-"))
        self.state = self.root / "board"
        self.state.mkdir()
        self.setup = self.root / "setup"
        self.setup.mkdir()
        # A stand-in bridge, so no request reaches a running one. Reopening a finished task asks the bridge first
        # (board.take_back -> task_state "workspace transition --reopen", #699 D: the task's state belongs to the bridge);
        # that is accepted. Claiming the old workspace back (board.reoccupy) is refused, as if another chat took it.
        self.bridge = self.root / "no-bridge"
        self.bridge.write_text("#!/bin/sh\n"
                               "if [ \"$2\" = check ]; then printf '%s\\n' '{\"allowed\":true,\"message\":\"current task verified\"}'; exit 0; fi\n"
                               "if [ \"$2\" = claim ]; then\n"
                               "  printf '%s\\n' 'workspace belongs to another chat channel' >&2\n  exit 1\nfi\n"
                               "printf '{}\\n'\n")
        self.bridge.chmod(0o755)
        self.env = {**os.environ, "BOARD_DIR": str(self.state),
                    "GATE_SETUP_DIR": str(self.setup), "CC_BIN": str(self.bridge)}
        for name in ("CC_SESSION_KEY", "CC_SESSION", "CC_DATA_DIR", "BOARD_PR_REPO"):
            self.env.pop(name, None)
        self.active = self.state / "board.jsonl"
        self.archive = self.state / "board-done.jsonl"
        self.active.write_text("")
        self.post_map = self.state / "task_forum.json"
        self.post_map.write_text(json.dumps({"posts": {"779": {"thread": "original-post"}}}))
        self.original_map = self.post_map.read_bytes()
        self.record = {"id": 779, "what": "任务帖返工", "who": "G哥",
                       "status": "已完成", "done_at": "11-15 00:30",
                       "where": str(self.root / "handoff.md"),
                       "chat": "discord:1000000000000000114",
                       "post": "https://discord.com/channels/guild/original-post"}

    def cli(self, *args):
        return subprocess.run([sys.executable, "-I", str(HERE / "board.py"), *args],
                              env=self.env, capture_output=True, text=True, timeout=10)

    def test_completed_and_accepted_restore_same_id_and_post(self):
        for accepted in (False, True):
            with self.subTest(accepted=accepted):
                self.active.write_text("")
                rec = dict(self.record)
                if accepted:
                    rec.update(review_accepted_at="2026-11-15T00:30:00Z",
                               returned_at="2026-11-15T00:20:00Z", reviewer="C酱")
                self.archive.write_text(json.dumps(rec) + "\n")
                p = self.cli("resume", "779")
                self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
                self.assertIn("已恢复", p.stdout)
                row = json.loads(self.active.read_text())
                for key in ("id", "where", "chat", "post"):
                    self.assertEqual(row[key], rec[key])
                for key in ("done_at", "paused", "review_accepted_at", "returned_at", "reviewer"):
                    self.assertNotIn(key, row)
                self.assertNotEqual(row["status"], "已完成")
                self.assertEqual(self.archive.read_text(), "")
                self.assertEqual(self.post_map.read_bytes(), self.original_map)
                p = self.cli("resume", "779")
                self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
                self.assertEqual(len(self.active.read_text().splitlines()), 1)

    def test_latest_completed_record_is_restored(self):
        old = {**self.record, "post": "older-post"}
        other = {**self.record, "id": 778}
        self.archive.write_text("".join(json.dumps(r) + "\n" for r in (old, other, self.record)))
        p = self.cli("resume", "779")
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertEqual(json.loads(self.active.read_text())["post"], self.record["post"])
        self.assertEqual([json.loads(r) for r in self.archive.read_text().splitlines()], [old, other])

    def test_unknown_id_reports_reason_without_changing_records(self):
        self.archive.write_text(json.dumps(self.record) + "\n")
        before = (self.active.read_bytes(), self.archive.read_bytes())
        p = self.cli("resume", "99999")
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("没有 #99999，先跑 board 看编号", p.stderr)
        self.assertEqual((self.active.read_bytes(), self.archive.read_bytes()), before)
        self.assertEqual(self.post_map.read_bytes(), self.original_map)

    def test_original_workspace_refusal_keeps_recovered_task_paused(self):
        rec = {**self.record, "who": "工作区3gge", "ws_was": "discord:old-workspace"}
        self.archive.write_text(json.dumps(rec) + "\n")
        p = self.cli("resume", "779")
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("工作区暂停后被别的聊天频道领走了", p.stderr)
        self.assertIn("th again 779", p.stderr)
        row = json.loads(self.active.read_text())
        self.assertTrue(row["paused"])
        self.assertEqual(row["id"], 779)
        self.assertEqual(row["post"], rec["post"])
        self.assertEqual(self.post_map.read_bytes(), self.original_map)

    def test_resume_preserves_dispatcher_project_on_reoccupy_and_clears_stale_returned_at(self):
        """board resume passes the task's dispatcher as CC_PROJECT to workspace claim and clears stale returned_at."""
        claim_log = self.root / "claim.log"
        bridge = self.root / "ok-bridge"
        bridge.write_text(
            "#!/bin/sh\n"
            "if [ \"$2\" = check ]; then printf '%s\\n' '{\"allowed\":true,\"message\":\"current task verified\"}'; exit 0; fi\n"
            f"if [ \"$2\" = claim ]; then printf '%s %s\\n' \"$CC_PROJECT\" \"$*\" >> '{claim_log}'; fi\n"
            "printf '{}\\n'\n"
        )
        bridge.chmod(0o755)
        env = {**self.env, "CC_BIN": str(bridge), "CC_PROJECT": "lead_caller"}
        rec = {
            "id": 780, "what": "ownership resume", "who": "工作区3worker",
            "dispatcher": "worker_proj", "status": "暂停", "paused": "12-01 05:00",
            "where": str(self.root / "handoff.md"), "chat": "discord:chat-1",
            "ws_was": "discord:ws-old", "returned_at": "2026-12-01T04:00:00+00:00",
            "reviewer": "lead_caller",
        }
        self.active.write_text(json.dumps(rec) + "\n")
        p = subprocess.run([sys.executable, "-I", str(HERE / "board.py"), "resume", "780"],
                           env=env, capture_output=True, text=True, timeout=10)
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertIn("worker_proj workspace claim ws-old", claim_log.read_text())
        row = json.loads(self.active.read_text())
        self.assertEqual(row.get("ws"), "discord:ws-old")
        self.assertNotIn("returned_at", row)
        self.assertNotIn("reviewer", row)

    def test_resume_claim_uses_trimmed_executor(self):
        log = self.root / "project"
        self.bridge.write_text(
            "#!/bin/sh\n"
            "if [ \"$2\" = check ]; then echo '{\"allowed\":true}'; exit 0; fi\n"
            f"if [ \"$2\" = claim ]; then printf '%s' \"$CC_PROJECT\" > '{log}'; fi\n"
            "echo '{}'\n"
        )
        row = dict(id=1, chat="discord:chat", who="工作区3worker", ws_was="discord:ws-old",
                   paused="12-01 05:00", dispatcher="dispatcher", executor=" worker ")
        self.active.write_text(json.dumps(row) + "\n")
        result = self.cli("resume", "1")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(log.read_text(), "worker")

    def test_resume_without_rebind_and_pause_clear_stale_returned_at(self):
        """Both board resume (even without workspace rebind) and board pause clear stale returned_at."""
        rec = {
            "id": 781, "what": "stale returned", "who": "worker",
            "status": "已交回待验收", "where": str(self.root / "handoff.md"),
            "chat": "discord:chat-1", "returned_at": "2026-12-01T04:00:00+00:00",
            "reviewer": "lead",
        }
        self.active.write_text(json.dumps(rec) + "\n")
        p = self.cli("pause", "781", "hold。能定：先停；还缺：无；下一棒：测")
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        paused_row = json.loads(self.active.read_text())
        self.assertNotIn("returned_at", paused_row)
        self.assertNotIn("reviewer", paused_row)
        # Re-inject stale returned_at onto paused row without ws_was so resume runs without rebind.
        paused_row["returned_at"] = "2026-12-01T04:00:00+00:00"
        paused_row["reviewer"] = "lead"
        self.active.write_text(json.dumps(paused_row) + "\n")
        p = self.cli("resume", "781")
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        resumed_row = json.loads(self.active.read_text())
        self.assertNotIn("returned_at", resumed_row)
        self.assertNotIn("reviewer", resumed_row)

    def test_returned_ignores_timestamp_older_than_bound_and_accepts_newer(self):
        """A delayed board returned with at < bound is rejected; at >= bound records normally."""
        rec = {
            "id": 782, "what": "late return", "who": "工作区3worker",
            "status": "已交接", "where": str(self.root / "handoff.md"),
            "chat": "discord:chat-1", "ws": "discord:ws-new",
            "bound": "2026-12-01T05:00:00+00:00",
        }
        self.active.write_text(json.dumps(rec) + "\n")
        stale = self.cli("returned", "782", "lead", "2026-12-01T04:50:00+00:00")
        self.assertNotEqual(stale.returncode, 0)
        row = json.loads(self.active.read_text())
        self.assertEqual(row.get("ws"), "discord:ws-new")
        self.assertNotIn("returned_at", row)

        fresh = self.cli("returned", "782", "lead", "2026-12-01T05:05:00+00:00")
        self.assertEqual(fresh.returncode, 0, fresh.stdout + fresh.stderr)
        row = json.loads(self.active.read_text())
        self.assertNotIn("ws", row)
        self.assertEqual(row.get("returned_at"), "2026-12-01T05:05:00+00:00")

    def test_resume_keeps_review_rejected_until_rebind(self):
        """After board reject, board resume keeps review_rejected intact when bound has not changed; rebind clears it."""
        rec = {
            "id": 783, "what": "reject then resume", "who": "worker",
            "status": "已交回待验收", "where": str(self.root / "handoff.md"),
            "chat": "discord:chat-1",
            "bound": "2026-12-01T04:00:00+00:00",
            "returned_at": "2026-12-01T04:05:00+00:00",
            "reviewer": "lead",
        }
        self.active.write_text(json.dumps(rec) + "\n")
        rej = self.cli("reject", "783", "missing evidence")
        self.assertEqual(rej.returncode, 0, rej.stdout + rej.stderr)
        rejected = json.loads(self.active.read_text())
        self.assertEqual(rejected.get("review_rejected"), "missing evidence")
        self.assertEqual(rejected.get("bound"), "2026-12-01T04:00:00+00:00")

        # Resume without workspace rebind: review_rejected must remain while bound is unchanged.
        res = self.cli("resume", "783")
        self.assertEqual(res.returncode, 0, res.stdout + res.stderr)
        resumed = json.loads(self.active.read_text())
        self.assertEqual(resumed.get("review_rejected"), "missing evidence")
        self.assertEqual(resumed.get("bound"), "2026-12-01T04:00:00+00:00")
        self.assertNotIn("paused", resumed)

        # Once rebind replaces bound atomically, review_rejected is cleared.
        bridge = self.root / "rebind-bridge"
        bridge.write_text("#!/bin/sh\nif [ \"$2\" = check ]; then printf '%s\\n' '{\"allowed\":true,\"message\":\"current task verified\"}'; exit 0; fi\nprintf '{}\\n'\n")
        bridge.chmod(0o755)
        resumed.update(paused="12-01 05:00", who="工作区3worker", ws_was="discord:ws-rebind")
        self.active.write_text(json.dumps(resumed) + "\n")
        res2 = subprocess.run([sys.executable, "-I", str(HERE / "board.py"), "resume", "783"],
                              env={**self.env, "CC_BIN": str(bridge)}, capture_output=True, text=True, timeout=10)
        self.assertEqual(res2.returncode, 0, res2.stdout + res2.stderr)
        rebound = json.loads(self.active.read_text())
        self.assertNotIn("review_rejected", rebound)
        self.assertNotEqual(rebound.get("bound"), "2026-12-01T04:00:00+00:00")
        self.assertEqual(rebound.get("ws"), "discord:ws-rebind")


if __name__ == "__main__":
    unittest.main()
