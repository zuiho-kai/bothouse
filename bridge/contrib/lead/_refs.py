"""派活时查任务文件里的参照路径（#2845）。

12-11 #2836：任务单写「参照 scripts/chrome_user_driver.py:434、:570、:1160 和 notes/2823-client-timing/README.md」，没写根目录，
接手的工作区满盘找了七分钟。规矩早就写着「参照实现写在交活的地方，不知道写『待工作区查』」，靠人记不住，改成程序查：
th give、th again、th no 交出去之前，任务文件里说「参照 / 参考 / 照着 …」的那一句、和标题带「参照」「参考」的那一节里，
写成文件路径的逐个看：不是完整路径（不以 / 或 ~ 开头）或盘上不存在，就点名报错不派。没写路径的
（「无（新建）」「待工作区查」）不查。

相对路径只有一种情况放行：任务文件里另外写了一个盘上存在的目录（完整路径），这条相对路径在那个目录下找得到
（「仓库 /Users/x/repo」加「参照 core/a.go:12」），接手的人照文件就能找到，不用满盘找。

不查的：用户原话节（用户怎么说都不拦）、程序自己附的节（原话出处、转交结果、上一棒留下的）、网址、
本机没有那个顶层目录的路径（/workspace/… 这类是别的机器上的，本机判不了）、所在那一句写明在远端的路径。
"""
import glob, os, re

# 这些标题下面的内容不是派活人写的参照
SKIP_HEADING = re.compile(r"用户原话|原话出处|转交结果|上一棒留下|旧定案|程序附|程序搜出")
REF_HEADING = re.compile(r"参照|参考")
# 一句话里出现这些词，这句里的文件路径算参照
REF_WORD = re.compile(r"参照|参考|照着|照这个|原件|现成实现|现成的实现|底稿")
NOT_REF = re.compile(r"只作参考|仅作参考|仅供参考|供参考|作参考|参考价值")  # 这些「参考」不是在指参照物
REMOTE = re.compile(r"远端|远程|服务器上|真机上|容器里|ssh\b")  # 这一句说的是别的机器上的路径，本机不查在不在
URL = re.compile(r"[a-zA-Z][a-zA-Z0-9+.\-]*://\S+")
LINES = r"(?::\d[\d,\-]*(?:、:\d[\d,\-]*)*)?"  # x.py:434、:570、:1160
STOP = r"\s，。；、：）」』》】\"'`<>|（「『《【"
ABS = re.compile(rf"(?<![A-Za-z0-9_.\-/~\u2e80-\u9fff])(?:~/|/)[^{STOP}]+")
# 相对路径：带后缀的文件名（可带目录），或以 / 结尾的目录；origin/develop、A/B 这类不带后缀的不算
REL = re.compile(rf"(?<![A-Za-z0-9_.\-/~*<>])(?:\.{{1,2}}/)?(?:[A-Za-z0-9_.\-]+/)*[A-Za-z0-9_][A-Za-z0-9_.\-]*\.[A-Za-z][A-Za-z0-9]{{0,7}}{LINES}(?![A-Za-z0-9_/])"
                 rf"|(?<![A-Za-z0-9_.\-/~*<>])(?:\.{{1,2}}/)?[A-Za-z_][A-Za-z0-9_.\-]*/(?:[A-Za-z0-9_.\-]+/)+(?![A-Za-z0-9_.\-])")
# 单独一个文件名（不带目录）只认这些后缀，免得把 v0.2.8、e.g.、bothouse.app 当文件
BARE_EXT = {"py", "go", "md", "json", "jsonl", "toml", "yaml", "yml", "sh", "js", "mjs", "ts", "tsx", "jsx", "html", "css",
            "txt", "csv", "png", "jpg", "jpeg", "webp", "gif", "mp4", "mov", "wav", "mp3", "pdf", "ipynb", "c", "h", "cpp",
            "rs", "java", "kt", "swift", "sql", "log", "patch", "diff", "svg", "psd", "blend"}
LINE_TAIL = re.compile(r":\d[\d,\-]*(?:、:\d[\d,\-]*)*$")


