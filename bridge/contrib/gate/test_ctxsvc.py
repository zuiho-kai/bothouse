"""ctxsvc 查询清洗、推页格式、wiki 路径可配的测试，不加载模型：python3 -I contrib/gate/test_ctxsvc.py"""
import re
import json, sqlite3, sys, tempfile, unittest
from pathlib import Path, PureWindowsPath
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))
import ctxsvc

def types_ns(**k):
    import types
    return types.SimpleNamespace(**k)


REPLY = "[replying to 主管: 没卡死，一直在干活]\n正在读 engine.go\n\n你给他插入一下啊"


def make_wiki(d, encoding="utf-8"):
    p = Path(d) / "infra"
    p.mkdir()
    (p / "README.md").write_text("x", encoding="utf-8")
    (p / "vps.md").write_text("---\nname: vps\ndescription: VPS 一览\n---\n# T\n- 代理端口 7890\n", encoding=encoding)
    (Path(d) / "data").mkdir()   # 没有 README.md 的目录不算 wiki 页
    (Path(d) / "data" / "x.md").write_text("- 代理端口 7890 也在这里\n", encoding="utf-8")


def vps_page(d):
    """make_wiki 里 vps.md 那页推出来的样子：desc 照旧，另带 head/sep/rows，rows 的 id 是行尾编号（ctxsvc.only_new 按它去重），rk 是判相关后名单里的名次（#3046 _cap_pages 按它取名額）。"""
    row = "6: 代理端口 7890" + ctxsvc.exp_tag("infra/vps.md", "- 代理端口 7890")
    return {"path": (d / "infra/vps.md").as_posix(), "desc": "VPS 一览 | " + row,
            "head": "VPS 一览", "sep": " | ", "rows": [{"id": "#9fbdf5b7eb", "text": row, "group": "", "rk": 0}]}


