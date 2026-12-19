#!/usr/bin/env python3 -I
"""manuals: 夜里把「同一套操作在两个以上会话里各自从头摸索」的事起草成按需读的手册（skill）。

用户 11-01：「工作区那边经常重复干活……他得重新去摸索……一些操作手册，一些东西他都没有」；「我希望他按需查询」。
dream() 跑完规则候选和今日反思后调 run()（ingest.py）；也能单独跑：

  manuals.py [--since 'YYYY-MM-DD HH:MM'] [--until …] [--dry]   --dry 只列候选不调模型不写

照抄，不自创：
- 找重复：ExpeL（Zhao et al. 2023, arXiv 2308.10144）§4.1 跨多条轨迹对比提炼经验；这里先用程序把每个会话里
  「连着几步在找东西」（find/which/mdfind/ls 通配/grep -r/Glob/Grep）的那段切出来，找的对象（文件名、命令名、
  关键词）在两个以上会话里出现就算同一套操作被重复摸索，交模型判断。
- 起草：Voyager（Wang et al. 2023, arXiv 2305.16291）§2.3 skill library——技能入库时由模型写一段描述，检索只看
  描述；对应这里 SKILL.md 的 frontmatter 只有 name + description（常驻一行），正文按需读（Anthropic Agent Skills
  的 progressive disclosure，同 ~/work/tools/hw/jlc/SKILL.md 人工范本）。
- 已有手册先补充：ACE（arXiv 2510.04618）§3.1 incremental delta update——Curator 只出 ADD 增量，补充先写成正文
  末尾一节「## 补充（日期，自动）」。但只追加不收拢，一晚就把 hw-python-env 补了 8 段重复的（11-02）；用户 11-02
  「不可能每次都手动合并重复段和去掉临时文件夹，你给他做好」→ 每轮收尾 tidy()：自动起草的手册里有「补充」节、
  或系统临时目录（/tmp、/private/tmp）的路径不在「坑」里的，交模型合成一份「起步/坑/出处」，程序校验（frontmatter
  原样、旧出处会话 id 一个不少、没有补充节、临时路径只在坑里、不比旧文长），不过就保留原文、记日志、明晚再来。
  单独跑：manuals.py --tidy [名字…]（不给名字 = 全部自动手册）。
- 好不好用：不另建打分。每份新手册在 wiki 索引页（INDEX）记一行，行即记忆论坛的一帖（ctxsvc.exp_id = 页 + 行
  指纹），搜到推送、用的人投票、低分沉底都走现成论坛；这一行以后不改，改了指纹就丢票。
"""
import argparse, ast, json, os, re, shlex, shutil, subprocess, sys, time
from datetime import datetime, timezone
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import sessionlog  # noqa: E402
import wikiroot  # noqa: E402

HOME = Path.home()
SKILLS = Path(os.environ.get("MANUALS_SKILLS", HOME / ".agents/skills"))  # Codex、DSH 按需扫这里
# Claude Code 只扫 ~/.claude/skills：每份手册在这里放一个软链（同人工收的 jlc-order）
LINKS = [Path(p) for p in os.environ.get("MANUALS_LINKS", str(HOME / ".claude/skills")).split(os.pathsep) if p]
WIKI = Path(os.environ.get("MANUALS_WIKI", HOME / "wiki"))
# 人工维护的代码地图（工作区开工按任务附上）：用户/橘定过的现状在这里，和会话里的旧做法冲突时以它为准
MAPS = Path(os.environ.get("MANUALS_MAPS", HOME / "work/codemaps"))
INDEX = "tooling/agent-tools/wiki/auto-manuals.md"  # 论坛帖子所在页（相对 WIKI）
STATE = Path(os.environ.get("MANUALS_STATE", HOME / ".local/state/wiki-manuals.json"))
PENDING = Path(os.environ["MANUALS_PENDING_DIR"]) if os.environ.get("MANUALS_PENDING_DIR") else None
ROLE = os.environ.get("MANUALS_ROLE", "")


def role_project(wiki, data_dir):
    """Wiki markers store bot keys; bots.json owns the mapping to project IDs."""
    role = os.environ.get("MANUALS_ROLE", "")
    if role:
        return role
    marker = next((wiki / mark for mark in (".bothouse-role", ".bothouse-main")
                   if (wiki / mark).exists()), None)
    bot = marker.read_text().strip() if marker else ""
    if not bot:
        return ""  # Unmarked personal wikis retain their original personal skill scope.
    bots_path = Path(os.environ.get("WIKI_BOTS") or Path(data_dir) / "wiki/bots.json").expanduser()
    bots = json.loads(bots_path.read_text())
    if bot not in bots:
        raise ValueError(f"wiki bot {bot!r} is not configured in {bots_path}")
    return bots[bot].get("project") or bot


FIRST = 86400  # 首晚只看最近一天，沿用 ingest.py dream()（time.time() - 86400）
MAX_CHARS = 240_000  # 每次模型调用的输入上限；同 budget.MAX_CHARS（本文件会单独装进主 wiki 的 bin/ 被 gate 引用，那里没有 budget.py；test_wiki_limits 比对）
MIN_SESSIONS = 2  # 交接总目标原话「同一套操作在 2 个以上会话里各自从头摸索」
# 连着几步在找才算摸索：交接两例实测，找 go 连着 3 步、找嘉立创上一棒脚本连着 6 步；一步就找到不算
MIN_STEPS = 2
# 系统临时目录：重启就丢，里面的路径不能当可用环境或步骤写进手册（用户 11-02）；~/x/tmp 这类家目录下的不算
TMP = re.compile(r"(?<![\w~.$/-])/(?:private/)?tmp(?:/|\b)")
WARN = re.compile(r"重启(?:就|会)?丢|会丢|失效|找不到|别用|不要用|不要依赖|别依赖|不可靠|临时目录")
# 不存在的命令/子命令只允许在「坑」里作为明确反例出现（与 TMP/WARN 同构）
CMD_WARN = re.compile(
    r"没有|无此|不存在|不是[^，。,.;；\n]*子?命令|非[^，。,.;；\n]*子?命令|"
    r"不要用|别用|不要跑|别跑|别先|别试|不要试|白跑|白走|无效|不可用|不行|为空|"
    r"已废|已废弃|已删|已停用|已下线|会报|报错|乱码|静默|只打印[^，。,.;；\n]*用法|不认|不支持|"
    r"unknown|not found|no such|invalid|unrecognized|误用|反例|失败试错",
    re.I,
)
REMOTE_LINE_RE = re.compile(r"\bVPS\b|远端|服务器上|容器内|\bssh\s+\S+|\bdocker\s+exec\b", re.I)
NON_CMD_PATH_EXTS = (".ttc", ".ttf", ".otf", ".app", ".md", ".json", ".jsonl", ".toml", ".yml", ".yaml", ".txt", ".log", ".png", ".jpg", ".pdf", ".sqlite3", ".db", ".zstd")
CMD_ERR_OUT = re.compile(
    r"command not found|unknown\s+(?:top-level\s+)?(?:sub)?command|"
    r"unrecognized\s+(?:arguments|subcommand|command)|invalid choice|"
    r"no such file or directory|未知(?:顶层)?子?命令",
    re.I,
)
USAGE_HEAD = re.compile(r"^\s*(?:usage|用法)\s*[:：]", re.I)
HELP_FLAG = re.compile(r"(?:^|\s)(?:-h|--help|-help|help)(?:\s|$)")
TIDY_TRIES = 2  # 合并校验不过，带上没过的原因再让模型改一次；还不过就留原文
CMD_EXTRA_DIRS = [
    HOME / ".bothouse/collaboration/runtime/lead",
    HOME / ".bothouse/tools/bin",
    HOME / ".local/bin",
    Path("/Applications/Bothouse.app/Contents/MacOS"),
    Path("/opt/homebrew/bin"),
    Path("/usr/local/bin"),
    Path("/usr/bin"),
    Path("/bin"),
    Path("/usr/sbin"),
    Path("/sbin"),
]
SHELL_BUILTINS = {
    "cd", "export", "unset", "set", "eval", "exec", "source", ".", "echo", "printf", "read", "test", "[", "[[",
    "true", "false", "exit", "return", "break", "continue", "shift", "trap", "wait", "jobs", "fg", "bg", "kill",
    "alias", "unalias", "type", "command", "builtin", "hash", "umask", "ulimit", "pwd", "pushd", "popd", "dirs",
    "local", "declare", "typeset", "readonly", "let", "getopts", "times", "history", "fc", "disown", "shopt",
    "setopt", "unsetopt", "autoload", "emulate", "print", "vared", "whence", "which", "nohup", "time", ":",
    "for", "while", "until", "if", "then", "elif", "else", "fi", "do", "done", "case", "esac", "in", "function",
    "select", "coproc",
}
SHELL_FENCES = {"", "sh", "bash", "zsh", "shell", "console"}
SAFE_HELP_BINS = {"bothouse", "cc-connect"}
SCRIPT_EXTS = (".py", ".sh", ".bash", ".zsh", ".mjs", ".js", ".ts", ".rb", ".pl", ".command")
PROSE_CONTEXT_RE = re.compile(r"(?:注释|标出|字样|关键词|关键字|报错|错误|日志|匹配|字符串|标题|名称|标签|提示|前缀|后缀)")
PROSE_FIRST_WORDS = {
    "the", "a", "an", "to", "in", "on", "of", "for", "with", "no", "not", "is", "are", "was", "were", "be",
    "as", "at", "by", "or", "and", "from", "into", "select", "insert", "update", "delete", "create", "drop",
    "alter", "pragma", "import", "def", "class", "raise", "try", "except", "return", "yield", "async", "await",
    "const", "let", "var", "error", "warning", "failed", "unknown", "provider", "default", "none", "null",
    "auto", "true", "false", "run", "use", "see", "get", "post", "put", "patch",
}
SUBCMD_PLACEHOLDER = re.compile(r"^<(?:command|subcommand|cmd|action|子命令)>$", re.I)
IDENT_RE = re.compile(r"^[a-z][a-z0-9_-]*$")
ENV_ASSIGN_RE = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*=.*")
REDIR_RE = re.compile(r"^(?:\d*[<>]{1,2}|&>|2>&1|1>&2|>&2|<&|<>)(?:.*)?$")
PROSE_SUBCMD_LIST_RE = re.compile(
    r"(?:子命令|subcommands?)[^。\n；;]*?(?:有|为|包括|支持|是|：|:)\s*"
    r"([a-z][a-z0-9_-]*(?:\s*[/、,，|]\s*[a-z][a-z0-9_-]*)+)",
    re.I,
)
_EXE_SPEC_CACHE = {}
_SUB1_HELP_CACHE = {}
TOOL_KIND = {
    "bash": "Bash", "exec": "Bash", "exec_command": "Bash", "run_command": "Bash", "terminal": "Bash", "shell": "Bash",
    "glob": "Glob", "glob_tool": "Glob", "list_directory": "Glob", "find_files": "Glob",
    "grep": "Grep", "grep_search": "Grep", "search_files": "Grep", "find_text": "Grep",
}

SEARCH = re.compile(r"(?:^|[;&|(]\s*|\s)(find|mdfind|which|whereis|locate|command -v|type -a|ls -d|ls -la?d?|rg -l|grep -r\w*|grep -\w*r\w*)\b"
                    r"|\bls\s[^;|&]*(?:\*|2>/dev/null)")
