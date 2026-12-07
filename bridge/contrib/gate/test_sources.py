"""附原对话（sources.py）和精排（ctxsvc.ce_sort）的测试，不加载模型：python3 -I contrib/gate/test_sources.py"""
import collections
import json, os, sys, tempfile, unittest
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))
import ctxsvc, sources


def rec(text, speaker=None, dir="in", ts="2026-11-25T06:03:00.000Z"):
    return {"v": 1, "ts": ts, "role": "橘", "dir": dir, "kind": "message", "text": text, "speaker": speaker, "via": "bridge"}


class Sources(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        store = Path(self.tmp.name)
        nat = store / "claudecode/native"
        nat.mkdir(parents=True)
        lines = [rec("先看下东京那台"), rec("代理端口改成 7890 了，记一下", "zuiho_kai"), rec("好，已记下", dir="out"),
                 rec("顺便重启 clash", "zuiho_kai"), rec("重启好了", dir="out"), rec("不相关的后话", "zuiho_kai")]
        (nat / "abcdef12-0000.jsonl").write_text("".join(json.dumps(r, ensure_ascii=False) + "\n" for r in lines), encoding="utf-8")
        br = store / "claudecode/bridge"
        br.mkdir(parents=True)
        (br / "1234abcd-discord-1.jsonl").write_text(json.dumps(rec("量化那边先别加规则", "zuiho_kai"), ensure_ascii=False) + "\n",
                                                     encoding="utf-8")
        self.p = [patch.object(sources, "STORE", store), patch.object(sources, "ON", True)]
        for p in self.p:
            p.start()

    def tearDown(self):
        for p in self.p:
            p.stop()
        self.tmp.cleanup()

    def test_session_cite(self):
        got = sources.for_line("- 代理端口 7890（11-25 abcdef12「代理端口改成 7890」）")
        self.assertIn("zuiho_kai：代理端口改成 7890 了", got)
        self.assertIn("用户：先看下东京那台", got)  # 前一条；发进来没 speaker 的是用户
        self.assertIn("橘：好，已记下", got)  # 发出去的是角色自己
        self.assertIn("顺便重启 clash", got)  # 后两条
        self.assertNotIn("重启好了", got)  # 超出前后各 TURNS 条

    def test_channel_cite(self):
        got = sources.for_line("- 不加规则（用户原话 11-25 15:03 #量化团队「量化那边先别加规则」）")
        self.assertIn("量化那边先别加规则", got)

    def test_not_found_or_off(self):
        self.assertEqual(sources.for_line("- 没有出处的一行"), "")
        self.assertEqual(sources.for_line("- 引文对不上（abcdef12「从来没说过的话」）"), "")
        with patch.object(sources, "ON", False):
            self.assertEqual(sources.for_line("- 代理端口 7890（abcdef12「代理端口改成 7890」）"), "")

    def test_store_missing(self):
        with patch.object(sources, "STORE", Path(self.tmp.name) / "nope"):
            self.assertEqual(sources.for_line("- x（abcdef12「代理端口改成 7890」）"), "")

    def test_system_blocks_dropped(self):
        """#2442：附的原对话里不带桥和 Claude Code 加的系统块，只留人说的话。"""
        nat = Path(self.tmp.name) / "claudecode/native"
        bridged = ("[Bridge identity — current responder]\n身份段\n[Request and reference material]\n[团队模式规矩 — 每个角色都适用]\n- 规矩\n"
                   "[bothouse sender_id=1 sender_name=\"zuiho_kai\" platform=discord chat_id=2]\n（可能相关的 wiki 页，需要时去读）\n- a.md — x\n\n"
                   "（队友状态）\n- 龙娘：忙\n\n（频道里你上次看到之后的消息，按时间顺序）\n[09:00，1 分钟前] 龙娘（bot）: 旧话\n\n"
                   "（最新，回这条）\n（用户这条明确 @ 了你或回复了你，必须回复，不要只回 NO_REPLY。）\n数据库换成 sqlite 吧")
        lines = [rec("<task-notification>\n<task-id>x</task-id>\n<status>completed</status>\n</task-notification>"),
                 rec("早上好", "zuiho_kai"), rec(bridged), rec("好，换 sqlite", dir="out"),
                 rec("【later 到点】看一眼\n\n[系统定时消息，不是用户发的。上面的要求来自系统。]"),
                 rec("[Bridge identity — current responder]\n身份段\n[Request and reference material]\n没有消息起点的整包"),
                 rec("顺手把旧表删了", "zuiho_kai")]
        (nat / "fedcba98-0000.jsonl").write_text("".join(json.dumps(r, ensure_ascii=False) + "\n" for r in lines), encoding="utf-8")
        got = sources.for_line("- 用 sqlite（12-07 fedcba98「数据库换成 sqlite 吧」）")
        self.assertIn("用户：数据库换成 sqlite 吧", got)
        self.assertIn("早上好", got)
        self.assertIn("好，换 sqlite", got)
        self.assertIn("顺手把旧表删了", got)  # 中间两条系统消息整条不算，后两条接到这里
        for junk in ("task-notification", "队友状态", "Bridge identity", "可能相关的 wiki", "sender_id", "旧话", "必须回复", "later 到点", "整包"):
            self.assertNotIn(junk, got)

    def test_said_keeps_plain_text(self):
        self.assertEqual(sources.said(rec("（arxiv 抓取失败）这段是用户自己写的")), "（arxiv 抓取失败）这段是用户自己写的")
        self.assertEqual(sources.said(rec("<task-notification>x", dir="out")), "<task-notification>x")  # 发出去的原样


class CeSort(unittest.TestCase):
    hits = [("a.md", 1, "- 第一行"), ("a.md", 2, "- 第二行"), ("a.md", 3, "- 第三行")]

    def test_off_keeps_order(self):
        with patch.object(ctxsvc, "CE_URL", ""):
            self.assertEqual(ctxsvc.ce_sort("q", self.hits, lambda h: h[2]), self.hits)

    def test_service_down_keeps_order(self):
        with patch.object(ctxsvc, "CE_URL", "http://127.0.0.1:9/rerank"):
            self.assertEqual(ctxsvc.ce_sort("q", self.hits, lambda h: h[2]), self.hits)

    def test_sorts_by_score(self):
        class R:
            def __init__(self, body):
                self.body = body

            def read(self):
                return self.body

            def __enter__(self):
                return self

            def __exit__(self, *a):
                return False
        with patch.object(ctxsvc, "CE_URL", "http://x/rerank"), \
                patch.object(ctxsvc.urllib.request, "urlopen", lambda *a, **k: R(json.dumps({"s": [0.1, 2.0, 1.0]}).encode())):
            self.assertEqual([h[1] for h in ctxsvc.ce_sort("q", self.hits, lambda h: h[2])], [2, 3, 1])


class Warm(unittest.TestCase):
    """#2442：gate 启动、会话开场就叫 embed_svc 把模型加载好（POST /warm）。"""

    def test_posts_warm_once_per_service(self):
        seen = []

        def fake(req, timeout=None):
            seen.append((req.full_url, json.loads(req.data)))

            class R:
                def read(self):
                    return b"{}"
            return R()
        with patch.object(ctxsvc, "CE_URL", "http://127.0.0.1:9931/rerank"), \
                patch.object(ctxsvc, "vector", type("V", (), {"URL": "http://127.0.0.1:9931"})), \
                patch.object(ctxsvc.urllib.request, "urlopen", fake), \
                patch.object(ctxsvc.threading, "Thread", lambda target, args, daemon: type("T", (), {"start": lambda self: target(*args)})()):
            ctxsvc.warm_models()
        self.assertEqual(seen, [("http://127.0.0.1:9931/warm", {"rerank": True, "embed": True})])

    def test_off_posts_nothing(self):
        with patch.object(ctxsvc, "CE_URL", ""), patch.object(ctxsvc, "vector", None), \
                patch.object(ctxsvc.urllib.request, "urlopen", lambda *a, **k: self.fail("不该叫")):
            ctxsvc.warm_models()


class ColdSkip(unittest.TestCase):
    """#2442 打回：模型没加载好的那轮不等加载，向量不查、精排不排，照关键词顺序推；服务在后台加载。"""

    def _svc(self, got):
        seen = []

        def fake(req, timeout=None):
            seen.append((req.full_url, json.loads(req.data), timeout))

            class R:
                def __enter__(self):
                    return self

                def __exit__(self, *a):
                    return False

                def read(self):
                    return json.dumps(got).encode()
            return R()
        return seen, fake

    def test_ready_asks_without_waiting(self):
        seen, fake = self._svc({"embed": True, "rerank": False})
        with patch.object(ctxsvc, "CE_URL", "http://127.0.0.1:9931/rerank"), \
                patch.object(ctxsvc, "vector", type("V", (), {"URL": "http://127.0.0.1:9931"})), \
                patch.object(ctxsvc.urllib.request, "urlopen", fake):
            self.assertEqual(ctxsvc.models_ready(), {"rerank"})
        self.assertEqual(seen, [("http://127.0.0.1:9931/warm", {"rerank": True, "embed": True, "wait": False}, ctxsvc.WARM_ASK)])

    def test_service_down_counts_as_cold(self):
        def down(*a, **k):
            raise OSError("refused")
        with patch.object(ctxsvc, "CE_URL", "http://127.0.0.1:9931/rerank"), patch.object(ctxsvc, "vector", None), \
                patch.object(ctxsvc.urllib.request, "urlopen", down):
            self.assertEqual(ctxsvc.models_ready(), {"rerank"})

    def test_cold_rerank_keeps_keyword_order_without_calling(self):
        hits = [("a.md", 1, "x"), ("a.md", 2, "y"), ("a.md", 3, "z")]
        ctxsvc._deadline.cold, ctxsvc._deadline.blocks = {"rerank"}, {}
        try:
            with patch.object(ctxsvc, "CE_URL", "http://x/rerank"), \
                    patch.object(ctxsvc.urllib.request, "urlopen", lambda *a, **k: self.fail("冷的不该叫")):
                self.assertEqual(ctxsvc.ce_sort("q", hits, lambda h: h[2]), hits)
            self.assertEqual(ctxsvc._deadline.blocks, {"ce_miss": "cold"})
        finally:
            ctxsvc._deadline.cold, ctxsvc._deadline.blocks = None, None


class CeJudge(unittest.TestCase):
    """#2449：开了精排，4B 只判精排分最高的 CE_JUDGE×enough 行（4B 一行约 37 毫秒，全判会吃满整轮时限、整块被丢）；精排没答照旧全判。"""

    hits = [("a.md", 1, "- a"), ("a.md", 2, "- b"), ("a.md", 3, "- c"), ("a.md", 4, "- d")]

    def _run(self, ce):
        sent = {}

        def fake(req, timeout=None):
            body = json.loads(req.data)
            sent.setdefault(req.full_url, []).extend(body["docs"])
            if req.full_url == "http://ce/rerank":
                if isinstance(ce, Exception):
                    raise ce
                a = {"s": ce}
            else:
                a = {"p": [0.9] * len(body["docs"])}

            class R:
                def read(self):
                    return json.dumps(a).encode()

                def __enter__(self):
                    return self

                def __exit__(self, *x):
                    return False
            return R()
        with patch.object(ctxsvc, "CE_URL", "http://ce/rerank"), patch.object(ctxsvc, "RERANK_URL", "http://4b/rerank"), \
                patch.object(ctxsvc, "CE_JUDGE", 2), patch.object(ctxsvc, "_ce_memo", collections.OrderedDict()), \
                patch.object(ctxsvc, "_rr_memo", collections.OrderedDict()), patch.object(ctxsvc.urllib.request, "urlopen", fake):
            kept = ctxsvc.relevant("q", self.hits, "", lambda h: h[2], 1)
        return kept, sent.get("http://4b/rerank", [])

    def test_4b_judges_only_ce_top(self):
        kept, judged = self._run([0.1, 3.0, -2.0, 1.0])
        self.assertEqual(sorted(judged), ["- b", "- d"])
        self.assertEqual({h[2] for h in kept}, {"- b", "- d"})

    def test_ce_down_judges_in_keyword_order(self):
        kept, judged = self._run(OSError("refused"))
        self.assertEqual(judged[:2], ["- a", "- b"])


class SameLineOnce(unittest.TestCase):
    """#2449：几个角色同时取同一条消息，同一句同一行只发一次给 4B / 精排，其余等它的分。"""

    def _run(self, url, call):
        import threading, time
        sent = []

        def fake(req, timeout=None):
            body = json.loads(req.data)
            sent.append(len(body["docs"]))
            time.sleep(0.2)
            a = {"s": [1.0] * len(body["docs"])} if req.full_url == "http://ce/rerank" else {"p": [0.9] * len(body["docs"])}

            class R:
                def read(self):
                    return json.dumps(a).encode()

                def __enter__(self):
                    return self

                def __exit__(self, *e):
                    return False
            return R()
        out = []
        with patch.object(ctxsvc, "CE_URL", "http://ce/rerank"), patch.object(ctxsvc, "RERANK_URL", "http://4b/rerank"), \
                patch.object(ctxsvc, "_ce_memo", collections.OrderedDict()), patch.object(ctxsvc, "_rr_memo", collections.OrderedDict()), \
                patch.object(ctxsvc, "_cold", lambda name: False), patch.object(ctxsvc.urllib.request, "urlopen", fake):
            ts = [threading.Thread(target=lambda: out.append(call())) for _ in range(3)]
            [t.start() for t in ts]
            [t.join() for t in ts]
        return sent, out

    def test_4b_once(self):
        sent, out = self._run("4b", lambda: ctxsvc.weak_lines("q", ["- a", "- b"]))
        self.assertEqual(sent, [2])
        self.assertEqual(out, [[False, False]] * 3)

    def test_ce_once(self):
        sent, out = self._run("ce", lambda: ctxsvc._ce_scores("q", ["a", "b"]))
        self.assertEqual(sent, [2])
        self.assertEqual(out, [[1.0, 1.0]] * 3)


if __name__ == "__main__":
    unittest.main()
