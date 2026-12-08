"""Desktop handoff keeps the original request and schedules one eligible workspace."""
import contextlib
import io
import json
import os
from pathlib import Path
import runpy
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

HERE = Path(__file__).resolve().parent


class DesktopHandoffTest(unittest.TestCase):
    def test_desktop_handoff_uses_the_receipt_origin_and_filtered_pool(self):
        with tempfile.TemporaryDirectory() as fixture:
            root = Path(fixture)
            env = {
                "BOTHOUSE_DATA_DIR": str(root),
                "GATE_SETUP_DIR": str(root),
                "BOARD_DIR": str(root / "board"),
                "CC_PROJECT": "team-lead",
                "CC_SESSION_KEY": "discord:main",
            }
            request = {
                "origin": {"project": "pet", "session": "session-1", "created_at": 42, "request_id": "f" * 32},
                "text": "Investigate the build failure.\nKeep the exact log links.",
                "eligible": ["permitted"],
            }
            calls = []

            def run(argv, **kwargs):
                calls.append(argv)
                return subprocess.CompletedProcess(argv, 0, "timer-1", "")

            with patch.dict(os.environ, env):
                script = runpy.run_path(str(HERE / "ws-handoff"))
                main = script["main"]
                pool = {"parent": "discord:main", "pool": [
                    {"id": "filtered", "name": "工作区1"},
                    {"id": "permitted", "name": "工作区2"},
                ]}
                overrides = {
                    "ws_cmd": lambda *args: pool,
                    "assigner": lambda: None,
                    "append_skeleton": lambda *args: None,
                    "register_refs": lambda *args: None,
                    "record_last": lambda *args: None,
                    "timer_cmd": lambda ws, path, task, nid, **kwargs: ["timer", "add", ws, str(nid)],
                }
                output = io.StringIO()
                with (patch.dict(main.__globals__, overrides), patch.object(Path, "cwd", return_value=root),
                      patch.object(subprocess, "run", side_effect=run),
                      patch.object(script["_recall"], "start", return_value=None),
                      patch.object(script["_recall"], "finish", return_value=""),
                      contextlib.redirect_stdout(output)):
                    main([], desktop=request)
                    with self.assertRaises(FileExistsError):
                        main([], desktop=request)

                notice = output.getvalue().splitlines()[-1]
                self.assertTrue(notice.startswith("DESKTOP_HANDOFF_RECEIPT "))
                receipt = json.loads(notice.split(" ", 1)[1])
                self.assertEqual(receipt, {"board": 1, "workspace": "工作区2"})
                items = script["board"]._read()
                self.assertEqual(len(items), 1)
                item = items[0]
                self.assertEqual(item["desktop"], request["origin"])
                self.assertEqual(item["ws"], "discord:permitted")
                self.assertIn(request["text"], [text for _, text in script["_source"].user_words(item["where"])])
                self.assertEqual(calls[-1], ["timer", "add", "discord:permitted", "1"])
                self.assertEqual(sum(cmd[:2] == ["timer", "add"] for cmd in calls), 1)


if __name__ == "__main__":
    unittest.main()
