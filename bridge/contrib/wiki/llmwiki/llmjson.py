#!/usr/bin/env python3 -I
"""问模型要格式化结果（JSON 或别的固定格式）的共用模块。#2288 用户 2026-12-03「这个问题怎么根源处理，不是第一次了」→「做」。

为什么有它：每个脚本各写一份「调模型 → 找 { … } → json.loads → 不行原样再问」，几百份复制品三个共同的缺口：
不要求模型只回 JSON；回坏了不告诉它坏在哪，原样重发；材料太长不截。现场：12-03 05:07 夜间复盘 RETAINED（模型在字符串里
写了没转义的 "开"，Expecting ',' delimiter）；#2285 qeval 日志 65 行里 44 行「ds 重试 N 无 JSON」。

做法照抄两家开源，不自创：
- json_repair（github.com/mangiucugna/json_repair，MIT）：常见坏法本地先修，不花一次调用——代码块围栏、前后多余文字、
  字符串里没转义的双引号（后面不是 , } ] : 的 " 当字面量）、字符串里的裸换行、尾逗号、截断后没收的括号和引号。
- instructor（github.com/567-labs/instructor）的 reask：校验不过时，把上一次的回答作为 assistant 消息、出错原因和位置
  作为 user 消息接在对话后面，让模型改它自己的回答，不原样重发。
本机脚本多用 python3 -I 跑（不读用户装的包），所以两者的做法照抄进这里，只用标准库。

用法：
    import os, sys; sys.path.insert(0, os.path.expanduser("~/wiki/bin")); import llmjson
    obj = llmjson.ask("……只输出一个 JSON 对象……", label="题 17")           # 走 [aux_models] 或 BOTHOUSE_AUX_* 显式配置
    obj = llmjson.ask(prompt, check=lambda o: "" if "answer" in o else "缺 answer 字段")
    obj = llmjson.ask(prompt, parse=my_parser)  # 非 JSON 的固定格式：my_parser(文本) 解不了就抛 ValueError("哪里不对")
    obj = llmjson.ask(messages, send=my_send)    # 自己的路由：my_send(messages) -> 回答原文
    data = llmjson.loads(model_text)             # 模型已经回了（如 agent 引擎的最终回答）：只做本地修 + 解析
三次都不行抛 llmjson.Failed，消息里带 label（哪题）和最后一次的错，调用方记下这题接着做下一题，不空等。

提交前检查：python3 llmjson.py --guard（全局 git pre-commit 调它）拦新加的手写调模型代码，提示改用本模块。
"""
import json
import os
import re
import sys
import time

BASE = os.environ.get("BOTHOUSE_AUX_BASE_URL", "").strip()
MODEL = os.environ.get("BOTHOUSE_AUX_MODEL", "").strip()
API_KEY = os.environ.get("BOTHOUSE_AUX_API_KEY", "").strip()
TRIES = 3
LIMIT = 64000
SYSTEM = "你只输出一个 JSON 对象，不要任何别的文字，不要代码块。字符串里要用引号就用「」，或把 \" 转义。"


class Failed(ValueError):
    """三次都没拿到合格结果。label = 哪一题；raw = 最后一次的回答原文；errors = 每次的错。"""

    def __init__(self, label, errors, raw):
        self.label, self.errors, self.raw = label, errors, raw
        super().__init__(f"{label or '?'}：{len(errors)} 次都没拿到合格结果，最后一次：{errors[-1] if errors else '?'}")


# ---- 截短 ----
def clip(text, limit=LIMIT):
    """超过 limit 字：留前 limit 字，末尾写明截掉多少（同 qeval ref_text 的 t[:CAP]）。"""
    if not limit or len(text) <= limit:
        return text
    return text[:limit] + f"\n…（材料太长，后面截掉 {len(text) - limit} 字）"


