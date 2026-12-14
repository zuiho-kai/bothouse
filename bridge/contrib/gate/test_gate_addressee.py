"""gate.py「没 @ 的消息该归谁」（addressee）的规则测试，不加载模型、不联网：python3 -I contrib/gate/test_gate_addressee.py
测别的版本（如修前的 gate.py）：GATE_PY=<路径> python3 -I contrib/gate/test_gate_addressee.py

用户原话：2026-10-22「核心要区分一下，让jev判断，是给谁回的」；2026-10-23「没艾特他，怎么他在说话」。
假 jev 照真模型的行为挑「最后一位说话的 AI」（真模型 8 个情景全对见 gate.py ADDR_SUFFIX 注释）。"""
import importlib.machinery, importlib.util, json, os, re, sys, tempfile, threading, time, types, unittest
from datetime import datetime, timezone
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

# 中性测试团队，Discord ID 为测试夹具占位值
IDS = {"": "1001", "coder": "1002", "analyst": "1003", "designer": "1004", "reviewer": "1005"}
TEAM = {"lead": {"name": "协调员", "aliases": ["统筹", "领队", "coordinator"], "id": IDS[""]},
        "subs": {"coder": {"name": "码农", "aliases": [], "id": IDS["coder"]},
                 "analyst": {"name": "分析员", "aliases": ["分析", "数据员"], "id": IDS["analyst"]},
                 "designer": {"name": "设计师", "aliases": [], "id": IDS["designer"]},
                 "reviewer": {"name": "审稿员", "aliases": ["复核"], "id": IDS["reviewer"]}}}
CHAT = "discord:999"


def load_gate(config_toml=None, team=None):
    """临时 GATE_SETUP_DIR（不读本机 ~/.cc-connect）+ 假 scorer（GATE_MODEL=fake 走本机打分器那条路，拿到的是假的）。"""
    fake = types.ModuleType("scorer")

    class Scorer:
        def __init__(self, *a, **k):
            pass

        def prepare(self, prompt="", *a, **k):
            return types.SimpleNamespace(prompt=prompt)

    fake.Scorer = Scorer
    sys.modules["scorer"] = fake
    d = Path(tempfile.mkdtemp())
    (d / "gate-team.json").write_text(json.dumps(team or TEAM, ensure_ascii=False), encoding="utf-8")
    if config_toml is not None:
        (d / "config.toml").write_text(config_toml, encoding="utf-8")
    os.environ["GATE_SETUP_DIR"] = str(d)
    os.environ["GATE_LOG"] = str(d / "gate.jsonl")
    os.environ["GATE_MODEL"] = "fake"
    os.environ["BOTHOUSE_DATA_DIR"] = str(d)
    for k in ("GATE_JEV", "GATE_TEAM", "GATE_LEAD_FILE", "GATE_WIKI"):
        os.environ.pop(k, None)
    for m in ("gate", "lead", "ctxsvc"):
        sys.modules.pop(m, None)
    src = os.environ.get("GATE_PY") or str(HERE / "gate.py")
    loader = importlib.machinery.SourceFileLoader("gate", src)
    g = importlib.util.module_from_spec(importlib.util.spec_from_loader("gate", loader))
    sys.modules["gate"] = g
    loader.exec_module(g)
    g._test_data_dir = d
    return g


gate = load_gate()


class BusyGreetingReplay(unittest.TestCase):
    def setUp(self):
        self.saved_sub_task = gate.sub_task
        self.saved_current_task = dict(gate.current_task)
        self.inputs = []

        def score(text):
            self.inputs.append(text)
            # 来源：2026-11-04 普通问候误判的 gate 记录，按 A/B/C/D 原样回放。
            return types.SimpleNamespace(choice=3, probs=[0.248, 0.171, 0.117, 0.464])

        gate.sub_task = types.SimpleNamespace(score=score)

    def tearDown(self):
        gate.sub_task = self.saved_sub_task
        gate.current_task.clear()
        gate.current_task.update(self.saved_current_task)

    def test_greeting_replay_keeps_running_task(self):
        for bot in ("", "coder"):
            for no_insert in (False, True):
                with self.subTest(bot=bot, no_insert=no_insert):
                    gate.current_task[bot, CHAT] = "核对原任务，用户之前说过暂停"
                    req = {"content": "你好", "busy": True, "mentioned": True,
                           "session_key": CHAT, "no_insert": no_insert}
                    action, why, _ = gate.route(req, bot)
                    self.assertEqual(action, "reply", why)
                    self.assertEqual(gate.current_task[bot, CHAT], "核对原任务，用户之前说过暂停")
                    self.assertEqual(self.inputs, [])  # 叫她且忙：只走规则，不问 jev（#2677）

    def test_uncertain_stop_is_not_a_greeting_special_case(self):
        for text in ("早上好", "hello", "继续核对", "这是补充资料", "[replying to 码农: 停]\n接着做"):
            req = {"content": text, "busy": True, "mentioned": True, "session_key": CHAT}
            self.assertEqual(gate.route(req, "coder")[0], "reply")

    def test_explicit_stops_ignore_uncertain_model(self):
        for text in ("停", "暂停！", "STOP", "先别做这个，改做日志检查"):
            req = {"content": text, "busy": True, "mentioned": True, "session_key": CHAT}
            self.assertEqual(gate.route(req, "coder")[0], "abort")
        self.assertEqual(self.inputs, [])

    def test_addressed_busy_never_asks_model(self):  # #2677：叫她且忙，模型怎么判都照 reply，不发 jev 请求
        for choice, probs in ((3, [0.016, 0.011, 0.009, 0.964]), (2, [0.1, 0.1, 0.7, 0.1]), (1, [0.1, 0.7, 0.1, 0.1])):
            for no_insert in (False, True):
                gate.sub_task = types.SimpleNamespace(score=lambda text: self.fail("addressed busy must not ask jev"))
                req = {"busy": True, "session_key": CHAT, "no_insert": no_insert}
                self.assertEqual(gate.busy_action(req, "coder", "请处理这条消息", True)[0], "reply")

    def test_unaddressed_semantic_stop_and_progress_keep_existing_behavior(self):
        cases = [(3, [0.016, 0.011, 0.009, 0.964], False, "abort"),
                 (2, [0.1, 0.1, 0.7, 0.1], False, "insert"),
                 (2, [0.1, 0.1, 0.7, 0.1], True, "abort"),
                 (1, [0.1, 0.7, 0.1, 0.1], True, "insert"),
                 (3, [0.2, 0.2, 0.1, 0.5], True, "context")]
        for choice, probs, no_insert, expected in cases:
            with self.subTest(choice=choice, probs=probs, no_insert=no_insert):
                gate.sub_task = types.SimpleNamespace(score=lambda text: types.SimpleNamespace(choice=choice, probs=probs))
                req = {"busy": True, "session_key": CHAT, "no_insert": no_insert}
                self.assertEqual(gate.busy_action(req, "coder", "请处理这条消息", False)[0], expected)

    def test_unaddressed_uncertain_stop_is_context(self):
        req = {"busy": True, "session_key": CHAT, "no_insert": True}
        gate.current_task["coder", CHAT] = "保留原任务"
        self.assertEqual(gate.busy_action(req, "coder", "其他话题", False)[0], "context")
        self.assertEqual(gate.current_task["coder", CHAT], "保留原任务")


