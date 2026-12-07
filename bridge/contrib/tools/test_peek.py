import importlib.util
import io
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from contextlib import redirect_stderr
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


if __name__ == "__main__":
    unittest.main(verbosity=2)
