"""BotHouse team on openJiuwen swarm + harness (JiuwenSwarm app only).

An ACP agent (stdio JSON-RPC) that the BotHouse bridge starts as a Claude Code / Codex role's agent
(`[projects.agent] type = "acp"`, cmd = this script). Each message the channel sends the role
becomes one round of a persistent jiuwen swarm team (lifecycle="persistent", one team per role and channel,
never an expert-group template):

- task split, dispatch and teammate messages run on the swarm (build_team / spawn_teammate /
  create_task / claim_task / send_message, stored in the team's sqlite);
- the lead and the teammates are driven by the jiuwen harness (LeaderSpec / ExternalCliAgentSpec
  with cli_agent="claude" or "codex").

What the swarm does is put back into the channel the BotHouse way: each teammate speaks in the
channel under its own name and avatar (its messages to others and its hand-back, posted through the
bridge's send API as that role, which does not wake it), dispatches and completions become task
board cards in the bridge's own board.jsonl, and the lead's answers are the reply.

Env:
  JW_TEAM_HOME   where the swarm keeps its sqlite, checkpoints and workspaces
  JW_CONFIG      the app's config.toml: the roles, their CLIs and personas
  CC_PROJECT / CC_SESSION_KEY  which role, in which channel (set by the bridge)
  BOARD_DIR      the BotHouse team dir holding board.jsonl (default $BOTHOUSE_DATA_DIR/team)
"""
import asyncio
import base64
import hashlib
import http.client
import json
import os
import re
import shutil
import socket
import sys
import time
import tomllib
import traceback

SESSION_KEY = os.environ.get("CC_SESSION_KEY", "")
PROJECT = os.environ.get("CC_PROJECT", "")


def short_hash(s):
    # 10 hex chars: same length as the swarm team ids in the v6/v8 runs (沿用已有做法)
    return hashlib.sha1(s.encode()).hexdigest()[:10]


# One team, one home: each role in each channel has its own process, so they never share a sqlite.
TEAM_ID = short_hash(f"{PROJECT}|{SESSION_KEY}")
HOME = os.path.join(os.environ.get("JW_TEAM_HOME") or os.path.join(os.getcwd(), ".jiuwen-team"), TEAM_ID)
os.makedirs(HOME, exist_ok=True)
os.environ.setdefault("OPENJIUWEN_HOME", HOME)
LOGF = open(os.path.join(HOME, "sidecar.log"), "a", buffering=1)


def log(*a):
    LOGF.write(time.strftime("%H:%M:%S ") + " ".join(str(x) for x in a) + "\n")


# jiuwen logs to stdout by default; stdout is our JSON-RPC channel, so keep a private copy of it
# and point fd 1 at the log before jiuwen is imported.
_rpc_out = os.fdopen(os.dup(1), "w", buffering=1)
os.dup2(LOGF.fileno(), 1)
sys.stdout = LOGF

from openjiuwen.core.session.checkpointer.checkpointer import CheckpointerFactory, CheckpointerConfig  # noqa: E402
from openjiuwen.core.runner.runner import Runner  # noqa: E402
from openjiuwen.agent_teams.schema.blueprint import TeamAgentSpec, LeaderSpec, StorageSpec  # noqa: E402
from openjiuwen.agent_teams.schema.team import ExternalCliAgentSpec, ExternalCliMemberSpec  # noqa: E402
from openjiuwen.harness.schema.deep_agent_spec import DeepAgentSpec  # noqa: E402
from openjiuwen.agent_teams.experts.catalog import PackageLocation  # noqa: E402
from openjiuwen.agent_teams.runtime.manager import TeamRuntimeManager  # noqa: E402
from pathlib import Path  # noqa: E402

AGENT_CLI = {"claudecode": "claude", "codex": "codex"}
PERSONA_FILE = {"claude": "CLAUDE.md", "codex": "AGENTS.md"}
CLIS = {c: shutil.which(c) or os.path.expanduser(f"~/.local/bin/{c}") for c in PERSONA_FILE}