def _exists(raw):
    """完整路径在不在盘上。带行号的去掉行号；带 * 的按通配；路径后面紧跟着汉字的，退到汉字之前再看一次。"""
    p = os.path.expanduser(LINE_TAIL.sub("", raw).rstrip(".,;:"))
    if os.path.exists(p) or (any(c in p for c in "*?[") and glob.glob(p)):
        return True
    cut = re.sub(r"[^\x00-\x7f]+[^/]*$", "", p)
    return bool(cut) and cut != p and len(cut) > 2 and os.path.exists(cut.rstrip(".,;:"))


ROOT_SKIP = re.compile(r"原话出处|旧定案|程序搜出")
QUOTED = re.compile(r"「[^」]*」|『[^』]*』|“[^”]*”")  # 引号里是在转述别人怎么写的，里面的相对路径不算这件活的参照


def _clauses(text, roots=False):
    """（这一句，是不是在参照节里）。按行、再按句号分号分。roots：找目录用，用户原话、转交结果这些节里写的目录也是线索。"""
    keep, in_ref = True, False
    for line in text.splitlines():
        if line.lstrip().startswith("#"):
            keep = not (ROOT_SKIP if roots else SKIP_HEADING).search(line)
            in_ref = bool(REF_HEADING.search(line))
            continue
        if not keep:
            continue
        for c in re.split(r"[。；;]", line):
            if c.strip():
                yield c, in_ref


def _local(raw):
    """完整路径的顶层目录本机有没有：没有就是别的机器上的路径，本机判不了。"""
    p = os.path.expanduser(raw)
    top = "/" + p.lstrip("/").split("/", 1)[0]
    return raw.startswith("~") or ("/" in p.strip("/") and os.path.isdir(top))


def _roots(text):
    """任务文件里写到的、盘上存在的目录（程序附的原话出处节不算：那是聊天记录的位置，不是活的位置）。
    写的是文件取它所在的目录；每个目录再带上往上两层（写了 repo/scripts/a.py，repo 也算）。"""
    out = []
    for clause, _ in _clauses(text, roots=True):
        for m in ABS.finditer(URL.sub(" ", clause)):
            p = os.path.expanduser(LINE_TAIL.sub("", m.group(0)).rstrip(".,;:"))
            d = os.path.normpath(p) if os.path.isdir(p) else os.path.dirname(p) if os.path.isfile(p) else ""
            for _ in range(3):
                if not d or d in ("/", os.path.expanduser("~")) or d.count("/") < 3:
                    break
                if d not in out:
                    out.append(d)
                d = os.path.dirname(d)
    return out


def bad_refs(text):
    """任务文件 text 里有毛病的参照路径：[(原文写法, 毛病)]，按出现先后，不重复。"""
    out, seen, roots = [], set(), None
    for clause, in_ref in _clauses(text):
        if not (in_ref or REF_WORD.search(NOT_REF.sub("", clause))):
            continue
        clause = URL.sub(" ", clause)
        spans = []
        for m in ABS.finditer(clause):
            raw = m.group(0).rstrip(".,;:")
            spans.append(m.span())
            if raw in seen or not _local(raw) or REMOTE.search(clause) or "{" in raw:
                continue
            if not _exists(raw):
                seen.add(raw)
                out.append((raw, "盘上不存在"))
        for m in REL.finditer(QUOTED.sub(lambda q: " " * len(q.group(0)), clause)):
            if any(a <= m.start() < b for a, b in spans):
                continue
            raw = m.group(0)
            name = LINE_TAIL.sub("", raw)
            if raw in seen or "/" not in name and name.rsplit(".", 1)[-1].lower() not in BARE_EXT:
                continue
            if roots is None:
                roots = _roots(text)
            if any(os.path.exists(os.path.join(r, name)) for r in roots):
                continue
            seen.add(raw)
            out.append((raw, "不是完整路径" + ("，文件里写的目录下也没有" if roots else "")))
    return out


def complaint(path, bad):
    """报错全文：点名每一条，说怎么改。"""
    return (f"任务文件 {path} 里的参照路径有 {len(bad)} 条接手的人找不到，没派：\n"
            + "\n".join(f"  {raw}　{why}" for raw, why in bad)
            + "\n改成从 / 或 ~ 开头、盘上存在的完整路径再派（或在文件里写明它所在的目录的完整路径）；"
            "确实不知道在哪，把路径删掉写「待工作区查」；没有参照写「无（新建）」。")
