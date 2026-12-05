#!/usr/bin/env python3
"""Unit tests for channel memory isolation across gate/board/ctxsvc/reflector/score_night/lead."""
import json
import os
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

GATE_DIR = Path(__file__).resolve().parent
LEAD_DIR = GATE_DIR.parent / "lead"
sys.path.insert(0, str(GATE_DIR))
sys.path.insert(0, str(LEAD_DIR))

_BOOT_TMP = tempfile.TemporaryDirectory()
os.environ["BOTHOUSE_TEST"] = "1"
os.environ["HOME"] = _BOOT_TMP.name
os.environ.pop("GATE_SETUP_DIR", None)
os.environ.pop("GATE_DIR", None)
os.environ["CC_DATA_DIR"] = str(Path(_BOOT_TMP.name) / "data")
os.environ["BOTHOUSE_DATA_DIR"] = str(Path(_BOOT_TMP.name) / "data")
os.environ["BOARD_DIR"] = str(Path(_BOOT_TMP.name) / "team")
os.environ["MEMVOTE_DIR"] = str(Path(_BOOT_TMP.name) / "mem")
(Path(_BOOT_TMP.name) / "data").mkdir(parents=True, exist_ok=True)
(Path(_BOOT_TMP.name) / "team").mkdir(parents=True, exist_ok=True)
(Path(_BOOT_TMP.name) / "mem").mkdir(parents=True, exist_ok=True)

import board
import ctxsvc
import datadir
import forum_page
import gate
import reflector
import score_night

TOOLS_DIR = GATE_DIR.parent / "tools"
sys.path.insert(0, str(TOOLS_DIR))
try:
    import peek  # noqa: E402
except ImportError:
    peek = None


class ChannelIsolationGateTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = Path(self.tmp.name)
        self.data = self.root / "data"
        self.board_dir = self.data / "team"
        self.wiki = self.root / "wiki"
        self.mem = self.root / "mem"
        for d in (self.data / "sessions", self.data / "ctx", self.data / "session_memory", self.board_dir, self.wiki, self.mem):
            d.mkdir(parents=True, exist_ok=True)
        (self.data / "config.toml").write_text("[channel_isolation]\nenabled = true\n", encoding="utf-8")
        (self.data / "channel_isolation.json").write_text(json.dumps({
            "channels": {
                "discord:9001": {"deny_bots": ["sub-a"]}
            }
        }), encoding="utf-8")
        (self.data / "team_workspaces.json").write_text(json.dumps({
            "parents": {
                "discord:9001": [{"name": "工作区9", "id": "9901"}]
            },
            "handoffs": {
                "discord:9901": [
                    {"chat": "discord:8001", "at": "2026-12-01T10:00:00+00:00", "closed": "2026-12-01T11:00:00+00:00", "board": 100},
                    {"chat": "discord:9001", "at": "2026-12-02T10:00:00+00:00", "board": 101},
                ]
            },
            "tasks": {
                "101": {"chat": "discord:9001", "session": "sess-iso-ws", "session_ws": "discord:9901"}
            },
        }), encoding="utf-8")
        (self.data / "sessions" / "lead_abc.json").write_text(json.dumps({
            "user_sessions": {
                "discord:9001": ["s1"],
                "discord:9901": ["s2", "s3"],
            },
            "sessions": {
                "s1": {"id": "s1", "agent_session_id": "sess-iso-direct", "created_at": "2026-12-02T09:00:00+00:00", "updated_at": "2026-12-02T09:10:00+00:00"},
                "s2": {"id": "s2", "agent_session_id": "sess-old-pub", "created_at": "2026-12-01T10:00:00+00:00", "updated_at": "2026-12-01T10:30:00+00:00"},
                "s3": {"id": "s3", "agent_session_id": "sess-iso-active", "created_at": "2026-12-01T11:00:05+00:00", "updated_at": "2026-12-02T10:05:00+00:00"},
            },
        }), encoding="utf-8")
        (self.board_dir / "board.jsonl").write_text(
            json.dumps({"id": 101, "what": "secret task", "chat": "discord:9001", "ws": "discord:9901", "ws_was": "discord:9902", "where": str(self.root / "handoff-9001.md"), "at": "12-02 10:00"}) + "\n"
            + json.dumps({"id": 102, "what": "public task", "chat": "discord:8001", "at": "12-02 10:01"}) + "\n",
            encoding="utf-8",
        )
        self.orig_env = dict(os.environ)
        os.environ["BOTHOUSE_TEST"] = "1"
        os.environ["HOME"] = str(self.root)
        os.environ["BOTHOUSE_DATA_DIR"] = str(self.data)
        os.environ["CC_DATA_DIR"] = str(self.data)
        os.environ["BOARD_DIR"] = str(self.board_dir)
        os.environ["MEMVOTE_DIR"] = str(self.mem)
        os.environ.pop("CC_CHANNEL_ISOLATION", None)
        os.environ.pop("CC_PROJECT", None)
        os.environ.pop("CC_SESSION_KEY", None)
        self.orig_board_dir = board.DIR
        board.DIR = self.board_dir
        self.orig_exp = (ctxsvc.EXP, ctxsvc.WIKI, forum_page.EXP, reflector.PUSH, score_night.PUSH)
        ctxsvc.EXP = self.mem
        ctxsvc.WIKI = self.wiki
        forum_page.EXP = self.mem
        reflector.PUSH = self.mem / "push.jsonl"
        score_night.PUSH = self.mem / "push.jsonl"

    def tearDown(self):
        board.DIR = self.orig_board_dir
        ctxsvc.EXP, ctxsvc.WIKI, forum_page.EXP, reflector.PUSH, score_night.PUSH = self.orig_exp
        os.environ.clear()
        os.environ.update(self.orig_env)
        self.tmp.cleanup()

    def test_datadir_resolution(self):
        self.assertTrue(datadir.is_chat_denied("sub-a", "discord:9001"))
        self.assertTrue(datadir.is_chat_denied("sub-a", "relay:lead-b:discord:9001"))
        self.assertTrue(datadir.is_chat_denied("sub-a", "discord:9901"))
        self.assertFalse(datadir.is_chat_denied("lead-b", "discord:9001"))
        self.assertFalse(datadir.is_chat_denied("sub-a", "discord:8001"))
        self.assertEqual(datadir.isolated_chat_of("discord:9901", ts="2026-12-01T10:30:00+00:00"), None)
        self.assertEqual(datadir.isolated_chat_of("discord:9901", ts="2026-12-02T10:05:00+00:00"), "discord:9001")
        sids = datadir.isolated_session_ids("sub-a")
        self.assertIn("sess-iso-direct", sids)
        self.assertIn("sess-iso-ws", sids)
        self.assertIn("sess-iso-active", sids)
        self.assertNotIn("sess-old-pub", sids)
        self.assertTrue(datadir.is_text_isolated("notes in handoff-9001.md", "sub-a"))

    def test_board_visibility_and_ws_was(self):
        os.environ["CC_PROJECT"] = "sub-a"
        all_lines = board.lines(all_chats=True)
        self.assertEqual(len(all_lines), 1)
        self.assertIn("public task", all_lines[0])
        os.environ["CC_PROJECT"] = "lead-b"
        iso_item = board.item_by_id(101)
        self.assertFalse(board.visible_here(iso_item, "discord:9902"))
        self.assertTrue(board.visible_here(iso_item, "discord:9901"))
        os.environ["CC_PROJECT"] = "sub-a"
        self.assertIn("无权查看", board.foreign_why(iso_item, "discord:9001"))

    def test_ctxsvc_and_gate_block_denied_bot(self):
        with mock.patch.object(ctxsvc, "match_wiki", return_value=[]):
            res_sub = ctxsvc.context({"bot": "sub-a", "key": "discord:9001", "text": "hello"})
            self.assertEqual(res_sub, {"wiki": []})
            res_ws = ctxsvc.context({"bot": "sub-a", "key": "discord:9901", "text": "hello"})
            self.assertEqual(res_ws, {"wiki": []})
            self.assertFalse((self.mem / "push.jsonl").exists())

        (self.data / "session_memory" / "corrected.jsonl").write_text(
            json.dumps({"at": 9999999999.0, "bot": "sub-a", "key": "discord:9001", "lines": ["do not leak"]}) + "\n",
            encoding="utf-8",
        )
        self.assertEqual(ctxsvc.corrected_items("sub-a", "discord:8001"), [])

        bi = ctxsvc.board_items("discord:8001", bot="sub-a")
        self.assertTrue(all("secret task" not in x["desc"] and "别的频道还有" not in x["desc"] for x in bi))

        act, reason, _ = gate.route({"session_key": "discord:9001", "content": "hi"}, bot="sub-a")
        self.assertEqual(act, "context")
        self.assertIn("isolated", reason)

    def test_stash_scope_and_exp_log(self):
        # F8: public blocks viewed from an isolated channel must NOT become isolated.
        pub_cid = "abcd1234"
        ctxsvc.stash(pub_cid, "shared public rule text")
        with mock.patch.object(ctxsvc, "match_wiki", return_value=[]):
            ctxsvc.context({"bot": "lead-b", "key": "discord:9001", "text": "status"})
        self.assertFalse((self.mem / "push.jsonl").exists())
        # Calling stash on an existing public entry must not taint it.
        ctxsvc.stash(pub_cid, "shared public rule text")
        self.assertFalse((self.data / "ctx" / f"{pub_cid}.scope").exists())

        # F3: multi-channel match writes explicit {"chats": [...]}, never "isolated".
        (self.data / "config.toml").write_text("[channel_isolation]\nenabled = true\n", encoding="utf-8")
        (self.data / "channel_isolation.json").write_text(json.dumps({
            "channels": {
                "discord:9001": {"deny_bots": ["sub-a"]},
                "discord:9002": {"deny_bots": ["sub-b"]},
            }
        }), encoding="utf-8")
        ctxsvc.stash("deadbeef", "mentions 9001 and 9002 together")
        scope_doc = json.loads((self.data / "ctx" / "deadbeef.scope").read_text(encoding="utf-8"))
        self.assertEqual(scope_doc, {"chats": ["discord:9001", "discord:9002"]})

        # R2-F8: public role note stays public; only content carrying isolated markers gets .scope.
        own_wiki = self.root / "own-wiki"
        own_wiki.mkdir(parents=True, exist_ok=True)
        (own_wiki / "note.md").write_text("- shared tool instructions\n- isolated note 9001\n", encoding="utf-8")
        fut_pub = ctxsvc._search_start(lambda: ctxsvc._row("note.md", "- shared tool instructions", "note", root=own_wiki, ln=1))
        res_pub, _ = fut_pub.result(timeout=5)
        fut_iso = ctxsvc._search_start(lambda: ctxsvc._row("note.md", "- isolated note 9001", "note", root=own_wiki, ln=2))
        res_iso, _ = fut_iso.result(timeout=5)
        pub_id = res_pub["id"].lstrip("#")
        iso_id = res_iso["id"].lstrip("#")
        self.assertFalse((self.data / "ctx" / f"{pub_id}.scope").exists())
        self.assertIn("discord:9001", (self.data / "ctx" / f"{iso_id}.scope").read_text(encoding="utf-8"))

    def test_f1_suffix_and_f7_peek_rollout(self):
        # F1: user/thread suffix keys & relay wrappers must be denied.
        for key in ("discord:9001:user-1", "relay:lead-b:discord:9001:user-1", "discord:9901:user-1"):
            self.assertTrue(datadir.is_chat_denied("sub-a", key), key)
        # F7: peek._iso_check matches Codex rollout-<ts>-<UUID>.jsonl and markers past 16KB.
        roll = self.root / "rollout-2026-12-04T21-00-00-sess-iso-active.jsonl"
        roll.write_text('{"type":"session_meta","payload":{"id":"sess-iso-active"}}\n', encoding="utf-8")
        long_log = self.root / "rollout-2026-12-04T21-00-00-other.jsonl"
        long_log.write_text(("x" * 22000) + "\n[bothouse chat_id=9001] secret\n", encoding="utf-8")
        os.environ["CC_PROJECT"] = "sub-a"
        os.environ["GATE_DIR"] = str(GATE_DIR)
        if peek is not None:
            self.assertTrue(peek._iso_check(str(self.data / "config.toml"), {"kind": "codex"}, str(roll)))
            self.assertTrue(peek._iso_check(str(self.data / "config.toml"), {"kind": "codex"}, str(long_log)))

    def test_config_switch_default_off(self):
        cfg = self.data / "config.toml"
        cfg.unlink()
        self.assertEqual(datadir.isolation_rules(), {})
        self.assertFalse(datadir.is_chat_denied("sub-a", "discord:9001"))

        cfg.write_text("[channel_isolation\nbroken =", encoding="utf-8")
        import io
        stderr_buf = io.StringIO()
        with mock.patch.object(sys, "stderr", stderr_buf):
            self.assertTrue(datadir.is_chat_denied("sub-a", "discord:9001"))
        self.assertIn("failed to parse", stderr_buf.getvalue())

        cfg.write_text('language = "zh"\n', encoding="utf-8")
        self.assertEqual(datadir.isolation_rules(), {})
        self.assertFalse(datadir.is_chat_denied("sub-a", "discord:9001"))

        cfg.write_text("[channel_isolation]\nenabled = false\n", encoding="utf-8")
        self.assertEqual(datadir.isolation_rules(), {})
        with mock.patch.dict(os.environ, {"CC_CHANNEL_ISOLATION": str(self.data / "channel_isolation.json")}):
            self.assertEqual(datadir.isolation_rules(), {})

        ext_cfg = self.root / "external-config.toml"
        ext_cfg.write_text("[channel_isolation]\nenabled = true\n", encoding="utf-8")
        with mock.patch.dict(os.environ, {"CC_CONFIG_PATH": str(ext_cfg)}):
            self.assertTrue(datadir.is_chat_denied("sub-a", "discord:9001"))

        cfg.write_text("[channel_isolation]\nenabled = true\n", encoding="utf-8")
        self.assertTrue(datadir.is_chat_denied("sub-a", "discord:9001"))

        # Legacy Python (<3.11) without stdlib tomllib falls back to vendored third_party/tomli.
        cfg.write_text("[channel_isolation]\nenabled = false\n", encoding="utf-8")
        sys.modules.pop("datadir_tomli", None)
        with mock.patch.dict(sys.modules, {"tomllib": None}):
            self.assertEqual(datadir.isolation_rules(), {})
            self.assertFalse(datadir.is_chat_denied("sub-a", "discord:9001"))

        # When neither tomllib nor vendored tomli can be loaded, fail closed with stderr warning.
        datadir._rules_cache.clear()
        err_buf = io.StringIO()
        with mock.patch.dict(sys.modules, {"tomllib": None}), \
             mock.patch.object(datadir, "_toml_reader", side_effect=ImportError("no toml")), \
             mock.patch.object(sys, "stderr", err_buf):
            self.assertTrue(datadir.is_chat_denied("sub-a", "discord:9001"))
        self.assertIn("no toml", err_buf.getvalue())

    def test_backlog_lines_filtered_by_channel(self):
        (self.board_dir / "board.jsonl").write_text(
            json.dumps({"id": 201, "what": "ch1 backlog", "chat": "discord:8001", "backlog": "later", "at": "12-02 10:00"}) + "\n"
            + json.dumps({"id": 202, "what": "ch2 backlog", "chat": "discord:8002", "backlog": "later", "at": "12-02 10:01"}) + "\n",
            encoding="utf-8",
        )
        os.environ["CC_PROJECT"] = "lead-b"
        os.environ["CC_SESSION_KEY"] = "discord:8001"
        lines = board.backlog_lines()
        self.assertEqual(len(lines), 1)
        self.assertIn("ch1 backlog", lines[0])
        self.assertNotIn("ch2 backlog", "\n".join(lines))
        self.assertEqual(board.backlog_count(), 1)
        desc = ctxsvc.board_items("discord:8001", bot="lead-b")[0]["desc"]
        self.assertIn("另有 1 件待办", desc)

    def test_legacy_item_owner_normalization(self):
        legacy_sk_only = {"id": 301, "what": "sk only", "sk": "discord:9001"}
        self.assertEqual(datadir.item_owner_chat(legacy_sk_only), "")
        self.assertEqual(board.owner_chat(legacy_sk_only), "")
        self.assertFalse(datadir.is_item_denied(legacy_sk_only, "sub-a"))

        bare_chat = {"id": 302, "what": "bare chat", "chat": "9001"}
        self.assertEqual(datadir.item_owner_chat(bare_chat), "discord:9001")
        self.assertEqual(board.owner_chat(bare_chat), "discord:9001")
        self.assertTrue(datadir.is_item_denied(bare_chat, "sub-a"))

    def test_isolator_reuses_loaded_rules_and_invalidates_on_mtime(self):
        with mock.patch.object(datadir, "isolation_rules", wraps=datadir.isolation_rules) as rules_spy, \
             mock.patch.object(datadir, "team_workspaces", wraps=datadir.team_workspaces) as tw_spy:
            iso = datadir.isolator()
            for _ in range(50):
                self.assertEqual(iso.isolated_chat_of("discord:9001", bot="sub-a"), "discord:9001")
                self.assertIsNone(iso.isolated_chat_of("discord:8001", bot="sub-a"))
            self.assertEqual(rules_spy.call_count, 1)
            self.assertEqual(tw_spy.call_count, 1)

        # File stat cache invalidates when channel_isolation.json changes.
        (self.data / "channel_isolation.json").write_text(json.dumps({
            "channels": {"discord:9002": {"deny_bots": ["sub-a"]}}
        }), encoding="utf-8")
        self.assertFalse(datadir.is_chat_denied("sub-a", "discord:9001"))
        self.assertTrue(datadir.is_chat_denied("sub-a", "discord:9002"))


if __name__ == "__main__":
    unittest.main()
