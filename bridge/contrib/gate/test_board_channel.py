"""聊天频道里 board list 只列本频道派的活，--all 看全表标来源；别的频道的活续办、放行、转交、改板一律拒绝。
场景：任务从频道 1000000000000000115 派出，主频道 1000000000000000114 跑 board list 不可跨频道操作。"""
import io, json, os, shutil, subprocess, sys, tempfile, unittest
from contextlib import redirect_stdout
from pathlib import Path

HERE = Path(__file__).resolve().parent
TMP = tempfile.mkdtemp(prefix="board-channel-")
os.environ.update(BOARD_DIR=TMP, GATE_SETUP_DIR=TMP, CC_BIN="/usr/bin/false")  # 隔离：不读写真实数据目录、不调桥
sys.path.insert(0, str(HERE))
import board  # noqa: E402
import ctxsvc  # noqa: E402

MAIN, OTHER, WS = "discord:1000000000000000114", "discord:1000000000000000115", "discord:1000000000000000120"
NOTES = os.path.join(TMP, "h834.md")
ITEMS = [
    {"id": 834, "what": "示例任务A", "where": NOTES, "status": "暂停", "who": "工作区7角色A", "at": "11-17 00:58",
     "chat": OTHER, "sk": OTHER, "ch": OTHER.split(":")[1], "ws_was": WS, "paused": "11-17 00:58"},
    {"id": 836, "what": "任务板隔离测试", "where": "-", "status": "进行中", "who": "工作区1角色A", "at": "11-17 01:55",
     "chat": MAIN, "sk": "discord:1000000000000000118", "ch": "1000000000000000118", "ws": "discord:1000000000000000118"},
]


def run(tool, *args, key=MAIN, extra_env=None):
    path = HERE / "board.py" if tool == "board" else HERE.parent / "lead" / tool
    env = {k: v for k, v in os.environ.items() if k not in ("CC_CONFIG_PATH", "CC_CHANNEL_ISOLATION")}
    env.update(CC_SESSION_KEY=key, BOTHOUSE_TEST="1")
    if extra_env:
        env.update(extra_env)
    return subprocess.run([sys.executable, "-I", str(path), *args], capture_output=True, text=True, env=env, timeout=60)


