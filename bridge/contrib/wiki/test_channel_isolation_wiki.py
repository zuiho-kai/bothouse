#!/usr/bin/env python3
"""Unit tests for wiki export / ingest / discord_said channel isolation."""
import json
import os
import sqlite3
import subprocess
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
        (self.data / "config.toml").write_text("[channel_isolation]\nenabled = true\n", encoding="utf-8")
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
        os.environ["GATE_SETUP_DIR"] = str(self.data)
        os.environ["GATE_DIR"] = str(self.gate_dir)
        os.environ.pop("BOARD_DIR", None)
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

    def test_ingest_status_skips_isolated_sessions(self):
        wiki_dir = self.root / "status-wiki"
        tr_dir = self.root / "status-tr" / "proj"
        wiki_dir.mkdir(parents=True, exist_ok=True)
        tr_dir.mkdir(parents=True, exist_ok=True)
        (wiki_dir / "config.json").write_text(json.dumps({"transcripts": str(tr_dir.parent)}), encoding="utf-8")

        (tr_dir / "abcd1234-iso-sess-1234.jsonl").write_text('{"type":"user","message":{"content":"hi"}}\n', encoding="utf-8")
        (tr_dir / "other-sess.jsonl").write_text('{"type":"user","message":{"content":"[bothouse chat_id=9001] secret"}}\n', encoding="utf-8")
        f_active = tr_dir / "pub-active.jsonl"
        f_active.write_text('{"type":"user","message":{"content":"[bothouse chat_id=8001] active"}}\n', encoding="utf-8")
        f_ready = tr_dir / "pub-ready.jsonl"
        f_ready.write_text('{"type":"user","message":{"content":"[bothouse chat_id=8001] ready"}}\n', encoding="utf-8")
        old_ts = datetime(2026, 12, 1, 0, 0, tzinfo=timezone.utc).timestamp()
        os.utime(f_ready, (old_ts, old_ts))

        env = {
            **os.environ,
            "HOME": str(self.root),
            "WIKI_DIR": str(wiki_dir),
            "BOTHOUSE_TEST": "1",
            "BOTHOUSE_DATA_DIR": str(self.data),
            "CC_DATA_DIR": str(self.data),
            "GATE_SETUP_DIR": str(self.data),
            "GATE_DIR": str(self.gate_dir),
        }
        r = subprocess.run(
            [sys.executable, "-X", "utf8", "-I", str(LLMWIKI_DIR / "ingest.py"), "--status"],
            env=env, capture_output=True, text=True, check=True,
        )
        lines = sorted(l.strip() for l in r.stdout.splitlines() if l.strip())
        self.assertEqual(lines, ["active  pub-active", "ready   pub-ready"])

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

    def test_cloud_said_skips_isolated_and_filters_workspace_window(self):
        (self.data / "config.toml").write_text(
            '[channel_isolation]\nenabled = true\n\n'
            '[[projects]]\nname = "lead-b"\nteam_name = "lead-b"\n'
            '[[projects.platforms]]\ntype = "cloud_web"\n'
            'ws_url = "wss://hub.example/cloud-web/ws"\ntoken = "bot-tok"\n',
            encoding="utf-8",
        )
        (self.data / "secrets.env").write_text("RH_HUB_TOKEN=web-tok\n", encoding="utf-8")
        (self.data / "channel_isolation.json").write_text(json.dumps({
            "channels": {"cloud_web:10": {"deny_bots": ["sub-a"]}}
        }), encoding="utf-8")
        (self.data / "team_workspaces.json").write_text(json.dumps({
            "handoffs": {
                "cloud_web:20": [
                    {"chat": "cloud_web:30", "at": "2026-12-01T10:00:00+00:00", "closed": "2026-12-01T11:00:00+00:00", "board": 100},
                    {"chat": "cloud_web:10", "at": "2026-12-02T10:00:00+00:00", "board": 101},
                ]
            }
        }), encoding="utf-8")
        t_old = datetime(2026, 12, 1, 10, 30, tzinfo=timezone.utc).timestamp()
        t_iso = datetime(2026, 12, 2, 10, 15, tzinfo=timezone.utc).timestamp()
        t_pub = datetime(2026, 12, 2, 10, 20, tzinfo=timezone.utc).timestamp()
        fetched = []

        def fake_get(url, tok):
            if url.endswith("/api/rooms?archived=1"):
                return [{"id": 10, "name": "iso"}, {"id": 20, "name": "ws"}, {"id": 30, "name": "pub"}]
            fetched.append(url)
            if "/rooms/20/" in url:
                return {"messages": [
                    {"id": 1, "created_at": t_old, "author_kind": "user", "text": "cw old pub"},
                    {"id": 2, "created_at": t_iso, "author_kind": "user", "text": "cw iso turn"},
                ], "has_more": False}
            if "/rooms/30/" in url:
                return {"messages": [
                    {"id": 3, "created_at": t_pub, "author_kind": "user", "text": "cw pub ok"},
                ], "has_more": False}
            raise AssertionError(f"unexpected room fetch: {url}")

        lo = datetime(2026, 12, 1, 0, 0, tzinfo=timezone.utc).timestamp()
        hi = datetime(2026, 12, 3, 0, 0, tzinfo=timezone.utc).timestamp()
        with mock.patch.object(discord_said, "CONFIG", self.data / "config.toml"):
            out = discord_said.cloud_said(lo, hi, "lead-b", True, get=fake_get)
        texts = [m.text for m in out]
        self.assertEqual(texts, ["cw old pub", "cw pub ok"])
        self.assertFalse(any("/rooms/10/" in u for u in fetched))

    def test_discord_channels_keeps_pooled_workspace_for_per_message_window_filter(self):
        (self.data / "config.toml").write_text(
            '[channel_isolation]\nenabled = true\n\n'
            '[[projects]]\nname = "lead-b"\nteam_name = "lead-b"\n'
            '[[projects.platforms]]\ntype = "discord"\n'
            'allow_from = "111"\ntoken = "bot-tok"\n',
            encoding="utf-8",
        )
        t_old_iso = int(datetime(2026, 12, 1, 10, 30, tzinfo=timezone.utc).timestamp())
        t_now_iso = int(datetime(2026, 12, 2, 10, 15, tzinfo=timezone.utc).timestamp())
        t_pub_iso = int(datetime(2026, 12, 2, 10, 20, tzinfo=timezone.utc).timestamp())
        snow = lambda ts: str((ts * 1000 - discord_said.DISCORD_EPOCH) << 22)

        def fake_get(path, tok, data=None):
            if path == "/users/@me":
                return {"username": "lead-b"}
            if path == "/users/@me/channels":
                return {"id": "dm1"}
            if path == "/users/@me/guilds":
                return [{"id": "g1"}]
            if path == "/guilds/g1/channels":
                return [
                    {"id": "9001", "name": "isolated", "type": 0, "last_message_id": snow(t_now_iso)},
                    {"id": "9901", "name": "ws9", "type": 0, "last_message_id": snow(t_now_iso)},
                    {"id": "8001", "name": "public", "type": 0, "last_message_id": snow(t_pub_iso)},
                ]
            if path == "/guilds/g1/threads/active":
                return {"threads": []}
            if "/threads/archived/" in path:
                return {"threads": [], "has_more": False}
            raise AssertionError(f"unexpected discord _get: {path}")

        fetched_cids = []

        def fake_fetch(ch, lo, hi, tok):
            fetched_cids.append(ch)
            if ch == "dm1":
                return []
            if ch == "9901":
                return [
                    {"id": "2", "timestamp": "2026-12-01T10:30:00+00:00", "content": "ws old pub", "type": 0, "author": {"id": "111"}},
                    {"id": "3", "timestamp": "2026-12-02T10:15:00+00:00", "content": "ws iso turn", "type": 0, "author": {"id": "111"}},
                ]
            if ch == "8001":
                return [
                    {"id": "4", "timestamp": "2026-12-02T10:20:00+00:00", "content": "pub ok", "type": 0, "author": {"id": "111"}},
                ]
            raise AssertionError(f"unexpected fetch for channel {ch}")

        lo = datetime(2026, 12, 1, 0, 0, tzinfo=timezone.utc).timestamp()
        hi = datetime(2026, 12, 3, 0, 0, tzinfo=timezone.utc).timestamp()
        with mock.patch.object(discord_said, "CONFIG", self.data / "config.toml"), \
             mock.patch.object(discord_said, "_get", side_effect=fake_get):
            out = discord_said.said(lo, hi, "lead-b", True, fetch=fake_fetch, cloud=lambda *a: [])
        texts = [m.text for m in out]
        self.assertEqual(texts, ["ws old pub", "pub ok"])
        self.assertNotIn("9001", fetched_cids)
        self.assertIn("9901", fetched_cids)

    def test_load_datadir_falls_back_to_legacy_cc_connect(self):
        import wikiroot
        fake_home = self.root / "home"
        legacy_gate = fake_home / ".cc-connect" / "gate"
        legacy_gate.mkdir(parents=True)
        (legacy_gate / "datadir.py").write_text("MARKER = 'legacy-cc-connect'\n", encoding="utf-8")
        clean = {k: v for k, v in os.environ.items() if k not in ("GATE_DIR", "BOTHOUSE_DATA_DIR", "GATE_SETUP_DIR", "CC_DATA_DIR")}
        clean["HOME"] = str(fake_home)
        with mock.patch.dict(os.environ, clean, clear=True):
            # Also hide repo-local contrib/gate by pointing a copied wikiroot outside repo tree.
            tmp_bin = self.root / "wiki" / "bin"
            tmp_bin.mkdir(parents=True, exist_ok=True)
            wr_copy = tmp_bin / "wikiroot_copy.py"
            wr_copy.write_text((LLMWIKI_DIR / "wikiroot.py").read_text(encoding="utf-8"), encoding="utf-8")
            import importlib.util
            spec = importlib.util.spec_from_file_location("wikiroot_copy", wr_copy)
            mod = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(mod)
            dd = mod.load_datadir()
            self.assertIsNotNone(dd)
            self.assertEqual(getattr(dd, "MARKER", None), "legacy-cc-connect")


if __name__ == "__main__":
    unittest.main()
