"""The trial gate must not downgrade fence-guard's deny to observe-only (it is a path check, nothing to replay)."""
import importlib.util
import os
import subprocess
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))


def load_run():
    spec = importlib.util.spec_from_file_location("hook_run", os.path.join(HERE, "run.py"))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


class FenceGuardGate(unittest.TestCase):
    def test_deny_survives_trial_gate(self):
        run = load_run()
        deny = '{"hookSpecificOutput": {"permissionDecision": "deny"}}'
        proc = subprocess.CompletedProcess([], 0, deny, "")
        self.assertEqual(run.trial_gate(proc, "fence-guard", "s", "x").stdout, deny)


if __name__ == "__main__":
    unittest.main()