class Channel(unittest.TestCase):
    def setUp(self):
        Path(NOTES).write_text("# h\n", encoding="utf-8")
        # #834 的暂停时刻取现在：写死 11-17 00:58 的话，过了闲置门槛（24 小时）每个 board 命令顺带的自动收起
        # （board.prune_why ③，b7c52fc7e #457）会把它收进 board-done.jsonl，测的就不是频道过滤了
        now = board._now()
        its = [dict(i, paused=now, at=now) if i.get("paused") else i for i in ITEMS]
        Path(TMP, "board.jsonl").write_text("".join(json.dumps(i, ensure_ascii=False) + "\n" for i in its), encoding="utf-8")

    def test_adapter_sessions_round_trip_through_board(self):
        sessions = [
            ("qq:g:123", "qq:g:123"),
            ("qq:g:456", "qq:g:456"),
            ("qq:111:456", "qq:g:111"),
            ("qq:111", "qq:111"),
            ("dingtalk:g:cid1:staff", "dingtalk:cid1"),
            ("dingtalk:g:cid2", "dingtalk:cid2"),
            ("dingtalk:d:cid3:staff", "dingtalk:cid3"),
            ("relay:bot:discord:123:user", "discord:123"),
        ]
        path = Path(TMP, "board.jsonl")
        path.write_text("", encoding="utf-8")
        for key, _ in sessions:
            result = run("board", "add", f"task-{key}", "-", "进行中", "owner", "--short", "检查", key=key)
            self.assertEqual(result.returncode, 0, result.stderr)
        rows = [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]
        self.assertEqual([(i["chat"], i["sk"]) for i in rows], [(c, c) for _, c in sessions])
        for index, (key, chat) in enumerate(sessions):
            with self.subTest(key=key):
                out = run("board", "list", key=key)
                self.assertEqual(out.returncode, 0, out.stderr)
                self.assertIn(f"task-{key}｜", out.stdout)
                self.assertEqual(out.stdout.count("task-"), 1)
                self.assertTrue(board.in_chat(rows[index], chat))
        self.assertTrue(board.in_chat(rows[2], "qq:111:789"))
        self.assertTrue(board.in_chat(rows[0], "relay:bot:qq:g:123:user"))
        result = run("board", "update", str(rows[0]["id"]), "跨群改动", key="qq:g:456")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("qq:g:123", result.stderr)
        self.assertNotIn("跨群改动", path.read_text(encoding="utf-8"))

    def test_explicit_assignment_preserves_owner_when_bound_to_workspace(self):
        sessions = [
            ("qq:g:123", "qq:g:123"),
            ("qq:g:456", "qq:g:456"),
            ("qq:111:456", "qq:g:111"),
            ("dingtalk:g:cid1:staff", "dingtalk:cid1"),
            ("dingtalk:g:cid2", "dingtalk:cid2"),
            ("discord:123:user", "discord:123"),
        ]
        for key, expected in sessions:
            with self.subTest(key=key):
                nid = board.add("task", "-", "进行中", "owner", chat=key, ws=WS)
                item = board.item_by_id(nid)
                self.assertEqual(item["chat"], expected)
                self.assertEqual(item["sk"], WS)
                self.assertTrue(board.visible_here(item, key))

    def test_truncated_owners_and_reused_workspaces_do_not_match_other_groups(self):
        for ambiguous, key in [("qq:g", "qq:g:123"), ("dingtalk:g", "dingtalk:g:cid1"),
                               ("dingtalk:d", "dingtalk:d:cid2:staff")]:
            item = {"id": 1, "chat": ambiguous, "sk": key, "ch": "123"}
            self.assertFalse(board.owner_chat(item))
            self.assertFalse(board.visible_here(item, key))
            self.assertFalse(board.visible_here(item, "discord:123"))
        for field in ("ws", "ws_was"):
            item = {"id": 1, "chat": OTHER, field: "qq:g:123"}
            self.assertTrue(board.visible_here(item, "qq:123:456"))
            self.assertFalse(board.visible_here(item, "qq:g:456"))
            self.assertFalse(board.visible_here(item, "discord:123"))

    def test_list_only_this_channel(self):
        out = run("board", "list").stdout
        self.assertIn("#836", out)
        self.assertNotIn("#834", out)
        self.assertIn("别的频道还有 1 件", out)
        self.assertIn("#834", run("board", "list", key=OTHER).stdout)
        self.assertIn("#834", run("board", "list", key=WS).stdout)  # 它绑过的工作区照常看得到

    def test_list_all_marks_source(self):
        out = run("board", "list", "--all").stdout
        self.assertIn("#834 示例任务A", out)
        self.assertIn("来自 <#1000000000000000115>", out)

    def test_no_session_key_unchanged(self):
        env = {k: v for k, v in os.environ.items() if k != "CC_SESSION_KEY"}
        out = subprocess.run([sys.executable, "-I", str(HERE / "board.py")], capture_output=True, text=True, env=env).stdout
        self.assertIn("#834", out)
        self.assertIn("#836", out)

    def test_ctxsvc_same_filter(self):
        body = ctxsvc.board_items(MAIN)[0]["desc"]
        self.assertIn("#836", body)
        self.assertNotIn("#834", body)

    def test_writes_refused_elsewhere(self):
        for tool, args in [("board", ["update", "834", "接着做"]), ("board", ["resume", "834"]),
                           ("board", ["pause", "834"]), ("board", ["backlog", "834"]), ("board", ["done", "834", "0"]),
                           ("th", ["ok", "834", "x", str(HERE / "board.py")])]:
            r = run(tool, *args)
            self.assertNotEqual(r.returncode, 0, (tool, args))
            self.assertIn("这件是 <#1000000000000000115> 派的，到那边处理", r.stderr, (tool, args, r.stderr))
        self.assertTrue(next(i for i in board.items() if i["id"] == 834).get("paused"))  # 板子没动

    def test_own_channel_and_own_workspace_pass(self):
        self.assertIsNone(board.foreign_why(board.item_by_id(834), OTHER))
        self.assertIsNone(board.foreign_why(board.item_by_id(834), WS))
        self.assertIsNone(board.foreign_why(board.item_by_id(836), "discord:1000000000000000118"))
        self.assertIsNone(board.foreign_why(board.item_by_id(834), ""))
        self.assertEqual(run("board", "update", "836", "做到一半").returncode, 0)

    def test_cross_channel_done_requires_non_empty_reason(self):
        for args in (["done", "834", "0", "--cross-channel"], ["done", "834", "0", "--cross-channel", "   "]):
            r = run("board", *args)
            self.assertNotEqual(r.returncode, 0, args)
            self.assertIn("--cross-channel", r.stderr)
        self.assertTrue(any(i["id"] == 834 for i in board.items()))

    def test_cross_channel_done_closes_audits_and_parks_workspace(self):
        d = Path(tempfile.mkdtemp(prefix="board-cross-done-"))
        self.addCleanup(shutil.rmtree, d, ignore_errors=True)
        log = d / "cc.log"
        fake = d / "fakecc"
        fake.write_text(
            f"#!/bin/sh\necho \"$@\" >> {log}\n"
            "if [ \"$2\" = transition ]; then echo '{\"known\":true,\"state\":\"closed\"}'; exit 0; fi\n"
            "if [ \"$2\" = park ]; then echo '{\"freed\":true}'; exit 0; fi\n"
            "exit 1\n",
            encoding="utf-8",
        )
        fake.chmod(0o755)
        now = board._now()
        its = [
            {"id": 834, "what": "paused task", "where": NOTES, "status": "暂停", "who": "工作区7C酱", "at": now,
             "chat": OTHER, "sk": OTHER, "ch": OTHER.split(":")[1], "ws_was": WS, "paused": now},
            {"id": 835, "what": "bound task", "where": NOTES, "status": "进行中", "who": "工作区2C酱", "at": now,
             "chat": OTHER, "sk": OTHER, "ch": OTHER.split(":")[1], "ws": "discord:202", "bound": "2026-12-09T00:00:00+00:00"},
        ]
        (d / "board.jsonl").write_text("".join(json.dumps(i, ensure_ascii=False) + "\n" for i in its), encoding="utf-8")
        env = {"BOARD_DIR": str(d), "GATE_SETUP_DIR": str(d), "CC_BIN": str(fake), "CC_PROJECT": "leadbot"}

        r1 = run("board", "done", "834", "0", "--cross-channel", "explicit operator cleanup", extra_env=env)
        self.assertEqual(r1.returncode, 0, r1.stderr)
        self.assertIn("已结束", r1.stdout)
        self.assertEqual([json.loads(x)["id"] for x in (d / "board.jsonl").read_text(encoding="utf-8").splitlines()], [835])

        done_recs = [json.loads(x) for x in (d / "board-done.jsonl").read_text(encoding="utf-8").splitlines()]
        self.assertEqual(len(done_recs), 1)
        self.assertEqual(done_recs[0]["id"], 834)
        self.assertEqual(done_recs[0]["rework"], 0)
        self.assertEqual(done_recs[0]["cross_channel_why"], "explicit operator cleanup")
        self.assertEqual(done_recs[0]["cross_channel_by"], "leadbot")
        self.assertEqual(done_recs[0]["cross_channel_from"], MAIN)

        events = [json.loads(x) for x in (d / "board-events.jsonl").read_text(encoding="utf-8").splitlines()]
        self.assertEqual(events[0]["kind"], "done")
        self.assertEqual(events[0]["id"], "834")
        self.assertIn("explicit operator cleanup", events[0].get("note", ""))

        r2 = run("board", "done", "835", "0", "closed cross-channel", "--cross-channel", "explicit operator cleanup", extra_env=env)
        self.assertEqual(r2.returncode, 0, r2.stderr)
        self.assertIn("工作区已放回池子", r2.stdout)
        cc_calls = log.read_text(encoding="utf-8")
        self.assertIn("workspace transition --board 835 --to closed", cc_calls)
        self.assertIn("workspace park --session-key discord:202 --chat discord:1000000000000000115 --before 2026-12-09T00:00:00+00:00 --stop --json", cc_calls)

    def test_cross_channel_done_keeps_isolation_boundary(self):
        d = Path(tempfile.mkdtemp(prefix="board-cross-iso-"))
        self.addCleanup(shutil.rmtree, d, ignore_errors=True)
        fake = d / "fakecc"
        fake.write_text("#!/bin/sh\necho '{\"known\":false}'\n", encoding="utf-8")
        fake.chmod(0o755)
        (d / "config.toml").write_text("[channel_isolation]\nenabled = true\n", encoding="utf-8")
        (d / "channel_isolation.json").write_text(
            json.dumps({"channels": {OTHER: {"deny_bots": ["denied-bot"]}}}),
            encoding="utf-8",
        )
        now = board._now()
        (d / "board.jsonl").write_text(
            json.dumps({"id": 834, "what": "isolated task", "where": NOTES, "status": "暂停", "who": "工作区7C酱",
                        "at": now, "chat": OTHER, "sk": OTHER, "ch": OTHER.split(":")[1], "paused": now}, ensure_ascii=False) + "\n",
            encoding="utf-8",
        )
        denied_env = {"BOARD_DIR": str(d), "GATE_SETUP_DIR": str(d), "BOTHOUSE_DATA_DIR": str(d), "CC_BIN": str(fake), "CC_PROJECT": "denied-bot"}
        r = run("board", "done", "834", "0", "--cross-channel", "explicit operator cleanup", extra_env=denied_env)
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("无权查看或操作", r.stderr)
        self.assertEqual(len((d / "board.jsonl").read_text(encoding="utf-8").splitlines()), 1)

        allowed_env = {"BOARD_DIR": str(d), "GATE_SETUP_DIR": str(d), "BOTHOUSE_DATA_DIR": str(d), "CC_BIN": str(fake), "CC_PROJECT": "allowed-bot"}
        r_ok = run("board", "done", "834", "0", "--cross-channel", "explicit operator cleanup", extra_env=allowed_env)
        self.assertEqual(r_ok.returncode, 0, r_ok.stderr)
        self.assertEqual((d / "board.jsonl").read_text(encoding="utf-8").strip(), "")

    def test_cross_channel_does_not_bypass_other_write_commands(self):
        for args in (["update", "834", "接着做", "--cross-channel", "reason"],
                     ["pause", "834", "--cross-channel", "reason"]):
            r = run("board", *args)
            self.assertNotEqual(r.returncode, 0, args)
            self.assertIn("这件是 <#1000000000000000115> 派的，到那边处理", r.stderr)


if __name__ == "__main__":
    unittest.main()