# 摸一个本机服务或工具怎么用（嘉立创那类：curl 本机调试口、读别人留下的脚本、看 --help），同样算在找
PROBE = re.compile(r"curl\s[^|;&]*(?:127\.0\.0\.1|localhost):\d+|\s--help\b|(?:^|[;&|]\s*|\s)(?:cat|head)\s+[^|;&]*\.(?:mjs|js|sh|py)\b")
# 这些是读 wiki、会话、任务板的固定动作，不是「摸索怎么做一件事」
SKIP_CMD = re.compile(r"wiki/bin/search\.py|sessions\.py|bothouse' progress|bothouse progress|/board\b|memvote\.py")
NAME_ARG = re.compile(r"-i?name\s+['\"]?([^'\"\s)]+)")
GENERIC = {"jsonl", "json", "md", "py", "txt", "log", "png", "jpg", "tmp", "head", "tail", "dev", "null", "users",
           "bin", "src", "the", "and", "for", "type", "name", "maxdepth", "newer", "newermt", "mmin", "print", "exec",
           "true", "false", "echo", "grep", "find", "ls", "cat", "sed", "awk", "wc", "sort", "uniq", "xargs", "private",
           "claude", "projects", "bothouse", "roles", "notes", "local", "share", "usr", "opt", "homebrew",
           "library", "applications", "contents", "macos", "home", "work", "code", "tools", "path", "export", "cd"}


def log(msg):
    print(time.strftime("%F %T"), "manuals:", msg, file=sys.stderr, flush=True)


def is_search(tool, text):
    tool = TOOL_KIND.get((tool or "").lower(), tool)
    if tool in ("Glob", "Grep"):
        return True
    t = text or ""
    return tool == "Bash" and bool(SEARCH.search(t) or PROBE.search(t)) and not SKIP_CMD.search(t)


def targets(tool, text):
    """一条找东西的命令在找什么：-name 的参数、which/mdfind 的对象、路径里的通配段、grep -r 的词。小写、去通配。"""
    tool = TOOL_KIND.get((tool or "").lower(), tool)
    t = text or ""
    out = set(NAME_ARG.findall(t))
    for m in re.finditer(r"\b(?:which|whereis|command -v|type -a|mdfind(?: -name)?)\s+['\"]?([\w.+-]+)", t):
        out.add(m.group(1))
    for m in re.finditer(r"[\w./~-]*\*[\w.*-]*", t):  # /usr/local/go*  ~/sdk/go*；*.go、*.py 这种按扩展名筛不算在找什么
        seg = m.group(0).rsplit("/", 1)[-1]
        if not re.fullmatch(r"\*\.[\w*]+", seg):
            out.add(seg)
    for m in re.finditer(r"grep\s+-\w*[rR]\w*\s+(?:-\w+\s+)*['\"]([^'\"]+)['\"]", t):
        out |= set(re.split(r"\\\||\|", m.group(1)))
    out |= {f"port-{p}" for p in re.findall(r"(?:127\.0\.0\.1|localhost):(\d+)", t)}
    out |= set(re.findall(r"(?:cat|head)\s+(?:-\w+\s+)*(?:[^\s|;&]*/)?([\w.-]+\.(?:mjs|js|sh|py))\b", t))
    out |= set(re.findall(r"([\w.-]+)\s+--help\b", t))
    for m in re.finditer(r"(?:^|[;&|]\s*)ls\s+(?:-\w+\s+)*([^|;&>]+)", t):  # ls 看的目录：/tmp/jlccdp → jlccdp
        out |= {a.rstrip("/").rsplit("/", 1)[-1] for a in m.group(1).split() if not a.startswith("-") and "*" not in a}
    if tool in ("Glob", "Grep") and t.split():
        out.add(t.split()[0])
    norm = set()
    for x in out:
        x = re.sub(r"\*.*$", "", x.strip("*'\"/").lower()).strip(".-_")
        if x and not x.isdigit() and x not in GENERIC and "$" not in x and "\\" not in x and not re.fullmatch(r"\W+", x) and len(x) > 1:
            norm.add(x)
    return norm


def _clear_cmd_cache():
    _EXE_SPEC_CACHE.clear()
    _SUB1_HELP_CACHE.clear()


def _cmd_search_dirs():
    override = os.environ.get("MANUALS_CMD_PATH")
    if override is not None:
        return [Path(p) for p in override.split(os.pathsep) if p]
    seen, out = set(), []
    for raw in os.environ.get("PATH", "").split(os.pathsep):
        if raw and raw not in seen:
            seen.add(raw)
            out.append(Path(raw))
    for d in CMD_EXTRA_DIRS:
        s = str(d)
        if s not in seen:
            seen.add(s)
            out.append(d)
    return out


def _resolve_cmd(token, doc_bins=None):
    """解析命令 token：返回 Path（存在且可执行）、'MISSING'（不存在/不可执行）或 None（跳过检查：内建/占位/相对脚本）。"""
    if not token or any(c in token for c in "<>{}*$?()…"):
        return None
    if re.fullmatch(r"/[a-z][a-z0-9_-]*", token):
        return None  # 聊天斜杠命令（如 /model、/new），不是根目录可执行文件
    if token.startswith(("/", "~")):
        p = Path(os.path.expanduser(token))
        if p.is_file() and (os.access(p, os.X_OK) or p.suffix.lower() in SCRIPT_EXTS):
            return p
        return "MISSING"
    if "/" in token:
        return None  # 相对路径脚本依赖工作目录，不判缺失
    if token in SHELL_BUILTINS:
        return None
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.+-]*", token):
        return None
    for d in _cmd_search_dirs():
        cand = d / token
        try:
            if cand.is_file() and os.access(cand, os.X_OK):
                return cand
        except OSError:
            continue
    if doc_bins and token in doc_bins:
        return doc_bins[token]
    if token.lower().endswith(SCRIPT_EXTS):
        return None  # 仓库内脚本简称（如 gn_read.py / abl.sh），不在 PATH 不算误报
    return "MISSING"


def _run_help(argv):
    try:
        r = subprocess.run(argv, stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=3)
        return r.returncode, (r.stdout or "") + ("\n" + r.stderr if r.stderr else "")
    except (OSError, subprocess.SubprocessError):
        return None, ""


def _parse_help_subcommands(prog_names, text):
    """从 --help 文本通用解析闭集子命令；若首位置参数是开放占位符（如 <任务板编号>/<名字>/<message>）返回 None。"""
    if not text:
        return set()
    progs = sorted({p.strip() for p in prog_names if p and p.strip()}, key=len, reverse=True)
    prog_pat = "|".join(re.escape(p) for p in progs)
    usage_re = re.compile(
        rf"^\s*(?:(?:usage|用法)\s*[:：]\s*)?(?:#\s*)?(?:{prog_pat})(?:\s+(.*))?$",
        re.I,
    )
    cmds = set()
    open_arg1 = False
    in_usage_block = False
    for raw in text.splitlines():
        line = raw.rstrip()
        stripped = line.strip()
        if re.match(r"^(?:usage|用法)\s*[:：]\s*$", stripped, re.I):
            in_usage_block = True
            continue
        if in_usage_block and not stripped:
            in_usage_block = False
            continue
        m = usage_re.match(line)
        if not m:
            continue
        rest = (m.group(1) or "").strip()
        if not rest or rest.startswith("#"):
            continue
        # 剥掉首位置前的可选全局 flag（如 [-h]、[flags]、[options]、[--foo ...]）
        while True:
            fm = re.match(r"^(?:\[(?:flags|options|-[^\]]+)\]|--?[a-zA-Z0-9_-]+(?:\s+<[^>]+>)?)\s*", rest, re.I)
            if not fm:
                break
            rest = rest[fm.end():].strip()
        if not rest:
            continue
        # argparse {a,b,c}
        bm = re.match(r"^\{([a-z0-9_,-]+)\}(?:\s|$)", rest)
        if bm:
            cmds |= {x for x in bm.group(1).split(",") if IDENT_RE.match(x)}
            continue
        # <a|b|c> 或 a|b|c 或 before | after
        am = re.match(r"^<([a-z][a-z0-9_-]*(?:\|[a-z][a-z0-9_-]*)+)>", rest)
        if am:
            cmds |= set(am.group(1).split("|"))
            continue
        pm = re.match(r"^([a-z][a-z0-9_-]*(?:\s*\|\s*[a-z][a-z0-9_-]*)+)(?:\s|$)", rest)
        if pm:
            cmds |= {x.strip() for x in pm.group(1).split("|")}
            continue
        # 首位置是引号占位符或非子命令占位符（如 "<一句话>"、<任务板编号>、<名字>、<message>）
        if re.match(r'^["\']?<[^>|]+>["\']?(?:\s|$)', rest):
            tok = re.match(r'^["\']?(<[^>|]+>)["\']?', rest).group(1)
            if not SUBCMD_PLACEHOLDER.match(tok):
                open_arg1 = True
            continue
        # 具名子命令用法行（如 board list --all、th give --notes ...、bothouse channel create <name>）
        lm = re.match(r"^([a-z][a-z0-9_-]*)(?=\s|$)", rest)
        if lm:
            w = lm.group(1)
            after = rest[lm.end():]
            # 过滤纯英文说明句（仅保留命令行用法或带明显列对齐/参数/注释的行）
            if not after or re.match(r"^(?:\s{2,}|\s+(?:[-<\[#\"']|--|[A-Z_]{2,}))", after):
                cmds.add(w)
    # Commands: / Subcommands: 缩进列表块（只取该块第一层缩进，不把 4 格二级子命令混进一级）
    in_block, block_indent = False, None
    for raw in text.splitlines():
        if re.match(r"^\s*(?:available\s+)?(?:sub)?commands\s*[:：]\s*$", raw, re.I):
            in_block, block_indent = True, None
            continue
        if in_block:
            if not raw.strip():
                continue
            indent = len(raw) - len(raw.lstrip(" "))
            if indent == 0:
                in_block, block_indent = False, None
                continue
            if block_indent is None:
                block_indent = indent
            if indent != block_indent:
                continue
            cm = re.match(r"^\s+([a-z][a-z0-9_-]*)(?:\s+(?:<[^>]+>|\[[^\]]+\]))*(?:\s+(.+))?$", raw)
            if cm:
                cmds.add(cm.group(1))
                desc = cm.group(2) or ""
                for al in re.findall(r"\balias(?:es)?:\s*([a-z0-9_,\s-]+)", desc, re.I):
                    for a in re.split(r"[\s,]+", al.strip()):
                        if IDENT_RE.match(a):
                            cmds.add(a)
    if open_arg1:
        return None
    return cmds


def _follow_wrapper(exe_path, text):
    """小型 shell 包装脚本（如 board -> ../gate/board.py）跟踪到实际脚本，不做任何执行。"""
    if len(text) > 4096:
        return None
    m = re.search(r'\bexec\b[^\n]*?(?:"([^"\n]+\.(?:py|sh|zsh|bash))"|\'([^\'\n]+\.(?:py|sh|zsh|bash))\'|(\S+\.(?:py|sh|zsh|bash)))', text)
    if not m:
        return None
    raw = m.group(1) or m.group(2) or m.group(3)
    raw = re.sub(r"\$\{[A-Za-z_][A-Za-z0-9_]*:-([^}]+)\}", r"\1", raw)
    raw = re.sub(r"\$\(\s*dirname\s+[\"']?\$0[\"']?\s*\)", str(exe_path.parent), raw)
    raw = re.sub(r"\$\{?(?:d|DIR|dir|BASE|SCRIPT_DIR)\}?", str(exe_path.parent), raw)
    cand = Path(os.path.expanduser(raw))
    if not cand.is_absolute():
        cand = exe_path.parent / cand
    try:
        cand = cand.resolve()
        return cand if cand.is_file() else None
    except OSError:
        return None


