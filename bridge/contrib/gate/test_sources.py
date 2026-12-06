"""附原对话（sources.py）和精排（ctxsvc.ce_sort）的测试，不加载模型：python3 -I contrib/gate/test_sources.py"""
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


if __name__ == "__main__":
    unittest.main()
