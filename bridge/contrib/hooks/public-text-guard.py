#!/usr/bin/env python3
"""PreToolUse(Bash): keep the user's own words and local details out of public text.

Public text = what a command publishes to the repository host: `gh pr|issue create/edit/comment/review`,
`gh release create/edit`, `gh api` calls on pulls/issues/comments/releases, `git commit` and `git tag -m` in a
repository that has a remote (a commit in a repo with no remote stays local and is not checked). The check reads the
whole command (heredoc bodies included) plus the files it names with --body-file/--notes-file/--file/-F and
gh api `field=@file`.

What is denied (the reason names the kind of hit and how many, never the blocked text itself):
  quote   a passage of 12+ characters (8+ CJK characters or 8+ English words) copied word for word from a message
          the user typed in this session (read from the transcript; tool results, code, identifiers and URLs are
          not counted; in bothouse sessions timer/cron prompts and injected context are skipped and of a workspace
          handoff only the user's-words sections count)
  marker  a term from the machine's own marker list (names, internal nicknames, project code names; the product
          ships none): <data_dir>/hooks/public-text.json or the role's .bothouse/public-text.json
          {"markers": ["..."], "min_quote": 12}
  path    the current user's home directory spelled out (/Users/<name>/..., /home/<name>/...)

Not covered: text published through a browser, an MCP/GitHub API tool other than the Bash commands above,
`curl` to the API, or commits created earlier and only pushed now.

Called by run.py before bash-guard (no per-role settings change); switch it off per role with
`run.py --role <dir> off public-text-guard`. Errors in this script let the command through.
"""
import json
import os
import re
import shlex
import subprocess
import sys

CHECK = "public-text-guard"
TARGET = re.compile(
    r"\bgh\s+(pr\s+(create|edit|comment|review)|issue\s+(create|edit|comment)|release\s+(create|edit))\b"
    r"|\bgh\s+api\b[^\n;&|]*\b(pulls|issues|comments|releases)\b"
    r"|\bgit\s+(?:-C\s+\S+\s+)?(commit|tag)\b")
GIT_LOCAL = re.compile(r"\bgit\s+(?:-C\s+(\S+)\s+)?(?:commit|tag)\b")
HEREDOC = re.compile(r"<<-?\s*(['\"]?)(\w+)\1([^\n]*)\n.*?\n\s*\2\s*(?=\n|$)", re.S)
DEFAULT_MARKERS = []  # the product ships no private terms; each machine lists its own in public-text.json
# Quote length: 12 characters is about one short Chinese sentence; shorter runs ("做这个"、"能不能") also occur in
# ordinary technical text. A passage counts only when it reads as words, not code: at least 8 CJK characters, or at
# least 8 English words (identifiers such as model_not_found, run ids and file names copied into a commit are not the
# user's words). Replay on 268 real public commands from local sessions: see the PR for #3169.
MIN_QUOTE = 12
MIN_CJK, MIN_WORDS = 8, 8
CJK = re.compile(r"[\u3400-\u9fff\uf900-\ufaff]")
# A bothouse workspace handoff arrives as one user message, mostly written by the lead; only its user's-words
# sections are the user's own text.
HEADER = re.compile(r"\[bothouse sender_id=(\S+)[^\]\n]*\]")
NOT_TYPED = ("<task-notification>", "<system-reminder>", "<command-", "<local-command", "[Bridge identity")
HANDOFF_WORDS = re.compile(r"^#{1,4}\s*用户原话[^\n]*\n(.*?)(?=^#{1,4}\s|\Z)|【决策依据·用户原话】\s*\n(.*?)(?:\n\s*\n|\Z)",
                           re.S | re.M)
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
                if isinstance(c, list):
                    c = "\n".join(b.get("text") or "" for b in c if isinstance(b, dict) and b.get("type") == "text")
                if not isinstance(c, str):
                    continue
                head = HEADER.search(c)
                if head:  # bothouse: the text from the sender header on; timers and cron are not people
                    if head.group(1) in ("timer", "cron"):
                        continue
                    c = c[head.start():]
                    if head.group(1) == "handoff":
                        c = "\n".join(a or b for a, b in HANDOFF_WORDS.findall(c))
                elif c.lstrip().startswith(NOT_TYPED):  # subagent results, reminders, bridge-injected context
                    continue
                out.append(c)
    except (OSError, TypeError):
        pass
    return out


def quote_pieces(messages, min_len):
    pieces = set()
    for m in messages:
        m = CODEISH.sub("\n", BRIDGE_BLOCK.sub("\n", m))
        for p in SPLIT.split(m):
            p = norm(p)
            if len(p.replace(" ", "")) < min_len:
                continue
            if len(CJK.findall(p)) >= MIN_CJK or sum(1 for w in p.split() if w.isalpha()) >= MIN_WORDS:
                pieces.add(p)
    return pieces