class DSHMembersNotRouted(unittest.TestCase):
    """安装向导登记的 DSH 成员（kind=dsh）不是 Discord 队友：不进 SUBS/NAMES/队友表，lead.py 仍认得她们。"""

    def test_dsh_member_kept_out_of_routing(self):
        saved = {m: sys.modules.get(m) for m in ("gate", "lead", "ctxsvc")}
        team = {"lead": TEAM["lead"], "subs": {**TEAM["subs"], "dsh-claude": {
            "name": "DSH克劳德", "aliases": ["claude"], "id": "claude", "kind": "dsh"}}}
        try:
            g = load_gate(team=team)
            self.assertNotIn("dsh-claude", g.SUBS)
            self.assertNotIn("dsh-claude", g.NAMES)
            self.assertNotIn("DSH克劳德", g.SUB_LIST)
            self.assertEqual(set(g.SUBS), set(TEAM["subs"]))
            self.assertIn("dsh-claude", g.lead.KEYS)
            self.assertEqual(g.lead.member("dsh:claude"), "dsh-claude")
            # 只有一个桥 bot、另有 DSH 成员：仍是「没有队友可让」
            solo = load_gate(team={"lead": TEAM["lead"], "subs": {"dsh-claude": team["subs"]["dsh-claude"]}})
            self.assertEqual(solo.SUBS, {})
        finally:
            for m, mod in saved.items():
                if mod is None:
                    sys.modules.pop(m, None)
                else:
                    sys.modules[m] = mod
class TwoTeams(unittest.TestCase):
    """一份团队文件里两个团队（core/gate_team.go 给另一队的成员写 team）：各认各的主角色，没点名的话只在自己队里判。"""

    def setUp(self):
        self.saved = {m: sys.modules.get(m) for m in ("gate", "lead", "ctxsvc")}
        # 网页那队的主角色和主团队的「码农」同名
        self.g = load_gate(team={"lead": TEAM["lead"], "subs": {
            "a-web": {"name": "码农", "aliases": ["a-web"], "team": "a-web"},
            "web-sub": {"name": "小工", "aliases": [], "team": "a-web"}, **TEAM["subs"]}})

    def tearDown(self):
        for m, mod in self.saved.items():
            if mod is None:
                sys.modules.pop(m, None)
            else:
                sys.modules[m] = mod

    def lead_file(self, key):
        (self.g._test_data_dir / "lead.json").write_text(json.dumps({"lead": key, "at": "2026-12-07T11:33:57Z"}))

    def test_each_team_has_its_own_lead(self):
        lead = self.g.lead
        self.assertEqual([lead.current(b) for b in ("", "coder", "a-web", "web-sub")], ["", "", "a-web", "a-web"])
        self.lead_file("analyst")
        self.assertEqual([lead.current(b) for b in ("", "coder", "a-web", "web-sub")], ["analyst", "analyst", "a-web", "a-web"])
        self.assertIsNone(lead.identity("web-sub"))  # 换的不是她们队的主角色
        self.assertIn("分析员", lead.identity("coder")["desc"])
        self.lead_file("web-sub")
        self.assertEqual([lead.current(b) for b in ("coder", "a-web")], ["", "web-sub"])

    def test_names_resolve_inside_the_team(self):
        g = self.g
        self.assertEqual(g.lead.resolve("码农"), "coder")
        self.assertEqual(g.called_names("码农，看下", "analyst"), {"coder"})
        self.assertEqual(g.called_names("码农，看下", "web-sub"), {"a-web"})
        self.assertEqual(g.called_names("小工，看下", "analyst"), set())
        self.assertEqual(g.split_reply("[replying to 码农: 好]\n嗯嗯", "web-sub")[0], "a-web")

SC = lambda choice, n: types.SimpleNamespace(choice=choice, probs=[0] * n)


class Base(unittest.TestCase):
    REPORT = "【结论】新版宣传片发上来了。@ 不回的修复已经换上，这条发出去十秒后五个 bot 会重启"

    def setUp(self):
        self.calls = []

        def score(text, **k):
            self.calls.append(text)
            m = re.search(r"最后一位说话的 AI：(\S+?)（", text)
            keys = [k for k in gate.lead.KEYS if m and gate.lead.NAME[k] == m.group(1)]
            return SC(gate.lead.KEYS.index(keys[0]) if keys else len(gate.lead.KEYS), 6)

        names = ("addr_task", "recent_messages", "team_recent", "team_online", "named_task", "sub_task", "ADDR_DEADLINE")
        self.saved = {n: getattr(gate, n, None) for n in names}
        self.saved_tasks = dict(gate.tasks)
        self.saved_current = gate.lead.current
        gate.addr_task = types.SimpleNamespace(score=score)
        reply = types.SimpleNamespace(score=lambda *a, **k: SC(2, 4))
        gate.tasks.update({k: reply for k in gate.tasks})
        gate.named_task = types.SimpleNamespace(score=lambda *a, **k: types.SimpleNamespace(choice=0, probs=[1, 0]))
        gate.sub_task = types.SimpleNamespace(score=lambda *a, **k: SC(0, 3))
        gate.team_recent = lambda chat: []
        self.online = set(gate.lead.KEYS)
        gate.team_online = lambda k, chat: k in self.online
        getattr(gate, "_addr_cache", {}).clear()  # getattr：GATE_PY 指向修前的版本时也能跑到断言
        getattr(gate, "_talk", {}).clear()
        gate.current_task.clear()

    def tearDown(self):
        for n, v in self.saved.items():
            setattr(gate, n, v)
        gate.tasks.clear(); gate.tasks.update(self.saved_tasks)
        gate.lead.current = self.saved_current

    def history(self, msgs):
        gate.recent_messages = lambda chat, limit: list(msgs)

    def clear(self):
        getattr(gate, "_addr_cache", {}).clear()

    def all_route(self, content, mentioned=(), **kw):
        self.clear()
        return {b: gate.route({"content": content, "mentioned": b in mentioned, "busy": False,
                               "session_key": CHAT, **kw}, b)[0] for b in gate.lead.KEYS}

    def replied(self, r):
        return [b for b, a in r.items() if a in ("reply", "insert", "abort")]

    def jev_timeout(self, lead_key="analyst"):
        """主角色设成 lead_key，jev 每次都卡过截止（真 jev 的 2.5s 超时、网络慢）。"""
        gate.lead.current = lambda *_: lead_key
        gate.ADDR_DEADLINE = 0.05
        gate.addr_task = types.SimpleNamespace(score=lambda *a, **k: (time.sleep(0.3), SC(5, 6))[1])

    def route_plain(self, text):
        """主角色分析员攒了 24 条没回（gate.jsonl 里抢答那次的样子），协调员正忙，其余空闲。"""
        self.clear()
        return {b: gate.route({"content": text, "mentioned": False, "busy": b == "",
                               "buffered": ["x"] * 24 if b == "analyst" else [], "session_key": CHAT}, b)
                for b in gate.lead.KEYS}


