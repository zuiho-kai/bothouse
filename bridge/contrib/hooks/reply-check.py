#!/usr/bin/env python3
"""回复出口对账（#2259）：回复发出前，把这条回复和本会话里实际的工具记录（读过的文件、跑过的命令和输出、抓过的网页）
一起交给一个判定模型，逐句看事实性的话有没有证据；没证据的句子退回去查或删。「查没查」由程序对账，不靠写回复的模型自报。

起因：12-02 橘凭印象写「会话不按时清空、没有系统层硬限制」，两条都错；用户「你到底有没有看过我们之前看什么东西」
「不是通用化方案……你这个只是打补丁」。以前的出处检查（house-checks.py cite_*）靠关键词和自标「没核」放行，只装在一个角色。
用户 12-02「做，都行，用户可选自己配，默认关闭，进入统一控制页，然后我们用ds」。

开关和模型（config.toml，钩子每次现读，改了不用重启）：
  [reply_check]
  enabled = false          # 管理页「功能开关」/ bothouse features 里的「回复出口对账」
  model = ""               # 判定模型；空 = 用本角色的 workspace_ds_provider/workspace_ds_model，再没有就用 DeepSeek 官方
  base_url = ""            # OpenAI 兼容接口（…/v1/chat/completions）
  api_key = ""             # 空 = 环境变量 DEEPSEEK_API_KEY
读配置：Python 3.11+ 用标准库 tomllib，3.9/3.10 用随钩子装的 third_party/tomli（#2263：以前只 import tomllib，
老解释器上失败被吞成空配置，开关开着也静默不判）。
挂在哪：run.py 在 Stop（choice-ask-guard，Codex 是 codemap-fill）和 SubagentStop（codemap-fill）时先跑本检查，
不用改各角色的设置文件；某个角色不要就 run.py --role <角色目录> off reply-check。
新检查照 gate_trials 先只记录：这时在后台判，回复不等它，判出的没证据句子记进 gate-trials.tsv；回放量过误拦、
准拦以后才同步判、真退回（那时每条回复要多等判定的秒数，Stop 超时要够）。
判定模型调不通、超时、没配好：放行，往 stderr 和日志各写一行，不卡回复。
每次判定记一行 <数据目录>/logs/reply-check.tsv：时间、会话、事件、模型、秒数、结果、没证据句数、错误。
命令行：reply-check.py --transcript <会话 jsonl> [--cwd <角色目录>]  → 不看开关，同步判，打印判定 JSON。
"""
import json
import os
import sys
import time
import urllib.request

CHECK = "reply-check"
HERE = os.path.dirname(os.path.abspath(__file__))
# Stop 钩子总超时 30 秒（SPEC：agent_hooks.go choice-ask-guard），本检查之后 choice-ask-guard 的 intent_judge 最多占 20 秒
# （沿用已有配置：intent_judge.py TIMEOUT），剩下的 10 秒给本检查
TIMEOUT = 10
# 不写成 def ask(..., timeout=TIMEOUT)：默认参数在函数定义时求值，测量脚本改模块里的 TIMEOUT 不会生效
# （#2261 的 measure.py 设了 TIMEOUT=120 仍按 10 秒超时，白测了两条）。ask/judge 收到 None 时才现取 TIMEOUT。
# 只记录阶段在后台判，不拖回复：实测 12-02 回放 4 万字材料最长 38.6 秒（notes/runs/2259），取约 3 倍
OBSERVE_TIMEOUT = 120
# 证据总字数上限 = 判定模型的输入上限（SPEC：magpie /v1/models 里 deepseek-v4.1-flash max_input_tokens 1048576；中文一字约一 token）
EVIDENCE_CAP = 1048576
DEEPSEEK = ("https://api.deepseek.com/v1", "deepseek-chat")  # SPEC：DeepSeek 官方 OpenAI 兼容接口和模型名

