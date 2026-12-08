"""subagent-ctx-hook.py: python3 -I bridge/contrib/hooks/test_subagent_ctx_hook.py
Calls the hook functions directly and runs the script once through run.py with a temporary HOME."""
import importlib.util
import json
import os
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
spec = importlib.util.spec_from_file_location("h", os.path.join(HERE, "subagent-ctx-hook.py"))
h = importlib.util.module_from_spec(spec)
spec.loader.exec_module(h)


def mk(ctx=1000, event="PreToolUse"):
    root = tempfile.mkdtemp()
    sub = os.path.join(root, "sess", "subagents")
    os.makedirs(sub)
    with open(os.path.join(sub, "agent-a1.jsonl"), "w") as f:
        f.write(json.dumps({"type": "user", "message": {"role": "user", "content": "go"}}) + "\n")
        f.write(json.dumps({"type": "assistant", "message": {"role": "assistant", "usage": {
            "input_tokens": 10, "cache_read_input_tokens": ctx - 10, "cache_creation_input_tokens": 0}}}) + "\n")
    return {"hook_event_name": event, "agent_id": "a1", "transcript_path": os.path.join(root, "sess.jsonl"),
            "tool_name": "Read", "tool_input": {}}


def mk_codex(ctx):
    root = tempfile.mkdtemp()
    p = os.path.join(root, "rollout-2026-10-23T00-00-00-x.jsonl")
    with open(p, "w") as f:
        f.write(json.dumps({"type": "event_msg", "payload": {"type": "task_started"}}) + "\n")
        f.write(json.dumps({"type": "event_msg", "payload": {"type": "token_count",
                                                              "info": {"last_token_usage": {"input_tokens": ctx}}}}) + "\n")
    return {"hook_event_name": "PreToolUse", "agent_id": "c1", "transcript_path": p, "tool_name": "Bash",
            "tool_input": {"command": "x"}}


class T(unittest.TestCase):
    def test_under_passes(self):
        self.assertIsNone(h.check(mk(ctx=149999)))
        self.assertIsNone(h.check(mk(ctx=149999, event="PostToolUse")))

    def test_over_pre_denies(self):
        o = h.check(mk(ctx=150000))["hookSpecificOutput"]
        self.assertEqual(o["permissionDecision"], "deny")
        self.assertIn("150000", o["permissionDecisionReason"])
        # only PreToolUse is installed by default, so the deny reason itself must ask for the handoff and the stop
        for w in ("交接", "做到哪", "文件在哪", "下一步", "收工"):
            self.assertIn(w, o["permissionDecisionReason"])

    def test_over_post_tip(self):
        o = h.check(mk(ctx=200000, event="PostToolUse"))["hookSpecificOutput"]
        self.assertEqual(o["hookEventName"], "PostToolUse")
        self.assertIn("交接", o["additionalContext"])

    def test_main_session_ignored(self):
        d = mk(ctx=500000)
        d.pop("agent_id")
        self.assertIsNone(h.check(d))

    def test_agent_transcript_path(self):
        d = mk(ctx=200000)
        d["agent_transcript_path"] = os.path.join(os.path.dirname(d["transcript_path"]), "sess", "subagents",
                                                  "agent-a1.jsonl")
        d["transcript_path"] = "/nonexistent.jsonl"
        self.assertEqual(h.check(d)["hookSpecificOutput"]["permissionDecision"], "deny")

    def test_context_tokens_field(self):
        d = {"hook_event_name": "PreToolUse", "agent_id": "x", "context_tokens": 160000}
        self.assertEqual(h.check(d)["hookSpecificOutput"]["permissionDecision"], "deny")

    def test_missing_transcript_passes(self):
        d = {"hook_event_name": "PreToolUse", "agent_id": "x", "transcript_path": "/nonexistent/s.jsonl"}
        self.assertIsNone(h.check(d))

    def test_codex(self):
        self.assertIsNone(h.check(mk_codex(1000)))
        self.assertIn("上下文", h.check(mk_codex(150000))["hookSpecificOutput"]["permissionDecisionReason"])

    def test_via_run_py(self):
        home = tempfile.mkdtemp()
        env = dict(os.environ, HOME=home, GATE_WIKI="off")
        env.pop("CLAUDE_PROJECT_DIR", None)
        for ctx, want in ((1000, ""), (200000, "deny")):
            r = subprocess.run([sys.executable, "-I", os.path.join(HERE, "run.py"), "subagent-ctx-hook"],
                               input=json.dumps(mk(ctx=ctx)), capture_output=True, text=True, cwd=home, env=env,
                               timeout=30)
            self.assertEqual(r.returncode, 0, r.stderr)
            self.assertIn(want, r.stdout)
            if not want:
                self.assertEqual(r.stdout.strip(), "")



