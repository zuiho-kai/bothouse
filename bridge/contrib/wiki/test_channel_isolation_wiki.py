#!/usr/bin/env python3
"""Unit tests for wiki export / ingest / discord_said channel isolation."""
import json
import os
import sqlite3
import sys
import tempfile
import unittest
from datetime import datetime, timezone
from pathlib import Path
from unittest import mock

WIKI_CONTRIB = Path(__file__).resolve().parent
LLMWIKI_DIR = WIKI_CONTRIB / "llmwiki"
GATE_DIR = WIKI_CONTRIB.parent / "gate"
sys.path.insert(0, str(WIKI_CONTRIB))
sys.path.insert(0, str(LLMWIKI_DIR))
sys.path.insert(0, str(GATE_DIR))

_BOOT_TMP = tempfile.TemporaryDirectory()
os.environ["BOTHOUSE_TEST"] = "1"
os.environ["HOME"] = _BOOT_TMP.name
os.environ["WIKI_DIR"] = str(Path(_BOOT_TMP.name) / "wiki")
(Path(_BOOT_TMP.name) / "wiki").mkdir(parents=True, exist_ok=True)

import discord_said
import export
import ingest
import profiles


class ChannelIsolationWikiTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = Path(self.tmp.name)
        self.data = self.root / "data"
        self.gate_dir = self.data / "gate"
        (self.data / "sessions").mkdir(parents=True, exist_ok=True)
        (self.data / "team").mkdir(parents=True, exist_ok=True)
        (self.data / "wiki").mkdir(parents=True, exist_ok=True)
        self.gate_dir.mkdir(parents=True, exist_ok=True)
        (self.gate_dir / "datadir.py").write_text((GATE_DIR / "datadir.py").read_text(encoding="utf-8"), encoding="utf-8")
        (self.data / "channel_isolation.json").write_text(json.dumps({
            "channels": {"discord:9001": {"deny_bots": ["sub-a"]}}
        }), encoding="utf-8")
        (self.data / "team_workspaces.json").write_text(json.dumps({
            "parents": {"discord:9001": [{"name": "ws9", "id": "9901"}]},
            "handoffs": {
                "discord:9901": [
                    {"chat": "discord:8001", "at": "2026-12-01T10:00:00+00:00", "closed": "2026-12-01T11:00:00+00:00", "board": 100},
                    {"chat": "discord:9001", "at": "2026-12-02T10:00:00+00:00", "board": 101},
                ]
            },
        }), encoding="utf-8")
        (self.data / "sessions" / "lead_abc.json").write_text(json.dumps({
            "user_sessions": {"discord:9001": ["s1"]},
            "sessions": {"s1": {"id": "s1", "agent_session_id": "iso-sess-1234"}},
        }), encoding="utf-8")

        self.orig_env = dict(os.environ)
        os.environ["BOTHOUSE_TEST"] = "1"
        os.environ["BOTHOUSE_DATA_DIR"] = str(self.data)
        os.environ["CC_DATA_DIR"] = str(self.data)
        os.environ["GATE_DIR"] = str(self.gate_dir)
        os.environ.pop("CC_CHANNEL_ISOLATION", None)

    def tearDown(self):
        os.environ.clear()
        os.environ.update(self.orig_env)
        self.tmp.cleanup()

    def test_discord_said_skips_isolated_and_filters_workspace_window(self):
        chans = [
            ("9001", "#isolated"),
            ("9901", "#ws9"),
            ("8001", "#public"),
        ]
        msgs = {
            "9001": [{"id": "1", "timestamp": "2026-12-02T10:05:00+00:00", "content": "secret", "type": 0, "author": {"id": "u1"}}],
            "9901": [
                {"id": "2", "timestamp": "2026-12-01T10:30:00+00:00", "content": "ws old pub", "type": 0, "author": {"id": "u1"}},
                {"id": "3", "timestamp": "2026-12-02T10:15:00+00:00", "content": "ws iso turn", "type": 0, "author": {"id": "u1"}},
            ],
            "8001": [{"id": "4", "timestamp": "2026-12-02T10:20:00+00:00", "content": "pub ok", "type": 0, "author": {"id": "u1"}}],
        }
        lo = datetime(2026, 12, 1, 0, 0, tzinfo=timezone.utc).timestamp()
        hi = datetime(2026, 12, 3, 0, 0, tzinfo=timezone.utc).timestamp()
        with mock.patch.object(discord_said, "user_id", return_value="u1"), \
             mock.patch.object(discord_said, "tokens", return_value=["tok"]), \
             mock.patch.object(discord_said, "cloud_said", return_value=[]):
            out = discord_said.said(
                lo, hi, "lead-b", True,
                list_channels=lambda tok, uid, l: chans,
                fetch=lambda ch, l, h, tok: msgs.get(ch, []),
            )
        texts = [m.text for m in out]
        self.assertIn("ws old pub", texts)
        self.assertIn("pub ok", texts)
        self.assertNotIn("secret", texts)
        self.assertNotIn("ws iso turn", texts)

    def test_export_and_ingest_skip_isolated_session(self):
        dd = ingest._iso_datadir()
        self.assertIsNotNone(dd)
        f_iso = self.root / "abcd1234-iso-sess-1234.jsonl"
        f_iso.write_text('{"type":"user","message":{"content":"hi"}}\n', encoding="utf-8")
        f_text = self.root / "other-sess.jsonl"
        f_text.write_text('{"type":"user","message":{"content":"[bothouse chat_id=9001] secret"}}\n', encoding="utf-8")
        f_ok = self.root / "pub-sess.jsonl"
        f_ok.write_text('{"type":"user","message":{"content":"[bothouse chat_id=8001] normal"}}\n', encoding="utf-8")

        self.assertTrue(ingest._is_isolated_transcript(f_iso, dd))
        self.assertTrue(ingest._is_isolated_transcript(f_text, dd))
        self.assertFalse(ingest._is_isolated_transcript(f_ok, dd))
        self.assertTrue(export._is_isolated_source(dd, f_iso.stem, f_iso))
        self.assertTrue(export._is_isolated_source(dd, f_text.stem, f_text))
        self.assertFalse(export._is_isolated_source(dd, f_ok.stem, f_ok))

    def test_profiles_people_words_skips_isolated_channels(self):
        sess_root = self.root / "agent-sessions"
        pdir = sess_root / "people"
        pdir.mkdir(parents=True, exist_ok=True)
        (pdir / "discord-u1.jsonl").write_text(
            json.dumps({"ts": "2026-12-02T10:05:00.000Z", "channel": "discord:9001:u1", "text": "direct secret", "speaker": "u1"}) + "\n"
            + json.dumps({"ts": "2026-12-02T10:10:00.000Z", "channel": "discord:9901:u1", "text": "ws iso secret", "speaker": "u1"}) + "\n"
            + json.dumps({"ts": "2026-12-01T10:30:00.000Z", "channel": "discord:9901:u1", "text": "ws old pub", "speaker": "u1"}) + "\n"
            + json.dumps({"ts": "2026-12-02T10:20:00.000Z", "channel": "discord:8001:u1", "text": "public ok", "speaker": "u1"}) + "\n",
            encoding="utf-8",
        )
        lo = datetime(2026, 12, 1, 0, 0, tzinfo=timezone.utc).timestamp()
        hi = datetime(2026, 12, 3, 0, 0, tzinfo=timezone.utc).timestamp()
        got = profiles.people_words(lo, hi, root=sess_root)
        self.assertIn("discord-u1", got)
        texts = [row[2] for row in got["discord-u1"][1]]
        self.assertEqual(texts, ["ws old pub", "public ok"])


if __name__ == "__main__":
    unittest.main()