class T(unittest.TestCase):
    def test_scoped_profile_keeps_shared_snapshot(self):
        req = dict(key='test:shared', bot='one', epoch='conversation', delivery='delta')
        def push(sender):
            req['sender'] = sender
            items = [{'path': '【任务板 123456】', 'desc': 'shared'}]
            if sender:
                items.append({'path': f'【懂你 {sender} abc123】', 'desc': sender})
            return [item['desc'] for item in ctxsvc.only_new({'wiki': items}, req)['wiki']]
        with patch.object(ctxsvc, '_pushed', __import__('collections').OrderedDict()):
            self.assertCountEqual(push('alice'), ['shared', 'alice'])
            self.assertEqual(push('alice'), [])
            self.assertEqual(push('bob'), ['bob'])
            self.assertEqual(push('alice'), ['alice'])
            self.assertIn('不沿用', push('')[0])
            req['epoch'] = 'restored'
            self.assertCountEqual(push('bob'), ['shared', 'bob'])

    def test_confirmed_snapshot_reversion_removal_and_recovery(self):
        req = dict(key='test:delta', bot='one', epoch='first', delivery='full')
        def push(text):
            items = [{'path': '【任务板 123456】', 'desc': text}] if text else []
            return [item['desc'] for item in ctxsvc.only_new({'wiki': items}, req)['wiki']]
        with patch.object(ctxsvc, '_pushed', __import__('collections').OrderedDict()):
            self.assertEqual(push('A'), ['A'])
            req['delivery'] = 'delta'
            self.assertEqual(push('A'), [])
            self.assertEqual(push('B'), ['B'])
            self.assertEqual(push('A'), ['A'])
            self.assertIn('请勿沿用', push('')[0])
            self.assertEqual(push('A'), ['A'])
            req['bot'] = 'two'
            self.assertEqual(push('A'), ['A'])
            ctxsvc._pushed.clear()
            self.assertEqual(push('A'), ['A'])

    def setUp(self):
        self.old = ctxsvc.WIKI
        # Windows temp directories may be inside the real home; keep path assertions independent.
        home = tempfile.TemporaryDirectory()
        self.addCleanup(home.cleanup)
        home_patch = patch.object(Path, "home", return_value=Path(home.name))
        home_patch.start()
        self.addCleanup(home_patch.stop)
        # 这里只测 wiki 页；任务板注入在 test_board.py，置空免得读到本机默认 BOARD_DIR 的板子
        self.old_board, ctxsvc.board = ctxsvc.board, None
        # 推送记录写进临时目录；没装 memvote 时不附投票提示（投票和画像、经验的推送在下面单独测）
        exp = tempfile.TemporaryDirectory()
        self.addCleanup(exp.cleanup)
        for k, v in (("EXP", Path(exp.name)), ("MEMVOTE", Path(exp.name) / "none.py"), ("PROFILE", "")):
            p = patch.object(ctxsvc, k, v)
            p.start()
            self.addCleanup(p.stop)
        if ctxsvc.lead:  # 这里只测 wiki 页；主角色工作手册的注入在 test_lead_playbook.py
            self.old_pb, ctxsvc.lead.PLAYBOOK = ctxsvc.lead.PLAYBOOK, None

    def tearDown(self):
        ctxsvc.WIKI, ctxsvc._idx = self.old, {}
        ctxsvc.BOTS, ctxsvc._bots_src = None, None
        ctxsvc.board = self.old_board
        if ctxsvc.lead:
            ctxsvc.lead.PLAYBOOK = self.old_pb

    def test_query_reply_uses_own_words(self):
        # 自己的话够长：引用块不参与检索，语气词去掉；短回复（「对」「继续」）仍带引用当上下文
        own = REPLY.strip()[REPLY.strip().rfind("]\n") + 2:].strip()
        want = ctxsvc.denoise(own)
        self.assertEqual(ctxsvc.query(REPLY), want)
        self.assertEqual(ctxsvc.query("（队友状态，系统自动附上，不用回应）\n- 写手：在忙\n\n" + REPLY), want)
        self.assertNotIn("[replying to", want)
        short = "[replying to 主管: 没卡死，一直在干活]\n继续"
        self.assertEqual(ctxsvc.query(short), short)

    def test_query_drops_swear_words(self):
        self.assertEqual(ctxsvc.query("推送的一坨屎").strip(), "推送的")
        self.assertEqual(ctxsvc.query("操作步骤"), "操作步骤")  # 单字「操」不删
        self.assertEqual(ctxsvc.query("傻逼"), "傻逼")  # 整句只有骂词：原样搜

    def test_evidence_lines_not_items(self):
        self.assertFalse(ctxsvc.is_item("  - 10-31 17:46 #频道「你重新自查一下，还有什么问题」"))
        self.assertFalse(ctxsvc.is_item("    - 11-09 8f75cea9「你就说三条，然后具体描述呢」"))
        self.assertTrue(ctxsvc.is_item("- 10-31 用户定：整套自查一次修完、一起汇报"))
        self.assertTrue(ctxsvc.is_item("  - 实现在 score_night.py，备份 bak-1107"))

    def test_kickoff_query_inline_handoff(self):
        # #1902：任务文件全文附在提示末尾的开工轮也按活本身搜，不拿整段提示当查询
        with tempfile.TemporaryDirectory() as d:
            f = Path(d) / "handoff-x.md"
            f.write_text("# 交接：画像排序\n\n## 用户原话\n- 都做吧\n\n## 总目标\n按纠正次数排\n\n## 范围\n- 改：别的\n", encoding="utf-8")
            text = f"做 画像排序（任务板 #1）。任务文件全文在下面（{f}）。\n" + "工作区规矩 " * 200
            q = ctxsvc.kickoff_query(text)
            self.assertIsNotNone(q)
            self.assertIn("按纠正次数排", q)
            self.assertNotIn("工作区规矩", q)

    def test_bridge_messages_not_user(self):
        for t in ("现在是整点，想想爸爸", "接着做 #1474 注入对照", "橘 额度冷却，现在由你接手：#1", "你把活标成完成了"):
            self.assertFalse(ctxsvc.exp_is_user(t), t)
        self.assertTrue(ctxsvc.exp_is_user("接着做这个吧"))

    def test_query_drops_blocks(self):
        t = ("（队友状态，系统自动附上，不用回应）\n- 写手：在忙\n\n"
             "（可能相关的 wiki 页，需要时去读）\n- ~/wiki/infra/vps.md — VPS\n\n"
             "统计怎么空了")
        self.assertEqual(ctxsvc.query(t), "统计怎么空了")
        t = "（频道里你上次看到之后的消息）\n写手：代理挂了\n\n（最新，回这条）\n看看 gate"
        self.assertEqual(ctxsvc.query(t), "看看 gate")

    def test_match_wiki_format(self):
        with tempfile.TemporaryDirectory() as d:
            make_wiki(d)
            ctxsvc.WIKI, ctxsvc._idx = Path(d), {}
            got = ctxsvc.context({"key": "discord:1", "text": "代理端口多少"})
            self.assertEqual(got, {"wiki": [vps_page(Path(d))]})

    def test_slow_search_drops_only_itself(self):
        # #2255：12-02 按话搜 wiki 那块拖过桥等的 2 秒，桥整包丢掉，方案清单也没送到。现在搜索超时只丢它自己
        import time, types
        with tempfile.TemporaryDirectory() as d:
            make_wiki(d)
            ctxsvc.WIKI, ctxsvc._idx = Path(d), {}
            item = {"path": "【手里现成的（提方案前）】", "desc": "x"}

            def slow(*a, **k):
                time.sleep(1)
                return []
            with patch.object(ctxsvc, "CONTEXT_BUDGET", 0.3), patch.object(ctxsvc, "match_wiki", slow), \
                    patch.object(ctxsvc, "proposal_items", lambda *a: [item]):
                t = time.time()
                got = ctxsvc.context({"key": "discord:1", "text": "代理端口多少"})
                took = time.time() - t
            self.assertEqual(got, {"wiki": [item]}, "方案清单照推，搜索那块这轮不推")
            self.assertLess(took, 0.6, "不等慢的那块")
            rec = json.loads((ctxsvc.EXP / "push.jsonl").read_text(encoding="utf-8").splitlines()[-1])
            self.assertEqual(rec["blk"]["wiki"], "drop", "日志记下是哪块超时")

    def test_proposal_listing_for_sub_too(self):
        # #2255 根因：只给 lead.json 记的主角色附「手里现成的」，主角色换成鲸鱼娘后橘出方案一直收不到。现在谁回话都附
        fake = types_ns(proposal_listing=lambda q, **_: ["【手里现成的（提方案前）】", "- 论坛打叉下沉"])
        lead = types_ns(member=lambda b: b, current=lambda: "jingyu")
        with patch.object(ctxsvc, "EXISTING", fake), patch.object(ctxsvc, "lead", lead), \
                patch.object(ctxsvc, "exp_is_user", lambda t: True), patch.object(ctxsvc, "ws_task", lambda k: None):
            got = ctxsvc.proposal_items("给个方案", "maomao", "discord:1")
        self.assertEqual(len(got), 1)
        self.assertIn("论坛打叉下沉", got[0]["desc"])

    def test_utf8_wiki_with_cp936_default(self):
        read_text = Path.read_text

        def cp936_read_text(path, encoding=None, errors=None, **kwargs):
            return read_text(path, encoding=encoding or "cp936", errors=errors, **kwargs)

        with tempfile.TemporaryDirectory() as d:
            make_wiki(d)
            ctxsvc.WIKI, ctxsvc._idx = Path(d), {}
            # Emulate the default before pathlib resolves it; works on Python 3.9 and in UTF-8 mode.
            with patch.object(Path, "read_text", cp936_read_text):
                got = ctxsvc.match_wiki("代理端口多少")
            self.assertEqual(got, [vps_page(Path(d))])

    def test_utf8_bom_preserves_description(self):
        with tempfile.TemporaryDirectory() as d:
            make_wiki(d, encoding="utf-8-sig")
            ctxsvc.WIKI, ctxsvc._idx = Path(d), {}
            got = ctxsvc.match_wiki("代理端口多少")
            self.assertEqual(got, [vps_page(Path(d))])

    def test_no_topic_opening_keeps_push_for_next_turn(self):
        for t in ("go", "预计还要多久", "你觉得下一步做啥", "什么进度"):
            self.assertTrue(ctxsvc.no_topic(t), t)
        for t in ("代理端口多少", "减法那些搞完了吗", "看板"):
            self.assertFalse(ctxsvc.no_topic(t), t)
        with tempfile.TemporaryDirectory() as d:
            make_wiki(d)
            ctxsvc.WIKI, ctxsvc._idx = Path(d), {}
            req = {"key": "discord:notopic", "bot": "a", "sender": "u", "text": "预计还要多久", "epoch": "n1"}
            ctxsvc.context(req)
            self.assertIn(vps_page(Path(d)), ctxsvc.context(dict(req, text="代理端口多少"))["wiki"], "没话题那句不占开场推送")

    def test_continued_context_pushes_only_on_a_topic(self):
        with tempfile.TemporaryDirectory() as d:
            make_wiki(d)
            ctxsvc.WIKI, ctxsvc._idx = Path(d), {}
            req = {"key": "discord:cont", "bot": "a", "sender": "u", "text": "代理端口多少", "epoch": "c0"}
            ctxsvc.context(req)
            req.update(epoch="c1", continued="1")
            for text, sender in (("[replying to A: 代理端口 7890]\n什么进度", "u"), ("代理端口多少", "")):
                self.assertNotIn(vps_page(Path(d)), ctxsvc.context(dict(req, text=text, sender=sender))["wiki"], text)
            self.assertIn(vps_page(Path(d)), ctxsvc.context(req)["wiki"])

    def test_vague_opening_searches_recent_topic(self):
        with tempfile.TemporaryDirectory() as d:
            make_wiki(d)
            ctxsvc.WIKI, ctxsvc._idx = Path(d), {}
            req = {"key": "discord:recent", "bot": "a", "sender": "u", "text": "代理端口多少", "epoch": "r1"}
            ctxsvc.context(req)
            self.assertIn(vps_page(Path(d)), ctxsvc.context(dict(req, text="go", epoch="r2"))["wiki"])

    def test_said_before_brings_the_whole_sentence_this_one_continues(self):
        # #2514：上文接整句（和这句有共同实词的那句），不接碎词；回复别人的接引用；没有共同实词不接
        with tempfile.TemporaryDirectory() as d, tempfile.TemporaryDirectory() as e, patch.object(ctxsvc, "EXP", Path(e)):
            make_wiki(d)
            (Path(d) / "infra" / "ui.md").write_text("- 界面减法\n", encoding="utf-8")
            ctxsvc.WIKI, ctxsvc._idx = Path(d), {}
            said = ["设置页面做减法，砍掉重复内容", "代理端口要换一个"]
            (Path(e) / "push.jsonl").write_text("".join(json.dumps({"key": "k", "user": True, "q": q}) + "\n" for q in said), encoding="utf-8")
            self.assertEqual(ctxsvc.said_before("k", "<@1> 减法那些搞完了吗"), said[0])
            self.assertEqual(ctxsvc.said_before("other", "减法那些搞完了吗"), "")
            self.assertEqual(ctxsvc.said_before("k", "午饭吃面条"), "")
            self.assertEqual(ctxsvc.said_before("k", "[replying to A: 目录页附了两遍\n\n*m · ctx 8%*]\n为什么会有2遍，什么时候加的"), "目录页附了两遍")

    def test_old_rows_rank_after_newer_equally_relevant(self):
        hits = [("a.md", 1, "- 2020-01-01 端口 1"), ("a.md", 2, "- 端口 2")]
        with patch.object(ctxsvc, "CE_URL", "x"), patch.object(ctxsvc, "_cold", return_value=False), \
                patch.object(ctxsvc, "_ce_scores", return_value=[1.1, 1.0]):
            self.assertEqual([h[1] for h in ctxsvc.ce_sort("端口", hits, lambda h: h[2])], [2, 1])
            with patch.object(ctxsvc, "DATE_RANK", False):
                self.assertEqual([h[1] for h in ctxsvc.ce_sort("端口", hits, lambda h: h[2])], [1, 2])

    def test_restart_remembers_opening(self):
        with tempfile.TemporaryDirectory() as d, patch.object(ctxsvc, "EXP", Path(d)), \
                patch.object(ctxsvc, "_pushed", ctxsvc.collections.OrderedDict()), patch.object(ctxsvc, "_pushed_loaded", False):
            (Path(d) / "push.jsonl").write_text('{"key": "c", "bot": "a", "ep": "e1"}\n{"key": "c", "bot": "b", "ep": "e1", "wait": true}\n')
            self.assertFalse(ctxsvc.opening_turn({"key": "c", "bot": "a", "epoch": "e1"}))
            self.assertTrue(ctxsvc.opening_turn({"key": "c", "bot": "b", "epoch": "e1"}))
            self.assertTrue(ctxsvc.opening_turn({"key": "c", "bot": "a", "epoch": "e2"}))

    def test_task_wakeups_do_not_repush_same_rows(self):
        # 同一件活每次叫醒都是新会话（新 epoch），会话内去重从零开始，连着几轮推同一批；按「频道 + 任务号」窗口内不再推。用户消息轮不受影响
        with tempfile.TemporaryDirectory() as d:
            make_wiki(d)
            ctxsvc.WIKI, ctxsvc._idx = Path(d), {}
            wake = {"key": "discord:ws1", "bot": "", "text": "代理端口多少", "sender": "", "epoch": "w1"}
            with patch.object(ctxsvc, "exp_task", lambda k: {"id": 7}), \
                    patch.object(ctxsvc, "_pushed", ctxsvc.collections.OrderedDict()), patch.object(ctxsvc, "_pushed_loaded", True):
                self.assertEqual(ctxsvc.context(wake), {"wiki": [vps_page(Path(d))]}, "第一次叫醒照推")
                self.assertEqual(ctxsvc.context(dict(wake, epoch="w2")), {"wiki": []}, "新会话再叫醒：这件活推过的不再推")
                self.assertEqual(ctxsvc.context(dict(wake, key="discord:ws2", epoch="w3")), {"wiki": [vps_page(Path(d))]}, "别的频道另记")
                user = dict(wake, sender="u1", epoch="u1")
                self.assertEqual(ctxsvc.context(user), {"wiki": [vps_page(Path(d))]}, "用户消息轮不受影响")
                t = ctxsvc.time.time()
                with patch.object(ctxsvc.time, "time", lambda: t + ctxsvc.TASK_PUSH_WINDOW + 1):
                    self.assertEqual(ctxsvc.context(dict(wake, epoch="w4")), {"wiki": [vps_page(Path(d))]}, "过了窗口重推")

    def test_task_pushed_rows_remembered_after_restart(self):
        with tempfile.TemporaryDirectory() as d, patch.object(ctxsvc, "EXP", Path(d)), \
                patch.object(ctxsvc, "_pushed", ctxsvc.collections.OrderedDict()), patch.object(ctxsvc, "_pushed_loaded", False):
            now = ctxsvc.time.strftime("%Y-%m-%d %H:%M:%S")
            rec = {"t": now, "key": "c", "bot": "", "user": False, "task": 7, "ep": "e1", "refs": ["a.md:1#abc123", "b.md:2"]}
            (Path(d) / "push.jsonl").write_text(json.dumps(rec) + "\n")
            with ctxsvc._pushed_lock:
                ctxsvc._load_pushed()
            self.assertIn("#abc123", ctxsvc._pushed[("c", "", "task:7")])
            self.assertNotIn("#", "".join(k for k in ctxsvc._pushed[("c", "", "task:7")] if k != "#abc123"), "没指纹的 ref 不记")

    def test_search_steps_timed_into_blk(self):
        # 搜索块各步毫秒（召回 recall、向量 vec、精排 ce、相关判定 judge）记进 push.jsonl 的 blk，查哪步慢；只加记录
        with tempfile.TemporaryDirectory() as d:
            make_wiki(d)
            ctxsvc.WIKI, ctxsvc._idx = Path(d), {}
            with patch.object(ctxsvc, "BLOCK_LOG_MS", 0):
                ctxsvc.context({"key": "discord:blk", "bot": "a", "text": "代理端口多少", "epoch": "b1"})
            rec = json.loads((ctxsvc.EXP / "push.jsonl").read_text(encoding="utf-8").splitlines()[-1])
            self.assertIn("recall", rec["blk"])
            self.assertIn("judge", rec["blk"])

    def test_hits_only_on_opening_turn(self):
        # #2243 用户 12-02「先把它干掉，还是不推了」：按这轮话搜出的 wiki 命中只在会话开场那轮推，之后角色自己搜；
        # 换会话（新 epoch）再推一次；GATE_PUSH_EVERY_TURN=1 开回每轮推
        with tempfile.TemporaryDirectory() as d:
            make_wiki(d)
            ctxsvc.WIKI, ctxsvc._idx = Path(d), {}
            req = {"key": "discord:opening", "bot": "a", "text": "代理端口多少", "epoch": "o1"}
            self.assertEqual(ctxsvc.context(req), {"wiki": [vps_page(Path(d))]}, "开场那轮照推")
            with (Path(d) / "infra" / "vps.md").open("a", encoding="utf-8") as f:
                f.write("- 代理端口 7891 备用\n")
            ctxsvc._idx = {}
            self.assertEqual(ctxsvc.context(req), {"wiki": []}, "第二轮起不按这轮话推，新写的条也不推")
            self.assertTrue(ctxsvc.context(dict(req, epoch="o2"))["wiki"], "新会话开场再推一次")
            with patch.object(ctxsvc, "PUSH_EVERY_TURN", True):
                self.assertTrue(ctxsvc.context(req)["wiki"], "开回每轮推：新条照推")

    def _two_topic_wiki(self, d):
        make_wiki(d)
        (Path(d) / "ops").mkdir()
        (Path(d) / "ops" / "README.md").write_text("x", encoding="utf-8")
        (Path(d) / "ops" / "backup.md").write_text(
            "---\nname: backup\ndescription: 备份\n---\n# T\n- 数据库备份脚本每天凌晨三点跑\n- 备份文件保留七天\n", encoding="utf-8")
        ctxsvc.WIKI, ctxsvc._idx = Path(d), {}

    def _paths(self, out):
        return [Path(w["path"]).name for w in out["wiki"]]

    def test_scheduled_turns_do_not_search_but_keep_opening(self):
        # 12-08：桥 trigger 是 cron/timer/heartbeat 的轮不按话搜（没人说话、不是开工、频道没有活）；
        # 会话开场名额留给下一句有话的轮；工作区叫醒、没带 trigger 的旧调用方、频道有活的定时轮照旧搜
        cron = "【外出·接着】定时触发，不是用户消息。先看代理端口"
        with tempfile.TemporaryDirectory() as d:
            self._two_topic_wiki(d)
            base = {"key": "discord:sched", "bot": "", "sender": "", "text": cron}
            for trig in ("cron", "timer", "heartbeat"):
                self.assertEqual(self._paths(ctxsvc.context(dict(base, epoch="s-" + trig, trigger=trig))), [], trig)
            self.assertEqual(self._paths(ctxsvc.context(dict(base, epoch="s-ws", trigger="workspace"))), ["vps.md"], "工作区叫醒照旧搜")
            self.assertEqual(self._paths(ctxsvc.context(dict(base, epoch="s-old"))), ["vps.md"], "没带 trigger 照旧搜")
            with patch.object(ctxsvc, "exp_task", return_value={"id": 7}):
                self.assertEqual(self._paths(ctxsvc.context(dict(base, epoch="s-task", trigger="cron"))), ["vps.md"], "频道有活：照旧搜")
            with patch.object(ctxsvc, "PUSH_EVERY_TURN", True):
                self.assertEqual(self._paths(ctxsvc.context(dict(base, epoch="s-every", trigger="cron"))), ["vps.md"], "每轮推开着：照旧")
            # 定时轮之后同一会话里用户第一句有话的话：当开场，搜
            ctxsvc.context(dict(base, epoch="s-next", trigger="cron"))
            user = {"key": "discord:sched", "bot": "", "sender": "discord-1", "text": "代理端口多少", "epoch": "s-next"}
            self.assertEqual(self._paths(ctxsvc.context(user)), ["vps.md"])
            # 会话中途来的定时轮不影响后面：用户句不会因它再开一次场
            self.assertEqual(ctxsvc.context(dict(base, epoch="s-next", trigger="timer")), {"wiki": []})
            self.assertEqual(ctxsvc.context(dict(user, text="代理端口多少")), {"wiki": []})

    @patch.object(ctxsvc, "TOPIC_SHIFT_MIN", 4)  # 测试 wiki 只有几页，索引里的词少；线上取值的依据见 ctxsvc 注释
    def test_topic_shift_searches_again_same_session(self):
        # 12-08：同一会话里用户换了话题补搜一次；同话题、没话题、指着前文说、实词太少都不搜；补搜的行照常去重
        with tempfile.TemporaryDirectory() as d:
            self._two_topic_wiki(d)
            u = lambda text: {"key": "discord:shift", "bot": "a", "sender": "discord-1", "epoch": "t1", "text": text}
            self.assertEqual(self._paths(ctxsvc.context(u("代理端口 7890 怎么配置"))), ["vps.md"], "开场")
            self.assertEqual(ctxsvc.context(u("代理端口 7890 怎么配置")), {"wiki": []}, "同话题不搜")
            self.assertEqual(ctxsvc.context(u("go")), {"wiki": []}, "没话题不搜")
            self.assertEqual(ctxsvc.context(u("继续这个")), {"wiki": []}, "指着前文说不搜")
            self.assertEqual(ctxsvc.context(u("备份")), {"wiki": []}, "实词太少不搜")
            self.assertEqual(self._paths(ctxsvc.context(u("数据库备份脚本每天凌晨几点跑"))), ["backup.md"], "换话题：补搜")
            self.assertEqual(ctxsvc.context(u("数据库备份脚本每天凌晨几点跑")), {"wiki": []}, "补搜之后同话题不再搜")
            self.assertEqual(self._paths(ctxsvc.context(u("代理端口 7890 怎么配置"))), [], "换回旧话题：搜了，但推过的行不重推")
            self.assertEqual(self._paths(ctxsvc.context(dict(u("数据库备份脚本每天凌晨几点跑"), epoch="t2"))), ["backup.md"], "新会话照旧开场搜")

    @patch.object(ctxsvc, "TOPIC_SHIFT_MIN", 4)  # 测试 wiki 只有几页，索引里的词少；线上取值的依据见 ctxsvc 注释
    def test_topic_shift_unknown_last_topic_is_baseline(self):
        # gate 重启后不知道上次搜的什么：这句当基线、不搜；下一句才比
        with tempfile.TemporaryDirectory() as d, patch.object(ctxsvc, "EXP", Path(d)), \
                patch.object(ctxsvc, "_pushed", ctxsvc.collections.OrderedDict()), patch.object(ctxsvc, "_pushed_loaded", False):
            self._two_topic_wiki(d)
            (Path(d) / "push.jsonl").write_text('{"key": "c", "bot": "a", "ep": "e1"}\n')
            u = lambda text: {"key": "c", "bot": "a", "sender": "discord-1", "epoch": "e1", "text": text}
            self.assertEqual(ctxsvc.context(u("代理端口 7890 怎么配置")), {"wiki": []})
            self.assertEqual(self._paths(ctxsvc.context(u("数据库备份脚本每天凌晨几点跑"))), ["backup.md"])

    @patch.object(ctxsvc, "PUSH_EVERY_TURN", True)  # 测的是每轮推时的去重（GATE_PUSH_EVERY_TURN=1）
    def test_only_new_by_entry_id_and_epoch(self):
        # 去重只在 ctxsvc 按（key, bot, epoch）记条目编号（用户 11-03「按标题为粒度…出现过就不再推这个标题，除非开了新会话」）：
        # 同页的新条照推，推过的条同一代号不再推，换代号整页重推
        with tempfile.TemporaryDirectory() as d:
            make_wiki(d)
            ctxsvc.WIKI, ctxsvc._idx = Path(d), {}
            req = {"key": "discord:only-new", "bot": "a", "text": "代理端口多少", "epoch": "e1"}
            first = vps_page(Path(d))
            self.assertEqual(ctxsvc.context(req), {"wiki": [first]})
            with (Path(d) / "infra" / "vps.md").open("a", encoding="utf-8") as f:
                f.write("- 代理端口 7891 备用\n")
            ctxsvc._idx = {}
            row = "7: 代理端口 7891 备用" + ctxsvc.exp_tag("infra/vps.md", "- 代理端口 7891 备用")
            new = {"id": row.rpartition(" [")[2][:-1], "text": row, "group": "", "rk": 1}
            self.assertEqual(ctxsvc.context(req), {"wiki": [dict(first, desc="VPS 一览 | " + row, rows=[new])]},
                             "同页的新条照推，推过的不带")
            self.assertEqual(ctxsvc.context(req), {"wiki": []}, "同一代号：推过的不再推")
            self.assertEqual(ctxsvc.context(dict(req, bot="b"))["wiki"][0]["rows"], first["rows"] + [new], "别的角色另记")
            self.assertEqual(ctxsvc.context(dict(req, epoch="e2")), {"wiki": [dict(first, desc=first["desc"] + " | " + row,
                                                                               rows=first["rows"] + [new])]},
                             "新会话代号：整页重推")

    def test_whole_blocks_become_catalog_and_changes_push_only_changed_lines(self):
        # 用户 11-04「做」：整块正文的材料只推「标题 — 一句话 [#编号]」，正文按编号取；内容变了只补变的行
        body = "说明这块是什么\n" + "\n".join(f"- 第 {i} 条做法，写得比较长一点免得太短" for i in range(12))
        req = {"key": "discord:doc", "bot": "a", "epoch": "d1"}
        got = ctxsvc.only_new({"wiki": [{"path": "【常驻做法 abc123】", "desc": body}]}, req)["wiki"]
        self.assertEqual([w["path"] for w in got], ["【取正文】", "【常驻做法 abc123】"])
        self.assertIn("说明这块是什么（全文 13 行）", got[1]["desc"])
        cid = re.search(r"\[#([0-9a-f]{8})\]$", got[1]["desc"]).group(1)
        self.assertIn("第 11 条做法", (ctxsvc.store_dir() / f"{cid}.md").read_text(encoding="utf-8"), "正文存进正文库")
        self.assertIn("第 11 条做法", (ctxsvc.store_dir() / "abc123.md").read_text(encoding="utf-8"),
                      "标题末尾的指纹也能当编号取（#1514 鲸鱼娘 ctx 8f29fc 取不到）")
        self.assertEqual(ctxsvc.only_new({"wiki": [{"path": "【常驻做法 abc123】", "desc": body}]}, req)["wiki"], [], "不变不重推")
        changed = body.replace("第 3 条做法", "第 3 条做法改过")
        got = ctxsvc.only_new({"wiki": [{"path": "【常驻做法 def456】", "desc": changed}]}, req)["wiki"]
        self.assertEqual(len(got), 1)
        self.assertEqual(got[0]["path"], "【常驻做法 有变动】")
        self.assertEqual(got[0]["desc"].split("\n")[1:], ["- 第 3 条做法改过，写得比较长一点免得太短"], "只补改了的那行")
        self.assertIn("删了 1 行", got[0]["desc"])
        self.assertEqual([(w["path"], w["desc"]) for w in ctxsvc.only_new({"wiki": [{"path": "【短块】", "desc": "短"}]}, req)["wiki"]],
                         [("【短块】", "短")], "短块原样给")

    def tearDown_usage(self):
        ctxsvc._usage_cache[:] = [0.0, frozenset()]

    def test_unused_block_changes_demoted_to_title_only(self):
        self.addCleanup(self.tearDown_usage)
        # #2410：推了 >= 30 次、一次没被 bothouse ctx 取过的块，改了的行不再贴进推送，只给「有变动，全文 [#编号]」；没数据照旧
        body = "说明这块是什么\n" + "\n".join(f"- 第 {i} 条做法，写得比较长一点免得太短" for i in range(12))
        changed = body.replace("第 3 条做法", "第 3 条做法改过")
        with tempfile.TemporaryDirectory() as d:
            exp, data = Path(d) / "exp", Path(d) / "data"
            exp.mkdir()
            data.mkdir()
            with patch.object(ctxsvc, "EXP", exp), patch.object(ctxsvc, "store_dir", lambda: data / "ctx"):
                got = ctxsvc.only_new({"wiki": [{"path": "【常驻做法 abc123】", "desc": body}]}, {"key": "k", "bot": "a", "epoch": "u1"})["wiki"]
                cid = re.search(r"\[#([0-9a-f]{8})\]$", got[1]["desc"]).group(1)
                self.assertEqual(ctxsvc._cids_of(got), {cid: "【常驻做法】"})
                ctxsvc._usage_cache[:] = [0.0, frozenset()]
                self.assertEqual(ctxsvc.unused_blocks(), frozenset(), "没数据：照旧")
                now = ctxsvc.time.strftime("%Y-%m-%d %H:%M:%S")
                with open(exp / "push.jsonl", "w", encoding="utf-8") as f:
                    for _ in range(30):
                        f.write(json.dumps({"t": now, "cids": {cid: "【常驻做法】"}}) + "\n")
                ctxsvc._usage_cache[:] = [0.0, frozenset()]
                self.assertEqual(ctxsvc.ctx_usage(), {"【常驻做法】": [30, 0]})
                self.assertEqual(ctxsvc.unused_blocks(), frozenset({"【常驻做法】"}))
                got = ctxsvc.only_new({"wiki": [{"path": "【常驻做法 def456】", "desc": changed}]}, {"key": "k", "bot": "a", "epoch": "u1"})["wiki"]
                self.assertEqual([w["path"] for w in got], ["【常驻做法 有变动】"])
                self.assertRegex(got[0]["desc"], r"^有变动，全文 \[#[0-9a-f]{8}\]$", "只给标题行，不贴改了的行")
                (data / "ctx-fetch.jsonl").write_text(json.dumps({"t": now, "id": cid, "project": "p", "session": "s"}) + "\n")
                self.assertEqual(ctxsvc.ctx_usage(), {"【常驻做法】": [30, 1]})
                ctxsvc._usage_cache[:] = [0.0, frozenset()]
                self.assertEqual(ctxsvc.unused_blocks(), frozenset(), "被取过：不降")
            ctxsvc._usage_cache[:] = [0.0, frozenset()]

    def test_profile_pushed_whole_not_catalog(self):
        # #1318：懂你画像整页推（折成标题角色不取，11-10 隔离实测新手照样只拿到一句话）；同一版一个会话只推一次
        body = "这条消息是他发的\n" + "\n".join(f"- 他刚入行，讲东西多举例子第 {i} 条，写长一点免得太短" for i in range(8))
        req = {"key": "cloud_web:room-1", "bot": "", "epoch": "p1"}
        item = {"path": "【懂你 阿博 04b176】", "desc": body}
        got = ctxsvc.only_new({"wiki": [item]}, req)["wiki"]
        self.assertEqual([w["path"] for w in got], ["【懂你 阿博 04b176】"], "不加【取正文】，不折")
        self.assertIn("第 7 条", got[0]["desc"])
        self.assertEqual(ctxsvc.only_new({"wiki": [item]}, req)["wiki"], [], "同一版不重推")

    def test_board_pushed_whole_not_catalog(self):
        # #1372：任务板整块推（11-10 agentm 板上写着「已启动 GPU3/6」，折成标题后主角色看不到，用户问进度它去服务器重查）
        body = "本频道的事和等用户的事（接手前先看这里；增改结束用 board 命令）\n" + "\n".join(
            f"#4{i} 两PR联合分析 · 实际双卡任务已启动GPU3/6；远端PID522193；导入初始化中，尚无采样数据" for i in range(3))
        req = {"key": "discord:1000000000000000123", "bot": "", "epoch": "b1"}
        item = {"path": "【任务板 bd3c00】", "desc": body}
        got = ctxsvc.only_new({"wiki": [item]}, req)["wiki"]
        self.assertEqual([w["path"] for w in got], ["【任务板 bd3c00】"], "不加【取正文】，不折")
        self.assertIn("已启动GPU3/6", got[0]["desc"])
        self.assertEqual(ctxsvc.only_new({"wiki": [item]}, req)["wiki"], [], "同一版不重推")

    def test_wiki_off_or_missing(self):
        ctxsvc.WIKI, ctxsvc._idx = None, {}
        self.assertEqual(ctxsvc.context({"text": "代理端口"}), {"wiki": []})
        ctxsvc.WIKI = Path(tempfile.mkdtemp()) / "nope"
        self.assertEqual(ctxsvc.context({"text": "代理端口"}), {"wiki": []})

    def test_home_shown_as_tilde(self):
        ctxsvc.WIKI = Path.home() / "wiki-test-not-created"
        self.assertEqual(ctxsvc._shown("a/b.md"), "~/wiki-test-not-created/a/b.md")

    def test_windows_paths_shown_with_forward_slashes(self):
        with patch.object(ctxsvc.Path, "home", return_value=PureWindowsPath("C:/Users/test")):
            for root, expected in (
                ("C:/Users/test/wiki", "~/wiki/infra/vps.md"),
                ("C:/Users/test-other/wiki", "C:/Users/test-other/wiki/infra/vps.md"),
                ("D:/wiki", "D:/wiki/infra/vps.md"),
            ):
                with self.subTest(root=root):
                    ctxsvc.WIKI = PureWindowsPath(root)
                    self.assertEqual(ctxsvc._shown("infra/vps.md"), expected)

    def _team(self, d):
        """主 wiki + bots.json 里两个同模型角色 a、b 各自的 wiki（a 用 workdir 默认路径，b 用 "wiki" 键）。"""
        d = Path(d)
        main, wa, wb = d / "main", d / "a-work" / "wiki", d / "b-wiki"
        for w, word in ((main, "主库"), (wa, "甲库"), (wb, "乙库")):
            (w / "notes").mkdir(parents=True)
            (w / "notes" / "README.md").write_text("x", encoding="utf-8")
            (w / "notes" / "port.md").write_text(f"---\ndescription: {word}\n---\n- 代理端口 7890 {word}\n", encoding="utf-8")
        bots = d / "bots.json"
        bots.write_text(json.dumps({"proj-a": {"kind": "claudecode", "workdir": str(d / "a-work")},
                                    "proj-b": {"kind": "claudecode", "workdir": str(d / "b-work"), "wiki": str(wb)}}),
                        encoding="utf-8")
        ctxsvc.WIKI, ctxsvc.BOTS, ctxsvc._idx, ctxsvc._bots_src = main, bots, {}, None
        return main, wa, wb

    def test_role_wiki_own_only_main_first(self):
        with tempfile.TemporaryDirectory() as d:
            main, wa, wb = self._team(d)
            got = [w["path"] for w in ctxsvc.context({"key": "discord:1", "text": "代理端口多少", "bot": "proj-a"})["wiki"]]
            self.assertEqual(got, [(main / "notes/port.md").as_posix(), (wa / "notes/port.md").as_posix()])
            got = [w["path"] for w in ctxsvc.context({"key": "discord:1", "text": "代理端口多少", "bot": "proj-b"})["wiki"]]
            self.assertEqual(got, [(main / "notes/port.md").as_posix(), (wb / "notes/port.md").as_posix()])
            self.assertEqual(set(ctxsvc._idx), {main, wa, wb})  # 每个根各自缓存，交替来问不重建

    def test_main_pages_not_crowded_out(self):
        with tempfile.TemporaryDirectory() as d:
            main, wa, _ = self._team(d)
            for i in range(5):  # 角色库命中更多更密，主 wiki 的页也照样在、在前
                (wa / "notes" / f"p{i}.md").write_text("- 代理端口 代理端口 代理端口 7890\n" * 3, encoding="utf-8")
            out = ctxsvc.context({"text": "代理端口多少", "bot": "proj-a"})["wiki"]
            got = [w["path"] for w in out]
            self.assertEqual(got[0], (main / "notes/port.md").as_posix())
            self.assertTrue(1 < len(got) <= 1 + ctxsvc.TOP_PAGES)
            self.assertTrue(all(p.startswith(wa.as_posix()) for p in got[1:]))
            n = sum(len(w["rows"]) for w in out)  # #2564：不够格不补满，所以只卡上限，不要求推满
            self.assertTrue(1 <= n <= ctxsvc.TURN_ROWS, "一轮最多推 TURN_ROWS 条")

    @patch.object(ctxsvc, "PUSH_EVERY_TURN", True)  # 测的是每轮推时的去重（GATE_PUSH_EVERY_TURN=1）
    def test_turn_cap_and_no_heading(self):
        with tempfile.TemporaryDirectory() as d:
            main, wa, _ = self._team(d)
            (wa / "notes" / "h.md").write_text("# 代理端口\n## 代理端口 现状\n" + "".join(f"- 代理端口 7890 第{i}条说明\n" for i in range(9)), encoding="utf-8")
            req = {"text": "代理端口多少", "bot": "proj-a", "key": "k:cap", "epoch": "e1"}
            out = ctxsvc.context(req)["wiki"]
            texts = [r["text"] for w in out for r in w.get("rows", [])]
            self.assertEqual(len(texts), ctxsvc.TURN_ROWS)
            self.assertFalse(any("#" in t.split(":", 1)[1].split("[")[0] for t in texts), texts)
            again = ctxsvc.context(req)["wiki"]  # 第一轮超额没推的，下一轮接着推
            self.assertTrue(again and all(r["text"] not in texts for w in again for r in w.get("rows", [])))

    @patch.object(ctxsvc, "PUSH_EVERY_TURN", True)  # 测的是每轮推时的去重（GATE_PUSH_EVERY_TURN=1）
    def test_main_rows_do_not_starve_role_after_dedup(self):
        with tempfile.TemporaryDirectory() as d:
            main, own, _ = self._team(d)
            for root in (main, own):
                with (root / "notes/port.md").open("a", encoding="utf-8") as f:
                    f.writelines(f"- 代理端口 {root.name} 第{i}条说明\n" for i in range(ctxsvc.TURN_ROWS))
            req = {"text": "代理端口多少", "bot": "proj-a", "key": "k:fair-cap"}
            for epoch in ("", "fair-cap"):
                with self.subTest(epoch=epoch):
                    out = ctxsvc.context(dict(req, epoch=epoch))["wiki"]
                    counts = {w["path"]: len(w["rows"]) for w in out}
                    self.assertEqual(counts[(main / "notes/port.md").as_posix()], 3)
                    self.assertEqual(counts[(own / "notes/port.md").as_posix()], 2,
                                     "主库不能在角色库之前耗尽五条额度")
            first = {r["id"] for w in out for r in w["rows"]}
            again = ctxsvc.context(dict(req, epoch="fair-cap"))["wiki"]
            second = {r["id"] for w in again for r in w["rows"]}
            self.assertEqual(len(second), ctxsvc.TURN_ROWS, "超额候选没有被记为已推")
            self.assertFalse(first & second, "先去重，再分配两库额度")

    def test_unrelated_rows_hold_their_slot_but_are_not_pushed(self):
        """相关度下限：前一轮的话带出来、和这一句一个词都不共享的行不推；角色库里相关的照推。"""
        with tempfile.TemporaryDirectory() as d:
            main, own, _ = self._team(d)
            (own / "notes/gpu.md").write_text("- 显卡驱动装 550 版\n", encoding="utf-8")
            req = {"bot": "proj-a", "key": "k:floor"}
            for epoch in ("", "floor"):
                with self.subTest(epoch=epoch):
                    ctxsvc.context(dict(req, text="代理端口多少", epoch=epoch and epoch + "-1"))
                    out = ctxsvc.context(dict(req, text="显卡驱动怎么装", epoch=epoch and epoch + "-2"))["wiki"]
                    texts = [r["text"] for w in out for r in w["rows"]]
                    self.assertTrue(any("显卡驱动" in t for t in texts), texts)
                    self.assertFalse(any("代理端口" in t for t in texts), texts)

    def test_no_role_wiki_main_only(self):
        with tempfile.TemporaryDirectory() as d:
            main, _, _ = self._team(d)
            want = [(main / "notes/port.md").as_posix()]
            for bot in ("", "proj-unknown"):  # bot 空或不在 bots.json：只查主 wiki
                got = [w["path"] for w in ctxsvc.context({"text": "代理端口多少", "bot": bot})["wiki"]]
                self.assertEqual(got, want, bot)
            ctxsvc.BOTS, ctxsvc._bots_src = Path(d) / "nope.json", None  # 没有 bots.json
            got = [w["path"] for w in ctxsvc.context({"text": "代理端口多少", "bot": "proj-a"})["wiki"]]
            self.assertEqual(got, want)
            ctxsvc.BOTS = None
            self.assertEqual([w["path"] for w in ctxsvc.match_wiki("代理端口多少")], want)  # 终端 hook 的调法不变

    def test_same_wiki_searched_once(self):
        with tempfile.TemporaryDirectory() as d:
            main, _, _ = self._team(d)
            link = Path(d) / "main-link"
            link.symlink_to(main, target_is_directory=True)
            want = [(main / "notes/port.md").as_posix()]
            for w in (str(main), str(main) + "/", str(link)):  # 角色 wiki 就是主 wiki（原路径、带斜杠、软链接）
                with self.subTest(wiki=w):
                    ctxsvc.BOTS.write_text(json.dumps({"lead": {"workdir": d, "wiki": w}}), encoding="utf-8")
                    ctxsvc._bots_src = None
                    got = [x["path"] for x in ctxsvc.context({"text": "代理端口多少", "bot": "lead"})["wiki"]]
                    self.assertEqual(got, want)


    def test_dsh_member_role_wiki(self):
        with tempfile.TemporaryDirectory() as d:
            main, wa, _ = self._team(d)
            # DSH 成员：bots.json 键是裸 id（core/setup_dsh_wiki.go），/context 带来的是 dsh:<id>（dsh/collab/gate-context.mjs）
            ctxsvc.BOTS.write_text(json.dumps({"m-x": {"kind": "dsh", "workdir": str(Path(d) / "a-work")}}), encoding="utf-8")
            ctxsvc._bots_src = None
            got = [w["path"] for w in ctxsvc.context({"text": "代理端口多少", "bot": "dsh:m-x"})["wiki"]]
            self.assertEqual(got, [(main / "notes/port.md").as_posix(), (wa / "notes/port.md").as_posix()])

    def test_wiki_off_skips_role_wiki(self):
        with tempfile.TemporaryDirectory() as d:
            self._team(d)
            ctxsvc.WIKI = None  # GATE_WIKI=off 或空：主 wiki 和角色 wiki 都不查
            for bot in ("proj-a", "proj-b"):
                self.assertEqual(ctxsvc.context({"text": "代理端口多少", "bot": bot}), {"wiki": []}, bot)

    def test_bad_role_wiki_field_main_only(self):
        with tempfile.TemporaryDirectory() as d:
            main, _, _ = self._team(d)
            want = [(main / "notes/port.md").as_posix()]
            for e in ({"wiki": 5}, {"workdir": 7}, {"wiki": ["x"]}):  # bots.json 手改坏了：跳过角色 wiki，主 wiki 照查
                with self.subTest(entry=e):
                    ctxsvc.BOTS.write_text(json.dumps({"a": e}), encoding="utf-8")
                    ctxsvc._bots_src = None
                    got = [x["path"] for x in ctxsvc.context({"text": "代理端口多少", "bot": "a"})["wiki"]]
                    self.assertEqual(got, want)


    def test_old_rows_marked_and_put_last(self):
        # 历史节里的行、以及写着「曾选 X → 因 Y 改为 Z」的行是已被推翻的旧说法：前缀【旧】，排到最后
        with tempfile.TemporaryDirectory() as d:
            ctxsvc.WIKI, ctxsvc._idx = Path(d), {}
            self.addCleanup(setattr, ctxsvc, "WIKI", self.old)
            ctxsvc._SECS.clear()
            old_forum = ctxsvc.FORUM
            ctxsvc.FORUM = None
            self.addCleanup(setattr, ctxsvc, "FORUM", old_forum)
            p = Path(d) / "notes"
            p.mkdir()
            (p / "README.md").write_text("x", encoding="utf-8")
            (p / "page.md").write_text(
                "---\ndescription: 发版\n---\n# T\n## 现状\n"
                + "- 曾选 发版 release 流水线 每次重装 → 因 太慢 改为 增量\n"
                + "".join(f"- 发版 release 流水线 做法{i}，写得长一点\n" for i in range(2))
                + "## 历史\n- 发版 release 流水线 全量重跑，旧做法原样挪来\n",
                encoding="utf-8")
            texts = [r["text"] for w in ctxsvc.match_wiki("发版 release 流水线", prepared=True) for r in w["rows"]]
            self.assertIn("【旧】", texts[-1], texts)
            self.assertFalse(any("【旧】" in t for t in texts[:-1]), texts)
            # 历史节的行（被新说法取代挪进来的）不推（#1978 用户「踩一脚，它就滚下去了…再也不存在了」）
            self.assertFalse(any("全量重跑" in t for t in texts), texts)

    def test_old_rows_dropped_when_turn_is_full(self):
        # 前五条被别的行占满时旧说法不推（旧说法沉底的意义就在这）；不足五条时才补上
        with tempfile.TemporaryDirectory() as d:
            ctxsvc.WIKI, ctxsvc._idx = Path(d), {}
            self.addCleanup(setattr, ctxsvc, "WIKI", self.old)
            ctxsvc._SECS.clear()
            old_forum = ctxsvc.FORUM
            ctxsvc.FORUM = None
            self.addCleanup(setattr, ctxsvc, "FORUM", old_forum)
            p = Path(d) / "notes"
            p.mkdir()
            (p / "README.md").write_text("x", encoding="utf-8")
            (p / "page.md").write_text(
                "---\ndescription: 发版\n---\n# T\n## 现状\n"
                + "".join(f"- 发版 release 流水线 做法{i}，写得长一点\n" for i in range(5))
                + "## 历史\n- 曾选 发版 release 流水线 全量重跑 → 因 太慢 改为 只跑改动\n",
                encoding="utf-8")
            got = ctxsvc.context({"key": "discord:old-full", "bot": "", "text": "发版 release 流水线", "epoch": "e1"})
            texts = [r["text"] for w in got["wiki"] if w.get("rows") for r in w["rows"]]
            self.assertEqual(len(texts), ctxsvc.TURN_ROWS)
            self.assertFalse(any("【旧】" in t for t in texts), texts)

    def test_unverified_marked_in_place(self):
        # 推测、没核过的只加【未核】，顺序不动
        with tempfile.TemporaryDirectory() as d:
            ctxsvc.WIKI, ctxsvc._idx = Path(d), {}
            self.addCleanup(setattr, ctxsvc, "WIKI", self.old)
            ctxsvc._SECS.clear()
            old_forum = ctxsvc.FORUM
            ctxsvc.FORUM = None
            self.addCleanup(setattr, ctxsvc, "FORUM", old_forum)
            p = Path(d) / "notes"
            p.mkdir()
            (p / "README.md").write_text("x", encoding="utf-8")
            (p / "page.md").write_text("---\ndescription: 发版\n---\n# T\n## 现状\n- 发版 release 流程 推测还没核，写得长一点\n",
                                       encoding="utf-8")
            texts = [r["text"] for w in ctxsvc.match_wiki("发版 release 流程", prepared=True) for r in w["rows"]]
            self.assertEqual(len(texts), 1, texts)
            self.assertIn("【未核】", texts[0])
            self.assertNotIn("【旧】", texts[0])

    def test_inference_marked_in_place(self):
        # 推论只加【推论】，顺序不动；已经推翻的行只标【旧】，不叠推论
        with tempfile.TemporaryDirectory() as d:
            ctxsvc.WIKI, ctxsvc._idx = Path(d), {}
            self.addCleanup(setattr, ctxsvc, "WIKI", self.old)
            ctxsvc._SECS.clear()
            old_forum = ctxsvc.FORUM
            ctxsvc.FORUM = None
            self.addCleanup(setattr, ctxsvc, "FORUM", old_forum)
            p = Path(d) / "notes"
            p.mkdir()
            (p / "README.md").write_text("x", encoding="utf-8")
            (p / "page.md").write_text("---\ndescription: 发版\n---\n# T\n## 现状\n"
                                       "- 发版 release 流程 我判断先跑测试（推论），写得长一点\n"
                                       "- 回滚 release 流程 曾选先发版 → 因 CI 改为先测试（推论），写得长一点\n",
                                       encoding="utf-8")
            texts = [r["text"] for w in ctxsvc.match_wiki("发版 release 流程", prepared=True) for r in w["rows"]]
            self.assertEqual(len(texts), 2, texts)
            self.assertIn("【推论】", texts[0])
            self.assertNotIn("【旧】", texts[0])
            self.assertIn("【旧】", texts[1])

    def test_old_topic_rows_left_to_relevance_check(self):
        # 历史词参与找页；旧话题行由 need 的相关度判定去掉（#2031 二轮：先去不相关再排名额，不再占名额），不再按本句稀有词删行。
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            notes = root / "notes"
            notes.mkdir()
            (notes / "README.md").write_text("x", encoding="utf-8")
            texts = {
                "history": "- deployment pipeline history release workflow",
                "current": "- astronomy telescope guidance",
            }
            for name, text in texts.items():
                (notes / (name + ".md")).write_text(text, encoding="utf-8")
            with patch.object(ctxsvc, "FORUM", None), patch.object(ctxsvc, "RERANK_URL", ""):
                ctxsvc.WIKI, ctxsvc._idx = root, {}
                expanded = "deployment pipeline history release workflow astronomy telescope"
                got = ctxsvc.match_wiki(expanded, k=2, prepared=True, focus="astronomy telescope",
                                        need="astronomy telescope")
                weak = {Path(p["path"]).stem: [r.get("weak", False) for r in p["rows"]] for p in got}
                self.assertEqual(weak, {"current": [False]})
                pushed = ctxsvc._cap_pages(got, ())
                self.assertEqual([Path(p["path"]).stem for p in pushed], ["current"])

    def test_rerank_judges_topic_and_frees_slots(self):
        # #2031 二轮：口语追问自己不带话题，重排拿「这句+前两轮」去问；判不相关的先去掉，排在后面的对题行补上名额。
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            notes = root / "notes"
            notes.mkdir()
            (notes / "README.md").write_text("x", encoding="utf-8")
            for i in range(3):
                (notes / f"noise{i}.md").write_text(f"- alpha beta noise{i}\n", encoding="utf-8")
            (notes / "topic.md").write_text("- alpha encoder collision\n", encoding="utf-8")
            asked = []

            def fake(need, lines, topic=""):
                asked.append(topic)
                return ["noise" in l for l in lines]
            with patch.object(ctxsvc, "FORUM", None), patch.object(ctxsvc, "weak_lines", fake):
                ctxsvc.WIKI, ctxsvc._idx = root, {}
                got = ctxsvc.match_wiki("alpha beta encoder", k=3, prepared=True, need="alpha beta")
            self.assertEqual(asked, ["alpha beta encoder"])
            self.assertEqual([Path(p["path"]).stem for p in got], ["topic"])

    def test_rerank_floor_follows_model(self):
        # #2031：重排服务答话带 model 时按表取线（4B 0.5），不带时用 RERANK_MIN。
        class Resp:
            def __init__(self, body): self.body = body
            def read(self): return json.dumps(self.body).encode()
            def __enter__(self): return self
            def __exit__(self, *a): return False
        for body, want in (({"p": [0.3, 0.6], "model": "Qwen3-Reranker-4B"}, [True, False]), ({"p": [0.3, 0.1]}, [False, True])):
            with patch.object(ctxsvc, "RERANK_URL", "http://x"), patch.object(ctxsvc, "RERANK_MIN", 0.2), \
                    patch.object(ctxsvc, "_rr_memo", __import__("collections").OrderedDict()), \
                    patch("urllib.request.urlopen", lambda *a, **k: Resp(body)):
                self.assertEqual(ctxsvc.weak_lines("q", ["a", "b"]), want)

    def test_rerank_lazy_and_memo(self):
        # #2031：按顺序一批批判，够数就停；判过的同一句同一行不再问服务
        calls = []

        class Resp:
            def __init__(self, n): self.n = n
            def read(self): return json.dumps({"p": [0.9] * self.n}).encode()
            def __enter__(self): return self
            def __exit__(self, *a): return False

        def fake(req, timeout=0):
            n = len(json.loads(req.data)["docs"])
            calls.append(n)
            return Resp(n)
        hits = [("a.md", i, f"- line {i}") for i in range(20)]
        with patch.object(ctxsvc, "RERANK_URL", "http://x"), patch.object(ctxsvc, "_rr_memo", __import__("collections").OrderedDict()), \
                patch("urllib.request.urlopen", fake):
            self.assertEqual(len(ctxsvc.relevant("q", hits, "q", lambda h: h[2], 8)), 8)
            self.assertEqual(calls, [8])
            ctxsvc.relevant("q", hits[:4], "q", lambda h: h[2], 8)
            self.assertEqual(calls, [8])

    def test_relevant_orders_kept_by_rerank_score(self):
        # 11-30 查「h3 生视频」：关键词排后面的行重排判得最对题，留下的行按重排分排先后（同分照原顺序）
        class Resp:
            def __init__(self, p): self.p = p
            def read(self): return json.dumps({"p": self.p, "model": "Qwen3-Reranker-4B"}).encode()
            def __enter__(self): return self
            def __exit__(self, *a): return False
        hits = [("a.md", i, f"- line {i}") for i in range(4)]
        with patch.object(ctxsvc, "RERANK_URL", "http://x"), patch.object(ctxsvc, "_rr_memo", __import__("collections").OrderedDict()), \
                patch("urllib.request.urlopen", lambda *a, **k: Resp([0.6, 0.2, 0.97, 0.6])):
            self.assertEqual([h[1] for h in ctxsvc.relevant("q", hits, "q", lambda h: h[2], 8)], [2, 0, 3])

    def test_relevant_lexical_keeps_order(self):
        # 重排没开（只按词法判）：没有分，照原顺序
        hits = [("a.md", i, f"- alpha {i}") for i in range(3)]
        with patch.object(ctxsvc, "RERANK_URL", ""):
            self.assertEqual([h[1] for h in ctxsvc.relevant("alpha", hits, "alpha", lambda h: h[2], 8)], [0, 1, 2])

    def test_refs_record_cross_page_and_headless_rows(self):
        # #2031：别的页的楼写成「| 路径:行号: 」、页头为空时第一行前没有「| 」，推送记录原来漏记这两类。
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            (root / "a.md").write_text("- alpha line\n", encoding="utf-8")
            (root / "b.md").write_text("x\n- beta line\n", encoding="utf-8")
            ctxsvc.WIKI = root
            base = ctxsvc._shown(".").removesuffix("/.") + "/"
            items = [{"path": base + "a.md", "desc": "1: alpha line | " + base + "b.md:2: beta line"}]
            got = ctxsvc._refs(items)
            self.assertEqual([g.split("#")[0] for g in got], ["a.md:1", "b.md:2"])

    def test_short_focus_without_content_keeps_history(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            notes = root / "notes"
            notes.mkdir()
            (notes / "README.md").write_text("x", encoding="utf-8")
            (notes / "topic.md").write_text("- astronomy telescope guidance", encoding="utf-8")
            with patch.object(ctxsvc, "FORUM", None):
                ctxsvc.WIKI, ctxsvc._idx = root, {}
                expected = ctxsvc.match_wiki("继续 astronomy telescope", prepared=True)
                self.assertTrue(expected)
                self.assertEqual(ctxsvc.match_wiki("继续 astronomy telescope", prepared=True,
                                                  focus="继续"), expected)

    def test_channel_projects_before_generic_rules(self):
        # 这个频道主要在做 proj/：项目页排在通用规矩页前；频道→项目只从推送日志算
        with tempfile.TemporaryDirectory() as d, tempfile.TemporaryDirectory() as e:
            ctxsvc.WIKI, ctxsvc._idx = Path(d), {}
            self.addCleanup(setattr, ctxsvc, "WIKI", self.old)
            ctxsvc._SECS.clear()
            old_forum, old_exp = ctxsvc.FORUM, ctxsvc.EXP
            ctxsvc.FORUM = None
            ctxsvc.EXP = Path(e)
            ctxsvc._prof, ctxsvc._prof_at = {}, 0.0
            for name, val in (("FORUM", old_forum), ("EXP", old_exp)):
                self.addCleanup(setattr, ctxsvc, name, val)
            self.addCleanup(setattr, ctxsvc, "_prof", {})
            self.addCleanup(setattr, ctxsvc, "_prof_at", 0.0)
            (Path(d) / "proj").mkdir()
            (Path(d) / "tooling/workflow/rules").mkdir(parents=True)
            for r in (Path(d) / "proj", Path(d) / "tooling/workflow/rules"):
                (r / "README.md").write_text("x", encoding="utf-8")
            (Path(d) / "proj/app.md").write_text("---\ndescription: 项目页\n---\n# T\n## 现状\n- 发版 release 流水线 项目做法，写得长一点\n",
                                                 encoding="utf-8")
            (Path(d) / "tooling/workflow/rules/rules.md").write_text(
                "---\ndescription: 规矩页\n---\n# T\n## 现状\n- 发版 release 流水线 通用规矩，写得长一点\n",
                encoding="utf-8")
            with (Path(e) / "push.jsonl").open("w", encoding="utf-8") as f:
                for _ in range(5):
                    f.write(json.dumps({"key": "discord:proj", "user": True, "refs": ["proj/app.md:5#x"]}) + "\n")
                f.write(json.dumps({"key": "discord:other", "user": True,
                                    "refs": ["tooling/workflow/rules/rules.md:5#y"]}) + "\n")
            self.assertEqual(ctxsvc._profiles().get("discord:proj"), ("proj",))
            hits = [("tooling/workflow/rules/rules.md", 5, "- 发版 release 流水线 通用规矩"),
                    ("proj/app.md", 5, "- 发版 release 流水线 项目做法")]
            self.assertEqual(ctxsvc._by_project(hits, ("proj",))[0][0], "proj/app.md")
            keyed = [w["path"] for w in ctxsvc.match_wiki("发版 release 流水线", prepared=True,
                                                          key="discord:proj", focus="发版 release 流水线")]
            self.assertTrue(keyed and keyed[0].endswith("app.md"), keyed)

    def test_corrected_items_other_channels_since_ingest(self):
        # #1902：桥封存时记下的「用户纠正过的」，同一角色在别的频道带上；本频道的、夜间入库前的、别的角色的不带
        with tempfile.TemporaryDirectory() as d:
            ctxsvc.WIKI = Path(d)
            db = sqlite3.connect(Path(d) / ".ingest.sqlite")
            db.execute("create table dream_window(at real)")
            db.execute("insert into dream_window values (1000.5)")
            db.commit()
            db.close()
            self.addCleanup(ctxsvc._mark.clear)
            f = Path(d) / "data" / "session_memory" / "corrected.jsonl"
            f.parent.mkdir(parents=True)
            p = patch.object(ctxsvc, "store_dir", return_value=Path(d) / "data" / "ctx")
            p.start()
            self.addCleanup(p.stop)
            recs = [{"at": 2000, "bot": "", "key": "discord:a", "lines": ["「别的频道说的」（11-23 13:10）"]},
                    {"at": 2000, "bot": "", "key": "discord:b", "lines": ["「本频道说的」"]},
                    {"at": 900, "bot": "", "key": "discord:a", "lines": ["「入库前说的」"]},
                    {"at": 2000, "bot": "long", "key": "discord:a", "lines": ["「对别的角色说的」"]}]
            f.write_text("".join(json.dumps(r, ensure_ascii=False) + "\n" for r in recs), encoding="utf-8")
            got = ctxsvc.corrected_items("", "discord:b")
            self.assertEqual([w["path"] for w in got], ["【今天别的频道用户纠正过的】"])
            self.assertEqual(got[0]["desc"], "别的频道今天 1 条，和这轮有关再取\n- 「别的频道说的」（11-23 13:10）")
            self.assertNotIn("rows", got[0], "#2407：整块正文，交 as_doc 折成标题")
            self.assertIn("- 「对别的角色说的」", ctxsvc.corrected_items("long", "discord:b")[0]["desc"])
            # #2407：「无」、NO_REPLY 这种空行不算一条；全空就不推
            f.write_text(json.dumps({"at": 2000, "bot": "x", "key": "discord:a", "lines": ["无。", "- 无。", "NO_REPLY"]},
                                    ensure_ascii=False) + "\n", encoding="utf-8")
            self.assertEqual(ctxsvc.corrected_items("x", "discord:b"), [])

    def test_corrected_block_folds_to_title(self):
        # #2407 推改取：别频道纠正折成「标题 — 一句话 [#编号]」，正文 ctx 取得回
        with tempfile.TemporaryDirectory() as d:
            p = patch.object(ctxsvc, "store_dir", return_value=Path(d))
            p.start()
            self.addCleanup(p.stop)
            body = "别的频道今天 3 条，和这轮有关再取\n" + "\n".join(f"- 「第 {i} 条纠正" + "很长" * 40 + "」" for i in range(3))
            got = ctxsvc.only_new({"wiki": [{"path": ctxsvc.CORRECTED_HEAD, "desc": body}]},
                                  {"key": "discord:z", "bot": "", "epoch": "c1"})["wiki"]
            item = [w for w in got if w["path"] == ctxsvc.CORRECTED_HEAD][0]
            self.assertNotIn("第 1 条纠正", item["desc"])
            cid = re.search(r"\[#([0-9a-f]{8})\]", item["desc"]).group(1)
            self.assertIn("第 1 条纠正", (Path(d) / f"{cid}.md").read_text(encoding="utf-8"))

class PushSentence(unittest.TestCase):
    """推送 = 帖标题 + 命中那楼的一整句（用户 11-30 定），去掉路径、哈希、内部记号，不在句中截断。"""

    def test_scrub_paths_and_hashes(self):
        self.assertEqual(ctxsvc.scrub("见 `bridge/core/gate.go:120` 的 turnContext。"), "turnContext。")
        self.assertEqual(ctxsvc.scrub("提交 3f2a9c1b8d 修好了，详见 ~/wiki/infra/vps.md。"), "修好了。")
        self.assertEqual(ctxsvc.scrub("看 https://x.com/a/b.md 原文。"), "看 https://x.com/a/b.md 原文。")  # 网址留着
        self.assertEqual(ctxsvc.scrub("a/b 测试，1/2 仓。"), "a/b 测试，1/2 仓。")  # 不像路径的不动
        self.assertIn("#1303", ctxsvc.scrub("第二句讲 #1303 的事。"))  # issue 号留着

    def test_sentences_keep_brackets(self):
        self.assertEqual(ctxsvc.sentences("（括号里。不切）然后。再一句！"), ["（括号里。不切）然后。", "再一句！"])

    def test_one_sentence_picks_matching_whole_sentence(self):
        self.assertEqual(ctxsvc.one_sentence("- 第一句讲天气。第二句讲 rsi 调度。", "rsi 调度"), "第二句讲 rsi 调度。")
        self.assertEqual(ctxsvc.one_sentence("- 第一句讲天气。第二句讲 rsi 调度。"), "第一句讲天气。")
        # 出处里的原话不单独当一句，跟着前面的事实（#2509）
        self.assertEqual(ctxsvc.one_sentence("- 只批准清单里三项。（用户原话「哪些可以删，快一点」）", "哪些可以删，快一点"),
                         "只批准清单里三项。（用户原话「哪些可以删，快一点」）")


class Budget(unittest.TestCase):
    """整轮 /context 预算 CONTEXT_BUDGET（桥等 4 秒，超了整块不推）：预算用完的重排不再等。"""

    def test_rerank_wait_follows_deadline(self):
        import time
        self.assertEqual(ctxsvc._rerank_wait(), ctxsvc.RERANK_WAIT)  # 不在 context() 里（离线回放）
        ctxsvc._deadline.at = time.time() + 0.5
        try:
            self.assertLessEqual(ctxsvc._rerank_wait(), 0.5)
            ctxsvc._deadline.at = time.time() - 1
            self.assertLessEqual(ctxsvc._rerank_wait(), 0)
        finally:
            ctxsvc._deadline.at = None

    def test_budget_out_after_rerank_answered_is_not_lexical(self):
        # 11-30 eval-b：第一批重排判过、第二批预算用完时，第二批不再按「有共同词就相关」放进来（推送不随重排快慢变）
        import time, collections

        class Resp:
            def __init__(self, n): self.n = n
            def read(self): return json.dumps({"p": [0.9] * self.n, "model": "Qwen3-Reranker-4B"}).encode()
            def __enter__(self): return self
            def __exit__(self, *a): return False
        calls = []

        def fake(req, timeout=0):
            n = len(json.loads(req.data)["docs"])
            calls.append(n)
            ctxsvc._deadline.at = time.time() - 1  # 第一批答完预算就用完了
            return Resp(n)
        hits = [("a.md", i, f"- rsi line {i}") for i in range(16)]
        with patch.object(ctxsvc, "RERANK_URL", "http://x"), patch.object(ctxsvc, "_rr_memo", collections.OrderedDict()), \
                patch("urllib.request.urlopen", fake):
            ctxsvc._deadline.at, ctxsvc._deadline.rr_ok = time.time() + 1, False
            try:
                got = ctxsvc.relevant("rsi", hits, "rsi", lambda h: h[2], 99)
            finally:
                ctxsvc._deadline.at, ctxsvc._deadline.rr_ok = None, False
        self.assertEqual(calls, [8])
        self.assertEqual([h[1] for h in got], list(range(8)))  # 第二批全有共同词「rsi」，旧做法会全推

    def test_budget_out_without_rerank_answer_falls_back_lexical(self):
        # 这轮重排一次都没答过（服务没起、第一批就超时）：照旧按词法判，不是什么都不推
        import time, collections
        with patch.object(ctxsvc, "RERANK_URL", "http://x"), patch.object(ctxsvc, "_rr_memo", collections.OrderedDict()):
            ctxsvc._deadline.at, ctxsvc._deadline.rr_ok = time.time() - 1, False
            try:
                self.assertEqual(ctxsvc.weak_lines("rsi 调度", ["- rsi 调度很慢", "- 壁纸颜色"]), [False, True])
            finally:
                ctxsvc._deadline.at = None


class SenderUser(unittest.TestCase):
    """非用户轮（桥给 sender=""：定时提示、工作区开工、交接）的推送不算用户轮，不进排序。"""

    def test_empty_sender_not_user(self):
        with tempfile.TemporaryDirectory() as d, patch.object(ctxsvc, "EXP", Path(d)):
            text = "这个 rsi 调度怎么又慢了，你查一下原因"
            ctxsvc.exp_log("k", "bot", text, [], sender="discord-1", ms=120)
            ctxsvc.exp_log("k", "bot", text, [], sender="")
            ctxsvc.exp_log("k", "bot", text, [])
            recs = [json.loads(x) for x in (Path(d) / "push.jsonl").read_text(encoding="utf-8").splitlines()]
        want = ctxsvc.exp_is_user(text)
        self.assertEqual([r["user"] for r in recs], [want, False, want])
        self.assertTrue(want)
        self.assertEqual(recs[0]["ms"], 120)
        self.assertNotIn("ms", recs[1])


class AsyncAndRewrite(unittest.TestCase):
    """TTL 异步重建、跨话题历史隔离与预算门控按需改写。"""

    def setUp(self):
        self.old_wiki = ctxsvc.WIKI
        self.old_idx = ctxsvc._idx
        self.old_idx_at = ctxsvc._idx_at
        self.old_exp = ctxsvc.EXP
        self.old_prof = ctxsvc._prof
        self.old_prof_at = ctxsvc._prof_at
        self.old_prof_src = ctxsvc._prof_src

    def tearDown(self):
        ctxsvc.WIKI = self.old_wiki
        ctxsvc._idx = self.old_idx
        ctxsvc._idx_at = self.old_idx_at
        ctxsvc.EXP = self.old_exp
        ctxsvc._prof = self.old_prof
        ctxsvc._prof_at = self.old_prof_at
        ctxsvc._prof_src = self.old_prof_src

    def test_index_ttl_refreshes_in_background_without_blocking(self):
        import time, threading
        with tempfile.TemporaryDirectory() as d:
            make_wiki(d)
            root = Path(d)
            ctxsvc.WIKI, ctxsvc._idx, ctxsvc._idx_at = root, {}, {}
            first = ctxsvc._index(root)
            (root / "infra" / "vps.md").write_text("---\ndescription: VPS\n---\n- 代理端口 9999\n", encoding="utf-8")
            entered, release = threading.Event(), threading.Event()
            orig_index = ctxsvc.search.Index

            def slow_index(r):
                entered.set()
                release.wait(timeout=2)
                return orig_index(r)

            ctxsvc._idx_at[root] = time.time() - ctxsvc.TTL - 1
            with patch.object(ctxsvc.search, "Index", slow_index):
                t0 = time.perf_counter()
                got = ctxsvc._index(root)
                elapsed = time.perf_counter() - t0
                self.assertIs(got, first, "TTL 到期应立即返回旧索引，不阻塞当前请求")
                self.assertLess(elapsed, 0.2)
                self.assertTrue(entered.wait(timeout=1.0), "后台线程应启动重建")
                release.set()
            for _ in range(50):
                if ctxsvc._idx.get(root) is not first:
                    break
                time.sleep(0.02)
            self.assertIsNot(ctxsvc._idx.get(root), first, "后台重建完成后应切换到新索引")

    def test_profiles_ttl_refreshes_in_background_without_blocking(self):
        import time, threading
        with tempfile.TemporaryDirectory() as e:
            ctxsvc.EXP = Path(e)
            ctxsvc._prof, ctxsvc._prof_at, ctxsvc._prof_src = {}, 0.0, None
            log = Path(e) / "push.jsonl"
            rows = [json.dumps({"key": "discord:p1", "user": True, "refs": ["proj/a.md:1#x"]}) for _ in range(5)]
            rows.append(json.dumps({"key": "discord:other", "user": True, "refs": ["other/b.md:1#y"]}))
            log.write_text("\n".join(rows) + "\n", encoding="utf-8")
            first = ctxsvc._profiles()
            self.assertEqual(first.get("discord:p1"), ("proj",))
            entered, release = threading.Event(), threading.Event()
            orig_compute = ctxsvc._compute_profiles

            def slow_compute(p):
                entered.set()
                release.wait(timeout=2)
                return {"discord:p1": ("newproj",)}

            ctxsvc._prof_at = time.time() - ctxsvc.TTL - 1
            with patch.object(ctxsvc, "_compute_profiles", slow_compute):
                t0 = time.perf_counter()
                got = ctxsvc._profiles()
                self.assertEqual(got.get("discord:p1"), ("proj",))
                self.assertLess(time.perf_counter() - t0, 0.2)
                self.assertTrue(entered.wait(timeout=1.0))
                release.set()
            for _ in range(50):
                if ctxsvc._prof.get("discord:p1") == ("newproj",):
                    break
                time.sleep(0.02)
            self.assertEqual(ctxsvc._profiles().get("discord:p1"), ("newproj",))

    def test_long_message_searches_topic_clauses_not_filler(self):
        # #2410：长消息夹着口头词（「端到端」「一个个来」「梳理一下」），整句拿去搜、判相关会撞上无关页；只留稀有词密度高的子句
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            p = root / "notes"
            p.mkdir()
            (p / "README.md").write_text("x", encoding="utf-8")
            (p / "a.md").write_text("- 知识搜索 重排 阈值 字面撞词\n- 模拟盘 复盘 端到端 流程 一个个来\n"
                                    "- 梳理 流程 一下 冗余\n- 工作区 接单 验收 交接\n", encoding="utf-8")
            ctxsvc.WIKI, ctxsvc._idx, ctxsvc._idx_at = root, {}, {}
            ctxsvc._index(root)
            short = "知识搜索字面撞词"
            self.assertEqual(ctxsvc.core_topic(short), short)  # 短消息原样
            long_msg = ("你帮我梳理一下，端到端一个个来先，不急，然后过程中的知识搜索重排阈值怎么样，"
                        "整个流程里面有没有什么冗余的，我们一个个模块慢慢来")
            core = ctxsvc.core_topic(long_msg)
            self.assertLessEqual(len(core), ctxsvc.CORE_CHARS)
            self.assertIn("知识搜索重排阈值", core)
            self.assertNotIn("不急", core)
            self.assertNotIn("慢慢来", core)
            # 聊天轮的搜索词就是话题子句；开工轮不走这里
            self.assertEqual(ctxsvc.turn_query(long_msg), core)

    def test_ondemand_rewrite_budget_oov_and_none_skip(self):
        import time
        with tempfile.TemporaryDirectory() as d, tempfile.TemporaryDirectory() as e:
            root = Path(d)
            p = root / "notes"
            p.mkdir()
            (p / "README.md").write_text("x", encoding="utf-8")
            (p / "hybrid.md").write_text("---\ndescription: 检索方案\n---\n- hybrid 向量检索与 rerank 对比\n", encoding="utf-8")
            ctxsvc.WIKI, ctxsvc._idx, ctxsvc._idx_at = root, {}, {}
            ctxsvc.EXP = Path(e)
            ctxsvc.MEMVOTE = Path(e) / "none.py"
            calls = []

            def fake_call(cfg, q_clean, prev_hint="", timeout=0.85):
                calls.append((q_clean, prev_hint))
                if q_clean == "停":
                    return "NONE"
                if "hybrud" in q_clean:
                    return "hybrid 向量检索"
                return "hybrid 检索方案"

            with patch.object(ctxsvc, "FORUM", None), \
                    patch.object(ctxsvc, "board", None), \
                    patch.object(ctxsvc, "PROFILE", ""), \
                    patch.object(ctxsvc, "MEMVOTE", Path(e) / "none.py"), \
                    patch.object(ctxsvc, "_rewrite_cfg", return_value={"url": "http://x/v1/chat/completions", "model": "m", "api_key": "", "no_thinking": True}), \
                    patch.object(ctxsvc, "_rewrite_call", fake_call):
                # 1) 预算不足 <0.85s 时跳过改写
                ctxsvc._deadline.at = time.time() + 0.4
                try:
                    ctxsvc._maybe_rewrite("有必要吗", "k:1", "有必要吗", "有必要吗")
                finally:
                    ctxsvc._deadline.at = None
                self.assertEqual(calls, [])

                # 2) 短口令由 no_topic 直接跳过 wiki 命中，无需额外调改写模型
                self.assertTrue(ctxsvc.no_topic("停"))
                out_none = ctxsvc.context({"key": "k:1", "bot": "", "text": "停", "epoch": "e1"})
                self.assertFalse(any(ctxsvc._hit_page(w) for w in out_none["wiki"]), out_none)
                self.assertEqual(calls, [])

                # 3) 英文错词触发改写并同步放宽 need 词表，使 weak_lines 放行命中行
                out_oov = ctxsvc.context({"key": "k:1", "bot": "", "text": "为什么不上 hybrud 向量检索 rerank 对比", "epoch": "e2"})
                self.assertTrue(any("hybrid.md" in w["path"] for w in out_oov["wiki"]), out_oov)
                self.assertEqual(calls[-1][1], "", "已有足够实词只纠错词时不带前轮历史")

                # 4) 短句追问（有效实词 <=3）带前 1 轮极短线索
                ctxsvc.context({"key": "k:2", "bot": "", "text": "hybrid 向量 检索 对比", "epoch": "e2a"})
                ctxsvc.context({"key": "k:2", "bot": "", "text": "有必要吗", "epoch": "e2b"})
                self.assertEqual(calls[-1][0], "有必要吗")
                self.assertIn("hybrid", calls[-1][1])

                # 5) 有效实词 >3 且无错词时跳过改写
                prev_n = len(calls)
                ctxsvc.context({"key": "k:1", "bot": "", "text": "hybrid 向量 检索 对比", "epoch": "e3"})
                self.assertEqual(len(calls), prev_n)

    def test_refresh_error_resets_busy_and_updates_timestamp(self):
        import time
        with tempfile.TemporaryDirectory() as d, tempfile.TemporaryDirectory() as e:
            make_wiki(d)
            root = Path(d)
            ctxsvc.WIKI, ctxsvc._idx, ctxsvc._idx_at = root, {}, {}
            ctxsvc._index(root)
            old_at = time.time() - ctxsvc.TTL - 5
            ctxsvc._idx_at[root] = old_at
            with patch.object(ctxsvc.search, "Index", side_effect=OSError("disk error")):
                ctxsvc._index(root)
                for _ in range(50):
                    if root not in ctxsvc._idx_busy and ctxsvc._idx_at.get(root, 0) > old_at:
                        break
                    time.sleep(0.02)
            self.assertNotIn(root, ctxsvc._idx_busy)
            self.assertGreater(ctxsvc._idx_at[root], old_at)

            ctxsvc.EXP = Path(e)
            ctxsvc._prof, ctxsvc._prof_at, ctxsvc._prof_src = {}, 0.0, None
            log = Path(e) / "push.jsonl"
            log.write_text("[]\n", encoding="utf-8")
            self.assertEqual(ctxsvc._profiles(), {})
            ctxsvc._prof_at = time.time() - ctxsvc.TTL - 5
            with patch.object(ctxsvc, "_compute_profiles", side_effect=RuntimeError("boom")):
                ctxsvc._profiles()
                for _ in range(50):
                    if not ctxsvc._prof_busy:
                        break
                    time.sleep(0.02)
            self.assertFalse(ctxsvc._prof_busy)

    def test_prewarm_builds_index_with_decisions_and_block_pushes(self):
        """定案子索引随主索引一起建、能搜（帖字段齐全）；开工轮推出「已定的方向和做法」块。
        11-30~12-03 子索引漏了 tinv，decisions() 每次报错被吞，这块一次没推出去（#2556）。"""
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            (root / "infra").mkdir()
            (root / "infra" / "README.md").write_text("x", encoding="utf-8")
            (root / "infra" / "proxy.md").write_text(
                "---\nname: proxy\ndescription: 代理一览\n---\n# 代理\n## 关键事实\n- 代理端口固定用 7890，用户定的\n"
                "## 其他\n- 代理端口别的说明在这\n", encoding="utf-8")
            ctxsvc.WIKI, ctxsvc._idx, ctxsvc._idx_at = root, {}, {}
            ctxsvc.prewarm()
            idx = ctxsvc._idx.get(root)
            self.assertIsNotNone(idx)
            self.assertIsNotNone(getattr(idx, "dec", None), "定案子索引应随主索引一起建好")
            pages, hits = ctxsvc.decisions("接手：改代理端口")
            self.assertEqual([h[2] for h in hits], ["- 代理端口固定用 7890，用户定的"])
            items = ctxsvc.decision_items("接手：改代理端口", "k-dec")
            self.assertEqual(len(items), 1)
            self.assertIn("已定的方向和做法", json.dumps(items, ensure_ascii=False))

    def test_pages_prunes_dot_and_readmeless_dirs_same_as_before(self):
        """边走边剪和原先 rglob 全走再筛结果一样：点目录、顶层 bin、没 README 的目录（含其子目录）不进。"""
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            for rel in ("a", "a/b", "bin", ".ingest-archives", ".ingest-archives/x", "a/.hid", "nor", "nor/sub"):
                (root / rel).mkdir()
            for rel in ("a", "a/b", "bin", ".ingest-archives", ".ingest-archives/x", "a/.hid", "nor/sub"):
                (root / rel / "README.md").write_text("x", encoding="utf-8")
            for rel in ("top.md", "a/p.md", "a/b/q.md", "bin/s.md", ".ingest-archives/x/old.md", "a/.hid/h.md",
                        "nor/sub/n.md", "a/.dot.md"):
                (root / rel).write_text("- 一行足够长的内容\n", encoding="utf-8")
            got = [rel for rel, _ in ctxsvc.search._pages(root)]
            self.assertEqual(got, ["a/b/q.md", "a/p.md"])

    def test_rewrite_fixed_instruction_first_message_after(self):
        import scorer_remote
        sent = []

        class Resp:
            def read(self):
                return json.dumps({"choices": [{"message": {"content": "hybrid 检索"}}]}).encode()
            def __enter__(self): return self
            def __exit__(self, *a): return False

        def fake_open(req, timeout=0.85):
            sent.append(json.loads(req.data.decode("utf-8")))
            return Resp()

        with patch.object(scorer_remote, "pool_for", return_value=fake_open):
            out = ctxsvc._rewrite_call({"url": "http://x/v1/chat/completions", "model": "m", "api_key": "", "no_thinking": True},
                                       "有必要吗", "上一轮讨论")
        self.assertEqual(out, "hybrid 检索")
        # 固定指令在前（system），变的消息在后（user）：推理端前缀缓存才复用得上
        self.assertEqual(sent[0]["messages"][0], {"role": "system", "content": ctxsvc._REWRITE_SYS})
        self.assertEqual(sent[0]["messages"][1],
                         {"role": "user", "content": ctxsvc.shared_context_prefix("有必要吗", "上一轮讨论") + "\n检索词："})
        self.assertEqual(sent[0]["chat_template_kwargs"], {"enable_thinking": False})

    def test_rewrite_cfg_allows_logprobs_false_jev(self):
        import os
        with tempfile.TemporaryDirectory() as d:
            jev_path = Path(d) / "jev.json"
            for logprobs in (False, True):
                jev_path.write_text(json.dumps({
                    "url": "http://127.0.0.1:9/v1",
                    "model": "fixture",
                    "api_key": "k",
                    "logprobs": logprobs,
                }), encoding="utf-8")
                with patch.dict(os.environ, {"GATE_JEV": str(jev_path)}, clear=False):
                    os.environ.pop("GATE_REWRITE", None)
                    cfg = ctxsvc._rewrite_cfg()
                    self.assertIsNotNone(cfg, f"logprobs={logprobs} should configure rewrite")
                    self.assertEqual(cfg["url"], "http://127.0.0.1:9/v1/chat/completions")
                with patch.dict(os.environ, {"GATE_JEV": str(jev_path), "GATE_REWRITE": "off"}, clear=False):
                    self.assertIsNone(ctxsvc._rewrite_cfg())


class JsonlStreaming(unittest.TestCase):
    def setUp(self):
        self.old_exp = ctxsvc.EXP
        self.old_prof = (ctxsvc._prof, ctxsvc._prof_at, ctxsvc._prof_src)
        self.old_miss = (ctxsvc._miss, ctxsvc._miss_at)
        self.old_votes = ctxsvc.VOTES
        self.old_datadir = ctxsvc.datadir

    def tearDown(self):
        ctxsvc.EXP = self.old_exp
        ctxsvc._prof, ctxsvc._prof_at, ctxsvc._prof_src = self.old_prof
        ctxsvc._miss, ctxsvc._miss_at = self.old_miss
        ctxsvc.VOTES = self.old_votes
        ctxsvc.datadir = self.old_datadir

    def test_compute_profiles_boundaries_and_isolation(self):
        class FakeIso:
            def isolated_chat_of(self, key, ts=None):
                return key == "discord:iso"

        fake_dd = types_ns(isolator=lambda: FakeIso())
        with tempfile.TemporaryDirectory() as d:
            log = Path(d) / "push.jsonl"
            log.write_text("", encoding="utf-8")
            self.assertEqual(ctxsvc._compute_profiles(log), {})

            rows = [
                json.dumps("not-a-dict"),
                json.dumps({"key": "test:skip", "user": True, "refs": ["proj/a.md:1#aaa"]}),
                json.dumps({"key": "discord:bot", "user": False, "refs": ["proj/a.md:1#aaa"]}),
                json.dumps({"key": "discord:iso", "user": True, "refs": ["iso/a.md:1#aaa"]}),
            ]
            for _ in range(ctxsvc.PROF_MIN):
                rows.append(json.dumps({"key": "discord:p1", "user": True, "refs": ["alpha/doc.md:1#1"]}))
                rows.append(json.dumps({"key": "discord:p2", "user": True, "refs": ["beta/doc.md:1#2"]}))
            log.write_text("\n".join(rows) + "\n\n", encoding="utf-8")
            with patch.object(ctxsvc, "datadir", fake_dd):
                self.assertEqual(ctxsvc._compute_profiles(log), {"discord:p1": ("alpha",), "discord:p2": ("beta",)})

            log.write_text('{"key": "discord:p1"}\n{bad-json\n', encoding="utf-8")
            self.assertEqual(ctxsvc._compute_profiles(log), {})

    def test_compute_profiles_streams_without_full_read(self):
        import tracemalloc
        with tempfile.TemporaryDirectory() as d:
            log = Path(d) / "push.jsonl"
            pad = " " * 1000
            with open(log, "w", encoding="utf-8") as fh:
                for i in range(6000):
                    fh.write(json.dumps({"key": "discord:p1", "user": i < 5, "refs": ["alpha/doc.md:1#1"]}) + pad + "\n")
            file_size = log.stat().st_size
            self.assertGreater(file_size, 6_000_000)

            orig_read_text = Path.read_text

            def forbid_log_read_text(path, *a, **kw):
                if path == log:
                    raise AssertionError("push.jsonl must be streamed, not read_text()")
                return orig_read_text(path, *a, **kw)

            with patch.object(ctxsvc, "datadir", None), patch.object(Path, "read_text", forbid_log_read_text):
                tracemalloc.start()
                try:
                    out = ctxsvc._compute_profiles(log)
                    _, peak = tracemalloc.get_traced_memory()
                finally:
                    tracemalloc.stop()
            self.assertEqual(out, {"discord:p1": ()})  # single channel => excess over global average is 0
            self.assertLess(peak, file_size // 3, f"peak {peak} too high for {file_size}-byte log")

    def test_jsonl_tail_boundaries_and_streaming(self):
        import tracemalloc
        with tempfile.TemporaryDirectory() as d:
            missing = Path(d) / "missing.jsonl"
            self.assertEqual(ctxsvc._jsonl_tail(missing), [])

            empty = Path(d) / "empty.jsonl"
            empty.write_bytes(b"")
            self.assertEqual(ctxsvc._jsonl_tail(empty), [])

            small = Path(d) / "small.jsonl"
            small.write_bytes(b'{"a": 1}\n\xff\xfe{bad\n{"a": 2}\n')
            self.assertEqual(ctxsvc._jsonl_tail(small, nbytes=1024), [{"a": 1}, {"a": 2}])

            mid = Path(d) / "mid.jsonl"
            mid.write_bytes(b'{"first": 0}\n{"second": 1}\n{"third": 2}\n')
            # Seek into the middle of the first line; the partial first line must be skipped.
            self.assertEqual(ctxsvc._jsonl_tail(mid, nbytes=len(mid.read_bytes()) - 4), [{"second": 1}, {"third": 2}])

            large = Path(d) / "large.jsonl"
            filler = b"x" * 200_000
            with open(large, "wb") as fh:
                for i in range(30):
                    fh.write(b"not-json-" + filler + b"\n")
                fh.write(b'{"ok": true}\n')
            window = 6_000_000
            tracemalloc.start()
            try:
                rows = ctxsvc._jsonl_tail(large, nbytes=window)
                _, peak = tracemalloc.get_traced_memory()
            finally:
                tracemalloc.stop()
            self.assertEqual(rows, [{"ok": True}])
            self.assertLess(peak, window // 3, f"peak {peak} too high for {window}-byte tail window")

    def test_corrected_items_missing_log_skips_isolator(self):
        with tempfile.TemporaryDirectory() as d, patch.object(ctxsvc, "store_dir", return_value=Path(d) / "ctx"), \
                patch.object(ctxsvc, "datadir") as dd:
            self.assertEqual(ctxsvc.corrected_items("b", "chat"), [])
            dd.isolator.assert_not_called()

    def test_corrected_items_isolation_error_propagates(self):
        with tempfile.TemporaryDirectory() as d, patch.object(ctxsvc, "store_dir", return_value=Path(d) / "ctx"), \
                patch.object(ctxsvc, "datadir") as dd, patch.object(ctxsvc, "_ingest_mark", return_value=0):
            log = Path(d) / "session_memory" / "corrected.jsonl"
            log.parent.mkdir()
            log.write_text(json.dumps({"bot": "b", "key": "other", "at": 1, "lines": ["x"]}) + "\n", encoding="utf-8")
            dd.isolator.return_value.is_chat_denied.side_effect = OSError("isolation unavailable")
            with self.assertRaisesRegex(OSError, "isolation unavailable"):
                ctxsvc.corrected_items("b", "chat")

    def test_exp_misses_and_corrected_items_stream(self):
        import tracemalloc
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            votes = root / "votes.jsonl"
            pad = " " * 1000
            with open(votes, "w", encoding="utf-8") as fh:
                fh.write('{"by": "outcome", "vote": -1, "corrected": true, "id": "p.md#a"}' + pad + "\n")
                fh.write("{bad-json\n")
                for _ in range(5999):
                    fh.write('{"by": "self", "vote": 1, "id": "p.md#b"}' + pad + "\n")
            file_size = votes.stat().st_size
            self.assertGreater(file_size, 6_000_000)

            corr = root / "session_memory" / "corrected.jsonl"
            corr.parent.mkdir()
            corr.write_text(
                "{bad-json\n"
                + json.dumps({"bot": "b1", "key": "discord:other", "at": 200, "lines": ["keep this"]}) + "\n"
                + json.dumps({"bot": "b1", "key": "discord:self", "at": 200, "lines": ["skip same key"]}) + "\n",
                encoding="utf-8",
            )
            ctxsvc.VOTES = votes
            ctxsvc._miss, ctxsvc._miss_at = {}, 0.0
            ctxsvc.datadir = None
            orig_read_text = Path.read_text

            def forbid_jsonl_read_text(path, *a, **kw):
                if path in (votes, corr):
                    raise AssertionError(f"{path.name} must be streamed, not read_text()")
                return orig_read_text(path, *a, **kw)

            with patch.object(Path, "read_text", forbid_jsonl_read_text), \
                    patch.object(ctxsvc, "store_dir", return_value=root / "ctx"), \
                    patch.object(ctxsvc, "_ingest_mark", return_value=100):
                tracemalloc.start()
                try:
                    misses = ctxsvc.exp_misses()
                    _, peak = tracemalloc.get_traced_memory()
                finally:
                    tracemalloc.stop()
                items = ctxsvc.corrected_items("b1", "discord:self")
            self.assertEqual(misses, {"p.md#a": 1})
            self.assertLess(peak, file_size // 3, f"peak {peak} too high for {file_size}-byte votes log")
            self.assertEqual(len(items), 1)
            self.assertIn("keep this", items[0]["desc"])
            self.assertNotIn("skip same key", items[0]["desc"])


if __name__ == "__main__":
    unittest.main()
