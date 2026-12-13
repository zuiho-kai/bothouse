#!/usr/bin/env python3
"""#2740 kill guard: the guards refuse dangerous targets, and the repository lint keeps it that way.

12-10 21:26 a test script ran `kill -9 -1` (an empty child pid became pgid 1) and killed every process
of the user. This file checks:
  1. guarded_kill (_killguard.py), the killguard CLI and kg_kill (killguard.sh) refuse pid 0/1/negative,
     non-numbers, this process, its parent and its own process group leader, and send nothing then.
     Refusal tests replace the real kill with a recorder, so a broken guard cannot hurt the machine.
  2. They kill exactly the target: a fake child dies, its sibling stays.
  3. Lint over every tracked file: the kill-everything forms never appear; every script sends signals only
     through guarded_kill / kg_kill; every copy of them is identical to the one here.
Run: python3 -I contrib/lead/test_killguard.py
"""
import ast
import importlib.machinery
import importlib.util
import os
import re
import signal
import subprocess
import sys
import tempfile
import time
import unittest
from pathlib import Path
from unittest import mock

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[2]
sys.path.insert(0, str(HERE))
import _killguard  # noqa: E402
from _killguard import KillRefused, guarded_kill  # noqa: E402

GUARD_SH = HERE / "killguard.sh"
CLI = HERE / "killguard"

# The kill-everything forms. `kill -1 <pid>` (numeric HUP) is banned too: it reads like "kill everything".
BANNED = [
    (re.compile(r"\bkill\s+(?:-[A-Za-z0-9]+\s+)*(?:--\s+)?-1\b"), "kill -1 / kill -9 -1"),
    (re.compile(r"\bkillall\b"), "killall"),
    (re.compile(r"\bpkill\s+(?:-\S+\s+)*-[A-Za-z]*f"), "pkill -f"),
    (re.compile(r"\bos\.kill(?:pg)?\(\s*(?:-1|0|1)\s*,"), "os.kill/os.killpg on 0/1/-1"),
    (re.compile(r"\b(?:syscall|unix)\.Kill\(\s*-1\b"), "syscall.Kill(-1, ...)"),
]
# Files allowed to spell a banned form, each because it detects or blocks that form (not uses it).
BANNED_OK = {
    "bridge/contrib/lead/test_killguard.py": "this lint",
    "bridge/contrib/lead/_killguard.py": "the guard explains the incident it blocks",
    "bridge/contrib/lead/killguard": "the guard explains why numeric signals are refused",
    "bridge/contrib/lead/killguard.sh": "the guard explains the incident it blocks",
    "bridge/contrib/hooks/bash-guard.py": "Bash hook that denies pkill -f",
    "bridge/contrib/hooks/test_hooks.py": "tests that the hook denies pkill -f",
    "bridge/contrib/hooks/test_bash_guard_longwait.py": "tests that the hook denies pkill -f",
    "bridge/contrib/hooks/README.md": "documents the pkill -f denial",
    "bridge/contrib/hooks/rules/bash-guard.zh.md": "rule text telling agents not to use pkill -f",
    "bridge/contrib/hooks/rules/bash-guard.en.md": "rule text telling agents not to use pkill -f",
    "bridge/contrib/hooks/rules/_brief.zh.md": "one-line rule summary telling agents pkill -f is blocked (#2898)",
    "bridge/contrib/hooks/rules/_brief.en.md": "one-line rule summary telling agents pkill -f is blocked (#2898)",
    "bridge/core/agent_hooks_test.go": "feeds `pkill -f x` to the hook to see it denied",
}
SKIP_DIRS = ("node_modules/", "vendor/", "testdata/")


def tracked_files():
    try:
        out = subprocess.run(["git", "-C", str(REPO), "ls-files", "-z"], capture_output=True, check=True).stdout
        names = [n for n in out.decode().split("\0") if n]
    except (OSError, subprocess.CalledProcessError):
        names = [str(p.relative_to(REPO)) for p in REPO.rglob("*") if p.is_file() and ".git/" not in str(p)]
    for n in names:
        if any(d in n for d in SKIP_DIRS):
            continue
        p = REPO / n
        if not p.is_file():
            continue
        try:
            text = p.read_text(encoding="utf-8")
        except (UnicodeDecodeError, OSError):
            continue
        yield n, text