class QuietLead(Base):
    def test_other_addressee_attachments_are_context(self):
        me = gate.lead.KEYS[0]
        other = gate.lead.KEYS[1]
        for content in ('<@123456789012345678> 看这张图', gate.lead.NAME[other] + '，看这份文件'):
            with self.subTest(content=content):
                action, _, _ = gate._decide_lead({'content': content, 'has_images': True, 'has_files': True}, me)
                self.assertEqual(action, 'context')

    def test_buffer_count_does_not_force_a_reply(self):
        gate.tasks[gate.lead.KEYS[0]] = types.SimpleNamespace(score=lambda *a, **k: SC(0, 4))
        action, _, _ = gate._decide_lead({'content': '随手记下', 'buffered': ['随手记下'] * 10}, gate.lead.KEYS[0])
        self.assertEqual(action, 'silent')

    def test_link_count_does_not_force_a_reply(self):
        # 夹具不放网络地址（合并闸门第 1 条）：临时把 gate.URL 换成占位写法，只验「只有链接时，条数再多也不强制回复」这条规则分支。
        # 换成修前的 gate.py（GATE_PY=<旧版本>）会得到 "rule: 3 个链接" 的 reply，这里就会失败。
        saved = gate.URL
        gate.URL = re.compile(r"\blink-\d+\b")
        try:
            action, _, _ = gate._decide_lead({'content': 'link-1 link-2 link-3'}, gate.lead.KEYS[0])
        finally:
            gate.URL = saved
        self.assertEqual(action, 'silent')


class Addressee(Base):
    def test_legacy_lead_file_migrates_once_and_new_file_wins(self):
        self.history([])
        state = gate._test_data_dir / "lead.json"
        legacy = gate._test_data_dir / "gate-lead.json"
        legacy.write_text(json.dumps({"lead": "coordinator"}), encoding="utf-8")
        self.assertEqual(gate.lead.current(), "")
        self.assertEqual(json.loads(state.read_text(encoding="utf-8"))["lead"], "")
        state.write_text(json.dumps({"lead": "coder"}), encoding="utf-8")
        self.assertEqual(gate.lead.current(), "coder")
        state.write_text(json.dumps({"lead": "coordinator"}), encoding="utf-8")
        self.assertEqual(gate.lead.current(), "")

    def test_gate_setup_dir_is_shared_product_data_dir_without_bridge_env(self):
        src = HERE / "lead.py"
        old_setup, old_product = os.environ.get("GATE_SETUP_DIR"), os.environ.pop("BOTHOUSE_DATA_DIR", None)
        try:
            os.environ["GATE_SETUP_DIR"] = str(gate._test_data_dir)
            loader = importlib.machinery.SourceFileLoader("lead_setup_path_test", str(src))
            mod = importlib.util.module_from_spec(importlib.util.spec_from_loader("lead_setup_path_test", loader))
            loader.exec_module(mod)
            mod.configure(TEAM)
            self.assertEqual(mod.LEAD_FILE, gate._test_data_dir / "lead.json")
        finally:
            if old_setup is None:
                os.environ.pop("GATE_SETUP_DIR", None)
            else:
                os.environ["GATE_SETUP_DIR"] = old_setup
            if old_product is not None:
                os.environ["BOTHOUSE_DATA_DIR"] = old_product

    def test_follow_analyst(self):  # 未 @/未点名时不再由 jev 判给历史发言人，仅当前主角色兜底回复
        self.history([(20, "analyst", [], "要我继续查慢的原因吗？"), (300, "", ["analyst"], "先停一下")])
        r = self.all_route("继续查吧")
        self.assertEqual(self.replied(r), [gate.lead.current()], r)
        self.assertEqual({b: a for b, a in r.items() if b != gate.lead.current()},
                         {b: "context" for b in gate.lead.KEYS if b != gate.lead.current()}, r)
        self.assertEqual(self.calls, [])

    def test_unsure_letter_follows_team_size(self):  # 团队几个人就几个选项，下一个字母是「看不出」
        self.assertEqual("".join(gate._addr_options("")[1]), "ABCDEFG")  # 五位成员、看不出、外部AI或他人

    def test_merged_burst_shares_decision(self):  # 没 @ 时非主角色只收上下文，仅当前主角色兜底接话，不调 jev
        self.history([(30, "analyst", [], "要发布吗？")])
        self.clear()
        busy = gate.route({"content": "发吧", "busy": True, "session_key": CHAT}, "analyst")
        idle = gate.route({"content": "等等\n发吧", "parts": [{"content": "等等"}, {"content": "发吧"}],
                           "session_key": CHAT}, "")
        self.assertEqual((busy[0], idle[0]), ("context", "reply"))
        self.assertEqual(self.calls, [])

    def test_mention_and_reply_unchanged(self):  # 有 @、回复某人、点名、命令的消息照旧，不经过 jev
        self.history([(20, "analyst", [], "要我继续查吗？")])
        at_lead = lambda b: ("看看这个", True) if b == "" else (f"<@{IDS['']}> 看看这个", False)
        cases = [lambda b: (f"<@{IDS['coder']}> 看看这个", False) if b != "coder" else ("看看这个", True), at_lead,
                 lambda b: ("[replying to 码农: 第 3 项]\n做吧", False), lambda b: ("码农，帮我看看", False),
                 lambda b: ("/status", False)]
        fake = gate.addr_task
        for case in cases:
            run = lambda: {b: gate.route({"content": case(b)[0], "mentioned": case(b)[1], "session_key": CHAT}, b)[0]
                           for b in gate.lead.KEYS}
            self.clear(); on = run()
            gate.addr_task = None; off = run(); gate.addr_task = fake
            self.assertEqual(on, off, case("")[0])
        self.assertEqual(self.calls, [])

    def test_reply_goes_to_replied_member(self):  # 回复谁的消息就是在跟谁说：只有她回（引用里的名字不算叫别人）
        self.history([])
        self.assertEqual(self.replied(self.all_route("[replying to 码农: 分析员说的那个]\n做吧")), ["coder"])
        self.assertEqual(self.replied(self.all_route("[replying to 领队: 码农写的]\n嗯嗯，可以")), [""])

    def test_burst_mention_then_image(self):  # 「@协调员 这个你怎么看」+图拆两条、合并后图在最后：按文字那条判，只有协调员回，不经 jev
        self.history([(20, "analyst", [], "要我继续查吗？")])
        gate.sub_task = types.SimpleNamespace(score=lambda *a, **k: SC(1, 3))
        self.clear()
        r = {}
        for b in gate.lead.KEYS:
            text = "这个你怎么看" if b == "" else f"<@{IDS['']}> 这个你怎么看"
            r[b] = gate.route({"content": text, "mentioned": b == "", "busy": True, "has_images": True, "session_key": CHAT,
                               "parts": [{"content": text, "mentioned": b == ""}, {"content": "", "mentioned": False}]}, b)[0]
        self.assertEqual(self.replied(r), [""])
        self.assertEqual(self.calls, [])

    def test_attach_only_unaddressed_is_context(self):  # 只发图、没 @：仅主角色 insert，其余只收上下文；空消息无附件全部只收
        self.history([(20, "analyst", [], "截图发我看看？")])
        r = self.all_route("", has_images=True)
        self.assertEqual(r[""], "insert", r)
        self.assertEqual({b: a for b, a in r.items() if b != ""},
                         {b: "context" for b in gate.lead.KEYS if b != ""}, r)
        self.assertEqual(set(self.all_route("").values()), {"context"})
        self.assertEqual(self.calls, [])

    def test_merged_and_single_agree(self):  # 合并与逐条请求：先叫了别的成员时主角色也不抢答，不调 jev
        self.history([(30, "analyst", [], "要发布吗？")])
        for first in ("busy", "idle"):  # 谁先到都一样
            self.clear(); self.calls.clear()
            busy = lambda: gate.route({"content": "发吧", "busy": True, "session_key": CHAT}, "analyst")
            idle = lambda: gate.route({"content": "分析员 等等\n发吧", "busy": False, "session_key": CHAT,
                                       "parts": [{"content": "分析员 等等"}, {"content": "发吧"}]}, "")
            if first == "busy":
                b = busy(); i = idle()
            else:
                i = idle(); b = busy()
            self.assertEqual((b[0], i[0]), ("context", "context"), first)
            self.assertEqual(self.calls, [], first)
        self.clear(); self.calls.clear()
        lid = IDS["coder"]
        merged = gate.route({"content": f"<@{lid}> 看下\n发吧", "session_key": CHAT,
                             "parts": [{"content": f"<@{lid}> 看下"}, {"content": "发吧"}]}, "designer")
        single = gate.route({"content": "发吧", "busy": True, "session_key": CHAT}, "designer")
        self.assertEqual(merged[0], single[0])  # @ 的是码农，设计师两条都只收
        self.assertEqual((merged[0], single[0]), ("context", "context"))
        # 连发前一条 @ 的是码农时，主角色看到 <@coder> 也不抢答
        lead_merged = gate.route({"content": f"<@{lid}> 看下\n发吧", "session_key": CHAT,
                                  "parts": [{"content": f"<@{lid}> 看下"}, {"content": "发吧"}]}, "")
        self.assertEqual(lead_merged[0], "context")
        # 前面那条 @ 的是码农本人：bridge 把连发的 @ 合并进 mentioned，码农照被 @ 的规则回
        r = gate.route({"content": "看下\n发吧", "mentioned": True, "session_key": CHAT,
                        "parts": [{"content": "看下", "mentioned": True}, {"content": "发吧"}]}, "coder")
        self.assertEqual(r[0], "reply")

    def test_self_removal_exact_only(self):  # 去掉本条只删原文相同的一条，历史里是本条子串的旧消息留着
        seen = []
        gate.addr_task = types.SimpleNamespace(score=lambda text, **k: seen.append(text) or SC(5, 6))
        self.history([(1, None, [], "继续查吧"), (10, None, [], "继续"), (20, "analyst", [], "要我继续查吗？")])
        gate._judge_addressee(CHAT, "继续查吧")
        self.assertIn("用户：继续\n", seen[0])
        self.assertNotIn("用户：继续查吧", seen[0])


