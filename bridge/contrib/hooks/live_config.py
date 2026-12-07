"""在用的桥配置（config.toml）只能经 `bothouse config apply` 改（#2349）。
起因 2026-12-04 19:18：助手在线上 config.toml 手加一行环境变量就重启了桥，桥代码要过合并、隔离桥、测试，
线上配置什么关都不过；那一行让一条线 14 分钟全报未登录。apply 先让改到的每条线真回一句话，过了才换上。
bash-guard（命令行写入）和 param-source-guard（Edit/Write）都用这里判断。"""
import os
import re
import shlex

import datadir

HOW = ("在用的桥配置不能直接改（2026-12-04 手改一行让整条线 14 分钟登不上）。"
       "改法：cp 一份 → 改那份 → `bothouse config apply <那份>`：它先让改到的每条线真回一句话，都过了才换上并留旧份；"
       "不过就不换，线上不动。只看不改的命令（cat、grep、diff、cp 出副本）照常放行。")


def live_paths():
    """在用配置的真实路径：桥给角色导出的 CC_CONFIG_PATH，和数据目录下的 config.toml。"""
    out = set()
    for p in (os.environ.get("CC_CONFIG_PATH", ""), os.path.join(str(datadir.data_dir()), "config.toml")):
        if p:
            out.add(os.path.realpath(os.path.expanduser(p)))
    return {p for p in out if os.path.isfile(p)}


def _is_live(word, cwd, lives):
    w = word.strip("'\"")
    w = re.sub(r"^\$\{?HOME\}?", os.path.expanduser("~"), w)
    w = os.path.expanduser(w)
    if not w.endswith("config.toml"):
        return False
    return os.path.realpath(os.path.join(cwd, w)) in lives


def edit_targets_live(path, cwd=None):
    lives = live_paths()
    return bool(path) and _is_live(path, cwd or os.getcwd(), lives)


REDIR = re.compile(r"(?:^|[^<>&\d])(?:\d?>>?|&>>?)\s*(['\"]?[^\s;|&'\"]+['\"]?)")
SCRIPT_WRITE = re.compile(r"open\([^)]*['\"][wa]b?\+?['\"]|write_text|write_bytes|\.write\(|writeFileSync|os\.replace|shutil\.(?:copy|move)")


HEREDOC = re.compile(r"<<-?\s*(['\"]?)(\w+)\1[^\n]*\n(.*?)\n\s*\2\s*(?:\n|$)", re.S)


def _without_heredoc_bodies(cmd):
    """heredoc 正文是喂给程序的文字（汇报、脚本），不是要执行的 shell：重定向和命令只看正文之外。"""
    return HEREDOC.sub(lambda m: m.group(0)[:m.start(3) - m.start(0)] + "\n", cmd)


def shell_writes_live(cmd, cwd=None):
    """命令会写在用配置就返回 True：重定向到它、sed/perl -i 它、tee 它、cp/mv/ln/install/ditto 到它、脚本里写它。"""
    lives = live_paths()
    if not lives or "config.toml" not in cmd:
        return False
    cwd = cwd or os.getcwd()
    full, cmd = cmd, _without_heredoc_bodies(cmd)
    for m in REDIR.finditer(cmd):
        if _is_live(m.group(1), cwd, lives):
            return True
    for seg in re.split(r"\|\||&&|[;\n|]", cmd):
        try:
            t = shlex.split(seg, comments=True)
        except ValueError:
            t = seg.split()
        while t and ("=" in t[0] and not t[0].startswith("-") or t[0] in ("sudo", "env", "command", "time")):
            t = t[1:]
        if not t:
            continue
        prog, args = os.path.basename(t[0]), t[1:]
        hits = [a for a in args if _is_live(a, cwd, lives)]
        if prog in ("bothouse", "cc-connect"):
            continue
        if prog in ("sed", "gsed", "perl") and hits and any(a.startswith("-i") or a.startswith("--in-place") or re.match(r"^-[a-zA-Z]*i", a) for a in args):
            return True
        if prog == "tee" and hits:
            return True
        if prog in ("cp", "mv", "ln", "install", "ditto", "rsync", "truncate", "rm", "chmod") and args and _is_live(args[-1], cwd, lives):
            return True
    # 脚本（含 heredoc，正文跨行）里写它：命令里提到在用配置、又有写文件的调用
    if re.search(r"\b(python3?|node|ruby|perl|osascript)\b", cmd) and SCRIPT_WRITE.search(full) and \
            any(_is_live(w, cwd, lives) for w in re.findall(r"[^\s'\"()=,]*config\.toml", full)):
        return True
    return False
