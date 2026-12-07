#!/usr/bin/env python3
"""打回的依据：打回一件已交回的活，理由里要引一句用户原话或验收标准（「…」），程序核它真在这件活里。
来源：用户 12-01「成品是需要验收 但是有时候有些不该打回的反复打回」，批的规矩「打回要立规矩：只能拿你的原话或验收标准打回。
只是措辞、字眼的问题不准打回，查出误拦就去改检查程序。同一个理由第二次打回，直接转给你定，不再打第三圈」。
例：#2167 内容合格，只因交回里写了「视频」两个字被放行检查连拦两轮，两次打回都是在让工作区改字眼绕检查。
同一理由第二次打回转用户定在任务板（../gate/board.py same_reason / reject）。"""
import re
from pathlib import Path

import _extra_action
import _source

NO_BASIS = "打回只能依据用户原话或验收标准，请引出原句；只是措辞字眼的问题不打回，去改误拦的检查程序"
QUOTED = re.compile(r"「([^」]*)」|“([^”]*)”|『([^』]*)』|\"([^\"]*)\"")
MIN_QUOTE = 4  # 去标点后至少几个字才算引了一句：「做」「视频」这种一两个字的词，原话里随处都有，不算依据


def norm(s):
    """去掉空白和标点（含全角），只留字和数字，用来做子串比对。"""
    return re.sub(r"[\W_]+", "", s or "")


def quotes(text):
    """text 里引号括起来的片段（原样），按出现顺序。"""
    return [next(g for g in m.groups() if g is not None) for m in QUOTED.finditer(text or "")]


def accept_text(notes):
    """交接里的验收标准：标题含「验收」的节，加上以「验收标准：」开头的行。"""
    out, keep = [], False
    for ln in (notes or "").splitlines():
        s = ln.strip()
        if s.startswith("#"):
            keep = "验收" in s
            continue
        if keep or re.match(r"^[-*•\s]*验收(?:标准)?[：:]", s):
            out.append(ln)
    return "\n".join(out)


def basis_text(path):
    """这件活能拿来打回的依据：用户原话（交接「用户原话」节 + 讨论原文里用户说的）和验收标准，拼成一段。"""
    parts = [_extra_action.user_text_of(path) or ""]
    try:
        parts += [t for _, who, t in _source.read_dump(_source.dump_path(path)) if _source.is_user(who, t)]
    except Exception:  # noqa: BLE001  讨论原文读不到就只用原话节
        pass
    try:
        parts.append(accept_text(Path(path).read_text(encoding="utf-8")))
    except OSError:
        pass
    return "\n".join(p for p in parts if p)


def cited(text, basis):
    """text 里引的、真在 basis 里的第一句（原样）；没有返回 None。"""
    b = norm(basis)
    for q in quotes(text):
        n = norm(q)
        if len(n) >= MIN_QUOTE and n in b:
            return q
    return None


def problem(text, path):
    """打回理由没引出用户原话或验收标准就返回报错文字，引出了返回 None。
    交接里原话和验收标准都读不到（旧交接、交接文件没了）不拦：没东西可核，拦了就打不回。"""
    basis = basis_text(path) if path else ""
    if not norm(basis):
        return None
    return None if cited(text, basis) else NO_BASIS