class Talk(Base):
    """没 @/未点名的消息不再由 jev 判收件人：仅当前主角色兜底，其余成员只收上下文。"""

    def test_unaddressed_attach_not_reply(self):  # 只发图、没 @：主角色走 insert，不记成对话；切主后由新主角色兜底
        self.jev_timeout()
        gate.lead.current = lambda *_: ""
        self.history([])
        self.clear()
        a, why, _ = gate.route({"content": "", "busy": True, "has_images": True, "session_key": CHAT}, "")
        self.assertEqual(a, "insert", why)
        self.assertNotIn(CHAT, gate._talk)
        gate.lead.current = lambda *_: "analyst"
        r = self.route_plain("但是你成片就很正常")
        self.assertEqual(self.replied({b: v[0] for b, v in r.items()}), ["analyst"], r)

    def test_unaddressed_never_calls_model(self):  # 没 @：一次模型都不调，jev 慢或挂着时仅主角色立刻兜底、其余只收
        self.jev_timeout()
        self.history([(20, "analyst", [], "要我继续查吗？")])
        slow = lambda r: types.SimpleNamespace(score=lambda *a, **k: (time.sleep(1.0), r)[1])
        gate.addr_task = slow(SC(gate.lead.KEYS.index("analyst"), 6))
        gate.tasks.update({k: slow(SC(2, 4)) for k in gate.tasks})
        self.clear()
        req = {"content": "那你接着往下看看后端那边的情况，顺手瞧瞧还有哪里不对劲", "busy": False, "session_key": CHAT}
        t = time.time()
        a_lead, why_lead, _ = gate.route(req, "analyst")
        a_sub, why_sub, _ = gate.route(req, "coder")
        took = time.time() - t
        self.assertEqual(a_lead, "reply", why_lead)
        self.assertEqual(a_sub, "context", why_sub)
        self.assertIn("没@", why_sub)
        self.assertLess(took, 0.5, took)  # 一调模型就是 1s，这里不该等


class Stop(Base):
    """她正忙、用户没 @ 她只说一句停止词：jev 判给她或超时兜底给她，都要 abort 打断手上那一轮（用户原话「我说暂停，还要等个40分钟」）。
    词表同 core/gate_local.go:29 localStopWords。"""

    def ask(self, text, busy=True, bot="coder"):
        self.clear()
        return gate.route({"content": text, "mentioned": False, "busy": busy, "session_key": CHAT}, bot)

