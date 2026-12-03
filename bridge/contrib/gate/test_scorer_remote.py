"""jev 打分器和 gate 选打分器的顺序（假接口，不联网、不加载模型）：python3 -I contrib/gate/test_scorer_remote.py"""
import contextlib, importlib, io, json, math, os, sys, tempfile, types, unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import scorer_remote as sr  # noqa: E402


class FakeResp(io.BytesIO):
    def __enter__(self):
        return self

    def __exit__(self, *a):
        return False


def opener_with(top):
    seen = {}

    def op(req, timeout=None):
        seen["body"] = json.loads(req.data)
        seen["auth"] = req.headers.get("Authorization")
        return FakeResp(json.dumps({"choices": [{"logprobs": {"content": [{"top_logprobs": top}]}}]}).encode())
    return op, seen


class T(unittest.TestCase):
    def test_probs_from_top_logprobs(self):
        op, seen = opener_with([{"token": "B", "logprob": math.log(0.6)}, {"token": " A", "logprob": math.log(0.3)}, {"token": "x", "logprob": -5}])
        s = sr.RemoteScorer({"url": "http://m/v1/", "model": "qwen", "api_key": "k"}, opener=op)
        sc = s.prepare("问题", ["A", "B", "C"], prefill="答案：").score("消息")
        self.assertEqual(sc.choice, 1)
        self.assertAlmostEqual(sc.probs[0] + sc.probs[1], 1.0, places=2)
        self.assertEqual(sc.probs[2], 0.0)
        self.assertEqual(seen["body"]["max_tokens"], 1)
        self.assertTrue(seen["body"]["logprobs"])
        self.assertEqual(seen["auth"], "Bearer k")

    def test_no_option_or_error_raises_valueerror(self):
        op, _ = opener_with([{"token": "hello", "logprob": -0.1}])
        with self.assertRaises(ValueError):
            sr.RemoteScorer({"url": "http://m/v1"}, opener=op).prepare("", ["A", "B"]).score("x")

        def boom(*a, **k):
            raise TimeoutError()
        with self.assertRaises(ValueError):
            sr.RemoteScorer({"url": "http://m/v1"}, opener=boom).prepare("", ["A", "B"]).score("x")

    def test_adapts_to_server_limits_and_turns_thinking_off(self):
        import urllib.error
        bodies = []

        def op(req, timeout=None):
            body = json.loads(req.data)
            bodies.append(body)
            if body["top_logprobs"] > 11:
                raise urllib.error.HTTPError(req.full_url, 400, "Bad Request", {}, io.BytesIO(b'{"error": "top_logprobs must be at most 11"}'))
            return FakeResp(json.dumps({"choices": [{"logprobs": {"content": [{"top_logprobs": [{"token": "A", "logprob": -0.1}]}]}}]}).encode())
        s = sr.RemoteScorer({"url": "http://m/v1", "model": "qwen3-0.6b"}, opener=op)
        sc = s.prepare("问题", ["A", "B", "C"]).score("x")
        self.assertEqual(sc.choice, 0)
        self.assertEqual([b["top_logprobs"] for b in bodies], [20, 11])
        self.assertEqual(bodies[0]["chat_template_kwargs"], {"enable_thinking": False})
        self.assertEqual(s.top, 11)  # remembered for the next call

    def test_uses_params_from_jev_json(self):
        op, seen = opener_with([{"token": "B", "logprob": -0.1}])
        s = sr.RemoteScorer({"url": "http://m/v1", "top_logprobs": 11, "no_thinking": False}, opener=op)
        s.prepare("", ["A", "B"]).score("x")
        self.assertEqual(seen["body"]["top_logprobs"], 11)
        self.assertNotIn("chat_template_kwargs", seen["body"])

    def test_load_jev_requires_logprobs(self):
        d = Path(tempfile.mkdtemp())
        (d / "j.json").write_text(json.dumps({"url": "http://m/v1", "model": "x", "logprobs": False}))
        self.assertIsNone(sr.load_jev(d / "j.json"))
        (d / "j.json").write_text(json.dumps({"url": "http://m/v1", "model": "x", "logprobs": True}))
        self.assertEqual(sr.load_jev(d / "j.json")["model"], "x")
        self.assertIsNone(sr.load_jev(d / "missing.json"))

    def test_keepalive_pool_reuses_connection_and_recovers_stale_socket(self):
        import http.server, threading, unittest.mock as mock

        accepted = []

        class CountingServer(http.server.ThreadingHTTPServer):
            def get_request(self):
                conn, addr = super().get_request()
                accepted.append(addr)
                return conn, addr

        class Handler(http.server.BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"
            def do_POST(self):
                length = int(self.headers.get("Content-Length") or 0)
                if length:
                    self.rfile.read(length)
                payload = json.dumps({"choices": [{"logprobs": {"content": [{"top_logprobs": [{"token": "A", "logprob": -0.05}]}]}}]}).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(payload)))
                self.send_header("Connection", "keep-alive")
                self.end_headers()
                self.wfile.write(payload)
            def log_message(self, *a):
                pass

        srv = CountingServer(("127.0.0.1", 0), Handler)
        port = srv.server_address[1]
        t = threading.Thread(target=srv.serve_forever, daemon=True)
        t.start()
        try:
            with mock.patch("urllib.request.getproxies", return_value={}):
                s = sr.RemoteScorer({"url": f"http://127.0.0.1:{port}/v1", "model": "qwen"})
                task = s.prepare("问题", ["A", "B"])
                try:
                    for _ in range(3):
                        self.assertEqual(task.score("消息").choice, 0)
                    # All 3 requests must reuse the same persistent TCP socket
                    self.assertEqual(len(accepted), 1)
                    # Simulate server closing the idle keep-alive socket; pool must transparently reconnect
                    with s._pool._lock:
                        s._pool._idle[-1][0].sock.close()
                    self.assertEqual(task.score("断线重连").choice, 0)
                    self.assertEqual(len(accepted), 2)
                finally:
                    s._pool.close_all()
        finally:
            srv.shutdown()
            srv.server_close()


    def test_keepalive_pool_does_not_retry_timeout(self):
        """A slow reply on a reused socket must fail once, not wait a second timeout on a new socket."""
        import http.server, time, urllib.request, threading, unittest.mock as mock

        hits = []

        class Handler(http.server.BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"
            def do_POST(self):
                body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
                hits.append(body)
                if b"slow" in body:
                    time.sleep(0.6)
                payload = b"{}"
                self.send_response(200)
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)
            def log_message(self, *a):
                pass

        srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        url = f"http://127.0.0.1:{srv.server_address[1]}/v1/chat/completions"
        pool = sr._KeepAlivePool(url)
        try:
            with mock.patch("urllib.request.getproxies", return_value={}):
                pool(urllib.request.Request(url, b"fast"), timeout=2).read()
                t0 = time.monotonic()
                with self.assertRaises(TimeoutError):
                    pool(urllib.request.Request(url, b"slow"), timeout=0.2)
                self.assertLess(time.monotonic() - t0, 0.4)
                self.assertEqual(hits.count(b"slow"), 1)
        finally:
            pool.close_all()
            srv.shutdown()
            srv.server_close()