# ---- 本地修（照 json_repair 的规则） ----
def _strip(text):
    """去代码块围栏和 JSON 前面的说明文字：从第一个 { 或 [ 起。"""
    t = (text or "").strip()
    m = re.search(r"```(?:json|JSON)?\s*\n(.*?)```", t, re.S)
    if m and m.group(1).lstrip()[:1] in "{[":
        t = m.group(1)
    i = min([j for j in (t.find("{"), t.find("[")) if j >= 0], default=-1)
    if i < 0:
        raise ValueError("回答里没有 JSON（没有 { 或 [）")
    return t[i:]


_VALUE_START = set('"{[-0123456789tfn')


def _skip_ws(t, j):
    while j < len(t) and t[j] in " \t\r\n":
        j += 1
    return j


def repair(t):
    """逐字重写成合法 JSON：字符串里没转义的 "（后面跟的不是 , } ] : 或结尾）当字面量转义；字符串里的裸换行、制表符转义；
    , 后面紧跟 } ] 的尾逗号去掉；文本没完就补上没收的引号和括号。只修 JSON 部分，后面多出的文字留给 raw_decode 丢掉。"""
    out, stack, in_str, i, n = [], [], False, 0, len(t)
    while i < n:
        c = t[i]
        if in_str:
            if c == "\\" and i + 1 < n:
                out.append(t[i:i + 2]); i += 2; continue
            if c == '"':
                j = _skip_ws(t, i + 1)
                nxt = t[j] if j < n else ""
                closes = nxt in ("", "}", "]", ":")
                if nxt == ",":  # 逗号后面还得像下一个值或键，才算真收尾（json_repair 同规则）
                    k = _skip_ws(t, j + 1)
                    closes = k >= n or t[k] in _VALUE_START or t[k] in "}]"
                if closes:
                    in_str = False; out.append(c)
                else:
                    out.append('\\"')
                i += 1; continue
            out.append({"\n": "\\n", "\r": "\\r", "\t": "\\t"}.get(c, c)); i += 1; continue
        if c == '"':
            in_str = True
        elif c in "{[":
            stack.append("}" if c == "{" else "]")
        elif c in "}]":
            while out and out[-1] in " \t\r\n":
                out.pop()
            if out and out[-1] == ",":
                out.pop()
            if stack:
                stack.pop()
            out.append(c); i += 1
            if not stack:
                return "".join(out) + t[i:]
            continue
        out.append(c); i += 1
    if in_str:
        out.append('"')
    s = "".join(out).rstrip()
    if s.endswith(","):
        s = s[:-1]
    return s + "".join(reversed(stack))


# 实测：12-03 05:07 复盘坏回答，出错点前 60 字里才有引起错误的「"开"」，后面 30 字够看出下一个字段
BEFORE, AFTER = 60, 30


def where(text, err):
    """JSONDecodeError → 「第 L 行第 C 列：…前文⟦这里⟧后文…」，给模型看坏在哪。"""
    pos = getattr(err, "pos", None)
    if pos is None:
        return str(err)
    a, b = max(0, pos - BEFORE), min(len(text), pos + AFTER)
    return (f"{err.msg}，第 {err.lineno} 行第 {err.colno} 列：…{text[a:pos]}⟦这里⟧{text[pos:b]}…"
            .replace("\n", "⏎"))


def loads(text, want=dict):
    """模型回答 → 第一个 JSON 值（want=dict/list 限定类型；None 不限）。先原样解，不行本地修再解；都不行抛 ValueError，
    消息里写明坏在第几行第几列、附近原文。"""
    t = _strip(text)
    try:
        data, _ = json.JSONDecoder().raw_decode(t)
    except json.JSONDecodeError as e:
        first = e
        try:
            data, _ = json.JSONDecoder().raw_decode(repair(t))
        except json.JSONDecodeError:
            raise ValueError("不是合法 JSON：" + where(t, first)) from None
    if want is not None and not isinstance(data, want):
        raise ValueError(f"要的是一个 JSON {'对象' if want is dict else '数组'}，回的是 {type(data).__name__}")
    return data


# ---- 发请求 ----
# 沿用已有配置：forum_rules.free_ask timeout=600；regen.ds / paper-trade ds.call 网络重试共 4 次、退避 2^(n+1) 秒
TIMEOUT, NET_TRIES = 600, 4


