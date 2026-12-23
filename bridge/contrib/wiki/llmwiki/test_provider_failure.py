"""A bad request must reach the failure cap, while a provider outage stops uncounted."""
from contextlib import ExitStack
import json
import os
from pathlib import Path
import sqlite3
import sys
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(tempfile.mkdtemp(prefix="provider-failure-"))
os.environ.update(WIKI_DIR=str(ROOT), WIKI_BRIDGE_CONFIG=str(ROOT / "absent.toml"),
                  AGENT_SESSIONS_DIR=str(ROOT / "sessions"))
sys.path.insert(0, os.environ.get("WIKI_PROPOSAL_SOURCE", str(Path(__file__).resolve().parent)))
import ingest as I


REQUEST_ERRORS = ("400 Bad Request", "404 Not Found", "422 Unprocessable Entity", "invalid_request_error",
                  "400 Invalid value at input[512]", "invalid_request_error: string too long, max length 500",
                  "400: maximum 429 items", "400: invalid quota field; rate limit must be 500",
                  "404: resource 503 not found", "422: invalid authentication_error field")


def failure(message):
    return I.codex_retry.failure([message if isinstance(message, dict) else dict(message=message)],
                                "thread", "turn.failed", set())


class ProviderFailure(unittest.TestCase):
    def setUp(self):
        # model skips (codex_retry.skip, kept in STATE) are per test: one test's empty balance must not skip the next's calls
        state = patch.object(I, "STATE", Path(tempfile.mkdtemp(dir=ROOT)) / "state.sqlite")
        state.start()
        self.addCleanup(state.stop)

    def test_request_errors_are_not_provider_outages(self):
        for message in REQUEST_ERRORS:
            with self.subTest(message=message):
                out = failure(message)
                self.assertEqual(out.reason, "request_rejected")
                self.assertFalse(out.provider_down)

    def test_auth_quota_rate_and_transport_failures_are_provider_outages(self):
        for message in ("401 Unauthorized", "403 Forbidden", "429 Too Many Requests", "usage limit",
                        "quota exceeded", "rate limit exceeded", "authentication_error", "permission_denied",
                        "503 Service Unavailable", "failed to connect to responses websocket"):
            with self.subTest(message=message):
                self.assertTrue(failure(message).provider_down)

    def test_structured_status_controls_classification_over_body_and_stderr(self):
        for field in ("status", "http_status", "status_code", "http_status_code"):
            for status in (400, 404, 422, 0, 401, 403, 429, 500, 503):
                with self.subTest(field=field, status=status):
                    error = {field: str(status), "type": "invalid_request_error",
                             "message": "400: quota field has maximum 503 items"}
                    out = I.codex_retry.failure([error], "thread", "turn.failed", set(),
                                                stderr="HTTP status 503; quota exceeded")
                    self.assertEqual(out.provider_down, status in (0, 401, 403, 429, 500, 503))
        out = failure({"error": {"status": 400, "message": "HTTP 503; quota field invalid"}})
        self.assertEqual(out.reason, "request_rejected")
        self.assertFalse(out.provider_down)

    def test_body_numbers_and_stderr_do_not_override_request_failure(self):
        for message in ("400 Invalid value at input[512]", "400 invalid_request_error: max length 500"):
            with self.subTest(message=message):
                out = I.codex_retry.failure([{"message": message}], "thread", "turn.failed", set(),
                                            stderr="HTTP status 503; quota field invalid")
                self.assertEqual(out.reason, "request_rejected")
                self.assertFalse(out.provider_down)
        for message in ("invalid value at input[512]", "string too long, max length 500", "maximum 429 items"):
            with self.subTest(message=message):
                out = failure(message)
                self.assertFalse(out.provider_down)
                self.assertEqual(out.reason, "failure")

    def test_401_status_overrides_invalid_request_error_and_stops_uncounted(self):
        for message in (
                {"status": 401, "type": "invalid_request_error"},
                'unexpected status 401 Unauthorized: {"error":{"type":"invalid_request_error"}}'):
            with self.subTest(message=message):
                db, logs, invoke, down = self.run_queue(message, paid_fallback=True)
                self.assertTrue(down)
                self.assertEqual({call.args[2] for call in invoke.call_args_list}, {"ingest aaaaaaaa facts"})
                self.assertEqual(db.execute("SELECT id,n FROM fails").fetchall(),
                                 [("aaaaaaaa", I.MAX_FAILS - 1)])
                self.assertEqual(db.execute("SELECT * FROM ingested").fetchall(), [])

    def test_429_status_overrides_invalid_request_error_and_stops_uncounted(self):
        for message in (
                {"error": {"status": 429, "type": "invalid_request_error"}},
                'HTTP/1.1 429 Too Many Requests: {"error":{"type":"invalid_request_error"}}'):
            with self.subTest(message=message):
                db, logs, invoke, down = self.run_queue(message, paid_fallback=True)
                self.assertTrue(down)
                self.assertEqual({call.args[2] for call in invoke.call_args_list}, {"ingest aaaaaaaa facts"})
                self.assertEqual(db.execute("SELECT id,n FROM fails").fetchall(),
                                 [("aaaaaaaa", I.MAX_FAILS - 1)])
                self.assertEqual(db.execute("SELECT * FROM ingested").fetchall(), [])

    def test_quota_field_text_without_status_is_not_an_outage(self):
        message = "Invalid quota field x (400)"
        self.assertEqual(I.codex_retry.response_statuses([{"message": message}], ""), [])
        db, logs, invoke, down = self.run_queue(message)
        self.assertFalse(down)
        self.assertEqual({call.args[2] for call in invoke.call_args_list},
                         {"ingest aaaaaaaa facts", "ingest bbbbbbbb facts"})
        self.assertEqual(db.execute("SELECT id,n FROM fails ORDER BY id").fetchall(),
                         [("aaaaaaaa", I.MAX_FAILS), ("bbbbbbbb", 1)])

    def test_number_at_start_of_later_body_line_is_not_a_status(self):
        message = "bad schema:\n500 items max"
        self.assertEqual(I.codex_retry.response_statuses([{"message": message}], ""), [])
        db, logs, invoke, down = self.run_queue(message)
        self.assertFalse(down)
        self.assertEqual({call.args[2] for call in invoke.call_args_list},
                         {"ingest aaaaaaaa facts", "ingest bbbbbbbb facts"})
        self.assertEqual(db.execute("SELECT id,n FROM fails ORDER BY id").fetchall(),
                         [("aaaaaaaa", I.MAX_FAILS), ("bbbbbbbb", 1)])

    def test_http_status_diagnostics_still_identify_provider_failure(self):
        for message in ("HTTP/1.1 503 Service Unavailable", "unexpected HTTP status: 503",
                        "exceeded retry limit, last status: 429 Too Many Requests", "status code=401"):
            with self.subTest(message=message):
                self.assertTrue(failure(message).provider_down)

    def test_stderr_counts_only_its_last_line_and_a_status_written_as_one(self):
        for stderr in ("exit status 0", "status: 0 servers ready", "503 lines skipped",
                       "plugin catalog fetch failed status=404\nERROR codex_core: turn aborted",
                       "HTTP 503 from plugin registry\nERROR codex_core: turn aborted\n"):
            with self.subTest(stderr=stderr):
                self.assertEqual(I.codex_retry.response_statuses([], stderr), [])
                out = I.codex_retry.failure([], "thread", "turn.failed", set(), stderr=stderr)
                self.assertEqual((out.reason, out.provider_down), ("failure", False))
        for stderr, status in (
                ("ERROR codex_api::endpoint::responses_websocket: failed to connect to Responses WebSocket stage=Unknown\n"
                 "ERROR codex_login::auth::manager: Failed to refresh token status=401 Unauthorized\n", 401),
                ("HTTP 0: transport error", 0), ("unexpected HTTP status: 503", 503)):
            with self.subTest(stderr=stderr):
                self.assertEqual(I.codex_retry.response_statuses([], stderr), [status])
                self.assertTrue(I.codex_retry.failure([], "thread", "turn.failed", set(), stderr=stderr).provider_down)

    def assert_text_refusal_stops_uncounted(self, message):
        self.assertEqual(I.codex_retry.response_statuses([message], ""), [])
        db, logs, invoke, down = self.run_queue(message, paid_fallback=True)
        self.assertTrue(down)
        self.assertEqual({call.args[2] for call in invoke.call_args_list}, {"ingest aaaaaaaa facts"})
        self.assertEqual(db.execute("SELECT id,n FROM fails").fetchall(),
                         [("aaaaaaaa", I.MAX_FAILS - 1)])
        self.assertEqual(db.execute("SELECT * FROM ingested").fetchall(), [])

    def test_rate_limit_exceeded_without_status_stops_uncounted(self):
        self.assert_text_refusal_stops_uncounted("Rate limit exceeded")

    def test_rate_limit_reached_with_details_without_status_stops_uncounted(self):
        self.assert_text_refusal_stops_uncounted("Rate limit reached for gpt-x in organization example")

    def test_quota_exceeded_with_details_without_status_stops_uncounted(self):
        self.assert_text_refusal_stops_uncounted(
            "Quota exceeded for quota metric 'Generate Content API requests per minute'")

    def test_complete_refusal_phrases_allow_trailing_details(self):
        for message in ("Quota exhausted for this account", "Too many requests, try again later",
                        "You exceeded your current quota, please check billing"):
            with self.subTest(message=message):
                self.assert_text_refusal_stops_uncounted(message)

    def test_leading_zero_tool_count_is_not_status_but_http_zero_is(self):
        message = "0 tool calls succeeded"
        self.assertEqual(I.codex_retry.response_statuses([message], ""), [])
        self.assertFalse(failure(message).provider_down)
        for diagnostic in ("HTTP 0: transport error", "status=0", "unexpected HTTP status: 0"):
            with self.subTest(diagnostic=diagnostic):
                self.assertEqual(I.codex_retry.response_statuses([diagnostic], ""), [0])
                self.assertTrue(failure(diagnostic).provider_down)

    def test_structured_status_strips_surrounding_whitespace(self):
        for field in ("status", "http_status", "status_code", "http_status_code"):
            for status in (400, 404, 422, 0, 401, 403, 429, 500, 503):
                with self.subTest(field=field, status=status):
                    error = {field: " " + str(status) + " ", "type": "invalid_request_error",
                             "message": "400: quota field has maximum 503 items"}
                    self.assertEqual(I.codex_retry.response_statuses([error], ""), [status])
                    self.assertEqual(failure(error).provider_down, status in (0, 401, 403, 429, 500, 503))

    def test_production_diagnostics_from_main_and_three_roles(self):
        samples = json.loads(Path(__file__).with_name("provider_failure_samples.json").read_text())
        for sample in samples:
            with self.subTest(source=sample["source"]):
                self.assertEqual(I.codex_retry.response_statuses(sample["errors"], sample["stderr"]),
                                 sample["statuses"])
                out = I.codex_retry.failure(sample["errors"], "thread", "turn.failed", set(),
                                            stderr=sample["stderr"])
                self.assertEqual(out.provider_down, sample["provider_down"])

    def run_queue(self, message, paid_fallback=False, db=None):
        role = hasattr(I, "ROUTE_DOWN")
        if db is not None:
            return self.queue_round(db, message, paid_fallback)
        db = sqlite3.connect(":memory:")
        self.addCleanup(db.close)
        db.executescript("CREATE TABLE ingested(id TEXT PRIMARY KEY, offset INT, at REAL);"
                         "CREATE TABLE reviewed(id TEXT PRIMARY KEY, offset INT, at REAL);"
                         "CREATE TABLE pending_parts(id TEXT PRIMARY KEY, end INT, chunk TEXT, part INT);")
        # The block contract stores a read position per fail row (#1852); the offset column exists either way now.
        db.execute("CREATE TABLE fails(id TEXT PRIMARY KEY, n INT, offset INT)")
        db.execute("INSERT INTO fails VALUES (?,?,?)", ("aaaaaaaa", I.MAX_FAILS - 1, 0))
        return self.queue_round(db, message, paid_fallback)

    def queue_round(self, db, message, paid_fallback):
        role = hasattr(I, "ROUTE_DOWN")
        items = [dict(id=sid, start=0, end=10, path=ROOT / (sid + ".jsonl"), title="配置", cwd="/test",
                      date="2026-11-20", text="USER: 配置有变化") for sid in ("aaaaaaaa", "bbbbbbbb")]
        def prepare(root, text, rules, call, label, **kw):
            self.assertIsNone(call("facts", I.propose.FACTS_SCHEMA, label + " facts"))
            return None
        with ExitStack() as stack:
            stack.enter_context(patch.multiple(I, WIKI=ROOT, WORK=ROOT, REPO=ROOT, PREFETCH=None))
            mocks = {}
            for name in ("sync_work", "propose_dir", "discard", "candidates_note", "reject_streaks", "alert",
                         "lint_errors"):
                if hasattr(I, name):
                    mocks[name] = stack.enter_context(patch.object(I, name, return_value=""))
            self.alerts = mocks.get("alert")
            if role:
                stack.enter_context(patch.object(I, "role_rules", return_value=([], None)))
            else:
                stack.enter_context(patch.object(I, "round_ready", return_value=True))
                stack.enter_context(patch.object(I, "pending_transactions", return_value=[]))
                stack.enter_context(patch.object(I, "pending_ingest", return_value=False))
                stack.enter_context(patch.object(I, "git", return_value="base"))
                stack.enter_context(patch.object(I.block_contract, "freeze", return_value={}))
            logs = stack.enter_context(patch.object(I, "log"))
            fallback = stack.enter_context(patch.object(I, "model_pass", return_value=False))
            invoke = stack.enter_context(patch.object(I, "codex_json", return_value=(False, failure(message), 0, "thread")))
            stack.enter_context(patch.object(I.propose, "prepare", side_effect=prepare))
            engines = ["codex", "sonnet"] if paid_fallback else ["codex"]
            if role:
                I._ingest_batches(db, [[(it, it["text"])] for it in items], engines, False)
                down = I.ROUTE_DOWN
            else:
                I._ingest_proposal_batches(db, items, engines, {})
                down = I.provider_down
            fallback.assert_not_called()
        return db, logs, invoke, down

    def test_bad_batch_counts_reaches_cap_and_does_not_block_next_batch(self):
        for message in REQUEST_ERRORS:
            with self.subTest(message=message):
                db, logs, invoke, down = self.run_queue(message)
                self.assertFalse(down)
                self.assertEqual({call.args[2] for call in invoke.call_args_list},
                                 {"ingest aaaaaaaa facts", "ingest bbbbbbbb facts"})
                self.assertEqual(db.execute("SELECT id,n FROM fails ORDER BY id").fetchall(),
                                 [("aaaaaaaa", I.MAX_FAILS), ("bbbbbbbb", 1)])
                self.assertEqual(db.execute("SELECT * FROM ingested").fetchall(), [])
                self.assertTrue(any("after" in str(call) and "failed runs" in str(call) for call in logs.call_args_list))

    def test_global_refusal_stops_before_fallback_without_counting(self):
        for message in ("401 Unauthorized", "429 Too Many Requests", "usage limit"):
            with self.subTest(message=message):
                db, logs, invoke, down = self.run_queue(message, paid_fallback=True)
                self.assertTrue(down)
                self.assertEqual({call.args[2] for call in invoke.call_args_list}, {"ingest aaaaaaaa facts"})
                self.assertEqual(db.execute("SELECT id,n FROM fails").fetchall(), [("aaaaaaaa", I.MAX_FAILS - 1)])
                self.assertEqual(db.execute("SELECT * FROM ingested").fetchall(), [])

    def test_two_stopped_rounds_in_a_row_alert(self):
        if not hasattr(I, "ROUTE_DOWN"):
            self.skipTest("role wiki ingest only")
        db, *_ = self.run_queue("401 Unauthorized")
        self.alerts.assert_not_called()  # one stopped round may be a blip
        self.run_queue("401 Unauthorized", db=db)
        self.assertEqual([c.args[1] for c in self.alerts.call_args_list], [["route_down"]])
        self.assertEqual(db.execute("SELECT id,n FROM fails").fetchall(), [("aaaaaaaa", I.MAX_FAILS - 1)])  # uncounted

    def test_outage_standby_takes_the_batch_and_the_route_rests(self):
        if not hasattr(I, "OUTAGE_ENGINE"):
            self.skipTest("role wiki ingest only")
        db = sqlite3.connect(":memory:")
        self.addCleanup(db.close)
        db.executescript("CREATE TABLE ingested(id TEXT PRIMARY KEY, offset INT, at REAL);"
                         "CREATE TABLE reviewed(id TEXT PRIMARY KEY, offset INT, at REAL);"
                         "CREATE TABLE pending_parts(id TEXT PRIMARY KEY, end INT, chunk TEXT, part INT);"
                         "CREATE TABLE fails(id TEXT PRIMARY KEY, n INT, offset INT)")
        items = [dict(id=sid, start=0, end=10, path=ROOT / (sid + ".jsonl"), title="配置", cwd="/test",
                      date="2026-12-19", text="USER: 配置有变化") for sid in ("aaaaaaaa", "bbbbbbbb")]
        def prepare(root, text, rules, call, label, **kw):
            self.assertIsNone(call("facts", I.propose.FACTS_SCHEMA, label + " facts"))
            return None
        with ExitStack() as stack:
            stack.enter_context(patch.multiple(I, WIKI=ROOT, WORK=ROOT, REPO=ROOT, PREFETCH=None, OUTAGE_ENGINE="haiku"))
            for name in ("sync_work", "propose_dir", "discard", "candidates_note", "reject_streaks", "alert",
                         "lint_errors", "episodes_pass"):
                stack.enter_context(patch.object(I, name, return_value=""))
            stack.enter_context(patch.object(I, "role_rules", return_value=([], None)))
            stack.enter_context(patch.object(I, "log"))
            standby = stack.enter_context(patch.object(I, "model_pass", return_value="changed"))
            invoke = stack.enter_context(patch.object(
                I, "codex_json", return_value=(False, failure("503 Service Unavailable"), 0, "thread")))
            stack.enter_context(patch.object(I.propose, "prepare", side_effect=prepare))
            I._ingest_batches(db, [[(it, it["text"])] for it in items], ["codex"], False)
        # the first batch met the outage and went to the standby; the second went straight to it
        self.assertEqual({call.args[2] for call in invoke.call_args_list}, {"ingest aaaaaaaa facts"})
        self.assertEqual([call.kwargs["engine"] for call in standby.call_args_list], ["haiku", "haiku"])
        self.assertEqual(sorted(r[0] for r in db.execute("SELECT id FROM ingested")), ["aaaaaaaa", "bbbbbbbb"])
        self.assertEqual(db.execute("SELECT * FROM fails").fetchall(), [])
        self.assertIn("route:codex", I.codex_retry.skipped(I.STATE))
        # once the rest window is over the configured route is first again
        with patch.object(I.codex_retry.time, "time", return_value=I.time.time() + I.ROUTE_DOWN_HOURS * 3600 + 1), \
                patch.object(I, "OUTAGE_ENGINE", "haiku"), patch.object(I, "log"):
            self.assertEqual(I.live_engines(["codex"]), ["codex"])


if __name__ == "__main__":
    unittest.main()
