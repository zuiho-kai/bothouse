"""jev 出错（HTTP 404）时，被 @ 与未点名主角色兜底均按规则决策，不依赖 jev。"""
import json
import os
import sys
import threading
import unittest
import urllib.request
from http.server import ThreadingHTTPServer
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))
from test_gate_addressee import load_gate


def jev_404(*a, **k):
    raise ValueError("jev: HTTP 404")


class JevErrorFallback(unittest.TestCase):
    def setUp(self):
        self.env = patch.dict(os.environ)
        self.env.start()
        self.addCleanup(self.env.stop)
        saved = {m: sys.modules.get(m) for m in ("gate", "lead", "ctxsvc")}

        def restore():
            for name, mod in saved.items():
                if mod is None:
                    sys.modules.pop(name, None)
                else:
                    sys.modules[name] = mod
        self.addCleanup(restore)
        self.g = load_gate(team={"lead": {"name": "Lead"}, "subs": {"grok": {"name": "Grok", "id": "222"}}})
        for name in ("judge", "recent_messages"):
            p = patch.object(self.g, name, side_effect=jev_404)
            p.start()
            self.addCleanup(p.stop)
        for t in [*self.g.tasks.values(), self.g.tier_task, self.g.named_task, self.g.sub_task]:  # 每个打分任务都像 jev 404 一样报错
            p = patch.object(t, "score", side_effect=jev_404, create=True)
            p.start()
            self.addCleanup(p.stop)
        self.srv = ThreadingHTTPServer(("127.0.0.1", 0), self.g.H)
        th = threading.Thread(target=self.srv.serve_forever, daemon=True)
        th.start()
        self.addCleanup(lambda: (self.srv.shutdown(), self.srv.server_close(), th.join(timeout=5)))

    def post(self, bot, body):
        req = urllib.request.Request(f"http://127.0.0.1:{self.srv.server_port}/decide?bot={bot}",
                                     json.dumps(body).encode(), {"Content-Type": "application/json"})
        with urllib.request.urlopen(req, timeout=10) as r:
            return json.loads(r.read())

    def test_sub_mentioned_busy_replies(self):
        got = self.post("grok", {"content": "你看下这个", "mentioned": True, "busy": True, "session_key": "discord:1:2"})
        self.assertEqual(got["action"], "reply", got)
        self.assertIn("busy rule", got["reason"])

    def test_sub_private_busy_replies(self):
        got = self.post("grok", {"content": "你看下这个", "private": True, "busy": True, "session_key": "discord:1:2"})
        self.assertEqual(got["action"], "reply", got)

    def test_sub_not_mentioned_stays_context(self):
        got = self.post("grok", {"content": "大家觉得呢", "mentioned": False, "busy": True, "session_key": "discord:1:2"})
        self.assertEqual(got["action"], "context", got)

    def test_lead_mentioned_busy_replies(self):
        got = self.post("", {"content": "你看下这个", "mentioned": True, "busy": True, "session_key": "discord:1:2"})
        self.assertEqual(got["action"], "reply", got)

    def test_mentioned_idle_replies_with_task_tier(self):
        for bot in ("grok", ""):
            got = self.post(bot, {"content": "这个东西合不合理呢说说看吧", "mentioned": True, "busy": False, "session_key": "discord:1:2"})
            self.assertEqual((got["action"], got.get("tier")), ("reply", "task"), got)

    def test_mentioned_busy_tier_task(self):
        got = self.post("grok", {"content": "这个东西合不合理呢说说看吧", "mentioned": True, "busy": True, "session_key": "discord:1:2"})
        self.assertEqual((got["action"], got.get("tier")), ("reply", "task"), got)

    def test_unmentioned_never_calls_model(self):
        # 没 @：主角色兜底回复、非主角色只收，均不调 jev
        for busy in (False, True):
            got_sub = self.post("grok", {"content": "这个怎么办？", "busy": busy, "session_key": "discord:1:2"})
            self.assertEqual(got_sub["action"], "context", (busy, got_sub))
            got_lead = self.post("", {"content": "这个怎么办？", "busy": busy, "session_key": "discord:1:2"})
            self.assertEqual(got_lead["action"], "reply", (busy, got_lead))
        self.g.judge.assert_not_called()
        self.g.recent_messages.assert_not_called()

    def test_unmentioned_switch_and_boundaries_over_http(self):
        # 切换主角色后未点名跟随新主角色；from_bot / addressed_other 维持只收；忙时未点名停止词直接 abort
        self.g.lead.set_lead("grok")
        try:
            self.assertEqual(self.post("grok", {"content": "这个怎么办？", "session_key": "discord:1:2"})["action"], "reply")
            self.assertEqual(self.post("", {"content": "这个怎么办？", "session_key": "discord:1:2"})["action"], "context")
            self.assertEqual(self.post("grok", {"content": "停", "busy": True, "session_key": "discord:1:2"})["action"], "abort")
            self.assertEqual(self.post("grok", {"content": "我完了", "from_bot": True, "session_key": "discord:1:2"})["action"], "context")
            self.assertEqual(self.post("grok", {"content": "问下别人", "addressed_other": True, "session_key": "discord:1:2"})["action"], "context")
        finally:
            self.g.lead.set_lead("")
        self.g.judge.assert_not_called()
        self.g.recent_messages.assert_not_called()

    def test_named_at_line_start_still_replies(self):
        got = self.post("grok", {"content": "Grok，帮我看下", "busy": True, "session_key": "discord:1:2"})
        self.assertEqual(got["action"], "reply", got)

    def test_stop_word_still_aborts(self):
        got = self.post("grok", {"content": "停", "mentioned": True, "busy": True, "session_key": "discord:1:2"})
        self.assertEqual(got["action"], "abort", got)

    def test_error_fallback_rule(self):
        f = self.g.error_fallback
        self.assertEqual(f({"mentioned": True}, "grok"), "reply")
        self.assertEqual(f({"private": True}, "grok"), "reply")
        self.assertEqual(f({"private": True, "from_bot": True}, "grok"), "context")
        self.assertEqual(f({}, "grok"), "context")
        self.assertEqual(f({}, ""), "reply")




