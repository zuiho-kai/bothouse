"""Tests for lossless closure_original externalization and `board slim` / `board unslim`."""
import contextlib
import hashlib
import importlib.util
import io
import json
import os
import sys
import tempfile
import time
import unittest
from pathlib import Path
from unittest import mock

GATE = Path(__file__).resolve().parent


def _parse_physical_jsonl(path: Path):
    raw = path.read_bytes()
    if not raw:
        return []
    lines = raw.split(b"\n")
    if lines and lines[-1] == b"":
        lines.pop()
    return [json.loads((ln[:-1] if ln.endswith(b"\r") else ln).decode("utf-8")) for ln in lines]


def _load_board(board_dir: Path):
    os.environ["BOARD_DIR"] = str(board_dir)
    os.environ["CC_PROJECT"] = "lead"
    os.environ["CC_SESSION_KEY"] = "discord:1001"
    sys.path.insert(0, str(GATE))
    spec = importlib.util.spec_from_file_location("board_slim_test_mod", GATE / "board.py")
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    mod.DIR = board_dir
    return mod


class BoardSlimTest(unittest.TestCase):
    def setUp(self):
        self._env = dict(os.environ)
        self.tmp = tempfile.TemporaryDirectory()
        self.dir = Path(self.tmp.name)
        self.board = _load_board(self.dir)

    def tearDown(self):
        os.environ.clear()
        os.environ.update(self._env)
        self.tmp.cleanup()

    def test_short_closure_original_stays_inline(self):
        short_text = "short requirement under threshold"
        nid = self.board.add("task", "/tmp/a.md", "open", "worker", chat="discord:1001", closure_original=short_text)
        raw = json.loads((self.dir / "board.jsonl").read_text(encoding="utf-8").splitlines()[0])
        self.assertEqual(raw["id"], nid)
        self.assertEqual(raw.get("closure_original"), short_text)
        self.assertNotIn("closure_original_file", raw)
        self.assertTrue(self.board.has_closure_original(raw))
        self.assertEqual(self.board.closure_original_text(raw), short_text)

    def test_large_closure_original_externalizes_and_passes_closure_check(self):
        large_text = "requirement-line\n" * 600  # ~10.2 KB > 4096
        nid = self.board.add("task", "/tmp/b.md", "open", "worker", chat="discord:1001", closure_original=large_text)

        raw = json.loads((self.dir / "board.jsonl").read_text(encoding="utf-8").splitlines()[0])
        self.assertNotIn("closure_original", raw)
        rel = raw.get("closure_original_file")
        self.assertTrue(rel and rel.startswith("closure-originals/"))
        self.assertTrue(self.board.has_closure_original(raw))
        self.assertTrue(self.board._protected(raw))
        self.assertEqual(self.board.closure_original_text(raw), large_text)

        # Verify closure check succeeds against externalized payload and board-done.jsonl stays slim.
        closures = self.dir / "closures"
        closures.mkdir(parents=True, exist_ok=True)
        proof = {
            "board": nid,
            "version": raw["goal_version"],
            "bound": raw.get("bound") or "",
            "original": large_text,
            "changes": [],
            "deps": [],
            "result": "final",
            "posted": True,
            "worker": "worker",
            "reviewer": "reviewer",
            "report": "verified",
            "coverage": "all",
            "stages": {"check": "ok"},
            "required": ["check"],
            "remaining": "",
        }
        (closures / f"{nid}.json").write_text(json.dumps(proof, ensure_ascii=False), encoding="utf-8")
        with mock.patch.object(self.board, "_del_timer"):
            ended = self.board.done(nid, 0)
        self.assertTrue(ended)

        done_raw = json.loads((self.dir / "board-done.jsonl").read_text(encoding="utf-8").splitlines()[0])
        self.assertNotIn("closure_original", done_raw)
        self.assertEqual(done_raw.get("closure_original_file"), rel)
        self.assertEqual(self.board.closure_original_text(done_raw), large_text)

    def test_slim_dry_run_apply_and_idempotency(self):
        large_open = "open-large-payload-" * 500
        large_done = "done-large-payload-" * 600
        short_open = "short-open"

        (self.dir / "board.jsonl").write_text(
            "\n".join([
                json.dumps({"id": 1, "what": "a", "status": "open", "chat": "discord:1001", "closure_original": short_open}),
                json.dumps({"id": 2, "what": "b", "status": "open", "chat": "discord:1001", "closure_original": large_open}),
            ]) + "\n",
            encoding="utf-8",
        )
        (self.dir / "board-done.jsonl").write_text(
            json.dumps({"id": 3, "what": "c", "status": "done", "chat": "discord:1001", "closure_original": large_done}) + "\n",
            encoding="utf-8",
        )

        orig_open_bytes = (self.dir / "board.jsonl").read_bytes()
        orig_done_bytes = (self.dir / "board-done.jsonl").read_bytes()

        dry = self.board.slim(dry=True)
        self.assertEqual(dry["board.jsonl"]["externalized"], 1)
        self.assertEqual(dry["board-done.jsonl"]["externalized"], 1)
        self.assertEqual((self.dir / "board.jsonl").read_bytes(), orig_open_bytes)
        self.assertEqual((self.dir / "board-done.jsonl").read_bytes(), orig_done_bytes)

        applied = self.board.slim(dry=False)
        self.assertEqual(applied["board.jsonl"]["externalized"], 1)
        self.assertEqual(applied["board-done.jsonl"]["externalized"], 1)
        self.assertLess(applied["board.jsonl"]["after_bytes"], applied["board.jsonl"]["before_bytes"])
        self.assertLess(applied["board-done.jsonl"]["after_bytes"], applied["board-done.jsonl"]["before_bytes"])

        open_rows = [json.loads(ln) for ln in (self.dir / "board.jsonl").read_text(encoding="utf-8").splitlines()]
        self.assertEqual(open_rows[0]["closure_original"], short_open)
        self.assertNotIn("closure_original", open_rows[1])
        self.assertEqual(self.board.closure_original_text(open_rows[1]), large_open)

        done_rows = [json.loads(ln) for ln in (self.dir / "board-done.jsonl").read_text(encoding="utf-8").splitlines()]
        self.assertNotIn("closure_original", done_rows[0])
        self.assertEqual(self.board.closure_original_text(done_rows[0]), large_done)

        # Second run is a clean no-op.
        second = self.board.slim(dry=False)
        self.assertEqual(second["board.jsonl"]["externalized"], 0)
        self.assertEqual(second["board-done.jsonl"]["externalized"], 0)

    def test_archive_and_auto_prune_externalize_oversized_rows(self):
        large_text = "archive-payload-" * 500
        (self.dir / "board.jsonl").write_text(
            json.dumps({"id": 7, "what": "old", "status": "open", "chat": "discord:1001", "closure_original": large_text}) + "\n",
            encoding="utf-8",
        )
        with mock.patch.object(self.board, "_del_timer"):
            archived = self.board.archive(7, "superseded")
        self.assertTrue(archived)
        done_row = json.loads((self.dir / "board-done.jsonl").read_text(encoding="utf-8").splitlines()[0])
        self.assertNotIn("closure_original", done_row)
        self.assertEqual(self.board.closure_original_text(done_row), large_text)

    def test_rejects_traversal_and_symlinks(self):
        outside = self.dir / "outside.md"
        outside.write_text("secret", encoding="utf-8")
        ext_dir = self.dir / "closure-originals"
        ext_dir.mkdir()
        sym_file = ext_dir / "1-sym.md"
        sym_file.symlink_to(outside)

        for bad in ("../outside.md", str(outside), "closure-originals/sub/a.md", "closure-originals/1-sym.md"):
            self.assertEqual(self.board.closure_original_text({"closure_original_file": bad}), "")

        # Symlinked closure-originals directory must be rejected on both read and write.
        with tempfile.TemporaryDirectory() as d2:
            p2 = Path(d2)
            real = p2 / "real"
            real.mkdir()
            (real / "2-abc.md").write_text("x", encoding="utf-8")
            (p2 / "closure-originals").symlink_to(real)
            b2 = _load_board(p2)
            self.assertEqual(b2.closure_original_text({"closure_original_file": "closure-originals/2-abc.md"}), "")
            with self.assertRaises(OSError):
                b2._externalize_closure_original({"id": 2, "closure_original": "x" * 5000})

    def test_done_externalize_failure_preserves_open_board(self):
        large_text = "done-failure-payload-" * 300
        open_row = {
            "id": 21,
            "what": "critical task",
            "status": "working",
            "chat": "discord:1001",
            "goal_version": 1,
            "closure_original": large_text,
        }
        open_path = self.dir / "board.jsonl"
        done_path = self.dir / "board-done.jsonl"
        open_path.write_text(json.dumps(open_row, ensure_ascii=False) + "\n", encoding="utf-8")
        before_bytes = open_path.read_bytes()

        closures = self.dir / "closures"
        closures.mkdir(parents=True, exist_ok=True)
        proof = {
            "board": 21,
            "version": 1,
            "bound": "",
            "original": large_text,
            "changes": [],
            "deps": [],
            "result": "final",
            "posted": True,
            "worker": "worker",
            "reviewer": "reviewer",
            "report": "ok",
            "coverage": "all",
            "stages": {"check": "ok"},
            "required": ["check"],
            "remaining": "",
        }
        (closures / "21.json").write_text(json.dumps(proof, ensure_ascii=False), encoding="utf-8")

        with mock.patch.object(self.board, "_externalize_closure_original", side_effect=OSError("simulated storage failure")), \
             mock.patch.object(self.board, "_del_timer"):
            with self.assertRaises(OSError):
                self.board.done(21, 0)

        self.assertEqual(open_path.read_bytes(), before_bytes)
        self.assertFalse(done_path.exists())

    def test_archive_externalize_failure_preserves_open_board(self):
        large_text = "archive-failure-payload-" * 300
        open_row = {
            "id": 22,
            "what": "obsolete task",
            "status": "working",
            "chat": "discord:1001",
            "closure_original": large_text,
        }
        open_path = self.dir / "board.jsonl"
        done_path = self.dir / "board-done.jsonl"
        open_path.write_text(json.dumps(open_row, ensure_ascii=False) + "\n", encoding="utf-8")
        before_bytes = open_path.read_bytes()

        with mock.patch.object(self.board, "_externalize_closure_original", side_effect=OSError("simulated verification failure")), \
             mock.patch.object(self.board, "_del_timer"):
            with self.assertRaises(OSError):
                self.board.archive(22, "superseded")

        self.assertEqual(open_path.read_bytes(), before_bytes)
        self.assertFalse(done_path.exists())

    def test_done_externalize_real_verification_failure_and_missing_file_fail_closed(self):
        large_text = "verify-fail-payload-" * 300
        open_row = {
            "id": 23,
            "what": "verify task",
            "status": "working",
            "chat": "discord:1001",
            "goal_version": 1,
            "closure_original": large_text,
        }
        open_path = self.dir / "board.jsonl"
        done_path = self.dir / "board-done.jsonl"
        open_path.write_text(json.dumps(open_row, ensure_ascii=False) + "\n", encoding="utf-8")
        before_bytes = open_path.read_bytes()

        closures = self.dir / "closures"
        closures.mkdir(parents=True, exist_ok=True)
        proof = {
            "board": 23,
            "version": 1,
            "bound": "",
            "original": large_text,
            "changes": [],
            "deps": [],
            "result": "final",
            "posted": True,
            "worker": "worker",
            "reviewer": "reviewer",
            "report": "ok",
            "coverage": "all",
            "stages": {"check": "ok"},
            "required": ["check"],
            "remaining": "",
        }
        (closures / "23.json").write_text(json.dumps(proof, ensure_ascii=False), encoding="utf-8")

        # Pre-create mismatched target file to trigger real byte-verification failure inside _externalize_closure_original.
        ext_dir = self.dir / "closure-originals"
        ext_dir.mkdir(parents=True, exist_ok=True)
        import hashlib
        digest = hashlib.sha256(large_text.encode("utf-8")).hexdigest()[:16]
        (ext_dir / f"23-{digest}.md").write_bytes(b"corrupted-bytes")

        with mock.patch.object(self.board, "_del_timer"):
            with self.assertRaises(OSError):
                self.board.done(23, 0)
        self.assertEqual(open_path.read_bytes(), before_bytes)
        self.assertFalse(done_path.exists())

        # Externalized row with missing file must refuse closure instead of falling back to what.
        (ext_dir / f"23-{digest}.md").unlink()
        ext_row = {
            "id": 24,
            "what": "fallback-what",
            "status": "working",
            "chat": "discord:1001",
            "goal_version": 1,
            "closure_original_file": f"closure-originals/24-{digest}.md",
        }
        open_path.write_text(json.dumps(ext_row, ensure_ascii=False) + "\n", encoding="utf-8")
        proof24 = dict(proof, board=24, original="fallback-what")
        (closures / "24.json").write_text(json.dumps(proof24, ensure_ascii=False), encoding="utf-8")
        with mock.patch.object(self.board, "_del_timer"):
            with self.assertRaises(SystemExit):
                self.board.done(24, 0)

    def test_externalized_preserves_crlf_cr_lf_and_non_ascii(self):
        payload = ("标题 CRLF\r\n单独CR\r普通LF\n非ASCII: café 🚀 日本語\r\n") * 200
        self.assertGreater(len(payload.encode("utf-8")), 4096)

        nid = self.board.add("multiline task", "/tmp/m.md", "open", "worker", chat="discord:1001", closure_original=payload)
        raw = json.loads((self.dir / "board.jsonl").read_text(encoding="utf-8").splitlines()[0])
        self.assertNotIn("closure_original", raw)
        rel = raw["closure_original_file"]
        self.assertEqual((self.dir / rel).read_bytes(), payload.encode("utf-8"))
        self.assertEqual(self.board.closure_original_text(raw), payload)

        # Closure verification with original CRLF/CR text must pass byte-exact match.
        closures = self.dir / "closures"
        closures.mkdir(parents=True, exist_ok=True)
        proof = {
            "board": nid,
            "version": raw["goal_version"],
            "bound": raw.get("bound") or "",
            "original": payload,
            "changes": [],
            "deps": [],
            "result": "final",
            "posted": True,
            "worker": "worker",
            "reviewer": "reviewer",
            "report": "ok",
            "coverage": "all",
            "stages": {"check": "ok"},
            "required": ["check"],
            "remaining": "",
        }
        (closures / f"{nid}.json").write_text(json.dumps(proof, ensure_ascii=False), encoding="utf-8")
        with mock.patch.object(self.board, "_del_timer"):
            self.assertTrue(self.board.done(nid, 0))
        done_raw = json.loads((self.dir / "board-done.jsonl").read_text(encoding="utf-8").splitlines()[0])
        self.assertEqual(self.board.closure_original_text(done_raw), payload)

    def test_unslim_lossless_roundtrip_and_failure_safety(self):
        open_payload = ("open CRLF\r\nCR-only\rLF\n中文🎯\r\n") * 220
        done_payload = ("done CRLF\r\nCR-only\rLF\n日本語✅\r\n") * 240
        short_payload = "short\r\ninline"

        (self.dir / "board.jsonl").write_text(
            "\n".join([
                json.dumps({"id": 1, "what": "short", "status": "open", "chat": "discord:1001", "closure_original": short_payload}, ensure_ascii=False),
                json.dumps({"id": 2, "what": "open-big", "status": "open", "chat": "discord:1001", "closure_original": open_payload}, ensure_ascii=False),
            ]) + "\n",
            encoding="utf-8",
        )
        (self.dir / "board-done.jsonl").write_text(
            json.dumps({"id": 3, "what": "done-big", "status": "done", "chat": "discord:1001", "closure_original": done_payload}, ensure_ascii=False) + "\n",
            encoding="utf-8",
        )

        self.board.slim(dry=False)
        slim_open_bytes = (self.dir / "board.jsonl").read_bytes()
        slim_done_bytes = (self.dir / "board-done.jsonl").read_bytes()

        dry = self.board.unslim(dry=True)
        self.assertEqual(dry["board.jsonl"]["restored"], 1)
        self.assertEqual(dry["board-done.jsonl"]["restored"], 1)
        self.assertEqual((self.dir / "board.jsonl").read_bytes(), slim_open_bytes)
        self.assertEqual((self.dir / "board-done.jsonl").read_bytes(), slim_done_bytes)

        restored = self.board.unslim(dry=False)
        self.assertEqual(restored["board.jsonl"]["restored"], 1)
        self.assertEqual(restored["board.jsonl"]["remaining_external"], 0)
        self.assertEqual(restored["board-done.jsonl"]["restored"], 1)
        self.assertEqual(restored["board-done.jsonl"]["remaining_external"], 0)

        open_rows = [json.loads(ln) for ln in (self.dir / "board.jsonl").read_bytes().decode("utf-8").splitlines()]
        done_rows = [json.loads(ln) for ln in (self.dir / "board-done.jsonl").read_bytes().decode("utf-8").splitlines()]
        for row in open_rows + done_rows:
            self.assertNotIn("closure_original_file", row)
        self.assertEqual(open_rows[0]["closure_original"], short_payload)
        self.assertEqual(open_rows[1]["closure_original"], open_payload)
        self.assertEqual(done_rows[0]["closure_original"], done_payload)

        # Idempotent second run.
        second = self.board.unslim(dry=False)
        self.assertEqual(second["board.jsonl"]["restored"], 0)
        self.assertEqual(second["board-done.jsonl"]["restored"], 0)

        # Missing external file must fail cleanly without modifying either JSONL file.
        self.board.slim(dry=False)
        before_fail_open = (self.dir / "board.jsonl").read_bytes()
        before_fail_done = (self.dir / "board-done.jsonl").read_bytes()
        ext_files = list((self.dir / "closure-originals").glob("*.md"))
        self.assertTrue(ext_files)
        ext_files[0].unlink()
        with self.assertRaises(OSError):
            self.board.unslim(dry=False)
        self.assertEqual((self.dir / "board.jsonl").read_bytes(), before_fail_open)
        self.assertEqual((self.dir / "board-done.jsonl").read_bytes(), before_fail_done)

    def test_unslim_preserves_unicode_line_separators_u2028_u2029(self):
        ext_payload_open = ("open-restored-u2028\u2028line\r\n") * 250
        ext_payload_done = ("done-restored-u2029\u2029line\r\n") * 250
        ext_dir = self.dir / "closure-originals"
        ext_dir.mkdir(parents=True, exist_ok=True)

        open_digest = hashlib.sha256(ext_payload_open.encode("utf-8")).hexdigest()[:16]
        done_digest = hashlib.sha256(ext_payload_done.encode("utf-8")).hexdigest()[:16]
        open_rel = f"closure-originals/81-{open_digest}.md"
        done_rel = f"closure-originals/84-{done_digest}.md"
        (self.dir / open_rel).write_bytes(ext_payload_open.encode("utf-8"))
        (self.dir / done_rel).write_bytes(ext_payload_done.encode("utf-8"))

        u2028_what = "alpha\u2028beta\u2029gamma"
        done_u2028_what = "done-a\u2028done-b\u2029done-c"
        (self.dir / "board.jsonl").write_bytes(
            (
                json.dumps({"id": 81, "what": "restore-me", "status": "open", "chat": "discord:1001", "closure_original_file": open_rel}, ensure_ascii=False)
                + "\n"
                + json.dumps({"id": 82, "what": u2028_what, "status": "open", "chat": "discord:1001"}, ensure_ascii=False)
                + "\n"
            ).encode("utf-8")
        )
        (self.dir / "board-done.jsonl").write_bytes(
            (
                json.dumps({"id": 83, "what": done_u2028_what, "status": "done", "chat": "discord:1001"}, ensure_ascii=False)
                + "\n"
                + json.dumps({"id": 84, "what": "restore-done", "status": "done", "chat": "discord:1001", "closure_original_file": done_rel}, ensure_ascii=False)
                + "\n"
            ).encode("utf-8")
        )

        restored = self.board.unslim(dry=False)
        self.assertEqual(restored["board.jsonl"]["rows"], 2)
        self.assertEqual(restored["board.jsonl"]["restored"], 1)
        self.assertEqual(restored["board.jsonl"]["remaining_external"], 0)
        self.assertEqual(restored["board-done.jsonl"]["rows"], 2)
        self.assertEqual(restored["board-done.jsonl"]["restored"], 1)
        self.assertEqual(restored["board-done.jsonl"]["remaining_external"], 0)

        open_rows = _parse_physical_jsonl(self.dir / "board.jsonl")
        done_rows = _parse_physical_jsonl(self.dir / "board-done.jsonl")
        self.assertEqual([r["id"] for r in open_rows], [81, 82])
        self.assertEqual(open_rows[0]["closure_original"], ext_payload_open)
        self.assertNotIn("closure_original_file", open_rows[0])
        self.assertEqual(open_rows[1]["what"], u2028_what)

        self.assertEqual([r["id"] for r in done_rows], [83, 84])
        self.assertEqual(done_rows[0]["what"], done_u2028_what)
        self.assertEqual(done_rows[1]["closure_original"], ext_payload_done)
        self.assertNotIn("closure_original_file", done_rows[1])

        # Full slim -> unslim -> unslim roundtrip must also preserve U+2028/U+2029 and stay idempotent.
        slimmed = self.board.slim(dry=False)
        self.assertEqual(slimmed["board.jsonl"]["rows"], 2)
        self.assertEqual(slimmed["board.jsonl"]["externalized"], 1)
        self.assertEqual(slimmed["board-done.jsonl"]["rows"], 2)
        self.assertEqual(slimmed["board-done.jsonl"]["externalized"], 1)

        restored_again = self.board.unslim(dry=False)
        self.assertEqual(restored_again["board.jsonl"]["rows"], 2)
        self.assertEqual(restored_again["board.jsonl"]["restored"], 1)
        self.assertEqual(restored_again["board-done.jsonl"]["rows"], 2)
        self.assertEqual(restored_again["board-done.jsonl"]["restored"], 1)
        self.assertEqual([r["id"] for r in _parse_physical_jsonl(self.dir / "board.jsonl")], [81, 82])
        self.assertEqual([r["id"] for r in _parse_physical_jsonl(self.dir / "board-done.jsonl")], [83, 84])

        idempotent = self.board.unslim(dry=False)
        self.assertEqual(idempotent["board.jsonl"]["restored"], 0)
        self.assertEqual(idempotent["board.jsonl"]["remaining_external"], 0)
        self.assertEqual(idempotent["board-done.jsonl"]["restored"], 0)
        self.assertEqual(idempotent["board-done.jsonl"]["remaining_external"], 0)

    def test_unslim_rejects_malformed_physical_line_without_modifying_either_board(self):
        payload_open = ("open-payload-" * 400)
        payload_done = ("done-payload-" * 400)
        ext_dir = self.dir / "closure-originals"
        ext_dir.mkdir(parents=True, exist_ok=True)
        d_open = hashlib.sha256(payload_open.encode("utf-8")).hexdigest()[:16]
        d_done = hashlib.sha256(payload_done.encode("utf-8")).hexdigest()[:16]
        rel_open = f"closure-originals/91-{d_open}.md"
        rel_done = f"closure-originals/92-{d_done}.md"
        (self.dir / rel_open).write_bytes(payload_open.encode("utf-8"))
        (self.dir / rel_done).write_bytes(payload_done.encode("utf-8"))

        valid_open_line = json.dumps({"id": 91, "what": "open", "status": "open", "chat": "discord:1001", "closure_original_file": rel_open}, ensure_ascii=False).encode("utf-8")
        valid_done_line = json.dumps({"id": 92, "what": "done", "status": "done", "chat": "discord:1001", "closure_original_file": rel_done}, ensure_ascii=False).encode("utf-8")

        cases = [
            ("corrupt-done-json", valid_open_line + b"\n", valid_done_line + b"\n{broken\n"),
            ("corrupt-open-json", valid_open_line + b"\n{broken\n", valid_done_line + b"\n"),
            ("non-object-done-row", valid_open_line + b"\n", valid_done_line + b"\n[1, 2, 3]\n"),
            ("invalid-utf8-open-row", valid_open_line + b"\n\xff\xfe\n", valid_done_line + b"\n"),
        ]
        open_path = self.dir / "board.jsonl"
        done_path = self.dir / "board-done.jsonl"
        for label, open_bytes, done_bytes in cases:
            with self.subTest(label=label):
                open_path.write_bytes(open_bytes)
                done_path.write_bytes(done_bytes)
                with self.assertRaises(OSError):
                    self.board.unslim(dry=True)
                self.assertEqual(open_path.read_bytes(), open_bytes)
                self.assertEqual(done_path.read_bytes(), done_bytes)
                with self.assertRaises(OSError):
                    self.board.unslim(dry=False)
                self.assertEqual(open_path.read_bytes(), open_bytes)
                self.assertEqual(done_path.read_bytes(), done_bytes)
                with self.assertRaises(OSError):
                    self.board.slim(dry=False)
                self.assertEqual(open_path.read_bytes(), open_bytes)
                self.assertEqual(done_path.read_bytes(), done_bytes)

    def test_cli_main_unslim_dry_run_makes_no_writes_or_auto_prune(self):
        old_ts = time.strftime("%m-%d %H:%M", time.localtime(time.time() - 72 * 3600))
        long_inline = ("long-inline-requirement-" * 300)
        ext_payload = ("externalized-requirement-" * 300)
        ext_dir = self.dir / "closure-originals"
        ext_dir.mkdir(parents=True, exist_ok=True)
        digest = hashlib.sha256(ext_payload.encode("utf-8")).hexdigest()[:16]
        rel = f"closure-originals/73-{digest}.md"
        (self.dir / rel).write_bytes(ext_payload.encode("utf-8"))

        rows = [
            {"id": 71, "what": "idle paused task", "status": "paused", "chat": "discord:1001", "at": old_ts, "paused": old_ts},
            {"id": 72, "what": "long inline task", "status": "working", "chat": "discord:1001", "closure_original": long_inline},
            {"id": 73, "what": "externalized task", "status": "working", "chat": "discord:1001", "closure_original_file": rel},
        ]
        open_path = self.dir / "board.jsonl"
        done_path = self.dir / "board-done.jsonl"
        events_path = self.dir / "board-events.jsonl"
        open_path.write_bytes(("\n".join(json.dumps(r, ensure_ascii=False) for r in rows) + "\n").encode("utf-8"))

        # Confirm fixture genuinely triggers auto_prune if unguarded.
        prunable = self.board.auto_prune(dry=True, check_pr=False)
        self.assertEqual([it["id"] for it, _ in prunable], [71])

        before_open = open_path.read_bytes()
        before_ext = sorted(p.name for p in ext_dir.iterdir())
        self.assertFalse(done_path.exists())
        self.assertFalse(events_path.exists())

        out_buf, err_buf = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out_buf), contextlib.redirect_stderr(err_buf):
            self.board.main(["unslim", "--dry-run"])

        self.assertEqual(open_path.read_bytes(), before_open)
        self.assertFalse(done_path.exists())
        self.assertFalse(events_path.exists())
        self.assertEqual(sorted(p.name for p in ext_dir.iterdir()), before_ext)
        self.assertEqual(err_buf.getvalue(), "")
        self.assertIn("1/3", out_buf.getvalue())

        # Real CLI apply must restore row 73 without auto-pruning row 71 or externalizing row 72.
        out_apply, err_apply = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out_apply), contextlib.redirect_stderr(err_apply):
            self.board.main(["unslim"])
        self.assertFalse(done_path.exists())
        self.assertFalse(events_path.exists())
        self.assertEqual(err_apply.getvalue(), "")
        self.assertEqual(sorted(p.name for p in ext_dir.iterdir()), before_ext)
        after_rows = _parse_physical_jsonl(open_path)
        self.assertEqual([r["id"] for r in after_rows], [71, 72, 73])
        self.assertEqual(after_rows[1]["closure_original"], long_inline)
        self.assertNotIn("closure_original_file", after_rows[1])
        self.assertEqual(after_rows[2]["closure_original"], ext_payload)
        self.assertNotIn("closure_original_file", after_rows[2])

        # Second CLI apply is idempotent.
        out_second, err_second = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out_second), contextlib.redirect_stderr(err_second):
            self.board.main(["unslim"])
        self.assertEqual(err_second.getvalue(), "")
        self.assertIn("0/3", out_second.getvalue())

    def test_slim_rejects_missing_or_corrupt_external_ref_across_boards_without_writes(self):
        long_inline_open = ("open-large-inline-requirement-\r\n中文" * 240)
        long_inline_done = ("done-large-inline-requirement-\r\n中文" * 240)
        self.assertGreater(len(long_inline_open.encode("utf-8")), 4096)
        self.assertGreater(len(long_inline_done.encode("utf-8")), 4096)

        good_payload = ("valid-external-payload-" * 300)
        good_digest = hashlib.sha256(good_payload.encode("utf-8")).hexdigest()[:16]
        done_inline_digest = hashlib.sha256(long_inline_done.encode("utf-8")).hexdigest()[:16]
        missing_rel = "closure-originals/201-aaaaaaaaaaaaaaaa.md"
        mismatch_rel = "closure-originals/202-bbbbbbbbbbbbbbbb.md"
        good_rel = f"closure-originals/203-{good_digest}.md"

        def snapshot_ext(ext_dir: Path):
            if not ext_dir.exists():
                return None
            return {p.name: p.read_bytes() for p in sorted(ext_dir.iterdir())}

        cases = [
            (
                "done-external-missing-no-ext-dir",
                [{"id": 91, "what": "open big", "status": "open", "chat": "discord:1001", "closure_original": long_inline_open}],
                [{"id": 201, "what": "done missing ext", "status": "done", "chat": "discord:1001", "closure_original_file": missing_rel}],
                None,
            ),
            (
                "done-external-digest-mismatch",
                [{"id": 91, "what": "open big", "status": "open", "chat": "discord:1001", "closure_original": long_inline_open}],
                [{"id": 202, "what": "done bad digest", "status": "done", "chat": "discord:1001", "closure_original_file": mismatch_rel}],
                {Path(mismatch_rel).name: b"tampered external bytes"},
            ),
            (
                "open-external-missing-with-done-inline",
                [{"id": 201, "what": "open missing ext", "status": "open", "chat": "discord:1001", "closure_original_file": missing_rel}],
                [{"id": 92, "what": "done big", "status": "done", "chat": "discord:1001", "closure_original": long_inline_done}],
                {},
            ),
            (
                "conflicting-inline-and-external",
                [{"id": 91, "what": "open big", "status": "open", "chat": "discord:1001", "closure_original": long_inline_open}],
                [{"id": 203, "what": "done conflict", "status": "done", "chat": "discord:1001", "closure_original": "different inline", "closure_original_file": good_rel}],
                {Path(good_rel).name: good_payload.encode("utf-8")},
            ),
            (
                "done-target-file-preexisting-corrupt",
                [{"id": 91, "what": "open big", "status": "open", "chat": "discord:1001", "closure_original": long_inline_open}],
                [{"id": 92, "what": "done big", "status": "done", "chat": "discord:1001", "closure_original": long_inline_done}],
                {f"92-{done_inline_digest}.md": b"corrupted preexisting target"},
            ),
        ]

        for label, open_rows, done_rows, ext_files in cases:
            with self.subTest(label=label), tempfile.TemporaryDirectory() as case_tmp:
                case_dir = Path(case_tmp)
                board_mod = _load_board(case_dir)
                open_path = case_dir / "board.jsonl"
                done_path = case_dir / "board-done.jsonl"
                ext_dir = case_dir / "closure-originals"

                open_bytes = ("\n".join(json.dumps(r, ensure_ascii=False) for r in open_rows) + "\n").encode("utf-8")
                done_bytes = ("\n".join(json.dumps(r, ensure_ascii=False) for r in done_rows) + "\n").encode("utf-8")
                open_path.write_bytes(open_bytes)
                done_path.write_bytes(done_bytes)
                if ext_files is not None:
                    ext_dir.mkdir(parents=True, exist_ok=True)
                    for fname, content in ext_files.items():
                        (ext_dir / fname).write_bytes(content)

                before_open_mtime = open_path.stat().st_mtime_ns
                before_done_mtime = done_path.stat().st_mtime_ns
                before_ext = snapshot_ext(ext_dir)

                for dry in (True, False):
                    with self.assertRaises(OSError):
                        board_mod.slim(dry=dry)
                    self.assertEqual(open_path.read_bytes(), open_bytes)
                    self.assertEqual(done_path.read_bytes(), done_bytes)
                    self.assertEqual(open_path.stat().st_mtime_ns, before_open_mtime)
                    self.assertEqual(done_path.stat().st_mtime_ns, before_done_mtime)
                    self.assertEqual(snapshot_ext(ext_dir), before_ext)

    def test_slim_post_write_verification_and_roundtrip_idempotency(self):
        open_inline = ("open CRLF\r\nCR\rU2028\u2028U2029\u2029中文🎯\n") * 180
        done_inline = ("done CRLF\r\nCR\rU2028\u2028U2029\u2029日本語✅\n") * 180
        existing_ext_payload = ("existing-ext-\r\nU2028\u2028payload") * 220
        short_inline = "short\r\ninline"

        ext_dir = self.dir / "closure-originals"
        ext_dir.mkdir(parents=True, exist_ok=True)
        ext_digest = hashlib.sha256(existing_ext_payload.encode("utf-8")).hexdigest()[:16]
        ext_rel = f"closure-originals/301-{ext_digest}.md"
        (self.dir / ext_rel).write_bytes(existing_ext_payload.encode("utf-8"))

        open_path = self.dir / "board.jsonl"
        done_path = self.dir / "board-done.jsonl"
        open_path.write_bytes(
            (
                json.dumps({"id": 300, "what": "short", "status": "open", "chat": "discord:1001", "closure_original": short_inline}, ensure_ascii=False)
                + "\n"
                + json.dumps({"id": 301, "what": "already ext", "status": "open", "chat": "discord:1001", "closure_original_file": ext_rel}, ensure_ascii=False)
                + "\n"
                + json.dumps({"id": 302, "what": "open big\u2028title", "status": "open", "chat": "discord:1001", "closure_original": open_inline}, ensure_ascii=False)
                + "\n"
            ).encode("utf-8")
        )
        done_path.write_bytes(
            (
                json.dumps({"id": 303, "what": "done big\u2029title", "status": "done", "chat": "discord:1001", "closure_original": done_inline}, ensure_ascii=False)
                + "\n"
            ).encode("utf-8")
        )

        orig_open = open_path.read_bytes()
        orig_done = done_path.read_bytes()

        dry = self.board.slim(dry=True)
        self.assertEqual(dry["board.jsonl"]["rows"], 3)
        self.assertEqual(dry["board.jsonl"]["externalized"], 1)
        self.assertEqual(dry["board-done.jsonl"]["rows"], 1)
        self.assertEqual(dry["board-done.jsonl"]["externalized"], 1)
        self.assertEqual(open_path.read_bytes(), orig_open)
        self.assertEqual(done_path.read_bytes(), orig_done)

        applied = self.board.slim(dry=False)
        self.assertEqual(applied["board.jsonl"]["rows"], 3)
        self.assertEqual(applied["board.jsonl"]["externalized"], 1)
        self.assertEqual(applied["board-done.jsonl"]["rows"], 1)
        self.assertEqual(applied["board-done.jsonl"]["externalized"], 1)

        # Idempotent second slim.
        second = self.board.slim(dry=False)
        self.assertEqual(second["board.jsonl"]["externalized"], 0)
        self.assertEqual(second["board-done.jsonl"]["externalized"], 0)

        # Unslim roundtrip restores byte-exact originals across both boards, then is idempotent.
        restored = self.board.unslim(dry=False)
        self.assertEqual(restored["board.jsonl"]["restored"], 2)
        self.assertEqual(restored["board.jsonl"]["remaining_external"], 0)
        self.assertEqual(restored["board-done.jsonl"]["restored"], 1)
        self.assertEqual(restored["board-done.jsonl"]["remaining_external"], 0)

        open_rows = _parse_physical_jsonl(open_path)
        done_rows = _parse_physical_jsonl(done_path)
        self.assertEqual(open_rows[0]["closure_original"], short_inline)
        self.assertEqual(open_rows[1]["closure_original"], existing_ext_payload)
        self.assertEqual(open_rows[2]["closure_original"], open_inline)
        self.assertEqual(done_rows[0]["closure_original"], done_inline)

        restored_again = self.board.unslim(dry=False)
        self.assertEqual(restored_again["board.jsonl"]["restored"], 0)
        self.assertEqual(restored_again["board-done.jsonl"]["restored"], 0)

        # Post-write readback verification in slim must run and fail if readback mismatches.
        real_read_strict = self.board._read_locked_strict
        read_calls = {"n": 0}

        def corrupt_on_readback(name="board.jsonl", **kwargs):
            read_calls["n"] += 1
            rows = real_read_strict(name, **kwargs)
            if read_calls["n"] > 2:
                return rows[:-1]
            return rows

        with mock.patch.object(self.board, "_read_locked_strict", side_effect=corrupt_on_readback):
            with self.assertRaises(OSError):
                self.board.slim(dry=False)
        self.assertGreater(read_calls["n"], 2)


if __name__ == "__main__":
    unittest.main()
