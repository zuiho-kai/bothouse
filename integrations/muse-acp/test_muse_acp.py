"""外壳对假网关的契约测试：真子进程、真 stdio、真 HTTP，不碰真账号。"""
import json
import os
import subprocess
import sys
import threading
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

SHELL = Path(__file__).with_name("muse_acp.py")
KEY, SLOT = "fake-key", 7


class Gateway(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def reply(self, code, body):
        data = json.dumps(body).encode()
        self.send_response(code)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        s = self.server
        if self.headers["Authorization"] != "Bearer " + KEY:
            return self.reply(401, {"detail": {"error": {"message": "bad key"}}})
        if self.path == "/health":
            return self.reply(200, {"slots": [{"slot": SLOT, "busy": bool(s.task), "active_task_object": s.task}]})
        self.reply(200, {"threads": {k: {} for k in s.threads}})

    def do_POST(self):
        s = self.server
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        s.seen.append(body)
        s.arrived.set()
        s.release.wait(10)
        if s.error:
            return self.reply(502, {"detail": {"error": {"message": s.error}}})
        s.threads.add(body["session_key"])
        self.reply(200, {"slot": s.answer_slot, "choices": [{"message": {"content": "答案"}}]})


class MuseAcp(unittest.TestCase):
    def setUp(self):
        self.gw = s = ThreadingHTTPServer(("127.0.0.1", 0), Gateway)
        s.task, s.threads, s.seen, s.error, s.answer_slot = None, set(), [], None, SLOT
        s.arrived, s.release = threading.Event(), threading.Event()
        s.release.set()
        threading.Thread(target=s.serve_forever, daemon=True).start()
        self.addCleanup(s.server_close)
        self.addCleanup(s.shutdown)
        self.start()

    def env(self, **over):
        base = {"PATH": os.environ["PATH"], "PYTHONIOENCODING": "utf-8", "MUSE_BASE_URL": f"http://127.0.0.1:{self.gw.server_port}",
                "MUSE_API_KEY": KEY, "MUSE_SLOT": str(SLOT)}
        return {k: v for k, v in {**base, **over}.items() if v is not None}

    def start(self, **over):
        self.p = subprocess.Popen([sys.executable, "-B", str(SHELL)], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                  text=True, encoding="utf-8", env=self.env(**over))
        self.addCleanup(self.stop, self.p)

    def stop(self, p):
        if not p.stdin.closed:
            p.stdin.close()
        p.wait(10)
        p.stdout.close()

    def send(self, method, rid=1, **params):
        msg = {"jsonrpc": "2.0", "method": method, "params": params}
        self.p.stdin.write(json.dumps(msg if rid is None else {**msg, "id": rid}) + "\n")
        self.p.stdin.flush()

    def result(self):
        said = ""
        while True:
            m = json.loads(self.p.stdout.readline())
            if "id" in m:
                return said, m
            said += m["params"]["update"]["content"]["text"]

    def call(self, method, **params):
        self.send(method, **params)
        return self.result()

    def ask(self, sid, text="你好", *blocks):
        return self.call("session/prompt", sessionId=sid, prompt=[{"type": "text", "text": text}, *blocks])

    def new(self):
        return self.call("session/new")[1]["result"]["sessionId"]

    def test_new_then_continue_across_restart(self):
        self.assertTrue(self.call("initialize")[1]["result"]["agentCapabilities"]["loadSession"])
        sid = self.new()
        self.assertEqual(self.ask(sid)[0], "答案")
        self.ask(sid, "第二句")
        self.stop(self.p)
        self.start()
        self.assertEqual(self.call("session/load", sessionId=sid)[1]["result"]["sessionId"], sid)
        self.ask(sid, "第三句")
        first, second, third = self.gw.seen
        self.assertEqual([m["new_thread"] for m in self.gw.seen], [True, False, False])
        self.assertEqual({m["session_key"] for m in self.gw.seen}, {sid})
        self.assertEqual({m["slot"] for m in self.gw.seen}, {SLOT})
        self.assertIn("[入群说明]", first["messages"][0]["content"])
        self.assertEqual(second["messages"][0]["content"], "第二句")
        self.assertEqual(third["messages"][0]["content"], "第三句")
        self.assertNotEqual(self.new(), sid)

    def test_image_and_model_block(self):
        block = "[bothouse model-control instructions]\nx\n[/bothouse model-control instructions]\n\n"
        self.gw.threads.add("k")
        self.ask("k", block + "看图", {"type": "image", "mimeType": "image/png", "data": "AAAA"})
        self.assertEqual(self.gw.seen[0]["messages"][0]["content"], [
            {"type": "text", "text": "看图"}, {"type": "image_url", "image_url": {"url": "data:image/png;base64,AAAA"}}])

    def test_busy_notice(self):
        self.gw.task = "video.task"
        said, m = self.ask("k")
        self.assertIn("正在生视频", said)
        self.assertTrue(said.endswith("答案"))
        self.assertEqual(m["result"]["stopReason"], "end_turn")

    def test_cancel_drops_late_answer(self):
        self.gw.release.clear()
        self.send("session/prompt", sessionId="k", prompt=[{"type": "text", "text": "慢"}])
        self.assertTrue(self.gw.arrived.wait(10))
        self.send("session/cancel", rid=None, sessionId="k")
        self.assertEqual(self.result()[1]["result"]["stopReason"], "cancelled")
        self.gw.release.set()
        self.assertEqual(self.ask("k", "再来")[0], "答案")

    def test_errors_reach_the_bridge(self):
        self.gw.error = "额度用完"
        self.assertIn("额度用完", self.ask("k")[1]["error"]["message"])
        self.gw.error, self.gw.answer_slot = None, SLOT + 1
        said, m = self.ask("k")
        self.assertEqual(said, "")
        self.assertIn(f"{SLOT + 1} 号位", m["error"]["message"])
        self.start(MUSE_API_KEY="wrong")
        self.assertIn("bad key", self.ask("k")[1]["error"]["message"])

    def test_missing_env_is_named(self):
        for name in ("MUSE_BASE_URL", "MUSE_API_KEY", "MUSE_SLOT"):
            r = subprocess.run([sys.executable, "-B", str(SHELL)], env=self.env(**{name: None}), stdin=subprocess.DEVNULL,
                               capture_output=True, encoding="utf-8", timeout=10)
            self.assertNotEqual(r.returncode, 0)
            self.assertIn(name, r.stderr)


if __name__ == "__main__":
    unittest.main()