def kind(name, text):
    first = text.split("\n", 1)[0]
    if name.endswith(".py") or (first.startswith("#!") and "python" in first):
        return "py"
    if name.endswith((".sh", ".bash", ".zsh")) or (first.startswith("#!") and re.search(r"\b(ba|z)?sh\b", first)):
        return "sh"
    return ""


def canonical_py():
    tree = ast.parse(Path(_killguard.__file__).read_text(encoding="utf-8"))
    return next(ast.dump(n) for n in tree.body if isinstance(n, ast.FunctionDef) and n.name == "guarded_kill")


def kg_kill_blocks(text):
    """(start line, text) of each kg_kill() definition; ends at the first line that is just `}`."""
    lines, out, i = text.split("\n"), [], 0
    while i < len(lines):
        if re.match(r"\s*kg_kill\s*\(\)\s*\{", lines[i]):
            j = i
            while j < len(lines) and lines[j].strip() != "}":
                j += 1
            out.append((i, "\n".join(lines[i:j + 1])))
            i = j
        i += 1
    return out


SH_KILL = re.compile(r"(?:^|[\s;&|({`'\"])kill\s+(\S+)")


def sh_violations(name, text):
    bad, inside = [], set()
    for start, block in kg_kill_blocks(text):
        inside.update(range(start, start + block.count("\n") + 1))
    for i, line in enumerate(text.split("\n")):
        if i in inside or line.lstrip().startswith("#"):
            continue
        for m in SH_KILL.finditer(line):
            if m.group(1) in ("-0", "-l", "-L"):
                continue
            bad.append(f"{name}:{i + 1}: {line.strip()}")
    return bad


def py_violations(name, text, canon):
    try:
        tree = ast.parse(text)
    except SyntaxError:
        return []
    bad, guards = [], []

    def walk(node, in_guard):
        for child in ast.iter_child_nodes(node):
            if isinstance(child, (ast.FunctionDef, ast.AsyncFunctionDef)) and child.name == "guarded_kill":
                guards.append(child)
                walk(child, True)
                continue
            if isinstance(child, ast.Call) and not in_guard:
                f = child.func
                if (isinstance(f, ast.Attribute) and f.attr in ("kill", "killpg")
                        and isinstance(f.value, ast.Name) and f.value.id == "os"):
                    sig = child.args[1] if len(child.args) > 1 else None
                    if not (isinstance(sig, ast.Constant) and sig.value == 0):
                        bad.append(f"{name}:{child.lineno}: os.{f.attr}(...) outside guarded_kill")
                args = child.args[0] if child.args else None
                if isinstance(args, (ast.List, ast.Tuple)) and args.elts:
                    head = args.elts[0]
                    second = args.elts[1] if len(args.elts) > 1 else None
                    if (isinstance(head, ast.Constant) and head.value in ("kill", "pkill", "killall")
                            and not (isinstance(second, ast.Constant) and second.value == "-0")):
                        bad.append(f"{name}:{child.lineno}: runs `{head.value}` outside guarded_kill/killguard")
            walk(child, in_guard)

    walk(tree, False)
    for g in guards:
        if ast.dump(g) != canon:
            bad.append(f"{name}:{g.lineno}: guarded_kill differs from contrib/lead/_killguard.py (copy it verbatim)")
    return bad


