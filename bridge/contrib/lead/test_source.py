"""_source：聊天原文里每句是谁说的、续做和转话只补新说的、主角色的话只作参考
（用户 11-21「你不要指定说做什么，把我们原文给他，让他自己判断」）。"""
import datetime as dt, json, os, sys, tempfile, time, unittest
from pathlib import Path
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(HERE.parent / "gate"))
import _source  # noqa: E402
import _team  # noqa: E402


def with_team(fn):
    import importlib, lead
    team = Path(tempfile.mkdtemp()) / "gate-team.json"
    team.write_text(json.dumps({
        "lead": {"name": "lead", "id": "1"},
        "subs": {"helper": {"name": "helper", "id": "2"}, "reviewer": {"name": "Claude二号", "id": "3"}},
    }, ensure_ascii=False), encoding="utf-8")
    with patch.dict(os.environ, {"GATE_TEAM": str(team)}):
        _team._TEAM = None
        try:
            return fn()
        finally:
            _team._TEAM = None
            importlib.reload(lead)


class SourceTest(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp())
        self.notes = self.tmp / "h.md"

    def write(self, text, dump=None):
        self.notes.write_text(text, encoding="utf-8")
        if dump is not None:
            Path(_source.dump_path(str(self.notes))).write_text(dump, encoding="utf-8")
        return str(self.notes)

    def test_discussion_attributes_leading_bot_and_strips_task_fact(self):
        now = dt.datetime.now().astimezone()
        start = now - dt.timedelta(minutes=30)
        msgs = [
            ((now - dt.timedelta(minutes=10)).isoformat(), "user",
             "（最新，回这条）\n【lead-bot】【退】请换人复核"),
            ((now - dt.timedelta(minutes=5)).isoformat(), "user",
             "[任务帖事实，由桥提供]\n这是任务帖 #9 里的真人回话\n[/任务帖事实]\n[replying to bot: 确认吗]\n就按这个改"),
        ]
        out = _source._discussion(msgs, [], start)
        self.assertEqual(len(out), 2)
        self.assertEqual(out[0][1], "lead-bot（bot）")
        self.assertFalse(_source.is_user(out[0][1], out[0][2]))
        self.assertEqual(out[1][1], "用户")
        self.assertEqual(out[1][2], "就按这个改")
        self.assertTrue(_source.is_user(out[1][1], out[1][2]))

    def test_unknown_sender_recovered_only_from_matching_bridge_receipt(self):
        now = dt.datetime.now().astimezone()
        stamp = now.strftime("%m-%d %H:%M")
        path = self.write("## 用户原话\n旧要求\n", f"### {stamp} {_source.UNKNOWN_WHO}\n带书来\n")
        def receipt(name, text, chat="discord:42", human=True):
            return json.dumps(dict(time=now.isoformat(), source="bridge", type="message", project="proj",
                                   session_key=chat, text="（最新，回这条）\n" + text,
                                   data=dict(trigger="user", human=human, user=name)))
        events = [receipt("alice", "带书来"), receipt("bob", "带书来", "discord:7"),
                  receipt("alice", "相同"), receipt("bob", "相同"), receipt("helper", "催办", human=False)]
        (self.tmp / "events.jsonl").write_text("\n".join(events))
        with patch.dict(os.environ, {"CC_DATA_DIR": str(self.tmp)}), patch.object(_source, "_history", return_value=([], [])):
            keys = {(stamp, text) for text in ("带书来", "相同", "催办")}
            self.assertEqual(_source._verified_senders("discord:42", "proj", keys), {(stamp, "带书来"): "用户（昵称：alice）"})
            self.assertEqual(_source._verified_senders("discord:42", "other", keys), {})
            with open(_source.dump_path(path), "a", encoding="utf-8") as dump:
                dump.write(f"# 追加：发言人更正\n### {stamp} alice\n带书来\n")
            _source.append_new(path, "discord:42", "proj")
            _source.append_new(path, "discord:42", "proj")
        self.assertEqual(_source.read_dump(_source.dump_path(path)),
                         [(stamp, _source.UNKNOWN_WHO, "带书来"), (stamp, "alice", "带书来"),
                          (stamp, "用户（昵称：alice）", "带书来")])
        self.assertNotIn("带书来", self.notes.read_text())

    def test_relay_text(self):
        fresh = [("11-24 15:00", "zuiho", "标题别动")]
        out = _source.relay_text(fresh, "用户让改副标题")
        self.assertLess(out.index("「标题别动」"), out.index(f"{_source.LEAD_SAYS}：用户让改副标题"))
        raw = _source.BRIDGE_RAW[0] + "标题别动"
        self.assertEqual(_source.relay_text(fresh, raw), raw)  # 桥原样转的用户话不标参考、不重复列
        self.assertEqual(_source.relay_text([], ""), "")

    def test_append_new_adds_only_later_user_words(self):
        now = dt.datetime.now().astimezone()
        sess = self.tmp / "sessions"
        (sess / "proj_ab.history").mkdir(parents=True)
        (sess / "proj_ab.json").write_text(json.dumps({"user_sessions": {"discord:42": ["s1"]},
                                                       "sessions": {"s1": {"agent_session_id": "x"}}}))
        path = self.write("## 用户原话\n- x\n", "# 聊天频道 discord:42 讨论原文\n\n")
        self.assertEqual(_source.append_new(str(self.tmp / "none.md"), "discord:42", "proj"), [])  # 没导过原话的旧交接不导
        past = time.time() - 600
        os.utime(_source.dump_path(path), (past, past))
        (sess / "proj_ab.history" / "s1.jsonl").write_text("\n".join(json.dumps(m, ensure_ascii=False) for m in [
            {"role": "user", "content": "（最新，回这条）\n上次导出前说的", "timestamp": (now - dt.timedelta(minutes=30)).isoformat()},
            {"role": "user", "content": "[bothouse sender_id=1 sender_name=\"zuiho\" platform=discord chat_id=42]\n（最新，回这条）\n标题别动", "timestamp": (now - dt.timedelta(minutes=2)).isoformat()},
            {"role": "assistant", "content": "好，改副标题", "timestamp": (now - dt.timedelta(minutes=1)).isoformat()}]) + "\n")
        with patch.dict(os.environ, {"CC_DATA_DIR": str(self.tmp)}):
            fresh = _source.append_new(path, "discord:42", "proj")
            self.assertEqual([t for _, _, t in fresh], ["标题别动"])
            dump = Path(_source.dump_path(path)).read_text(encoding="utf-8")
            self.assertIn("# 追加：", dump)
            self.assertNotIn("好，改副标题", dump)  # 主角色的新话只留问句，这条没有问句
            self.assertIn(_source._LEAD_NONE, dump)
            self.assertIn("好，改副标题", Path(_source.lead_path(path)).read_text(encoding="utf-8"))  # 全文在她那份里
            self.assertNotIn("上次导出前说的", dump)
            self.assertEqual(_source.append_new(path, "discord:42", "proj"), [])  # 再跑不重复导

    def test_bare_mention_requires_exact_known_member(self):
        def check():
            self.assertFalse(_source.is_user("alice", "@helper"))
            self.assertFalse(_source.is_user("alice", "@helper(你)"))
            self.assertFalse(_source.is_user("alice", "@helper（你）"))
            self.assertFalse(_source.is_user("alice", "<@2>"))
            self.assertTrue(_source.is_user("alice", "@helper还没弄好？"))
            self.assertTrue(_source.is_user("alice", "@helper停"))
            self.assertTrue(_source.is_user("alice", "停"))
            self.assertTrue(_source.is_user("alice", "@stranger"))
            self.assertTrue(_source.is_user("alice", "@helper（补充说明）"))
            self.assertTrue(_source.is_user("alice", "<@2>还没弄好？"))
        with_team(check)

    def test_channel_senders_drops_ambiguous_same_text(self):
        now = dt.datetime.now().astimezone()
        start = now - dt.timedelta(minutes=30)
        history = [
            {"content": "可以", "author_name": "helper", "is_bot": True},
            {"content": "可以", "author_name": "alice", "is_bot": False},
            {"content": "收到", "author_name": "helper", "is_bot": True},
            {"content": "收到", "author_name": "helper", "is_bot": True},
            {"content": "按这个改", "author_name": "alice", "is_bot": False},
        ]
        with patch.object(_team, "api_socket") as sock, \
                patch.object(_team, "channel_history", return_value=history):
            sock.return_value.exists.return_value = True
            senders = _source._channel_senders("discord:42", "proj")
        self.assertNotIn("可以", senders)
        self.assertEqual(senders["收到"], "helper（bot）")
        self.assertEqual(senders["按这个改"], "alice")

        msgs = [
            ((now - dt.timedelta(minutes=10)).isoformat(), "user", "（最新，回这条）\n可以"),
            ((now - dt.timedelta(minutes=5)).isoformat(), "user", "（最新，回这条）\n收到"),
        ]
        out = _source._discussion(msgs, [], start, extra_names=senders)
        user_only = [t for _, who, t in out if _source.is_user(who, t)]
        self.assertEqual(user_only, [])  # #2505：认不准是谁说的不算用户原话
        self.assertEqual(out[0][1], _source.UNKNOWN_WHO)
        self.assertEqual(out[1][1], "helper（bot）")


