import importlib.util
import io
import json
import os
import shutil
import stat
import subprocess
import tempfile
import threading
import unittest
from contextlib import redirect_stderr, redirect_stdout
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

TOOL_PATH = Path(os.environ.get("VIDEOREAD_SCRIPT") or Path(__file__).resolve().with_name("videoread.py"))


def load_mod():
    spec = importlib.util.spec_from_file_location("videoread", TOOL_PATH)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


class MockOpenAIHandler(BaseHTTPRequestHandler):
    state = {}

    def log_message(self, fmt, *args):
        return

    def do_POST(self):
        n = int(self.headers.get("Content-Length", "0"))
        body = self.rfile.read(n)
        self.state["auths"].append(self.headers.get("Authorization"))
        if self.path == "/v1/files":
            self.state["uploads"] = self.state.get("uploads", 0) + 1
            self.state["upload_body"] = body
            if self.state.get("upload_fail"):
                self.send_response(401)
                self.end_headers()
                self.wfile.write(self.state["upload_fail"].encode())
                return
            self.send_response(200)
            self.end_headers()
            self.wfile.write(json.dumps({"id": "file_mock_123"}).encode())
            return
        if self.path == "/v1/responses":
            self.state["resp_req"] = json.loads(body.decode())
            if self.state.get("resp_fail"):
                self.send_response(500)
                self.end_headers()
                self.wfile.write(self.state["resp_fail"].encode())
                return
            payload = self.state.get("resp_payload") or {
                "id": "resp_1",
                "status": "completed",
                "output_text": "Red then blue frame with 440Hz tone.",
                "output": [{"type": "video_read_call", "call_id": "call_1"}],
            }
            self.send_response(200)
            self.end_headers()
            self.wfile.write(json.dumps(payload).encode())
            return
        self.send_response(404)
        self.end_headers()

    def do_DELETE(self):
        self.state["auths"].append(self.headers.get("Authorization"))
        self.state["deletes"].append(self.path)
        if self.state.get("delete_fail"):
            self.send_response(500)
            self.end_headers()
            self.wfile.write(b"delete boom sk-leak-99999999")
            return
        self.send_response(200)
        self.end_headers()
        self.wfile.write(json.dumps({"id": "file_mock_123", "deleted": True}).encode())


