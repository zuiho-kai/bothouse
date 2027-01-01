"""Audited archival of obsolete or superseded board items (including protected goals/steps)."""
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
MAIN = "discord:1000000000000000001"
OTHER = "discord:1000000000000000002"
WS = "discord:1000000000000000003"
ISO = "discord:1000000000000000004"


class BoardArchiveTest(unittest.TestCase):
    def setUp(self):
        self.root = Path(tempfile.mkdtemp(prefix="board-archive-"))
        self.addCleanup(shutil.rmtree, self.root, ignore_errors=True)
        self.state = self.root / "board"
        self.state.mkdir()
        self.log = self.root / "bridge.log"
        self.bridge = self.root / "fakecc"
        self.bridge.write_text(
            f"#!/bin/sh\n"
            f"echo \"$@\" >> {self.log}\n"
            "if [ \"$1\" = workspace ] && [ \"$2\" = check ]; then echo '{\"allowed\":true,\"message\":\"ok\"}'; exit 0; fi\n"
            "if [ \"$1\" = workspace ] && [ \"$2\" = transition ]; then echo '{\"known\":true,\"state\":\"closed\"}'; exit 0; fi\n"
            "if [ \"$1\" = workspace ] && [ \"$2\" = park ]; then echo '{\"freed\":true}'; exit 0; fi\n"
            "if [ \"$1\" = workspace ] && [ \"$2\" = claim ]; then exit 1; fi\n"
            "if [ \"$1\" = timer ] && [ \"$2\" = del ]; then exit 0; fi\n"
            "exit 0\n",
            encoding="utf-8",
        )
        self.bridge.chmod(0o755)
        self.base_env = {
            k: v for k, v in os.environ.items()
            if k not in ("CC_CONFIG_PATH", "CC_CHANNEL_ISOLATION", "CC_SESSION", "BOARD_PR_REPO",
                         "CC_DATA_DIR", "BOTHOUSE_DATA_DIR", "BOARD_DIR", "GATE_SETUP_DIR")
        }
        self.base_env.update(
            BOARD_DIR=str(self.state),
            GATE_SETUP_DIR=str(self.state),
            CC_BIN=str(self.bridge),
            CC_PROJECT="leadbot",
            CC_SESSION_KEY=MAIN,
            BOTHOUSE_TEST="1",
            PYTHONDONTWRITEBYTECODE="1",
        )

    def write_board(self, rows, name="board.jsonl"):
        (self.state / name).write_text(
            "".join(json.dumps(r, ensure_ascii=False) + "\n" for r in rows),
            encoding="utf-8",
        )

    def read_jsonl(self, name):
        p = self.state / name
        if not p.exists():
            return []
        return [json.loads(line) for line in p.read_text(encoding="utf-8").splitlines() if line.strip()]

    def cli(self, *args, key=MAIN, extra_env=None):
        env = dict(self.base_env)
        if key is None:
            env.pop("CC_SESSION_KEY", None)
        else:
            env["CC_SESSION_KEY"] = key
        if extra_env:
            env.update(extra_env)
        return subprocess.run(
            [sys.executable, "-I", str(HERE / "board.py"), *args],
            capture_output=True,
            text=True,
            env=env,
            timeout=30,
        )

    def test_archive_protected_items_and_preserve_normal_done_gates(self):
        rows = [
            {"id": 10, "what": "long-running goal", "where": "-", "status": "推进中", "who": "lead", "at": "12-01 10:00",
             "chat": MAIN, "sk": MAIN, "goal": True, "goal_version": 1},
            {"id": 11, "what": "closure-protected item", "where": "-", "status": "推进中", "who": "lead", "at": "12-01 10:00",
             "chat": MAIN, "sk": MAIN, "closure_original": "original requirement"},
            {"id": 12, "what": "queued step", "where": "-", "status": "排队", "who": "worker", "at": "12-01 10:00",
             "chat": MAIN, "sk": MAIN, "step_pending": True},
            {"id": 13, "what": "milestone item", "where": "-", "status": "推进中", "who": "lead", "at": "12-01 10:00",
             "chat": MAIN, "sk": MAIN, "milestones": {"items": [{"title": "m1", "status": "pending"}]}},
        ]
        self.write_board(rows)

        # Normal board done must still reject all protected/gated items.
        for nid in (10, 11, 12, 13):
            r = self.cli("done", str(nid), "0")
            self.assertNotEqual(r.returncode, 0, (nid, r.stdout, r.stderr))
        self.assertEqual([r["id"] for r in self.read_jsonl("board.jsonl")], [10, 11, 12, 13])

        # Audited board archive retires each item with explicit metadata and bridge --archive flag.
        for nid in (10, 11, 12, 13):
            r = self.cli("archive", str(nid), f"superseded item {nid}", "--superseded-by", f"#{nid + 100}")
            self.assertEqual(r.returncode, 0, r.stderr)
            self.assertIn("已归档", r.stdout)

        self.assertEqual(self.read_jsonl("board.jsonl"), [])
        done_rows = self.read_jsonl("board-done.jsonl")
        self.assertEqual([r["id"] for r in done_rows], [10, 11, 12, 13])
        for rec in done_rows:
            self.assertEqual(rec["status"], "已归档")
            self.assertTrue(rec["archived"])
            self.assertTrue(rec["archived_at"])
            self.assertEqual(rec["archived_by"], "leadbot")
            self.assertEqual(rec["archive_why"], f"superseded item {rec['id']}")
            self.assertEqual(rec["superseded_by"], f"#{rec['id'] + 100}")
            self.assertEqual(rec["archived_from"], MAIN)
            self.assertNotIn("review_accepted_at", rec)
            self.assertNotIn("rework", rec)

        events = self.read_jsonl("board-events.jsonl")
        self.assertEqual([e["kind"] for e in events], ["archived"] * 4)
        self.assertIn("替代：#110", events[0]["note"])

        bridge_calls = self.log.read_text(encoding="utf-8").splitlines()
        self.assertEqual(len(bridge_calls), 4)
        for call in bridge_calls:
            self.assertIn("workspace transition", call)
            self.assertIn("--to closed", call)
            self.assertIn("--project leadbot", call)
            self.assertIn(f"--session-key {MAIN}", call)
            self.assertIn("--archive", call)

    def test_archive_rejects_missing_reason_and_invalid_options(self):
        self.write_board([
            {"id": 20, "what": "item", "where": "-", "status": "暂停", "who": "lead", "at": "12-01 10:00",
             "chat": MAIN, "sk": MAIN, "goal": True},
        ])
        bad_invocations = [
            ("archive", "20"),
            ("archive", "20", "   "),
            ("archive", "20", "reason", "extra"),
            ("archive", "20", "reason", "--superseded-by"),
            ("archive", "20", "reason", "--superseded-by", "  "),
            ("archive", "20", "reason", "--superseded-by", "#1", "--superseded-by", "#2"),
            ("archive", "20", "reason", "--cross-channel"),
            ("archive", "20", "reason", "--cross-channel", "  "),
            ("archive", "999", "not on board"),
        ]
        for args in bad_invocations:
            r = self.cli(*args)
            self.assertNotEqual(r.returncode, 0, args)
        self.assertEqual([r["id"] for r in self.read_jsonl("board.jsonl")], [20])
        self.assertEqual(self.read_jsonl("board-done.jsonl"), [])

    def test_archive_channel_isolation_cross_channel_and_unreturned_workspace(self):
        (self.state / "config.toml").write_text("[channel_isolation]\nenabled = true\n", encoding="utf-8")
        (self.state / "channel_isolation.json").write_text(
            json.dumps({"channels": {ISO: {"deny_bots": ["leadbot"]}}}),
            encoding="utf-8",
        )
        self.write_board([
            {"id": 30, "what": "other channel item", "where": "-", "status": "推进中", "who": "lead", "at": "12-01 10:00",
             "chat": OTHER, "sk": OTHER, "goal": True},
            {"id": 31, "what": "isolated item", "where": "-", "status": "推进中", "who": "lead", "at": "12-01 10:00",
             "chat": ISO, "sk": ISO, "goal": True},
            {"id": 32, "what": "bound workspace item", "where": "-", "status": "进行中", "who": "worker", "at": "12-01 10:00",
             "chat": MAIN, "sk": WS, "ws": WS, "bound": "2026-12-01T00:00:00+00:00"},
        ])

        # Cross-channel without --cross-channel is refused.
        r = self.cli("archive", "30", "obsolete")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("到那边处理", r.stderr)

        # Isolated channel is refused even with --cross-channel.
        r_iso = self.cli(
            "archive", "31", "obsolete", "--cross-channel", "authorized cleanup",
            extra_env={"BOTHOUSE_DATA_DIR": str(self.state)},
        )
        self.assertNotEqual(r_iso.returncode, 0)
        self.assertIn("无权查看或操作", r_iso.stderr)

        # Unreturned workspace cannot silently archive its own active item.
        r_ws = self.cli("archive", "32", "give up", key=WS)
        self.assertNotEqual(r_ws.returncode, 0)
        self.assertIn("还没交回", r_ws.stderr)

        # Non-isolated cross-channel archive with explicit reason succeeds and records audit fields.
        r_ok = self.cli("archive", "30", "superseded", "--cross-channel", "operator cleanup")
        self.assertEqual(r_ok.returncode, 0, r_ok.stderr)
        done_rows = self.read_jsonl("board-done.jsonl")
        self.assertEqual(len(done_rows), 1)
        self.assertEqual(done_rows[0]["id"], 30)
        self.assertEqual(done_rows[0]["cross_channel_why"], "operator cleanup")
        self.assertEqual(done_rows[0]["cross_channel_by"], "leadbot")
        self.assertEqual(done_rows[0]["cross_channel_from"], MAIN)
        bridge_calls = self.log.read_text(encoding="utf-8")
        self.assertIn("--project leadbot", bridge_calls)
        self.assertIn(f"--session-key {MAIN}", bridge_calls)
        self.assertIn("--cross-channel operator cleanup", bridge_calls)

    def test_archive_cleans_workspace_timer_occupy_ask_and_references(self):
        (self.state / "asks").mkdir(parents=True, exist_ok=True)
        (self.state / "asks" / "40.md").write_text("open question\n", encoding="utf-8")
        (self.state / "asks" / "41.md").write_text("step question\n", encoding="utf-8")
        self.write_board([
            {"id": 40, "what": "superseded goal", "where": "-", "status": "推进中", "who": "worker", "at": "12-01 10:00",
             "chat": MAIN, "sk": WS, "ws": WS, "bound": "2026-12-01T00:00:00+00:00",
             "goal": True, "depends_on": [41], "goal_steps": [41],
             "guard": "timer-40",
             "occupy": {"machine": "gpu-box", "who": "worker", "until": 2000000000},
             "ask": {"title": "need decision", "to": "lead", "at": "2026-12-01T00:00:00+00:00"}},
            {"id": 41, "what": "child step", "where": "-", "status": "暂停", "who": "worker", "at": "12-01 10:00",
             "chat": MAIN, "sk": MAIN, "paused": "12-01 10:00", "pause_why": "等主角色定：q",
             "step_goal": 40, "split_anchor": 40,
             "ask": {"title": "step q", "to": "lead", "at": "2026-12-01T00:00:00+00:00"}},
            {"id": 42, "what": "parent whole", "where": "-", "status": "推进中", "who": "lead", "at": "12-01 10:00",
             "chat": MAIN, "sk": MAIN, "goal": True, "whole_task": True, "goal_version": 2,
             "goal_steps": [40, 43], "depends_on": [40, 43]},
            {"id": 43, "what": "queued child", "where": "-", "status": "排队", "who": "worker", "at": "12-01 10:00",
             "chat": MAIN, "sk": MAIN, "step_pending": True, "step_goal": 42, "depends_on": [40]},
            {"id": 44, "what": "external waiter", "where": "-", "status": "暂停", "who": "worker", "at": "12-01 10:00",
             "chat": MAIN, "sk": MAIN, "paused": "12-01 10:00", "pause_why": "等外部：#40",
             "wait_task": [40], "wait_event": True},
        ])

        r = self.cli("archive", "40", "replaced by new flow", "--superseded-by", "#99")
        self.assertEqual(r.returncode, 0, r.stderr)

        # Workspace parked and guard timer removed via bridge CLI.
        calls = self.log.read_text(encoding="utf-8")
        self.assertIn("workspace park", calls)
        self.assertIn("--stop", calls)
        self.assertIn("timer del timer-40", calls)

        # Archived record dropped guard and occupy, retired ask into ask_history.
        archived = self.read_jsonl("board-done.jsonl")[0]
        self.assertNotIn("guard", archived)
        self.assertNotIn("occupy", archived)
        self.assertNotIn("ask", archived)
        self.assertEqual(len(archived.get("ask_history", [])), 1)
        self.assertIn("已归档：replaced by new flow", archived["ask_history"][0]["reason"])

        # Events contain both archived and machine release.
        events = self.read_jsonl("board-events.jsonl")
        self.assertEqual([e["kind"] for e in events], ["archived", "release"])
        self.assertEqual(events[1]["note"], "gpu-box")

        # Remaining open rows cleaned cleanly.
        open_by_id = {row["id"]: row for row in self.read_jsonl("board.jsonl")}
        self.assertNotIn("step_goal", open_by_id[41])
        self.assertNotIn("split_anchor", open_by_id[41])
        self.assertNotIn("ask", open_by_id[41])
        self.assertTrue(open_by_id[41].get("halted"))

        self.assertEqual(open_by_id[42]["goal_steps"], [43])
        self.assertEqual(open_by_id[42]["depends_on"], [43])
        self.assertEqual(open_by_id[42]["goal_version"], 3)
        self.assertNotIn("whole_task", open_by_id[42])

        # Queued step_pending had depends_on popped (not []) so it does not falsely become ready,
        # and the affected queued item ID is surfaced to the operator.
        self.assertNotIn("depends_on", open_by_id[43])
        self.assertIn("#43", r.stdout)
        self.assertIn("保持排队未唤醒", r.stdout)

        # Waiter woken with wait_news.
        self.assertNotIn("wait_task", open_by_id[44])
        self.assertNotIn("wait_event", open_by_id[44])
        self.assertTrue(open_by_id[44].get("wait_until"))
        self.assertTrue(any("已归档" in msg for msg in open_by_id[44].get("wait_news", [])))

    def test_archived_not_counted_as_completed_and_resume_reopens(self):
        # Set up an archived dependency (#50) and an open parent (#51) with valid closure file.
        self.write_board([
            {"id": 50, "what": "old step", "where": "-", "status": "推进中", "who": "worker", "at": "12-01 10:00",
             "chat": MAIN, "sk": MAIN, "goal": True},
        ])
        self.assertEqual(self.cli("archive", "50", "abandoned step").returncode, 0)

        # rework_report must ignore archived items.
        r_rework = self.cli("rework", "14")
        self.assertEqual(r_rework.returncode, 0, r_rework.stderr)
        self.assertIn("结束 0 件", r_rework.stdout)

        # Parent depending on archived #50 cannot satisfy normal closure gate.
        self.write_board([
            {"id": 51, "what": "parent goal", "where": "-", "status": "推进中", "who": "lead", "at": "12-01 10:00",
             "chat": MAIN, "sk": MAIN, "goal": True, "goal_version": 0, "depends_on": [50]},
        ])
        (self.state / "closures").mkdir(parents=True, exist_ok=True)
        (self.state / "closures" / "51.json").write_text(json.dumps({
            "board": 51, "version": 0, "bound": "", "original": "parent goal", "changes": [],
            "deps": [50], "result": "final", "posted": True,
            "worker": "w1", "reviewer": "r1", "report": "ok", "coverage": "all",
            "required": ["R1"], "stages": {"R1": "verified"}, "remaining": "",
        }), encoding="utf-8")
        r_done = self.cli("done", "51", "0")
        self.assertNotEqual(r_done.returncode, 0)
        self.assertIn("前置任务尚未全部完成", r_done.stderr)

        # Delayed handback (board returned) must not reopen archived #50.
        r_ret = self.cli("returned", "50", "worker")
        self.assertEqual(r_ret.returncode, 0, r_ret.stderr)
        self.assertEqual([r["id"] for r in self.read_jsonl("board.jsonl")], [51])
        self.assertEqual([r["id"] for r in self.read_jsonl("board-done.jsonl")], [50])

        # Explicit board resume reopens archived #50 via bridge --reopen and strips archive fields.
        r_res = self.cli("resume", "50")
        self.assertEqual(r_res.returncode, 0, r_res.stderr)
        self.assertIn("--reopen", self.log.read_text(encoding="utf-8"))
        open_50 = next(r for r in self.read_jsonl("board.jsonl") if r["id"] == 50)
        for key in ("archived", "archived_at", "archived_by", "archive_why", "archived_from", "superseded_by"):
            self.assertNotIn(key, open_50)

    def test_bridge_failure_leaves_board_untouched(self):
        fail_bridge = self.root / "failcc"
        fail_bridge.write_text("#!/bin/sh\necho 'bridge denied' >&2\nexit 1\n", encoding="utf-8")
        fail_bridge.chmod(0o755)
        self.write_board([
            {"id": 60, "what": "item", "where": "-", "status": "推进中", "who": "lead", "at": "12-01 10:00",
             "chat": MAIN, "sk": MAIN, "goal": True},
        ])
        r = self.cli("archive", "60", "obsolete", extra_env={"CC_BIN": str(fail_bridge)})
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("板也没动", r.stderr)
        self.assertEqual([r["id"] for r in self.read_jsonl("board.jsonl")], [60])
        self.assertEqual(self.read_jsonl("board-done.jsonl"), [])

    def test_wiki_gaps_board_done_excludes_archived(self):
        self.write_board([
            {"id": 70, "done_at": "12-01 10:00"},
            {"id": 71, "done_at": "12-01 10:01", "archived": True, "archive_why": "obsolete"},
            {"id": 72, "done_at": "12-01 10:02"},
            {"id": 72, "done_at": "12-01 10:05", "archived": True, "archive_why": "reopened then archived"},
        ], name="board-done.jsonl")
        gaps_path = HERE.parent / "wiki" / "llmwiki" / "gaps.py"
        code = (
            "import importlib.util, json\n"
            f"spec = importlib.util.spec_from_file_location('gaps', {str(gaps_path)!r})\n"
            "m = importlib.util.module_from_spec(spec); spec.loader.exec_module(m)\n"
            "print(json.dumps(m.board_done()))\n"
        )
        r = subprocess.run([sys.executable, "-I", "-c", code], capture_output=True, text=True, env=self.base_env, timeout=30)
        self.assertEqual(r.returncode, 0, r.stderr)
        done_map = json.loads(r.stdout)
        self.assertEqual(list(done_map.keys()), ["70"])

    def test_archive_multi_dependency_queued_step_stays_blocked(self):
        # Parent G contains A (101), B (102, already accepted), and queued step C (103)
        # depending on [A, B]. Archiving A must keep C blocked rather than ready on [B].
        self.write_board([
            {"id": 100, "what": "parent whole", "where": "-", "status": "推进中", "who": "lead", "at": "12-01 10:00",
             "chat": MAIN, "sk": MAIN, "goal": True, "whole_task": True, "goal_version": 2,
             "goal_steps": [101, 102, 103], "depends_on": [101, 102, 103]},
            {"id": 101, "what": "step A", "where": "-", "status": "推进中", "who": "worker", "at": "12-01 10:00",
             "chat": MAIN, "sk": MAIN, "step_goal": 100},
            {"id": 103, "what": "queued step C", "where": "-", "status": "排队", "who": "worker", "at": "12-01 10:00",
             "chat": MAIN, "sk": MAIN, "step_pending": True, "step_goal": 100, "depends_on": [101, 102]},
        ])
        self.write_board([
            {"id": 102, "what": "step B", "where": "-", "status": "已完成", "who": "worker", "at": "12-01 10:00",
             "chat": MAIN, "sk": MAIN, "step_goal": 100, "done_at": "12-01 10:05",
             "review_accepted_at": "2026-12-01T00:05:00+00:00"},
        ], name="board-done.jsonl")

        r = self.cli("archive", "101", "step A dropped")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("#103", r.stdout)
        self.assertIn("保持排队未唤醒", r.stdout)

        open_by_id = {row["id"]: row for row in self.read_jsonl("board.jsonl")}
        self.assertNotIn("depends_on", open_by_id[103])
        self.assertIn("#101", open_by_id[103]["status"])

        code = (
            "import importlib.util, json\n"
            f"spec = importlib.util.spec_from_file_location('board', {str(HERE / 'board.py')!r})\n"
            "m = importlib.util.module_from_spec(spec); spec.loader.exec_module(m)\n"
            f"print(json.dumps([it['id'] for it, _ in m.ready_steps({MAIN!r})]))\n"
        )
        r_ready = subprocess.run([sys.executable, "-I", "-c", code], capture_output=True, text=True, env=self.base_env, timeout=30)
        self.assertEqual(r_ready.returncode, 0, r_ready.stderr)
        self.assertEqual(json.loads(r_ready.stdout), [])

    def test_archive_unwritable_done_file_preserves_open_item_and_retry_succeeds(self):
        self.write_board([
            {"id": 65, "what": "protected goal", "where": "-", "status": "推进中", "who": "lead", "at": "12-01 10:00",
             "chat": MAIN, "sk": MAIN, "goal": True, "goal_version": 1},
        ])
        done_path = self.state / "board-done.jsonl"
        done_path.write_text("", encoding="utf-8")
        done_path.chmod(0o444)
        self.addCleanup(lambda: done_path.exists() and done_path.chmod(0o644))

        r_fail = self.cli("archive", "65", "obsolete")
        self.assertNotEqual(r_fail.returncode, 0)
        # Open item must remain recoverable on board.jsonl when board-done.jsonl append fails.
        self.assertEqual([r["id"] for r in self.read_jsonl("board.jsonl")], [65])
        self.assertEqual(self.read_jsonl("board-done.jsonl"), [])

        # Restoring writability lets retry succeed cleanly.
        done_path.chmod(0o644)
        r_retry = self.cli("archive", "65", "obsolete")
        self.assertEqual(r_retry.returncode, 0, r_retry.stderr)
        self.assertEqual(self.read_jsonl("board.jsonl"), [])
        done_rows = self.read_jsonl("board-done.jsonl")
        self.assertEqual([r["id"] for r in done_rows], [65])
        self.assertTrue(done_rows[0]["archived"])

    def test_archive_retry_after_partial_write_does_not_duplicate_done_row(self):
        # Simulate a prior crash after board-done.jsonl append succeeded but before board.jsonl removal.
        open_row = {
            "id": 66, "what": "goal interrupted mid-archive", "where": "-", "status": "推进中",
            "who": "lead", "at": "12-01 10:00", "chat": MAIN, "sk": MAIN, "goal": True, "goal_version": 1,
        }
        self.write_board([open_row])
        self.write_board([{
            **open_row, "status": "已归档", "done_at": "12-01 10:01",
            "archived": True, "archived_at": "2026-12-01T00:01:00+00:00",
            "archived_by": "leadbot", "archive_why": "obsolete", "archived_from": MAIN,
        }], name="board-done.jsonl")

        r = self.cli("archive", "66", "obsolete")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.read_jsonl("board.jsonl"), [])
        done_rows = [row for row in self.read_jsonl("board-done.jsonl") if row["id"] == 66]
        self.assertEqual(len(done_rows), 1)
        self.assertEqual(done_rows[0]["archive_why"], "obsolete")

    def test_archive_retry_updates_changed_payload_in_place(self):
        # If open-board rewrite failed and a same-minute update changed `where` (keeping `at`
        # and `goal_version` equal), retrying with the same reason must update the archived row
        # in place instead of keeping stale `where` and deleting the updated open row.
        base = {
            "id": 69, "what": "retry updated payload", "where": "old.md", "status": "推进中",
            "who": "lead", "at": "12-01 10:00", "chat": MAIN, "sk": MAIN, "goal_version": 1,
        }
        updated_open = {**base, "where": "new.md"}
        self.write_board([updated_open])
        self.write_board([{
            **base, "status": "已归档", "done_at": "12-01 10:00",
            "archived": True, "archived_at": "2026-12-01T00:00:05+00:00",
            "archived_by": "leadbot", "archive_why": "obsolete", "archived_from": MAIN,
        }], name="board-done.jsonl")

        r = self.cli("archive", "69", "obsolete")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.read_jsonl("board.jsonl"), [])
        done_rows = [row for row in self.read_jsonl("board-done.jsonl") if row["id"] == 69]
        self.assertEqual(len(done_rows), 1)
        self.assertEqual(done_rows[0]["where"], "new.md")
        self.assertEqual(done_rows[0]["archive_why"], "obsolete")

    def test_resume_after_cross_channel_archive_clears_cross_channel_metadata(self):
        self.write_board([
            {"id": 80, "what": "cross-channel archived task", "where": "-", "status": "推进中",
             "who": "lead", "at": "12-01 10:00", "chat": MAIN, "sk": MAIN, "goal": True},
        ])
        r_arc = self.cli("archive", "80", "first archive", "--cross-channel", "ops cleanup", key=OTHER)
        self.assertEqual(r_arc.returncode, 0, r_arc.stderr)
        first_done = self.read_jsonl("board-done.jsonl")[0]
        self.assertEqual(first_done["cross_channel_why"], "ops cleanup")
        self.assertEqual(first_done["cross_channel_by"], "leadbot")
        self.assertEqual(first_done["cross_channel_from"], OTHER)

        # Resume in owning chat must strip cross-channel audit fields from the open row.
        r_res = self.cli("resume", "80", key=MAIN)
        self.assertEqual(r_res.returncode, 0, r_res.stderr)
        open_80 = next(r for r in self.read_jsonl("board.jsonl") if r["id"] == 80)
        for key in ("cross_channel_why", "cross_channel_by", "cross_channel_from"):
            self.assertNotIn(key, open_80)

        # Re-archiving from owning chat without --cross-channel must not inherit stale audit fields.
        r_arc2 = self.cli("archive", "80", "second archive", key=MAIN)
        self.assertEqual(r_arc2.returncode, 0, r_arc2.stderr)
        second_done = self.read_jsonl("board-done.jsonl")[-1]
        self.assertEqual(second_done["archive_why"], "second archive")
        for key in ("cross_channel_why", "cross_channel_by", "cross_channel_from"):
            self.assertNotIn(key, second_done)

    def test_done_does_not_overwrite_stale_archived_row_with_same_id_and_at(self):
        # Even if a stale archived row with the same id/at/goal_version remains in board-done.jsonl,
        # normal board done must append a separate completed record instead of overwriting the archive row.
        open_row = {
            "id": 67, "what": "normal task", "where": "-", "status": "推进中",
            "who": "lead", "at": "12-01 10:00", "chat": MAIN, "sk": MAIN, "goal_version": 1,
        }
        stale_archived = {
            **open_row, "status": "已归档", "done_at": "12-01 10:01",
            "archived": True, "archived_at": "2026-12-01T00:01:00+00:00",
            "archived_by": "leadbot", "archive_why": "old archive", "archived_from": MAIN,
        }
        self.write_board([open_row])
        self.write_board([stale_archived], name="board-done.jsonl")

        r = self.cli("done", "67", "0")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.read_jsonl("board.jsonl"), [])
        done_rows = [row for row in self.read_jsonl("board-done.jsonl") if row["id"] == 67]
        self.assertEqual(len(done_rows), 2)
        self.assertTrue(done_rows[0].get("archived"))
        self.assertEqual(done_rows[0]["archive_why"], "old archive")
        self.assertEqual(done_rows[1]["status"], "已完成")
        self.assertNotIn("archived", done_rows[1])

        # Calling _persist_archived_done_locked directly with a non-archived record must also append.
        code = (
            "import importlib.util\n"
            f"spec = importlib.util.spec_from_file_location('board', {str(HERE / 'board.py')!r})\n"
            "m = importlib.util.module_from_spec(spec); spec.loader.exec_module(m)\n"
            "with m._locked():\n"
            "    m._persist_archived_done_locked({'id': 68, 'at': '12-01 10:00', 'goal_version': 1, 'status': '已归档', 'archived': True, 'archive_why': 'keep'})\n"
            "    m._persist_archived_done_locked({'id': 68, 'at': '12-01 10:00', 'goal_version': 1, 'status': '已完成'})\n"
        )
        r_direct = subprocess.run([sys.executable, "-I", "-c", code], capture_output=True, text=True, env=self.base_env, timeout=30)
        self.assertEqual(r_direct.returncode, 0, r_direct.stderr)
        rows_68 = [row for row in self.read_jsonl("board-done.jsonl") if row["id"] == 68]
        self.assertEqual(len(rows_68), 2)
        self.assertTrue(rows_68[0].get("archived"))
        self.assertEqual(rows_68[1]["status"], "已完成")


if __name__ == "__main__":
    unittest.main()
