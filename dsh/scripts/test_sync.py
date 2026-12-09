#!/usr/bin/env -S python3 -I
"""Tests for sync.sh: reading upstream.pin.json must work under Windows Git Bash (#2988), where a
POSIX path (/e/...) pasted into node's JS source is not converted and require() fails.

No clone and no checkout: the target is an existing directory inside a throwaway repository, so the
script stops at its "refusing" guard right after reading the pin.
Run: python3 -I dsh/scripts/test_sync.py
"""
import os
import shutil
import subprocess
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
SH = shutil.which('sh') or shutil.which('bash')


@unittest.skipIf(SH is None or shutil.which('git') is None or shutil.which('node') is None, 'needs sh, git and node')
class ReadPin(unittest.TestCase):
    def test_reads_pin_then_refuses_nested_target(self):
        root = tempfile.mkdtemp(prefix='sync-sh-')
        self.addCleanup(shutil.rmtree, root, True)
        os.makedirs(os.path.join(root, 'dsh', 'scripts'))
        shutil.copy(os.path.join(HERE, 'sync.sh'), os.path.join(root, 'dsh', 'scripts', 'sync.sh'))
        shutil.copy(os.path.join(HERE, '..', 'upstream.pin.json'), os.path.join(root, 'dsh', 'upstream.pin.json'))
        subprocess.run(['git', 'init', '--quiet', root], check=True)
        target = os.path.join(root, 'inner')
        os.makedirs(target)
        result = subprocess.run([SH, 'dsh/scripts/sync.sh', 'inner'], cwd=root, capture_output=True, text=True)
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertNotIn('MODULE_NOT_FOUND', result.stderr)
        self.assertIn('refusing', result.stderr)


if __name__ == '__main__':
    unittest.main()
