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
import urllib.parse

from team_runtime import memory_root, session_scope, topic_link

RUNTIME = session_scope(os.environ)
SESSION_KEY = os.environ.get("CC_SESSION_KEY", "")
PROJECT = os.environ.get("CC_PROJECT", "")


def short_hash(s):
    # 10 hex chars: same length as the swarm team ids in the v6/v8 runs (沿用已有做法)
    return hashlib.sha1(s.encode()).hexdigest()[:10]


# One team, one home: each role in each chat channel has its own team. A work topic (a BotHouse workspace
# the team opened for one job) has no team of its own: its process serves the team of the chat channel that
# opened it, read from the link that chat's process wrote when it claimed the topic.
TEAM_ROOT = os.environ.get("JW_TEAM_HOME") or os.path.join(os.getcwd(), ".jiuwen-team")
TOPICS = os.path.join(TEAM_ROOT, "topics")


def topic_link_path(key):
    return os.path.join(TOPICS, short_hash(key) + ".json")


TOPIC_LINK = topic_link(RUNTIME, topic_link_path((RUNTIME or {}).get("workspace") or SESSION_KEY))


def install_salt():
    """What makes this install's team ids its own. jiuwen gives the lead's Claude Code a session id derived from the
    team, and Claude keeps that session under the work directory, which is the same path after the app is reinstalled
    there (Hub reinstall, data cleared): a new team then got the old team's id, Claude refused the session
    (「Session ID … is already in use」) and the lead never started (#2712). A fresh install draws a random salt; an
    install that already has teams keeps "" so they are recovered, not created again."""
    path = os.path.join(TEAM_ROOT, "install-salt")
    try:
        return open(path, encoding="utf-8").read().strip()
    except OSError:
        pass
    os.makedirs(TEAM_ROOT, exist_ok=True)
    teams = [d for d in os.listdir(TEAM_ROOT) if d != "topics" and os.path.isdir(os.path.join(TEAM_ROOT, d))]
    salt = "" if teams else os.urandom(8).hex()
    tmp = f"{path}.{os.getpid()}"
    with open(tmp, "w", encoding="utf-8") as f:
        f.write(salt + "\n")
    try:
        os.link(tmp, path)  # the first role process to get here decides, for every role
    except FileExistsError:
        salt = open(path, encoding="utf-8").read().strip()
    finally:
        os.remove(tmp)
    return salt


TEAM_ID = TOPIC_LINK["team_id"] if TOPIC_LINK else short_hash(f"{install_salt()}{PROJECT}|{SESSION_KEY}")
CHAT_KEY = TOPIC_LINK["parent"] if TOPIC_LINK else SESSION_KEY  # the chat channel whose team this is
LEAD_PROJECT = TOPIC_LINK["project"] if TOPIC_LINK else PROJECT  # whose team it is (the lead of that chat)
HOME = os.path.join(TEAM_ROOT, TEAM_ID)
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
from openjiuwen.agent_teams.tools.team import TeamBackend  # noqa: E402
from pathlib import Path  # noqa: E402


def _keep_cli_member_on_refused_spawn(spawn):
    """jiuwen (openjiuwen agent_teams/tools/team.py, TeamBackend.spawn_external_cli_agent) records the member's
    CLI kind, calls spawn_member, and on a refusal pops the record. When the lead spawns a teammate that is
    already a predefined member (it does, despite the prompt: 「Member … already exists」), that pop drops the
    record of the member already in the team: its startup then takes the in-process path, fails with
    「model_client_config is required」, and the lead waits on it for good, until a cold start restores the record
    from the db (#2709). Put back what was there before a refused spawn; a new member's record still goes."""
    async def wrapped(self, *, member_name, **kw):
        before = self._external_cli_specs.get(member_name)
        result = await spawn(self, member_name=member_name, **kw)
        if not result.ok and before is not None and member_name not in self._external_cli_specs:
            self._external_cli_specs[member_name] = before
            log("kept the CLI member record of", member_name, "after a refused spawn:", result.reason)
        return result
    return wrapped


TeamBackend.spawn_external_cli_agent = _keep_cli_member_on_refused_spawn(TeamBackend.spawn_external_cli_agent)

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
        cli = AGENT_CLI.get(env.get("BOTHOUSE_STANDS_IN_FOR") or env.get("JW_ORIGINAL_AGENT") or agent.get("type"))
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
        if p["name"] == LEAD_PROJECT:
            me = role
        else:
            others.append(role)
    return me, others


ME, ROSTER = load_roles()
if ME is None:
    sys.exit(f"jiuwen team: role {LEAD_PROJECT!r} is not a Claude Code / Codex role in {os.environ['JW_CONFIG']}")
