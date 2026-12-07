"""ws-handoff 的帮助参数回归：-h/--help 只能在前台打印用法，不能被当成一句话任务派给工作区。
桥是假脚本，数据目录、任务板和回执目录全在临时目录里。"""
import json, subprocess, sys, tempfile, unittest
from datetime import datetime
from pathlib import Path

HERE = Path(__file__).resolve().parent


class HelpTest(unittest.TestCase):
    def run_help(self, *args, user="帮我把帮助参数修好", other_user="", notes=None, history=None):
        root = Path(tempfile.mkdtemp())
        for d in ("setup", "board", "data/sessions", "bin"):
            (root / d).mkdir(parents=True, exist_ok=True)
        calls = root / "calls.jsonl"
        fake = root / "bin" / "cc-connect"
        fake.write_text(f"#!{sys.executable}\nimport json,sys\n"
                        f"open({str(calls)!r},'a').write(json.dumps(sys.argv[1:])+'\\n')\n"
                        "print('Timer created: t1')\n")
        fake.chmod(0o755)
        now = datetime.now().astimezone().isoformat()
        sess = {"user_sessions": {"test:100": ["s1"]},
                "sessions": {"s1": {"agent_session_id": "a1", "history": history if history is not None else [
                    {"timestamp": now, "role": "user", "content": "（最新，回这条）\n" + other_user},
                    {"timestamp": now, "role": "user", "content": "（最新，回这条）\n" + user}]}}}
        (root / "data/sessions/lead-proj_x.json").write_text(json.dumps(sess), encoding="utf-8")
        env = {"PATH": f"{root / 'bin'}:/usr/bin:/bin", "HOME": str(root), "GATE_SETUP_DIR": str(root / "setup"),
               "BOARD_DIR": str(root / "board"), "BOTHOUSE_DATA_DIR": str(root / "data"), "CC_DATA_DIR": str(root / "data"),
               "CC_BIN": str(fake), "CC_PROJECT": "lead-proj", "WS_CHANNEL": "900", "CC_SESSION_KEY": "test:100"}
        if notes is not None:
            (root / "notes").mkdir()
            path = root / "notes/handoff.md"
            path.write_text("# 交接\n\n## 用户原话\n" + user + "\n\n## 主角色的话（只作参考）\n" + notes, encoding="utf-8")
            args = (str(path), *args)
        r = subprocess.run([sys.executable, "-I", str(HERE / "ws-handoff"), *args],
                           capture_output=True, text=True, env=env, cwd=root, timeout=30)
        runs = root / "setup" / "handoff-runs"
        return r, root, calls, list(runs.glob("*")) if runs.exists() else []

    def test_unknown_flag_named(self):
        r, _, calls, _ = self.run_help("一句话任务", "--short", "活", "--owner", "a", "--reason", "x")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("不认这些参数或后面缺值：--owner、--reason", r.stderr)
        self.assertFalse(calls.exists())

    def test_handoff_preserves_requests_and_always_requires_task_authority(self):
        # 合成边界样例：交接不根据用词退回，执行前的授权要求始终在提示里。
        cases = (
            ("检查登录页按钮", "只检查页面"),
            ("登录网站", "跑通流程"),
            ("付款后下载素材", "先看会员多少钱"),
            ("调研登号规则是否漏判", "调研账号操作规则"),
            ("登录并充值", "不要充值，先看要多少钱"),
            ("批量出图，跑出成品", "只做流程设计"),
            ("生成宣传视频", "用参考图生成一段宣传视频"),
            ("生成展示照片", "生成一些更亮一些的展示照片"),
        )
        for task, user in cases:
            for extra in ((), ("--user-said", "另一个任务请登录并充值")):
                with self.subTest(task=task, extra=extra):
                    r, _, calls, _ = self.run_help(
                        task, "--short", "活", *extra, user=user,
                        other_user="另一个任务请登录并充值", notes=task)
                    self.assertEqual(r.returncode, 0, r.stderr)
                    timers = [c for c in map(json.loads, calls.read_text().splitlines()) if c[:2] == ["timer", "add"]]
                    self.assertEqual(len(timers), 1)
                    prompt = timers[0][timers[0].index("--prompt") + 1]
                    policy = prompt[:prompt.index("【交接全文")]
                    for requirement in ("先在这件活的用户原话里找到明确要求它的那一句",
                                        "询价、提到功能名、别的活的话、叫停的话都不算",
                                        "带了 --user-said 也不等于本任务已获授权",
                                        "后来的叫停优先", "先 ws-up --ask 等答复，再做相应动作"):
                        self.assertIn(requirement, policy)
                    self.assertIn(user, prompt)
                    self.assertIn(task, prompt)
                    self.assertNotIn("【原话没对上", prompt)

    def check_help_only(self, *args):
        r, root, calls, runs = self.run_help(*args)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(r.stderr, "")
        self.assertIn("用法：ws-handoff", r.stdout)
        self.assertNotIn("已交给", r.stdout)
        self.assertFalse(calls.exists(), f"帮助不应调桥：{calls.read_text() if calls.exists() else ''}")
        self.assertFalse((root / "board/board.jsonl").exists(), "帮助不应建任务单")
        self.assertFalse((root / "notes").exists(), "帮助不应写交接文件")
        self.assertFalse(runs, f"帮助不应起后台交活进程：{runs}")

    def test_help_flags_print_usage_without_handing_off(self):
        for args in (("--help",), ("-h",), ("notes.md", "--help", "测一件活")):
            with self.subTest(args=args):
                self.check_help_only(*args)


if __name__ == "__main__":
    unittest.main()