@unittest.skipIf(sys.version_info < (3, 11), "config.toml 要 tomllib（Python 3.11+）")
class Config(unittest.TestCase):
    """token、用户 ID、team_status_dir 都从 cc-connect 现有的 config.toml 读；bot 认法用团队文件。"""
    TOML = """
[[projects]]
name = "analyst"
team_status_dir = "{team}"
[[projects.platforms]]
type = "discord"
[projects.platforms.options]
token = "sub-token"
allow_from = "42,43"

[[projects]]
name = "coordinator"
team_status_dir = "{team}"
[[projects.platforms]]
type = "discord"
[projects.platforms.options]
token = "${{GATE_TEST_LEAD_TOKEN}}"
allow_from = "42"

[[projects]]
name = "someone-else"
[[projects.platforms]]
type = "discord"
[projects.platforms.options]
token = "not-ours"
allow_from = "*"
"""

    @classmethod
    def setUpClass(cls):
        cls.team = Path(tempfile.mkdtemp())
        os.environ["GATE_TEST_LEAD_TOKEN"] = "lead-token"
        cls.g = load_gate(cls.TOML.format(team=cls.team))
        global gate
        cls.prev, gate = gate, cls.g

    @classmethod
    def tearDownClass(cls):
        global gate
        gate = cls.prev
        os.environ.pop("GATE_TEST_LEAD_TOKEN", None)

    def test_reads_existing_config(self):
        g = self.g
        self.assertEqual(g.TEAM_DIR, self.team)
        self.assertEqual(g.USER_IDS, {"42", "43"})   # 不在团队里的 project 不读
        self.assertEqual(g._discord_token(), "lead-token")  # 主角色优先；${VAR} 从环境变量取

    def test_token_not_cached_on_failure(self):
        g = self.g
        old_cfg, old_tok = g.CC_CONFIG, g._dc["token"]
        try:
            g.CC_CONFIG, g._dc["token"] = Path("/nonexistent-gate-config.toml"), None
            self.assertEqual(g._discord_token(), "")
            self.assertIsNone(g._dc["token"])
        finally:
            g.CC_CONFIG, g._dc["token"] = old_cfg, old_tok

    def test_team_online_reads_status_file(self):  # 真读 <team_status_dir>/<project>.json：过期或没有本频道 → 不在线
        g = self.g
        now = datetime.now(timezone.utc).isoformat()
        stale = datetime.fromtimestamp(time.time() - 120, timezone.utc).isoformat()
        (self.team / "analyst.json").write_text(json.dumps({"project": "analyst", "updated": now, "sessions": [{"key": "discord:999:u1"}]}))
        (self.team / "coder.json").write_text(json.dumps({"project": "coder", "updated": stale, "sessions": [{"key": "discord:999:u1"}]}))
        (self.team / "coordinator.json").write_text(json.dumps({"project": "coordinator", "updated": now, "sessions": [{"key": "discord:111", "busy": True, "task": "写周报"}]}))
        self.assertTrue(g.team_online("analyst", CHAT))
        self.assertFalse(g.team_online("coder", CHAT))   # 超过 60 秒没更新
        self.assertTrue(g.team_online("", CHAT))             # 没有本频道，但她是当前主角色（project 名在 lead 的 aliases 里）
        self.assertFalse(g.team_online("designer", CHAT))  # 没有文件
        self.assertEqual(len(g.team_recent("discord:111")), 1)

    def _status(self, project, age, sessions=()):
        t = datetime.fromtimestamp(time.time() - age, timezone.utc).isoformat()
        (self.team / f"{project}.json").write_text(json.dumps({"project": project, "updated": t, "sessions": list(sessions)}))

    def test_idle_member_still_online(self):  # 2026-11-11 11:23：主角色空闲十分钟以上，sessions 里没本频道（core 只留 10 分钟内的），进程活着
        g = self.g
        g._asked.clear()
        self._status("coordinator", 5)                  # 状态文件新鲜、sessions 空
        self._status("analyst", 5)
        self._status("coder", 120)             # 超过 60 秒没重写：进程没了
        self.assertEqual(g.lead.current(), "")
        self.assertTrue(g.team_online("", CHAT))         # 主角色：收主频道每条消息
        self.assertFalse(g.team_online("analyst", CHAT))  # 副手：没证据收得到本频道
        g._note_asked(CHAT, "analyst")                    # 她为本频道发过 /decide → 收得到
        self.assertTrue(g.team_online("analyst", CHAT))
        self.assertFalse(g.team_online("analyst", "discord:555"))
        g._note_asked(CHAT, "coder")
        self.assertFalse(g.team_online("coder", CHAT))  # 状态文件过期：仍不在线
        old = g.lead.current
        g.lead.current = lambda *_: "coder"
        try:
            self.assertFalse(g.team_online("coder", CHAT))  # 过期的主角色也不在线
        finally:
            g.lead.current = old
        g._asked.clear()

    def test_judged_to_idle_lead_returns_lead(self):  # jev 判给空闲的主角色：返回她，不再「收件人不在线」
        g = self.g
        self._status("coordinator", 5)
        old = g.addr_task
        g.addr_task = types.SimpleNamespace(score=lambda *a, **k: SC(g.lead.KEYS.index(""), 6))
        try:
            msgs = [(600, "", [], "目前看 drama-skills 最适合")]
            self.assertEqual(g._judge_addressee(CHAT, "都装到我win上", msgs)[:2], ("", "jev"))
            self._status("coordinator", 120)
            k, why, _ = g._judge_addressee(CHAT, "都装到我win上", list(msgs))
            self.assertIsNone(k)
            self.assertIn("收件人不在线", why)
        finally:
            g.addr_task = old

    def test_recent_messages_names(self):  # 用户按 allow_from 认；bot 按团队文件 id 认，外部 bot 也保留并区分
        g = self.g
        data = [{"content": "做吧", "author": {"id": "42"}, "timestamp": "2026-10-23T01:00:00.123+00:00"},
                {"content": "路过", "author": {"id": "77", "username": "路人"}},
                {"content": "好了", "author": {"id": "1003", "bot": True}, "mentions": [{"id": "9", "username": "码农", "bot": True}]},
                {"content": "?", "author": {"id": "8", "bot": True, "username": "别家bot"}},
                {"content": "请问", "author": {"id": "42"},
                 "referenced_message": {"author": {"id": "8", "bot": True, "username": "别家bot"}},
                 "mentions": [{"id": "8", "bot": True, "username": "别家bot"}]}]
        old = g._discord_get
        g._discord_get = lambda path: data
        try:
            out = g.recent_messages(CHAT, 10)
        finally:
            g._discord_get = old
        self.assertEqual([(w, to, t) for _, w, to, t in out],
                         [(None, [], "做吧"), ("路人", [], "路过"), ("analyst", ["coder"], "好了"),
                          ("别家bot", [], "?"), (None, ["别家bot"], "请问")])
        self.assertTrue(isinstance(out[3][1], g._ExternalBot))
        self.assertTrue(isinstance(out[4][2][0], g._ExternalBot))


class CoMention(unittest.TestCase):
    """When a message @-mentions multiple team members including the lead, every mentioned member replies directly."""
    LEAD_AT = "@协调员(你) "

    def lead(self, **req):
        return gate._decide_lead(req, "", model=False)[0]

    def test_single_message_lead_and_sub_both_reply(self):
        self.assertEqual(self.lead(content=self.LEAD_AT + f"<@{IDS['coder']}> 帮我算", mentioned=True), "reply")
        self.assertEqual(gate.decide_sub({"content": f"@码农(你) <@{IDS['']}> 帮我算", "mentioned": True}, "coder")[0], "reply")

    def test_lead_only(self):
        self.assertEqual(self.lead(content=self.LEAD_AT + "帮我算", mentioned=True), "reply")

    def test_bot_mentions_lead(self):
        self.assertEqual(self.lead(content=f"【码农】好了 <@{IDS['analyst']}>", mentioned=True, from_bot=True), "reply")

    def test_reply_to_lead(self):
        c = f"[replying to 领队: 要不要做]\n{self.LEAD_AT}<@{IDS['designer']}> 做"
        self.assertEqual(self.lead(content=c, mentioned=True), "reply")

    def test_burst_parts(self):
        both = {"content": self.LEAD_AT + f"<@{IDS['coder']}> 写个 X", "mentioned": True}
        sub_only = {"content": f"<@{IDS['coder']}> 快点"}
        self.assertEqual(self.lead(content="x", mentioned=True, parts=[both, sub_only]), "reply")
        lead_only = {"content": "你盯一下", "mentioned": True}
        self.assertEqual(self.lead(content="x", mentioned=True, parts=[sub_only, lead_only]), "reply")

    def test_switched_lead_co_mention_replies(self):
        self.assertEqual(gate._decide_lead({"content": f"<@{IDS['designer']}> 一起看", "mentioned": True}, "analyst", model=False)[0], "reply")
        self.assertEqual(gate.decide_sub({"content": f"<@{IDS['analyst']}> 一起看", "mentioned": True}, "designer")[0], "reply")

    def test_no_ids_configured(self):
        saved = dict(gate.lead.ID)
        gate.lead.ID.clear()
        try:
            self.assertEqual(self.lead(content=self.LEAD_AT + "<@42> 帮我算", mentioned=True), "reply")
            self.assertEqual(self.lead(content=self.LEAD_AT + "帮我算", mentioned=True), "reply")
        finally:
            gate.lead.ID.update(saved)