def persona_tags(persona):
    """A role's tags when the app sets none (env JW_TAGS): the jobs its persona's first line names,
    e.g. 「你是彩虹猫，查资料、核对结果，说话活泼。」 -> 查资料, 核对结果."""
    first = next((l.strip() for l in persona.splitlines() if l.strip() and not l.startswith(("<!--", "#"))), "")
    parts = re.split(r"[，,。；;]", first)[1:]
    tags = []
    for part in parts:
        part = re.sub(r"^(主力|负责|擅长|专门|主要)", "", part.strip())
        if part and not part.startswith(("说话", "语气", "性格")):
            tags += [t for t in re.split(r"[、/]", part) if t]
    return tags[:4]


def load_roles():
    """The BotHouse roles the harness can drive, read from the app's config: (this role, the others)."""
    with open(os.environ["JW_CONFIG"], "rb") as f:
        projects = tomllib.load(f).get("projects") or []
    me, others = None, []
    for p in projects:
        agent = p.get("agent") or {}
        opts = agent.get("options") or {}
        env = opts.get("env") or {}
        cli = AGENT_CLI.get(env.get("JW_ORIGINAL_AGENT") or agent.get("type"))
        if not cli:
            continue
        if env.get("JW_CLI"):
            CLIS[cli] = env["JW_CLI"]
        try:
            with open(os.path.join(opts.get("work_dir", ""), PERSONA_FILE[cli]), encoding="utf-8") as f:
                persona = f.read().split("<!-- conest:hooks -->")[0].strip()
        except OSError:
            persona = ""
        display = p.get("team_name") or p["name"]
        tags = [t.strip() for t in re.split(r"[,，、]", env.get("JW_TAGS", "")) if t.strip()] or persona_tags(persona)
        role = {"name": re.sub(r"[^a-z0-9-]", "-", p["name"].lower()).strip("-") or "member", "display": display,
                "project": p["name"], "tags": tags,
                "cli": cli, "desc": f"BotHouse 角色{display}", "persona": persona}
        if p["name"] == PROJECT:
            me = role
        else:
            others.append(role)
    return me, others


ME, ROSTER = load_roles()
if ME is None:
    sys.exit(f"jiuwen team: role {PROJECT!r} is not a Claude Code / Codex role in {os.environ['JW_CONFIG']}")
LEAD, LEAD_DISPLAY = ME["name"], ME["display"]
BOARD_DIR = os.environ.get("BOARD_DIR") or (
    os.path.join(os.environ["BOTHOUSE_DATA_DIR"], "team") if os.environ.get("BOTHOUSE_DATA_DIR") else "")
DISPLAY = {LEAD: LEAD_DISPLAY, **{m["name"]: m["display"] for m in ROSTER}}
PROJECT_OF = {m["name"]: m["project"] for m in ROSTER}


TEAM_NAME, TEAM_SESSION = f"bothouse_{TEAM_ID}", f"bothouse-{TEAM_ID}"


# ---------------------------------------------------------------- jiuwen tags: the roles as tagged experts
class RoleCatalog:
    """jiuwen's expert catalog (openjiuwen ExpertCatalog) over the BotHouse roles: each teammate is an
    agent_template package whose manifest carries its tags, so the leader finds the right teammate
    with jiuwen's own view_experts tag search (tags weigh double there) before it assigns the task."""

    def __init__(self, roles):
        self.root = Path(HOME) / "experts"
        self.locs = {}
        for m in roles:
            d = self.root / m["name"]
            d.mkdir(parents=True, exist_ok=True)
            manifest = {"package_type": "agent_template", "name": m["name"], "version": "1.0.0",
                        "display_name": m["display"], "category": "BotHouse 队友",
                        # view_experts' list shows the first line of the description, not the tags
                        "description": f"{m['desc']}；标签：{'、'.join(m['tags']) or '无'}",
                        "tags": m["tags"], "runtime": {"provider_name": {"claude": "claudecode"}.get(m["cli"], m["cli"])}}
            (d / "manifest.json").write_text(json.dumps(manifest, ensure_ascii=False, indent=1), encoding="utf-8")
            self.locs[m["name"]] = PackageLocation(name=m["name"], path=d, source="local")

    async def list_expert_packages(self):
        return list(self.locs.values())

    async def locate_expert(self, name):
        if name not in self.locs:
            raise ValueError(f"not a BotHouse teammate: {name}")
        return self.locs[name]

    async def list_group_packages(self):
        return []

    async def locate_group(self, name):
        raise ValueError("no expert groups in a BotHouse team")