def _static_script_cmds(text):
    """静态解析脚本里的闭集子命令（add_parser / CMDS 表 / cmd == 分发 / shell case），零副作用。"""
    cmds = set()
    for m in re.finditer(r"add_parser\(\s*['\"]([a-z][a-z0-9_-]*)['\"]([^)]*)\)", text):
        cmds.add(m.group(1))
        am = re.search(r"aliases\s*=\s*[\[\(]([^\]\)]+)[\]\)]", m.group(2))
        if am:
            cmds |= set(re.findall(r"['\"]([a-z][a-z0-9_-]*)['\"]", am.group(1)))
    try:
        tree = ast.parse(text)
    except SyntaxError:
        tree = None
    if tree is not None:
        for node in tree.body:
            if isinstance(node, ast.Assign):
                names = [t.id for t in node.targets if isinstance(t, ast.Name)]
                if any(n in ("CMDS", "COMMANDS", "SUBCOMMANDS") for n in names):
                    val = node.value
                    items = val.keys if isinstance(val, ast.Dict) else (val.elts if isinstance(val, (ast.Set, ast.List, ast.Tuple)) else ())
                    for it in items:
                        if isinstance(it, ast.Constant) and isinstance(it.value, str) and IDENT_RE.match(it.value):
                            cmds.add(it.value)
        if re.search(r"\bcmd\s*=\s*(?:(?:sys\.)?argv\[1\]|args\[0\])", text):
            eq_cmds = set(re.findall(r"\bcmd\s*==\s*['\"]([a-z][a-z0-9_-]*)['\"]", text))
            for blk in re.findall(r"\bcmd\s+in\s*[\(\[\{]([^\)\]\}]+)[\)\]\}]", text):
                eq_cmds |= set(re.findall(r"['\"]([a-z][a-z0-9_-]*)['\"]", blk))
            if len(eq_cmds) >= 3:
                cmds |= eq_cmds
    if tree is None:
        # shell 脚本 case "$1" / case "${1:-}" / case "$cmd"
        for blk in re.findall(r"case\s+[\"']?\$\{?(?:1|cmd|subcmd|action)(?::-[^}]*)?\}?[\"']?\s+in\b(.*?)\besac\b", text, re.S):
            if not re.search(r"^\s*\*\)", blk, re.M):
                continue
            branches = set()
            for br in re.findall(r"^\s*([a-z][a-z0-9_|-]*)\)", blk, re.M):
                branches |= {x for x in br.split("|") if IDENT_RE.match(x)}
            if len(branches) >= 2:
                cmds |= branches
    return cmds


def _inspect_exe(exe_path):
    """发现可执行文件的子命令契约（带 mtime 缓存，绝不盲跑未知二进制或二级 --help）。"""
    try:
        resolved = exe_path.resolve()
        mtime = resolved.stat().st_mtime_ns
    except OSError:
        return {"kind": "open"}
    key = (str(resolved), mtime)
    if key in _EXE_SPEC_CACHE:
        return _EXE_SPEC_CACHE[key]

    spec = {"kind": "open"}
    name = exe_path.name
    is_bothouse_bin = name in SAFE_HELP_BINS or name.startswith("cc-connect-")
    try:
        head = resolved.read_bytes()[:4]
    except OSError:
        head = b""
    if head.startswith(b"#!"):
        try:
            text = resolved.read_text(errors="ignore")[:524288]
        except OSError:
            text = ""
        target = _follow_wrapper(exe_path, text)
        target_text = target.read_text(errors="ignore")[:524288] if target else text
        static_cmds = _static_script_cmds(target_text)
        can_help = bool(
            re.search(r"--help|-h\b|ArgumentParser|USAGE|usage|用法|CMDS\b", target_text)
            or is_bothouse_bin
        )
        help_cmds = set()
        help_out = ""
        if can_help:
            _, help_out = _run_help([str(exe_path), "--help"])
            parsed = _parse_help_subcommands({name, resolved.stem}, help_out)
            if parsed is None and not static_cmds:
                spec = {"kind": "open"}
                _EXE_SPEC_CACHE[key] = spec
                return spec
            if parsed:
                help_cmds = parsed
        all_cmds = static_cmds | help_cmds
        if is_bothouse_bin or (all_cmds and re.search(r"<command>|unknown\s+top-level\s+command", help_out + "\n" + target_text, re.I)):
            spec = {"kind": "multilevel", "cmds": all_cmds, "root_help": help_out}
        elif all_cmds:
            spec = {"kind": "closed", "cmds": all_cmds}
    elif is_bothouse_bin or os.environ.get("MANUALS_CMD_PATH") is not None:
        _, help_out = _run_help([str(exe_path), "--help"])
        parsed = _parse_help_subcommands({name, "bothouse", "cc-connect"}, help_out)
        if parsed is not None and (parsed or is_bothouse_bin):
            spec = {"kind": "multilevel", "cmds": parsed, "root_help": help_out}

    _EXE_SPEC_CACHE[key] = spec
    return spec


def _probe_sub1_help(exe_path, sub1):
    try:
        resolved = exe_path.resolve()
        mtime = resolved.stat().st_mtime_ns
    except OSError:
        return None, ""
    key = (str(resolved), mtime, sub1)
    if key not in _SUB1_HELP_CACHE:
        _SUB1_HELP_CACHE[key] = _run_help([str(exe_path), sub1, "--help"])
    return _SUB1_HELP_CACHE[key]


def _positional_args(args):
    """提取命令参数里的前两个位置子命令候选（跳过常见全局 flag，如 --config <path>）。"""
    out, i = [], 0
    val_flags = {"--config", "-c", "--data-dir", "--project", "-p", "--session-key", "-s"}
    while i < len(args) and len(out) < 2:
        a = args[i]
        if a == "--":
            break
        if a in val_flags:
            i += 2
            continue
        if a.startswith("-"):
            i += 1
            continue
        out.append(a)
        i += 1
    return out


def _check_subcommand(exe_path, exe_name, args):
    pos = _positional_args(args)
    if not pos:
        return None
    sub1 = pos[0]
    if not IDENT_RE.match(sub1):
        return None
    spec = _inspect_exe(exe_path)
    kind = spec["kind"]
    if kind == "open":
        return None
    if kind == "closed":
        if sub1 not in spec["cmds"]:
            return f"{exe_name} 无子命令 {sub1}"
        return None
    # multilevel（如 bothouse）：先核一级，再仅解析一级 --help 文本核二级（绝不跑二级 --help）
    sub1_help = None
    if sub1 not in spec["cmds"]:
        rc, out = _probe_sub1_help(exe_path, sub1)
        if rc is None:
            return None
        root_first = (spec.get("root_help") or "").strip().splitlines()[:2]
        repeats_root = bool(rc and root_first and all(l in out for l in root_first))
        if CMD_ERR_OUT.search(out) or repeats_root:
            return f"{exe_name} 无子命令 {sub1}"
        sub1_help = out
    if len(pos) < 2:
        return None
    sub2 = pos[1]
    if not IDENT_RE.match(sub2):
        return None
    if sub1_help is None:
        _, sub1_help = _probe_sub1_help(exe_path, sub1)
    level2 = _parse_help_subcommands({f"{exe_name} {sub1}", f"bothouse {sub1}", sub1}, sub1_help)
    if level2 and sub2 not in level2:
        return f"{exe_name} {sub1} 无子命令 {sub2}"
    return None


def _strip_heredocs(text):
    """去掉 shell heredoc 正文和结束标记（如 <<'PY' ... PY / <<EOF ... EOF），避免把脚本正文当命令。"""
    lines, out, end_tag = text.splitlines(), [], None
    for l in lines:
        if end_tag is not None:
            if l.strip() == end_tag:
                end_tag = None
            continue
        m = re.search(r"<<-?\s*['\"]?([A-Za-z_][A-Za-z0-9_]*)['\"]?", l)
        if m:
            end_tag = m.group(1)
            l = l[:m.start()]
        out.append(l)
    return "\n".join(out)


def _split_shell_segments(text):
    """按 ; / && / || / | / 换行 切分 shell 命令，保留引号和 2>&1 等重定向里的符号。"""
    text = _strip_heredocs(text)
    text = re.sub(r"\\\n\s*", " ", text)
    segs, buf = [], []
    in_s = in_d = esc = False
    depth = 0
    i, n = 0, len(text)
    while i < n:
        ch = text[i]
        if esc:
            buf.append(ch)
            esc = False
            i += 1
            continue
        if ch == "\\" and not in_s:
            buf.append(ch)
            esc = True
            i += 1
            continue
        if ch == "'" and not in_d:
            in_s = not in_s
            buf.append(ch)
            i += 1
            continue
        if ch == '"' and not in_s:
            in_d = not in_d
            buf.append(ch)
            i += 1
            continue
        if not in_s and not in_d:
            if ch == "(":
                depth += 1
            elif ch == ")" and depth > 0:
                depth -= 1
            elif depth == 0:
                if ch in ";\n":
                    segs.append("".join(buf))
                    buf = []
                    i += 1
                    continue
                if ch == "|":
                    segs.append("".join(buf))
                    buf = []
                    i += 2 if i + 1 < n and text[i + 1] == "|" else 1
                    continue
                if ch == "&":
                    prev = text[i - 1] if i > 0 else ""
                    nxt = text[i + 1] if i + 1 < n else ""
                    if prev not in "<>" and nxt != ">":
                        segs.append("".join(buf))
                        buf = []
                        i += 2 if nxt == "&" else 1
                        continue
        buf.append(ch)
        i += 1
    if buf:
        segs.append("".join(buf))
    return segs


def _extract_cmd_substs(seg):
    """抽离未在单引号内的 $(...) 命令替换与 $((...)) 算术展开，避免 shlex 拆碎 VAR=$(...)。"""
    outer, subs = [], []
    in_s = in_d = esc = False
    i, n = 0, len(seg)
    while i < n:
        ch = seg[i]
        if esc:
            outer.append(ch)
            esc = False
            i += 1
            continue
        if ch == "\\" and not in_s:
            outer.append(ch)
            esc = True
            i += 1
            continue
        if ch == "'" and not in_d:
            in_s = not in_s
            outer.append(ch)
            i += 1
            continue
        if ch == '"' and not in_s:
            in_d = not in_d
            outer.append(ch)
            i += 1
            continue
        if not in_s and ch == "$" and i + 1 < n and seg[i + 1] == "(":
            is_arith = i + 2 < n and seg[i + 2] == "("
            start = i + (3 if is_arith else 2)
            j = start
            depth = 1
            s2 = d2 = e2 = False
            while j < n and depth > 0:
                c = seg[j]
                if e2:
                    e2 = False
                elif c == "\\" and not s2:
                    e2 = True
                elif c == "'" and not d2:
                    s2 = not s2
                elif c == '"' and not s2:
                    d2 = not d2
                elif not s2 and not d2:
                    if is_arith and c == ")" and j + 1 < n and seg[j + 1] == ")" and depth == 1:
                        depth = 0
                        j += 2
                        break
                    if c == "(":
                        depth += 1
                    elif c == ")":
                        depth -= 1
                j += 1
            if depth == 0:
                if is_arith:
                    outer.append("0")
                else:
                    outer.append("__SUB__")
                    subs.append(seg[start:j - 1])
                i = j
            else:
                outer.append("__SUB__")
                break
            continue
        outer.append(ch)
        i += 1
    return "".join(outer), subs


def _tokenize_shell(seg):
    seg = seg.strip()
    if not seg or seg.startswith("#"):
        return []
    seg = re.sub(r"^[$%]\s+", "", seg)
    try:
        return shlex.split(seg, comments=True)
    except ValueError:
        return [t for t in seg.split() if not t.startswith("#")]


