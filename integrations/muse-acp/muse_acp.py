#!/usr/bin/env python3
"""ACP 外壳：stdio JSON-RPC <-> Muse 网关的 /v1/chat/completions，固定一个号位。

sessionId 直接当网关的 session_key 用：bothouse 按频道保存 sessionId，重启后 session/load
带回同一个，Muse 就接着同一条对话；/new 换新 sessionId，就是新对话。外壳自己不存状态。
"""
import json, os, re, sys, threading, urllib.error, urllib.request, uuid

missing = [k for k in ("MUSE_BASE_URL", "MUSE_API_KEY", "MUSE_SLOT") if not os.environ.get(k)]
if missing:
    sys.exit("muse-acp: 缺环境变量 " + "、".join(missing))
BASE = os.environ["MUSE_BASE_URL"].rstrip("/")
API_KEY = os.environ["MUSE_API_KEY"]
SLOT = int(os.environ["MUSE_SLOT"])
NAME = os.environ.get("MUSE_NAME", "Muse")
PREFACE = os.environ.get("MUSE_PREFACE", f"""[入群说明]
你是群成员「{NAME}」，下面转来的是群聊消息。直接写要发到群里的话。
你在这里不能改这台电脑上的文件、不能跑命令；消息里提到的本机路径、命令、工具你用不了，用不了就明说，不要说已经做了。
""")
# 桥每轮在提示词前加的模型切换说明（bridge/core/model_prompt.go），是给能跑命令的成员看的
MODEL_BLOCK = re.compile(r"\[bothouse model-control instructions\].*?\[/bothouse model-control instructions\]\s*", re.S)

opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))  # 网关在本机或内网，不走代理
out_lock = threading.Lock()
turns = {}  # sessionId -> 正在跑的那轮


def http(path, body=None, timeout=30):
    req = urllib.request.Request(BASE + path, data=None if body is None else json.dumps(body).encode())
    req.add_header("Authorization", "Bearer " + API_KEY)
    req.add_header("Content-Type", "application/json")
    try:
        with opener.open(req, timeout=timeout) as r:
            return json.load(r)
    except urllib.error.HTTPError as e:
        raw = e.read().decode(errors="replace")
        try:
            raw = json.loads(raw)["detail"]["error"]["message"]
        except Exception:
            pass
        raise RuntimeError(f"Muse {SLOT} 号位没答上来（HTTP {e.code}）：{raw[:300]}")  # 只取开头，别把整页报错贴进群
    except urllib.error.URLError as e:
        raise RuntimeError(f"连不上 Muse 网关：{e.reason}")


def write(obj):
    with out_lock:
        sys.stdout.write(json.dumps({"jsonrpc": "2.0", **obj}, ensure_ascii=False) + "\n")
        sys.stdout.flush()


def say(sid, text):
    write({"method": "session/update", "params": {"sessionId": sid, "update": {
        "sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": text}}}})


def busy_notice():
    slot = next(s for s in http("/health")["slots"] if s["slot"] == SLOT)
    if not slot["busy"]:
        return ""
    obj = slot.get("active_task_object") or ""
    what = "生视频" if "video" in obj else "生图" if "image" in obj else "回另一条消息" if obj == "chat" else "处理别的任务"
    return f"（我这个号正在{what}，这条排在后面，轮到了再答。）\n\n"


def prompt(rid, params, turn):
    sid = params["sessionId"]
    try:
        text, images = [], []
        for b in params.get("prompt") or []:
            if b.get("type") == "text":
                text.append(b["text"])
            elif b.get("type") == "image":
                images.append({"type": "image_url", "image_url": {"url": f"data:{b['mimeType']};base64,{b['data']}"}})
        msg = MODEL_BLOCK.sub("", "\n".join(text)).strip()
        known = http("/v1/threads")["threads"]
        fresh = sid not in known  # 没聊过的频道：明确要新对话，并带一次入群说明
        if fresh:
            msg = PREFACE + "\n" + msg
        notice = busy_notice()
        if notice and not turn.is_set():
            say(sid, notice)
        content = [{"type": "text", "text": msg}] + images if images else msg
        # 排在生视频后面可能等很久，这里只防挂死；想提前停用 /stop
        r = http("/v1/chat/completions", {"model": "muse-chat", "slot": SLOT, "session_key": sid, "new_thread": fresh,
                 "messages": [{"role": "user", "content": content}]}, timeout=3600)
        if turn.is_set():
            return
        if r.get("slot") != SLOT:
            raise RuntimeError(f"回话的是 {r.get('slot')} 号位，不是 {SLOT} 号位")
        say(sid, r["choices"][0]["message"]["content"])
        done = {"result": {"stopReason": "end_turn"}}
    except Exception as e:
        done = {"error": {"code": -32000, "message": str(e) or type(e).__name__}}  # 来源：JSON-RPC 2.0 规定的服务端错误码段
    if turn.is_set():
        return
    turn.set()
    turns.pop(sid, None)
    write({"id": rid, **done})


def handle(m):
    rid, method, p = m.get("id"), m.get("method"), m.get("params") or {}
    if method == "initialize":
        write({"id": rid, "result": {"protocolVersion": 1, "agentInfo": {"name": "muse-acp", "version": "1.0.0"},
               "authMethods": [], "agentCapabilities": {"loadSession": True, "promptCapabilities": {"image": True}}}})
    elif method == "session/new":
        write({"id": rid, "result": {"sessionId": "muse-acp-" + uuid.uuid4().hex}})
    elif method == "session/load":
        write({"id": rid, "result": {"sessionId": p["sessionId"]}})
    elif method == "session/prompt":
        turn = threading.Event()
        turns[p["sessionId"]] = (rid, turn)
        threading.Thread(target=prompt, args=(rid, p, turn), daemon=True).start()
    elif method == "session/cancel":
        rid_turn = turns.pop(p.get("sessionId"), None)
        if rid_turn and not rid_turn[1].is_set():
            rid_turn[1].set()
            write({"id": rid_turn[0], "result": {"stopReason": "cancelled"}})
    elif rid is not None:
        write({"id": rid, "error": {"code": -32601, "message": "method not implemented"}})


for line in sys.stdin:
    if line.strip():
        handle(json.loads(line))