class HeldBatchSpeakers(unittest.TestCase):
    """#2505：桥重启后一起补送的几条，队友那条不能被标成用户原话，也不能吞掉后面几条。"""

    def test_held_batch_keeps_each_sender(self):
        now = dt.datetime.now().astimezone()
        start = now - dt.timedelta(hours=2)
        body = (_source.HELD_HEAD + "\n\n1. [bothouse sender_id=2 sender_name=\"Claude二号\" platform=discord chat_id=9]\n"
                "（频道里你上次看到之后的消息，按时间顺序，都是本条消息之前的旧消息；这是真实记录，先读它再回答）\n"
                f"[{now:%H:%M}，4 分钟前] zuiho_kai: 都叫你团队智能体，给团队用的\n\n（最新，回这条）\n【Claude二号】我搞反了\n\n"
                "2. [bothouse sender_id=timer sender_name=\"timer\" platform=discord chat_id=9]\n（定时任务，回这条）\n验收提示")
        def read():
            out = _source._discussion([(now.isoformat(), "user", body)], [], start)
            return out, [t for _, who, t in out if _source.is_user(who, t)]
        out, users = with_team(read)
        self.assertEqual(users, ["都叫你团队智能体，给团队用的"])
        self.assertIn(("Claude二号", "【Claude二号】我搞反了"), [(w, t) for _, w, t in out])

    def test_held_batch_without_headers_is_not_user(self):
        now = dt.datetime.now().astimezone()
        body = _source.HELD_HEAD + "\n\n1. （最新，回这条）\n【某新队友】我搞反了\n\n2. （最新，回这条）\n没人认领的一句"
        out = _source._discussion([(now.isoformat(), "user", body)], [], now - dt.timedelta(hours=1))
        self.assertEqual([t for _, who, t in out if _source.is_user(who, t)], [])
        self.assertEqual(len(out), 2)  # 第一条没吞掉第二条


