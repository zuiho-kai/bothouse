"""交工作区只给原话，主角色写的只作参考（用户 11-21「你不要指定说做什么，把我们原文给他，让他自己判断」；
11-24 批的四处：硬拦去掉、开工提示、交回模板按原话逐条、后续纠正只追加新原话）。"""
import datetime as dt, json, os, subprocess, sys, tempfile, time, unittest
from importlib.machinery import SourceFileLoader
from importlib.util import module_from_spec, spec_from_loader
from pathlib import Path
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
_loader = SourceFileLoader("ws_handoff", str(HERE / "ws-handoff"))
wsh = module_from_spec(spec_from_loader("ws_handoff", _loader))
_loader.exec_module(wsh)
_source = wsh._source

LEAD_NOTES = ("# 交接\n\n## 总目标\n把页面改好\n\n## 用户原话\n- 11-24 13:09「把首页那句话改掉」\n\n"
              "## 范围\n- 改：首页标题\n- 不改：无\n\n### 细项\n```\n## 围栏里的不是标题\n```\n")
DUMP = ("# 聊天频道 discord:42 讨论原文\n# 说明\n\n### 11-24 13:09 zuiho\n把首页那句话改掉\n\n"
        "### 11-24 13:10 主角色（程序只留了她问用户的问句）\n是改标题吗？\n（她这条其余是提议和说明，程序没放进来）\n\n"
        "### 11-24 13:12 zuiho\n" + "长" * 80 + "\n\n")