LEAD, LEAD_DISPLAY = ME["name"], ME["display"]
BOARD_DIR = (RUNTIME or {}).get("team_dir") or os.environ.get("BOARD_DIR") or (
    os.path.join(os.environ["BOTHOUSE_DATA_DIR"], "team") if os.environ.get("BOTHOUSE_DATA_DIR") else "")
DISPLAY = {LEAD: LEAD_DISPLAY, **{m["name"]: m["display"] for m in ROSTER}}
PROJECT_OF = {m["name"]: m["project"] for m in ROSTER}
PROJECT_OF[LEAD] = LEAD_PROJECT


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
        "每件活派活前都先调一次 view_experts（action=list，query 写这件活要的本事，例如「核对」「写代码」）按专长找出该给谁，记得谁擅长什么也照样先查；"
        "用户点了名就派给点名的人，查专长只为核对。"
        "再用 create_task 把任务指派给找到的那位队友（assignee 用名单里的英文名），"
        "队友之间、你和队友之间用 send_message 传话。队友做完你自己打开产物验收，再用一两句中文向频道交回结果。"
        "聊天和干活分开：每件活的派活、传话、交回，程序会放进这件活自己的话题（工作区），主频道只挂一张自动更新的进度卡。"
        "你在主频道只说两种话：最后一两句交回结果；或者要人拍板的事（缩小范围、花钱、合入、换方向），写清选项和你的推荐。"
        "其余信息不全的，按最合理的做法做完并说明。\n"
        "团队项目记忆全队共用：消息开头带了「团队项目记忆里定过的规矩」时，派活要把相关规矩原样写进任务描述；"
        f"想查以前定过什么，用 {MEMORY.search_cmd()} <关键词>。\n"
        f"队友名单：\n{roster}\n\n你的人设：\n{ME['persona']}"
    )


ROUND_NOTE = ("（团队做法，每轮都照做：要派活就先调 view_experts，query 写这件活要的本事，按专长查该给谁，记得也照样查，"
              "用户点了名就派给点名的人；派活、传话、交回程序会放进这件活自己的话题，你在这里只交回结果，"
              "或者把要人拍板的事写清选项和推荐来问。）")


