"""回复出口对账（#2259）：开关关着不调模型；开着时后台判并记进 gate-trials.tsv，回复不等；模型调不通放行并出声；
run.py 只在挂靠的钩子上跑它。判定模型用本地假接口代替。"""
import http.server
import json
import os
import subprocess
import sys
import tempfile
import threading
import time
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
HOOK = os.path.join(HERE, "reply-check.py")


class Fake(http.server.BaseHTTPRequestHandler):
    answer = {"unsupported": []}
    calls = []

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        Fake.calls.append(body)
        out = json.dumps({"choices": [{"message": {"content": json.dumps(Fake.answer, ensure_ascii=False)}}]}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(out)

    def log_message(self, *a):
        pass


def transcript(path, reply):
    rows = [{"type": "user", "message": {"content": "我们有没有会话自动清空？"}},
            {"type": "assistant", "message": {"content": [{"type": "tool_use", "id": "t1", "name": "Bash",
                                                            "input": {"command": "grep -n reset config.toml"}}]}},
            {"type": "user", "message": {"content": [{"type": "tool_result", "tool_use_id": "t1",
                                                      "content": "reset_on_idle_mins = 60"}]}},
            {"type": "assistant", "message": {"content": [{"type": "text", "text": reply}]}}]
    with open(path, "w", encoding="utf-8") as f:
        for r in rows:
            f.write(json.dumps(r, ensure_ascii=False) + "\n")


class ReplyCheckTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.srv = http.server.HTTPServer(("127.0.0.1", 0), Fake)
        threading.Thread(target=cls.srv.serve_forever, daemon=True).start()

    @classmethod
    def tearDownClass(cls):
        cls.srv.shutdown()

    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.cfg = os.path.join(self.dir, "config.toml")
        self.tr = os.path.join(self.dir, "t.jsonl")
        transcript(self.tr, "没有会话自动清空。")
        Fake.calls.clear()
        self.env = dict(os.environ, CC_CONFIG_PATH=self.cfg, HOME=self.dir, CC_DATA_DIR=self.dir,
                        GATE_TRIALS_LOG=os.path.join(self.dir, "gate-trials.tsv"))

    def config(self, enabled, port=None):
        with open(self.cfg, "w") as f:
            f.write(f'[reply_check]\nenabled = {"true" if enabled else "false"}\nmodel = "m"\n'
                    f'base_url = "http://127.0.0.1:{port or self.srv.server_port}"\napi_key = "k"\n')

    def hook(self):
        payload = {"hook_event_name": "Stop", "transcript_path": self.tr, "cwd": self.dir, "session_id": "s1"}
        return subprocess.run([sys.executable, "-I", HOOK], input=json.dumps(payload), capture_output=True,
                              text=True, env=self.env)

    def wait_for(self, path):
        for _ in range(100):
            if os.path.exists(path) and open(path).read().strip():
                return open(path).read()
            time.sleep(0.05)
        return ""

    def test_off_by_default_no_model_call(self):
        self.config(False)
        p = self.hook()
        self.assertEqual((p.returncode, p.stdout), (0, ""))
        time.sleep(0.3)
        self.assertEqual(Fake.calls, [])

    def test_on_observes_in_background(self):
        self.config(True)
        Fake.answer = {"unsupported": [{"sentence": "没有会话自动清空。", "missing": "输出里有 reset_on_idle_mins"}]}
        p = self.hook()
        self.assertEqual((p.returncode, p.stdout), (0, ""), p.stderr)  # 只记录阶段不拦
        log = self.wait_for(self.env["GATE_TRIALS_LOG"])
        self.assertIn("reply-check\tobserve", log)
        self.assertIn("没有会话自动清空", log)
        sent = Fake.calls[0]["messages"][1]["content"]
        self.assertIn("reset_on_idle_mins = 60", sent)  # 本轮工具返回交给了判定模型

    def test_model_down_passes_and_says_so(self):
        self.config(True, port=1)
        out = subprocess.run([sys.executable, "-I", HOOK, "--transcript", self.tr], capture_output=True, text=True,
                             env=self.env)
        self.assertEqual(json.loads(out.stdout)["result"], None)
        self.assertIn("没对账就放行", out.stderr)


class HostTest(unittest.TestCase):
    def test_runs_on_one_hook_per_turn(self):
        import importlib.util
        spec = importlib.util.spec_from_file_location("run", os.path.join(HERE, "run.py"))
        run = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(run)
        self.assertTrue(run.reply_check_host("choice-ask-guard", "Stop"))
        self.assertFalse(run.reply_check_host("codemap-fill", "Stop"))
        self.assertTrue(run.reply_check_host("codemap-fill", "SubagentStop"))
        run.OPTS["codex"] = True
        self.assertTrue(run.reply_check_host("codemap-fill", "Stop"))


if __name__ == "__main__":
    unittest.main()
