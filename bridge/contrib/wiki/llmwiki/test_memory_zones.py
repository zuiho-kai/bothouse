#!/usr/bin/env python3
"""Tests for Markdown human/AI zone partitioning, session forget dry-run, and pending queue."""
import tempfile
import unittest
from pathlib import Path

import invalidate
import memory_zones
import propose


SAMPLE_DOC = """---
name: deploy-notes
description: Deployment notes
---

# Deployment Notes

## Rules
<!-- bothouse:human-start -->
- Always keep production backups offline. (session:sess-42)
- Never auto-restart the primary gateway during business hours.
<!-- bothouse:human-end -->

<!-- bothouse:ai-start -->
- Staging builds use shared cache (session:sess-42)
  - Observed during nightly build
- Canary rollout runs on port 9821 (session:sess-99)
<!-- bothouse:ai-end -->
"""


class MemoryZonesTest(unittest.TestCase):
    def test_parse_zones_identifies_human_and_ai_blocks(self):
        zones = memory_zones.parse_zones(SAMPLE_DOC)
        kinds = [z.kind for z in zones]
        self.assertIn("human", kinds)
        self.assertIn("ai", kinds)
        human_blocks = [z for z in zones if z.kind == "human"]
        self.assertEqual(len(human_blocks), 1)
        self.assertIn("Always keep production backups offline.", human_blocks[0].content)

    def test_human_zone_protection_rejects_edits_and_allows_ai_zone_updates(self):
        # Modifying AI zone passes
        updated_ai = SAMPLE_DOC.replace(
            "<!-- bothouse:ai-end -->",
            "- New AI summary line\n<!-- bothouse:ai-end -->",
        )
        memory_zones.assert_human_zones_preserved(SAMPLE_DOC, updated_ai)

        # Modifying human zone fails
        tampered = SAMPLE_DOC.replace(
            "Always keep production backups offline.",
            "Backups are optional.",
        )
        with self.assertRaises(memory_zones.HumanZoneProtectedError):
            memory_zones.assert_human_zones_preserved(SAMPLE_DOC, tampered)

    def test_propose_insert_lines_targets_ai_zone_and_skips_human_zone(self):
        out = propose.insert_lines(
            SAMPLE_DOC,
            "Rules",
            ["- Added by AI summarizer"],
            ["Rules", "History"],
        )
        memory_zones.assert_human_zones_preserved(SAMPLE_DOC, out)
        ai_start = out.index("<!-- bothouse:ai-start -->")
        ai_end = out.index("<!-- bothouse:ai-end -->")
        added_idx = out.index("- Added by AI summarizer")
        self.assertTrue(ai_start < added_idx < ai_end)

    def test_invalidate_skips_human_locked_lines(self):
        body_lines = [line for _, line in invalidate.body(SAMPLE_DOC)]
        self.assertFalse(any("Always keep production backups offline." in l for l in body_lines))
        self.assertTrue(any("Staging builds use shared cache" in l for l in body_lines))

        new_text, moved = invalidate.to_history(
            SAMPLE_DOC,
            ["- Always keep production backups offline. (session:sess-42)"],
        )
        self.assertEqual(moved, 0)
        self.assertEqual(new_text, SAMPLE_DOC)

    def test_forget_session_dry_run_then_confirm_preserves_human_zone(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            page = root / "ops" / "deploy-notes.md"
            page.parent.mkdir(parents=True)
            page.write_text(SAMPLE_DOC, encoding="utf-8")

            preview = memory_zones.forget_session(root, "sess-42", dry_run=True)
            self.assertFalse(preview["applied"])
            self.assertEqual(len(preview["matched_entries"]), 1)
            self.assertIn("Staging builds use shared cache", preview["matched_entries"][0]["line"])
            self.assertEqual(len(preview["protected_skips"]), 1)
            self.assertIn("Always keep production backups offline.", preview["protected_skips"][0]["line"])
            # Dry run must not mutate disk
            self.assertEqual(page.read_text(encoding="utf-8"), SAMPLE_DOC)

            applied = memory_zones.forget_session(root, "sess-42", dry_run=False)
            self.assertTrue(applied["applied"])
            after = page.read_text(encoding="utf-8")
            self.assertNotIn("Staging builds use shared cache", after)
            self.assertNotIn("Observed during nightly build", after)
            self.assertIn("Canary rollout runs on port 99".replace("99", "9821"), after)
            self.assertIn("Always keep production backups offline.", after)
            memory_zones.assert_human_zones_preserved(SAMPLE_DOC, after)

    def test_pending_queue_conflict_detection_and_approve_reject(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            page = root / "ops" / "deploy-notes.md"
            page.parent.mkdir(parents=True)
            page.write_text(SAMPLE_DOC, encoding="utf-8")

            # Tampering with human zone is blocked at enqueue time
            tampered = SAMPLE_DOC.replace("Always keep production backups offline.", "Deleted rule")
            with self.assertRaises(memory_zones.HumanZoneProtectedError):
                memory_zones.enqueue_pending(root, "ops/deploy-notes.md", tampered, summary="bad edit")

            # Valid proposal enters queue without writing target file
            proposed = SAMPLE_DOC.replace(
                "<!-- bothouse:ai-end -->",
                "- Pending insight from background worker\n<!-- bothouse:ai-end -->",
            )
            item = memory_zones.enqueue_pending(root, "ops/deploy-notes.md", proposed, summary="add worker insight")
            self.assertEqual(item["status"], "pending")
            self.assertNotIn("Pending insight", page.read_text(encoding="utf-8"))

            # Simulate concurrent human edit before approval -> conflict error, no clobber
            concurrent = SAMPLE_DOC.replace(
                "<!-- bothouse:human-end -->",
                "- Human manual note\n<!-- bothouse:human-end -->",
            )
            page.write_text(concurrent, encoding="utf-8")
            with self.assertRaises(memory_zones.PendingConflictError):
                memory_zones.approve_pending(root, item["id"])
            self.assertIn("Human manual note", page.read_text(encoding="utf-8"))

            # Reject stale proposal
            rejected = memory_zones.reject_pending(root, item["id"], note="superseded")
            self.assertEqual(rejected["status"], "rejected")

            # Fresh proposal based on latest file approves cleanly
            fresh_proposed = concurrent.replace(
                "<!-- bothouse:ai-end -->",
                "- Fresh approved AI note\n<!-- bothouse:ai-end -->",
            )
            item2 = memory_zones.enqueue_pending(root, "ops/deploy-notes.md", fresh_proposed, summary="fresh note")
            approved = memory_zones.approve_pending(root, item2["id"])
            self.assertEqual(approved["status"], "approved")
            final_text = page.read_text(encoding="utf-8")
            self.assertIn("Fresh approved AI note", final_text)
            self.assertIn("Human manual note", final_text)

    def test_propose_write_pending_mode_does_not_touch_disk(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            page = root / "ops" / "deploy-notes.md"
            page.parent.mkdir(parents=True)
            page.write_text(SAMPLE_DOC, encoding="utf-8")
            plan = propose.Plan.__new__(propose.Plan)
            plan.root = root
            plan.files = {
                "ops/deploy-notes.md": SAMPLE_DOC.replace(
                    "<!-- bothouse:ai-end -->",
                    "- Queued background insight\n<!-- bothouse:ai-end -->",
                )
            }
            queued = plan.write(pending_mode=True, source="propose")
            self.assertEqual(len(queued), 1)
            self.assertEqual(page.read_text(encoding="utf-8"), SAMPLE_DOC)
            pending = memory_zones.list_pending(root)
            self.assertEqual(len(pending), 1)
            self.assertIn("Queued background insight", pending[0]["proposed_content"])


if __name__ == "__main__":
    unittest.main()