def _iter_shell_cmds(text):
    """从 shell 片段提取 (exe_token, arg_tokens) 序列（去环境变量前缀、重定向、包装器，递归展开 sh -c 与 $(...)）。"""
    for seg in _split_shell_segments(text):
        outer, subs = _extract_cmd_substs(seg)
        for sub in subs:
            yield from _iter_shell_cmds(sub)
        if re.match(r"^[A-Za-z_][A-Za-z0-9_]*=\(", outer.strip()):
            continue
        toks = _tokenize_shell(outer)
        if not toks:
            continue
        # 跳过 for/while/case 等控制头
        while toks and toks[0] in ("if", "then", "elif", "else", "do", "!", "{", "("):
            toks.pop(0)
        if not toks or toks[0] in ("for", "while", "until", "case", "fi", "done", "esac", "}", ")"):
            continue
        # 去前导环境变量赋值 FOO=1 BAR=2
        while toks and ENV_ASSIGN_RE.match(toks[0]):
            toks.pop(0)
        if not toks:
            continue
        # 去重定向及其后跟的文件名
        clean, skip_next = [], False
        for t in toks:
            if skip_next:
                skip_next = False
                continue
            if REDIR_RE.match(t):
                if re.fullmatch(r"\d*[<>]{1,2}|&>", t):
                    skip_next = True
                continue
            clean.append(t)
        if not clean:
            continue
        # 剥透明包装器（env / timeout / nohup / exec / time / sudo / nice / caffeinate / command）
        while clean:
            head = Path(clean[0]).name
            if head == "env":
                clean.pop(0)
                while clean and (clean[0].startswith("-") or ENV_ASSIGN_RE.match(clean[0])):
                    f = clean.pop(0)
                    if f in ("-u", "-C", "-S") and clean:
                        clean.pop(0)
            elif head in ("nohup", "time", "exec"):
                clean.pop(0)
            elif head == "command":
                if len(clean) > 1 and clean[1] in ("-v", "-V"):
                    clean = []
                    break
                clean.pop(0)
                if clean and clean[0] == "-p":
                    clean.pop(0)
            elif head in ("sudo", "nice", "caffeinate"):
                clean.pop(0)
                while clean and clean[0].startswith("-"):
                    f = clean.pop(0)
                    if f in ("-u", "-n", "-t", "-w") and clean:
                        clean.pop(0)
            elif head == "timeout":
                clean.pop(0)
                while clean and clean[0].startswith("-"):
                    f = clean.pop(0)
                    if f in ("-k", "-s", "--signal", "--kill-after") and clean:
                        clean.pop(0)
                if clean:
                    clean.pop(0)  # 时长参数
            else:
                break
        if not clean:
            continue
        exe, args = clean[0], clean[1:]
        base = Path(exe).name
        if base in ("sh", "bash", "zsh"):
            # shell -c 包装只核里面的命令，不看跑检查的机器上装没装这个 shell
            inner = next((args[i + 1] for i, a in enumerate(args)
                          if re.fullmatch(r"-[a-z]*c", a) and i + 1 < len(args)), None)
            if inner is not None:
                yield from _iter_shell_cmds(inner)
                continue
        yield exe, args
        if base in SAFE_HELP_BINS or base.startswith("cc-connect-"):
            if len(args) >= 3 and args[0] == "secret" and args[1] == "run" and "--" in args:
                idx = args.index("--")
                rest = " ".join(shlex.quote(x) for x in args[idx + 1:])
                if rest:
                    yield from _iter_shell_cmds(rest)


def invalid_shell_commands(cmd_text, strict_bare=True, doc_bins=None):
    """检查一段 shell 命令里是否存在找不到的可执行文件或非法子命令，返回原因列表。"""
    bad = []
    for exe, args in _iter_shell_cmds(cmd_text):
        res = _resolve_cmd(exe, doc_bins=doc_bins)
        if res == "MISSING":
            if strict_bare or exe.startswith(("/", "~")):
                msg = f"命令不存在：{exe}"
                if msg not in bad:
                    bad.append(msg)
        elif isinstance(res, Path):
            err = _check_subcommand(res, Path(exe).name, args)
            if err and err not in bad:
                bad.append(err)
    return bad


def _is_path_with_spaces(s):
    if not s.startswith(("/", "~")):
        return False
    if s.startswith(("~/Library/", "/System/Library/", "/Library/")) or s.lower().endswith(NON_CMD_PATH_EXTS):
        return True
    try:
        if Path(os.path.expanduser(s)).exists():
            return True
    except OSError:
        pass
    return False


def _inline_cmd_mode(span, line, start, end, doc_bins=None):
    """判断正文行内反引号是否像 CLI 命令：返回 'strict'（查命令+子命令）、'subcmd_only'（只查已解析工具的子命令）或 None。"""
    s = span.strip()
    if not s or "\n" in s or len(s) > 240:
        return None
    if s[0] in "-#<{\"'$*([":
        return None
    if re.match(r"^(?:https?://|[A-Za-z0-9_.-]+\s+=\s+)", s):
        return None
    if _is_path_with_spaces(s):
        return None
    # 行内紧邻「注释/字样/报错」等元语境（如「以 `bothouse fork` 注释标出」）不当作可执行命令
    ctx = line[max(0, start - 8):min(len(line), end + 10)]
    if PROSE_CONTEXT_RE.search(ctx):
        return None
    toks = _tokenize_shell(s)
    if not toks:
        return None
    # 单个裸词或单条文件路径（无参数）在行内通常是名词/文件名/路径，路径由 dead_paths 管
    if len(toks) < 2:
        return None
    # 跳过形如 `a = b`、`foo: bar` 的配置/JSON/日志片段
    if len(toks) >= 2 and toks[1] in ("=", "==", "!=", "->", "=>", ":"):
        return None
    first = toks[0]
    remote = bool(REMOTE_LINE_RE.search(line))
    if ENV_ASSIGN_RE.match(first):
        return "subcmd_only" if remote else "strict"
    if re.fullmatch(r"/[a-z][a-z0-9_-]*", first):
        return None
    if first.startswith(("/", "~")):
        return "strict"
    if "/" in first:
        return "subcmd_only"
    if not re.fullmatch(r"[a-z][a-z0-9_.+-]*", first):
        return None
    if _resolve_cmd(first, doc_bins=doc_bins) not in ("MISSING", None):
        return "subcmd_only" if remote else "strict"
    if remote or first in PROSE_FIRST_WORDS:
        return None
    # 行内不在 PATH 的词：要求命令名本身带 -/_ 或含 CLI flag / 管道链，避免把英文报错句或脚本子命令说明误判成缺失命令
    has_cli_shape = bool(
        ("-" in first or "_" in first)
        or re.search(r"(?:^|\s)--?[a-zA-Z0-9]|(?:\|\||&&|[|;>])", s)
    )
    return "strict" if has_cli_shape else None


def _doc_known_bins(body):
    """文档正文里已给出完整路径且真实存在的可执行文件：{basename: Path}（如 ~/paper-trade/judge/bgjudge -> bgjudge）。"""
    out = {}
    for m in re.finditer(r"(?<![\w/.~])((?:~|/)[\w./-]+)", body):
        raw = m.group(1).rstrip(".,;:)）」』、`'\"").strip()
        if not raw or any(c in raw for c in "<>{}*") or re.fullmatch(r"/[a-z][a-z0-9_-]*", raw):
            continue
        p = Path(os.path.expanduser(raw))
        try:
            if p.is_file() and os.access(p, os.X_OK):
                out.setdefault(p.name, p)
        except OSError:
            continue
    return out


def _filter_untagged_fence(lines):
    """未标语言的 ``` 代码块里跳过明显是 TOML/JSON/YAML/赋值配置的行，避免把配置键当 shell 命令。"""
    out = []
    for l in lines:
        st = l.strip()
        if not st or st.startswith(("#", "[", "{", "}", "]", "\"", "'")):
            continue
        if re.match(r"^[A-Za-z0-9_.-]+\s*=\s*", st):
            continue
        if re.match(r"^[A-Za-z0-9_.-]+\s*:\s+", st):
            continue
        out.append(l)
    return out


def _clause_warns(line, start, end):
    """反引号所在分句（按 ； / ; / 。 切）是否含 CMD_WARN 警示词。"""
    lo = max((line.rfind(sep, 0, start) for sep in ("。", "；", ";")), default=-1) + 1
    hi_cands = [p for sep in ("。", "；", ";") if (p := line.find(sep, end)) != -1]
    hi = min(hi_cands) if hi_cands else len(line)
    return bool(CMD_WARN.search(line[lo:hi]))


def _prose_subcmd_issues(line, in_pit, doc_bins=None):
    """检查正文里「`board` …（子命令同样有 update / show / done / list）」这类具名工具的子命令列举。"""
    out = []
    for m in PROSE_SUBCMD_LIST_RE.finditer(line):
        if in_pit and _clause_warns(line, m.start(), m.end()):
            continue
        prefix = line[:m.start()]
        tool_hits = re.findall(r"`([A-Za-z0-9_./~-]+)`", prefix)
        if not tool_hits:
            bare = re.findall(r"\b([a-z][a-z0-9_-]{1,24})\b", prefix)
            tool_hits = bare[-1:] if bare else []
        if not tool_hits:
            continue
        tool = tool_hits[-1]
        res = _resolve_cmd(tool, doc_bins=doc_bins)
        if not isinstance(res, Path):
            continue
        exe_name = Path(tool).name
        for sub in re.split(r"\s*[/、,，|]\s*", m.group(1).strip()):
            err = _check_subcommand(res, exe_name, [sub])
            if err:
                out.append(f"{err}（{line.strip()[:60]}）")
    return out


def bad_cmds(body):
    """正面章节里出现的不存在命令/子命令，或「坑」里未写明别用/不存在的非法命令。"""
    body = DEAD_MARK.sub("", body.lstrip("\n"), count=1)
    doc_bins = _doc_known_bins(body)
    issues = []
    for title, lines in sections(body):
        if "出处" in title:
            continue
        in_pit = "坑" in title
        in_fence, fence_lang, fence_buf, fence_warn, fence_remote = False, "", [], False, False
        last_prose = ""
        for raw in lines:
            st = raw.strip()
            fm = re.match(r"^```([A-Za-z0-9_+-]*)", st)
            if fm:
                if not in_fence:
                    in_fence = True
                    fence_lang = fm.group(1).lower()
                    fence_buf = []
                    fence_warn = in_pit and bool(CMD_WARN.search(last_prose))
                    fence_remote = bool(REMOTE_LINE_RE.search(last_prose))
                else:
                    if fence_lang in SHELL_FENCES and fence_buf:
                        check_lines = _filter_untagged_fence(fence_buf) if fence_lang == "" else fence_buf
                        block = "\n".join(check_lines)
                        block_warn = fence_warn or (in_pit and bool(CMD_WARN.search(block)))
                        if block and not block_warn:
                            for err in invalid_shell_commands(block, strict_bare=(not fence_remote), doc_bins=doc_bins):
                                if err not in issues:
                                    issues.append(err)
                    in_fence, fence_lang, fence_buf = False, "", []
                continue
            if in_fence:
                fence_buf.append(raw)
                continue
            if st:
                last_prose = st
            for m in re.finditer(r"`([^`\n]+)`", raw):
                span = m.group(1)
                mode = _inline_cmd_mode(span, raw, m.start(), m.end(), doc_bins=doc_bins)
                if not mode:
                    continue
                if in_pit and _clause_warns(raw, m.start(), m.end()):
                    continue
                for err in invalid_shell_commands(span, strict_bare=(mode == "strict"), doc_bins=doc_bins):
                    item = f"{err}（`{span.strip()[:50]}`）"
                    if item not in issues:
                        issues.append(item)
            for item in _prose_subcmd_issues(raw, in_pit, doc_bins=doc_bins):
                if item not in issues:
                    issues.append(item)
    return issues


def _tool_result_text(content):
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        return "\n".join(str(x.get("text") or "") for x in content if isinstance(x, dict))
    return ""


def _result_failure(cmd_text, is_error, output):
    out = (output or "").strip()
    if is_error:
        first = next((l.strip() for l in out.splitlines() if l.strip()), "")
        return f"执行报错：{first[:60]}" if first else "执行报错"
    if not out:
        return ""
    if CMD_ERR_OUT.search(out):
        first = next((l.strip() for l in out.splitlines() if CMD_ERR_OUT.search(l)), out.splitlines()[0].strip())
        return f"命令错误：{first[:60]}"
    if USAGE_HEAD.search(out) and not HELP_FLAG.search(cmd_text or ""):
        return "只打印总用法（参数/子命令可能无效）"
    return ""


def _call_failure(call):
    """一条工具调用是否属于失败试错（tool_result 报错/用法输出，或命令/子命令不存在）。"""
    err = call[4] if len(call) > 4 else ""
    if err:
        return err
    tool, text = call[2], call[3]
    if TOOL_KIND.get((tool or "").lower(), tool) == "Bash":
        bad = invalid_shell_commands(text, strict_bare=True)
        if bad:
            return "；".join(bad[:2])
    return ""