TeamRuntimeManager.set_expert_catalog(RoleCatalog(ROSTER))


def leader_prompt():
    roster = "\n".join(f"- {m['name']}（{m['display']}）：标签 {'、'.join(m['tags']) or '无'}" for m in ROSTER)
    return (
        f"你是 BotHouse 常驻团队的{LEAD_DISPLAY}，团队给一群真人一起用。频道里的人把活交给你，你用团队工具拆活派活。"
        "闲聊和一句话能答的直接答，不建任务。派活只用团队工具，不用 ws-handoff、board、bothouse relay 这些命令。"
        "队友已经固定在队伍里（名单如下），不要另外 spawn 新成员，也不要用 spawn_expert。"
        "派活前先用 view_experts（action=list，query 写这件活要的本事，例如「核对」「写代码」）按九问标签找出该给谁，"
        "再用 create_task 把任务指派给找到的那位队友（assignee 用名单里的英文名），"
        "队友之间、你和队友之间用 send_message 传话。队友做完你自己打开产物验收，再用一两句中文向频道交回结果。"
        "不要向用户提问，信息不全就按最合理的做法做完并说明。\n"
        f"队友名单：\n{roster}\n\n你的人设：\n{ME['persona']}"
    )


def members():
    """The BotHouse roles are the team's fixed members, each driven by its CLI through the jiuwen harness."""
    return [ExternalCliMemberSpec(member_name=m["name"], display_name=m["display"], desc=m["desc"],
                                  prompt=f"你是 BotHouse 团队的{m['display']}。只做指派给你的任务，产物写在团队工作区，"
                                         "做完用 claim_task 标完成，按任务要求用 send_message 传话。\n\n"
                                         f"你的人设：\n{m['persona']}",
                                  external_cli=ExternalCliAgentSpec(cli_agent=m["cli"], cli_path=CLIS[m["cli"]]))
            for m in ROSTER]


def spec(team):
    clis = sorted({m["cli"] for m in ROSTER} | {"claude", "codex"})
    return TeamAgentSpec(
        team_name=team,
        lifecycle="persistent",
        spawn_mode="inprocess",
        agents={"leader": DeepAgentSpec()},
        external_cli_agents=[ExternalCliAgentSpec(cli_agent=c, cli_path=CLIS[c]) for c in clis],
        leader=LeaderSpec(member_name=LEAD, display_name=LEAD_DISPLAY, cli_agent=ME["cli"], prompt=leader_prompt()),
        predefined_members=members(),
        workspace={"enabled": True},
        storage=StorageSpec(type="sqlite", params={"connection_string": os.path.join(HOME, "team.db")}),
    )


# ---------------------------------------------------------------- BotHouse task board (board.jsonl)
class Board:
    """Mirror swarm tasks into the bridge's task board so the channel's cards follow the swarm."""

    def __init__(self):
        self.map_path = os.path.join(HOME, "board-map.json")
        try:
            self.ids = json.load(open(self.map_path))
        except Exception:
            self.ids = {}

    def _rows(self, name):
        p = os.path.join(BOARD_DIR, name)
        if not os.path.exists(p):
            return []
        return [json.loads(l) for l in open(p, encoding="utf-8") if l.strip()]

    def _write(self, name, rows):
        p = os.path.join(BOARD_DIR, name)
        tmp = p + ".tmp"
        with open(tmp, "w", encoding="utf-8") as f:
            for r in rows:
                f.write(json.dumps(r, ensure_ascii=False) + "\n")
        os.replace(tmp, p)

    def upsert(self, task_id, title=None, who=None, status=None, done=False):
        if not BOARD_DIR or not task_id:
            return
        os.makedirs(BOARD_DIR, exist_ok=True)
        rows = self._rows("board.jsonl")
        bid = self.ids.get(task_id)
        now = time.strftime("%m-%d %H:%M")
        if bid is None:
            used = [r.get("id", 0) for r in rows + self._rows("board-done.jsonl")]
            bid = max(used + [0]) + 1
            self.ids[task_id] = bid
            json.dump(self.ids, open(self.map_path, "w"))
            name = title or task_id
            # "at" is board.py's minute; at_ts is the second the card started, so 用时 is not rounded to a minute
            rows.append({"id": bid, "what": name, "short": name, "status": status or "在做",
                         "who": DISPLAY.get(who, who or ""), "where": "九问 swarm", "dispatcher": LEAD_DISPLAY, "at": now,
                         "at_ts": time.time(), "sk": SESSION_KEY, "swarm_task": task_id})
        row = next((r for r in rows if r.get("id") == bid), None)
        if row is None:
            return
        if who:
            row["who"] = DISPLAY.get(who, who)
        if status:
            row["status"] = status
        row["progress_at"] = time.time()  # "at" stays the start: the card counts 用时 from it
        if done:
            rows = [r for r in rows if r.get("id") != bid]
            row.update(status="已完成", done_at=now)  # board.py's own format
            self._write("board-done.jsonl", self._rows("board-done.jsonl") + [row])
        self._write("board.jsonl", rows)
        log("board", bid, task_id, row.get("status"), "done" if done else "")
        return row.get("what")