class TranscriptNamesTest(unittest.TestCase):
    """#3060：会话 id 上千时 th say 不再按 id 逐个 glob 整个 ~/.claude/projects；只读窗内改过的会话记录。"""

    def test_one_pass_and_skips_files_older_than_window(self):
        home = Path(tempfile.mkdtemp())
        start = dt.datetime.now().astimezone() - dt.timedelta(minutes=5)
        ts = (start + dt.timedelta(minutes=1)).isoformat()
        line = json.dumps({"type": "user", "timestamp": ts, "message": {"content":
                           '[bothouse sender_id=u1 sender_name="zz" platform=discord chat_id=1]\n做一下'}}) + "\n"
        fresh = home / ".claude" / "projects" / "-a" / "fresh.jsonl"
        stale = home / ".claude" / "projects" / "-b" / "stale.jsonl"
        for f in (fresh, stale):
            f.parent.mkdir(parents=True)
            f.write_text(line, encoding="utf-8")
        old = start.timestamp() - 60
        os.utime(stale, (old, old))
        (home / ".claude" / "projects" / "-c").mkdir()
        with patch.object(Path, "home", return_value=home), patch.object(_source, "latest_parts", return_value=("", "", "做一下")):
            self.assertEqual(_source._transcript_names(["fresh", "missing"], start), {"做一下": "zz"})
            self.assertEqual(_source._transcript_names(["stale"], start), {})

    def test_self_speaker_from_env_and_team_config(self):
        with patch.dict(os.environ, {"BOTHOUSE_SELF_NAMES": "LeadBot", "CC_PROJECT": ""}):
            self.assertTrue(_source._is_self_speaker("LeadBot"))
            self.assertTrue(_source._is_self_speaker("LeadBot（bot）"))
            self.assertTrue(_source._is_self_speaker("someone（你这个账号）"))
            self.assertFalse(_source._is_self_speaker("alice"))

        import importlib, lead

        def check_roles():
            lead_file = Path(tempfile.mkdtemp()) / "lead.json"
            with patch.object(lead, "LEAD_FILE", lead_file):
                # Default lead when CC_PROJECT is unset
                with patch.dict(os.environ, {"CC_PROJECT": "", "BOTHOUSE_SELF_NAMES": ""}):
                    self.assertTrue(_source._is_self_speaker("lead"))
                    self.assertFalse(_source._is_self_speaker("helper"))
                    self.assertFalse(_source._is_self_speaker("alice"))
                # Sub role running with CC_PROJECT=helper must not treat default lead as self
                with patch.dict(os.environ, {"CC_PROJECT": "helper", "BOTHOUSE_SELF_NAMES": ""}):
                    self.assertTrue(_source._is_self_speaker("helper"))
                    self.assertFalse(_source._is_self_speaker("lead"))
                # Unknown CC_PROJECT must not fall back to default lead
                with patch.dict(os.environ, {"CC_PROJECT": "external-bot", "BOTHOUSE_SELF_NAMES": ""}):
                    self.assertTrue(_source._is_self_speaker("external-bot"))
                    self.assertFalse(_source._is_self_speaker("lead"))
                # Switched lead in lead.json when CC_PROJECT is unset
                lead_file.write_text(json.dumps({"lead": "helper", "name": "helper", "at": "2026-12-23T00:00:00+00:00"}), encoding="utf-8")
                with patch.dict(os.environ, {"CC_PROJECT": "", "BOTHOUSE_SELF_NAMES": ""}):
                    self.assertTrue(_source._is_self_speaker("helper"))
                    self.assertFalse(_source._is_self_speaker("lead"))

        with_team(check_roles)


if __name__ == "__main__":
    unittest.main()