def records(path, lo, hi):
    """一个会话文件里 [lo, hi) 的工具调用：[(行号, 时间, tool, text, err)]。"""
    out = []
    by_id = {}  # Claude tool_use_id -> index in out
    with open(path, errors="ignore") as f:
        for n, line in enumerate(f, 1):
            if '"tool"' not in line and '"tool_use"' not in line and '"tool_result"' not in line:
                continue
            try:
                d = json.loads(line)
            except ValueError:
                continue
            if d.get("type") == "user":
                content = (d.get("message") or {}).get("content", [])
                if isinstance(content, list):
                    for item in content:
                        if not isinstance(item, dict) or item.get("type") != "tool_result":
                            continue
                        idx = by_id.get(item.get("tool_use_id"))
                        if idx is None:
                            continue
                        rn, rt, rtool, rtext, rerr = out[idx]
                        if not rerr:
                            fail = _result_failure(rtext, bool(item.get("is_error")), _tool_result_text(item.get("content")))
                            if fail:
                                out[idx] = (rn, rt, rtool, rtext, fail)
                continue
            if d.get("kind") == "tool":
                ts = d.get("ts")
                text = d.get("text") or ""
                is_err = bool(d.get("is_error")) or (isinstance(d.get("exit_code"), int) and d["exit_code"] != 0)
                fail = _result_failure(text, is_err, d.get("output") or d.get("error") or "")
                calls = [(None, d.get("tool") or "", text, fail)]
            elif d.get("type") == "assistant":
                ts = d.get("timestamp")
                calls = []
                for item in (d.get("message") or {}).get("content", []):
                    if isinstance(item, dict) and item.get("type") == "tool_use":
                        args = item.get("input") or {}
                        text = args.get("command") or args.get("file_path") or args.get("path") or args.get("url") or json.dumps(args, ensure_ascii=False)
                        calls.append((item.get("id"), item.get("name") or "tool", str(text), ""))
            else:
                continue
            if not ts:
                continue
            try:
                t = datetime.fromisoformat(ts.replace("Z", "+00:00")).timestamp()
            except (TypeError, ValueError):
                continue
            if lo <= t < hi:
                for tid, tool, text, fail in calls:
                    if tid:
                        by_id[tid] = len(out)
                    out.append((n, t, tool, text, fail))
    return out


def episodes(calls):
    """连着在找东西的那几段（MIN_STEPS 步以上），每段带上找到以后第一步用上它的（跳过失败试错与无效命令）。"""
    runs, cur = [], []
    for i, c in enumerate(calls):
        tool, text = c[2], c[3]
        if is_search(tool, text):
            cur.append(i)
        else:
            if cur:
                runs.append(cur)
            cur = []
    if cur:
        runs.append(cur)
    out = []
    for k, idx in enumerate(r for r in runs if len(r) >= MIN_STEPS):
        tg = set()
        for i in idx:
            tg |= targets(calls[i][2], calls[i][3])
        if not tg:
            continue
        got = []
        for c in calls[idx[-1] + 1:]:
            if is_search(c[2], c[3]):
                break
            if any(x in c[3].lower() for x in tg):
                if _call_failure(c):
                    continue
                got = [c]
                break
        out.append({"targets": tg, "calls": [calls[i] for i in idx] + got, "line": calls[idx[0]][0], "t": calls[idx[0]][1]})
    return out


def candidates(files, lo, new_from, hi):
    """一个被 MIN_SESSIONS 个以上会话找过的对象一类：[{sessions: {sid: [(path, episode)…]}, targets}]，会话多的在前。
    一个对象出现过的段全都已被前面某类包含，就并进那一类（同一次摸索里顺带找的别名，如 go 与 goroot）。
    至少一段摸索在 new_from 之后（上次跑完后新出现的），否则上次已经看过。"""
    eps = [(sid, p, e) for sid, p in files.items() for e in episodes(records(p, lo, hi))]
    where = {}
    for k, (sid, _, e) in enumerate(eps):
        for x in e["targets"]:
            where.setdefault(x, set()).add(k)
    sess = lambda ks: {eps[k][0] for k in ks}
    order = sorted((x for x, ks in where.items() if len(sess(ks)) >= MIN_SESSIONS),
                   key=lambda x: (-len(sess(where[x])), -len(where[x]), x))
    groups = []
    for x in order:
        host = next((g for g in groups if where[x] <= g["eps"]), None)
        if host:
            host["targets"].add(x)
        else:
            groups.append({"targets": {x}, "eps": set(where[x])})
    out = []
    for g in groups:
        ss = {}
        for k in sorted(g["eps"]):
            sid, p, e = eps[k]
            ss.setdefault(sid, []).append((p, e))
        if any(eps[k][2]["t"] >= new_from for k in g["eps"]):
            out.append({"sessions": ss, "targets": g["targets"]})
    return out


def existing():
    """已有手册：{name: (description, SKILL.md 路径)}，SKILLS 和各 LINKS 目录都看（人工收的也算）。"""
    out = {}
    for d in [SKILLS, *LINKS]:
        for f in (sorted(d.glob("*/SKILL.md")) if d.is_dir() else ()):
            head = f.read_text(errors="ignore")
            name = re.search(r"^name:\s*(.+)$", head, re.M)
            desc = re.search(r"^description:\s*(.+)$", head, re.M)
            if name and name.group(1).strip() not in out:
                out[name.group(1).strip()] = ((desc.group(1).strip() if desc else ""), f)
    if PENDING and PENDING.is_dir():
        for f in sorted(PENDING.glob("*.md")):
            head = f.read_text(errors="ignore")
            name = re.search(r"^name:\s*(.+)$", head, re.M)
            desc = re.search(r"^description:\s*(.+)$", head, re.M)
            if name and name.group(1).strip() == f.stem:
                out[f.stem] = ((desc.group(1).strip() if desc else ""), f)
    return out


def maps():
    """人工维护的代码地图全文（「已记的现状」）：会话里摸到的可能是被统一掉的旧路径（11-01 试跑：go 起草成了 ~/sdk/go，
    地图已定 ~/.local/bin/go；只附命中对象的行时，别的组起草的编译手册仍写回旧路径，所以整份附上）。"""
    return "\n\n".join(f"=== {f}\n{f.read_text(errors='ignore')}" for f in sorted(MAPS.glob("*.md"))) if MAPS.is_dir() else ""


def evidence(g, room):
    parts, used = [], 0
    for sid, eps in g["sessions"].items():
        for p, e in eps:
            lines = [f"=== 会话 {p}（第 {e['line']} 行起，{time.strftime('%m-%d %H:%M', time.localtime(e['t']))}）"]
            for c in e["calls"]:
                n, _, tool, text = c[:4]
                fail = _call_failure(c)
                tag = f" [失败试错，勿写进正面步骤：{fail}]" if fail else ""
                lines.append(f"[{n}] {tool}{tag}: {text[:sessionlog.TOOL_CHARS]}")
            s = "\n".join(lines)
            if used + len(s) > room:
                return "\n\n".join(parts)
            parts.append(s)
            used += len(s)
    return "\n\n".join(parts)


PROMPT = """你在给一组 AI 编码助手维护「操作手册」（skill）。下面是程序从不同会话里切出来的几组操作。每组里的每段，开头是助手连着几步在找东西或摸一个工具怎么用（找编译器、找 Python 环境、找上一棒留下的脚本、摸浏览器调试口……），最后一条是它找到以后第一步用上的。同一组的几段来自不同会话、找的是同一类东西，说明同一套操作被各自从头摸索了。

逐组判断这是不是一套值得写成手册、下次照着做就不用再摸索的操作。只回一个 JSON 对象 {{"groups": [每组一项]}}，不要别的字。每项带 "id"（组号），再加下面三种之一：

- 不值得（碰巧找同名文件、一次性查找、没找到结果、只是在读某个项目自己的代码、找的是变量名）：{{"id": 组号, "skip": "一句理由"}}
- 下面的已有手册已经管这件事：只补它没写的新路径、新坑：{{"id": 组号, "append": "<已有手册 name>", "add": "补充的 markdown，只写已有手册里没有的，每条带出处 会话文件:行"}}；没有新东西就 skip 写「已有手册 <name> 已覆盖」
- 值得新写：{{"id": 组号, "name": "小写英文短横线名", "description": "一句话：做什么 + 什么时候用，带 2~5 个用户会说的关键词，不超过 60 个字", "body": "markdown 正文"}}

append 只能填上面「已有手册」里的 name，或本次回答里你另一组新写的 name；要补的手册还不存在，就在这一组新写。几组说的是同一件事，就只在其中一组新写，其余组 append 到这个新名字（同一次回答里新写的也算已有手册）。
下面「已记的现状」是人工维护的代码地图：手册里的路径、命令、版本一律以它为准，会话里和它冲突的旧做法写进「坑」（标明已被统一掉）；地图已经把这件事写全的，skip 写「代码地图已覆盖」。
正文照人工范本的写法：开头一句直接给答案（一个命令或一处路径）；「## 起步」写最短能用的步骤，路径、命令写全；「## 坑」写这几段里踩过的（找错的地方、没用的路径）；「## 出处」每条一行 会话文件:行。只写这几段里真出现过的路径和命令，不编。
系统临时目录（/tmp、/private/tmp）里的东西重启就丢：不要写进开头一句和「起步」，也不要当成现成可用的环境；值得提醒的只在「坑」里写一句「X 在临时目录，重启会丢，别用」。
会话里标了「失败试错」或实际不存在的命令/子命令，绝对不要写进开头一句和「起步」；值得提醒的只写进「坑」并写明没有该命令/不要用。

已记的现状（代码地图）：
{maps}

已有手册（name：description）：
{existing}

{evidence}
"""


def ask(prompt):
    """Standalone calls use this wiki's configured dream runner and its shared job budget."""
    import ingest
    return ingest.profile_ask(prompt)


def check_draft(body):
    """新建手册落盘前的程序校验原因列表（空 = 通过）。"""
    why = []
    bt = bad_tmp(body)
    if bt:
        why.append("临时目录路径写在坑以外或没说别用：" + " / ".join(x[:80] for x in bt[:3]))
    bc = bad_cmds(body)
    if bc:
        why.append("正面步骤含不存在的命令或子命令：" + " / ".join(x[:80] for x in bc[:3]))
    return why


DRAFT_FIX_PROMPT = """下面是一份刚起草的操作手册（skill）正文，但没有通过程序校验。请按错误原因修正，只回 JSON {{"body": "修正后的 markdown 正文"}}，不要别的字。

未通过原因：
{why}

要求：
- 开头一句和「## 起步」里只能保留真实存在的命令、子命令和非临时目录路径。
- 不存在或试错失败的命令、以及临时目录路径，如需提醒只能放进「## 坑」并写明「没有该命令/不要用/重启会丢」。
- 不要写 frontmatter（--- 那段我会原样放回）。

原正文：
{body}
"""


def write_new(ans, day, g, ask_fn=None):
    name = re.sub(r"-+", "-", re.sub(r"[^a-z0-9-]", "", ans["name"].lower().replace("_", "-"))).strip("-")
    if not name:
        raise ValueError("empty name")
    if PENDING:
        PENDING.mkdir(parents=True, exist_ok=True)
        d = PENDING / f"{name}.md"
        if d.exists() or (SKILLS / name / "SKILL.md").exists():
            raise ValueError(f"{name} exists")
    else:
        d = SKILLS / name / "SKILL.md"
        if d.exists():
            raise ValueError(f"{name} exists")
    body = (ans.get("body") or "").strip()
    why = check_draft(body)
    if why and ask_fn is not None:
        fixed = (ask_fn(DRAFT_FIX_PROMPT.format(why="；".join(why), body=body)) or {}).get("body") or ""
        if fixed.strip():
            body = fixed.strip()
            why = check_draft(body)
    if why:
        raise ValueError("draft validation failed: " + "；".join(why))
    desc = " ".join(ans["description"].split())
    content = f"---\nname: {name}\ndescription: {desc}\n---\n" + body + \
        f"\n\n<!-- 夜里自动起草 {day}（llmwiki manuals），找的对象：{', '.join(sorted(g['targets']))} -->\n"
    if PENDING:
        d.write_text(content)
        return name, desc, d
    d.parent.mkdir(parents=True)
    d.write_text(content)
    for l in LINKS:
        if l.is_dir() and not (l / name).exists():
            (l / name).symlink_to(d.parent)
    return name, desc, d