class LintTest(unittest.TestCase):
    """New kill-everything forms or unguarded kills anywhere in the repository turn this red."""

    @classmethod
    def setUpClass(cls):
        cls.files = list(tracked_files())
        assert any(n == "bridge/contrib/lead/_killguard.py" for n, _ in cls.files), "lint did not see the repo"

    def test_no_kill_everything_forms(self):
        bad = []
        for name, text in self.files:
            if name in BANNED_OK:
                continue
            for i, line in enumerate(text.split("\n")):
                for rx, what in BANNED:
                    if rx.search(line):
                        bad.append(f"{name}:{i + 1}: {what}: {line.strip()[:120]}")
        self.assertEqual(bad, [], "banned kill-everything forms (#2740); send to exact pids via killguard")

    def test_scripts_kill_only_through_the_guard(self):
        canon, bad = canonical_py(), []
        for name, text in self.files:
            k = kind(name, text)
            if k == "py":
                bad += py_violations(name, text, canon)
            elif k == "sh":
                bad += sh_violations(name, text)
        self.assertEqual(bad, [], "send signals through guarded_kill (python) or kg_kill (shell), see #2740")

    def test_kg_kill_copies_identical(self):
        canon = kg_kill_blocks(GUARD_SH.read_text(encoding="utf-8"))
        self.assertEqual(len(canon), 1)
        bad = [f"{name}:{start + 1}" for name, text in self.files
               for start, block in kg_kill_blocks(text) if block != canon[0][1]]
        self.assertEqual(bad, [], "kg_kill differs from contrib/lead/killguard.sh (copy it verbatim)")

    def test_lint_catches_what_it_should(self):
        # The lint itself: each form below must be caught, so a broken regex cannot pass silently.
        for line in ("kill -9 -1", "kill -KILL -- -1", "kill -1", "killall Dock", "pkill -f foo", "pkill -9 -f x",
                     "os.kill(-1, 9)", "os.killpg(1, signal.SIGKILL)", "syscall.Kill(-1, syscall.SIGKILL)"):
            self.assertTrue(any(rx.search(line) for rx, _ in BANNED), line)
        for line in ("kill -0 $p", "kill -9 -12345", "os.kill(pid, 0)", "skill -1"):
            self.assertFalse(any(rx.search(line) for rx, _ in BANNED), line)
        self.assertTrue(sh_violations("x.sh", "kill -TERM $p\n"))
        self.assertTrue(sh_violations("x.sh", "trap 'kill $PID' EXIT\n"))
        self.assertFalse(sh_violations("x.sh", "kill -0 $p || exit\n# kill $p\nkg_kill -TERM $p\n"))
        canon = canonical_py()
        self.assertTrue(py_violations("x.py", "import os\nos.killpg(p, 9)\n", canon))
        self.assertTrue(py_violations("x.py", "import subprocess\nsubprocess.run(['kill', str(p)])\n", canon))
        self.assertFalse(py_violations("x.py", "import os\nos.kill(p, 0)\np.kill()\n", canon))
        drifted = "def guarded_kill(pid, sig=15, group=False):\n    import os\n    os.kill(pid, sig)\n"
        self.assertTrue(py_violations("x.py", drifted, canon))


def spawn_sleep():
    return subprocess.Popen(["sleep", "60"], start_new_session=True)


def alive(p):
    return p.poll() is None


class PythonGuardTest(unittest.TestCase):
    def test_refuses_dangerous_targets_and_sends_nothing(self):
        sent = []
        with mock.patch.object(_killguard.os, "kill", lambda *a: sent.append(("kill",) + a)), \
                mock.patch.object(_killguard.os, "killpg", lambda *a: sent.append(("killpg",) + a)):
            for pid in (0, 1, -1, -12345, "123", 12.0, None, True, os.getpid(), os.getppid(), os.getpgrp()):
                for group in (False, True):
                    with self.assertRaises(KillRefused, msg=repr(pid)):
                        guarded_kill(pid, signal.SIGKILL, group)
        self.assertEqual(sent, [])

    def test_kills_exactly_the_target(self):
        target, other = spawn_sleep(), spawn_sleep()
        try:
            guarded_kill(target.pid, signal.SIGKILL)
            target.wait(5)
            self.assertFalse(alive(target))
            self.assertTrue(alive(other))
            guarded_kill(other.pid, signal.SIGTERM, group=True)  # its own session: pgid == pid
            other.wait(5)
            self.assertFalse(alive(other))
        finally:
            for p in (target, other):
                if alive(p):
                    p.kill()
                    p.wait()