def _toml_reader(data_dir):
    """Load TOML parser: stdlib tomllib (3.11+), installed tomli, or bundled hooks/third_party/tomli (3.9/3.10)."""
    try:
        import tomllib
        return tomllib
    except ImportError:
        pass
    try:
        import tomli
        return tomli
    except ImportError:
        pass
    import importlib.util
    here = os.path.dirname(os.path.abspath(__file__))
    candidates = [
        os.path.join(here, "third_party", "tomli"),
        os.path.normpath(os.path.join(here, "..", "..", "hooks", "third_party", "tomli")),
        os.path.join(data_dir, "hooks", "third_party", "tomli"),
    ]
    for pkg in candidates:
        init = os.path.join(pkg, "__init__.py")
        if not os.path.isfile(init):
            continue
        mod_name = "llmjson_bundled_tomli"
        if mod_name in sys.modules:
            return sys.modules[mod_name]
        spec = importlib.util.spec_from_file_location(mod_name, init, submodule_search_locations=[pkg])
        if spec and spec.loader:
            mod = importlib.util.module_from_spec(spec)
            sys.modules[mod_name] = mod
            spec.loader.exec_module(mod)
            return mod
    return None


def _toml_aux(task=None):
    """Read optional [aux_models] / [aux_models.tasks.<task>] from config.toml when env vars are unset."""
    data_dir = os.environ.get("CC_DATA_DIR") or os.environ.get("BOTHOUSE_DATA_DIR") or os.path.expanduser("~/.bothouse")
    reader = _toml_reader(data_dir)
    if reader is None:
        return "", "", "", ()
    cfg_path = os.environ.get("CC_CONFIG_PATH") or os.path.join(data_dir, "config.toml")
    try:
        with open(cfg_path, "rb") as f:
            cfg = reader.load(f)
    except (OSError, ValueError):
        return "", "", "", ()
    aux = cfg.get("aux_models")
    if not isinstance(aux, dict):
        return "", "", "", ()
    tasks = aux.get("tasks") if isinstance(aux.get("tasks"), dict) else {}
    sources = [tasks.get(task) if task else None, aux]
    base = model = key = ""
    provs = ()
    for src in sources:
        if not isinstance(src, dict):
            continue
        base = base or str(src.get("base_url") or "").strip()
        model = model or str(src.get("model") or "").strip()
        if not key:
            key = str(src.get("api_key") or "").strip()
            if not key and src.get("api_key_env"):
                key = os.environ.get(str(src["api_key_env"]).strip(), "").strip()
        if not provs and isinstance(src.get("free_providers"), list):
            provs = tuple(str(p).strip() for p in src["free_providers"] if str(p).strip())
    return base, model, key, provs


def resolve_aux(task=None, base=None, model=None, api_key=None, providers=None):
    """Resolve (base_url, model, api_key, free_providers) from explicit args -> env -> config.toml [aux_models]."""
    b = (base if base is not None else (BASE or os.environ.get("BOTHOUSE_AUX_BASE_URL", ""))).strip()
    m = (model if model is not None else (MODEL or os.environ.get("BOTHOUSE_AUX_MODEL", ""))).strip()
    k = (api_key if api_key is not None else (API_KEY or os.environ.get("BOTHOUSE_AUX_API_KEY", ""))).strip()
    if providers is not None:
        p = tuple(str(x).strip() for x in providers if str(x).strip())
    else:
        p = FREE_PROVIDERS or tuple(
            x.strip() for x in os.environ.get("BOTHOUSE_AUX_FREE_PROVIDERS", "").split(",") if x.strip()
        )
    if not b or not m or not k or not p:
        tb, tm, tk, tp = _toml_aux(task)
        b = b or tb
        m = m or tm
        k = k or tk
        p = p or tp
    return b, m, k, p