def write_append(ans, day, have):
    name = ans["append"]
    if name not in have:
        raise ValueError(f"no manual {name}")
    f = have[name][1].resolve()
    # 临时目录路径与不存在的命令只留「别用/不存在」那种提醒（收尾合并时归进坑），当成可用步骤写的整行不要
    kept = []
    for l in ans["add"].strip().splitlines():
        if TMP.search(l) and not WARN.search(l):
            continue
        if bad_cmds("## 坑\n" + l):
            continue
        kept.append(l)
    add = "\n".join(kept).strip()
    if not add:
        raise ValueError("append only had invalid temp-dir or command lines")
    text = f.read_text()
    if PENDING:
        PENDING.mkdir(parents=True, exist_ok=True)
        f = PENDING / f"{name}.md"
        if f.exists():
            text = f.read_text()
    f.write_text(text.rstrip() + f"\n\n## 补充（{day}，自动）\n" + add + "\n")
    return name


def split_doc(text):
    """SKILL.md → (frontmatter 原文含两条 ---, 正文, 末尾的程序注释行)。"""
    m = re.match(r"---\n.*?\n---\n", text, re.S)
    head = m.group(0) if m else ""
    body = text[len(head):]
    notes = re.findall(r"^<!-- 夜里自动起草.*?-->$", body, re.M)
    for n in notes:
        body = body.replace(n, "")
    return head, body.strip(), notes


def sections(body):
    """[(标题, 行列表)]，开头那段标题为空。"""
    out = [("", [])]
    for l in body.splitlines():
        if l.startswith("## "):
            out.append((l[3:].strip(), []))
        else:
            out[-1][1].append(l)
    return out


def session_ids(text):
    """出处里的会话 id：完整 uuid 和单写的 8 位前缀都按前 8 位算（合并时可写短）。"""
    return set(re.findall(r"(?<![0-9a-f])([0-9a-f]{8})-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}", text)) | \
        set(re.findall(r"(?<![0-9a-f-])([0-9a-f]{8})(?![0-9a-f-])", "\n".join(
            "\n".join(ls) for t, ls in sections(text) if "出处" in t)))


def bad_tmp(body):
    """临时目录路径出现在「坑」以外、或在坑里却没说别用的行。"""
    return [l.strip() for t, ls in sections(body) for l in ls if TMP.search(l) and not ("坑" in t and WARN.search(l))]


def needs_tidy(text):
    _, body, _ = split_doc(text)
    return bool(re.search(r"^## 补充", body, re.M)) or bool(bad_tmp(body)) or bool(bad_cmds(body))


def check_tidy(old, new_body):
    """合并结果不过的原因列表（空 = 过）。"""
    _, ob, _ = split_doc(old)
    why = []
    if re.search(r"^## 补充", new_body, re.M):
        why.append("还有「## 补充」节")
    heads = [t for t, _ in sections(new_body)[1:]]
    for h in ("起步", "坑", "出处"):
        if not any(h in t for t in heads):
            why.append(f"缺「## {h}」节")
    if re.match(r"---\n", new_body):
        why.append("正文里又写了 frontmatter")
    lost = session_ids(ob) - session_ids(new_body)
    if lost:
        why.append("出处丢了会话 " + ", ".join(sorted(lost)))
    bt = bad_tmp(new_body)
    if bt:
        why.append("临时目录路径写在坑以外或没说别用：" + " / ".join(x[:80] for x in bt[:3]))
    bc = bad_cmds(new_body)
    if bc:
        why.append("正面步骤含不存在的命令或子命令：" + " / ".join(x[:80] for x in bc[:3]))
    if len(new_body) > len(ob):
        why.append(f"比原文长（{len(new_body)} > {len(ob)} 字）")
    return why


TIDY_PROMPT = """下面是一份给 AI 编码助手看的操作手册（skill）正文。它是夜里自动起草的，之后几晚又在末尾追加了几段「## 补充」，内容和正文、彼此之间有重复。请把它整理成一份干净的手册，只回 JSON {{"body": "整理后的 markdown 正文"}}，不要别的字。

要求：
- 结构只有四块：开头一句直接给答案（一个命令或一处路径）；「## 起步」最短能用的步骤，路径、命令写全；「## 坑」踩过的、别再试的；「## 出处」。不要再有「## 补充」节，也不要写 frontmatter（--- 那段我会原样放回）。
- 补充里的新东西归进起步或坑；重复的合成一条；前后矛盾的以写得更新、更具体的为准。
- 系统临时目录（/tmp、/private/tmp）里的路径重启就丢：不能出现在开头一句和「起步」，不能当成现成可用的；值得提醒的只在「坑」里写成一句「X 在临时目录，重启会丢，别用」。起步里要写证据或日志文件的，换成不在临时目录的位置（如 ~/.bothouse/roles/<role>/notes/runs/）。
- 开头一句和「起步」里只能保留真实存在的命令和子命令；不存在或试错失败的命令只能留在「坑」里并写明没有该命令/不要用，不得写进正面步骤。
- 原文里出现的每个会话 id（文件名里 8 位十六进制开头的那串）都要留在「出处」里，一条出处一行「会话 id 前 8 位或文件名:行」，同一会话的几行可以并成一行。
- 只用原文里有的路径和命令，不编新的。整理后要比原文短。
{retry}
原文：
{body}
"""


FRONT_RE = re.compile(r"\A---\n.*?\n---\n", re.S)  # 手册开头的 frontmatter，追加的旧版不重复带
HISTORY = "rules/history/manuals"  # 改写前的手册原文（相对 WIKI），一份手册一页，旧版靠 git 历史


def keep_old(name, old, day):
    """改写前的原文写进 wiki 历史页并提交，不在手册旁边留 SKILL.md.bak-*（用户 11-26「备份让他全滚蛋」）。返回页路径。

    同一份手册第二次改写时追加一节，不覆盖上一版：覆盖会丢上一版的行，提交被无损检查拒，改动又一直留在主 wiki
    （#2492：12-01 起 12 页这样留着，整理每次拉代码都要暂存它们）。提交没成就把页面退回提交前，不留残留。"""
    rel = f"{HISTORY}/{name}.md"
    page = WIKI / rel
    page.parent.mkdir(parents=True, exist_ok=True)
    before = page.read_text() if page.exists() else None
    if before is None:
        page.write_text(old)
    elif old.strip() not in before:
        page.write_text(before.rstrip("\n") + f"\n\n## {day} 改写前\n\n" + FRONT_RE.sub("", old, count=1).lstrip("\n"))
    else:
        return rel  # 这一版已经留过
    if (WIKI / ".git").exists() and not os.environ.get("MANUALS_NO_COMMIT"):
        subprocess.run(["git", "-C", str(WIKI), "add", rel], capture_output=True)
        r = subprocess.run(["git", "-C", str(WIKI), "commit", "-m", f"manuals: {day} 改写前留 {name} 原文", "--", rel],
                           capture_output=True, text=True)
        if r.returncode:
            log(f"keep_old {name}: commit refused, page restored: {(r.stderr or r.stdout).strip()[-300:]}")
            subprocess.run(["git", "-C", str(WIKI), "reset", "-q", "--", rel], capture_output=True)
            if before is None:
                page.unlink()
            else:
                page.write_text(before)
    return rel


def tidy(f, day, ask_fn=None):
    """一份手册合成一份「起步/坑/出处」：校验过才写（旧文进 wiki 的 git，见 keep_old），不过保留原文。返回 True=改写了。"""
    old = f.read_text()
    head, body, notes = split_doc(old)
    retry = ""
    for _ in range(TIDY_TRIES):
        ans = (ask_fn or ask)(TIDY_PROMPT.format(body=body, retry=retry))
        nb = (ans.get("body") or "").strip()
        why = check_tidy(old, nb)
        if not why:
            hist = keep_old(f.parent.name if f.name == "SKILL.md" else f.stem, old, day)
            note = (notes[0] if notes else f"<!-- 夜里自动起草（~/wiki/bin/manuals.py） -->")
            f.write_text(head + nb + f"\n\n{note}\n<!-- 自动合并 {day}，旧文在 wiki 的 {hist}（git log 查各版） -->\n")
            return True
        retry = "上一次整理没通过程序检查，原因：" + "；".join(why) + "。这次改掉。\n"
    log(f"tidy {f.parent.name} kept original: " + "；".join(why))
    return False


# ── 下架：夜里只起草和追加，从不回头看，手册只增不减：一次盘点 120 份里 29 份从没打开、54 份写着已不存在的路径，
# 常用的几份还指着搬走的目录。收尾时查路径、看有没有人打开，IDLE_DAYS 天没人打开的挪出常驻目录（Claude/Codex 只扫
# SKILLS 和 LINKS，挪走就不进会话开头的列表）。不删：原样挪到 archive_dir()，wiki 的 ARCHIVE_PAGE 记一行（名、简介、
# 新路径），搜得到；要用就挪回。──
IDLE_DAYS = 14
VENDOR_MARKS = (".pebrel-managed",)
ARCHIVE_PAGE = "tooling/agent-tools/wiki/archived-manuals.md"
# 搬过家的目录：手册里旧前缀的路径不在、换成新前缀在了，就直接改（其余失效的只标出）
MOVED = {"~/.bothouse/collaboration/lead/": "~/.bothouse/collaboration/runtime/lead/"}
PATH_RE = re.compile(r"(?<![\w/.~])((?:~|/Users/[A-Za-z0-9_.-]+|/home/[A-Za-z0-9_.-]+)/[A-Za-z0-9_.\-/\u4e00-\u9fff*<>{}]+)")
DEAD_MARK = re.compile(r"^> 夜里查路径（\d{4}-\d{2}-\d{2}）：.*\n\n?", re.M)
OPEN_ROOTS = [Path(p) for p in os.environ.get("MANUALS_OPEN_ROOTS", os.pathsep.join(
    [str(HOME / ".claude/projects"), str(HOME / ".codex/sessions")])).split(os.pathsep) if p]
EDIT_CMD = re.compile(r"(>\s*\S*skills/|\btee\s|\bcp\s|\bmv\s|\bmkdir\b|\brm\s|\bln\s|sed\s+-i|perl\s+-pi|\bgit\s)")
_TRIM = ".,;:)）」』、`'\""
# 命令往这条路径里写（`> 路径`、`-o 路径`、`--out 路径`）：它本来就是跑了才有的输出，不算失效（#2451：两份手册这样误报）
OUTPUT_ARG = re.compile(r"(>>?|\s-o|--out(?:put)?=?)\s*$")


def archive_dir():
    return Path(os.environ.get("MANUALS_ARCHIVE") or SKILLS.parent / f"{SKILLS.name}-archive")


def _real(p):
    return Path(os.path.expanduser(p)).exists()


def dead_paths(body):
    """正文里写的本机路径不在了的（「坑」节里说某处不存在是正常的，不算；带通配、占位的不算）。"""
    out = []
    for t, ls in sections(body):
        if "坑" in t:
            continue
        for l in ls:
            for m in PATH_RE.finditer(l):
                p = m.group(1).rstrip(_TRIM)
                if any(c in p for c in "<>{}*") or p in out or OUTPUT_ARG.search(l[:m.start()]):
                    continue
                if not _real(p):
                    out.append(p)
    return out


def fix_paths(text):
    """MOVED 里的旧前缀换成新前缀，只换换完真存在的那条路径。返回 (新文, 改了几处)。"""
    n = 0
    for p in sorted({m.group(1).rstrip(_TRIM) for m in PATH_RE.finditer(text)}, key=len, reverse=True):
        if _real(p):
            continue
        # wiki 页拆成同名目录（X.md → X/X.md，consolidate 的 split）：页还在，换到新位置（#2451：三份手册指着拆前的页）
        if p.endswith(".md") and _real(split := p[:-3] + "/" + p.rsplit("/", 1)[-1]):
            n += text.count(p)
            text = re.sub(re.escape(p) + r"(?![\w/.-])", split, text)
            continue
        for old, new in MOVED.items():
            for o, nw in ((old, new), (old.replace("~", str(HOME), 1), new.replace("~", str(HOME), 1))):
                if p.startswith(o) and _real(nw + p[len(o):]):
                    n += text.count(p)
                    text = re.sub(re.escape(p) + r"(?![\w/.-])", nw + p[len(o):], text)
                    break
    return text, n


