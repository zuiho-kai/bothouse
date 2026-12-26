import importlib.util
import io
import json
import os
import shutil
import subprocess
import sys
import tempfile
import time
import unittest
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
from unittest import mock

HERE = Path(__file__).resolve().parent
PEEK_SRC = HERE / "peek.py"


def load_peek(path=PEEK_SRC):
    spec = importlib.util.spec_from_file_location("peek_under_test", path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def write_cfg(path, projects=True):
    path.parent.mkdir(parents=True, exist_ok=True)
    body = '[log]\nlevel = "info"\n'
    if projects:
        body += '\n[[projects]]\nname = "alpha"\n[projects.agent]\ntype = "antigravity"\n[projects.agent.options]\nwork_dir = "/tmp/w"\n'
    path.write_text(body, encoding="utf-8")
    return path


@unittest.skipIf(sys.version_info < (3, 11), "peek needs tomllib (Python 3.11+)")
class ConfigPathTest(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp(prefix="peek-test-"))
        self.addCleanup(lambda: shutil.rmtree(self.tmp, ignore_errors=True))
        self.home = self.tmp / "home"
        self.home.mkdir()
        self.cwd = self.tmp / "cwd"
        self.cwd.mkdir()
        self.clean_env = {
            "HOME": str(self.home),
            "CC_CONFIG_PATH": "",
            "BOTHOUSE_CONFIG": "",
            "CC_CONNECT_CONFIG": "",
            "BOTHOUSE_DATA_DIR": "",
            "GATE_SETUP_DIR": "",
            "CC_DATA_DIR": "",
        }

    def _run_in(self, mod, env_extra=None, cwd=None, explicit=None):
        env = dict(os.environ)
        env.update(self.clean_env)
        if env_extra:
            env.update(env_extra)
        old_cwd = os.getcwd()
        try:
            os.chdir(cwd or self.cwd)
            with mock.patch.dict(os.environ, env, clear=True):
                return mod.config_path(explicit)
        finally:
            os.chdir(old_cwd)

    def test_cc_config_path_beats_cwd_and_home_default(self):
        peek = load_peek()
        write_cfg(self.home / ".bothouse" / "config.toml", projects=False)
        write_cfg(self.cwd / "config.toml")
        target = write_cfg(self.tmp / "bridge" / "config.toml")
        got = self._run_in(peek, {"CC_CONFIG_PATH": str(target)})
        self.assertEqual(Path(got).resolve(), target.resolve())

    def test_data_dir_parent_beats_home_default(self):
        peek = load_peek()
        write_cfg(self.home / ".bothouse" / "config.toml", projects=False)
        inst = self.tmp / "instance"
        data_dir = inst / "data"
        data_dir.mkdir(parents=True)
        target = write_cfg(inst / "config.toml")
        got = self._run_in(peek, {"CC_DATA_DIR": str(data_dir)})
        self.assertEqual(Path(got).resolve(), target.resolve())

    def test_installed_tools_dir_parent_beats_home_default(self):
        write_cfg(self.home / ".bothouse" / "config.toml", projects=False)
        inst = self.tmp / "custom"
        installed = inst / "data" / "tools" / "peek.py"
        installed.parent.mkdir(parents=True)
        shutil.copy2(PEEK_SRC, installed)
        target = write_cfg(inst / "config.toml")
        peek = load_peek(installed)
        got = self._run_in(peek)
        self.assertEqual(Path(got).resolve(), target.resolve())

    def test_missing_explicit_config_does_not_fallback(self):
        peek = load_peek()
        write_cfg(self.home / ".bothouse" / "config.toml")
        missing = str(self.tmp / "missing.toml")
        err = io.StringIO()
        with mock.patch.dict(os.environ, {**os.environ, **self.clean_env}, clear=True):
            with redirect_stderr(err):
                rc = peek.main(["--config", missing])
        self.assertEqual(rc, 2)
        self.assertIn("not found", err.getvalue())

    def test_cli_runs_against_installed_instance_config(self):
        write_cfg(self.home / ".bothouse" / "config.toml", projects=False)
        inst = self.tmp / "custom"
        installed = inst / "data" / "tools" / "peek.py"
        installed.parent.mkdir(parents=True)
        shutil.copy2(PEEK_SRC, installed)
        write_cfg(inst / "config.toml", projects=True)
        env = {k: v for k, v in os.environ.items() if k not in self.clean_env}
        env["HOME"] = str(self.home)
        res = subprocess.run(
            [sys.executable, "-I", str(installed)],
            cwd=str(self.cwd),
            env=env,
            capture_output=True,
            text=True,
        )
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertIn("[alpha]", res.stdout)

    def test_iso_check_falls_back_to_legacy_cc_connect_gate(self):
        legacy = self.home / ".cc-connect"
        gate = legacy / "gate"
        gate.mkdir(parents=True)
        (legacy / "config.toml").write_text("[channel_isolation]\nenabled = true\n", encoding="utf-8")
        (legacy / "channel_isolation.json").write_text(
            '{"channels":{"discord:9001":{"deny_bots":["sub-a"]}}}', encoding="utf-8"
        )
        (gate / "datadir.py").write_text((HERE.parent / "gate" / "datadir.py").read_text(encoding="utf-8"), encoding="utf-8")
        installed = self.tmp / "isolated_tools" / "peek.py"
        installed.parent.mkdir(parents=True)
        shutil.copy2(PEEK_SRC, installed)
        log = self.tmp / "sess.jsonl"
        log.write_text('{"message":"[bothouse chat_id=9001] secret"}\n', encoding="utf-8")
        peek = load_peek(installed)
        with mock.patch.dict(os.environ, {**self.clean_env, "HOME": str(self.home), "CC_PROJECT": "sub-a"}, clear=False):
            self.assertTrue(peek._iso_check("", {"kind": "claudecode"}, str(log)))


@unittest.skipIf(sys.version_info < (3, 11), "peek needs tomllib (Python 3.11+)")
class SessionSymlinkTest(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp(prefix="peek-symlink-"))
        self.addCleanup(lambda: shutil.rmtree(self.tmp, ignore_errors=True))
        self.work = str(self.tmp / "work")
        self.other = str(self.tmp / "other")
        self.now = time.time()

    def _touch(self, path, text, mtime):
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text, encoding="utf-8")
        os.utime(path, (mtime, mtime))
        return path

    def _symlink(self, path, target):
        path.parent.mkdir(parents=True, exist_ok=True)
        os.symlink(str(target), str(path))
        return path

    def test_codex_skips_broken_symlink_and_picks_newest_matching_session(self):
        peek = load_peek()
        codex_home = self.tmp / "codex"
        sessions = codex_home / "sessions" / "2026" / "11" / "18"
        old = self._touch(
            sessions / "rollout-old.jsonl",
            json.dumps({"payload": {"cwd": self.work}}) + "\n",
            self.now - 120,
        )
        new = self._touch(
            sessions / "rollout-new.jsonl",
            json.dumps({"payload": {"cwd": self.work}}) + "\n",
            self.now - 60,
        )
        self._touch(
            sessions / "rollout-other.jsonl",
            json.dumps({"payload": {"cwd": self.other}}) + "\n",
            self.now - 10,
        )
        self._symlink(sessions / "rollout-broken.jsonl", self.tmp / "missing-target.jsonl")
        bot = {"kind": "codex", "work_dir": self.work, "env": {"CODEX_HOME": str(codex_home)}, "opts": {}}
        self.assertEqual(peek.session_for(bot), str(new))
        # Ensure descending mtime order is preserved if newer file disappears before stat
        real_getmtime = os.path.getmtime

        def vanish_new(p):
            if str(p) == str(new):
                raise FileNotFoundError(str(p))
            return real_getmtime(p)

        with mock.patch.object(os.path, "getmtime", side_effect=vanish_new):
            self.assertEqual(peek.session_for(bot), str(old))

    def test_claudecode_skips_broken_symlink_and_picks_newest(self):
        peek = load_peek()
        cfg_dir = self.tmp / "claude"
        bot = {"kind": "claudecode", "work_dir": self.work, "env": {"CLAUDE_CONFIG_DIR": str(cfg_dir)}, "opts": {}}
        proj = Path(peek.claude_dir(bot))
        old = self._touch(proj / "old.jsonl", "{}\n", self.now - 120)
        new = self._touch(proj / "new.jsonl", "{}\n", self.now - 30)
        self._symlink(proj / "broken.jsonl", self.tmp / "missing-claude.jsonl")
        self.assertEqual(peek.session_for(bot), str(new))
        real_getmtime = os.path.getmtime

        def vanish_new(p):
            if str(p) == str(new):
                raise FileNotFoundError(str(p))
            return real_getmtime(p)

        with mock.patch.object(os.path, "getmtime", side_effect=vanish_new):
            self.assertEqual(peek.session_for(bot), str(old))

    def test_dsh_skips_broken_symlink_and_picks_newest_matching_session(self):
        peek = load_peek()
        dsh_home = self.tmp / "dsh"
        old = self._touch(
            dsh_home / "sessions" / "-work" / "s1" / "session.v4.jsonl",
            json.dumps({"cwd": self.work}) + "\n",
            self.now - 120,
        )
        new = self._touch(
            dsh_home / "sessions" / "-work" / "s2" / "session.v4.jsonl",
            json.dumps({"cwd": self.work}) + "\n",
            self.now - 30,
        )
        self._symlink(
            dsh_home / "sessions" / "-work" / "s3" / "session.v4.jsonl",
            self.tmp / "missing-dsh.jsonl",
        )
        bot = {"kind": "dsh", "work_dir": self.work, "env": {}, "opts": {"env": {"DSH_HOME": str(dsh_home)}}}
        self.assertEqual(peek.session_for(bot), str(new))
        real_getmtime = os.path.getmtime

        def vanish_new(p):
            if str(p) == str(new):
                raise FileNotFoundError(str(p))
            return real_getmtime(p)

        with mock.patch.object(os.path, "getmtime", side_effect=vanish_new):
            self.assertEqual(peek.session_for(bot), str(old))

    def test_antigravity_skips_broken_symlink_and_picks_newest(self):
        peek = load_peek()
        fake_home = self.tmp / "home"
        conv = fake_home / ".gemini" / "antigravity-cli" / "conversations"
        valid = self._touch(conv / "a.db", "db", self.now - 60)
        self._symlink(conv / "broken.db", self.tmp / "missing.db")
        bot = {"kind": "antigravity", "work_dir": self.work, "env": {}, "opts": {}}
        with mock.patch.object(peek, "HOME", str(fake_home)):
            self.assertEqual(peek.session_for(bot), str(valid))

    def test_newest_skips_oserror_and_returns_none_when_all_fail(self):
        peek = load_peek()
        broken = self._symlink(self.tmp / "broken.jsonl", self.tmp / "nope.jsonl")
        unreadable = self._touch(self.tmp / "unreadable.jsonl", "{}\n", self.now - 10)
        valid = self._touch(self.tmp / "valid.jsonl", "{}\n", self.now - 30)
        real_getmtime = os.path.getmtime

        def deny_unreadable(p):
            if str(p) == str(unreadable):
                raise PermissionError(str(p))
            return real_getmtime(p)

        with mock.patch.object(os.path, "getmtime", side_effect=deny_unreadable):
            self.assertEqual(peek.newest([str(broken), str(unreadable), str(valid)]), str(valid))
            self.assertIsNone(peek.newest([str(broken), str(unreadable)]))

    def test_summarize_and_detail_survive_vanished_session_mtime(self):
        peek = load_peek()
        ghost = str(self.tmp / "ghost.db")
        bot_ag = {"label": "AG", "name": "ag", "kind": "antigravity", "work_dir": self.work, "env": {}, "opts": {}}
        bot_cc = {"label": "CC", "name": "cc", "kind": "claudecode", "work_dir": self.work, "env": {}, "opts": {}}
        with mock.patch.object(peek, "session_for", return_value=ghost), mock.patch.object(
            peek, "_iso_check", return_value=False
        ):
            self.assertIn("written ?", peek.summarize(bot_ag))
            self.assertIn("written ?", peek.summarize(bot_cc))
            out = io.StringIO()
            with redirect_stdout(out):
                peek.detail(bot_ag, 5)
            self.assertIn("last written ?", out.getvalue())

    def test_dsh_home_survives_vanished_cmd_script(self):
        peek = load_peek()
        cmd = self._touch(self.tmp / "dsh-wrapper.sh", "export DSH_HOME=/should/not/crash\n", self.now)
        with mock.patch.object(os.path, "getsize", side_effect=FileNotFoundError(str(cmd))):
            got = peek.dsh_home({"cmd": str(cmd), "env": {}})
        self.assertTrue(got)


if __name__ == "__main__":
    unittest.main(verbosity=2)
