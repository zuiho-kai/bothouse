#!/usr/bin/env python3
"""Stop: check the final reply of a turn against report rules that can be judged mechanically.

Built in (on unless the config sets "test_evidence": false):
  test-evidence  the reply says tests / CI passed, but in this turn no test command ran (go test, pytest,
                 npm test, gh pr checks, ...), no tool output looks like a test run, and the reply does not say the
                 tests were not run.

Configured (nothing by default; a team writes its own reporting style here, the product ships none):
  <data_dir>/hooks/rule-check.json, overridden key by key by the role's .bothouse/rule-check.json
  {
    "test_evidence": true,
    "reports": [                       # a reply that starts with "starts_with" must follow this layout
      {"name": "status-report", "starts_with": "Summary:",
       "sections": ["Summary:", "Impact:", "Next:"],
       "max_sentences": 3,              # per section; optional
       "max_numbers": 5,                # whole report; optional
       "forbid": ["path", "code", "table"]}   # optional: file paths, code names / backticks / #123, markdown tables
    ],
    "claims": [                        # a reply matching "claim" must also match "unless_text"
      {"name": "merge-needs-test-status", "claim": "\\bmerged\\b", "unless_text": "tests: (run|not run)"}
    ]
  }

Called by run.py at Stop on the same host hook as reply-check (no per-role settings change). As a new check it
goes through gate_trials: it only logs (gate-trials.tsv) until a replay on real replies is recorded as passing,
then it blocks once per turn. Switch it off per role with `run.py --role <dir> off rule-check`.
Command line: rule-check.py --text <reply file> [--transcript <jsonl>] [--config <json>] prints the hits.
Errors in this script let the reply through.
"""
import json
import os
import re
import sys

CHECK = "rule-check"

CLAIM = re.compile(
    r"(?:\b(?:all\s+)?(?:unit\s+)?tests?\b|\bCI\b|\bchecks\b)\s+(?:(?:are|is|have|has|all|now)\s+)*(?:pass(?:ed|es|ing)?|green|succeeded)"
    r"|(?:测试|单测|用例|CI|检查)\s*(?:已经?|都|全部|全)?\s*(?:通过|过了|全绿|绿了|是绿的)", re.I)
# a claim preceded by a negation or a condition ("not all tests pass", "if the tests pass", "等测试通过") is no claim
NEGATED = re.compile(r"没|未|不|\bnot\b|n't|\bnever\b|\bif\b|\bonce\b|\bwhen\b|\bafter\b|如果|等|之后", re.I)
NOT_RUN = re.compile(r"未跑|没跑|没测|未测|没有跑|跳过|not\s+run|didn't\s+run|did\s+not\s+run|skipped|untested", re.I)
TEST_CMD = re.compile(
    r"\bgo\s+test\b|\bpytest\b|\bpython3?\s+(?:-\w+\s+)*-m\s+(?:pytest|unittest)\b|\bpython3?\s+(?:-\w+\s+)*\S*test\w*\.py\b"
    r"|\b(?:npm|pnpm|yarn)\s+(?:run\s+)?test\b|\bnode\s+--test\b|\bcargo\s+test\b|\bmake\s+(?:\w+-)?test\b"
    r"|\bgo\s+vet\b|\bjest\b|\bvitest\b|\bmvn\s+test\b|\bgradle\w*\s+test\b|\btestrun\b"
    r"|\bgh\s+pr\s+checks\b|\bgh\s+run\s+(?:view|watch)\b")
TEST_OUTPUT = re.compile(r"\bRan \d+ tests?\b|\b\d+ passed\b|^--- (?:PASS|FAIL)|^ok\s+\S+\s+[\d.]+s|^(?:PASS|FAIL)\s*$"
                         r"|\btests? \d+\b.*\bpass \d+\b|\bpass\s+\d+\b|\bfail\s+\d+\b", re.M)

FENCE = re.compile(r"```.*?```", re.S)
URL = re.compile(r"https?://\S+")
FORBID = {
    "path": re.compile(r"(?:~|/Users|/home|/opt|/tmp|\.\.?)/[\w.\-/]+|\b[\w\-]+\.(?:md|py|go|json|toml|tsv|log|sh|txt|jsonl|ts|js|yml|yaml|html)\b"),
    "code": re.compile(r"`|#\d{2,}|\b[A-Za-z]+_[A-Za-z0-9_]+\b|\b[a-z]+[A-Z][A-Za-z]+\b"),
    "table": re.compile(r"^\s*\|.*\|\s*$", re.M),
}
SENT_END = re.compile(r"[。！？!?]+|\.(?:\s|$)")
NUMBER = re.compile(r"\d+(?:\.\d+)?")


def load_cfg(cwd, role, path=None):
    cfg = {"test_evidence": True, "reports": [], "claims": []}
    data = os.environ.get("BOTHOUSE_DATA_DIR") or os.environ.get("CC_DATA_DIR") or os.path.expanduser("~/.bothouse")
    paths = [path] if path else [os.path.join(data, "hooks", "rule-check.json"),
                                 os.path.join(role or cwd or "", ".bothouse", "rule-check.json")]
    for p in paths:
        try:
            with open(p, encoding="utf-8") as f:
                d = json.load(f)
        except (OSError, ValueError):
            continue
        for k in ("test_evidence", "reports", "claims"):
            if k in d:
                cfg[k] = d[k]
    return cfg