class NoConfig(unittest.TestCase):
    def test_no_config_assumes_online(self):  # 没有 config.toml / 没配 team_status_dir：不知道谁在线，按在线算；频道里的人都算用户
        self.assertIsNone(gate.TEAM_DIR)
        self.assertIsNone(gate.USER_IDS)
        self.assertTrue(gate.team_online("analyst", CHAT))


class LeadParse(unittest.TestCase):
    """一句话切主：「你现在是主bot」这类说法以前解析不出来，gate 回 None，切主不生效。"""

    def parse(self, text, me="analyst", mentioned=True, **kw):
        return gate.lead.parse({"mentioned": mentioned, **kw}, text, me)

    def test_is_lead_sentences_switch(self):
        for text in ("你现在是主bot", "你是主bot", "现在你是主bot", "你当主bot", "你现在是主角色",
                     "你是主 AI", "你以后就是主机器人", "你现在是主Bot"):
            with self.subTest(text=text):
                self.assertEqual(self.parse(text), "analyst")

    def test_named_switch_with_bot_noun(self):
        for text in ("分析现在是主bot", "主bot换成分析", "把主bot切到分析", "主AI换成码农"):
            with self.subTest(text=text):
                self.assertIn(self.parse(text, me="", mentioned=False), ("analyst", "coder"))
        self.assertEqual(self.parse("主AI换成码农", me="", mentioned=False), "coder")

    def test_not_a_switch(self):
        for text in ("你是主bot吗", "你是不是主bot", "协调员是主bot", "码农是主bot", "你是主力", "你是主意",
                     "这个主bot是谁", "你是主bot，对吧", "你不是主bot", "你才是主bot", "你又不是主bot"):
            with self.subTest(text=text):
                self.assertIsNone(self.parse(text))

    def test_role_followed_by_more_text_is_not_a_switch(self):
        for text in ("你是主角，我是反派", "你是主bot的跟班", "你是负责人，你说了算"):
            with self.subTest(text=text):
                self.assertIsNone(self.parse(text))
        # 同结构的别名「分析」后接跟班也不应算切主
        self.assertIsNone(self.parse("分析现在是主bot的跟班", me="", mentioned=False))
        self.assertEqual(self.parse("分析现在是主bot", me="", mentioned=False), "analyst")
        for text in ("你现在是主bot", "你是主角色"):
            with self.subTest(text=text):
                self.assertEqual(self.parse(text), "analyst")

    def test_from_bot_never_switches(self):
        self.assertIsNone(self.parse("你现在是主bot", from_bot=True))

    def test_existing_sentences_still_switch(self):
        self.assertEqual(self.parse("你当主角色"), "analyst")
        self.assertEqual(self.parse("你来当主"), "analyst")
        self.assertEqual(self.parse("让码农当主", me="", mentioned=False), "coder")


class PromptTemplates(unittest.TestCase):
    """门闸三份提示词用占位符直接按当前名单与当前主角色填入，不经文本替换。"""

    def _load_isolated(self, team):
        saved = {m: sys.modules.get(m) for m in ("gate", "lead", "ctxsvc")}
        def restore():
            for m, mod in saved.items():
                if mod is None:
                    sys.modules.pop(m, None)
                else:
                    sys.modules[m] = mod
        self.addCleanup(restore)
        return load_gate(team=team)

    def test_neutral_roster_has_no_legacy_names_or_placeholders(self):
        team = {
            "lead": {"name": "星河", "aliases": []},
            "subs": {"b": {"name": "青松", "aliases": []}, "c": {"name": "流云", "aliases": []}},
        }
        g = self._load_isolated(team)
        all_prompts = [g.PROMPT, g.SUB_PROMPT, g.NAMED_PROMPT, *(t.prompt for t in g.tasks.values())]
        for text in all_prompts:
            for legacy in ("橘", "龙娘", "鲸鱼娘", "彩虹猫"):
                self.assertNotIn(legacy, text)
            for placeholder in ("{lead}", "{others}", "{members}"):
                self.assertNotIn(placeholder, text)
        self.assertIn("你是群聊里「星河」", g.PROMPT)
        self.assertIn("群里还有青松、流云。", g.PROMPT)
        self.assertIn("群里还有星河、青松、流云；", g.SUB_PROMPT)
        self.assertIn("群里有星河、青松、流云和用户。", g.NAMED_PROMPT)
        self.assertIn("你是群聊里「青松」", g.tasks["b"].prompt)
        self.assertIn("群里还有星河、流云。", g.tasks["b"].prompt)

    def test_substring_lead_name_not_corrupted(self):
        # 场景 1：切到「猫」当主角色时，主角色名是队友「大猫」名字的一部分；旧实现先替换 SUB_LIST 再替换 LEAD 会毁成「大大猫」
        g1 = self._load_isolated({"lead": {"name": "大猫"}, "subs": {"cat": {"name": "猫"}}})
        self.assertIn("你是群聊里「大猫」", g1.tasks[""].prompt)
        self.assertIn("群里还有猫。", g1.tasks[""].prompt)
        self.assertIn("你是群聊里「猫」", g1.tasks["cat"].prompt)
        self.assertIn("群里还有大猫。", g1.tasks["cat"].prompt)
        self.assertNotIn("大大猫", g1.tasks["cat"].prompt)

        # 场景 2：主角色名「C」既是队友「C酱」名字的一部分，又与提示词选项字母重合；旧实现会把「C 回复：」错换成「C酱 回复：」
        g2 = self._load_isolated({"lead": {"name": "C"}, "subs": {"cj": {"name": "C酱"}}})
        self.assertIn("你是群聊里「C酱」", g2.tasks["cj"].prompt)
        self.assertIn("群里还有C。", g2.tasks["cj"].prompt)
        self.assertIn("\nC 回复：用户在等C酱回话", g2.tasks["cj"].prompt)