def check_paths(f, day):
    """改能改的失效路径；改不了的在正文开头标一行（每晚重写这一行，全好了就去掉）。返回 (改了几处, 还失效的)。"""
    old = f.read_text()
    text, n = fix_paths(old)
    m = re.match(r"---\n.*?\n---\n", text, re.S)
    head = m.group(0) if m else ""
    rest = DEAD_MARK.sub("", text[len(head):].lstrip("\n"), count=1)
    dead = dead_paths(rest)
    if dead:
        rest = f"> 夜里查路径（{day}）：这些已不存在，照做前先核：{'；'.join(dead[:8])}{'…' if len(dead) > 8 else ''}\n\n" + rest
    text = head + rest
    if text != old:
        keep_old(f.parent.name, old, day)
        f.write_text(text)
    return n, dead


def last_opens(names, since, roots=None):
    """{名字: 最近一次被打开的时间}：Claude/Codex 会话记录里 since 之后的工具调用（Skill 工具、读或跑 skills/<名>/ 下的
    文件、斜杠命令）。只改手册、只在系统提示里列着、只被提到的不算。"""
    names, out = set(names), {}
    pat = re.compile(r"skills/([A-Za-z0-9_.:-]+)/")
    lo = time.strftime("%Y-%m-%dT%H:%M", time.gmtime(since))

    def hit(n, ts):
        if n in names and ts >= lo and ts > out.get(n, ""):
            out[n] = ts

    def scan(s, ts):
        if not EDIT_CMD.search(s):
            for m in pat.finditer(s):
                hit(m.group(1), ts)

    for root in OPEN_ROOTS if roots is None else roots:
        for p in (root.glob("**/*.jsonl") if root.is_dir() else ()):
            try:
                if p.stat().st_mtime < since:
                    continue
                fh = p.open(errors="ignore")
            except OSError:
                continue
            with fh:
                for line in fh:
                    if "skills/" not in line and '"Skill"' not in line and "command-name" not in line:
                        continue
                    try:
                        d = json.loads(line)
                    except ValueError:
                        continue
                    if not isinstance(d, dict):
                        continue
                    ts = str(d.get("timestamp", ""))[:16]
                    pl = d.get("payload") if isinstance(d.get("payload"), dict) else {}
                    if pl.get("type") in ("function_call", "custom_tool_call", "local_shell_call"):  # Codex
                        scan(json.dumps(pl.get("arguments") or pl.get("input") or pl.get("action") or "", ensure_ascii=False), ts)
                        continue
                    msg = d.get("message") if isinstance(d.get("message"), dict) else {}
                    c = msg.get("content")
                    if isinstance(c, str):
                        if d.get("type") == "user":
                            for m in re.finditer(r"<command-name>/?([^<]+)</command-name>", c):
                                hit(m.group(1).strip(), ts)
                        continue
                    for it in c if isinstance(c, list) else ():
                        if not isinstance(it, dict) or it.get("type") != "tool_use":
                            continue
                        inp = it.get("input") or {}
                        if it.get("name") == "Skill":
                            hit(str(inp.get("skill", "")).split(":")[-1], ts)
                        elif it.get("name") in ("Read", "Bash", "Grep", "Glob"):
                            scan(json.dumps(inp, ensure_ascii=False), ts)
    return out


def born(name, f):
    """建手册的时间：登记页那行写的起草日期（复制、改写都不变）；没登记的（人工收的）用文件创建时间。"""
    for p in index_pages():
        m = re.search(rf"^- 手册 {re.escape(name)}（(\d{{4}}-\d{{2}}-\d{{2}})", p.read_text(), re.M)
        if m:
            return time.mktime(time.strptime(m.group(1), "%Y-%m-%d"))
    st = f.stat()
    return getattr(st, "st_birthtime", st.st_mtime)


def archive(name, f, desc, day, why):
    """手册整个目录挪进 archive_dir()，删掉指向它的软链，wiki 登记一行。返回新路径。"""
    src = f.parent
    real = src.resolve()
    dst = archive_dir() / name
    if dst.exists():
        dst = archive_dir() / f"{name}-{day}"
    dst.parent.mkdir(parents=True, exist_ok=True)
    os.rename(real, dst)
    for d in [SKILLS, *LINKS]:
        l = d / name
        if l.is_symlink() and not l.exists():  # 指向刚挪走的那份
            l.unlink()
        elif l.is_dir() and not l.is_symlink() and (l / "SKILL.md").exists():  # 两边各放一份真目录的，另一份也挪走
            os.rename(l, dst.parent / f"{dst.name}-{d.parent.name.lstrip('.')}")
    page = WIKI / ARCHIVE_PAGE
    if not page.exists():
        page.parent.mkdir(parents=True, exist_ok=True)
        page.write_text("---\nname: archived-manuals\ndescription: 挪出常驻列表的操作手册（skill）：一行一份，名、为什么下架、"
                        "正文现在在哪；要用就读那份，常用再挪回\nmetadata:\n  scope: 只记下架的手册各一行；在用的手册见 "
                        "auto-manuals.md\n---\n# 下架的操作手册\n挪回：把目录挪回手册目录，Claude 那边再建同名软链。"
                        f"夜里 manuals.py 收尾时，{IDLE_DAYS} 天没人打开的自动挪到这里（不删）。\n## 关键事实\n")
    shown = "~/" + str(dst.relative_to(HOME)) if dst.is_relative_to(HOME) else str(dst)
    page.write_text(page.read_text().rstrip("\n") + f"\n- 下架 {name}（{day}，{why}）：{desc}；正文 {shown}/SKILL.md\n")
    if (WIKI / ".git").exists() and not os.environ.get("MANUALS_NO_COMMIT"):
        subprocess.run(["git", "-C", str(WIKI), "add", ARCHIVE_PAGE], capture_output=True)
        subprocess.run(["git", "-C", str(WIKI), "commit", "-m", f"manuals: {day} 下架 {name}", "--", ARCHIVE_PAGE],
                       capture_output=True)
    return dst


def sweep(day, names=None, now=None, dry=False, opens=None):
    """收尾第二步：路径能改就改、改不了标出；建了满 IDLE_DAYS 天、这些天里没人打开的挪走。返回 [(动作, 名字)]。
    不给 names = 常驻目录里的全部手册（夜里起草的和人工收的都算）。PENDING（待审）模式只查路径不挪。"""
    now = now or time.time()
    since = now - IDLE_DAYS * 86400
    have = existing()
    # 别的软件装的手册（目录里有它的标记文件，如 Pebrel 的 .pebrel-managed）不碰：挪走它当场又装回来（12-07 #2462）
    todo = [n for n in (names or list(have)) if n in have and have[n][1].parent != PENDING
            and not any((have[n][1].parent / m).exists() for m in VENDOR_MARKS)]
    seen = last_opens(todo, since) if opens is None else opens
    out = []
    for n in todo:
        desc, f = have[n]
        k, b = len(out), born(n, f)
        try:
            if dry:
                text, fixed = fix_paths(f.read_text())
                dead = dead_paths(DEAD_MARK.sub("", split_doc(text)[1]))
            else:
                fixed, dead = check_paths(f, day)
            if fixed:
                out.append(("paths-fixed", f"{n} ({fixed})"))
            if dead:
                out.append(("paths-dead", f"{n}: {'；'.join(dead[:3])}"))
            if n in seen or b > since or PENDING:
                continue
            why = f"建了满 {IDLE_DAYS} 天，近 {IDLE_DAYS} 天没人打开"
            out.append(("archive", n) if dry else ("archived", f"{n} → {archive(n, f, desc, day, why)}"))
        except Exception as e:  # noqa: BLE001 — 一份出错不拦别的
            out.append(("sweep-failed", f"{n}: {type(e).__name__}: {e}"))
        for act, what in out[k:]:
            log(f"{act} {what}")
    return out


ROW = re.compile(r"^- 手册 ([a-z0-9-]+)（", re.M)


def index_pages():
    """登记行现在所在的页，行多的在前。wiki 拆页会把 INDEX 的行搬进同目录下的子页，再照 INDEX 原路径写就每晚
    新造一张没人列的同名页。"""
    pages = [(len(ROW.findall(f.read_text())), f) for f in sorted((WIKI / INDEX).parent.rglob("*.md"))]
    return [f for n, f in sorted(pages, key=lambda x: -x[0]) if n]


def auto_names():
    """夜里自动起草的手册名（登记页每份一行）；人工收的（jlc-order、pebrel-runtime 等）不在里面，不碰。"""
    return list(dict.fromkeys(n for f in index_pages() for n in ROW.findall(f.read_text())))


def tidy_all(day, names=None, deadline=None, ask_fn=None):
    """收尾：自动手册里有补充节或临时路径不在坑里的，逐份合并。返回 [(动作, 名字)]。"""
    out = []
    for n in names or auto_names():
        have = existing()
        if n not in have:
            continue
        f = have[n][1]
        if not f.exists() or not needs_tidy(f.read_text()):
            continue
        if deadline and time.time() > deadline:
            log("night budget used up, tidy of the rest waits for tomorrow")
            break
        try:
            if PENDING:
                PENDING.mkdir(parents=True, exist_ok=True)
                draft = PENDING / f"{n}.md"
                if not draft.exists():
                    draft.write_text(f.read_text())
                f = draft
            out.append(("tidy" if tidy(f, day, ask_fn=ask_fn) else "tidy-kept", n))
        except Exception as e:  # noqa: BLE001 — 这份明晚再合
            log(f"tidy {n} FAILED: {type(e).__name__}: {e}")
            out.append(("tidy-kept", n))
        log(f"{out[-1][0]} {n}")
    return out


def register(rows, day):
    """新手册在登记页（index_pages() 行最多的那页，没有就 INDEX）各记一行。页不存在就建；只追加，旧行不动。提交只带这一页。"""
    page = (index_pages() or [WIKI / INDEX])[0]
    index = page.relative_to(WIKI).as_posix()
    if not page.exists():
        page.parent.mkdir(parents=True, exist_ok=True)
        page.write_text("---\nname: auto-manuals\ndescription: 夜里自动起草的操作手册（skill）目录：一行一份，正文在 "
                        "~/.agents/skills/<名>/SKILL.md，按需读；好不好用靠记忆论坛投票\nmetadata:\n  scope: 只记自动起草的"
                        "手册各一行（名、做什么、正文路径、起草日期）；人工收的手册和规则不记这里\n---\n"
                        "# 自动起草的操作手册\n## 关键事实\n")
    text = page.read_text().rstrip("\n") + "\n"
    for name, desc, path in rows:
        shown = "~/" + str(path.relative_to(HOME)) if path.is_relative_to(HOME) else str(path)
        text += f"- 手册 {name}（{day} 夜里起草）：{desc}；正文 {shown}，用到才读\n"
    page.write_text(text)
    if (WIKI / ".git").exists() and not os.environ.get("MANUALS_NO_COMMIT"):
        subprocess.run(["git", "-C", str(WIKI), "add", index], capture_output=True)
        r = subprocess.run(["git", "-C", str(WIKI), "commit", "-m", f"manuals: {day} 起草 {len(rows)} 份手册", "--", index],
                           capture_output=True, text=True)
        log("index commit " + ("ok" if r.returncode == 0 else f"FAILED {(r.stderr or r.stdout)[-200:]}"))


