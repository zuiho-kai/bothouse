"""本机叠加规则 <数据目录>/collaboration/handoff-rules.local.json（不进发布包）里现在还有人读的两样：
- checks 里 type 是 ref_local 的那条：怎么从任务文件里认参考链接和本地参考图/视频（ref_material；th ok 带成品放行时拿它对原件）；
- flags：本机钩子（collaboration/local/hooks.py）自己的开关，经 load()["flags"]、LOCAL 读。
没有这份文件就是没有参考规则、没有开关。"""
import json, os, re
from pathlib import Path

# 脚本装在 <数据目录>/collaboration/runtime/lead，规则在 <数据目录>/collaboration/
LOCAL = Path(os.environ.get("HANDOFF_RULES_LOCAL") or Path(__file__).resolve().parent.parent.parent / "handoff-rules.local.json")


def load():
    """{"checks": [...], "flags": {...}}；文件在却读不出来就报错，不当成没有规则。"""
    try:
        got = json.loads(LOCAL.read_text(encoding="utf-8"))
    except FileNotFoundError:
        got = {}
    except (OSError, ValueError) as e:
        raise RuntimeError(f"本机规则文件读不到：{LOCAL}（{e}）") from e
    return {"checks": got.get("checks") or [], "flags": got.get("flags") or {}}


def ref_material(text, c=None):
    """任务文件里的参考材料：(参考链接, 存在的本地参考图/视频, 写了但不存在的本地参考路径)。
    程序追加的节（标题含 skip_heading_re，如「旧定案（程序搜出）」）不算，那是搜出来的旧材料，不是这件活的参考。"""
    c = c or next((x for x in load()["checks"] if x.get("type") == "ref_local"), None)
    if c is None:
        return [], [], []
    skip, keep, lines = re.compile(c["skip_heading_re"]), True, []
    quote, need, in_quote, quoted = c.get("quote_section"), c.get("quote_need_re"), False, []
    for l in text.splitlines():
        if l.lstrip().startswith("#"):
            keep = not skip.search(l)
            in_quote = bool(quote and quote in l)
        if keep:
            (quoted if in_quote else lines).append(l)
    # #2156 用户 11-29 贴了条推文聊别的事，交活却被逼着附那条推文的图、放行时还拿它比像不像：原话节里的链接只有用户
    # 说了要照参考做（quote_need_re 命中原话节）才算这件活的参考；交接自己写的参考图、原件、总目标里的链接照旧算
    if not (quote and need) or re.search(need, "\n".join(quoted)):
        lines += quoted
    link, hint, url = re.compile(c["link_re"]), re.compile(c["hint_re"]), re.compile(c["url_re"])
    links = []
    for l in lines:
        found = [m.group(0) for m in link.finditer(l)]
        if hint.search(l):
            found += [m.group(0) for m in url.finditer(l)]
        links += [u.rstrip(".,;:：，。；") for u in found]
    local, media = re.compile(c["local_re"]), re.compile(c["media_re"], re.I)
    have, gone = [], []
    for l in lines:
        for m in local.finditer(l):
            raw = m.group(0).rstrip(".,;:：，。；")
            p = Path(re.sub(r":[0-9][0-9,-]*$", "", raw)).expanduser()  # figure.js:19-20 这类带行号的
            if p.is_file() and media.search(p.name):
                have.append(str(p))
            elif not p.exists():
                gone.append(raw)
    return list(dict.fromkeys(links)), list(dict.fromkeys(have)), list(dict.fromkeys(gone))
