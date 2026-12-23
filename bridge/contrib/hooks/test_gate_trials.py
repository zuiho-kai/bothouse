"""New checks observe only until replay false-positive thresholds pass; full-reply replacement preserves the original draft."""
import json
import os
from pathlib import Path
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import unittest

HERE = Path(__file__).resolve().parent
# Synthetic prose draft matching the recorded copy-gate false-positive sample.
SAMPLE_DRAFT = ("Draft review summary: the composite layout has mismatched panels, missing sidebar items, "
                "and disconnected captions. Here is the revised plan.")
FAKE_BLOCK = 'import json\nprint(json.dumps({"decision": "block", "reason": "fake says no"}))\n'
FAKE_REPLACE = ('import json, sys\np = json.load(sys.stdin)\n'
                'print(json.dumps({"bothouse_replace": "文案检查没过，草稿没发出。", "draft": %r, '
                '"bothouse_check": "fake-replace"}, ensure_ascii=False))\n' % SAMPLE_DRAFT)
PASS = "import sys\nsys.stdin.read()\n"


class GateTrialsTest(unittest.TestCase):
    def setUp(self):
        self.dir = Path(tempfile.mkdtemp(prefix="gt", dir="/tmp"))  # 短路径：unix socket 有长度上限
        self.addCleanup(shutil.rmtree, self.dir, True)
        self.hooks = self.dir / "hooks"
        self.hooks.mkdir()
        for f in ("run.py", "gate_trials.py", "gate-trials.json", "dshlog.py"):
            shutil.copy(HERE / f, self.hooks / f)
        (self.hooks / "fake-new.py").write_text(FAKE_BLOCK)
        self.role = self.dir / "role"
        (self.role / ".claude").mkdir(parents=True)
        (self.role / ".claude" / "settings.json").write_text("{}")
        self.log = self.dir / "gt.tsv"
        self.env = {k: v for k, v in os.environ.items() if not k.startswith(("CC_", "BOTHOUSE_", "CLAUDE_", "DSH_", "GATE_"))}
        self.env.update(HOME=str(self.dir), GATE_TRIALS_LOG=str(self.log))

    def registry(self, **checks):
        reg = json.loads((HERE / "gate-trials.json").read_text(encoding="utf-8"))
        reg["checks"] = {k: {"replays": [{"replayed": n, "wrong": w}]} for k, (n, w) in checks.items()}
        (self.hooks / "gate-trials.json").write_text(json.dumps(reg), encoding="utf-8")

    def stop(self, hook, text="随便一条回复"):
        tr = self.dir / "t.jsonl"
        tr.write_text(json.dumps({"type": "user", "message": {"content": "hi"}}) + "\n" +
                      json.dumps({"type": "assistant", "message": {"content": [{"type": "text", "text": text}]}},
                                 ensure_ascii=False) + "\n", encoding="utf-8")
        payload = {"hook_event_name": "Stop", "session_id": "s1", "transcript_path": str(tr),
                   "cwd": str(self.role), "stop_hook_active": False}
        return subprocess.run([sys.executable, "-I", str(self.hooks / "run.py"), "--role", str(self.role), hook],
                              input=json.dumps(payload), capture_output=True, text=True, env=self.env, timeout=20)

    def test_new_check_only_logs_until_replay_passes(self):
        r = self.stop("fake-new")
        self.assertEqual((r.returncode, r.stdout), (0, ""))  # 没登记：只记录不拦
        self.assertIn("fake-new\tobserve", self.log.read_text(encoding="utf-8"))
        self.registry(**{"fake-new": (30, 2)})  # 拦错 2 条，超线
        self.assertEqual(self.stop("fake-new").stdout, "")
        self.registry(**{"fake-new": (29, 0)})  # 回放不到 30 条
        self.assertEqual(self.stop("fake-new").stdout, "")
        self.registry(**{"fake-new": (30, 1)})  # 达标：拦
        self.assertEqual(json.loads(self.stop("fake-new").stdout)["decision"], "block")

    def test_legacy_hooks_still_block(self):
        (self.hooks / "bash-guard.py").write_text(FAKE_BLOCK)
        self.assertEqual(json.loads(self.stop("bash-guard").stdout)["decision"], "block")

    def test_legacy_list_is_frozen(self):
        # 往后新加的检查不能塞进旧名单绕过回放：要拦就补回放记录（gate_trials.py replay --record）
        reg = json.loads((HERE / "gate-trials.json").read_text(encoding="utf-8"))
        self.assertEqual(sorted(reg["legacy"]), ["bash-guard", "choice-ask-guard", "codemap-fill", "codemap-inject",
                                                 "deliver-check", "dispatch-review-guard", "param-source-guard",
                                                 "subagent-ctx-hook", "wiki-context"])

    def test_copy_gate_misfire_prevents_blocking(self):
        reg = json.loads((HERE / "gate-trials.json").read_text(encoding="utf-8"))
        rec = reg["checks"]["copy-gate"]["replays"][-1]
        self.assertGreaterEqual(rec["wrong"], 1)
        self.assertTrue(rec["wrong_samples"][0].startswith(SAMPLE_DRAFT[:40]))
        sys.path.insert(0, str(HERE))
        import gate_trials
        self.assertFalse(gate_trials.may_block("copy-gate", reg))

    def test_replay_tool_counts_hits(self):
        texts = self.dir / "texts.jsonl"
        texts.write_text("\n".join(json.dumps(t, ensure_ascii=False) for t in ["a", SAMPLE_DRAFT]), encoding="utf-8")
        env = dict(self.env, GATE_TRIALS_REGISTRY=str(self.hooks / "gate-trials.json"))
        r = subprocess.run([sys.executable, "-I", str(self.hooks / "gate_trials.py"), "replay", "fake-new", "--hook",
                            str(self.hooks / "fake-new.py"), "--texts", str(texts), "--record", "--wrong", "1"],
                           capture_output=True, text=True, env=env, timeout=30)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("回放 2 条，命中 2 条，标为拦错 1 条", r.stdout)
        rec = json.loads((self.hooks / "gate-trials.json").read_text(encoding="utf-8"))["checks"]["fake-new"]["replays"][-1]
        self.assertEqual((rec["replayed"], rec["blocked"], rec["wrong"]), (2, 2, 1))

    def gt(self, *args):
        env = dict(self.env, GATE_TRIALS_REGISTRY=str(self.hooks / "gate-trials.json"))
        return subprocess.run([sys.executable, "-I", str(self.hooks / "gate_trials.py"), *args],
                              capture_output=True, text=True, env=env, timeout=30)

    def last_replay(self, name):
        return json.loads((self.hooks / "gate-trials.json").read_text(encoding="utf-8"))["checks"][name]["replays"][-1]

    def test_record_appends_replay(self):
        r = self.gt("record", "exit-default", "--total", "40", "--hits", "9", "--wrong", "1", "--source", "手工量")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("exit-default 现在可以拦", r.stdout)
        rec = self.last_replay("exit-default")
        self.assertEqual((rec["replayed"], rec["blocked"], rec["wrong"], rec["source"]), (40, 9, 1, "手工量"))
        self.assertNotEqual(self.gt("record", "exit-default", "--total", "3", "--hits", "1", "--wrong", "2",
                                    "--source", "x").returncode, 0)  # 拦错比命中多：不收

    def test_tally_scores_observe_rows_against_ledger_labels(self):
        """#2287 考卷：observe 行按任务号对上在线账本的用户反应标签，零模型调用。"""
        tsv = self.dir / "trials.tsv"
        rows = [("2026-12-01T10:00:00+0900", "exit-default", "skip", "#100 不是出口"),
                ("2026-12-01T11:00:00+0900", "exit-default", "observe", "#101 没写怎么验"),
                ("2026-12-01T12:00:00+0900", "exit-default", "observe", "#102 没写怎么验"),
                ("2026-12-01T13:00:00+0900", "exit-default", "observe", "#104 没写怎么验"),
                ("2026-12-01T14:00:00+0900", "exit-default", "observe", "#999 账本里没有"),
                ("2026-12-01T15:00:00+0900", "copy-gate", "observe", "#103 别的检查")]
        tsv.write_text("".join("%s\t%s\t%s\ts1\t%s\t正文\n" % r for r in rows), encoding="utf-8")
        ledger = self.dir / "ledger.jsonl"
        led = [{"src": "交付", "task": "101", "label": "被骂", "sealed_at": "2026-12-01T11:05:00+09:00"},
               {"src": "交付", "q": "#102 验收通过\n③做完【x】", "label": "过", "sealed_at": "2026-12-01T12:05:00+09:00"},
               {"src": "交付", "q": "📬「#103」做完", "label": "被骂", "sealed_at": "2026-12-01T13:05:00+09:00"},
               {"src": "交付", "q": "🔍 验收中 #104「y」", "label": "过", "sealed_at": "2026-12-01T13:05:00+09:00"},
               {"src": "交付", "task": "104", "label": "被骂", "sealed_at": "2026-12-01T13:30:00+09:00"},
               {"src": "交付", "task": "105", "label": "过", "sealed_at": "2026-12-01T16:00:00+09:00"},
               {"src": "交付", "task": "106", "label": None, "sealed_at": "2026-12-01T16:00:00+09:00"},
               {"src": "交付", "task": "107", "label": "被骂", "sealed_at": "2026-11-30T16:00:00+09:00"},  # 考卷开始前
               {"src": "频道", "q": "#101 随便聊", "label": "过", "sealed_at": "2026-12-01T16:00:00+09:00"}]
        ledger.write_text("\n".join(json.dumps(r, ensure_ascii=False) for r in led) + "\nnot json\n", encoding="utf-8")
        r = self.gt("tally", "exit-default", "--ledger", str(ledger), "--log", str(tsv))
        self.assertEqual(r.returncode, 0, r.stderr)
        # 骂过：101 103 104（104 一行过一行被骂，算骂过）；没骂过：102 105；错拦：102；999 对不上不计
        self.assertIn("骂过的 3 条拦住 2 条；没骂过的 2 条错拦 1 条", r.stdout)
        self.assertIn("没对上标签的 1 件不计", r.stdout)
        self.assertFalse("exit-default" in json.loads((self.hooks / "gate-trials.json").read_text())["checks"])
        r = self.gt("tally", "exit-default", "--ledger", str(ledger), "--log", str(tsv), "--record")
        self.assertEqual(r.returncode, 0, r.stderr)
        rec = self.last_replay("exit-default")
        self.assertEqual((rec["replayed"], rec["blocked"], rec["wrong"], rec["wrong_samples"]), (5, 3, 1, ["#102"]))
        self.assertIn("只记录", r.stdout)  # 5 条不够 30：还是只记录

    def test_tally_without_rows_fails(self):
        tsv = self.dir / "empty.tsv"
        tsv.write_text("", encoding="utf-8")
        ledger = self.dir / "l.jsonl"
        ledger.write_text("", encoding="utf-8")
        self.assertNotEqual(self.gt("tally", "exit-default", "--ledger", str(ledger), "--log", str(tsv)).returncode, 0)

    def bridge(self):
        """假桥：在 CC_DATA_DIR/run/api.sock 上收 POST /stop-blocked，返回收到的 body 列表。"""
        (self.dir / "data" / "run").mkdir(parents=True)
        path = str(self.dir / "data" / "run" / "api.sock")
        srv = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        srv.bind(path)
        srv.listen(4)
        srv.settimeout(5)
        got = []

        def serve():
            try:
                while True:
                    c, _ = srv.accept()
                    data = b""
                    while b"\r\n\r\n" not in data or len(data.split(b"\r\n\r\n", 1)[1]) < int(
                            data.split(b"Content-Length: ")[1].split(b"\r\n")[0]):
                        data += c.recv(65536)
                    got.append(json.loads(data.split(b"\r\n\r\n", 1)[1]))
                    c.sendall(b"HTTP/1.0 200 OK\r\n\r\nok")
                    c.close()
            except OSError:
                pass
        threading.Thread(target=serve, daemon=True).start()
        self.addCleanup(srv.close)
        self.env.update(CC_DATA_DIR=str(self.dir / "data"), CC_SESSION_KEY="discord:test")
        return got

    def test_replace_needs_replay_and_keeps_original(self):
        (self.hooks / "deliver-check.py").write_text(FAKE_REPLACE)
        (self.hooks / "choice-ask-guard.py").write_text(PASS)
        got = self.bridge()
        self.stop("choice-ask-guard", SAMPLE_DRAFT)  # 没量过：不替换，原稿照发，只记一行
        self.assertEqual(got, [])
        self.assertIn("fake-replace\tobserve-replace", self.log.read_text(encoding="utf-8"))
        self.registry(**{"fake-replace": (30, 0)})
        self.stop("choice-ask-guard", SAMPLE_DRAFT)
        self.assertEqual(len(got), 1)
        self.assertTrue(got[0]["replace"].startswith("文案检查没过，草稿没发出。"))
        self.assertIn(SAMPLE_DRAFT, got[0]["replace"])  # 用户能看到原稿


if __name__ == "__main__":
    unittest.main()
