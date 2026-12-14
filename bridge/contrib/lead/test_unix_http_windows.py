"""Windows AF_UNIX fallback tests for _bridge.UnixHTTP (what _team talks through)."""
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

_TMP_DATA = tempfile.mkdtemp(prefix="bothouse-test-unix-")
os.environ["CC_DATA_DIR"] = _TMP_DATA
os.environ["BOTHOUSE_DATA_DIR"] = _TMP_DATA

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

import _bridge  # noqa: E402
import _team  # noqa: E402


class WindowsUnixFallbackTest(unittest.TestCase):
    def test_team_channel_history_uses_curl_when_no_af_unix(self):
        fake = subprocess.CompletedProcess(
            args=["curl.exe"],
            returncode=0,
            stdout=json.dumps({"messages": [{"id": "hub-1", "content": "ok"}]}).encode("utf-8") + b"\n200",
            stderr=b"",
        )
        with mock.patch.object(_bridge, "socket", mock.MagicMock(spec=[])), \
             mock.patch.object(_bridge.subprocess, "run", return_value=fake) as mrun, \
             mock.patch.object(_bridge.shutil, "which", return_value="curl.exe"), \
             mock.patch.dict(os.environ, {"CC_DATA_DIR": "/tmp/fake-data", "CC_PROJECT": "gpt"}):
            msgs = _team.channel_history("cloud_web:room-1", limit=10)
        self.assertEqual(msgs, [{"id": "hub-1", "content": "ok"}])
        cmd = mrun.call_args.args[0]
        self.assertIn("--unix-socket", cmd)
        self.assertTrue(any("api.sock" in a for a in cmd))
        self.assertTrue(any("/channel/history?" in a for a in cmd))


if __name__ == "__main__":
    unittest.main()
