"""Exercise POST /secretary over loopback with a stubbed model and isolated data."""
import http.client, io, json, os, sys, tempfile, threading, unittest
from contextlib import ExitStack
from http.server import ThreadingHTTPServer
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))
from test_gate_context import load_gate


class SecretaryTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        stack = ExitStack()
        cls.addClassCleanup(stack.close)
        root = stack.enter_context(tempfile.TemporaryDirectory())
        stack.enter_context(patch.dict(os.environ, {
            "HOME": root, "BOTHOUSE_DATA_DIR": root, "BOTHOUSE_TEST": "1",
        }, clear=True))
        gate = load_gate(model=None)
        cls.jev = gate.SETUP_DIR / "jev.json"
        server = ThreadingHTTPServer(("127.0.0.1", 0), gate.H)
        cls.port = server.server_port
        worker = threading.Thread(target=server.serve_forever, daemon=True)
        worker.start()
        cls.addClassCleanup(worker.join, 3)
        cls.addClassCleanup(server.server_close)
        cls.addClassCleanup(server.shutdown)
        (gate.SETUP_DIR / "config.toml").write_text(
            f'[channel_isolation]\nenabled = true\n[[projects]]\nname = "primary"\nteam_name = "{gate.LEAD}"\n')
        gate.lead.configure(gate._team)
        (Path(root) / "channel_isolation.json").write_text(json.dumps({
            "channels": {"discord:9": {"deny_bots": ["coder"]},
                         "discord:10": {"deny_bots": ["primary"]}}
        }))

    def setUp(self):
        self.jev.write_text(json.dumps({"url": "https://example.invalid/v1/", "model": "chat",
                                        "api_key": "fake", "no_thinking": False}))
        chat = patch("scorer_remote.open_chat_completions")
        self.chat = chat.start()
        self.addCleanup(chat.stop)

    def post(self, raw=None, **fields):
        req = {"session_key": "discord:1", "bot": "coder", "content": "你好", **fields}
        conn = http.client.HTTPConnection("127.0.0.1", self.port, timeout=4)
        try:
            conn.request("POST", "/secretary", raw if raw is not None else json.dumps(req).encode())
            response = conn.getresponse()
            self.assertEqual(response.status, 200)
            return json.loads(response.read())
        finally:
            conn.close()

    def reply(self, content):
        self.chat.return_value = io.BytesIO(json.dumps({"choices": [{"message": {"content": content}}]}).encode())

    def test_only_current_message(self):
        self.reply('{"answer":" 早上好！ "}')
        self.assertEqual(self.post(buffered=["之前的任务"]), {"answer": "早上好！"})
        self.chat.assert_called_once()
        (url, payload), opts = self.chat.call_args
        self.assertEqual(url, "https://example.invalid/v1/chat/completions")
        self.assertEqual(payload["model"], "chat")
        self.assertEqual(payload["response_format"], {"type": "json_object"})
        self.assertLessEqual(payload["max_tokens"], 150)
        self.assertEqual(payload["messages"][0]["role"], "system")
        self.assertEqual(payload["messages"][1:], [{"role": "user", "content": "你好"}])
        self.assertEqual(opts["api_key"], "fake")
        self.assertFalse(opts["no_thinking"])
        self.assertLessEqual(opts["timeout"], 3)

    def test_main_role_isolation_uses_project(self):
        self.assertEqual(self.post(session_key="discord:10:someone", bot=""), {})
        self.chat.assert_not_called()
        self.reply('{"answer":"早上好！"}')
        self.assertEqual(self.post(session_key="discord:9:someone", bot=""), {"answer": "早上好！"})
        self.chat.assert_called_once()

    def test_no_model_call(self):
        self.assertEqual(self.post(session_key="discord:9:someone"), {})
        for raw in (b"bad json", b"[]", b'{"content":"hi"}'):
            self.assertEqual(self.post(raw), {})
        self.assertEqual(self.post(content="   "), {})
        self.jev.write_text("{}")
        self.assertEqual(self.post(), {})
        self.chat.assert_not_called()

    def test_abstain_bad_output_and_timeout(self):
        for text in ("{}", "早上好", '说明 {"answer":"ok"}', '[]', '{"answer":42}',
                     '{"answer":" "}', '{"answer":"ok","action":"stop"}'):
            with self.subTest(text=text):
                self.reply(text)
                self.assertEqual(self.post(), {})
        self.chat.return_value = io.BytesIO(b'{"choices":[]}')
        self.assertEqual(self.post(), {})
        self.chat.side_effect = TimeoutError()
        self.assertEqual(self.post(), {})


if __name__ == "__main__":
    unittest.main()