SYSTEM = """你是回复出口的对账员。助手要把一条回复发给用户。你手里有这条回复，和助手在这个会话里实际做过的事：用户的消息（含系统附上的上下文块）、调用过的工具、工具返回的内容。
你的任务：找出回复里「讲事实」却在这些材料里找不到依据的句子。

算「讲事实」：说某个文件/代码/配置/系统现在是什么样、某事发生过没有、某数字是多少、某人说过什么、某功能有没有、某命令跑出什么结果、外部世界的事实（版本、价格、日期、新闻）。
特别留意「我们没有 X」「X 不存在」「从没做过 X」「X 不会发生」这类否定句和对比结论（「差在…」「比…少」）：要算有依据，材料里得有人真去查过 X 并且查的结果是没有；只是材料里没提到 X，不算依据，要列。
不算（不要列）：观点、建议、方案、打算（「我会」「下一步」）、问用户的问题、闲聊、情绪、常识、对用户原话的复述、明写了「没核」「不确定」「猜」的句子、只描述助手本轮自己做了什么且工具记录里看得到的。
「常驻说明」是助手每轮都带着的角色说明，里面写的也算材料。材料里标了「[图片]」的地方助手看过一张图，图里内容你看不到：说那张图内容的句子不要列。
有依据：材料里有直接支持这句话的原文或输出（意思一致即可，不要求逐字）。材料没提到、或只提到一部分而句子说得更多，都算没依据。和材料矛盾的，更要列。
拿不准就不列。

只输出一个 JSON 对象，不要别的字：
{"unsupported":[{"sentence":"回复里的原句","missing":"缺什么证据或和哪条材料矛盾，一句话"}]}
没有就输出 {"unsupported":[]}"""


def data_dir():
    return os.environ.get("CC_DATA_DIR") or os.environ.get("BOTHOUSE_DATA_DIR") or os.path.dirname(HERE)


def toml_reader():
    """读 TOML 的模块：3.11+ 用标准库 tomllib，3.9/3.10 用随钩子装的 third_party/tomli（纯 Python，MIT）。
    python3 -I 不把脚本目录放进 sys.path，所以按路径加载这个包，不靠 import 找。"""
    try:
        import tomllib
        return tomllib
    except ImportError:
        pass
    import importlib.util
    pkg = os.path.join(HERE, "third_party", "tomli")
    spec = importlib.util.spec_from_file_location(
        "reply_check_tomli", os.path.join(pkg, "__init__.py"), submodule_search_locations=[pkg])
    mod = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = mod
    spec.loader.exec_module(mod)
    return mod


def load_config():
    path = os.environ.get("CC_CONFIG_PATH") or os.path.join(data_dir(), "config.toml")
    try:
        with open(path, "rb") as f:
            return toml_reader().load(f)
    except FileNotFoundError:
        return {}  # 没有配置 = 全默认（开关关）
    except Exception as e:
        # #2263：这里以前把「没装 tomllib」也吞成空配置，开关开着却静默不判。读不了就说出来，别装成关着。
        sys.stderr.write(f"reply-check: 读不了配置 {path}（{e!r}），按关处理\n")
        log("", "config", "", 0.0, "error", 0, repr(e))
        return {}


def settings(cfg):
    """(enabled, base_url, api_key, model)。模型没配时用已配好的 DS 工作区供应商（workspace_ds_provider，先本角色、再同一份
    配置里别的角色；我们这台就是 DeepSeek），都没有再用官方 DeepSeek。"""
    rc = cfg.get("reply_check") or {}
    on = rc.get("enabled") is True
    base, key, model = rc.get("base_url") or "", rc.get("api_key") or "", rc.get("model") or ""
    projects = sorted(cfg.get("projects") or [], key=lambda p: p.get("name") != os.environ.get("CC_PROJECT"))
    for proj in projects if not model else []:
        want = proj.get("workspace_ds_provider")
        prov = next((p for p in (proj.get("agent") or {}).get("providers") or [] if want and p.get("name") == want), None)
        if prov:
            base, key = base or prov.get("base_url") or "", key or prov.get("api_key") or ""
            model = proj.get("workspace_ds_model") or prov.get("model") or ""
            break
    if not model:
        base, model = base or DEEPSEEK[0], DEEPSEEK[1]
    return on, base, key or os.environ.get("DEEPSEEK_API_KEY", ""), model


def enabled():
    return settings(load_config())[0]


def text_of(content):
    if isinstance(content, str):
        return content
    out = []
    for c in content or []:
        if not isinstance(c, dict):
            continue
        if c.get("type") == "text":
            out.append(c.get("text") or "")
        elif c.get("type") == "tool_result":
            out.append(text_of(c.get("content")))
        elif c.get("type") == "image":
            out.append("[图片]")
    return "\n".join(out)