class RawHandoffTest(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp())
        self.notes = self.tmp / "h.md"

    def write(self, text, dump=None):
        self.notes.write_text(text, encoding="utf-8")
        if dump is not None:
            Path(_source.dump_path(str(self.notes))).write_text(dump, encoding="utf-8")
        return str(self.notes)

    def test_only_user_words_passes(self):  # 主角色不写总目标、范围、对象核对也能交
        with patch.object(wsh._handoff_rules, "ds_lead", return_value=False):
            self.assertIsNone(wsh.check_notes("# 交接\n\n## 用户原话\n- 11-24「把首页那句话换一下」\n", "首页那句话换一下"))
        self.assertFalse(hasattr(wsh, "object_gate"))

    def test_fold_moves_lead_sections_under_reference(self):
        path = self.write(LEAD_NOTES + f"\n## {wsh.SOURCE}\n- 聊天频道：discord:42\n\n## 交回骨架\n```\n[report]\n```\n")
        self.assertTrue(wsh.fold_lead_notes(path))
        text = self.notes.read_text(encoding="utf-8")
        ref = text.index(f"## {_source.LEAD_SAYS}")
        self.assertLess(text.index("## 用户原话"), text.index(f"## {wsh.SOURCE}"))
        self.assertLess(text.index(f"## {wsh.SOURCE}"), ref)
        self.assertLess(ref, text.index("### 总目标"))
        self.assertLess(ref, text.index("### 主角色写的范围"))
        self.assertLess(text.index("### 主角色写的范围"), text.index("## 交回骨架"))
        self.assertIn("#### 细项", text)
        self.assertIn("\n## 围栏里的不是标题\n", text)  # 围栏里的照原样
        heads = [ln.lstrip("#").strip() for ln in text.replace("## 围栏里的不是标题", "").splitlines() if ln.startswith("#")]
        self.assertFalse([h for h in heads if h.startswith("范围")])  # 桥不再按主角色拆的范围出骨架
        self.assertNotIn("\n## 总目标", text)
        self.assertIn("- 改：首页标题", text)  # 内容一字不少
        self.assertFalse(wsh.fold_lead_notes(path))  # 重复跑不变
        self.assertEqual(text, self.notes.read_text(encoding="utf-8"))

    def test_fold_keeps_plain_handoff(self):
        path = self.write("# 交接\n\n## 用户原话\n- x\n")
        self.assertFalse(wsh.fold_lead_notes(path))
        self.assertNotIn(_source.LEAD_SAYS, self.notes.read_text(encoding="utf-8"))
        self.assertFalse(wsh.fold_lead_notes(str(self.tmp / "missing.md")))

    def test_fold_appends_to_existing_reference(self):
        path = self.write(f"## 用户原话\n- x\n\n## {_source.LEAD_SAYS}\n我先说一句\n\n## 做法\n先改 A\n")
        self.assertTrue(wsh.fold_lead_notes(path))
        text = self.notes.read_text(encoding="utf-8")
        self.assertEqual(text.count(f"## {_source.LEAD_SAYS}"), 1)
        self.assertLess(text.index("我先说一句"), text.index("### 做法"))
        self.assertNotIn(wsh.FOLD_NOTE, text)

    def kickoff(self, path, **kw):
        with patch.object(wsh, "kickoff_existing", return_value=None), patch.object(wsh, "kickoff_maps", return_value=""), \
                patch.object(wsh, "cc_bin", return_value="bothouse"), patch.object(wsh._team, "project", return_value="proj"):
            cmd = wsh.timer_cmd("discord:9", path, "改首页", 7, **kw)
        return cmd[cmd.index("--prompt") + 1]

    def test_kickoff_follows_user_words(self):
        path = self.write(LEAD_NOTES, DUMP)
        prompt = self.kickoff(path, chat="discord:42")
        self.assertTrue(prompt.startswith("你是工作区频道里的主角色，从主频道接手一整块大活：改首页（任务板 #7）。"))
        self.assertIn("照用户原话做，范围你从原话和现场自己定", prompt)
        self.assertNotIn("只做交接里写成", prompt)
        self.assertIn("我理解做完是这样", prompt)
        self.assertIn("--kickoff - <<", prompt)  # #2167 开工复述走 ws-up --kickoff，对过原话再发
        self.assertIn("原话里的词指什么", prompt)
        self.assertLess(prompt.index("【讨论原文"), prompt.index("工作区开工："))  # 讨论原文紧跟首句
        self.assertIn("主角色的话只留了她问用户的问句，她的提议没放进来】", prompt)
        self.assertIn("是改标题吗？", prompt)
        self.assertIn("原话没说定、要你自己选的做法（选哪个工具、哪种方案、走哪条路）不写成做完，单列成拿不准的选项并标推荐", prompt)
        # #2196 专家四问：四件都在，第一件多出来的进「我加的」或 --ask
        for q in ("这行顶尖专家会做而用户没开口要的事", "从哪份一手原件入手", "用什么方法和工具", "拿什么客观证据证明结果对"):
            self.assertIn(q, prompt)
        self.assertIn("第一件多出来的事不自己做，写进交回「我加的」或用 --ask 提", prompt)

    def test_resume_kickoff_has_no_understanding_line(self):
        path = self.write(LEAD_NOTES, DUMP)
        said = _source.relay_text([("11-24 15:00", "zuiho", "标题别动，改副标题")], "用户说改副标题")
        prompt = self.kickoff(path, answer=said, chat="discord:42")
        self.assertNotIn("我理解做完是这样", prompt)
        self.assertNotIn("答复：", prompt)
        self.assertLess(prompt.index("「标题别动，改副标题」"), prompt.index(f"{_source.LEAD_SAYS}：用户说改副标题"))
        self.assertNotIn("我理解做完是这样", self.kickoff(path))  # 不知道聊天频道也不发

    def test_skeleton_lists_each_user_sentence(self):
        long_quote = "长" * 80
        notes = LEAD_NOTES.replace("- 11-24 13:09「把首页那句话改掉」", f"- 11-24 13:09「把首页那句话改掉」\n- 11-24 13:12「{long_quote}」")
        path = self.write(notes, DUMP)
        done = subprocess.CompletedProcess([], 0, "[report] #7 背景：（待填）\n细节：\n入口自验：（待填）\n", "")
        with patch.object(wsh, "cc_bin", return_value="bothouse"), patch.object(wsh.subprocess, "run", return_value=done):
            self.assertTrue(wsh.append_skeleton(path, 7))
        text = self.notes.read_text(encoding="utf-8")
        sk = text[text.index("## 交回骨架"):]
        self.assertIn("用户原话逐条：", sk)
        self.assertIn("- 「11-24 13:09「把首页那句话改掉」」—— （待填", sk)
        self.assertEqual(sk.count("把首页那句话改掉"), 1)  # 交接里引的同一句不重复列
        self.assertIn(f"- 「11-24 13:12「{long_quote}」」—— （待填", sk)  # 长句原话全文照列，不截断
        self.assertNotIn("是改标题吗", sk)  # 主角色的问句不进逐条
        self.assertNotIn("每条「改」都要逐条写到", sk)

    def test_skeleton_excludes_other_tasks_and_bot_messages_in_dump(self):
        dump = (DUMP
                + "### 11-24 13:13 alice\n另一个无关任务的消息\n\n"
                + "### 11-24 13:14 用户\n【helper-bot】【接】已转入处理\n\n")
        path = self.write(LEAD_NOTES, dump)
        done = subprocess.CompletedProcess([], 0, "[report] #7 背景：（待填）\n细节：\n入口自验：（待填）\n", "")
        with patch.object(wsh, "cc_bin", return_value="bothouse"), patch.object(wsh.subprocess, "run", return_value=done):
            self.assertTrue(wsh.append_skeleton(path, 7))
        sk = self.notes.read_text(encoding="utf-8").split("## 交回骨架", 1)[1]
        self.assertIn("把首页那句话改掉", sk)
        self.assertNotIn("长" * 80, sk)
        self.assertNotIn("另一个无关任务的消息", sk)
        self.assertNotIn("已转入处理", sk)

    def test_auto_handoff_skeleton_keeps_selected_words_and_filters_bots(self):
        auto = self.tmp / f"{_source._AUTO_HANDOFF}1124-131500.md"
        auto.write_text("# 一句话活\n\n## 用户原话\nalice（11-24 13:09，原样）：\n把首页那句话改掉\n", encoding="utf-8")
        dump = DUMP + "### 11-24 13:14 用户\n【helper-bot】【接】已转入处理\n\n### 11-24 13:15 用户\n@helper-bot(你)\n\n"
        Path(_source.dump_path(str(auto))).write_text(dump, encoding="utf-8")
        rows = "\n".join(wsh.word_rows(str(auto)))
        self.assertIn("把首页那句话改掉", rows)
        self.assertNotIn("长" * 80, rows)
        self.assertNotIn("已转入处理", rows)
        self.assertNotIn("@helper-bot(你)", rows)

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
            {"role": "user", "content": "（最新，回这条）\n标题别动", "timestamp": (now - dt.timedelta(minutes=2)).isoformat()},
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
        self.assertIn(("", "x"), _source.user_words(path))
        self.assertIn("标题别动", [t for _, t in _source.user_words(path)])

    def _with_team(self, fn):
        import importlib, lead
        team = self.tmp / "gate-team.json"
        team.write_text(json.dumps({
            "lead": {"name": "lead", "id": "1"},
            "subs": {"helper": {"name": "helper", "id": "2"}, "reviewer": {"name": "reviewer", "id": "3"}},
        }, ensure_ascii=False), encoding="utf-8")
        old = os.environ.get("GATE_TEAM")
        os.environ["GATE_TEAM"] = str(team)
        wsh._team._TEAM = None
        try:
            return fn()
        finally:
            wsh._team._TEAM = None
            importlib.reload(lead)
            if old is None:
                os.environ.pop("GATE_TEAM", None)
            else:
                os.environ["GATE_TEAM"] = old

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
        self._with_team(check)

    def test_handoff_quotes_exclude_teammate_attribution(self):
        def check():
            notes = (
                "# 修复任务\n\n"
                "## 用户原话\n"
                "- alice（2026-12-01 01:55–01:56）：「第一句需求」「第二句追问」\n"
                "- 队友定位与派修请求（reviewer 2026-12-01 01:57）：「4. 仅对照本活」「请派修」\n"
                "- 非作者审稿意见（reviewer 2026-12-01 02:23，审查 PR）：\n"
                "  - 「必改 1. 排除队友」\n"
                "  - 「必改 2. 补测试」\n"
                "- helper（bot）：「已接手处理」\n"
                "- alice（回复 reviewer 01:58）：「就按这个改」\n"
            )
            path = self.write(notes, DUMP)
            rows = "\n".join(wsh.word_rows(path))
            self.assertIn("第一句需求", rows)
            self.assertIn("就按这个改", rows)
            self.assertNotIn("队友定位与派修请求", rows)
            self.assertNotIn("仅对照本活", rows)
            self.assertNotIn("必改 1", rows)
            self.assertNotIn("已接手处理", rows)

            # 手写交接只有队友条目时，不回退到全频道讨论原文
            only_teammate = "# 交接\n\n## 用户原话\n- reviewer（12-01 01:57）：「只留队友的话」\n"
            path2 = self.write(only_teammate, DUMP)
            self.assertEqual(_source.user_words(path2, include_appended=False), [])
        self._with_team(check)

    def test_handoff_quotes_keep_user_with_lead_or_bot_in_context(self):
        def check():
            notes = (
                "# 修复任务\n\n"
                "## 用户原话\n"
                "- 21:16 alice（回复主角色确认下一步）：「照常测试」\n"
                "- 2026-11-25 22:34（回复主角色关于方案的确认）：「按优先方案执行」\n"
                "- 2026-11-05 01:0x 用户对helper（时任主角色）：「优先修主流程」\n"
                "- 更早 2026-11-05 01:00 用户对 reviewer：「把成员接进列表」\n"
                "- 在主角色补充说明后，用户明确要求：「从根因修」\n"
                "- alice（11-23 上午，主角色转述）：偶发空输出问题\n"
                "- alice（11-23 06:05 报的，主角色转述）：认领时报错\n"
                "- alice（回复 helper（bot））：「继续处理」\n"
                "- reviewer转达频道真人：「按新版流程走」\n"
                "- [2026-12-01 01:57 alice（回复主角色）] 「确认继续」\n"
                "- helper（bot）：「已接手」\n"
                "- stranger（bot）：「系统通知」\n"
                "- 主角色（reviewer）转述确认：「先保留旧版」\n"
                "- 本轮主角色 reviewer 明确派活：「按新方案重做」\n"
                "- alice（主角色）：「按角色说明处理」\n"
                "- [2026-12-01 01:57 reviewer（bot）] 「非用户消息」\n"
            )
            path = self.write(notes, DUMP)
            rows = "\n".join(wsh.word_rows(path))
            for expected in (
                "照常测试",
                "按优先方案执行",
                "优先修主流程",
                "把成员接进列表",
                "从根因修",
                "偶发空输出问题",
                "认领时报错",
                "继续处理",
                "按新版流程走",
                "确认继续",
            ):
                self.assertIn(expected, rows)
            for excluded in (
                "已接手",
                "系统通知",
                "先保留旧版",
                "按新方案重做",
                "按角色说明处理",
                "非用户消息",
            ):
                self.assertNotIn(excluded, rows)
        self._with_team(check)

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
        with patch.object(wsh._team, "api_socket") as sock, \
                patch.object(wsh._team, "channel_history", return_value=history):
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