# ── 本机工具没有入口（用户 11-29「通用性的改」）──
# 11-28 鲸鱼娘收到视频链接只 curl 了网页、照标题回：看视频的 watchvid 写在 wiki 里，但没有哪份手册提到它，她不知道
# 有这个工具。上面那套只在「两个会话各自摸索」后才起草，没人摸索过的工具永远进不了手册。这里反过来查：wiki 里写了用法
# 的本机程序（路径带 /bin/、文件在、可执行），名字在哪份手册的名字和简介里都没出现的，把 wiki 里讲它的行交模型起草手册。
TOOL_PATH = re.compile(r"(?<![\w.~/-])((?:~|/)[\w./-]*?/bin/([A-Za-z][\w.-]*[\w]))")
SYSTEM_BIN = re.compile(r"^/(?:usr|bin|sbin|opt|System|Library)/")  # 系统自带、包管理器装的不算本机工具
TOOL_LINES = 12  # 每个工具最多带几行 wiki 原文给模型；助手自定，够看出用法又不撑爆一批
TOOL_SKIP = re.compile(r"^test_|\.(?:bak|orig|swp|json|txt|md|log|swift|go)$|\.bak-")


def tool_gaps(have):
    """{工具名: {"path": 可执行文件, "lines": [wiki 里提到它的行（页:行 原文）]}}，只列哪份手册的名字和简介都没提到的。"""
    # 只认名字和一行简介：CLI 常驻上下文里只有这两样，正文按需才读。watchvid 当时就只在 proxy-7890-fetch 正文里讲 cookie，
    # 简介没提，等于没有入口
    # 名字按短横线拆开也算（bothouse-peek 管的就是 peek）
    known = "\n".join(f"{n} {n.replace('-', ' ')} {d}" for n, (d, _) in have.items())
    found = {}
    # 日志页（log.md）按时间追加、旧做法多，排最后，名额先给正文页
    for page in sorted(WIKI.rglob("*.md"), key=lambda p: (p.name == "log.md", str(p))):
        if any(part.startswith(".") for part in page.relative_to(WIKI).parts):
            continue
        for n, line in enumerate(page.read_text(errors="ignore").splitlines(), 1):
            for raw, name in TOOL_PATH.findall(line):
                if TOOL_SKIP.search(name) or name in GENERIC:
                    continue
                path = Path(os.path.expanduser(raw))
                if SYSTEM_BIN.match(raw) or not (path.is_file() and os.access(path, os.X_OK)):
                    continue
                g = found.setdefault(name, {"path": str(path), "lines": []})
                if len(g["lines"]) < TOOL_LINES:
                    g["lines"].append(f"{page.relative_to(WIKI)}:{n} {line.strip()[:400]}")
    return {k: v for k, v in found.items() if not re.search(rf"(?<![\w-]){re.escape(k)}(?![\w-])", known)}


TOOL_PROMPT = """你在给一组 AI 助手（不同 CLI 的聊天角色）维护「操作手册」（skill）。下面每组是本机一个现成程序：wiki 里写了它的用法，但没有任何一份已有手册提到它的名字，所以助手碰到该用它的事时不知道有它（例：收到视频链接只抓网页、照标题回答，因为没有手册提到看视频用的 watchvid）。

逐组判断：助手在聊天或干活时会不会需要主动调它。只回一个 JSON 对象 {{"groups": [每组一项]}}，不要别的字。每项带 "id"（组号），再加下面之一：
- 不需要（定时任务、钩子、别的程序内部调用的、测试或一次性脚本、已废弃；通用的语言运行时、包管理器、系统命令如 go、python3、uv、pnpm、ffprobe，助手本来就会用）：{{"id": 组号, "skip": "一句理由"}}
- 需要：{{"id": 组号, "name": "小写英文短横线名", "description": "一句话：做什么 + 什么时候用，带 2~5 个用户会说的关键词（例如链接长什么样），不超过 60 个字", "body": "markdown 正文"}}

正文照人工范本：开头一句直接给命令（程序完整路径）；「## 起步」最短能用的步骤；「## 坑」写 wiki 里记的坑；「## 出处」每条一行 wiki 页:行。只写下面原文里出现过的路径、参数和事实，不编。不存在的命令或子命令不要写进开头一句和「起步」。不写密钥、cookie 的值。

已有手册（name：description）：
{existing}

{evidence}
"""


def tools_pass(have, day, seen, deadline=None, ask_fn=None):
    """wiki 里有用法、却没有手册入口的本机工具，交模型起草；判过的（写了或 skip）记进 seen，不再判。返回 (done, rows)。"""
    gaps = {k: v for k, v in tool_gaps(have).items() if k not in seen}
    done, rows = [], []
    if not gaps:
        return done, rows
    log(f"{len(gaps)} tools have wiki usage but no manual: {', '.join(sorted(gaps))}")
    todo = sorted(gaps.items())
    ex = "\n".join(f"- {n}：{d}" for n, (d, _) in have.items()) or "（无）"
    room = MAX_CHARS - len(TOOL_PROMPT.format(existing=ex, evidence=""))
    while todo:
        if deadline and time.time() > deadline:
            log("night budget used up, the rest of the tools wait for tomorrow")
            break
        batch, parts = [], []
        for k, g in todo:
            e = f"## 组 {len(batch)}：{k}（{g['path']}）\n" + "\n".join(g["lines"])
            if batch and sum(map(len, parts)) + len(e) > room:
                break
            batch.append((k, g))
            parts.append(e)
        todo = todo[len(batch):]
        try:
            answers = ((ask_fn or ask)(TOOL_PROMPT.format(existing=ex, evidence="\n\n".join(parts))).get("groups") or [])
        except Exception as e:  # noqa: BLE001 — 这一批明晚再试
            log(f"tool batch of {len(batch)} FAILED: {type(e).__name__}: {e}")
            continue
        for ans in answers:
            try:
                k, g = batch[int(ans["id"])]
                if "skip" in ans:
                    done.append(("skip", f"tool {k} — {ans['skip']}"))
                else:
                    name, desc, path = write_new(ans, day, {"targets": {k}}, ask_fn=ask_fn or ask)
                    have[name] = (desc, path)
                    rows.append((name, desc, path))
                    done.append(("new", f"{name} ← tool {k}"))
                seen.add(k)
                log(f"{done[-1][0]} {done[-1][1]}")
            except Exception as e:  # noqa: BLE001
                log(f"tool answer {str(ans)[:120]} FAILED: {type(e).__name__}: {e}")
    return done, rows


def run(since=None, until=None, dry=False, deadline=None, ask_fn=None, transcripts=None):
    """返回 [(动作, 名字或理由)]。since 不给 = 上次跑到的地方（首次：一天前）。"""
    hi = until or time.time()
    st = json.loads(STATE.read_text()) if STATE.exists() else {}
    new_from = since or st.get("at") or hi - FIRST
    lo = new_from - FIRST  # 今晚新摸索的那次，和前一天里另一次配成一对也算重复
    transcript_root = transcripts or (Path(os.environ["MANUALS_TRANSCRIPTS"]) if os.environ.get("MANUALS_TRANSCRIPTS") else None)
    if transcript_root:
        files = {p.stem: p for p in transcript_root.glob("**/*.jsonl")
                 if p.stat().st_mtime >= lo and not str(p).startswith(("/tmp", "/private/tmp"))}
    else:
        files = {s.id: s.path for s in sessionlog.sessions(ROLE or None, hosts=True)
                 if s.path.stat().st_mtime >= lo and not str(s.path).startswith(("/tmp", "/private/tmp"))}
    try:
        dd = wikiroot.load_datadir()
        if dd and dd.isolation_rules():
            iso = dd.isolator()
            files = {sid: p for sid, p in files.items() if not wikiroot.is_isolated_source(dd, p.stem, p, iso=iso)}
    except Exception:  # noqa: BLE001
        pass
    gs = candidates(files, lo, new_from, hi)
    log(f"{len(files)} sessions, {len(gs)} repeated-search groups")
    if dry:
        for k, g in sorted(tool_gaps(existing()).items()):
            print("tool", k, "|", g["path"], "|", len(g["lines"]), "wiki lines")
        for g in gs:
            print(len(g["sessions"]), "sessions |", ", ".join(sorted(g["targets"])))
            for eps in g["sessions"].values():
                print("   ", f"{eps[0][0]}:{eps[0][1]['line']}")
        return []
    have, day, done, rows = existing(), time.strftime("%Y-%m-%d", time.localtime(hi)), [], []
    seen = set(st.get("groups", []))
    todo = [(("|".join(sorted(g["targets"]))), g) for g in gs]
    todo = [(k, g) for k, g in todo if k not in seen]
    mp = maps() or "（无）"
    while todo:
        if deadline and time.time() > deadline:
            log("night budget used up, the rest waits for tomorrow")
            break
        ex = "\n".join(f"- {n}：{d}" for n, (d, _) in have.items()) or "（无）"
        room = MAX_CHARS - len(PROMPT.format(maps=mp, existing=ex, evidence=""))
        batch, parts = [], []
        for k, g in todo:  # 一批塞到上下文上限为止（同 ingest.py batches_of）；单组过大的只截它自己
            e = f"## 组 {len(batch)}：找的对象 {', '.join(sorted(g['targets']))}\n" + evidence(g, room)
            if batch and sum(map(len, parts)) + len(e) > room:
                break
            batch.append((k, g))
            parts.append(e)
        todo = todo[len(batch):]
        try:
            res = (ask_fn or ask)(PROMPT.format(maps=mp, existing=ex, evidence="\n\n".join(parts)))
            answers = res.get("groups") or []
        except Exception as e:  # noqa: BLE001 — 这一批明晚再试
            log(f"batch of {len(batch)} FAILED: {type(e).__name__}: {e}")
            continue
        # 新写的先落，再落 append（同一次回答里 append 到新名字）
        for ans in sorted(answers, key=lambda x: "append" in x):
            try:
                k, g = batch[int(ans["id"])]
                if "skip" in ans:
                    done.append(("skip", f"{k} — {ans['skip']}"))
                elif "append" in ans:
                    done.append(("append", f"{write_append(ans, day, have)} ← {k}"))
                else:
                    name, desc, path = write_new(ans, day, g, ask_fn=ask_fn or ask)
                    have[name] = (desc, path)
                    rows.append((name, desc, path))
                    done.append(("new", f"{name} ← {k}"))
                seen.add(k)
                log(f"{done[-1][0]} {done[-1][1]}")
            except Exception as e:  # noqa: BLE001 — 一组落不下不拦别的组，这组明晚再试
                log(f"group answer {str(ans)[:120]} FAILED: {type(e).__name__}: {e}")
    tseen = set(st.get("tools", []))
    tdone, trows = tools_pass(have, day, tseen, deadline=deadline, ask_fn=ask_fn)
    done += tdone
    rows += trows
    if rows:
        register(rows, day)
    STATE.parent.mkdir(parents=True, exist_ok=True)
    STATE.write_text(json.dumps({"at": hi, "groups": sorted(seen), "tools": sorted(tseen)}, ensure_ascii=False))
    done += tidy_all(day, deadline=deadline, ask_fn=ask_fn)  # 收尾：补充合进正文、临时路径清掉（用户 11-02）
    done += sweep(day)  # 收尾：查路径、下架没人打开的
    return done


if __name__ == "__main__":
    ap = argparse.ArgumentParser()
    ap.add_argument("--since")
    ap.add_argument("--until")
    ap.add_argument("--dry", action="store_true")
    ap.add_argument("--tidy", nargs="*", metavar="NAME", help="只做收尾合并（不给名字 = 全部自动手册）")
    ap.add_argument("--sweep", nargs="*", metavar="NAME", help="只做收尾下架：查路径、挪走没人打开的（不给名字 = 常驻目录里全部手册；配 --dry 只列）")
    a = ap.parse_args()
    ts = lambda s: time.mktime(time.strptime(s, "%Y-%m-%d %H:%M")) if s else None
    if a.sweep is not None:
        for act, what in sweep(time.strftime("%Y-%m-%d"), a.sweep or None, dry=a.dry):
            print(act, what)
        sys.exit(0)
    if a.tidy is not None:
        for act, what in tidy_all(time.strftime("%Y-%m-%d"), a.tidy or None):
            print(act, what)
        sys.exit(0)
    for act, what in run(ts(a.since), ts(a.until), a.dry):
        print(act, what)
