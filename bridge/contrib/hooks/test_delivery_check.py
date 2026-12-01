"""Delivery checks through run.py; commands are inspected, never executed."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

HERE = Path(__file__).resolve().parent


class DeliveryCheckTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.role = Path(self.tmp.name)
        self.file = self.role / "finished.png"
        self.file.write_bytes(b"artifact")
        self.log = self.role / "turn.jsonl"
        self.env = {k: v for k, v in os.environ.items()
                    if not k.startswith(("CC_", "BOTHOUSE_", "CONEST_", "CLAUDE_", "DSH_", "GATE_"))}
        self.board = self.role / "team"  # 任务板目录放进临时目录：对照件那项读 <任务板目录>/deliver/*.json
        self.env.update(HOME=str(self.role), GATE_WIKI="off", BOARD_DIR=str(self.board),
                        GATE_TRIALS_LOG=str(self.role / "gate-trials.tsv"),
                        GATE_TRIALS_REGISTRY=str(self.role / "reg.json"))
        # 文案检查（copy-gate）按回放已达标来测拦法；没达标只记录见 test_copy_draft_needs_three_verbatim_refs_and_tags
        reg = json.loads((HERE / "gate-trials.json").read_text(encoding="utf-8"))
        reg["checks"]["copy-gate"] = {"replays": [{"replayed": 30, "wrong": 0}]}
        (self.role / "reg.json").write_text(json.dumps(reg), encoding="utf-8")
        self.sheet("add", "cover", "use the required color")

    def sheet(self, *args):
        result = subprocess.run(
            [sys.executable, "-I", str(HERE / "accept.py"), "--role", str(self.role), *map(str, args)],
            capture_output=True, text=True, env=self.env)
        self.assertEqual(result.returncode, 0, result.stderr)

    def call(self, cli="", command=None):
        command = command or f"bothouse send --image '{self.file}'"
        payload = {"hook_event_name": "PreToolUse", "tool_name": "Bash",
                   "cwd": str(self.role), "transcript_path": str(self.log),
                   "tool_input": {"command": command}}
        flags = []
        if cli == "gemini":
            payload.update(hook_event_name="BeforeTool", tool_name="run_shell_command")
        elif cli == "grok":
            flags = ["--grok"]
            payload["tool_name"] = "run_terminal_command"
        elif cli == "dsh":
            payload["tool_name"] = "bash"
        elif cli == "codex":
            flags = ["--codex"]
        elif cli == "agy":
            flags = ["--agy", "PreToolUse"]
            payload = {"workspacePaths": [str(self.role)],
                       "toolCall": {"name": "run_command", "args": {"CommandLine": command}}}
        result = subprocess.run(
            [sys.executable, "-I", str(HERE / "run.py"), "--role", str(self.role), *flags, "bash-guard"],
            input=json.dumps(payload), capture_output=True, text=True, env=self.env, timeout=10)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertNotIn("passing\n", result.stderr, result.stderr)
        output = json.loads(result.stdout or "{}")
        self.reason = output.get("reason") or output.get("hookSpecificOutput", {}).get("permissionDecisionReason") or ""
        return output.get("decision") or output.get("hookSpecificOutput", {}).get("permissionDecision")

    def test_open_sheet_blocks_then_complete_check_allows(self):
        for cli in ("", "codex", "gemini", "grok", "dsh", "agy"):
            with self.subTest(cli=cli):
                self.assertEqual(self.call(cli), "deny")
        self.sheet("check", "cover", self.file, "the final image has the required color")
        for cli in ("", "codex", "gemini", "grok", "dsh", "agy"):
            with self.subTest(cli=cli):
                self.assertNotEqual(self.call(cli), "deny")

    def test_new_requirement_and_changed_file_invalidate_check(self):
        self.sheet("check", "cover", self.file, "color checked")
        self.sheet("add", "cover", "use the required title")
        self.assertEqual(self.call(), "deny")
        self.sheet("check", "cover", self.file, "color checked", "title checked")
        self.file.write_bytes(b"changed artifact")
        self.assertEqual(self.call(), "deny")

    def test_disabled_check_and_plain_text_pass(self):
        self.assertNotEqual(self.call(command="bothouse send 'status'"), "deny")
        switch = self.role / ".bothouse" / "conest-hooks.json"
        switch.parent.mkdir()
        switch.write_text(json.dumps({"off": ["deliver-check"]}))
        for cli in ("", "agy"):
            self.assertNotEqual(self.call(cli), "deny")

    def test_copy_draft_needs_three_verbatim_refs_and_tags(self):
        # #1907：对外文案稿发出前，稿里要先摆对标原句；没摆、条数不够、我们的文案漏标照哪条，都拦
        draft = self.role / "intro.md"
        cmd = f"bothouse send --file '{draft}'"
        draft.write_text("# GitHub 简介\n\n住在你群聊里的 AI 团队，自己分活。\n", encoding="utf-8")
        self.sheet("skip", draft, "copy gate test")
        # #1924：文案检查是新检查，回放没达标前只记录不拦
        self.env["GATE_TRIALS_REGISTRY"] = str(HERE / "gate-trials.json")
        self.assertNotEqual(self.call(command=cmd), "deny")
        self.assertIn("copy-gate\tobserve", (self.role / "gate-trials.tsv").read_text(encoding="utf-8"))
        self.env["GATE_TRIALS_REGISTRY"] = str(self.role / "reg.json")
        self.assertEqual(self.call(command=cmd), "deny")
        draft.write_text(
            "# GitHub 简介\n\n## 对标原文\n"
            "1. 原句：An on-device AI agent for Android. 出处：https://github.com/wangzan101/Mika\n"
            "2. 原句：Every agent's model. One place. 出处：https://github.com/yetone/magpie\n"
            "3. 原句：Agent harness for learning difficult things. 出处：https://github.com/amosblomqvist/learnharness\n"
            "\n我们：「An AI team in your group chat.」 照：第 1 条\n", encoding="utf-8")
        self.sheet("skip", draft, "copy gate test")
        self.assertNotEqual(self.call(command=cmd), "deny")
        draft.write_text(draft.read_text(encoding="utf-8").replace(" 照：第 1 条", ""), encoding="utf-8")
        self.sheet("skip", draft, "copy gate test")
        self.assertEqual(self.call(command=cmd), "deny")
        draft.write_text(draft.read_text(encoding="utf-8").replace("3. 原句", "3. 删掉").replace(
            " 出处：https://github.com/amosblomqvist/learnharness", ""), encoding="utf-8")
        self.sheet("skip", draft, "copy gate test")
        self.assertEqual(self.call(command=cmd), "deny")

    def test_copy_local_source_must_hold_the_quote(self):
        # #1907 打回②：出处写成本地文件时，原句必须原样在那个文件里；自己编一句配个真路径要拦
        refs = self.role / "refs.md"
        refs.write_text("# 对标\n\nAn on-device AI agent for Android.\n"
                        "Every agent's model. One place.\nAgent harness for learning difficult things.\n",
                        encoding="utf-8")
        draft = self.role / "intro-local.md"
        head = ("# GitHub 简介\n\n## 对标原文\n"
                "1. 原句：An on-device AI agent for Android. 出处：refs.md\n"
                "2. 原句：Every agent's model. One place. 出处：%s\n"
                "3. 原句：Agent harness for learning difficult things. 出处：refs.md\n"
                "\n我们：「An AI team in your group chat.」 照：第 1 条\n" % refs)
        cmd = f"bothouse send --file '{draft}'"
        draft.write_text(head, encoding="utf-8")
        self.sheet("skip", draft, "copy gate test")
        self.assertNotEqual(self.call(command=cmd), "deny")
        # 编一句、出处仍是真文件：拦，并说清是编的
        draft.write_text(head.replace("An on-device AI agent for Android. 出处", "Live in your group chat forever. 出处"),
                         encoding="utf-8")
        self.sheet("skip", draft, "copy gate test")
        got = self.call(command=cmd)
        self.assertEqual(got, "deny")
        # 出处文件不存在：拦
        draft.write_text(head.replace("出处：refs.md\n\n我们", "出处：nowhere.md\n\n我们"), encoding="utf-8")
        self.sheet("skip", draft, "copy gate test")
        self.assertEqual(self.call(command=cmd), "deny")

    def test_copy_text_send_needs_reference_section(self):
        self.assertEqual(self.call(command="bothouse send -m '**GitHub 简介**：住在你群聊里的 AI 团队。'"), "deny")

    def test_plain_markdown_and_plain_text_send_pass(self):
        note = self.role / "weekly.md"
        note.write_text("# 周报\n\n今天跑完三个测试。\n", encoding="utf-8")
        self.sheet("skip", note, "not a copy draft")
        self.assertNotEqual(self.call(command=f"bothouse send --file '{note}'"), "deny")
        self.assertNotEqual(self.call(command="bothouse send -m '今日进度：三个测试跑完'"), "deny")

    def stop(self, reply, active=False, env=None):
        self.log.write_text(json.dumps({"type": "assistant", "message": {"content": [{"type": "text", "text": reply}]}},
                                       ensure_ascii=False) + "\n", encoding="utf-8")
        payload = {"hook_event_name": "Stop", "cwd": str(self.role), "transcript_path": str(self.log),
                   "session_id": "s", "stop_hook_active": active}
        result = subprocess.run(
            [sys.executable, "-I", str(HERE / "run.py"), "--role", str(self.role), "choice-ask-guard"],
            input=json.dumps(payload), capture_output=True, text=True, env=env or self.env, timeout=20)
        self.assertEqual(result.returncode, 0, result.stderr)
        out = json.loads(result.stdout or "{}")
        return out.get("decision"), out.get("reason") or ""

    def test_chat_reply_never_blocked_by_copy_gate(self):
        # 用户 11-23「这个什么傻逼东西能把他干掉」：聊天回复不再过文案检查，提到帖子、标题、简介都照常发
        for reply in ("仓库简介改成这样：住在你群聊里的 AI 团队。", "2. 帖子：点开那张任务帖，上面写着负责人。",
                      "这条帖子写我们怎么分活。"):
            self.assertNotEqual(self.stop(reply)[0], "block", reply)
        self.assertNotEqual(self.stop("前面说点别的。", active=True)[0], "block")

    def test_copy_words_cover_entries(self):
        # #1907 打回③：简介/README/宣传语/标题/帖子这类入口的写法都认得
        for line in ("**README 首屏**", "## Tagline", "- 宣传语：", "新标题：", "X 推文（英文）：", "小红书帖子：",
                     "GitHub About:", "口号：", "一句话介绍：", "## 发帖正文"):
            msg = (line + "\n住在你群聊里的 AI 团队。").replace("'", "")
            self.assertEqual(self.call(command="bothouse send -m '%s'" % msg), "deny", line)

    def test_send_command_quoted_in_heredoc_is_data(self):
        # 交回里会原样引用一条 send 命令当例子；按正文解析会把它当成真在发（#1907 交回被自己拦住）
        report = ("ws-up --notes /tmp/h.md --report - <<'EOF'\n"
                  "能拦住的是 bothouse send --file '/现在还不存在的稿.md' 这条\nEOF\n")
        self.assertNotEqual(self.call(command=report), "deny")

    def test_codex_original_image_read_survives_normalization(self):
        self.sheet("check", "cover", self.file, "color checked")
        events = [
            {"type": "response_item", "payload": {"type": "message", "role": "user",
                                                 "content": [{"type": "input_text", "text": "send image"}]}},
            {"type": "response_item", "timestamp": "2099-01-01T00:00:00Z",
             "payload": {"type": "function_call", "name": "view_image", "call_id": "read",
                         "arguments": json.dumps({"path": str(self.file)})}},
        ]
        self.log.write_text("\n".join(map(json.dumps, events)) + "\n")
        self.assertNotEqual(self.call("codex"), "deny")
        self.log.write_text(json.dumps(events[0]) + "\n")
        self.assertEqual(self.call("codex"), "deny")

    def test_codex_code_mode_nested_read_and_image_view_count(self):
        # 11-06 隔壁龙娘：functions.exec 里嵌套 cat 报告、看压缩包预览图，旧钩子认不出被拦
        self.sheet("check", "cover", self.file, "color checked")
        user = {"type": "response_item", "payload": {"type": "message", "role": "user",
                                                    "content": [{"type": "input_text", "text": "send it"}]}}
        cat = {"type": "event_msg", "timestamp": "2099-01-01T00:00:00Z",
               "payload": {"type": "item_completed", "item": {
                   "type": "CommandExecution", "id": "exec-1", "cwd": "file://" + str(self.file.parent),
                   "status": "completed", "exit_code": 0,
                   "parsed_cmd": [{"type": "read", "cmd": "cat " + self.file.name, "path": self.file.name}]}}}
        view = {"type": "event_msg", "timestamp": "2099-01-01T00:00:00Z",
                "payload": {"type": "item_completed", "item": {
                    "type": "ImageView", "id": "exec-2", "path": "file://" + str(self.file)}}}
        failed = json.loads(json.dumps(cat))
        failed["payload"]["item"]["exit_code"] = 1
        for ev in (cat, view):
            self.log.write_text("\n".join(map(json.dumps, [user, ev])) + "\n")
            self.assertNotEqual(self.call("codex"), "deny")
        self.log.write_text("\n".join(map(json.dumps, [user, failed])) + "\n")
        self.assertEqual(self.call("codex"), "deny")
        self.log.write_text("\n".join(map(json.dumps, [cat, user])) + "\n")
        self.assertEqual(self.call("codex"), "deny")

    def test_claude_requires_read_after_latest_file_change(self):
        self.sheet("check", "cover", self.file, "color checked")
        events = [
            {"type": "user", "message": {"content": "send image"}},
            {"type": "assistant", "timestamp": "2000-01-01T00:00:00Z",
             "message": {"content": [{"type": "tool_use", "name": "Read", "id": "read",
                                       "input": {"file_path": str(self.file)}}]}},
        ]
        self.log.write_text("\n".join(map(json.dumps, events)) + "\n")
        self.assertEqual(self.call(), "deny")
        events[1]["timestamp"] = "2099-01-01T00:00:00Z"
        self.log.write_text("\n".join(map(json.dumps, events)) + "\n")
        self.assertNotEqual(self.call(), "deny")

    # ---- 对照件（#1904）：登记过的成品，交给用户前要有干净模型写的三处差别，并且带在话里 ----
    DIFFS = ["顶头那行原件分两行、成品挤成一行", "主色原件是橘色、成品偏红", "右下角少了原件的角标"]

    def deliver_record(self, **kw):
        rec = {"id": "1904", "title": "封面", "chat": "discord:1", "stage": "样", "product": str(self.file),
               "refs": [], "approvals": [], "compares": []}
        rec.update(kw)
        (self.board / "deliver").mkdir(parents=True, exist_ok=True)
        (self.board / "deliver" / "1904.json").write_text(json.dumps(rec, ensure_ascii=False), encoding="utf-8")

    def board_compare(self):
        """真跑 board compare；模型用假的 claude 顶替（回固定的三处差别）。"""
        bindir = self.role / "bin"
        bindir.mkdir(exist_ok=True)
        fake = bindir / "claude"
        fake.write_text("#!%s\nimport json, sys\nsys.stdin.read()\nprint(json.dumps({'type': 'result', 'result': "
                        "json.dumps({'diffs': %r, 'said': ['' for _ in %r]})}))\n" % (sys.executable, self.DIFFS, self.DIFFS), encoding="utf-8")
        fake.chmod(0o755)
        env = dict(self.env, PATH="%s:%s" % (bindir, self.env.get("PATH", "")), GATE_SETUP_DIR=str(self.role), CC_BIN="/usr/bin/false")
        r = subprocess.run([sys.executable, "-I", str(HERE.parent / "gate" / "board.py"), "compare", "1904", "--quote", "照原件做"],
                           capture_output=True, text=True, env=env, timeout=60)
        self.assertEqual(r.returncode, 0, r.stderr)

    def send(self, message):
        return self.call(command="bothouse send --image '%s' -m '%s'" % (self.file, message))

    def test_compare_gate(self):
        self.sheet("done", "cover")  # 没有开着的验收单，只看对照件这项
        ref = self.role / "ref.png"
        ref.write_bytes(b"original")
        self.assertNotEqual(self.send("做好了"), "deny")  # 没登记的文件不管
        self.deliver_record(refs=[str(ref)])
        for cli in ("", "codex", "gemini", "grok", "dsh", "agy"):  # 有原件、没对照件：拒
            with self.subTest(cli=cli):
                self.assertEqual(self.call(cli, "bothouse send --image '%s' -m '做好了'" % self.file), "deny")
        self.assertIn("没有对照件", self.reason)
        self.assertIn("board compare 1904", self.reason)
        self.board_compare()
        self.assertEqual(self.send("做好了"), "deny")  # 有对照件，三处差别没带在话里：拒，理由里给出要带的那段
        self.assertIn("差别没带上", self.reason)
        for d in self.DIFFS:
            self.assertIn(d, self.reason)
        said = "做好了\n和原件比：\n" + "\n".join("%d. %s" % (k, d) for k, d in enumerate(self.DIFFS, 1))
        for cli in ("", "codex", "gemini", "grok", "dsh", "agy"):  # 补了对照件、差别带上：放行
            with self.subTest(cli=cli):
                self.assertNotEqual(self.call(cli, "bothouse send --image '%s' -m '%s'" % (self.file, said)), "deny")
        self.file.write_bytes(b"artifact v2")  # 成品换了（指纹变）：又被拒
        self.assertEqual(self.send(said), "deny")
        self.assertIn("没有对照件", self.reason)

    def test_no_ref_no_sample_needs_a_question(self):
        self.sheet("done", "cover")
        self.deliver_record()  # 登记过，没原件、用户也没认过样
        self.assertEqual(self.send("做好了，给你"), "deny")
        self.assertIn("问话", self.reason)
        self.assertNotEqual(self.send("先出了一小段，是这个感觉吗？"), "deny")
        other = self.role / "other.png"  # 同一条里没登记的文件不受影响
        other.write_bytes(b"other")
        self.assertNotEqual(self.call(command="bothouse send --image '%s' -m '顺手发一张'" % other), "deny")


if __name__ == "__main__":
    unittest.main()
