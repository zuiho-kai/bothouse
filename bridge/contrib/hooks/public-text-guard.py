#!/usr/bin/env python3
"""PreToolUse(Bash): keep the user's own words and local details out of public text.

Public text = what a command publishes to the repository host: `gh pr|issue create/edit/comment/review`,
`gh release create/edit`, `gh api` calls on pulls/issues/comments/releases, `git commit` and `git tag -m` in a
repository that has a remote (a commit in a repo with no remote stays local and is not checked). The check reads the
whole command (heredoc bodies included) plus the files it names with --body-file/--notes-file/--file/-F and
gh api `field=@file`.

What is denied (the reason names the kind of hit and how many, never the blocked text itself):
  quote   a passage of 12+ characters copied word for word from a message the user typed in this session
          (read from the transcript; tool results, code and URLs in those messages are not counted)
  marker  a term from the marker list: the default is the task-file heading "用户原话" / "user's words"; add your
          own (names, internal nicknames, project code names) in <data_dir>/hooks/public-text.json or the role's
          .bothouse/public-text.json:  {"markers": ["..."], "min_quote": 12}
  path    the current user's home directory spelled out (/Users/<name>/..., /home/<name>/...)

Not covered: text published through a browser, an MCP/GitHub API tool other than the Bash commands above,
`curl` to the API, or commits created earlier and only pushed now.

Called by run.py before bash-guard (no per-role settings change); switch it off per role with
`run.py --role <dir> off public-text-guard`. Errors in this script let the command through.
"""
import json
import os
import re
import subprocess
import sys

CHECK = "public-text-guard"
TARGET = re.compile(
    r"\bgh\s+(pr\s+(create|edit|comment|review)|issue\s+(create|edit|comment)|release\s+(create|edit))\b"
    r"|\bgh\s+api\b[^\n;&|]*\b(pulls|issues|comments|releases)\b"
    r"|\bgit\s+(?:-C\s+\S+\s+)?(commit|tag)\b")
GIT_LOCAL = re.compile(r"\bgit\s+(?:-C\s+(\S+)\s+)?(?:commit|tag)\b")
FILE_OPT = re.compile(r"(?:--body-file|--notes-file|--file|-F)(?:\s+|=)(['\"]?)([^\s'\"]+)\1")
AT_FILE = re.compile(r"=@(['\"]?)([^\s'\"]+)\1")
HEREDOC = re.compile(r"<<-?\s*(['\"]?)(\w+)\1([^\n]*)\n.*?\n\s*\2\s*(?=\n|$)", re.S)
DEFAULT_MARKERS = ["用户原话", "user's words", "user's own words"]
# Quote length: 12 characters is about one short Chinese sentence (one clause of 5 words in English); shorter
# runs ("做这个"、"能不能") also occur in ordinary technical text, so they are not treated as quotes.
MIN_QUOTE = 12
CODEISH = re.compile(r"https?://\S+|`[^`]*`|```.*?```|(?:~|/)[\w.\-]+(?:/[\w.\-]+)+|\b\w+\.\w{1,5}\b", re.S)
BRIDGE_BLOCK = re.compile(r"\[(?:bothouse|Bridge|工作区规矩|团队职责层)[^\]]*\].*?(?=\n\s*\n|\Z)", re.S)
SPLIT = re.compile(r"[\n。！？!?；;，,：:、（）()\[\]【】「」“”\"'<>]+")


def norm(s):
    return re.sub(r"\s+", " ", s).strip().lower()


def load_cfg(cwd, role):
    cfg = {}
    data = os.environ.get("BOTHOUSE_DATA_DIR") or os.environ.get("CC_DATA_DIR") or os.path.expanduser("~/.bothouse")
    for path in (os.path.join(data, "hooks", "public-text.json"),
                 os.path.join(role or cwd or "", ".bothouse", "public-text.json")):
        try:
            with open(path, encoding="utf-8") as f:
                d = json.load(f)
        except (OSError, ValueError):
            continue
        cfg.setdefault("markers", []).extend(str(m) for m in d.get("markers") or [] if str(m).strip())
        if d.get("min_quote"):
            cfg["min_quote"] = int(d["min_quote"])
    return cfg