if __name__ == "__main__":
    unittest.main()


class HeldBatchSpeakers(unittest.TestCase):
    """#2505：桥重启后一起补送的几条，队友那条不能被标成用户原话，也不能吞掉后面几条。"""

    def test_held_batch_keeps_each_sender(self):
        now = dt.datetime.now().astimezone()
        start = now - dt.timedelta(hours=2)
        body = (_source.HELD_HEAD + "\n\n1. [bothouse sender_id=2 sender_name=\"Claude二号\" platform=discord chat_id=9]\n"
                "（频道里你上次看到之后的消息，按时间顺序，都是本条消息之前的旧消息；这是真实记录，先读它再回答）\n"
                f"[{now:%H:%M}，4 分钟前] zuiho_kai: 都叫你团队智能体，给团队用的\n\n（最新，回这条）\n【Claude二号】我搞反了\n\n"
                "2. [bothouse sender_id=timer sender_name=\"timer\" platform=discord chat_id=9]\n（定时任务，回这条）\n验收提示")
        out = _source._discussion([(now.isoformat(), "user", body)], [], start)
        users = [t for _, who, t in out if _source.is_user(who, t)]
        self.assertEqual(users, ["都叫你团队智能体，给团队用的"])
        self.assertIn(("Claude二号", "【Claude二号】我搞反了"), [(w, t) for _, w, t in out])

    def test_held_batch_without_headers_is_not_user(self):
        now = dt.datetime.now().astimezone()
        body = _source.HELD_HEAD + "\n\n1. （最新，回这条）\n【某新队友】我搞反了\n\n2. （最新，回这条）\n没人认领的一句"
        out = _source._discussion([(now.isoformat(), "user", body)], [], now - dt.timedelta(hours=1))
        self.assertEqual([t for _, who, t in out if _source.is_user(who, t)], [])
        self.assertEqual(len(out), 2)  # 第一条没吞掉第二条