def http_send(messages, base=None, model=None, json_mode=True, timeout=TIMEOUT, headers=None, extra=None,
              net_tries=NET_TRIES, meta=None, api_key=None, task=None):
    """OpenAI 兼容 /chat/completions，返回回答原文。429、5xx、超时、断连退避重试（网络错不算格式错）。
    未显式配置 base/model（参数、BOTHOUSE_AUX_* 或 config.toml [aux_models]）时立即抛错，不静默连本机代理或第三方。"""
    import urllib.error
    import urllib.request
    base, model, key, _ = resolve_aux(task=task, base=base, model=model, api_key=api_key)
    if not base or not model:
        raise ValueError("auxiliary model endpoint not configured; set [aux_models] or BOTHOUSE_AUX_BASE_URL/BOTHOUSE_AUX_MODEL")
    hdrs = {"Content-Type": "application/json", **(headers or {})}
    if key and not any(k.lower() == "authorization" for k in hdrs):
        hdrs["Authorization"] = f"Bearer {key}"
    body = {"model": model, "messages": messages, **(extra or {})}
    if json_mode:
        body["response_format"] = {"type": "json_object"}
    local = re.match(r"https?://(127\.0\.0\.1|localhost)[:/]", base)
    opener = urllib.request.build_opener(*([urllib.request.ProxyHandler({})] if local else []))
    err = None
    for n in range(net_tries):
        req = urllib.request.Request(base.rstrip("/") + "/chat/completions", data=json.dumps(body).encode(),
                                     headers=hdrs)
        try:
            with opener.open(req, timeout=timeout) as r:
                if meta is not None:
                    meta["provider"] = r.headers.get("X-Magpie-Provider", "")
                return json.load(r)["choices"][0]["message"].get("content") or ""
        except urllib.error.HTTPError as e:
            err = e
            if e.code == 400 and "response_format" in body:
                body.pop("response_format"); continue
            if e.code not in (429, 500, 502, 503, 504):
                raise
        except (TimeoutError, OSError, KeyError, ValueError) as e:
            err = e
        if n < net_tries - 1:
            time.sleep(2 ** (n + 1))
    raise err


# Optional comma-separated provider prefixes for round-robin free pool routing (empty by default).
FREE_PROVIDERS = tuple(p.strip() for p in os.environ.get("BOTHOUSE_AUX_FREE_PROVIDERS", "").split(",") if p.strip())


def free_send(model=None, providers=None, log_path=None, task=None, **http):
    """返回 send(messages)->原文，只在显式配置的 providers 里依次试（429/5xx/断连换下一个 provider，全不通抛最后一个错）。
    log_path：每次调用追加一行 JSON {t, provider, ok, status/err, ms}。"""
    import urllib.error
    state = {"i": 0}

    def send(messages):
        base_opt, mdl, key_opt, provs = resolve_aux(
            task=task, base=http.get("base"), model=model, api_key=http.get("api_key"), providers=providers
        )
        if not base_opt or not provs or not mdl:
            raise ValueError("free_send requires configured endpoint, providers and model ([aux_models] or BOTHOUSE_AUX_*)")
        call_http = {**http, "base": base_opt, "api_key": key_opt}
        last = None
        for k in range(len(provs)):
            prov = provs[(state["i"] + k) % len(provs)]
            meta, t0 = {}, time.time()
            rec = {"t": time.strftime("%F %T"), "asked": prov}
            try:
                out = http_send(messages, model=f"{prov}/{mdl}", net_tries=1, meta=meta, **call_http)
                rec.update(provider=meta.get("provider", prov), ok=True, empty=not out.strip(), ms=int((time.time() - t0) * 1000))
                state["i"] = (state["i"] + k) % len(provs)
                return out
            except (urllib.error.HTTPError, TimeoutError, OSError, KeyError, ValueError) as e:
                last = e
                rec.update(ok=False, status=getattr(e, "code", None), err=repr(e)[:200], ms=int((time.time() - t0) * 1000))
                if isinstance(e, urllib.error.HTTPError) and e.code not in (429, 500, 502, 503, 504):
                    raise
            finally:
                if log_path:
                    with open(log_path, "a") as f:
                        f.write(json.dumps(rec, ensure_ascii=False) + "\n")
        raise last
    return send