class JevOkBusyRule(unittest.TestCase):
    """#2677 返工：jev 正常时，被 @ 且忙、不是停止词 → reply，不发 jev 请求；停止词 → abort。"""
    def setUp(self):
        saved = {m: sys.modules.get(m) for m in ("gate", "lead", "ctxsvc")}
        self.addCleanup(lambda: [sys.modules.pop(n, None) if m is None else sys.modules.__setitem__(n, m) for n, m in saved.items()])
        self.g = load_gate(team={"lead": {"name": "Lead"}, "subs": {"grok": {"name": "Grok", "id": "222"}}})
        self.calls = []

        def stop(*a, **k):  # jev 正常、且会判「要她停」：被叫时若还问它，结果就成 abort
            self.calls.append(a)
            from types import SimpleNamespace
            return SimpleNamespace(choice=3, probs=[0, 0, 0, 1])
        for t in [*self.g.tasks.values(), self.g.named_task, self.g.sub_task]:
            p = patch.object(t, "score", side_effect=stop, create=True)
            p.start()
            self.addCleanup(p.stop)

    def test_mentioned_busy_replies_without_jev(self):
        for bot in ("grok", ""):
            for no_insert in (False, True):
                req = {"content": "你看下这个", "mentioned": True, "busy": True, "no_insert": no_insert, "session_key": "discord:1:2"}
                action, why, _ = self.g.route(req, bot)[:3]
                self.assertEqual(action, "reply", why)
        self.assertEqual(self.calls, [])

    def test_mentioned_busy_stop_words_abort(self):
        for text in ("暂停", "停一下！", "Grok，暂停", "先别做这个，改做日志检查"):
            req = {"content": text, "mentioned": True, "busy": True, "session_key": "discord:1:2"}
            self.assertEqual(self.g.route(req, "grok")[0], "abort", text)
        self.assertEqual(self.calls, [])

if __name__ == "__main__":
    unittest.main()
