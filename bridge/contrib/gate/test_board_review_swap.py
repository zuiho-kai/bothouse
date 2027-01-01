"""Tests for review-fix swap state machine, anti-self-review guards, and CLI."""
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))


def _make_nobridge(root: Path) -> str:
    script = root / "nobridge"
    script.write_text(
        '#!/bin/sh\n'
        '[ "$2" = transition ] && { echo \'{"known":false}\'; exit 0; }\n'
        '[ "$2" = check ] && { echo \'{"allowed":true,"message":"current task verified"}\'; exit 0; }\n'
        'exit 1\n',
        encoding="utf-8",
    )
    script.chmod(0o755)
    return str(script)


class ReviewSwapUnitTest(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.root = Path(self._tmp.name)
        self.board_dir = self.root / "board"
        self.board_dir.mkdir()
        self.data_dir = self.root / "data"
        self.data_dir.mkdir()
        self.nobridge = _make_nobridge(self.root)
        self.env_patch = patch.dict(
            os.environ,
            {
                "HOME": str(self.root),
                "BOARD_DIR": str(self.board_dir),
                "BOTHOUSE_DATA_DIR": str(self.data_dir),
                "CC_DATA_DIR": str(self.data_dir),
                "GATE_SETUP_DIR": str(self.root / "setup"),
                "CC_BIN": self.nobridge,
                "CC_PROJECT": "lead-c",
                "CC_SESSION_KEY": "room:chat",
            },
            clear=False,
        )
        self.env_patch.start()
        import board
        self.board = board
        self.dir_patch = patch.object(board, "DIR", self.board_dir)
        self.dir_patch.start()

    def tearDown(self):
        self.dir_patch.stop()
        self.env_patch.stop()
        self._tmp.cleanup()

    def _seed(self, *rows):
        (self.board_dir / "board.jsonl").write_text(
            "".join(json.dumps(r, ensure_ascii=False) + "\n" for r in rows),
            encoding="utf-8",
        )

    def _rows(self, name="board.jsonl"):
        p = self.board_dir / name
        if not p.exists():
            return []
        return [json.loads(line) for line in p.read_text(encoding="utf-8").splitlines() if line.strip()]

    def _cli(self, *args, project="lead-c", session_key="room:chat"):
        env = {
            "PATH": os.environ.get("PATH", "/usr/bin:/bin"),
            "HOME": str(self.root),
            "BOARD_DIR": str(self.board_dir),
            "BOTHOUSE_DATA_DIR": str(self.data_dir),
            "CC_DATA_DIR": str(self.data_dir),
            "GATE_SETUP_DIR": str(self.root / "setup"),
            "CC_BIN": self.nobridge,
            "CC_PROJECT": project,
        }
        if session_key is not None:
            env["CC_SESSION_KEY"] = session_key
        return subprocess.run(
            [sys.executable, "-I", str(HERE / "board.py"), *args],
            env=env,
            text=True,
            capture_output=True,
            timeout=15,
        )

    def test_constants_and_actor_matching(self):
        self.assertEqual(self.board.REVIEW_SWAP_LIMIT, 2)
        self.assertEqual(self.board._strip_ws_prefix("工作区1worker"), "worker")
        self.assertEqual(self.board._strip_ws_prefix("工作区12 alice"), "alice")
        self.assertEqual(self.board._strip_ws_prefix("bob"), "bob")
        self.assertEqual(self.board._strip_ws_prefix(""), "")
        self.assertEqual(self.board._strip_ws_prefix(None), "")

        self.assertTrue(self.board.actor_matches("Alice", "alice"))
        self.assertTrue(self.board.actor_matches("工作区1worker", "worker"))
        self.assertTrue(self.board.actor_matches("worker", "工作区2Worker"))
        self.assertFalse(self.board.actor_matches("", ""))
        self.assertFalse(self.board.actor_matches("alice", ""))
        self.assertFalse(self.board.actor_matches("工作区1", "工作区2"))
        self.assertFalse(self.board.actor_matches("author-a", "reviewer-b"))

    def test_is_self_review_fix_and_pass_guard(self):
        item = {
            "id": 1,
            "original_author": "author-a",
            "fix_author": "reviewer-b",
            "fix_commit": "abc1234",
            "swap_state": "awaiting_author_verify",
            "reviewer": "author-a",
        }
        self.assertTrue(self.board.is_self_review_fix(item, "reviewer-b"))
        self.assertTrue(self.board.is_self_review_fix(item, "工作区3REVIEWER-B"))
        self.assertFalse(self.board.is_self_review_fix(item, "author-a"))
        self.assertFalse(self.board.is_self_review_fix(item, ""))
        self.assertTrue(self.board.is_self_review_fix({**item, "swap_state": "escalated"}, "reviewer-b"))
        self.assertTrue(self.board.is_self_review_fix({**item, "swap_state": "resolved"}, "reviewer-b"))
        self.assertFalse(self.board.is_self_review_fix({**item, "swap_state": ""}, "reviewer-b"))

        with self.assertRaises(ValueError) as ctx:
            self.board._check_review_fix_pass_allowed(item, viewer="reviewer-b")
        self.assertIn("reviewer-b", str(ctx.exception))

        self.board._check_review_fix_pass_allowed(item, viewer="author-a")

        with patch.dict(os.environ, {"CC_PROJECT": "reviewer-b"}):
            with self.assertRaises(ValueError):
                self.board._check_review_fix_pass_allowed(item)

    def test_review_fix_round1_swap_and_fields(self):
        self._seed({
            "id": 10,
            "what": "implement pagination",
            "where": "notes.md",
            "status": "已交回待验收",
            "who": "工作区1author-a",
            "dispatcher": "lead-c",
            "chat": "room:chat",
            "paused": "12-20 10:00",
            "pause_why": "temp",
            "halted": True,
            "review_rejected": "old issue",
        })
        res = self.board.review_fix(10, by="reviewer-b", commit="abc1234def", note="fix boundary condition")
        self.assertEqual(res["outcome"], "swapped")
        self.assertEqual(res["verifier"], "author-a")
        self.assertEqual(res["swap_count"], 1)

        row = self._rows()[0]
        self.assertEqual(row["original_author"], "author-a")
        self.assertEqual(row["fix_author"], "reviewer-b")
        self.assertEqual(row["fix_commit"], "abc1234def")
        self.assertEqual(row["fix_commits"], ["abc1234def"])
        self.assertEqual(row["swap_count"], 1)
        self.assertEqual(row["swap_limit"], 2)
        self.assertEqual(row["swap_state"], "awaiting_author_verify")
        self.assertEqual(row["swap_note"], "fix boundary condition")
        self.assertEqual(row["reviewer"], "author-a")
        self.assertTrue(row.get("returned_at"))
        self.assertEqual(row["status"], "待核增量(abc1234)")
        for cleared in ("review_rejected", "paused", "pause_why", "halted"):
            self.assertNotIn(cleared, row)

        events = self._rows("board-events.jsonl")
        self.assertTrue(any(e.get("kind") == "review_fix_swap" and e.get("id") == "10" for e in events))

    def test_review_fix_round2_swap_back_and_cap_escalation(self):
        self._seed({
            "id": 11,
            "what": "fix cache key",
            "where": "notes.md",
            "status": "已交回待验收",
            "who": "工作区1author-a",
            "executor": "author-a",
            "dispatcher": "lead-c",
            "chat": "room:chat",
        })
        r1 = self.board.review_fix(11, by="reviewer-b", commit="111aaaa", note="round1 fix")
        self.assertEqual((r1["outcome"], r1["verifier"], r1["swap_count"]), ("swapped", "author-a", 1))

        r2 = self.board.review_fix(11, by="author-a", commit="222bbbb", note="round2 adjust")
        self.assertEqual((r2["outcome"], r2["verifier"], r2["swap_count"]), ("swapped", "reviewer-b", 2))
        row2 = self._rows()[0]
        self.assertEqual(row2["original_author"], "author-a")
        self.assertEqual(row2["fix_author"], "author-a")
        self.assertEqual(row2["fix_commit"], "222bbbb")
        self.assertEqual(row2["fix_commits"], ["111aaaa", "222bbbb"])
        self.assertEqual(row2["reviewer"], "reviewer-b")
        self.assertEqual(row2["swap_state"], "awaiting_author_verify")

        r3 = self.board.review_fix(11, by="reviewer-b", commit="333cccc", note="still disagree")
        self.assertEqual((r3["outcome"], r3["reason"]), ("escalated", "limit"))
        row3 = self._rows()[0]
        self.assertEqual(row3["swap_state"], "escalated")
        self.assertEqual(row3["swap_limit"], 2)
        self.assertEqual(row3["swap_count"], 2)
        self.assertEqual(row3["status"], "审改互换达上限待拍板")
        self.assertIn("身份互换已达上限（2 次）", row3["swap_note"])
        self.assertIn("still disagree", row3["swap_note"])

        events = self._rows("board-events.jsonl")
        self.assertTrue(any(e.get("kind") == "review_swap_escalated" and e.get("id") == "11" for e in events))

    def test_review_fix_custom_limit_and_drift_escalation(self):
        self._seed(
            {"id": 12, "what": "task a", "who": "author-a", "dispatcher": "lead-c", "chat": "room:chat"},
            {"id": 13, "what": "task b", "who": "author-a", "dispatcher": "lead-c", "chat": "room:chat"},
        )
        r1 = self.board.review_fix(12, by="reviewer-b", commit="aaa1111", limit=1)
        self.assertEqual(r1["outcome"], "swapped")
        r2 = self.board.review_fix(12, by="author-a", commit="bbb2222")
        self.assertEqual((r2["outcome"], r2["reason"]), ("escalated", "limit"))
        self.assertIn("1 次", r2["item"]["swap_note"])

        with self.assertRaises(ValueError):
            self.board.review_fix(13, by="reviewer-b", commit="ccc3333", limit=0)

        rd = self.board.review_fix(13, by="reviewer-b", drift=True, note="requirement ambiguity")
        self.assertEqual((rd["outcome"], rd["reason"]), ("escalated", "drift"))
        row13 = next(r for r in self._rows() if r["id"] == 13)
        self.assertEqual(row13["original_author"], "author-a")
        self.assertEqual(row13["swap_state"], "escalated")
        self.assertEqual(row13["swap_note"], "requirement ambiguity")
        self.assertEqual(row13["status"], "审改分歧待拍板")
        self.assertEqual(row13["reviewer"], "lead-c")
        self.assertTrue(row13.get("returned_at"))

    def test_review_fix_validation_errors(self):
        self._seed({
            "id": 14,
            "what": "validate input",
            "who": "工作区1author-a",
            "dispatcher": "lead-c",
            "chat": "room:chat",
        })
        self.assertIsNone(self.board.review_fix(999, by="reviewer-b", commit="abc1234"))
        with self.assertRaises(ValueError):
            self.board.review_fix(14, by="", commit="abc1234")
        with self.assertRaises(ValueError):
            self.board.review_fix(14, by="reviewer-b", commit="")
        with self.assertRaises(ValueError):
            self.board.review_fix(14, by="reviewer-b", commit="--amend")
        with self.assertRaises(ValueError):
            self.board.review_fix(14, by="author-a", commit="abc1234")
        with self.assertRaises(ValueError):
            self.board.review_fix(14, by="工作区2author-a", commit="abc1234")

        self.board.review_fix(14, by="reviewer-b", commit="abc1234")
        with self.assertRaises(ValueError):
            self.board.review_fix(14, by="reviewer-b", commit="def5678")

    def test_cli_review_fix_and_anti_self_review_on_done_and_accepted(self):
        self._seed(
            {"id": 20, "what": "api fix", "who": "工作区1author-a", "dispatcher": "lead-c", "chat": "room:chat"},
            {"id": 21, "what": "cli fix", "who": "工作区1author-a", "dispatcher": "lead-c", "chat": "room:chat"},
        )
        # Round-1 self-review via CLI should return clear ValueError message, not generic numeric error.
        bad_self = self._cli("review-fix", "20", "--by", "author-a", "--commit", "aaa1111")
        self.assertNotEqual(bad_self.returncode, 0)
        self.assertIn("原作者", bad_self.stderr)
        self.assertNotIn("要是数字", bad_self.stderr)

        # Valid review-fix via CLI
        ok_rf = self._cli(
            "review-fix", "20",
            "--by", "reviewer-b",
            "--commit", "aaa1111",
            "--original-author", "author-a",
            "--note", "tighten validation",
            "--limit", "2",
        )
        self.assertEqual(ok_rf.returncode, 0, ok_rf.stderr)

        # Fix author cannot self-approve via accepted or done (even with workspace prefix)
        for proj in ("reviewer-b", "工作区2reviewer-b"):
            r_acc = self._cli("accepted", "20", project=proj)
            self.assertNotEqual(r_acc.returncode, 0, proj)
            self.assertIn("自审", r_acc.stderr)
            r_done = self._cli("done", "20", "0", project=proj)
            self.assertNotEqual(r_done.returncode, 0, proj)
            self.assertIn("自审", r_done.stderr)
        self.assertEqual(len(self._rows()), 2)
        self.assertEqual(self._rows("board-done.jsonl"), [])

        # Original author can accept cleanly
        r_pass = self._cli("accepted", "20", project="author-a")
        self.assertEqual(r_pass.returncode, 0, r_pass.stderr)
        done_rows = self._rows("board-done.jsonl")
        self.assertEqual(len(done_rows), 1)
        self.assertEqual(done_rows[0]["id"], 20)
        self.assertTrue(done_rows[0].get("review_accepted_at"))

        # Test done path for original author on #21
        ok_rf2 = self._cli("review-fix", "21", "--by", "reviewer-b", "--commit", "bbb2222")
        self.assertEqual(ok_rf2.returncode, 0, ok_rf2.stderr)
        r_done_ok = self._cli("done", "21", "0", project="author-a")
        self.assertEqual(r_done_ok.returncode, 0, r_done_ok.stderr)
        self.assertEqual(self._rows(), [])

    def test_rebind_keeps_swap_record_and_only_drops_the_previous_handback(self):
        self._seed({
            "id": 30,
            "what": "rework task",
            "who": "工作区1author-a",
            "dispatcher": "lead-c",
            "chat": "room:chat",
        })
        self.board.review_fix(30, by="reviewer-b", commit="abc1234", note="small fix")
        before = self._rows()[0]
        self.board.rebind(30, "room:ws2", chat="room:chat")
        row = self._rows()[0]
        for key in ("original_author", "fix_author", "fix_commit", "fix_commits", "reviewer",
                    "swap_count", "swap_limit", "swap_state", "swap_note", "swap_updated_at"):
            self.assertEqual(row[key], before[key], key)
        self.assertEqual(row["ws"], "room:ws2")
        self.assertNotIn("returned_at", row)

    def test_continued_card_registers_second_swap_then_hits_cap(self):
        self._seed(
            {"id": 31, "what": "impl", "who": "工作区1author-a", "executor": "author-a",
             "dispatcher": "lead-c", "chat": "room:chat"},
            {"id": 32, "what": "review", "who": "工作区2reviewer-b", "executor": "reviewer-b",
             "dispatcher": "lead-c", "chat": "room:chat", "task_kind": "review", "review_target": 31},
        )
        self.board.review_fix(32, by="reviewer-b", commit="111aaaa")
        self.board.rebind(31, "room:ws1")
        # The registered fix author stays blocked while the card is being continued.
        for card in ("31", "32"):
            blocked = self._cli("accepted", card, project="reviewer-b")
            self.assertNotEqual(blocked.returncode, 0, card)
            self.assertIn("自审", blocked.stderr)

        r2 = self.board.review_fix(31, by="author-a", commit="222bbbb")
        self.assertEqual((r2["outcome"], r2["verifier"], r2["swap_count"]), ("swapped", "reviewer-b", 2))
        target, review = self._rows()
        self.assertEqual(target["fix_commits"], ["111aaaa", "222bbbb"])
        for key in ("original_author", "fix_author", "fix_commit", "swap_count", "swap_limit", "swap_state", "reviewer"):
            self.assertEqual(review[key], target[key], key)

        self.board.rebind(31, "room:ws1")
        for card in ("31", "32"):
            blocked = self._cli("accepted", card, project="author-a")
            self.assertNotEqual(blocked.returncode, 0, card)
            self.assertIn("自审", blocked.stderr)
        # The guard must not point the fix author back at themselves once the reviewer is unset.
        self.assertNotIn("请由 author-a", self._cli("accepted", "31", project="author-a").stderr)

        self.board.rebind(32, "room:ws2")
        r3 = self.board.review_fix(32, by="reviewer-b", commit="333cccc")
        self.assertEqual((r3["outcome"], r3["reason"]), ("escalated", "limit"))
        for row in self._rows():
            self.assertEqual((row["swap_state"], row["swap_count"], row["fix_author"], row["fix_commit"]),
                             ("escalated", 2, "reviewer-b", "333cccc"))
            self.assertEqual(row["fix_commits"], ["111aaaa", "222bbbb", "333cccc"])

    def test_continuing_both_cards_in_either_order_keeps_records_aligned(self):
        keys = ("original_author", "fix_author", "fix_commit", "swap_count", "swap_limit", "swap_state")
        for base, order in ((40, (0, 1)), (50, (1, 0))):
            with self.subTest(order=order):
                target, review = base, base + 1
                self._seed(
                    {"id": target, "what": "impl", "who": "工作区1author-a", "executor": "author-a",
                     "dispatcher": "lead-c", "chat": "room:chat"},
                    {"id": review, "what": "review", "who": "工作区2reviewer-b", "executor": "reviewer-b",
                     "dispatcher": "lead-c", "chat": "room:chat", "task_kind": "review", "review_target": target},
                )

                def continue_both(count, fix_author):
                    for i in order:
                        self.board.rebind((target, review)[i], f"room:ws{i}")
                        rows = self._rows()
                        self.assertEqual((rows[1].get("swap_count"), rows[1].get("fix_author"), rows[1].get("swap_target")),
                                         (count, fix_author, target))
                        self.assertEqual([rows[0].get(k) for k in keys], [rows[1].get(k) for k in keys])
                    for card in (target, review):
                        blocked = self._cli("accepted", str(card), project=fix_author)
                        self.assertNotEqual(blocked.returncode, 0, card)
                        self.assertIn("自审", blocked.stderr)

                self.board.review_fix(review, by="reviewer-b", commit="111aaaa")
                continue_both(1, "reviewer-b")
                self.assertEqual(self.board.review_fix(target, by="author-a", commit="222bbbb")["swap_count"], 2)
                continue_both(2, "author-a")
                passed = self._cli("accepted", str(target), project="reviewer-b")
                self.assertEqual(passed.returncode, 0, passed.stderr)

    def test_rebind_does_not_lift_escalation(self):
        self._seed({"id": 33, "what": "impl", "who": "工作区1author-a", "executor": "author-a",
                    "dispatcher": "lead-c", "chat": "room:chat"})
        self.board.review_fix(33, by="reviewer-b", commit="111aaaa")
        self.board.review_fix(33, by="author-a", drift=True, note="scope mismatch")
        self.board.rebind(33, "room:ws1")
        with self.assertRaises(ValueError) as ctx:
            self.board.review_fix(33, by="author-a", commit="222bbbb")
        self.assertIn("review-resolve", str(ctx.exception))
        self.assertNotIn("rebind", str(ctx.exception))
        with self.assertRaises(ValueError):
            self.board.review_resolve(33, note="self clear", by="reviewer-b")

        self.board.review_resolve(33, note="keep original scope", by="lead-c")
        self.board.rebind(33, "room:ws1")
        self.assertEqual(self._rows()[0]["swap_resolution"], "keep original scope")
        res = self.board.review_fix(33, by="author-a", commit="222bbbb")
        self.assertEqual((res["outcome"], res["swap_count"]), ("swapped", 2))

    def test_redispatch_as_new_card_starts_a_clean_swap_record(self):
        self._seed({"id": 34, "what": "impl", "who": "工作区1author-a", "executor": "author-a",
                    "dispatcher": "lead-c", "chat": "room:chat"})
        self.board.review_fix(34, by="reviewer-b", commit="111aaaa")
        # Another executor taking over the same card inherits its commits and swap record.
        self.board.update(34, "已交接", who="工作区3worker-d", executor="worker-d")
        self.board.rebind(34, "room:ws3")
        res = self.board.review_fix(34, by="worker-d", commit="222bbbb")
        self.assertEqual((res["verifier"], res["swap_count"]), ("reviewer-b", 2))

        new_id = self.board.add("impl from scratch", "notes.md", "排队", "待接手", chat="room:chat")
        self.board.update(new_id, "已交接", who="工作区3worker-d", executor="worker-d")
        self.board.rebind(new_id, "room:ws3")
        fresh = next(r for r in self._rows() if r["id"] == new_id)
        self.assertFalse([k for k in fresh if k.startswith(("swap_", "fix_")) or k == "original_author"])
        res = self.board.review_fix(new_id, by="reviewer-b", commit="333cccc")
        self.assertEqual((res["verifier"], res["swap_count"]), ("worker-d", 1))

    def test_display_name_and_project_key_canonical_identity(self):
        setup_dir = self.root / "setup"
        setup_dir.mkdir(exist_ok=True)
        team = {
            "lead": {"name": "Lead C", "aliases": ["lead-c"], "id": "lead-id"},
            "subs": {
                "reviewer-b": {"name": "Reviewer B", "aliases": ["rev-b", "reviewer-b"], "id": "rev-id"},
                "author-a": {"name": "Author A", "aliases": ["auth-a", "author-a"], "id": "auth-id"},
            },
        }
        (setup_dir / "gate-team.json").write_text(json.dumps(team), encoding="utf-8")

        self.assertTrue(self.board.actor_matches("Reviewer B", "reviewer-b"))
        self.assertTrue(self.board.actor_matches("工作区2Reviewer B", "reviewer-b"))
        self.assertTrue(self.board.actor_matches("rev-b", "Reviewer B"))
        self.assertTrue(self.board.actor_matches("<@rev-id>", "reviewer-b"))
        self.assertTrue(self.board.actor_matches("Lead C", "lead-c"))
        self.assertFalse(self.board.actor_matches("Author A", "reviewer-b"))

        self._seed({
            "id": 40,
            "what": "alias check",
            "who": "工作区1Author A",
            "executor": "Author A",
            "dispatcher": "Lead C",
            "chat": "room:chat",
        })
        # Author cannot register first-round fix even when passing display name vs project key.
        with self.assertRaises(ValueError):
            self.board.review_fix(40, by="author-a", commit="aaa1111")

        # Registering via display name canonicalizes to project key and blocks project key approval.
        rf = self._cli("review-fix", "40", "--by", "Reviewer B", "--commit", "abc1234", project="reviewer-b")
        self.assertEqual(rf.returncode, 0, rf.stderr)
        row = self._rows()[0]
        self.assertEqual(row["fix_author"], "reviewer-b")
        self.assertEqual(row["original_author"], "author-a")

        for cmd_args in (["accepted", "40"], ["done", "40", "0"]):
            r_self = self._cli(*cmd_args, project="reviewer-b")
            self.assertNotEqual(r_self.returncode, 0, cmd_args)
            self.assertIn("自审", r_self.stderr)

        # Even if a pre-existing row stores a raw display name, self-approval via project key is blocked.
        self._seed({
            "id": 41,
            "what": "legacy display fix author",
            "who": "工作区1author-a",
            "original_author": "Author A",
            "fix_author": "Reviewer B",
            "fix_commit": "def5678",
            "swap_state": "awaiting_author_verify",
            "reviewer": "Author A",
            "chat": "room:chat",
        })
        r_legacy = self._cli("accepted", "41", project="reviewer-b")
        self.assertNotEqual(r_legacy.returncode, 0)
        self.assertIn("自审", r_legacy.stderr)

    def test_escalated_state_blocks_self_approval_and_unapproved_resume(self):
        self._seed({
            "id": 50,
            "what": "escalated guard",
            "who": "工作区1author-a",
            "executor": "author-a",
            "dispatcher": "lead-c",
            "chat": "room:chat",
        })
        self.board.review_fix(50, by="reviewer-b", commit="111aaaa", note="round 1")
        esc = self.board.review_fix(50, by="author-a", drift=True, note="scope mismatch")
        self.assertEqual((esc["outcome"], esc["reason"]), ("escalated", "drift"))

        # Escalated state MUST NOT lift anti-self-review on done/accepted.
        for cmd_args in (["accepted", "50"], ["done", "50", "0"]):
            r_self = self._cli(*cmd_args, project="reviewer-b")
            self.assertNotEqual(r_self.returncode, 0, cmd_args)
            self.assertIn("自审", r_self.stderr)

        # Unapproved review-fix in escalated state MUST be rejected.
        with self.assertRaises(ValueError) as ctx:
            self.board.review_fix(50, by="author-a", commit="222bbbb", note="try resume")
        self.assertIn("escalated", str(ctx.exception))

        # Fix author cannot self-resolve escalation.
        r_bad_res = self._cli("review-resolve", "50", "--note", "self clear", project="reviewer-b")
        self.assertNotEqual(r_bad_res.returncode, 0)
        self.assertIn("自审", r_bad_res.stderr)

        # Lead explicitly resolves escalation; fix_author still cannot self-approve, but swap can resume.
        r_res = self._cli("review-resolve", "50", "--note", "keep original spec and adjust edge case", project="lead-c")
        self.assertEqual(r_res.returncode, 0, r_res.stderr)
        row = self._rows()[0]
        self.assertEqual(row["swap_state"], "resolved")
        self.assertEqual(row["swap_resolved_by"], "lead-c")
        self.assertEqual(row["fix_author"], "reviewer-b")

        r_still_self = self._cli("accepted", "50", project="reviewer-b")
        self.assertNotEqual(r_still_self.returncode, 0)
        self.assertIn("自审", r_still_self.stderr)

        r2 = self.board.review_fix(50, by="author-a", commit="222bbbb", note="applied agreed decision")
        self.assertEqual((r2["outcome"], r2["verifier"], r2["swap_count"]), ("swapped", "reviewer-b", 2))

    def test_independent_review_card_routes_swap_to_review_target(self):
        self._seed(
            {
                "id": 60,
                "what": "implement feature",
                "who": "工作区1author-a",
                "executor": "author-a",
                "dispatcher": "lead-c",
                "status": "已交回",
                "chat": "room:chat",
            },
            {
                "id": 61,
                "what": "independent review",
                "who": "工作区2reviewer-b",
                "executor": "reviewer-b",
                "dispatcher": "lead-c",
                "status": "在做",
                "task_kind": "review",
                "review_target": 60,
                "chat": "room:chat",
            },
        )
        res = self.board.review_fix(61, by="reviewer-b", commit="def5678", note="fixed edge bug")
        self.assertEqual(res["outcome"], "swapped")
        self.assertEqual(res["target_id"], 60)
        self.assertEqual(res["review_id"], 61)
        self.assertEqual(res["verifier"], "author-a")

        rows = {r["id"]: r for r in self._rows()}
        self.assertEqual(rows[60]["original_author"], "author-a")
        self.assertEqual(rows[60]["fix_author"], "reviewer-b")
        self.assertEqual(rows[60]["fix_commit"], "def5678")
        self.assertEqual(rows[60]["swap_state"], "awaiting_author_verify")
        self.assertEqual(rows[60]["reviewer"], "author-a")
        self.assertEqual(rows[61]["original_author"], "author-a")
        self.assertEqual(rows[61]["fix_author"], "reviewer-b")
        self.assertEqual(rows[61]["swap_target"], 60)
        self.assertEqual(rows[61]["swap_state"], "awaiting_author_verify")

        # Missing target without --original-author must fail explicitly, never treat reviewer as author.
        self._seed({
            "id": 62,
            "what": "orphan review card",
            "who": "工作区2reviewer-b",
            "executor": "reviewer-b",
            "dispatcher": "lead-c",
            "task_kind": "review",
            "review_target": 999,
            "chat": "room:chat",
        })
        with self.assertRaises(ValueError) as ctx:
            self.board.review_fix(62, by="reviewer-b", commit="fff9999")
        self.assertIn("999", str(ctx.exception))

    def test_linked_review_card_enforces_target_authority_when_mirror_missing(self):
        # Scenario (a): review-fix recorded directly on target card; linked review card has empty swap fields.
        for action in (["accepted", "71"], ["done", "71", "0"]):
            with self.subTest(action=action[0]):
                self._seed(
                    {
                        "id": 70,
                        "what": "implement feature",
                        "who": "工作区1author-a",
                        "executor": "author-a",
                        "dispatcher": "lead-c",
                        "status": "已交回",
                        "chat": "room:chat",
                    },
                    {
                        "id": 71,
                        "what": "independent review",
                        "who": "工作区2reviewer-b",
                        "executor": "reviewer-b",
                        "dispatcher": "lead-c",
                        "status": "已交回",
                        "task_kind": "review",
                        "review_target": 70,
                        "chat": "room:chat",
                    },
                )
                r_reg = self._cli("review-fix", "70", "--by", "reviewer-b", "--commit", "111aaaa", project="reviewer-b")
                self.assertEqual(r_reg.returncode, 0, r_reg.stderr)

                # Fix author must be rejected when attempting to close the linked review card.
                r_self = self._cli(*action, project="reviewer-b")
                self.assertNotEqual(r_self.returncode, 0, f"{action} should reject fix_author")
                self.assertIn("自审", r_self.stderr)
                self.assertIn(71, [r["id"] for r in self._rows()])

                # Legitimate non-fix-author (original author) is allowed to close the linked review card.
                r_ok = self._cli(*action, project="author-a")
                self.assertEqual(r_ok.returncode, 0, r_ok.stderr)
                self.assertNotIn(71, [r["id"] for r in self._rows()])

        # Archived target in board-done.jsonl still guards an unmirrored linked review card.
        self._seed(
            {
                "id": 72,
                "what": "implement archived feature",
                "who": "工作区1author-a",
                "executor": "author-a",
                "dispatcher": "lead-c",
                "status": "已交回",
                "chat": "room:chat",
            },
            {
                "id": 73,
                "what": "independent review archived target",
                "who": "工作区2reviewer-b",
                "executor": "reviewer-b",
                "dispatcher": "lead-c",
                "status": "已交回",
                "task_kind": "review",
                "review_target": 72,
                "chat": "room:chat",
            },
        )
        self.assertEqual(self._cli("review-fix", "72", "--by", "reviewer-b", "--commit", "111aaaa", project="reviewer-b").returncode, 0)
        self.assertEqual(self._cli("accepted", "72", project="author-a").returncode, 0)
        r_arch_self = self._cli("accepted", "73", project="reviewer-b")
        self.assertNotEqual(r_arch_self.returncode, 0)
        self.assertIn("自审", r_arch_self.stderr)
        r_arch_ok = self._cli("accepted", "73", project="author-a")
        self.assertEqual(r_arch_ok.returncode, 0, r_arch_ok.stderr)

    def test_linked_review_card_enforces_latest_target_authority_over_stale_mirror(self):
        # Scenario (b): round 1 on review card (fix_author=reviewer-b), round 2 on target card (fix_author=author-a).
        for action in (["accepted", "81"], ["done", "81", "0"]):
            with self.subTest(mode="cli_multi_round", action=action[0]):
                self._seed(
                    {
                        "id": 80,
                        "what": "implement feature",
                        "who": "工作区1author-a",
                        "executor": "author-a",
                        "dispatcher": "lead-c",
                        "status": "已交回",
                        "chat": "room:chat",
                    },
                    {
                        "id": 81,
                        "what": "independent review",
                        "who": "工作区2reviewer-b",
                        "executor": "reviewer-b",
                        "dispatcher": "lead-c",
                        "status": "已交回",
                        "task_kind": "review",
                        "review_target": 80,
                        "chat": "room:chat",
                    },
                )
                self.assertEqual(self._cli("review-fix", "81", "--by", "reviewer-b", "--commit", "111aaaa", project="reviewer-b").returncode, 0)
                self.assertEqual(self._cli("review-fix", "80", "--by", "author-a", "--commit", "222bbbb", project="author-a").returncode, 0)

                # Latest fix author (author-a) MUST be blocked from closing review card 81.
                r_self = self._cli(*action, project="author-a")
                self.assertNotEqual(r_self.returncode, 0, f"{action} must block author-a")
                self.assertIn("自审", r_self.stderr)
                self.assertIn(81, [r["id"] for r in self._rows()])

                # Non-fix-author (reviewer-b) MUST be allowed to close review card 81.
                r_ok = self._cli(*action, project="reviewer-b")
                self.assertEqual(r_ok.returncode, 0, r_ok.stderr)
                self.assertNotIn(81, [r["id"] for r in self._rows()])

        # Explicit stale mirror persisted on disk (e.g. target updated out-of-band by stage handoff).
        for action in (["accepted", "83"], ["done", "83", "0"]):
            with self.subTest(mode="disk_stale_mirror", action=action[0]):
                self._seed(
                    {
                        "id": 82,
                        "what": "implement feature",
                        "who": "工作区1author-a",
                        "executor": "author-a",
                        "dispatcher": "lead-c",
                        "status": "待核增量(222bbbb)",
                        "original_author": "author-a",
                        "fix_author": "author-a",
                        "fix_commit": "222bbbb",
                        "fix_commits": ["111aaaa", "222bbbb"],
                        "swap_count": 2,
                        "swap_limit": 2,
                        "swap_state": "awaiting_author_verify",
                        "reviewer": "reviewer-b",
                        "chat": "room:chat",
                    },
                    {
                        "id": 83,
                        "what": "independent review stale mirror",
                        "who": "工作区2reviewer-b",
                        "executor": "reviewer-b",
                        "dispatcher": "lead-c",
                        "status": "已交回",
                        "task_kind": "review",
                        "review_target": 82,
                        "swap_target": 82,
                        "original_author": "author-a",
                        "fix_author": "reviewer-b",
                        "fix_commit": "111aaaa",
                        "swap_count": 1,
                        "swap_limit": 2,
                        "swap_state": "awaiting_author_verify",
                        "reviewer": "author-a",
                        "chat": "room:chat",
                    },
                )
                self.assertTrue(self.board.is_self_review_fix(self._rows()[1], "author-a"))
                self.assertFalse(self.board.is_self_review_fix(self._rows()[1], "reviewer-b"))

                r_self = self._cli(*action, project="author-a")
                self.assertNotEqual(r_self.returncode, 0)
                self.assertIn("自审", r_self.stderr)

                r_ok = self._cli(*action, project="reviewer-b")
                self.assertEqual(r_ok.returncode, 0, r_ok.stderr)

    def test_resolve_review_fix_item_archive_new_local_and_multihop_chains(self):
        # B1-a: post-archive new local review-fix on active review card must override archived target's older swap_count.
        for action in (["accepted", "91"], ["done", "91", "0"]):
            with self.subTest(case="archive_new_local", action=action[0]):
                (self.board_dir / "board-done.jsonl").write_text("", encoding="utf-8")
                self._seed(
                    {
                        "id": 90,
                        "what": "implement feature",
                        "who": "工作区1author-a",
                        "executor": "author-a",
                        "dispatcher": "lead-c",
                        "status": "已交回",
                        "chat": "room:chat",
                    },
                    {
                        "id": 91,
                        "what": "independent review post-archive fix",
                        "who": "工作区2reviewer-b",
                        "executor": "reviewer-b",
                        "dispatcher": "lead-c",
                        "status": "已交回",
                        "task_kind": "review",
                        "review_target": 90,
                        "chat": "room:chat",
                    },
                )
                self.assertEqual(self._cli("review-fix", "90", "--by", "reviewer-b", "--commit", "111aaaa", project="reviewer-b").returncode, 0)
                self.assertEqual(self._cli("review-fix", "90", "--by", "author-a", "--commit", "222bbbb", project="author-a").returncode, 0)
                self.assertEqual(self._cli("accepted", "90", project="reviewer-b").returncode, 0)
                self.assertEqual(self._cli("review-fix", "91", "--by", "reviewer-b", "--commit", "333cccc", project="reviewer-b").returncode, 0)

                row91 = next(r for r in self._rows() if r["id"] == 91)
                self.assertEqual(self.board.resolve_review_fix_item(row91).get("fix_author"), "reviewer-b")
                r_self = self._cli(*action, project="reviewer-b")
                self.assertNotEqual(r_self.returncode, 0)
                self.assertIn("自审", r_self.stderr)
                self.assertIn(91, [r["id"] for r in self._rows()])

                r_ok = self._cli(*action, project="author-a")
                self.assertEqual(r_ok.returncode, 0, r_ok.stderr)
                self.assertNotIn(91, [r["id"] for r in self._rows()])

        # Legacy persisted archive-new-local rows (without swap_updated_at) still prefer active card's post-archive commit.
        with self.subTest(case="archive_new_local_legacy_disk"):
            (self.board_dir / "board-done.jsonl").write_text(
                json.dumps(
                    {
                        "id": 92,
                        "what": "archived target",
                        "executor": "author-a",
                        "fix_author": "author-a",
                        "fix_commit": "222bbbb",
                        "fix_commits": ["111aaaa", "222bbbb"],
                        "swap_count": 2,
                        "swap_state": "awaiting_author_verify",
                        "returned_at": "2026-12-27T14:07:13.315508+00:00",
                        "review_accepted_at": "2026-12-27T14:07:13.442734+00:00",
                    },
                    ensure_ascii=False,
                )
                + "\n",
                encoding="utf-8",
            )
            self._seed(
                {
                    "id": 93,
                    "what": "active review",
                    "executor": "reviewer-b",
                    "task_kind": "review",
                    "review_target": 92,
                    "swap_target": 92,
                    "fix_author": "reviewer-b",
                    "fix_commit": "333cccc",
                    "fix_commits": ["333cccc"],
                    "swap_count": 1,
                    "swap_state": "awaiting_author_verify",
                    "returned_at": "2026-12-27T14:07:13.971693+00:00",
                    "chat": "room:chat",
                }
            )
            auth = self.board.resolve_review_fix_item(self._rows()[0])
            self.assertEqual((auth.get("id"), auth.get("fix_author")), (93, "reviewer-b"))

        # B1-b: active intermediate card without swap guard must not stop traversal at stale leaf.
        with self.subTest(case="multihop_stale_leaf"):
            (self.board_dir / "board-done.jsonl").write_text("", encoding="utf-8")
            self._seed(
                {
                    "id": 100,
                    "what": "root impl",
                    "executor": "author-a",
                    "fix_author": "reviewer-b",
                    "fix_commit": "111aaaa",
                    "fix_commits": ["111aaaa"],
                    "swap_count": 1,
                    "swap_state": "awaiting_author_verify",
                    "reviewer": "author-a",
                    "chat": "room:chat",
                },
                {
                    "id": 101,
                    "what": "intermediate active no guard",
                    "executor": "reviewer-b",
                    "task_kind": "review",
                    "review_target": 100,
                    "status": "已交回",
                    "chat": "room:chat",
                },
                {
                    "id": 102,
                    "what": "stale leaf review",
                    "executor": "reviewer-b",
                    "task_kind": "review",
                    "review_target": 101,
                    "fix_author": "author-a",
                    "fix_commit": "000dddd",
                    "swap_count": 1,
                    "swap_state": "awaiting_author_verify",
                    "reviewer": "reviewer-b",
                    "status": "已交回",
                    "chat": "room:chat",
                },
            )
            leaf = next(r for r in self._rows() if r["id"] == 102)
            auth = self.board.resolve_review_fix_item(leaf)
            self.assertEqual((auth.get("id"), auth.get("fix_author")), (100, "reviewer-b"))
            self.assertNotEqual(self._cli("accepted", "102", project="reviewer-b").returncode, 0)
            self.assertEqual(self._cli("accepted", "102", project="author-a").returncode, 0)

        # B1-c: archived intermediate card without swap guard must not break traversal before reaching active root.
        with self.subTest(case="multihop_archive_middle"):
            (self.board_dir / "board-done.jsonl").write_text(
                json.dumps(
                    {
                        "id": 111,
                        "what": "archived intermediate no guard",
                        "executor": "reviewer-b",
                        "task_kind": "review",
                        "review_target": 110,
                        "status": "已完成",
                    },
                    ensure_ascii=False,
                )
                + "\n",
                encoding="utf-8",
            )
            self._seed(
                {
                    "id": 110,
                    "what": "root impl",
                    "executor": "author-a",
                    "fix_author": "reviewer-b",
                    "fix_commit": "111aaaa",
                    "fix_commits": ["111aaaa"],
                    "swap_count": 1,
                    "swap_state": "awaiting_author_verify",
                    "reviewer": "author-a",
                    "chat": "room:chat",
                },
                {
                    "id": 112,
                    "what": "leaf review",
                    "executor": "reviewer-b",
                    "task_kind": "review",
                    "review_target": 111,
                    "status": "已交回",
                    "chat": "room:chat",
                },
            )
            leaf = next(r for r in self._rows() if r["id"] == 112)
            auth = self.board.resolve_review_fix_item(leaf)
            self.assertEqual((auth.get("id"), auth.get("fix_author")), (110, "reviewer-b"))
            self.assertNotEqual(self._cli("accepted", "112", project="reviewer-b").returncode, 0)
            self.assertEqual(self._cli("accepted", "112", project="author-a").returncode, 0)

        # B1-d: arbitrary acyclic multi-hop chain (5 links) resolves root without fixed 4-hop cap, and cycles terminate safely.
        with self.subTest(case="multihop_five_links_and_cycle"):
            (self.board_dir / "board-done.jsonl").write_text("", encoding="utf-8")
            self._seed(
                {
                    "id": 120,
                    "what": "root impl",
                    "executor": "author-a",
                    "fix_author": "reviewer-b",
                    "fix_commit": "111aaaa",
                    "fix_commits": ["111aaaa"],
                    "swap_count": 1,
                    "swap_state": "awaiting_author_verify",
                    "reviewer": "author-a",
                    "chat": "room:chat",
                },
                {"id": 121, "what": "hop1", "task_kind": "review", "review_target": 120, "chat": "room:chat"},
                {"id": 122, "what": "hop2", "task_kind": "review", "review_target": 121, "chat": "room:chat"},
                {"id": 123, "what": "hop3", "task_kind": "review", "review_target": 122, "chat": "room:chat"},
                {"id": 124, "what": "hop4", "task_kind": "review", "review_target": 123, "chat": "room:chat"},
                {"id": 125, "what": "leaf5", "task_kind": "review", "review_target": 124, "status": "已交回", "chat": "room:chat"},
                {"id": 130, "what": "cycle a", "task_kind": "review", "review_target": 131, "chat": "room:chat"},
                {"id": 131, "what": "cycle b", "task_kind": "review", "review_target": 130, "chat": "room:chat"},
            )
            leaf5 = next(r for r in self._rows() if r["id"] == 125)
            auth = self.board.resolve_review_fix_item(leaf5)
            self.assertEqual((auth.get("id"), auth.get("fix_author")), (120, "reviewer-b"))
            self.assertNotEqual(self._cli("accepted", "125", project="reviewer-b").returncode, 0)
            self.assertEqual(self._cli("accepted", "125", project="author-a").returncode, 0)

            cycle_a = next(r for r in self._rows() if r["id"] == 130)
            self.assertEqual(self.board.resolve_review_fix_item(cycle_a).get("id"), 130)

    def test_escalated_blocks_all_actors_including_initial_drift_until_resolved(self):
        # Case A: escalated after a fix blocks even non-fix-author and lead until explicit resolve.
        self._seed({
            "id": 200,
            "what": "escalated ordinary card",
            "who": "工作区1author-a",
            "executor": "author-a",
            "dispatcher": "lead-c",
            "chat": "room:chat",
        })
        self.board.review_fix(200, by="reviewer-b", commit="111aaaa", note="round 1")
        self.board.review_fix(200, by="author-a", drift=True, note="spec conflict")

        for actor in ("author-a", "lead-c", "reviewer-b"):
            for cmd in (["accepted", "200"], ["done", "200", "0"]):
                r = self._cli(*cmd, project=actor)
                self.assertNotEqual(r.returncode, 0, f"{actor} {cmd} must be blocked while escalated")
                self.assertIn("escalated", r.stderr)
        self.assertEqual(self._rows("board-done.jsonl"), [])

        # Explicit resolve restores non-fix-author approval while preserving fix_author exclusion.
        self.assertEqual(
            self._cli("review-resolve", "200", "--note", "keep v1 spec", project="lead-c").returncode,
            0,
        )
        self.assertNotEqual(self._cli("accepted", "200", project="reviewer-b").returncode, 0)
        self.assertEqual(self._cli("accepted", "200", project="author-a").returncode, 0)

        # Case B: initial drift with NO fix_author still blocks approval directly and via linked review card.
        self._seed(
            {
                "id": 201,
                "what": "initial drift target",
                "who": "工作区1author-a",
                "executor": "author-a",
                "dispatcher": "lead-c",
                "status": "已交回",
                "chat": "room:chat",
            },
            {
                "id": 202,
                "what": "initial drift review",
                "who": "工作区2reviewer-b",
                "executor": "reviewer-b",
                "dispatcher": "lead-c",
                "status": "已交回",
                "task_kind": "review",
                "review_target": 201,
                "chat": "room:chat",
            },
        )
        self.board.review_fix(201, by="reviewer-b", drift=True, note="initial ambiguity")
        self.assertNotIn("fix_author", next(r for r in self._rows() if r["id"] == 201))
        for card in ("201", "202"):
            for actor in ("author-a", "lead-c"):
                r = self._cli("done", card, "0", project=actor)
                self.assertNotEqual(r.returncode, 0, f"{actor} done {card} must be blocked on initial drift")
                self.assertIn("escalated", r.stderr)
        self.assertEqual(
            self._cli("review-resolve", "202", "--note", "clarified spec", project="lead-c").returncode,
            0,
        )
        self.assertEqual(self._cli("done", "202", "0", project="author-a").returncode, 0)
        self.assertEqual(self._cli("done", "201", "0", project="author-a").returncode, 0)

    def test_multihop_chain_register_and_resolve_share_root_authority(self):
        # leaf (212) -> middle (211) -> root (210)
        self._seed(
            {
                "id": 210,
                "what": "root impl",
                "who": "工作区1author-a",
                "executor": "author-a",
                "dispatcher": "lead-c",
                "status": "已交回",
                "chat": "room:chat",
            },
            {
                "id": 211,
                "what": "middle review",
                "who": "工作区2reviewer-b",
                "executor": "reviewer-b",
                "dispatcher": "lead-c",
                "status": "已交回",
                "task_kind": "review",
                "review_target": 210,
                "chat": "room:chat",
            },
            {
                "id": 212,
                "what": "leaf review",
                "who": "工作区3other-d",
                "executor": "other-d",
                "dispatcher": "lead-c",
                "status": "已交回",
                "task_kind": "review",
                "review_target": 211,
                "chat": "room:chat",
            },
        )
        # Round 1 on root, round 2 registered through leaf must update root and sync middle+leaf.
        self.board.review_fix(210, by="reviewer-b", commit="111aaaa")
        r2 = self.board.review_fix(212, by="other-d", commit="222bbbb")
        self.assertEqual(r2["target_id"], 210)
        self.assertEqual(r2["swap_count"], 2)
        rows = {r["id"]: r for r in self._rows()}
        for cid in (210, 211, 212):
            self.assertEqual((rows[cid]["fix_author"], rows[cid]["fix_commit"], rows[cid]["swap_count"]),
                             ("other-d", "222bbbb", 2), cid)
        # Approval guard on leaf must block latest fixer (other-d).
        self.assertNotEqual(self._cli("accepted", "212", project="other-d").returncode, 0)

        # Escalate root (simulate middle without escalated too) and resolve through leaf.
        self.board.review_fix(210, by="reviewer-b", drift=True, note="root drift")
        raw = self._rows()
        for r in raw:
            if r["id"] == 211:
                r["swap_state"] = "awaiting_author_verify"
        self._seed(*raw)

        res = self.board.review_resolve(212, note="approved root decision", by="lead-c")
        self.assertEqual(res["target_id"], 210)
        rows_after = {r["id"]: r for r in self._rows()}
        for cid in (210, 211, 212):
            self.assertEqual(rows_after[cid]["swap_state"], "resolved", cid)
        # Approval on leaf now passes for non-fixer reviewer-b, still blocks fixer other-d.
        self.assertNotEqual(self._cli("accepted", "212", project="other-d").returncode, 0)
        self.assertEqual(self._cli("accepted", "212", project="reviewer-b").returncode, 0)

    def test_swap_writes_are_refused_from_another_channel(self):
        self._seed({"id": 250, "what": "impl", "who": "工作区1author-a", "executor": "author-a",
                    "dispatcher": "lead-c", "chat": "room:other"})
        before = self._rows()
        for args in (("review-fix", "250", "--by", "reviewer-b", "--commit", "111aaaa"),
                     ("review-fix", "250", "--by", "reviewer-b", "--drift", "--note", "scope")):
            self.assertNotEqual(self._cli(*args, project="reviewer-b").returncode, 0)
            self.assertEqual(self._rows(), before)
        self.board.review_fix(250, by="reviewer-b", drift=True, note="scope")
        before = self._rows()
        self.assertNotEqual(self._cli("review-resolve", "250", "--note", "ok", "--by", "lead-c").returncode, 0)
        self.assertEqual(self._rows(), before)
        self.assertEqual(
            self._cli("review-resolve", "250", "--note", "ok", "--by", "lead-c", session_key="room:other").returncode, 0)

    def test_cap_escalation_retains_latest_fixer_and_blocks_self_approval_after_resolve(self):
        self._seed({
            "id": 220,
            "what": "cap attribution",
            "who": "工作区1author-a",
            "executor": "author-a",
            "dispatcher": "lead-c",
            "chat": "room:chat",
        })
        self.board.review_fix(220, by="reviewer-b", commit="111aaaa")
        self.board.review_fix(220, by="author-a", commit="222bbbb")
        r3 = self.board.review_fix(220, by="reviewer-b", commit="333cccc", note="third fix")
        self.assertEqual((r3["outcome"], r3["reason"]), ("escalated", "limit"))
        row = self._rows()[0]
        self.assertEqual(row["swap_state"], "escalated")
        self.assertEqual(row["swap_count"], 2)
        self.assertEqual(row["fix_author"], "reviewer-b")
        self.assertEqual(row["fix_commit"], "333cccc")
        self.assertEqual(row["fix_commits"], ["111aaaa", "222bbbb", "333cccc"])

        # reviewer-b cannot self-resolve its own c3 fix.
        with self.assertRaises(ValueError):
            self.board.review_resolve(220, note="self resolve", by="reviewer-b")
        # Lead resolves; reviewer-b still cannot self-approve c3, while author-a can.
        self.board.review_resolve(220, note="accept c3 for verification", by="lead-c")
        self.assertNotEqual(self._cli("accepted", "220", project="reviewer-b").returncode, 0)
        self.assertEqual(self._cli("accepted", "220", project="author-a").returncode, 0)

    def test_linked_write_enforces_isolation_before_mutating_any_row(self):
        setup_dir = self.root / "setup"
        setup_dir.mkdir(exist_ok=True)
        (setup_dir / "config.toml").write_text("[channel_isolation]\nenabled = true\n", encoding="utf-8")
        (self.data_dir / "channel_isolation.json").write_text(
            json.dumps({"enabled": True, "channels": {"room:secret": {"deny_bots": ["reviewer-b"]}}}),
            encoding="utf-8",
        )
        # Case A: review card in room:chat links to isolated target in room:secret.
        self._seed(
            {
                "id": 230,
                "what": "secret impl",
                "who": "工作区1author-a",
                "executor": "author-a",
                "dispatcher": "lead-c",
                "chat": "room:secret",
            },
            {
                "id": 231,
                "what": "public review",
                "who": "工作区2reviewer-b",
                "executor": "reviewer-b",
                "dispatcher": "lead-c",
                "task_kind": "review",
                "review_target": 230,
                "chat": "room:chat",
            },
        )
        before_a = self._rows()
        # Even passing --by lead-c cannot bypass caller CC_PROJECT=reviewer-b isolation check.
        r_a = self._cli("review-fix", "231", "--by", "lead-c", "--commit", "111aaaa", project="reviewer-b")
        self.assertNotEqual(r_a.returncode, 0)
        self.assertIn("无权", r_a.stderr)
        self.assertEqual(self._rows(), before_a)

        before_a[0].update(swap_state="escalated", swap_note="private decision")
        self._seed(*before_a)
        rejected = self._cli("accepted", "231", project="reviewer-b")
        self.assertNotEqual(rejected.returncode, 0)
        self.assertNotIn("private decision", rejected.stderr)
        self.assertEqual(self._rows(), before_a)

        # Case B: public target has an isolated mirror; both review-fix and review-resolve reject without partial write.
        self._seed(
            {
                "id": 232,
                "what": "public impl",
                "who": "工作区1author-a",
                "executor": "author-a",
                "dispatcher": "lead-c",
                "swap_state": "escalated",
                "fix_author": "author-a",
                "fix_commit": "000aaaa",
                "swap_count": 1,
                "chat": "room:chat",
            },
            {
                "id": 233,
                "what": "secret mirror",
                "who": "工作区2lead-c",
                "executor": "lead-c",
                "dispatcher": "lead-c",
                "task_kind": "review",
                "review_target": 232,
                "swap_target": 232,
                "swap_state": "escalated",
                "fix_author": "author-a",
                "fix_commit": "000aaaa",
                "chat": "room:secret",
            },
        )
        before_b = self._rows()
        r_res = self._cli("review-resolve", "232", "--note", "try resolve", "--by", "lead-c", project="reviewer-b")
        self.assertNotEqual(r_res.returncode, 0)
        self.assertIn("无权", r_res.stderr)
        self.assertEqual(self._rows(), before_b)

    def test_returned_cleanup_runs_after_review_fix_and_preserves_verifier(self):
        self._seed({
            "id": 240,
            "what": "ws cleanup test",
            "who": "工作区1author-a",
            "executor": "author-a",
            "dispatcher": "lead-c",
            "chat": "room:chat",
            "ws": "room:ws2",
            "sk": "room:ws2",
            "bound": "2026-12-20T09:00:00+00:00",
            "guard": "timer-guard-240",
            "status": "在做",
        })
        cancelled = []
        with patch.object(self.board, "_del_timer", side_effect=cancelled.append):
            self.board.review_fix(240, by="reviewer-b", commit="abc1234", note="fix bug")
            ok = self.board.returned(240, "lead-c")
            self.assertTrue(ok)
            # Second returned() call must be idempotent (no duplicate event).
            self.assertTrue(self.board.returned(240, "lead-c"))

        row = self._rows()[0]
        self.assertNotIn("ws", row)
        self.assertEqual(row.get("ws_was"), "room:ws2")
        self.assertNotIn("guard", row)
        self.assertEqual(cancelled, ["timer-guard-240"])
        self.assertTrue(row.get("returned_at"))
        self.assertEqual(row.get("reviewer"), "author-a")
        self.assertEqual(row.get("fix_author"), "reviewer-b")
        self.assertEqual(row.get("fix_commit"), "abc1234")
        self.assertEqual(row.get("swap_state"), "awaiting_author_verify")
        self.assertEqual(row.get("status"), "待核增量(abc1234)")
        events = [e for e in self._rows("board-events.jsonl") if e.get("id") == "240" and e.get("kind") == "returned"]
        self.assertEqual(len(events), 1)

    def test_rollback_review_fix_preserves_concurrent_newer_transition(self):
        self._seed(
            {
                "id": 250,
                "what": "target",
                "who": "工作区1author-a",
                "executor": "author-a",
                "dispatcher": "lead-c",
                "chat": "room:chat",
            },
            {
                "id": 251,
                "what": "mirror",
                "who": "工作区2reviewer-b",
                "executor": "reviewer-b",
                "dispatcher": "lead-c",
                "task_kind": "review",
                "review_target": 250,
                "swap_target": 250,
                "chat": "room:chat",
            },
        )
        r1 = self.board.review_fix(250, by="reviewer-b", commit="111aaaa")
        # Simulate a concurrent newer transition (round 2 fix) landing on disk before rollback fires.
        self.board.review_fix(250, by="author-a", commit="222bbbb")
        self.assertFalse(self.board.rollback_review_fix(r1["rollback"]))
        rows = {r["id"]: r for r in self._rows()}
        self.assertEqual((rows[250]["fix_author"], rows[250]["fix_commit"]), ("author-a", "222bbbb"))
        self.assertEqual((rows[251]["fix_author"], rows[251]["fix_commit"]), ("author-a", "222bbbb"))

    def test_rollback_rejects_partial_snapshot_after_mirror_rebind(self):
        self._seed(dict(id=20, executor="author-a"), dict(id=21, swap_target=20, bound="first"))
        result = self.board.review_fix(20, by="reviewer-b", commit="abc1234")
        rows = self._rows()
        rows[1]["bound"] = "next"
        self._seed(*rows)
        self.assertFalse(self.board.rollback_review_fix(result["rollback"]))
        self.assertEqual(self._rows(), rows)

    def test_pending_middle_blocks_leaf_approval_before_first_fix(self):
        self._seed(dict(id=20), dict(id=21, review_target=20), dict(id=22, review_target=21))
        pending = dict(swap_state="escalated", swap_count=0)
        (self.board_dir / "goal-follow.json").write_text(json.dumps({"21": {"PendingSwapSync": pending}}))
        result = self._cli("accepted", "22")
        self.assertIn("待同步写板", result.stderr)
        self.assertEqual(len(self._rows()), 3)

    def test_archived_initial_drift_stays_resolved_without_fixer(self):
        archived = dict(id=20, swap_state="escalated", swap_updated_at="2025-02-01T00:00:00Z")
        (self.board_dir / "board-done.jsonl").write_text(json.dumps(archived) + "\n")
        self._seed(dict(id=21, review_target=20))
        self.board.review_resolve(21, "continue", by="lead-c")
        self.assertEqual(self.board.resolve_review_fix_item(self._rows()[0])["swap_state"], "resolved")

    def test_pending_stage_swap_sync_blocks_board_approval(self):
        self._seed(
            {
                "id": 260,
                "what": "pending sync approval block",
                "who": "工作区1author-a",
                "executor": "author-a",
                "dispatcher": "lead-c",
                "chat": "room:chat",
                "status": "已交回待验收",
            }
        )
        follow_file = self.board_dir / "goal-follow.json"
        follow_file.write_text(
            json.dumps(
                {
                    "260": {
                        "PendingSwapSync": {
                            "swap_state": "awaiting_author_verify",
                            "swap_count": 1,
                            "fix_author": "reviewer-b",
                            "fix_commit": "abc1234",
                        }
                    }
                },
                ensure_ascii=False,
            ),
            encoding="utf-8",
        )
        blocked = self._cli("accepted", "260", project="lead-c")
        self.assertNotEqual(blocked.returncode, 0)
        self.assertIn("待同步写板", blocked.stderr + blocked.stdout)

        # Once the board row catches up with the pending sync, non-fixer approval succeeds.
        self.board.review_fix(260, by="reviewer-b", commit="abc1234")
        allowed = self._cli("accepted", "260", project="author-a")
        self.assertEqual(allowed.returncode, 0, allowed.stderr)

    def test_resolve_archived_authority_replaces_stale_active_mirror_attribution(self):
        # Active mirror has stale attribution (reviewer-b/111aaaa/count=1), while archived target
        # is authoritative with newer escalation (author-a/333cccc/count=2).
        (self.board_dir / "board-done.jsonl").write_text(
            json.dumps(
                {
                    "id": 270,
                    "what": "archived target",
                    "who": "工作区1author-a",
                    "executor": "author-a",
                    "original_author": "author-a",
                    "fix_author": "author-a",
                    "fix_commit": "333cccc",
                    "fix_commits": ["111aaaa", "333cccc"],
                    "swap_count": 2,
                    "swap_limit": 2,
                    "swap_state": "escalated",
                    "swap_note": "cap reached on target",
                    "swap_updated_at": "2027-01-01T12:00:00+00:00",
                    "chat": "room:chat",
                },
                ensure_ascii=False,
            )
            + "\n",
            encoding="utf-8",
        )
        self._seed(
            {
                "id": 271,
                "what": "stale active mirror",
                "who": "工作区2reviewer-b",
                "executor": "reviewer-b",
                "task_kind": "review",
                "review_target": 270,
                "swap_target": 270,
                "original_author": "author-a",
                "fix_author": "reviewer-b",
                "fix_commit": "111aaaa",
                "fix_commits": ["111aaaa"],
                "swap_count": 1,
                "swap_limit": 2,
                "swap_state": "awaiting_author_verify",
                "swap_updated_at": "2027-01-01T11:00:00+00:00",
                "chat": "room:chat",
            }
        )
        res = self.board.review_resolve(271, note="lead decision", by="lead-c")
        row = self._rows()[0]
        self.assertEqual(res["item"]["fix_author"], "author-a")
        self.assertEqual((row["fix_author"], row["fix_commit"], row["swap_count"]), ("author-a", "333cccc", 2))
        self.assertEqual(row["fix_commits"], ["111aaaa", "333cccc"])
        self.assertNotEqual(self._cli("accepted", "271", project="author-a").returncode, 0)
        self.assertEqual(self._cli("accepted", "271", project="reviewer-b").returncode, 0)

    def test_rollback_review_fix_keeps_guard_when_handback_already_recorded(self):
        self._seed(
            {
                "id": 280,
                "what": "target",
                "who": "工作区1author-a",
                "executor": "author-a",
                "dispatcher": "lead-c",
                "chat": "room:chat",
            },
            {
                "id": 281,
                "what": "review mirror",
                "who": "工作区2reviewer-b",
                "executor": "reviewer-b",
                "dispatcher": "lead-c",
                "task_kind": "review",
                "review_target": 280,
                "swap_target": 280,
                "chat": "room:chat",
            },
        )
        res = self.board.review_fix(281, by="reviewer-b", commit="abc1234", mark_returned=False)
        # Simulate bridge server having already recorded board.returned(281) before a transport error.
        self.assertTrue(self.board.returned(281, "lead-c"))
        self.assertFalse(self.board.rollback_review_fix(res["rollback"]))
        rows = {r["id"]: r for r in self._rows()}
        for cid in (280, 281):
            self.assertEqual(rows[cid]["fix_author"], "reviewer-b", cid)
            self.assertEqual(rows[cid]["fix_commit"], "abc1234", cid)
            self.assertEqual(rows[cid]["swap_state"], "awaiting_author_verify", cid)

    def test_awaiting_author_verify_blocks_third_party_commit_mismatch_and_escalated(self):
        self._seed(
            {
                "id": 140,
                "what": "awaiting verify strict guard",
                "who": "工作区1author-a",
                "executor": "author-a",
                "dispatcher": "reviewer-b",
                "chat": "room:chat",
            },
            {
                "id": 141,
                "what": "escalated strict guard",
                "who": "工作区1author-a",
                "executor": "author-a",
                "dispatcher": "lead-c",
                "chat": "room:chat",
            },
        )
        self.board.review_fix(140, by="reviewer-b", commit="7ce377ffa111")

        # Third-party proxy must be rejected in awaiting_author_verify.
        for cmd_args in (["accepted", "140"], ["done", "140", "0"]):
            r_third = self._cli(*cmd_args, project="peer-c")
            self.assertNotEqual(r_third.returncode, 0, cmd_args)
            self.assertIn("author-a", r_third.stderr)

        # Mismatched fix-commit must be rejected even for registered reviewer.
        r_bad_sha = self._cli("accepted", "140", "--fix-commit", "deadbeef0", project="author-a")
        self.assertNotEqual(r_bad_sha.returncode, 0)
        self.assertIn("提交号", r_bad_sha.stderr)

        # Registered reviewer with matching short prefix passes cleanly.
        r_ok = self._cli("accepted", "140", "--fix-commit", "7ce377f", project="author-a")
        self.assertEqual(r_ok.returncode, 0, r_ok.stderr)

        # Escalated state must reject non-fix-author pass until resolved.
        self.board.review_fix(141, by="reviewer-b", commit="111aaaa")
        self.board.review_fix(141, by="author-a", drift=True, note="scope split")
        r_esc = self._cli("accepted", "141", project="author-a")
        self.assertNotEqual(r_esc.returncode, 0)
        self.assertIn("escalated", r_esc.stderr)

    def test_registered_verifier_survives_rework_pause_and_redispatch(self):
        def rework(nid):
            self.assertTrue(self.board.reject(nid, "needs another look"))
            self.board.rebind(nid, "room:ws1")

        def pause_resume(nid):
            self.assertTrue(self.board.pause(nid, "later"))
            self.board.resume(nid)
            self.board.rebind(nid, "room:ws1")

        for nid, step in ((150, rework), (151, pause_resume)):
            with self.subTest(step=step.__name__):
                self._seed({"id": nid, "what": "impl", "who": "工作区1author-a", "executor": "author-a",
                            "dispatcher": "reviewer-b", "chat": "room:chat"})
                self.board.review_fix(nid, by="reviewer-b", commit="111aaaa")
                step(nid)
                self.assertTrue(self.board.returned(nid, "reviewer-b"))
                self.assertEqual(self._rows()[0]["reviewer"], "author-a")
                self.assertNotEqual(self._cli("accepted", str(nid), project="reviewer-b").returncode, 0)
                passed = self._cli("accepted", str(nid), project="author-a")
                self.assertEqual(passed.returncode, 0, passed.stderr)

    def test_second_round_verifier_survives_redispatch(self):
        self._seed({"id": 152, "what": "impl", "who": "工作区1author-a", "executor": "author-a",
                    "dispatcher": "lead-c", "chat": "room:chat"})
        self.board.review_fix(152, by="reviewer-b", commit="111aaaa")
        self.board.review_fix(152, by="author-a", commit="222bbbb")
        self.assertTrue(self.board.reject(152, "needs another look"))
        self.board.rebind(152, "room:ws1")
        self.assertTrue(self.board.returned(152, "lead-c"))
        self.assertEqual(self._rows()[0]["reviewer"], "reviewer-b")

    def test_handback_repairs_a_verifier_that_is_the_fix_author(self):
        for nid, reviewer in ((153, None), (154, "reviewer-b")):
            with self.subTest(reviewer=reviewer):
                self._seed({"id": nid, "what": "impl", "who": "工作区1author-a", "executor": "author-a",
                            "dispatcher": "reviewer-b", "chat": "room:chat", "original_author": "author-a",
                            "fix_author": "reviewer-b", "fix_commit": "111aaaa", "fix_commits": ["111aaaa"],
                            "swap_count": 1, "swap_limit": 2, "swap_state": "awaiting_author_verify",
                            **({"reviewer": reviewer} if reviewer else {})})
                self.assertTrue(self.board.returned(nid, "reviewer-b"))
                self.assertEqual(self._rows()[0]["reviewer"], "author-a")

    def test_awaiting_verify_without_registered_verifier_blocks_pass(self):
        self._seed({"id": 155, "what": "impl", "who": "工作区1author-a", "executor": "author-a",
                    "dispatcher": "lead-c", "chat": "room:chat", "fix_author": "reviewer-b",
                    "fix_commit": "111aaaa", "swap_state": "awaiting_author_verify"})
        r = self._cli("accepted", "155", project="lead-c")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("缺少登记核验人", r.stderr)


if __name__ == "__main__":
    unittest.main()