def windows(piece, min_len):
    """Every run of the piece long enough to count as a quote on its own: 12-character runs with 8+ CJK characters,
    and runs of 8 consecutive English words. A passage cut out of a longer sentence is caught too."""
    out = set()
    if len(CJK.findall(piece)) >= MIN_CJK:
        for i in range(len(piece) - min_len + 1):
            w = piece[i:i + min_len].strip()
            if len(w) == min_len and len(CJK.findall(w)) >= MIN_CJK:
                out.add(w)
    words = piece.split()
    for i in range(len(words) - MIN_WORDS + 1):
        run = words[i:i + MIN_WORDS]
        if all(w.isalpha() for w in run):
            out.add(" ".join(run))
    return out


def copied(pieces, text, min_len):
    """How many of the user's sentences have a quote-length run copied into the text."""
    return sum(1 for p in pieces if p in text or any(w in text for w in windows(p, min_len)))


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


TEXT_OPTS = {"--title", "-t", "--body", "-b", "--notes", "-n", "--message", "-m"}
FILE_OPTS = {"--body-file", "--notes-file", "--file", "-F"}
FIELD_OPTS = {"-f", "-F", "--field", "--raw-field"}
SEPS = {"&&", "||", ";", "|", "&", "(", ")"}


def published(cmd, cwd):
    """The text a command publishes: option values (--title/--body/--notes/-m, gh api fields), the files named for a
    body, and heredoc bodies fed to the command. The rest of the command line (cd paths, scripts in other heredocs)
    is not published and is not checked."""
    bodies = []

    def keep(m):
        bodies.append(m.group(0).split("\n", 1)[1].rsplit("\n", 1)[0] if "\n" in m.group(0) else "")
        return f" __H{len(bodies) - 1}__ {m.group(3)}"
    flat = HEREDOC.sub(keep, cmd)
    lex = shlex.shlex(flat.replace("\n", " ; "), posix=True, punctuation_chars=True)
    lex.whitespace_split = True
    try:
        toks = list(lex)
    except ValueError:
        return None  # unbalanced quotes: let the shell report it
    unfold = lambda t: re.sub(r"__H(\d+)__", lambda m: bodies[int(m.group(1))], t)
    texts, seg, written = [], [], {}

    def body_of(path):
        return written.get(path) if path in written else read(path, cwd)
    for t in toks + [";"]:
        if t not in SEPS and not set(t) <= set("&|;()"):
            seg.append(t)
            continue
        line = " ".join(seg)
        for i, tok in enumerate(seg[:-1]):  # cat <<EOF > body.md: the file the same command writes, then publishes
            if tok in (">", ">>") or (tok == "tee" and not seg[i + 1].startswith("-")):
                hd = [x for x in seg if re.fullmatch(r"__H\d+__", x)]
                if hd:
                    written[seg[i + 1]] = unfold(hd[0])
        if TARGET.search(line):
            is_api = bool(re.search(r"\bgh\s+api\b", line))
            for i, tok in enumerate(seg):
                nxt = seg[i + 1] if i + 1 < len(seg) else ""
                opt, _, inline = tok.partition("=") if tok.startswith("--") else (tok, "", "")
                if re.fullmatch(r"-[a-zA-Z]+[mF]", opt):  # git commit -qam "msg", -aF file
                    opt = "-" + opt[-1]
                val = inline or nxt
                if is_api and opt in FIELD_OPTS:
                    k, _, v = val.partition("=")
                    texts.append(body_of(v[1:]) if v.startswith("@") else unfold(v))
                elif opt in FILE_OPTS and not is_api:
                    texts.append("" if val == "-" else body_of(val))
                elif opt in TEXT_OPTS:
                    texts.append(unfold(val))
                if "__H" in tok and not any(seg[j] in TEXT_OPTS for j in [i - 1] if j >= 0):
                    texts.append(unfold(tok))  # heredoc fed on stdin (-F -, --body-file -)
        seg = []
    return "\n".join(texts)


def check(cmd, cwd=None, transcript=None, role=None):
    """Return a list of (kind, count) hits; empty when the command publishes nothing or the text is clean."""
    head = HEREDOC.sub(r"<<_\3", cmd)
    m = TARGET.search(head)
    if not m:
        return []
    if m.group(0).startswith("git") and not re.search(r"\bgh\s", head) and not git_has_remote(cmd, cwd):
        return []
    pub = published(cmd, cwd)
    if not pub:
        return []
    cfg = load_cfg(cwd, role)
    text = norm(pub)
    hits = []
    min_len = cfg.get("min_quote") or MIN_QUOTE
    n = copied(quote_pieces(user_messages(transcript or ""), min_len), text, min_len)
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