BOARD = Board()


# ---------------------------------------------------------------- teammates speak in the channel
def _api_sock():
    d = os.environ.get("CC_DATA_DIR") or os.environ.get("BOTHOUSE_DATA_DIR") or os.path.dirname(os.environ["JW_CONFIG"])
    return os.path.join(d, "run", "api.sock")


class _UnixHTTP(http.client.HTTPConnection):
    def __init__(self, path):
        super().__init__("localhost", timeout=30)
        self.path = path

    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(30)
        self.sock.connect(self.path)


def post_as(member, text, files=()):
    """Post text in this channel as the BotHouse role `member` (`bothouse send -p <role> -s <chat>`):
    the bridge sends it under that role's name and avatar and does not wake the role."""
    project = PROJECT_OF.get(member)
    if not project or not text.strip():
        return False
    body = {"project": project, "session_key": SESSION_KEY, "message": text}
    att = []
    for f in files:
        try:
            with open(f, "rb") as fh:
                att.append({"FileName": os.path.basename(f), "MimeType": "text/plain",
                            "Data": base64.b64encode(fh.read()).decode()})
        except OSError:
            pass
    if att:
        body["files"] = att
    try:
        c = _UnixHTTP(_api_sock())
        c.request("POST", "/send", json.dumps(body, ensure_ascii=False).encode(), {"Content-Type": "application/json"})
        r = c.getresponse()
        out = r.read().decode(errors="replace")
        log("post_as", member, r.status, out[:200])
        return r.status in (200, 202)
    except Exception as e:
        log("post_as failed", member, repr(e))
        return False


def tag_hits(result):
    """view_experts' text result -> 「彩虹猫（查资料、核对结果）」 per expert it lists."""
    hits, name = [], None
    for line in result.replace("\\n", "\n").splitlines():
        line = line.strip().lstrip("-* ")
        if line.startswith("display_name:"):
            name = line.split(":", 1)[1].strip()
        elif line.startswith("tags:") and name:
            hits.append(f"{name}（{line.split(':', 1)[1].strip().replace(', ', '、')}）")
            name = None
    if not hits:  # list output: the experts that matched, best first; show them with their tags
        found = [(result.find(m["name"]), m) for m in ROSTER if m["name"] in result]
        hits = [f"{m['display']}（{'、'.join(m['tags']) or '无标签'}）" for _, m in sorted(found, key=lambda x: x[0])]
    return hits


def plain_names(text):
    """「@彩虹猫」 in a teammate's words would wake that role's own bridge turn; the swarm already
    delivers the message, so the channel shows the name without the @."""
    for d in DISPLAY.values():
        if d:
            text = text.replace("@" + d, d)
    return text


# ---------------------------------------------------------------- ACP plumbing
def send(obj):
    _rpc_out.write(json.dumps(obj, ensure_ascii=False) + "\n")
    _rpc_out.flush()


def reply_error(mid, code, message):
    send({"jsonrpc": "2.0", "id": mid, "error": {"code": code, "message": message}})


# JSON-RPC 2.0 SPEC error codes: method not found / server error
METHOD_NOT_FOUND, SERVER_ERROR = -32601, -32000


def update(sid, upd):
    send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": upd}})