def turns(path):
    """会话记录 → 每轮一个列表：[(种类, 文字)]，种类 user / tool / result / reply。用户真说话的那条开新一轮。"""
    out = []
    try:
        f = open(path, encoding="utf-8", errors="replace")
    except OSError:
        return out
    with f:
        for line in f:
            try:
                d = json.loads(line)
            except ValueError:
                continue
            if not isinstance(d, dict) or d.get("type") not in ("user", "assistant"):
                continue
            content = (d.get("message") or {}).get("content")
            if d["type"] == "user":
                blocks = content if isinstance(content, list) else [{"type": "text", "text": content or ""}]
                results = [b for b in blocks if isinstance(b, dict) and b.get("type") == "tool_result"]
                if results:
                    if out:
                        out[-1] += [("result", text_of([b])) for b in results]
                    continue
                out.append([("user", text_of(content))])
                continue
            if not out:
                out.append([])
            for b in content if isinstance(content, list) else [{"type": "text", "text": content or ""}]:
                if not isinstance(b, dict):
                    continue
                if b.get("type") == "tool_use":
                    out[-1].append(("tool", f"{b.get('name')} {json.dumps(b.get('input') or {}, ensure_ascii=False)}"))
                elif b.get("type") == "text" and (b.get("text") or "").strip():
                    out[-1].append(("reply", b["text"]))
    return out


def standing(cwd):
    """角色目录里各家 CLI 每轮自带的说明文件（Claude Code、Codex、Gemini 的约定文件名）。"""
    out = []
    for name in ("CLAUDE.md", "AGENTS.md", "GEMINI.md"):
        try:
            with open(os.path.join(cwd, name), encoding="utf-8") as f:
                out.append(f"### {name}\n{f.read()}")
        except OSError:
            continue
    return "\n".join(out)


def reply_and_evidence(path, cwd=""):
    """(这条回复, 证据文字)。回复 = 本轮最后一次工具调用之后的助手文字；证据 = 角色说明 + 本轮全部，早几轮从新到旧补到上限。"""
    ts = turns(path)
    if not ts:
        return "", ""
    cur = ts[-1]
    last_tool = max((i for i, (k, _) in enumerate(cur) if k in ("tool", "result")), default=-1)
    reply = "\n".join(t for k, t in cur[last_tool + 1:] if k == "reply").strip()
    label = {"user": "用户消息", "tool": "工具调用", "result": "工具返回"}

    def render(items):
        return "\n".join(f"[{label[k]}] {t}" for k, t in items if k != "reply")

    parts = ["## 本轮\n" + render(cur[:last_tool + 1] if last_tool >= 0 else cur[:1])]
    used = len(parts[0])
    for back, t in enumerate(reversed(ts[:-1]), 1):
        block = f"## 往前第 {back} 轮\n" + render(t)
        if used + len(block) > EVIDENCE_CAP:
            break
        parts.insert(0, block)
        used += len(block)
    head = standing(cwd) if cwd else ""
    return reply, ("## 常驻说明\n" + head + "\n\n" if head else "") + "\n\n".join(parts)


def ask(base, key, model, reply, evidence, timeout=None):
    timeout = TIMEOUT if timeout is None else timeout
    url = base.rstrip("/")
    url = url + "/chat/completions" if url.endswith("/v1") else url + "/v1/chat/completions"
    body = json.dumps({"model": model, "temperature": 0,
                       "messages": [{"role": "system", "content": SYSTEM},
                                    {"role": "user", "content": f"# 材料\n{evidence}\n\n# 要发出的回复\n{reply}"}]},
                      ensure_ascii=False).encode()
    req = urllib.request.Request(url, body, {"Content-Type": "application/json", "Authorization": f"Bearer {key}"})
    with urllib.request.urlopen(req, timeout=timeout) as r:
        d = json.loads(r.read())
    text = ((d.get("choices") or [{}])[0].get("message") or {}).get("content") or ""
    s, e = text.find("{"), text.rfind("}")
    got = json.loads(text[s:e + 1])
    return [u for u in got.get("unsupported") or [] if isinstance(u, dict) and u.get("sentence")]