# ---- 问到合格为止 ----
def ask(prompt, *, label="", parse=None, check=None, send=None, system=SYSTEM, tries=TRIES, limit=LIMIT, log=None, **http):
    """prompt：一段文字，或 OpenAI 格式的 messages 列表。返回 parse 后的结果（默认 loads：一个 JSON 对象）。
    parse(text)：解不了抛 ValueError（消息就是告诉模型的「哪里不对」）。check(obj)：返回非空字符串 = 不合格，原因同样告诉模型。
    send(messages) -> 原文：自定路由（默认 http_send，**http 传给它：base/model/json_mode/timeout/headers/extra）。
    每次不合格：把那次回答作为 assistant、原因作为 user 接在后面重问（instructor 的 reask）。
    tries 次都不合格抛 Failed(label, errors, raw)。log(str) 给了就把每次不合格写进去。"""
    parse = parse or loads
    send = send or (lambda m: http_send(m, **http))
    if isinstance(prompt, str):
        messages = ([{"role": "system", "content": system}] if system else []) + [{"role": "user", "content": prompt}]
    else:
        messages = [dict(m) for m in prompt]
    for m in messages:
        if m.get("role") == "user" and isinstance(m.get("content"), str):
            m["content"] = clip(m["content"], limit)
    errors, raw = [], ""
    for n in range(tries):
        raw = send(messages)
        try:
            if not (raw or "").strip():
                raise ValueError("空回复")
            obj = parse(raw)
            bad = check(obj) if check else ""
            if not bad:
                return obj
            raise ValueError(bad)
        except ValueError as e:
            errors.append(str(e))
            if log:
                log(f"{label or '?'} 第 {n + 1} 次不合格：{e}")
            messages = messages + [{"role": "assistant", "content": clip(raw or "", limit)},
                                   {"role": "user", "content": f"你上一次的回答不能用：{e}\n只改这个问题，重新输出完整的结果，"
                                                               "不要解释、不要代码块。"}]
    raise Failed(label, errors, raw)


# ---- 提交前检查 ----
# 新加的行里出现这些 = 自己手写了调模型的代码。只看本次新加的行：老文件不动不拦。
HANDROLL = re.compile(r"/chat/completions|\[[\"']choices[\"']\]\s*\[0\]|\.chat\.completions\.create\(|"
                      r"\.messages\.create\(|response_format")


def guard(repo="."):
    """git pre-commit：暂存的 .py 里新加了手写调模型的行、且文件没用本模块 → 列出来、返回 1。"""
    import subprocess
    run = lambda *a: subprocess.run(["git", "-C", repo, "-c", "core.quotepath=off", *a], capture_output=True,
                                    text=True).stdout
    hits = []
    for path in run("diff", "--cached", "--name-only", "--diff-filter=AM", "-z").split("\0"):
        if not path.endswith(".py") or os.path.basename(path).startswith("test_"):
            continue
        if "llmjson" in run("show", f":{path}"):
            continue
        line = 0
        for ln in run("diff", "--cached", "-U0", "--", path).splitlines():
            m = re.match(r"@@ -\S+ \+(\d+)", ln)
            if m:
                line = int(m.group(1)); continue
            if ln.startswith("+") and not ln.startswith("+++"):
                if HANDROLL.search(ln):
                    hits.append(f"  {path}:{line}: {ln[1:].strip()}")
                line += 1
    if not hits:
        return 0
    sys.stderr.write("pre-commit: 这些新加的行自己手写了调模型的代码（#2288：手写的几百份都缺「只回 JSON、坏了告诉它哪里坏、"
                     "截短、三次报题号」）：\n" + "\n".join(hits) + "\n改用共用模块：\n"
                     "  import os, sys; sys.path.insert(0, os.path.expanduser('~/wiki/bin')); import llmjson\n"
                     "  obj = llmjson.ask(prompt, label='哪一题')   # 说明见 ~/wiki/bin/llmjson.py 开头\n")
    return 1


if __name__ == "__main__":
    if sys.argv[1:2] == ["--guard"]:
        sys.exit(guard(sys.argv[2] if len(sys.argv) > 2 else "."))
    print(__doc__)