class VideoReadTests(unittest.TestCase):
    def setUp(self):
        self.mod = load_mod()
        MockOpenAIHandler.state = {"auths": [], "deletes": [], "uploads": 0}
        self.srv = ThreadingHTTPServer(("127.0.0.1", 0), MockOpenAIHandler)
        self.port = self.srv.server_address[1]
        self.t = threading.Thread(target=self.srv.serve_forever, daemon=True)
        self.t.start()
        self.td = tempfile.TemporaryDirectory()
        self.video = Path(self.td.name) / "clip.mp4"
        self.video.write_bytes(b"\x00\x00\x00\x18ftypmp42")

    def tearDown(self):
        self.srv.shutdown()
        self.srv.server_close()
        self.td.cleanup()

    def test_server_flow_upload_read_delete(self):
        res = self.mod.read_video(
            str(self.video),
            "Summarize this clip",
            "test-video-model",
            f"http://127.0.0.1:{self.port}/v1",
            "sk-test-1234567890",
        )
        self.assertEqual(res["answer"], "Red then blue frame with 440Hz tone.")
        self.assertEqual(res["calls"], 1)
        self.assertEqual(res["file_id"], "file_mock_123")
        self.assertIn(b'name="purpose"\r\n\r\nuser_data', MockOpenAIHandler.state["upload_body"])
        req = MockOpenAIHandler.state["resp_req"]
        self.assertEqual(req["model"], "test-video-model")
        self.assertEqual(req["tools"], [{"type": "video_read", "execution": "server"}])
        content = req["input"][0]["content"]
        self.assertEqual(content[0], {"type": "input_video_reference", "execution": "server", "file_id": "file_mock_123"})
        self.assertEqual(MockOpenAIHandler.state["deletes"], ["/v1/files/file_mock_123"])
        self.assertEqual(MockOpenAIHandler.state["auths"], ["Bearer sk-test-1234567890"] * 3)

    def test_delete_failure_logs_sanitized_warning_and_returns_answer(self):
        MockOpenAIHandler.state["delete_fail"] = True
        MockOpenAIHandler.state["resp_payload"] = {
            "id": "resp_2",
            "status": "completed",
            "output": [
                {"type": "video_read_call"},
                {"type": "message", "content": [{"type": "output_text", "text": "Fallback message text."}]},
            ],
        }
        err = io.StringIO()
        with redirect_stderr(err):
            res = self.mod.read_video(
                str(self.video), "p", "test-video-model", f"http://127.0.0.1:{self.port}/v1", "sk-secret-abcdef123"
            )
        self.assertEqual(res["answer"], "Fallback message text.")
        self.assertIn("cleanup DELETE /files/file_mock_123 HTTP 500", err.getvalue())
        self.assertNotIn("sk-leak-99999999", err.getvalue())

    def test_error_redacts_key_and_url_query_and_deletes_on_resp_fail(self):
        MockOpenAIHandler.state["resp_fail"] = (
            "bad key sk-secret-abcdef123 Bearer mytok https://x.example/v1?api_key=leak"
        )
        with self.assertRaises(RuntimeError) as ctx:
            self.mod.read_video(
                str(self.video), "p", "test-video-model", f"http://127.0.0.1:{self.port}/v1", "sk-secret-abcdef123"
            )
        msg = str(ctx.exception)
        self.assertNotIn("sk-secret-abcdef123", msg)
        self.assertNotIn("mytok", msg)
        self.assertNotIn("api_key=leak", msg)
        self.assertEqual(MockOpenAIHandler.state["deletes"], ["/v1/files/file_mock_123"])

    def test_cli_uv_json_real_entrypoint(self):
        uv_bin = shutil.which("uv") or "/opt/homebrew/bin/uv"
        if not Path(uv_bin).exists():
            self.skipTest("uv not installed")
        env = dict(os.environ, VIDEOREAD_API_KEY="sk-cli-secret-12345")
        env.pop("VIDEOREAD_MODEL", None)
        env.pop("HTTP_PROXY", None)
        env.pop("HTTPS_PROXY", None)
        proc = subprocess.run(
            [uv_bin, "run", "-q", "--script", str(TOOL_PATH),
             str(self.video), "--base-url", f"http://127.0.0.1:{self.port}",
             "--model", "test-video-model", "--json"],
            capture_output=True, text=True, env=env, timeout=30,
        )
        self.assertEqual(proc.returncode, 0, proc.stderr)
        out = json.loads(proc.stdout)
        self.assertEqual(out["answer"], "Red then blue frame with 440Hz tone.")
        self.assertEqual(out["model"], "test-video-model")
        self.assertEqual(MockOpenAIHandler.state["deletes"], ["/v1/files/file_mock_123"])

    def test_missing_model_fails_without_hardcoded_default(self):
        self.assertFalse(hasattr(self.mod, "DEFAULT_MODEL"))
        old_env_file = self.mod.ENV_FILE
        self.mod.ENV_FILE = Path(self.td.name) / "nonexistent.env"
        old_key = os.environ.get("VIDEOREAD_API_KEY")
        old_model = os.environ.get("VIDEOREAD_MODEL")
        os.environ["VIDEOREAD_API_KEY"] = "sk-test-123"
        os.environ.pop("VIDEOREAD_MODEL", None)
        err = io.StringIO()
        try:
            with redirect_stderr(err):
                rc = self.mod.main([str(self.video), "--base-url", f"http://127.0.0.1:{self.port}"])
        finally:
            self.mod.ENV_FILE = old_env_file
            if old_key is None:
                os.environ.pop("VIDEOREAD_API_KEY", None)
            else:
                os.environ["VIDEOREAD_API_KEY"] = old_key
            if old_model is not None:
                os.environ["VIDEOREAD_MODEL"] = old_model
        self.assertEqual(rc, 1)
        self.assertIn("missing model", err.getvalue())
        self.assertIn("--model", err.getvalue())
        self.assertEqual(MockOpenAIHandler.state["uploads"], 0)
        self.assertNotIn("resp_req", MockOpenAIHandler.state)

    def test_model_loaded_from_env_file(self):
        env_file = Path(self.td.name) / "videoread.env"
        env_file.write_text("API_KEY=sk-from-file\nMODEL=env-file-model\n", encoding="utf-8")
        os.chmod(env_file, stat.S_IRUSR | stat.S_IWUSR)
        old_env_file = self.mod.ENV_FILE
        self.mod.ENV_FILE = env_file
        old_key = os.environ.pop("VIDEOREAD_API_KEY", None)
        old_okey = os.environ.pop("OPENAI_API_KEY", None)
        old_model = os.environ.pop("VIDEOREAD_MODEL", None)
        out = io.StringIO()
        try:
            with redirect_stdout(out):
                rc = self.mod.main([str(self.video), "--base-url", f"http://127.0.0.1:{self.port}", "--json"])
        finally:
            self.mod.ENV_FILE = old_env_file
            if old_key is not None:
                os.environ["VIDEOREAD_API_KEY"] = old_key
            if old_okey is not None:
                os.environ["OPENAI_API_KEY"] = old_okey
            if old_model is not None:
                os.environ["VIDEOREAD_MODEL"] = old_model
        self.assertEqual(rc, 0)
        self.assertEqual(MockOpenAIHandler.state["resp_req"]["model"], "env-file-model")

    def test_env_file_mode_and_regular_file_checks(self):
        bad_env = Path(self.td.name) / "bad.env"
        bad_env.write_text("API_KEY=sk-123\n")
        os.chmod(bad_env, stat.S_IRUSR | stat.S_IWUSR | stat.S_IROTH)
        with self.assertRaises(ValueError):
            self.mod._load_env_file(bad_env)
        with self.assertRaises(ValueError):
            self.mod.read_video(self.td.name, "p", "m", f"http://127.0.0.1:{self.port}/v1", "sk-123")

    def test_auto_mode_picks_inline_for_gemini_without_files_api(self):
        MockOpenAIHandler.state["resp_payload"] = {
            "id": "chatcmpl-1",
            "object": "response",
            "status": "completed",
            "model": "gemini-4-hydrogen",
            "output": [{"type": "message", "content": [{"type": "output_text", "text": "Gemini inline answer."}]}],
        }
        res = self.mod.read_video(
            str(self.video),
            "Describe video",
            "gemini-4-hydrogen",
            f"http://127.0.0.1:{self.port}/v1",
            "sk-gemini-123",
        )
        self.assertEqual(res, {
            "answer": "Gemini inline answer.",
            "model": "gemini-4-hydrogen",
            "mode": "inline",
            "calls": 0,
            "file_id": None,
        })
        self.assertEqual(MockOpenAIHandler.state["uploads"], 0)
        self.assertEqual(MockOpenAIHandler.state["deletes"], [])
        req = MockOpenAIHandler.state["resp_req"]
        self.assertEqual(req["model"], "gemini-4-hydrogen")
        self.assertNotIn("tools", req)
        part = req["input"][0]["content"][0]
        self.assertEqual(part["type"], "input_video")
        self.assertTrue(part["video_url"].startswith("data:video/mp4;base64,"))

    def test_inline_mode_validates_video_mime_and_mode_and_redacts_errors(self):
        txt = Path(self.td.name) / "note.txt"
        txt.write_text("not video")
        with self.assertRaises(ValueError):
            self.mod.read_video(str(txt), "p", "gemini-4-hydrogen", f"http://127.0.0.1:{self.port}/v1", "sk-123")
        with self.assertRaises(ValueError):
            self.mod.read_video(str(self.video), "p", "test-video-model", f"http://127.0.0.1:{self.port}/v1", "sk-123", mode="bogus")
        MockOpenAIHandler.state["resp_fail"] = "bad sk-secret-abcdef123 https://x.example/v1?key=leak"
        with self.assertRaises(RuntimeError) as ctx:
            self.mod.read_video(str(self.video), "p", "test-video-model", f"http://127.0.0.1:{self.port}/v1", "sk-secret-abcdef123", mode="inline")
        self.assertNotIn("sk-secret-abcdef123", str(ctx.exception))
        self.assertNotIn("key=leak", str(ctx.exception))
        self.assertEqual(MockOpenAIHandler.state["uploads"], 0)

    def test_cli_uv_json_inline_mode(self):
        uv_bin = shutil.which("uv") or "/opt/homebrew/bin/uv"
        if not Path(uv_bin).exists():
            self.skipTest("uv not installed")
        MockOpenAIHandler.state["resp_payload"] = {
            "id": "chatcmpl-2",
            "status": "completed",
            "output": [{"type": "message", "content": [{"type": "output_text", "text": "Inline CLI OK."}]}],
        }
        env = dict(os.environ, VIDEOREAD_API_KEY="sk-cli-secret-12345")
        env.pop("HTTP_PROXY", None)
        env.pop("HTTPS_PROXY", None)
        proc = subprocess.run(
            [uv_bin, "run", "-q", "--script", str(TOOL_PATH),
             str(self.video), "--base-url", f"http://127.0.0.1:{self.port}",
             "--model", "gemini-4-hydrogen", "--json"],
            capture_output=True, text=True, env=env, timeout=30,
        )
        self.assertEqual(proc.returncode, 0, proc.stderr)
        out = json.loads(proc.stdout)
        self.assertEqual(out["mode"], "inline")
        self.assertEqual(out["calls"], 0)
        self.assertIsNone(out["file_id"])
        self.assertEqual(MockOpenAIHandler.state["uploads"], 0)


if __name__ == "__main__":
    unittest.main()