class ExternalBotRouting(Base):
    """外部对象/机器人防循环/点名他人的消息保留上下文不抢答；普通未点名真人消息仅当前主角色兜底且不调 jev。"""

    def test_external_and_bot_boundaries_stay_context(self):
        gate.lead.current = lambda *_: ""
        # 1. 机器人消息（含外部 AI）未叫成员：全员只收，防止循环互触发
        r_bot = self.all_route("我这边也看下", from_bot=True)
        self.assertEqual(r_bot, {b: "context" for b in gate.lead.KEYS}, r_bot)
        # 2. addressed_other 或 @ 外部对象：全员只收
        r_other = self.all_route("需不需要加白名单？", addressed_other=True)
        self.assertEqual(r_other, {b: "context" for b in gate.lead.KEYS}, r_other)
        r_ext_at = self.all_route("<@999999> 需不需要加白名单？")
        self.assertEqual(r_ext_at, {b: "context" for b in gate.lead.KEYS}, r_ext_at)
        # 3. 普通未点名真人消息：不调 jev / recent_messages，仅主角色回复
        self.jev_timeout(lead_key="")
        r_plain = self.route_plain("需不需要加白名单？")
        self.assertEqual(self.replied({b: v[0] for b, v in r_plain.items()}), [""], r_plain)
        self.assertEqual(self.calls, [])


class LeadFallbackRouting(Base):
    """未 @/未点名消息的主角色兜底、切主跟随、点名不抢答与边界行为。"""

    def test_lead_switch_shifts_unaddressed_fallback(self):
        state = gate._test_data_dir / "lead.json"
        try:
            state.write_text(json.dumps({"lead": ""}), encoding="utf-8")
            r1 = self.all_route("帮我看下当前进度")
            self.assertEqual(self.replied(r1), [""], r1)
            state.write_text(json.dumps({"lead": "coder"}), encoding="utf-8")
            r2 = self.all_route("帮我看下当前进度")
            self.assertEqual(self.replied(r2), ["coder"], r2)
            # 切主后明确 @ 原主角色，由原主角色回复，新主角色不抢答
            r3 = {b: gate.route({"content": "看下这个" if b == "" else f"<@{IDS['']}> 看下这个",
                                 "mentioned": b == "", "session_key": CHAT}, b)[0]
                  for b in gate.lead.KEYS}
            self.assertEqual(self.replied(r3), [""], r3)
            self.assertEqual(self.calls, [])
        finally:
            if state.exists():
                state.unlink()

    def test_calling_teammate_keeps_lead_silent(self):
        for builder in (
            lambda b: ("帮我看看" if b == "coder" else f"<@{IDS['coder']}> 帮我看看", b == "coder"),
            lambda b: ("码农，帮我看看", False),
            lambda b: ("[replying to 码农: 上一条]\n继续", False),
        ):
            r = {b: gate.route({"content": builder(b)[0], "mentioned": builder(b)[1], "session_key": CHAT}, b)[0]
                 for b in gate.lead.KEYS}
            self.assertEqual(self.replied(r), ["coder"], r)
        # 句中仅提及队友姓名而非行首点名，由主角色兜底
        r_mid = self.all_route("码农刚才写的逻辑有点怪")
        self.assertEqual(self.replied(r_mid), [""], r_mid)
        self.assertEqual(self.calls, [])

    def test_busy_lead_unaddressed_stop_and_insert(self):
        for stop_text in ("暂停", "先别做这个，改做日志检查"):
            a, why, _ = gate.route({"content": stop_text, "busy": True, "session_key": CHAT}, "")
            self.assertEqual(a, "abort", (stop_text, why))
        a2, why2, _ = gate.route({"content": "顺便多记一行日志", "busy": True, "session_key": CHAT}, "")
        self.assertEqual(a2, "reply", why2)
        self.assertEqual(self.calls, [])

    def test_channel_isolation_and_burst_from_bot_guard(self):
        old_denied = gate.datadir.is_chat_denied
        try:
            gate.datadir.is_chat_denied = lambda bot, key: key == "discord:isolated"
            self.assertEqual(gate.route({"content": "在吗", "session_key": "discord:isolated"}, "")[0], "context")
            self.assertEqual(gate.route({"content": "在吗", "session_key": CHAT}, "")[0], "reply")
        finally:
            gate.datadir.is_chat_denied = old_denied
        # 连发键片来自机器人且未叫成员时，主角色同样不兜底
        r_burst_bot = gate.route({"content": "收到", "parts": [{"content": "收到", "from_bot": True}],
                                  "session_key": CHAT}, "")
        self.assertEqual(r_burst_bot[0], "context", r_burst_bot)