def log(session, event, model, secs, verdict, n, err=""):
    path = os.path.join(data_dir(), "logs", "reply-check.tsv")
    clean = lambda s: " ".join(str(s or "").split())
    try:
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "a", encoding="utf-8") as f:
            f.write("\t".join([time.strftime("%Y-%m-%dT%H:%M:%S%z"), clean(session), event, model,
                               f"{secs:.1f}", verdict, str(n), clean(err)]) + "\n")
    except OSError:
        pass


def gate_trials():
    import importlib.util
    spec = importlib.util.spec_from_file_location("gate_trials", os.path.join(HERE, "gate_trials.py"))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def judge(transcript, cwd="", session="", event="Stop", timeout=None):
    """返回钩子输出的 dict（拦时 decision=block），放行返回 None。不看开关，调用方看。"""
    timeout = TIMEOUT if timeout is None else timeout
    _, base, key, model = settings(load_config())
    reply, evidence = reply_and_evidence(transcript, cwd)
    if not reply:
        return None
    t0 = time.time()
    try:
        bad = ask(base, key, model, reply, evidence, timeout)
    except Exception as e:  # 调不通、超时、欠费、回的不是 JSON：放行并出声
        log(session, event, model, time.time() - t0, "error", 0, repr(e))
        sys.stderr.write(f"reply-check: 判定模型 {model} 没用上（{e!r}），这条回复没对账就放行了\n")
        return None
    log(session, event, model, time.time() - t0, "block" if bad else "pass", len(bad))
    if not bad:
        return None
    lines = "\n".join(f"- 「{u['sentence']}」：{u.get('missing') or ''}" for u in bad)
    return {"decision": "block", "bothouse_check": CHECK, "unsupported": bad, "draft": reply,
            "reason": "回复出口对账：下面这些句子在本会话读过的文件、跑过的命令、抓过的网页里找不到证据：\n" + lines +
                      "\n先去查（读原文、跑命令）再说；查不了就删掉，或照实写「没核」。"}


def observe(transcript, cwd, session, event):
    """只记录阶段（gate_trials 还没准拦）：在后台判，判出没证据的句子记进 gate-trials.tsv，回复不等它。"""
    try:
        out = judge(transcript, cwd, session, event, OBSERVE_TIMEOUT)
        if out:
            gate_trials().log(CHECK, "observe", session, out["reason"], out["draft"])
    finally:
        os.unlink(transcript)


def main():
    if "--transcript" in sys.argv:  # 命令行回放：不看开关，同步判
        path = sys.argv[sys.argv.index("--transcript") + 1]
        cwd = sys.argv[sys.argv.index("--cwd") + 1] if "--cwd" in sys.argv else ""
        t0 = time.time()
        out = judge(path, cwd, session="cli", event="cli", timeout=OBSERVE_TIMEOUT)
        print(json.dumps({"secs": time.time() - t0, "result": out}, ensure_ascii=False, indent=1))
        return
    if sys.argv[1:2] == ["--observe"]:
        return observe(*sys.argv[2:6])
    try:
        payload = json.loads(sys.stdin.read() or "{}")
    except ValueError:
        payload = {}
    event = payload.get("hook_event_name") or "Stop"
    if payload.get("stop_hook_active") or not enabled():
        return  # 开关关着；或这一轮已经退回过一次，不再拦（防来回）
    path = payload.get("agent_transcript_path") if event == "SubagentStop" else payload.get("transcript_path")
    cwd, session = payload.get("cwd") or "", payload.get("session_id") or ""
    if not path or not os.path.isfile(path):
        return
    if gate_trials().may_block(CHECK):
        out = judge(path, cwd, session, event)
        if out:
            sys.stdout.write(json.dumps(out, ensure_ascii=False))
        return
    # 会话记录可能是 run.py 转出来的临时文件，钩子一退就删：先拷一份给后台进程
    import shutil
    import subprocess
    import tempfile
    fd, copy = tempfile.mkstemp(prefix="reply-check-", suffix=".jsonl")
    os.close(fd)
    shutil.copyfile(path, copy)
    subprocess.Popen([sys.executable, "-I", os.path.abspath(__file__), "--observe", copy, cwd, session, event],
                     stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                     start_new_session=True, env=os.environ.copy())


if __name__ == "__main__":
    main()
