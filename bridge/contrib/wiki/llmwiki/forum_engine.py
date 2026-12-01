"""新论坛（问答站 + 自家搜索引擎）的共用入口：管理页「论坛」栏、每轮推送、角色搜索三处都从这里查（#2224，用户 12-01 20:25「切」）。

开关 = wiki 程序目录里的一个文件 <wiki>/bin/forum-engine.url，内容一行引擎地址（如 http://127.0.0.1:9090）。
  有这个文件：三处都走新论坛；删掉或改名：三处当场回旧路（旧论坛页、wiki 逐行推送、wiki 逐行搜索），不用重启。
  没有这个文件的机器（产品用户）一切照旧。
引擎接口（engine/serve.py）：GET /health → {"ok", "posts", "site"}；GET /search?q=&type=&size=&pool=&detail=1 → {"hits": [...]}。
引擎连不上、超时、答错都返回 None，调用方回旧路。数字（条数、限时、精排条数）都由调用方按自己的出处给。
"""
import json, urllib.parse, urllib.request
from pathlib import Path

SWITCH = "forum-engine.url"


def url(wiki):
    """开关文件里的引擎地址；没有开关返回空串。wiki = wiki 根目录（不是 bin）。"""
    if wiki is None:
        return ""
    try:
        return (Path(wiki) / "bin" / SWITCH).read_text(encoding="utf-8").strip().rstrip("/")
    except OSError:
        return ""


def _get(base, path, timeout):
    try:
        with urllib.request.urlopen(base + path, timeout=timeout) as r:
            return json.loads(r.read() or b"{}")
    except Exception:
        return None


def site(wiki, timeout):
    """新论坛网址（问答站自己的 site_url，引擎 /health 带出来）；没开关或引擎没答返回空串。"""
    base = url(wiki)
    d = _get(base, "/health", timeout) if base else None
    return (d or {}).get("site") or ""


def search(wiki, q, size, kind, timeout, pool=None):
    """查新论坛，返回命中列表 [{id, type, qid, title, url, snippet, ce, ...}]；没开关或引擎没答返回 None（调用方走旧路）。
    pool = 精排条数（None = 引擎默认）。"""
    base = url(wiki)
    if not base or not q.strip():
        return None
    qs = {"q": q, "size": size, "type": kind, "detail": 1}
    if pool:
        qs["pool"] = pool
    d = _get(base, "/search?" + urllib.parse.urlencode(qs), timeout)
    return d.get("hits") if isinstance(d, dict) and isinstance(d.get("hits"), list) else None
