#!/usr/bin/env python3
"""local_capabilities.py on throwaway repos and directories: unregistered local file blocks, registered local-only
passes, file already in the repo passes, a clean install passes, missing data is never "consistent", the attestation
carries no paths, and release.yml runs the verify step before anything is built or published."""
import io
import json
import os
import re
import subprocess
import sys
import tempfile
import unittest
from contextlib import redirect_stdout

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
import local_capabilities as lc  # noqa: E402

ROOT = os.path.dirname(os.path.dirname(HERE))


def sh(cwd, *cmd):
    subprocess.run(cmd, cwd=cwd, check=True, capture_output=True)


def write(path, text):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w", encoding="utf-8") as f:
        f.write(text)


class Case(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        t = self.tmp.name
        self.repo = os.path.join(t, "repo")
        write(os.path.join(self.repo, "bridge/contrib/hooks/guard.py"), "print('guard')\n")
        write(os.path.join(self.repo, "bridge/contrib/gate/search.py"), "print('search')\n")
        sh(self.repo, "git", "init", "-q", "-b", "develop")
        sh(self.repo, "git", "add", "-A")
        sh(self.repo, "git", "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-qm", "init")
        self.local = os.path.join(t, "home", "hooks")
        # clean install: the local directory holds exactly what the repository ships
        write(os.path.join(self.local, "guard.py"), "print('guard')\n")
        write(os.path.join(self.local, "search.py"), "print('search')\n")
        write(os.path.join(self.local, "notes.txt"), "not managed by the include pattern\n")
        self.cfg_path = os.path.join(t, "data", "release", "local-capabilities.json")
        self.cfg = {"managed": [{"name": "hooks", "local": self.local,
                                 "repo": ["bridge/contrib/hooks", "bridge/contrib/gate"], "include": ["*.py"]}]}
        self.save()

    def tearDown(self):
        self.tmp.cleanup()

    def save(self):
        write(self.cfg_path, json.dumps(self.cfg))

    def run_cmd(self, *argv):
        buf = io.StringIO()
        with redirect_stdout(buf):
            code = lc.main([argv[0], "--repo", self.repo, *argv[1:]])
        return code, buf.getvalue()

    def check(self):
        return self.run_cmd("check", "--config", self.cfg_path, "--ref", "HEAD")

    def test_clean_install_is_consistent(self):
        code, out = self.check()
        self.assertEqual(code, 0, out)
        self.assertIn("compared 2 local files", out)

    def test_new_unregistered_file_blocks(self):
        write(os.path.join(self.local, "private-check.py"), "print('only here')\n")
        code, out = self.check()
        self.assertEqual(code, 1, out)
        self.assertIn("unregistered  hooks/private-check.py", out)
        self.assertIn("BLOCKED", out)

    def test_local_copy_ahead_of_repo_blocks(self):
        write(os.path.join(self.local, "guard.py"), "print('guard v2, never merged')\n")
        code, out = self.check()
        self.assertEqual(code, 1, out)
        self.assertIn("differs", out)
        self.assertIn("bridge/contrib/hooks/guard.py", out)

    def test_registered_local_only_passes_and_is_listed(self):
        write(os.path.join(self.local, "private-check.py"), "print('only here')\n")
        self.cfg["local_only"] = {"hooks/private-check.py": "depends on this machine's media tools"}
        self.save()
        code, out = self.check()
        self.assertEqual(code, 0, out)
        self.assertIn("local-only    hooks/private-check.py  [depends on this machine's media tools]", out)

    def test_stale_registration_reported_not_blocking(self):
        self.cfg["local_only"] = {"hooks/gone.py": "removed"}
        self.save()
        code, out = self.check()
        self.assertEqual(code, 0, out)
        self.assertIn("stale         hooks/gone.py", out)

    def test_missing_data_is_never_consistent(self):
        os.remove(self.cfg_path)
        code, out = self.check()
        self.assertEqual(code, 2, out)
        self.assertIn("NO DATA", out)
        self.assertNotIn("OK:", out)
        self.cfg = {"managed": []}
        self.save()
        self.assertEqual(self.check()[0], 2)
        self.cfg = {"managed": [{"name": "hooks", "local": os.path.join(self.tmp.name, "nope"),
                                 "repo": ["bridge/contrib/hooks"]}]}
        self.save()
        code, out = self.check()
        self.assertEqual(code, 2, out)
        self.assertIn("does not exist", out)

    def test_only_managed_directories_are_read(self):
        write(os.path.join(self.tmp.name, "home", "private", "diary.py"), "secret\n")
        code, out = self.check()
        self.assertEqual(code, 0, out)
        self.assertNotIn("diary", out)

    def test_attest_and_verify(self):
        write(os.path.join(self.local, "private-check.py"), "print('only here')\n")
        code, out = self.run_cmd("attest", "--config", self.cfg_path, "--ref", "HEAD", "--tag", "v9.9.9")
        self.assertEqual(code, 1, out)
        self.assertFalse(os.path.exists(lc.attest_path(self.repo, "v9.9.9")))
        self.assertEqual(self.run_cmd("verify", "--tag", "v9.9.9")[0], 1)

        self.cfg["local_only"] = {"hooks/private-check.py": "machine specific"}
        self.save()
        code, out = self.run_cmd("attest", "--config", self.cfg_path, "--ref", "HEAD", "--tag", "v9.9.9")
        self.assertEqual(code, 0, out)
        with open(lc.attest_path(self.repo, "v9.9.9"), encoding="utf-8") as f:
            text = f.read()
        for leak in (self.local, self.tmp.name, "private-check", "machine specific", os.path.expanduser("~")):
            self.assertNotIn(leak, text)
        rec = json.loads(text)
        self.assertEqual((rec["result"], rec["files_compared"], rec["local_only"]), ("pass", 3, 1))
        sh(self.repo, "git", "add", "-A")
        sh(self.repo, "git", "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-qm", "notes")
        code, out = self.run_cmd("verify", "--tag", "v9.9.9")
        self.assertEqual(code, 0, out)
        self.assertEqual(self.run_cmd("verify", "--tag", "v9.9.8")[0], 1)


class ReleaseWorkflow(unittest.TestCase):
    def test_release_runs_check_before_build_and_publish(self):
        with open(os.path.join(ROOT, ".github/workflows/release.yml"), encoding="utf-8") as f:
            wf = f.read()
        jobs = dict(re.findall(r"(?m)^  ([a-z][\w-]*):\n((?:    .*\n|\s*\n)*)", wf))
        self.assertIn("local-capabilities", jobs)
        self.assertIn("local_capabilities.py verify --tag", jobs["local-capabilities"])

        def needs(job):
            m = re.search(r"(?m)^    needs: *(\[.*\]|\S+)", jobs[job])
            return [] if not m else [n.strip() for n in m.group(1).strip("[]").split(",")]

        def upstream(job, seen=None):
            seen = seen if seen is not None else set()
            for n in needs(job):
                if n not in seen:
                    seen.add(n)
                    upstream(n, seen)
            return seen

        for job in ("build", "build-window", "publish", "dsh-plugin", "desktop-pet", "verify-windows"):
            self.assertIn("local-capabilities", upstream(job), job)


if __name__ == "__main__":
    unittest.main()