def mk_timed(age_s, agent_type=None, tool="Read", path=""):
    """A Claude Code subagent whose activation started age_s seconds ago."""
    import datetime
    root = tempfile.mkdtemp()
    sub = os.path.join(root, "sess", "subagents")
    os.makedirs(sub)
    ts = (datetime.datetime.now(datetime.timezone.utc) - datetime.timedelta(seconds=age_s)).isoformat()
    with open(os.path.join(sub, "agent-a1.jsonl"), "w") as f:
        f.write(json.dumps({"type": "user", "timestamp": ts, "message": {"role": "user", "content": "go"}}) + "\n")
    d = {"hook_event_name": "PreToolUse", "agent_id": "a1", "transcript_path": os.path.join(root, "sess.jsonl"),
         "tool_name": tool, "tool_input": {"file_path": path} if path else {}}
    if agent_type:
        d["agent_type"] = agent_type
    return d


def mk_ws(ctxs, ws=True, chat=False):
    root = tempfile.mkdtemp()
    p = os.path.join(root, "main.jsonl")
    with open(p, "w") as f:
        f.write(json.dumps({"type": "user", "message": {"role": "user", "content":
                            ("[工作区规矩 — 工作区会话适用]\n" if ws else "")
                            + ("[bothouse sender_id=1 sender_name=u platform=discord chat_id=2]\n" if chat else "") + "go"}}, ensure_ascii=False) + "\n")
        for i, c in enumerate(ctxs):
            f.write(json.dumps({"type": "assistant", "message": {"id": f"m{i}", "role": "assistant", "usage": {
                "input_tokens": 1, "cache_read_input_tokens": c - 1, "cache_creation_input_tokens": 0}}}) + "\n")
    return {"hook_event_name": "PreToolUse", "transcript_path": p, "tool_name": "Bash", "tool_input": {}}


class Workspace(unittest.TestCase):
    def test_under_200k_quiet(self):
        self.assertIsNone(h.check(mk_ws([150000, 199000])))

    def test_crossing_200k_hints_not_denies(self):
        out = h.check(mk_ws([199000, 201000]))["hookSpecificOutput"]
        self.assertIn("201000", out["additionalContext"])
        self.assertIn("工作区会话", out["additionalContext"])
        self.assertNotIn("permissionDecision", out)

    def test_once_per_50k(self):
        self.assertIsNone(h.check(mk_ws([201000, 210000])))
        self.assertIsNotNone(h.check(mk_ws([249000, 251000])))

    def test_second_call_of_same_message_quiet(self):
        d = mk_ws([199000, 201000])
        with open(d["transcript_path"], "a") as f:
            f.write(json.dumps({"type": "user", "message": {"role": "user", "content": [
                {"type": "tool_result", "tool_use_id": "t1", "content": "ok"}]}}) + "\n")
        self.assertIsNone(h.check(d))

    def test_bridge_chat_main_hinted(self):
        # 11-26 cf6c8005: a chat main session grew to 289k inside one turn (the bridge renews between turns)
        out = h.check(mk_ws([199000, 201000], ws=False, chat=True))["hookSpecificOutput"]
        self.assertIn("聊天会话", out["additionalContext"])
        self.assertIn("session new --after-turn", out["additionalContext"])
        self.assertIn("交工作区（th give）", out["additionalContext"])
        self.assertNotIn("ws-handoff", out["additionalContext"])
        self.assertNotIn("permissionDecision", out)

    def test_scheduled_side_run_not_told_to_reset(self):
        # 12-07/08: side runs carry the chat's CC_SESSION_KEY; session new there reset the chat session
        os.environ["CC_SCHEDULED_RUN"] = "1"
        try:
            out = h.check(mk_ws([199000, 201000], ws=False, chat=True))["hookSpecificOutput"]
        finally:
            del os.environ["CC_SCHEDULED_RUN"]
        self.assertIn("定时任务", out["additionalContext"])
        self.assertNotIn("--after-turn", out["additionalContext"])
        self.assertNotIn("permissionDecision", out)

    def test_plain_main_untouched(self):
        self.assertIsNone(h.check(mk_ws([199000, 201000], ws=False)))