def members():
    """The BotHouse roles are the team's fixed members, each driven by its CLI through the jiuwen harness."""
    return [ExternalCliMemberSpec(member_name=m["name"], display_name=m["display"], desc=m["desc"],
                                  prompt=f"你是 BotHouse 团队的{m['display']}。只做指派给你的任务，产物写在团队工作区，"
                                         "做完用 claim_task 标完成，按任务要求用 send_message 传话。"
                                         "任务描述里写的团队规矩照做；团队项目记忆全队共用，想查以前定过什么，用 "
                                         f"{MEMORY.search_cmd()} <关键词>。\n\n"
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
            # chat: the chat channel the job belongs to (board.py owner_chat), so the chat channel's live task
            # table lists it; ws/bound are added once its topic is claimed (bind)
            rows.append({"id": bid, "what": name, "short": name, "status": status or "在做",
                         "who": DISPLAY.get(who, who or ""), "where": "九问 swarm", "dispatcher": LEAD_DISPLAY, "at": now,
                         "at_ts": time.time(), "sk": CHAT_KEY, "chat": CHAT_KEY, "swarm_task": task_id})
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

    def id_of(self, task_id):
        return self.ids.get(task_id)

    def bind(self, bids, ws_key, ws_name):
        """The job's cards are worked in its topic: the bridge's task table shows them under 「工作区N」."""
        rows = self._rows("board.jsonl")
        bound = time.strftime("%Y-%m-%dT%H:%M:%S%z")
        for r in rows:
            if r.get("id") in bids and r.get("ws") != ws_key:
                r.update(ws=ws_key, sk=ws_key, bound=bound[:-2] + ":" + bound[-2:], where=ws_name)
        self._write("board.jsonl", rows)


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


# ---------------------------------------------------------------- the team's words, as people read them
# Teammates tell each other where a file is by its full path on this machine (the harness gives each CLI the
# team workspace as an absolute directory), and what they say is put into the channel. People there get the
# file's name, and the file itself when it is one of the team's products.
_PATH_END = r"\s，。；：、！？（）()「」『』《》<>|'\"`"
_PATH = re.compile(r"(?<![\w:/.~-])(~?/(?:[^/%s]+/)+[^/%s]*)" % (_PATH_END, _PATH_END))
_ATTACH_MAX = 1 << 20  # 1 MiB: a document the team wrote, not a build output
_attached = {}  # product file -> its mtime when it was last put into the channel
ROUND_PRODUCTS = []  # product files this round named, so the chat's hand-back can carry them


def for_people(text):
    """(text with this machine's paths cut to file names, the team's product files those paths named)."""
    products = []
    home = os.path.expanduser("~")

    def name_of(m):
        raw = m.group(1)
        path = os.path.expanduser(raw.rstrip(".,;:"))
        tail = raw[len(raw.rstrip(".,;:")):]
        # a path of this machine: under the user's home or the team's, or simply there on disk
        # (「/v1/login」 in an API note is not, and stays)
        if not (path.startswith((home + "/", TEAM_ROOT + "/")) or os.path.lexists(path)):
            return raw
        if os.path.isfile(path) and os.path.realpath(path).startswith(os.path.realpath(TEAM_ROOT) + os.sep):
            products.append(path)
        return (os.path.basename(path.rstrip("/")) or "本机目录") + tail

    return _PATH.sub(name_of, text), products


def changed_products(paths):
    """Of paths, the files not yet put into the channel as they are now (a file goes there once per version)."""
    out = []
    for f in dict.fromkeys(paths):
        try:
            st = os.stat(f)
        except OSError:
            continue
        if st.st_size <= _ATTACH_MAX and _attached.get(f) != st.st_mtime:
            _attached[f] = st.st_mtime
            out.append(f)
    return out


def post_as(member, text, files=(), key=None):
    """Post text as the BotHouse role `member` (`bothouse send -p <role> -s <chat>`) in key (default this
    channel; the job's topic for its back-and-forth): the bridge sends it under that role's name and avatar
    and does not wake the role."""
    project = PROJECT_OF.get(member)
    if not project or not text.strip():
        return False
    text, products = for_people(no_calls(text))
    ROUND_PRODUCTS.extend(products)
    files = list(files) + changed_products(products)
    body = {"project": project, "session_key": key or SESSION_KEY, "message": text}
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


def _bridge_names(name):
    """The names the bridge answers to for a role: its name and, for 「Claude橘」, 「橘」 (core/name_call.go botNames)."""
    short = name.lstrip("".join(chr(c) for c in range(128)))
    return [name] + ([short] if short and short != name else [])


def no_calls(text):
    """What the team posts is a mirror of what the swarm already delivered, so it must call no BotHouse role.
    The bridge reads a line that opens with a role's name (「Claude Code-2 已在队里…」) or an @ as calling that
    role; in a job's topic a call to a role that is not the topic's owner is dropped and the bridge answers it
    in the channel with its own 「[System] … Use relay instead: bothouse relay send …」 (#2709). The names stay,
    as 「Claude Code-2」, which opens no line with a name."""
    names = sorted({n for d in DISPLAY.values() if d for n in _bridge_names(d)}, key=len, reverse=True)
    if not names:
        return text
    text = plain_names(text)
    for project in sorted(set(PROJECT_OF.values()), key=len, reverse=True):
        text = text.replace("@" + project, project)
    opener = re.compile(r"^(\s*)(" + "|".join(re.escape(n) for n in names) + ")", re.M)
    return opener.sub(lambda m: f"{m.group(1)}「{m.group(2)}」", text)


def plain_names(text):
    """「@彩虹猫」 in a teammate's words would wake that role's own bridge turn; the swarm already
    delivers the message, so the channel shows the name without the @."""
    for d in DISPLAY.values():
        if d:
            text = text.replace("@" + d, d)
    return text


# ---------------------------------------------------------------- bridge API (api.sock)
def api(method, path, body=None):
    """One request to the bridge's local API; returns (status, parsed JSON or text). Never raises."""
    try:
        c = _UnixHTTP(_api_sock())
        data = json.dumps(body, ensure_ascii=False).encode() if body is not None else None
        c.request(method, path, data, {"Content-Type": "application/json"})
        r = c.getresponse()
        out = r.read().decode(errors="replace")
        try:
            return r.status, json.loads(out)
        except ValueError:
            return r.status, out
    except Exception as e:
        log("api failed", method, path, repr(e))
        return 0, repr(e)


# ---------------------------------------------------------------- one job, one topic
class Topic:
    """The work topic of one job: a BotHouse workspace of this chat channel (on the channel page a sub-channel
    under it). The job's dispatches, teammate messages and hand-backs go there; the chat channel keeps the
    bridge's live task table and the lead's closing words or questions for the people. The bridge's own
    workspace calls do the work (list / new / claim / park), so the task table shows the job as 「工作区N」."""

    def __init__(self):
        self.key = self.name = None
        self.boards = []

    def open(self, board_id, title, brief):
        if self.key:
            return True
        st, d = api("GET", "/team/workspace/list?session_key=" + urllib.parse.quote(CHAT_KEY))
        pool = d.get("pool") or [] if st == 200 and isinstance(d, dict) else []
        # a free workspace of the pool that no other chat channel calls home, lowest first (the bridge's order)
        free = [w for w in pool if not w.get("owner") and not w.get("open") and w.get("home") in (None, "", CHAT_KEY)]
        ws = free[0] if free else None
        if ws is None:
            st, d = api("POST", "/team/workspace/new", {"session_key": CHAT_KEY})
            ws = d.get("workspace") if st == 200 and isinstance(d, dict) else None
        if not ws:
            log("topic: no workspace", st, str(d)[:300])
            return False
        st, d = api("POST", "/team/workspace/claim", {"session_key": CHAT_KEY, "workspace_id": ws["id"], "name": ws["name"],
                                                      "title": title, "board": board_id, "project": LEAD_PROJECT})
        if st != 200:
            log("topic: claim refused", st, str(d)[:300])
            return False
        self.key, self.name = f"{CHAT_KEY.split(':', 1)[0]}:{ws['id']}", ws["name"]
        os.makedirs(TOPICS, exist_ok=True)
        link = {"team_id": TEAM_ID, "parent": CHAT_KEY, "project": LEAD_PROJECT, "title": title, "board": board_id,
                "name": self.name, "at": time.time()}
        if isinstance(d, dict) and d.get("handoff"):
            link.update(parent=d["parent"], handoff=d["handoff"])
        tmp = topic_link_path(self.key) + ".tmp"
        json.dump(link, open(tmp, "w", encoding="utf-8"), ensure_ascii=False)
        os.replace(tmp, topic_link_path(self.key))
        log("topic open", self.name, self.key, "board", board_id)
        post_as(LEAD, brief, key=self.key)
        return True

    def say(self, member, text):
        """Post in the topic as member (the lead included); False when there is no topic."""
        return bool(self.key) and post_as(member, text, key=self.key)

    def close(self):
        """The job is done: give the workspace back to the pool (park frees it when nothing else runs there)."""
        if not self.key:
            return
        st, d = api("POST", "/team/workspace/park", {"session_key": self.key, "chat": CHAT_KEY})
        log("topic park", self.key, st, str(d)[:200])


# ---------------------------------------------------------------- team memory (the memory forum)
class Memory:
    """The team's one shared memory: the app's team wiki, which the bridge's memory forum (管理页「记忆论坛」, gate
    /forum) lists and searches. A person's words in a job's topic are filed there as a floor of that job's post
    (one page per job under team/); a new job's message is matched against what was filed and the matching
    rules ride along in its brief and in the lead's instructions."""

    def __init__(self):
        self.wiki = memory_root(RUNTIME, os.environ)
        self.dir = os.path.join(self.wiki, "team") if self.wiki else ""

    def search_cmd(self):
        return f"python3 {self.wiki}/bin/search.py --root {self.wiki}" if self.wiki else "（这台机器没装团队 wiki）"

    def _ensure_domain(self):
        os.makedirs(self.dir, exist_ok=True)
        readme = os.path.join(self.dir, "README.md")
        if not os.path.exists(readme):
            with open(readme, "w", encoding="utf-8") as f:
                f.write("# team\n\n团队项目记忆：大家在各件活的话题里纠正过、定过的规矩，一件活一页，每条一楼。\n")
            idx = os.path.join(self.wiki, "MEMORY.md")
            line = "- [team](team/README.md) — 团队项目记忆：话题里纠正过、定过的规矩\n"
            try:
                cur = open(idx, encoding="utf-8").read()
            except OSError:
                cur = ""
            if "team/README.md" not in cur:
                with open(idx, "a", encoding="utf-8") as f:
                    f.write(("" if cur.endswith("\n") or not cur else "\n") + line)

    def file(self, who, text, job, where):
        """File one person's words from a job's topic as a floor of that job's post. Returns the page."""
        if not self.dir or not text.strip():
            return ""
        self._ensure_domain()
        slug = re.sub(r"[^\w一-鿿-]+", "-", job).strip("-")[:40] or "job"
        page = os.path.join(self.dir, slug + ".md")
        if not os.path.exists(page):
            with open(page, "w", encoding="utf-8") as f:
                f.write(f"---\ndescription: 「{job}」这件活里大家纠正过、定过的规矩\n---\n# {job}\n\n")
        one = " ".join(text.split())
        with open(page, "a", encoding="utf-8") as f:
            f.write(f"- {one}（{who}在「{where}」话题里纠正，{time.strftime('%m-%d %H:%M')}）\n")
        try:  # the wiki is a git repo: commit like its other writers do; a failed commit keeps the line all the same
            import subprocess
            subprocess.run(["git", "-C", self.wiki, "add", "MEMORY.md", "team"], capture_output=True, timeout=20)
            subprocess.run(["git", "-C", self.wiki, "-c", "user.name=bothouse-team", "-c", "user.email=team@localhost",
                            "commit", "-qm", f"team memory: {who} 在「{job}」话题里的纠正"], capture_output=True, timeout=20)
        except Exception as e:
            log("memory commit failed", repr(e))
        log("memory filed", page, one[:120])
        return page

    @staticmethod
    def _grams(t):
        t = t.lower()
        han = re.findall(r"[一-鿿]+", t)
        return {h[i:i + 2] for h in han for i in range(len(h) - 1)} | set(re.findall(r"[a-z0-9]{2,}", t))

    def rules_for(self, text, limit=5):
        """The filed rules that share words with text (two or more two-character words), best first."""
        if not self.dir or not os.path.isdir(self.dir):
            return []
        want = self._grams(text)
        scored = []
        for name in sorted(os.listdir(self.dir)):
            if not name.endswith(".md") or name == "README.md":
                continue
            try:
                lines = open(os.path.join(self.dir, name), encoding="utf-8").read().splitlines()
            except OSError:
                continue
            for line in lines:
                if line.startswith("- "):
                    rule = line[2:].strip()
                    body = re.sub(r"（[^（）]*话题里纠正[^（）]*）$", "", rule)
                    hit = len(want & self._grams(body))
                    if hit >= 2:
                        scored.append((hit, rule))
        scored.sort(key=lambda x: -x[0])
        return [r for _, r in scored[:limit]]


MEMORY = Memory()
TOPIC = Topic()


def human_words(prompt):
    """(who, what they said) from a bridge prompt: the text under the last 「[bothouse sender_id=… sender_name=…]」
    header, without the bridge's bracketed notes after it. (None, "") for timers, watches and other non-people."""
    heads = list(re.finditer(r'\[bothouse sender_id=(\S+) sender_name="([^"]*)"[^\]]*\]\n?', prompt))
    if not heads:
        return None, ""
    h = heads[-1]
    if h.group(1) in ("timer", "handoff", "watch", "system", "cron") or h.group(1).startswith("bot"):
        return None, ""
    body = prompt[h.end():]
    if "（最新，回这条）" in body:  # the bridge puts catch-up messages first and marks the one to answer
        body = body.split("（最新，回这条）")[-1]
    body = re.split(r"\n\s*\n\[(?:系统|bothouse|团队|工作区|Bridge)", body)[0]
    # what is left of the bridge's notes: paragraphs it opens with a 「（…）」 line (memory titles, catch-up)
    note = re.compile(r"\s*（[^\n]*）\s*")
    keep = []
    for para in re.split(r"\n\s*\n", body):
        lines = [l for l in para.splitlines() if l.strip()]
        if lines and note.fullmatch(lines[0]) and all(l.lstrip().startswith(("-", "[", "（")) for l in lines[1:]):
            continue  # a note with its list (memory titles, the wiki index, catch-up messages)
        keep += [l for l in lines if not note.fullmatch(l)]
    body = "\n".join(keep)
    body = re.sub(r"<@[^>]+>|@\S+\s", "", body).strip()
    return h.group(2) or h.group(1), body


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
    """The lead's words to the people: the bridge posts them as this role, so like every team post they call no
    role (no_calls). The lead's hand-back 「Codex CLI 写好了 …」 woke the Codex role's own team, which had nothing to
    say, and the bridge put its 「模型未生成公开答复」 warning in the channel (#2712)."""
    update(sid, {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": for_people(no_calls(text))[0]}})


def tool(sid, tid, title, detail="", status="completed"):
    """One step on the lead's card. The card groups steps by title (「派活 ×2」) and lists each step's detail
    under it, so title is the kind of step in a word or two, without spaces (the channel page reads a title
    with spaces as a shell command and files it under 「运行」), and detail says who and what."""
    upd = {"sessionUpdate": "tool_call", "toolCallId": tid, "title": for_people(title)[0], "kind": "other", "status": status}
    if detail:
        upd["rawInput"] = {"command": for_people(detail)[0]}  # the bridge shows rawInput.command as the step's text
    update(sid, upd)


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

    # -- a team works one round at a time, whichever process (its chat channel's or a topic's) runs it
    RUNNING = os.path.join(HOME, "running.json")
    INBOX = os.path.join(HOME, "inbox.jsonl")

    @staticmethod
    def round_owner():
        """pid of the process running this team's round now, or 0."""
        try:
            pid = json.load(open(Team.RUNNING))["pid"]
            os.kill(pid, 0)
            return pid
        except (OSError, ValueError, KeyError, TypeError):
            return 0

    async def in_topic(self, sid, prompt):
        """A message in a job's topic. A person's words are filed in the team memory and go to the team: into the
        round running now (jiuwen interact), or, when the team is idle, as a new round worked in this topic.
        Watches and timers in a topic get no answer: the chat channel's lead runs the job."""
        who, words = human_words(prompt)
        if not who or not words:
            say(sid, "NO_REPLY")
            return
        job, where = TOPIC_LINK.get("title") or "这件活", TOPIC_LINK.get("name") or "话题"
        page = MEMORY.file(who, words, job, where)
        filed = "这句记进了团队记忆，以后的活会自动带上" if page else "团队记忆没装，这句没记"
        if Team.round_owner():
            with open(Team.INBOX, "a", encoding="utf-8") as f:
                f.write(json.dumps({"who": who, "text": words, "topic": SESSION_KEY, "at": time.time()},
                                   ensure_ascii=False) + "\n")
            say(sid, f"收到，已转给正在做「{job}」的队伍；{filed}。")
            return
        say(sid, f"收到，{filed}；队伍按这句接着改。\n")
        TOPIC.key, TOPIC.name = SESSION_KEY, where
        await self.round(sid, f"{who}在「{job}」这件活的话题里插了一句：{words}\n按这句接着改，改完在话题里交回。",
                         in_topic=True)

    async def pump_inbox(self):
        """While a round runs, pass what people say in the job's topic to the team (jiuwen god-view message)."""
        try:
            off = os.path.getsize(Team.INBOX)
        except OSError:
            off = 0
        while True:
            await asyncio.sleep(1)
            try:
                with open(Team.INBOX, encoding="utf-8") as f:
                    f.seek(off)
                    lines = f.readlines()
                    off = f.tell()
            except OSError:
                continue
            for line in lines:
                try:
                    m = json.loads(line)
                    r = await Runner.interact_agent_team(f"{m['who']}在这件活的话题里插了一句：{m['text']}",
                                                         team_name=TEAM_NAME, session_id=TEAM_SESSION)
                    log("inbox -> team", m["who"], m["text"][:80], r)
                except Exception as e:
                    log("inbox failed", repr(e))

    async def round(self, sid, text, in_topic=False):
        """One message = one swarm round; returns when the team concludes the round (the persistent team pauses
        itself and the stream ends) or goes idle with a member it can never settle (team.idle, #2709). In a chat channel the round's job gets its own topic on the first dispatch;
        in a topic (in_topic) everything stays there."""
        await self.ensure_ck()
        team, session = TEAM_NAME, TEAM_SESSION
        topic = TOPIC if in_topic else Topic()
        names = {}
        said = {}  # teammate -> what it has said in this round (its hand-back uses the last of it)
        bids = []  # this round's board cards
        ROUND_PRODUCTS.clear()
        who_asked, words = human_words(text)
        # A persistent team keeps the leader prompt it was built with (cold_recover), so what every round needs
        # rides on the round's own message: find the teammate by jiuwen tags each time, and what goes where.
        query = (ROUND_NOTE + "\n\n" + text) if words else text
        rules = MEMORY.rules_for(words) if words and not in_topic else []
        if rules:
            query = ("团队项目记忆里定过的规矩（派活时把相关的原样写进任务描述）：\n" + "\n".join(f"- {r}" for r in rules)
                     + "\n\n" + query)
            log("rules carried", len(rules), rules[0][:80])

        def who(ch):
            m = ch.get("source_member") or ""
            return DISPLAY.get(m, names.get(m, m))

        # The lead's words: in a topic they are the reply. In a chat channel they are held until the round ends:
        # with no topic they all go to the people here; once the job has a topic, only the last of them (the
        # hand-back or a question for the people) stays here and the earlier ones go to the topic.
        lead = {"last": None}
        held = []

        def speak(c):
            if c.strip().upper() in ("NO_REPLY", "NOREPLY"):
                return
            if in_topic:
                say(sid, "\n" + c + "\n")
                return
            held.append(c)
            while topic.key and len(held) > 1:
                topic.say(LEAD, held.pop(0))

        # The harness streams the lead's words as deltas. The closing "final" chunk carries only what the
        # deltas had not, so it may be missing, or repeat the whole text under another output_id.
        part = {"id": None, "text": ""}

        def flush():
            c = part["text"].strip()
            part.update(id=None, text="")
            if c and c != lead["last"]:
                lead["last"] = c
                speak(c)

        def hear(p):
            if p.get("output_id") != part["id"]:
                flush()
            part.update(id=p.get("output_id"), text=part["text"] + str(p.get("content") or ""))
            if p.get("operation") == "final":
                flush()

        def step(tid, kind, detail):
            """A dispatch or completion line: on the lead's card here (in a chat channel that card is the job's
            progress card, live while the job runs), and in the topic too once there is one."""
            tool(sid, tid, kind, detail)
            if topic.key and not in_topic:
                topic.say(LEAD, f"{kind} {detail}")

        async def consume():
            stream = Runner.run_agent_team_streaming(spec(team), {"query": query}, session=session)
            try:
                await take(stream)
            finally:
                # Closing the stream runs jiuwen's own end of a round (finalize: the persistent team pauses).
                await stream.aclose()

        async def take(stream):
            worked = False  # the lead has started on this round's message
            async for ch in stream:
                d = ch if isinstance(ch, dict) else (ch.model_dump() if hasattr(ch, "model_dump") else {})
                t, p = d.get("type"), d.get("payload") or {}
                if not isinstance(p, dict):
                    continue
                src = d.get("source_member")
                if t in ("llm_output", "tool_call"):
                    worked = True
                if src in (LEAD, None):
                    if t == "llm_output":
                        hear(p)
                        continue
                    flush()
                elif t == "llm_output":
                    said[src] = (said.get(src, "") + str(p.get("content") or ""))[-4000:]
                    continue
                if t == "message" and p.get("event_type") == "team.idle" and worked:
                    # jiuwen ends a persistent team's round only when every member is settled (ready, paused,
                    # ...). A member in 「error」 (a Codex teammate whose SDK is missing, a CLI that failed to
                    # start) never is, so the stream stayed open after the hand-back: the card kept 「处理中」,
                    # 「正在输入」 stayed, until the bridge's watchdog stopped the turn (#2709). team.idle is
                    # jiuwen's own 「nobody is running and the task board is at rest」 (debounced 2 s): the round
                    # is over then, whatever state a broken member is in.
                    log("team idle: round over", json.dumps(p.get("members"), ensure_ascii=False))
                    return
                if t == "message" and p.get("event_type") == "team.runtime_ready":
                    log("ready", p.get("activation_kind"), team, session)
                    again = "recover" in str(p.get("activation_kind") or "")
                    tool(sid, f"ready-{time.time()}", "队伍就位", "还是上次那支队伍，接着干" if again else "新建了队伍")
                elif t == "tool_call":
                    name = (p.get("name") or "").split("__")[-1]
                    try:
                        args = json.loads(p.get("arguments") or "{}")
                    except Exception:
                        args = {}
                    tid = p.get("tool_call_id") or str(time.time())
                    if name == "view_experts":
                        q = args.get("query") or args.get("name") or ""
                        tool(sid, tid, "找队友", f"{who(d)}按专长找「{q}」" if q else f"{who(d)}看队友各自的专长")
                    elif name == "spawn_teammate":
                        names[args.get("member_name", "")] = args.get("display_name", "")
                        DISPLAY.setdefault(args.get("member_name", ""), args.get("display_name", ""))
                        tool(sid, tid, "拉队友", f"{who(d)}拉了{args.get('display_name') or args.get('member_name')}进队")
                    elif name == "create_task":
                        tasks = args.get("tasks") or [args]
                        lines = []
                        for tk in tasks:
                            a = tk.get("assignee") or ""
                            key = tk.get("task_id") or tk.get("title")
                            BOARD.upsert(key, tk.get("title"), a, "在做" if a else "待认领")
                            if BOARD.id_of(key) is not None:
                                bids.append(BOARD.id_of(key))
                            lines.append(f"{tk.get('title')} → {DISPLAY.get(a, a) or '待认领'}")
                        if not topic.key and bids and not in_topic:
                            job = tasks[0].get("title") or words[:30] or "这件活"
                            brief = ["需求卡：" + job]  # the person's words follow in full; a cut of them read as broken
                            if words:
                                brief.append(f"原话（{who_asked}）：{words}")
                            brief.append("团队项目记忆里定过的规矩：" + ("".join(f"\n- {r}" for r in rules) if rules else "暂时没有相关的"))
                            brief.append("派活：" + "".join(f"\n- {x}" for x in lines))
                            if topic.open(bids[0], job, "\n".join(brief)):
                                tool(sid, f"topic-{tid}", f"开了话题「{topic.name}」，来回都在那里")
                                for i, x in enumerate(lines):  # the brief in the topic already lists them
                                    tool(sid, f"{tid}-{i}", "派活", x)
                                lines = []
                        if topic.key:
                            BOARD.bind(bids, topic.key, topic.name)
                        for i, x in enumerate(lines):
                            step(f"{tid}-{i}", "派活", x)
                    elif name == "update_task":
                        if args.get("task_id") and args.get("assignee"):
                            BOARD.upsert(args["task_id"], who=args["assignee"])
                    elif name == "claim_task":
                        done = (args.get("status") or "claimed") == "completed"
                        title = BOARD.upsert(args.get("task_id"), who=src, status="做完" if done else "在做", done=done)
                        if done or not topic.key or in_topic:
                            tool(sid, tid, "做完" if done else "接活", f"{who(d)}：{title or args.get('task_id')}")
                        if done and src != LEAD:
                            # the teammate hands back in its own name, like a BotHouse member does
                            words_ = plain_names(said.pop(src, "").strip())
                            words_ = words_.split("\n\n")[-1].strip() if len(words_) > 800 else words_
                            await asyncio.to_thread(post_as, src, f"交回「{title or args.get('task_id')}」" +
                                                    (f"\n{words_}" if words_ else "：做完了。"), (), topic.key)
                    elif name == "send_message":
                        to = args.get("to") or "全队"
                        to_name = DISPLAY.get(to, names.get(to, to))
                        content = plain_names(str(args.get("content", "")))
                        if src != LEAD and await asyncio.to_thread(post_as, src, f"→ {to_name}：{content}", (), topic.key):
                            if not topic.key or in_topic:
                                tool(sid, tid, "传话", f"{who(d)} → {to_name}（{who(d)}已在频道里说）")
                        elif topic.key and not in_topic:
                            await asyncio.to_thread(topic.say, LEAD, f"→ {to_name}：{content}")
                        else:
                            say(sid, f"\n「{who(d)} → {to_name}」{content}\n")
                elif t == "tool_result":
                    name = str(p.get("tool_name") or p.get("name") or "").split("__")[-1]
                    if name == "view_experts":
                        res = str(p.get("tool_result") or p.get("result") or p.get("content") or "")
                        log("view_experts result", res[:600].replace("\n", " | "))
                        hits = tag_hits(res)
                        if hits:
                            tool(sid, f"tags-{time.time()}", "按专长找到：" + "；".join(hits))
                elif t == "__interaction__":
                    log("interaction (not answered)", json.dumps(p, ensure_ascii=False)[:500])

        async with self.lock:
            import fcntl
            lockf = open(os.path.join(HOME, "round.lock"), "a")
            await asyncio.to_thread(fcntl.flock, lockf, fcntl.LOCK_EX)  # the chat's and its topics' processes
            json.dump({"pid": os.getpid(), "sk": SESSION_KEY}, open(Team.RUNNING, "w"))
            pump = asyncio.create_task(self.pump_inbox())
            task = asyncio.create_task(consume())
            self.running[sid] = task
            try:
                await task
            finally:
                flush()
                while topic.key and len(held) > 1:
                    topic.say(LEAD, held.pop(0))
                for c in held:  # the hand-back or the question stays with the people
                    say(sid, "\n" + c + "\n")
                if held and not in_topic and topic.key:  # the chat's hand-back carries the job's files, so the name opens
                    products = [f for f in dict.fromkeys(ROUND_PRODUCTS) if os.path.isfile(f)][:5]
                    if products:
                        await asyncio.to_thread(post_as, LEAD, f"交回「{topic.name or '这件活'}」的文件：",
                                                products, SESSION_KEY)
                if not held and not in_topic and not words:
                    # a timer or a watch woke the lead and it had nothing to tell the people: stay silent,
                    # or the bridge posts its 「模型未生成公开答复」 warning in the chat channel
                    say(sid, "NO_REPLY")
                pump.cancel()
                self.running.pop(sid, None)
                try:
                    os.remove(Team.RUNNING)
                except OSError:
                    pass
                fcntl.flock(lockf, fcntl.LOCK_UN)
                lockf.close()
                if topic.key and not in_topic:
                    open_ids = {r.get("id") for r in BOARD._rows("board.jsonl")}
                    if not (set(bids) & open_ids):
                        await asyncio.to_thread(topic.close)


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
            res = {"protocolVersion": 1, "agentInfo": {"name": "bothouse-jiuwen-team", "version": "0.2"},
                   "agentCapabilities": {"loadSession": True, "promptCapabilities": {"image": False}}, "authMethods": []}
        elif method == "session/new":
            sid = "jw-" + short_hash(f"{PROJECT}|{SESSION_KEY}")
            TEAM.sessions[sid] = params.get("cwd", "")
            res = {"sessionId": sid}
        elif method in ("session/load", "session/resume"):
            TEAM.sessions[params["sessionId"]] = params.get("cwd", "")
            res = {}
        elif method == "session/prompt":
            sid = params["sessionId"]
            text = "".join(b.get("text", "") for b in params.get("prompt") or [] if isinstance(b, dict))
            log("prompt", sid, "topic" if TOPIC_LINK else "chat", text[:200])
            with open(os.path.join(HOME, "prompts.log"), "a", encoding="utf-8") as f:
                f.write(f"==== {time.strftime('%H:%M:%S')} {SESSION_KEY}\n{text[-4000:]}\n")
            try:
                if TOPIC_LINK:
                    await TEAM.in_topic(sid, text)
                else:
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
    log("start pid", os.getpid(), "home", HOME, "board", BOARD_DIR, "sk", SESSION_KEY,
        "topic of " + CHAT_KEY if TOPIC_LINK else "chat")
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
