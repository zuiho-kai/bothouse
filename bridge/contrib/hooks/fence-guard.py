#!/usr/bin/env python3
"""PreToolUse(file-writing tools): refuse a write outside the channel's folders or on a protected file.

The path rule lives only in the bridge (scope.FenceCheckEnv); this hook just asks `<bridge> fence-check <path>`.
The session env carries the rule's inputs (BOTHOUSE_FENCE_*, set by scope.FenceEnv when the session is fenced).
No BOTHOUSE_FENCE_DIRS = no fence (full access, no bound folder) = pass. The fence is on but the checker cannot run
= deny (fail closed)."""
import json, os, subprocess, sys

PATH_KEYS = ("file_path", "path", "filePath", "notebook_path")


def paths(inp):
    out = []
    for e in [inp] + list(inp.get("edits") or []):
        if isinstance(e, dict):
            out += [e[k] for k in PATH_KEYS if isinstance(e.get(k), str) and e[k]]
    return out


def deny(reason):
    print(json.dumps({"hookSpecificOutput": {"hookEventName": "PreToolUse", "permissionDecision": "deny",
                                             "permissionDecisionReason": reason}}, ensure_ascii=False))


def main():
    if not os.environ.get("BOTHOUSE_FENCE_DIRS"):
        return
    try:
        d = json.load(sys.stdin)
    except ValueError:
        d = {}
    ps = paths(d.get("tool_input") or {})
    if not ps:
        return
    exe = os.environ.get("BOTHOUSE_FENCE_BIN", "")
    try:
        r = subprocess.run([exe, "fence-check", *ps], capture_output=True, text=True, timeout=8)
    except (OSError, subprocess.SubprocessError):
        deny("folder fence: the path checker could not run, so the write is refused.")
        return
    if r.returncode == 0:
        return
    deny("folder fence: " + ((r.stderr or "").strip() or "write refused") +
         " Write only inside this channel's folders and not on protected files.")


main()