def user_messages(path):
    """Text the user typed: user records whose content is a string or text blocks (tool results excluded)."""
    out = []
    try:
        with open(os.path.expanduser(path), encoding="utf-8", errors="replace") as f:
            for line in f:
                try:
                    rec = json.loads(line)
                except ValueError:
                    continue
                if rec.get("type") != "user" or rec.get("isMeta"):
                    continue
                c = (rec.get("message") or {}).get("content")
                if isinstance(c, str):
                    out.append(c)
                elif isinstance(c, list):
                    out.extend(b.get("text") or "" for b in c if isinstance(b, dict) and b.get("type") == "text")
    except (OSError, TypeError):
        pass
    return out


def quote_pieces(messages, min_len):
    pieces = set()
    for m in messages:
        m = CODEISH.sub("\n", BRIDGE_BLOCK.sub("\n", m))
        for p in SPLIT.split(m):
            p = norm(p)
            if len(p.replace(" ", "")) >= min_len:
                pieces.add(p)
    return pieces


def read(path, cwd):
    p = os.path.expanduser(path)
    if not os.path.isabs(p):
        p = os.path.join(cwd or os.getcwd(), p)
    try:
        with open(p, encoding="utf-8", errors="replace") as f:
            return f.read(200_000)
    except OSError:
        return ""


def git_has_remote(cmd, cwd):
    m = GIT_LOCAL.search(cmd)
    d = (m.group(1) if m else None) or next(iter(re.findall(r"\bcd\s+(\S+)\s*&&", cmd)[-1:]), None) or cwd
    d = os.path.expanduser((d or "").strip("'\""))
    if d and not os.path.isabs(d):
        d = os.path.join(cwd or os.getcwd(), d)
    try:
        out = subprocess.run(["git", "-C", d or ".", "remote"], capture_output=True, text=True, timeout=5)
    except (OSError, subprocess.SubprocessError):
        return True
    return out.returncode != 0 or bool(out.stdout.strip())


def check(cmd, cwd=None, transcript=None, role=None):
    """Return a list of (kind, count) hits; empty when the command publishes nothing or the text is clean."""
    head = HEREDOC.sub(r"<<_\3", cmd)
    m = TARGET.search(head)
    if not m:
        return []
    if m.group(0).startswith("git") and not re.search(r"\bgh\s", head) and not git_has_remote(cmd, cwd):
        return []
    cfg = load_cfg(cwd, role)
    files = [x.group(2) for x in FILE_OPT.finditer(cmd)] + [x.group(2) for x in AT_FILE.finditer(cmd)]
    text = norm("\n".join([cmd] + [read(p, cwd) for p in files if p != "-"]))
    hits = []
    n = sum(1 for q in quote_pieces(user_messages(transcript or ""), cfg.get("min_quote") or MIN_QUOTE) if q in text)
    if n:
        hits.append(("quote", n))
    n = sum(1 for mk in DEFAULT_MARKERS + cfg.get("markers", []) if norm(mk) in text)
    if n:
        hits.append(("marker", n))
    home = os.path.expanduser("~").rstrip("/")
    if home not in ("", "/") and re.search(re.escape(norm(home)) + r"(?=/|\s|$)", text):
        hits.append(("path", 1))
    return hits


WHY = {"quote": "{n} passage(s) copied word for word from the user's messages",
       "marker": "{n} term(s) from the private marker list",
       "path": "the local home directory path"}


def main():
    try:
        data = json.load(sys.stdin)
    except ValueError:
        return
    if data.get("tool_name") not in ("Bash", "bash"):
        return
    cmd = str((data.get("tool_input") or {}).get("command") or "")
    hits = check(cmd, data.get("cwd"), data.get("transcript_path"), data.get("bothouse_role"))
    if not hits:
        return
    what = "; ".join(WHY[k].format(n=n) for k, n in hits)
    print(json.dumps({"bothouse_check": CHECK, "hookSpecificOutput": {
        "hookEventName": "PreToolUse", "permissionDecision": "deny",
        "permissionDecisionReason":
            f"Public text (PR, issue, comment, release, commit or tag message) contains {what}. "
            "Public text must not carry the user's words, private names or local paths: rewrite it as a neutral "
            "technical description (what changed, why, how it was verified) and run the command again. "
            "公开文本里有用户原话、私有称呼或本机路径，改成中性的技术描述再发。"}}, ensure_ascii=False))


if __name__ == "__main__":
    try:
        main()
    except Exception as e:  # the guard's own error lets the command through
        print(f"{CHECK}: {e}", file=sys.stderr)