def last_turn(path):
    """(final reply, this turn's tool commands, this turn's tool outputs) from a Claude Code transcript."""
    texts, cmds, outs = [], [], []
    try:
        with open(os.path.expanduser(path), encoding="utf-8", errors="replace") as f:
            for line in f:
                try:
                    rec = json.loads(line)
                except ValueError:
                    continue
                c = (rec.get("message") or {}).get("content")
                if rec.get("type") == "user":
                    if isinstance(c, str) or (isinstance(c, list) and any(
                            isinstance(b, dict) and b.get("type") == "text" for b in c)):
                        texts, cmds, outs = [], [], []  # a new message from the user starts a new turn
                    for b in c if isinstance(c, list) else []:
                        if isinstance(b, dict) and b.get("type") == "tool_result":
                            r = b.get("content")
                            outs.append(r if isinstance(r, str) else "\n".join(
                                x.get("text") or "" for x in r or [] if isinstance(x, dict)))
                elif rec.get("type") == "assistant":
                    for b in c or []:
                        if not isinstance(b, dict):
                            continue
                        if b.get("type") == "text":
                            texts.append(b.get("text") or "")
                        elif b.get("type") == "tool_use":
                            inp = b.get("input") or {}
                            cmds.append(str(inp.get("command") or ""))
    except (OSError, TypeError):
        pass
    return (texts[-1] if texts else ""), cmds, outs


def test_evidence(reply, cmds, outs):
    body = FENCE.sub("", reply)
    for m in CLAIM.finditer(body):
        if NEGATED.search(body[max(0, m.start() - 12):m.start()]):
            continue
        if NOT_RUN.search(body) or any(TEST_CMD.search(c) for c in cmds) or any(TEST_OUTPUT.search(o) for o in outs):
            return None
        return f"says \"{m.group(0).strip()}\" but no test ran in this turn and the reply does not say tests were not run"
    return None


def report_rule(rule, reply):
    body = URL.sub("", FENCE.sub("", reply))
    start = rule.get("starts_with") or ""
    if not start or not body.lstrip().startswith(start):
        return None
    heads = rule.get("sections") or []
    why = []
    missing = [h for h in heads if h not in body]
    if missing:
        why.append("missing " + " ".join(missing))
    segs = []
    for h in heads:
        i = body.find(h)
        if i < 0:
            continue
        rest = body[i + len(h):]
        ends = [rest.find(x) for x in heads if rest.find(x) >= 0]
        gap = re.search(r"\n\s*\n", rest)
        seg = rest[:min(ends + ([gap.start()] if gap else []) or [len(rest)])].strip()
        segs.append(seg)
        n = len([s for s in SENT_END.split(re.sub(r"\n+", "。", seg)) if s.strip()])
        if rule.get("max_sentences") and n > int(rule["max_sentences"]):
            why.append(f"{h} has {n} sentences (max {rule['max_sentences']})")
    part = "\n".join(segs)
    if rule.get("max_numbers") is not None:
        n = len(NUMBER.findall(part))
        if n > int(rule["max_numbers"]):
            why.append(f"{n} numbers (max {rule['max_numbers']})")
    for k in rule.get("forbid") or []:
        m = FORBID[k].search(part) if k in FORBID else None
        if m:
            why.append(f"{k}: {m.group(0)[:40]}")
    return "; ".join(why) or None


def claim_rule(rule, reply):
    body = FENCE.sub("", reply)
    m = re.search(rule.get("claim") or r"(?!x)x", body)
    if not m or re.search(rule.get("unless_text") or r"(?!x)x", body):
        return None
    return f"says \"{m.group(0)}\" without the required statement"


def run(cfg, reply, cmds, outs):
    hits = []
    if cfg.get("test_evidence"):
        w = test_evidence(reply, cmds, outs)
        if w:
            hits.append(("test-evidence", w))
    for r in cfg.get("reports") or []:
        w = report_rule(r, reply)
        if w:
            hits.append((r.get("name") or "report", w))
    for r in cfg.get("claims") or []:
        w = claim_rule(r, reply)
        if w:
            hits.append((r.get("name") or "claim", w))
    return hits


def main():
    args = sys.argv[1:]
    if args[:1] == ["--text"]:
        opts = dict(zip(args[2::2], args[3::2]))
        with open(args[1], encoding="utf-8") as f:
            reply = f.read()
        _, cmds, outs = last_turn(opts.get("--transcript") or "")
        hits = run(load_cfg(None, None, opts.get("--config")), reply, cmds, outs)
        for n, w in hits:
            print(f"{n}: {w}")
        if not hits:
            print("pass")
        sys.exit(3 if hits else 0)
    try:
        payload = json.load(sys.stdin)
    except ValueError:
        return
    if payload.get("hook_event_name") != "Stop" or payload.get("agent_id") or payload.get("stop_hook_active"):
        return
    reply, cmds, outs = last_turn(payload.get("transcript_path") or "")
    if isinstance(payload.get("last_assistant_message"), str):
        reply = payload["last_assistant_message"]
    hits = run(load_cfg(payload.get("cwd"), payload.get("bothouse_role")), reply, cmds, outs)
    if hits:
        print(json.dumps({"bothouse_check": CHECK, "decision": "block", "reason":
                          "Report rules not met, fix and send the whole reply again: "
                          + "; ".join(f"{n}: {w}" for n, w in hits)}, ensure_ascii=False))


if __name__ == "__main__":
    try:
        main()
    except Exception as e:  # the check's own error lets the reply through
        print(f"{CHECK}: {e}", file=sys.stderr)