def load_gate(setup_dir, local_scorer=True, model=None):
    """setup_dir 里放向导写的文件；local_scorer=False 模拟没装 mlx；model = GATE_MODEL（None = 不设）。"""
    sys.modules.pop("scorer", None)
    if local_scorer:
        fake = types.ModuleType("scorer")

        class Scorer:
            def __init__(self, *a, **k):
                pass

            def prepare(self, *a, **k):
                return self
        fake.Scorer = Scorer
        sys.modules["scorer"] = fake
    else:
        sys.modules["scorer"] = None  # import scorer → ImportError
    os.environ["GATE_SETUP_DIR"] = str(setup_dir)
    for k in ("GATE_TEAM", "GATE_JEV", "GATE_WIKI", "GATE_MODEL"):
        os.environ.pop(k, None)
    if model is not None:
        os.environ["GATE_MODEL"] = model
    for m in ("gate", "ctxsvc"):
        sys.modules.pop(m, None)
    return importlib.import_module("gate")


class GateSelection(unittest.TestCase):
    def test_wizard_files_pick_team_and_jev(self):
        d = Path(tempfile.mkdtemp())
        (d / "gate-team.json").write_text(json.dumps({"lead": {"name": "领队", "aliases": ["alpha"]},
                                                       "subs": {"helper": {"name": "助手", "aliases": []}}}, ensure_ascii=False))
        (d / "jev.json").write_text(json.dumps({"url": "http://m/v1", "model": "q", "logprobs": True}))
        g = load_gate(d)
        self.assertEqual(g.LEAD, "领队")
        self.assertEqual(set(g.SUBS), {"helper"})
        self.assertEqual(g.SCORER_KIND, "jev")

    def test_no_jev_runs_without_scoring_and_hints(self):  # 用户原话「这种直接报错，直接说没填jev模型，推荐本地下载0.6b或者用免费小模型」；#597 起 gate 照起只供 /context /lead，提示照打
        # 提示文字 967e5f5ec（11-07，#1173 按用户调研）改成 gate.NO_JEV：说「没填判断模型（jev」、可以不填、怎么起本机 Qwen3.5-4B，
        # 不再推硅基流动
        for jev in (None, {"url": "http://m/v1", "model": "q", "logprobs": False}):  # 没填 / 测试没拿到概率
            d = Path(tempfile.mkdtemp())
            if jev:
                (d / "jev.json").write_text(json.dumps(jev))
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                g = load_gate(d)
            self.assertEqual(g.SCORER_KIND, "none")
            for want in ("没填判断模型（jev", "/decide 回 503", "Qwen3.5-4B"):
                self.assertIn(want, out.getvalue())

    def test_explicit_gate_model_uses_local(self):
        self.assertEqual(load_gate(Path(tempfile.mkdtemp()), model="/models/q").SCORER_KIND, "local")

    def test_explicit_gate_model_without_local_scorer_exits(self):
        with self.assertRaises(SystemExit) as cm:
            load_gate(Path(tempfile.mkdtemp()), local_scorer=False, model="/models/q")
        self.assertIn("GATE_MODEL", str(cm.exception.code))

    def test_remote_task_score_with_shared_system_prefix(self):
        sent = []
        import scorer_remote

        class Resp:
            def read(self):
                return json.dumps({"choices": [{"logprobs": {"content": [{"token": "C", "logprob": -0.1,
                                                                           "top_logprobs": [{"token": "C", "logprob": -0.1}]}]}}]}).encode()
            def __enter__(self): return self
            def __exit__(self, *a): return False

        def opener(req, timeout=0):
            sent.append(json.loads(req.data.decode("utf-8")))
            return Resp()

        s = scorer_remote.RemoteScorer({"url": "http://m/v1", "model": "q", "logprobs": True}, opener=opener)
        t = s.prepare("指令", ["A", "B", "C", "D"], prefill="答案：")
        sc = t.score("状态", system="对话上下文：\n当前消息：hello")
        self.assertEqual(sc.choice, 2)
        self.assertEqual(sent[0]["messages"][0], {"role": "system", "content": "对话上下文：\n当前消息：hello"})
        self.assertEqual(sent[0]["messages"][1]["role"], "user")


if __name__ == "__main__":
    unittest.main()