class TimeLimit(unittest.TestCase):
    def test_under_30_minutes_passes(self):
        self.assertIsNone(h.check(mk_timed(29 * 60)))

    def test_over_30_minutes_denied(self):
        out = h.check(mk_timed(31 * 60))
        self.assertEqual(out["hookSpecificOutput"]["permissionDecision"], "deny")
        self.assertIn("30 分钟", out["hookSpecificOutput"]["permissionDecisionReason"])

    def test_long_task_gets_60_minutes(self):
        self.assertIsNone(h.check(mk_timed(45 * 60, "long-task")))
        self.assertIn("60 分钟", h.check(mk_timed(61 * 60, "long-task"))["hookSpecificOutput"]["permissionDecisionReason"])

    def test_handoff_note_still_written(self):
        self.assertIsNone(h.check(mk_timed(31 * 60, tool="Write", path="/x/notes/handoff.md")))
        self.assertIsNotNone(h.check(mk_timed(31 * 60, tool="Write", path="/x/src/a.go")))

    def _append(self, d, recs):
        import datetime
        sub = os.path.join(os.path.dirname(d["transcript_path"]), "sess", "subagents", "agent-a1.jsonl")
        now = datetime.datetime.now(datetime.timezone.utc)
        with open(sub, "a") as f:
            for ago, rec in recs:
                rec["timestamp"] = (now - datetime.timedelta(seconds=ago)).isoformat()
                f.write(json.dumps(rec) + "\n")

    def test_resumed_after_stop_counts_from_resume(self):
        # #1894: run cut off by a restart (no stop mark), resumed 40 minutes later by SendMessage.
        d = mk_timed(50 * 60)
        self._append(d, [
            (45 * 60, {"type": "user", "message": {"role": "user", "content": [
                {"type": "tool_result", "tool_use_id": "t1", "content": "ok"}]}}),
            (3 * 60, {"type": "user", "origin": {"kind": "coordinator"},
                      "message": {"role": "user", "content": "Resume: continue"}}),
        ])
        self.assertIsNone(h.check(d))

    def test_message_during_run_keeps_first_start(self):
        # A coordinator message while the run is going (short gap) does not restart the clock.
        d = mk_timed(50 * 60)
        self._append(d, [
            (6 * 60, {"type": "user", "message": {"role": "user", "content": [
                {"type": "tool_result", "tool_use_id": "t1", "content": "ok"}]}}),
            (3 * 60, {"type": "user", "origin": {"kind": "coordinator"},
                      "message": {"role": "user", "content": "also check X"}}),
        ])
        self.assertEqual(h.check(d)["hookSpecificOutput"]["permissionDecision"], "deny")

    def test_main_session_untouched(self):
        d = mk_timed(90 * 60)
        del d["agent_id"]
        self.assertIsNone(h.check(d))


if __name__ == "__main__":
    unittest.main(verbosity=1)