def say(sid, text):
    update(sid, {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": text}})


def tool(sid, tid, title, status="completed", kind="other"):
    update(sid, {"sessionUpdate": "tool_call", "toolCallId": tid, "title": title, "kind": kind, "status": status})


class Team:
    def __init__(self):
        self.sessions = {}  # acp session id -> cwd
        self.lock = asyncio.Lock()
        self.running = {}
        self.ck_ready = False

    async def ensure_ck(self):
        if self.ck_ready:
            return
        os.makedirs(os.path.join(HOME, "ckpt"), exist_ok=True)
        ck = await CheckpointerFactory.create(CheckpointerConfig(
            type="persistence", conf={"db_type": "sqlite", "db_path": os.path.join(HOME, "ckpt", "checkpoint")}))
        CheckpointerFactory.set_default_checkpointer(ck)
        self.ck_ready = True

    async def round(self, sid, text):
        """One channel message = one swarm round; returns when the team concludes the round
        (the persistent team pauses itself and the stream ends)."""
        await self.ensure_ck()
        team, session = TEAM_NAME, TEAM_SESSION
        finals = []
        names = {}
        said = {}  # teammate -> what it has said in this round (its hand-back uses the last of it)

        def who(ch):
            m = ch.get("source_member") or ""
            return DISPLAY.get(m, names.get(m, m))

        # The harness streams the lead's words as deltas. The closing "final" chunk carries only what the
        # deltas had not, so it may be missing, or repeat the whole text under another output_id.
        part = {"id": None, "text": ""}

        def flush():
            c = part["text"].strip()
            part.update(id=None, text="")
            if c and c != (finals[-1] if finals else None):
                finals.append(c)
                say(sid, "\n" + c + "\n")

        def hear(p):
            if p.get("output_id") != part["id"]:
                flush()
            part.update(id=p.get("output_id"), text=part["text"] + str(p.get("content") or ""))
            if p.get("operation") == "final":
                flush()

        async def consume():
            async for ch in Runner.run_agent_team_streaming(spec(team), {"query": text}, session=session):
                d = ch if isinstance(ch, dict) else (ch.model_dump() if hasattr(ch, "model_dump") else {})
                t, p = d.get("type"), d.get("payload") or {}
                if not isinstance(p, dict):
                    continue
                src = d.get("source_member")
                if src in (LEAD, None):
                    if t == "llm_output":
                        hear(p)
                        continue
                    flush()
                elif t == "llm_output":
                    said[src] = (said.get(src, "") + str(p.get("content") or ""))[-4000:]
                    continue
                if t == "message" and p.get("event_type") == "team.runtime_ready":
                    log("ready", p.get("activation_kind"), team, session)
                    tool(sid, f"ready-{time.time()}", f"九问 swarm 常驻队伍 {p.get('activation_kind')}（{team}）")
                elif t == "tool_call":
                    name = (p.get("name") or "").split("__")[-1]
                    try:
                        args = json.loads(p.get("arguments") or "{}")
                    except Exception:
                        args = {}
                    tid = p.get("tool_call_id") or str(time.time())
                    if name == "view_experts":
                        q = args.get("query") or args.get("name") or ""
                        tool(sid, tid, f"{who(d)} 按九问标签找队友「{q}」" if q else f"{who(d)} 看九问队友标签")
                    elif name == "spawn_teammate":
                        names[args.get("member_name", "")] = args.get("display_name", "")
                        DISPLAY.setdefault(args.get("member_name", ""), args.get("display_name", ""))
                        tool(sid, tid, f"{who(d)} 拉队友 {args.get('display_name') or args.get('member_name')}"
                                       f"（{args.get('cli_agent', '')}，九问 harness）")
                    elif name == "create_task":
                        for tk in args.get("tasks") or [args]:
                            a = tk.get("assignee") or ""
                            tool(sid, f"{tid}-{tk.get('task_id')}",
                                 f"{who(d)} 派活：{tk.get('title')} → {DISPLAY.get(a, a) or '待认领'}")
                            BOARD.upsert(tk.get("task_id") or tk.get("title"), tk.get("title"), a, "在做" if a else "待认领")
                    elif name == "update_task":
                        if args.get("task_id") and args.get("assignee"):
                            BOARD.upsert(args["task_id"], who=args["assignee"])
                    elif name == "claim_task":
                        done = (args.get("status") or "claimed") == "completed"
                        title = BOARD.upsert(args.get("task_id"), who=src, status="做完" if done else "在做", done=done)
                        tool(sid, tid, f"{who(d)} {'交了' if done else '接了'}任务 {title or args.get('task_id')}")
                        if done and src != LEAD:
                            # the teammate hands back in its own name, like a BotHouse member does
                            words = plain_names(said.pop(src, "").strip())
                            words = words.split("\n\n")[-1].strip() if len(words) > 800 else words
                            await asyncio.to_thread(post_as, src, f"交回「{title or args.get('task_id')}」" +
                                                    (f"\n{words}" if words else "：做完了。"))
                    elif name == "send_message":
                        to = args.get("to") or "全队"
                        to_name = DISPLAY.get(to, names.get(to, to))
                        content = plain_names(str(args.get("content", "")))
                        if src != LEAD and await asyncio.to_thread(post_as, src, f"→ {to_name}：{content}"):
                            tool(sid, tid, f"{who(d)} → {to_name} 传话（{who(d)}已在频道里说）")
                        else:
                            say(sid, f"\n「{who(d)} → {to_name}」{content}\n")
                elif t == "tool_result":
                    name = str(p.get("tool_name") or p.get("name") or "").split("__")[-1]
                    if name == "view_experts":
                        res = str(p.get("tool_result") or p.get("result") or p.get("content") or "")
                        log("view_experts result", res[:600].replace("\n", " | "))
                        hits = tag_hits(res)
                        if hits:
                            tool(sid, f"tags-{time.time()}", "九问标签找到：" + "；".join(hits))
                elif t == "__interaction__":
                    log("interaction (not answered)", json.dumps(p, ensure_ascii=False)[:500])

        async with self.lock:
            task = asyncio.create_task(consume())
            self.running[sid] = task
            try:
                await task
            finally:
                flush()
                self.running.pop(sid, None)
        return finals


TEAM = Team()


async def handle(msg):
    mid, method, params = msg.get("id"), msg.get("method"), msg.get("params") or {}
    if mid is None:
        if method == "session/cancel":
            t = TEAM.running.get(params.get("sessionId"))
            if t:
                t.cancel()
        return
    try:
        if method == "initialize":
            res = {"protocolVersion": 1, "agentInfo": {"name": "bothouse-jiuwen-team", "version": "0.1"},
                   "agentCapabilities": {"loadSession": True, "promptCapabilities": {"image": False}}, "authMethods": []}
        elif method == "session/new":
            sid = "jw-" + TEAM_ID
            TEAM.sessions[sid] = params.get("cwd", "")
            res = {"sessionId": sid}
        elif method in ("session/load", "session/resume"):
            TEAM.sessions[params["sessionId"]] = params.get("cwd", "")
            res = {}
        elif method == "session/prompt":
            sid = params["sessionId"]
            text = "".join(b.get("text", "") for b in params.get("prompt") or [] if isinstance(b, dict))
            log("prompt", sid, text[:200])
            try:
                await TEAM.round(sid, text)
                res = {"stopReason": "end_turn"}
            except asyncio.CancelledError:
                res = {"stopReason": "cancelled"}
        elif method == "session/set_mode":
            res = {}
        else:
            reply_error(mid, METHOD_NOT_FOUND, f"method not found: {method}")
            return
        send({"jsonrpc": "2.0", "id": mid, "result": res})
    except Exception as e:
        log("error", method, traceback.format_exc())
        reply_error(mid, SERVER_ERROR, f"{type(e).__name__}: {e}")


async def main():
    loop = asyncio.get_running_loop()
    reader = asyncio.StreamReader(limit=1 << 24)  # asyncio default 64 KiB is too small for pasted prompts (实测 ACP 长消息)
    await loop.connect_read_pipe(lambda: asyncio.StreamReaderProtocol(reader), sys.stdin)
    log("start pid", os.getpid(), "home", HOME, "board", BOARD_DIR, "sk", SESSION_KEY)
    while True:
        line = await reader.readline()
        if not line:
            break
        try:
            msg = json.loads(line)
        except Exception:
            continue
        if "method" in msg:
            asyncio.create_task(handle(msg))


if __name__ == "__main__":
    asyncio.run(main())