def load_cli():
    loader = importlib.machinery.SourceFileLoader("killguard_cli", str(CLI))
    spec = importlib.util.spec_from_loader("killguard_cli", loader)
    mod = importlib.util.module_from_spec(spec)
    loader.exec_module(mod)
    return mod


class CliTest(unittest.TestCase):
    def test_refusals_send_nothing(self):
        cli, sent = load_cli(), []
        with mock.patch.object(_killguard.os, "kill", lambda *a: sent.append(a)), \
                mock.patch.object(_killguard.os, "killpg", lambda *a: sent.append(a)):
            for argv in (["-KILL", "-g", "1"], ["-9", "123"], ["-1"], ["-KILL", ""], ["-KILL", "12x"], [],
                         ["-KILL", str(os.getpid())], ["-KILL", str(os.getppid())], ["-KILL", "-g", str(os.getpgrp())]):
                try:
                    rc = cli.main(argv)
                except SystemExit as e:
                    rc = e.code
                self.assertEqual(rc, 2, argv)
        self.assertEqual(sent, [])

    def test_dry_run_lists_then_real_run_kills_only_target(self):
        target, other = spawn_sleep(), spawn_sleep()
        try:
            r = subprocess.run([sys.executable, str(CLI), "-KILL", "--dry-run", str(target.pid)],
                               capture_output=True, text=True)
            self.assertEqual(r.returncode, 0, r.stderr)
            self.assertIn(str(target.pid), r.stdout)
            self.assertIn("sleep", r.stdout)
            self.assertTrue(alive(target))
            r = subprocess.run([sys.executable, str(CLI), "-KILL", str(target.pid)], capture_output=True, text=True)
            self.assertEqual(r.returncode, 0, r.stderr)
            target.wait(5)
            self.assertTrue(alive(other))
        finally:
            for p in (target, other):
                if alive(p):
                    p.kill()
                    p.wait()


def run_sh(body, fake_kill=True):
    """bash with kg_kill sourced; fake_kill replaces `kill` with a recorder (prints SENT ...)."""
    stub = "kill() { echo \"SENT $*\"; }\n" if fake_kill else ""
    script = f"source {GUARD_SH}\n{stub}{body}\n"
    return subprocess.run(["bash", "-c", script], capture_output=True, text=True)


class ShellGuardTest(unittest.TestCase):
    def test_refuses_dangerous_targets_and_sends_nothing(self):
        for args in ("-KILL -g 1", "-KILL 1", "-KILL 0", "-9 123", "-1", '-KILL ""', "-KILL 12x", "-KILL",
                     "-KILL $$", "-KILL $BASHPID", "-KILL $PPID", "-KILL -g $(ps -o pgid= -p $$)",
                     '-KILL "$(ps -o pgid= -p "" 2>/dev/null)"', "-KILL 4242 1"):
            r = run_sh(f"kg_kill {args}; echo rc=$?")
            self.assertIn("rc=2", r.stdout, args)
            self.assertNotIn("SENT", r.stdout, args)

    def test_sends_exact_pid(self):
        r = run_sh("kg_kill -KILL -g 4242 4243; echo rc=$?")
        self.assertIn("SENT -KILL -- -4242", r.stdout)
        self.assertIn("SENT -KILL -- -4243", r.stdout)

    def test_kills_exactly_the_target(self):
        target, other = spawn_sleep(), spawn_sleep()
        try:
            r = run_sh(f"kg_kill -KILL {target.pid}; echo rc=$?", fake_kill=False)
            self.assertIn("rc=0", r.stdout, r.stderr)
            target.wait(5)
            self.assertTrue(alive(other))
        finally:
            for p in (target, other):
                if alive(p):
                    p.kill()
                    p.wait()


if __name__ == "__main__":
    unittest.main(verbosity=2)