class DiscordProxyAndTimeout(unittest.TestCase):
    """_discord_get_sync 应读取 Discord 代理或环境代理，并在重连时受剩余 DISCORD_DEADLINE 约束。"""

    def test_proxy_from_discord_options_and_tunnel(self):
        import socket
        toml = """
[[projects]]
name = "coordinator"
[[projects.platforms]]
type = "discord"
[projects.platforms.options]
token = "bot-tok"
proxy = "http://127.0.0.1:{port}"
proxy_username = "u1"
proxy_password = "p1"
"""
        srv = socket.socket()
        srv.settimeout(3)
        srv.bind(("127.0.0.1", 0))
        srv.listen(1)
        port = srv.getsockname()[1]
        seen = []

        def serve():
            c, _ = srv.accept()
            seen.append(c.recv(2048).decode("utf-8", "replace"))
            c.sendall(b"HTTP/1.1 502 Bad Gateway\r\n\r\n")
            c.close()

        t = threading.Thread(target=serve, daemon=True)
        t.start()
        saved = {m: sys.modules.get(m) for m in ("gate", "lead", "ctxsvc")}
        try:
            g = load_gate(config_toml=toml.format(port=port))
            self.assertEqual(g._discord_proxy(), f"http://u1:p1@127.0.0.1:{port}")
            self.assertIsNone(g._discord_get_sync("/channels/1/messages?limit=1"))
        finally:
            t.join(2)
            srv.close()
            for m, mod in saved.items():
                if mod is None:
                    sys.modules.pop(m, None)
                else:
                    sys.modules[m] = mod
        self.assertEqual(len(seen), 1)
        self.assertIn("CONNECT discord.com:443 HTTP/1.", seen[0])
        self.assertIn("Proxy-Authorization: Basic ", seen[0])

    def test_proxy_from_env_and_no_proxy_bypass(self):
        old_https = os.environ.get("HTTPS_PROXY")
        old_no = os.environ.get("NO_PROXY")
        saved = {m: sys.modules.get(m) for m in ("gate", "lead", "ctxsvc")}
        try:
            os.environ["HTTPS_PROXY"] = "http://127.0.0.1:7897"
            os.environ["NO_PROXY"] = "localhost,127.0.0.1"
            g = load_gate(config_toml="")
            self.assertEqual(g._discord_proxy(), "http://127.0.0.1:7897")
            os.environ["NO_PROXY"] = "discord.com"
            self.assertEqual(g._discord_proxy(), "")
        finally:
            if old_https is None:
                os.environ.pop("HTTPS_PROXY", None)
            else:
                os.environ["HTTPS_PROXY"] = old_https
            if old_no is None:
                os.environ.pop("NO_PROXY", None)
            else:
                os.environ["NO_PROXY"] = old_no
            for m, mod in saved.items():
                if mod is None:
                    sys.modules.pop(m, None)
                else:
                    sys.modules[m] = mod

    def test_socks5_tunnel_handshake_and_error(self):
        import socket
        srv = socket.socket()
        srv.settimeout(3)
        srv.bind(("127.0.0.1", 0))
        srv.listen(1)
        port = srv.getsockname()[1]
        seen = []

        def serve():
            c, _ = srv.accept()
            seen.append(c.recv(64))
            c.sendall(b"\x05\x00")
            seen.append(c.recv(64))
            c.sendall(b"\x05\x01\x00\x01\x00\x00\x00\x00\x00\x00")  # general SOCKS failure
            c.close()

        t = threading.Thread(target=serve, daemon=True)
        t.start()
        try:
            with self.assertRaises(OSError):
                gate._open_discord_conn(f"socks5://127.0.0.1:{port}", 2.0)
        finally:
            t.join(2)
            srv.close()
        self.assertEqual(seen[0], b"\x05\x01\x00")
        self.assertEqual(seen[1], b"\x05\x01\x00\x03\x0bdiscord.com\x01\xbb")

    def test_https_proxy_rejected_without_plaintext_connect(self):
        import socket
        srv = socket.socket()
        srv.settimeout(0.1)
        srv.bind(("127.0.0.1", 0))
        srv.listen(1)
        port = srv.getsockname()[1]
        accepted = []
        stop = threading.Event()

        def serve():
            while not stop.is_set():
                try:
                    c, _ = srv.accept()
                except TimeoutError:
                    continue
                except OSError:
                    break
                accepted.append(c.recv(1024))
                c.close()

        t = threading.Thread(target=serve, daemon=True)
        t.start()
        try:
            with self.assertRaises(OSError):
                gate._open_discord_conn(f"https://u1:p1@127.0.0.1:{port}", 1.0)

            toml = f"""
[[projects]]
name = "coordinator"
[[projects.platforms]]
type = "discord"
[projects.platforms.options]
token = "bot-tok"
proxy = "https://127.0.0.1:{port}"
proxy_username = "u1"
proxy_password = "p1"
"""
            saved = {m: sys.modules.get(m) for m in ("gate", "lead", "ctxsvc")}
            try:
                g = load_gate(config_toml=toml)
                self.assertIsNone(g._discord_get_sync("/channels/1/messages?limit=1"))
            finally:
                for m, mod in saved.items():
                    if mod is None:
                        sys.modules.pop(m, None)
                    else:
                        sys.modules[m] = mod
        finally:
            stop.set()
            t.join(2)
            srv.close()
        self.assertEqual(accepted, [])

    def test_socks5_fragmented_handshake_succeeds_across_atyp(self):
        import socket
        import ssl

        cases = [
            (None, None, b"\x05\x00", None, b"\x05\x00\x00\x01\x7f\x00\x00\x01\x01\xbb"),
            ("u1", "p1", b"\x05\x02", b"\x01\x00", b"\x05\x00\x00\x03\x07example\x01\xbb"),
            (None, None, b"\x05\x00", None, b"\x05\x00\x00\x04" + b"\x00" * 16 + b"\x01\xbb"),
        ]
        for user, pwd, greeting, auth_reply, connect_reply in cases:
            with self.subTest(user=user, atyp=connect_reply[3]):
                srv = socket.socket()
                srv.settimeout(3)
                srv.bind(("127.0.0.1", 0))
                srv.listen(1)
                port = srv.getsockname()[1]
                seen = []

                def serve(s=srv, g_rep=greeting, a_rep=auth_reply, c_rep=connect_reply):
                    c, _ = s.accept()
                    try:
                        seen.append(c.recv(64))
                        for b in g_rep:
                            c.sendall(bytes([b]))
                            time.sleep(0.002)
                        if a_rep is not None:
                            seen.append(c.recv(64))
                            for b in a_rep:
                                c.sendall(bytes([b]))
                                time.sleep(0.002)
                        seen.append(c.recv(64))
                        for b in c_rep:
                            c.sendall(bytes([b]))
                            time.sleep(0.002)
                        # 验证客户端完整消费了 SOCKS5 bound address，不会把残余字节留给 TLS
                        c.sendall(b"TLS_READY")
                        c.shutdown(socket.SHUT_WR)
                    finally:
                        c.close()

                t = threading.Thread(target=serve, daemon=True)
                t.start()
                captured = []

                class FakeCtx:
                    def wrap_socket(self, sock, server_hostname=None):
                        captured.append((server_hostname, sock.recv(64)))
                        return sock

                old_ctx = gate.ssl.create_default_context
                gate.ssl.create_default_context = lambda *a, **k: FakeCtx()
                try:
                    proxy = f"socks5://{user}:{pwd}@127.0.0.1:{port}" if user is not None else f"socks5://127.0.0.1:{port}"
                    conn = gate._open_discord_conn(proxy, 2.0)
                    conn.sock.close()
                finally:
                    gate.ssl.create_default_context = old_ctx
                    t.join(2)
                    srv.close()
                self.assertEqual(captured, [("discord.com", b"TLS_READY")])
                if user is not None:
                    self.assertEqual(seen[0], b"\x05\x02\x00\x02")
                    self.assertEqual(seen[1], b"\x01\x02u1\x02p1")
                    self.assertEqual(seen[2], b"\x05\x01\x00\x03\x0bdiscord.com\x01\xbb")
                else:
                    self.assertEqual(seen[0], b"\x05\x01\x00")
                    self.assertEqual(seen[1], b"\x05\x01\x00\x03\x0bdiscord.com\x01\xbb")

    def test_retry_does_not_exceed_discord_deadline(self):
        old_deadline = gate.DISCORD_DEADLINE
        old_open = gate._open_discord_conn
        old_tok = gate._dc["token"]
        old_conn = gate._dc["conn"]
        old_proxy = gate._dc["proxy"]
        gate.DISCORD_DEADLINE = 0.25
        gate._dc["token"] = "tok"
        gate._dc["proxy"] = ""

        class SlowStaleConn:
            sock = None
            timeout = 0.25

            def request(self, *a, **k):
                time.sleep(0.27)  # 超过 DISCORD_DEADLINE，确保 attempt=0 失败后不再开新连接重连
                raise ConnectionResetError("stale")

            def close(self):
                pass

        gate._dc["conn"] = SlowStaleConn()
        opened = []
        gate._open_discord_conn = lambda proxy, timeout: opened.append(timeout) or SlowStaleConn()
        try:
            t0 = time.monotonic()
            res = gate._discord_get_sync("/channels/1/messages?limit=1")
            elapsed = time.monotonic() - t0
        finally:
            gate.DISCORD_DEADLINE = old_deadline
            gate._open_discord_conn = old_open
            gate._dc["token"] = old_tok
            gate._dc["conn"] = old_conn
            gate._dc["proxy"] = old_proxy
        self.assertIsNone(res)
        self.assertLess(elapsed, 0.5)
        self.assertEqual(opened, [])


if __name__ == "__main__":
    unittest.main()
