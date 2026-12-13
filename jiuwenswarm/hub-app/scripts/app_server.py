"""JiuwenSwarm app shell for BotHouse.

The App Market runs this file with WORKSWARM_APP_PORT, WORKSWARM_STATUS_TOKEN and
WORKSWARM_INSTANCE_CONTEXT. It starts the user's own bothouse binary with a config in
this app's data/ directory, serves the loader page, answers the market's readiness and
shutdown requests, and forwards everything else (HTTP and WebSocket) to bothouse's web
admin so the admin shows inside the market panel. Standard library only.
"""
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import hmac
import http.client
import json
import os
import re
import secrets
import shutil
import signal
import socket
import subprocess
import sys
import threading
import time
import tomllib
import urllib.parse
from pathlib import Path

APP_DIR = Path(__file__).resolve().parent.parent
DATA_DIR = APP_DIR / "data" / "bothouse"
CONFIG = DATA_DIR / "config.toml"
LOG = DATA_DIR / "bothouse.log"
COLLAB = DATA_DIR / "conest-collab"
LOCAL_FILES = {"/index.html": ("index.html", "text/html; charset=utf-8"),
               "/assets/app-icon.png": ("assets/app-icon.png", "image/png")}
INSTALL_HINT = "curl -fsSL https://raw.githubusercontent.com/zuiho-kai/bothouse/main/install.sh | sh"
# The market panel is a cross-site iframe without allow-popups, so bothouse's "open in a new tab"
# links do nothing there: same-origin ones (the channel page) open in the panel instead.
PANEL_JS = (b"<script>(function(){if(window.top===window)return;"
            b"function same(u){try{return new URL(u,location.href).origin===location.origin}catch(e){return false}}"
            b"var o=window.open;window.open=function(u,t){if(t&&t!=='_blank')return o.apply(window,arguments);"
            b"if(u&&u!=='about:blank'){if(same(u)){location.assign(u);return window}return o.apply(window,arguments)}"
            # a blank tab opened first and pointed somewhere later: stand in for it and follow it in the panel
            b"var w=o.apply(window,arguments);if(w)return w;"
            b"return{location:{set href(v){if(same(v))location.assign(v)}},close:function(){}}};"
            b"document.addEventListener('click',function(e){var a=e.target.closest&&e.target.closest('a[target=_blank]');"
            b"if(a&&!e.defaultPrevented&&same(a.href)){e.preventDefault();location.assign(a.href)}},true)})();</script>")
HOP = {"connection", "keep-alive", "proxy-connection", "transfer-encoding", "upgrade", "te", "trailer"}

state = {"state": "starting", "detail": ""}
child = None
backend_port = 0


# Kill guard copied verbatim from bridge/contrib/lead/_killguard.py (#2740); test_killguard.py keeps it identical.
class KillRefused(PermissionError):
    pass


def guarded_kill(pid, sig=signal.SIGTERM, group=False):
    """Send sig to the exact pid (group=True: to the process group whose id is pid) after the guard."""
    if isinstance(pid, bool) or not isinstance(pid, int):
        raise KillRefused(f"kill refused: not an exact pid: {pid!r}")
    if pid <= 1:
        raise KillRefused(f"kill refused: pid {pid} (0/1/negative would hit a whole group, launchd or every process)")
    if pid == os.getpid():
        raise KillRefused(f"kill refused: pid {pid} is this process")
    if pid == os.getppid():
        raise KillRefused(f"kill refused: pid {pid} is the parent of this process")
    if hasattr(os, "getpgrp") and pid == os.getpgrp():
        raise KillRefused(f"kill refused: pid {pid} leads this process's own process group")
    if group:
        os.killpg(pid, sig)
    else:
        os.kill(pid, sig)


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def port_free(port):
    with socket.socket() as s:
        try:
            s.bind(("127.0.0.1", port))
            return True
        except OSError:
            return False


def find_bothouse():
    for p in (shutil.which("bothouse"), str(Path.home() / ".local/bin/bothouse"),
              "/Applications/Bothouse.app/Contents/MacOS/bothouse"):
        if p and os.access(p, os.X_OK):
            return p
    return ""


def prepare_config():
    """Write the first-run config once; afterwards only move a port another process took."""
    DATA_DIR.mkdir(parents=True, exist_ok=True)
    if not CONFIG.exists():
        CONFIG.write_text(
            "# BotHouse inside JiuwenSwarm: written by the app shell on first start.\n"
            "# Open the setup wizard in the app to add bots.\n"
            f'data_dir = "{DATA_DIR}"\n\n'
            '[log]\nlevel = "info"\n\n'
            '[management]\nenabled = true\nhost = "127.0.0.1"\n'
            f"port = {free_port()}\ntoken = \"{secrets.token_hex(16)}\"\n\n"
            f"[gate]\nport = {free_port()}\n",
            encoding="utf-8")
        CONFIG.chmod(0o600)
    text = CONFIG.read_text(encoding="utf-8")
    cfg = tomllib.loads(text)
    for section in ("management", "gate"):
        port = cfg.get(section, {}).get("port", 0)
        if port and not port_free(port):
            new = free_port()
            text = re.sub(rf"(\[{section}\][^\[]*?\bport\s*=\s*){port}\b", rf"\g<1>{new}", text, count=1)
            cfg[section]["port"] = new
    # Every role asks the app's gate who answers a message (gate_url, written by the setup wizard with the port of
    # that moment). A port moved above, now or on an earlier start, left them on a dead port: the bridge then only
    # buffers messages nobody @-mentioned, so a person's words in a job's topic reached no one.
    gate_port = cfg.get("gate", {}).get("port", 0)
    if gate_port:
        text = re.sub(r'(gate_url\s*=\s*"http://127\.0\.0\.1:)\d+(/decide)', rf"\g<1>{gate_port}\g<2>", text)
    CONFIG.write_text(text, encoding="utf-8")
    return cfg


TEAM_SCRIPT = Path(__file__).resolve().parent / "jiuwen_team.py"
TEAM_HOME = DATA_DIR / "jiuwen-team"
PYDEPS = DATA_DIR / "pydeps"
AGENT_CLI = {"claudecode": "claude", "codex": "codex"}
# The name on these roles' progress cards (「九问团队 · 处理中」): the bridge shows the agent's display_name there.
TEAM_LABEL, OLD_TEAM_LABEL = "九问团队", "九问 swarm 团队"


UV_HINT = "curl -LsSf https://astral.sh/uv/install.sh | sh"
NODE_HINT = "brew install node    # or the LTS installer from https://nodejs.org (22.5 or later)"


def find_uv():
    for p in (shutil.which("uv"), str(Path.home() / ".local/bin/uv"), str(Path.home() / ".cargo/bin/uv"),
              "/opt/homebrew/bin/uv", "/usr/local/bin/uv"):
        if p and os.access(p, os.X_OK):
            return p
    return ""


# The harness's runtimes need SDKs JiuwenSwarm does not ship (openjiuwen extras [claude] and [codex]): the Claude
# Agent SDK for the Claude Code roles, openai-codex for the Codex roles (without it a Codex teammate is in error from
# its first start: 「openai-codex is required for the Codex harness」, #2712). (import name, package, what to show)
TEAM_SDKS = (("claude_agent_sdk", "claude-agent-sdk", "Claude Agent SDK（约 180 MB）"),
             ("openai_codex", "openai-codex", "Codex SDK（openai-codex）"))


def ensure_team_sdks():
    """Install the SDKs the team's roles need into this app's pydeps with uv. Returns "" when they are there,
    "uv" when uv is missing, else which install failed and uv's output (shown in the app)."""
    import importlib.util
    if importlib.util.find_spec("openjiuwen") is None:
        return ""  # not inside JiuwenSwarm: the roles keep their own CLI and need no SDK
    missing = [sdk for sdk in TEAM_SDKS if importlib.util.find_spec(sdk[0]) is None and not (PYDEPS / sdk[0]).exists()]
    if not missing:
        return ""
    uv = find_uv()
    if not uv:
        return "uv"
    for module, package, label in missing:
        # the Claude wheel is about 180 MB: on a slow link this takes many minutes, so say what is happening.
        # --no-deps: their dependencies (pydantic, packaging, …) come with JiuwenSwarm; openai-codex's pinned
        # codex binary is not needed either, the harness runs the machine's codex (cli_path -> codex_bin).
        state.update(detail=f"正在安装 {label}，第一次启动才装… Installing {package}…")
        try:
            r = subprocess.run([uv, "pip", "install", "--python", sys.executable, "--target", str(PYDEPS),
                                "--no-deps", package], capture_output=True, text=True, timeout=3600)
        except (OSError, subprocess.TimeoutExpired) as e:
            state.update(detail="")
            return f"uv pip install {package}: {e}"
        state.update(detail="")
        if r.returncode != 0:
            return f"uv pip install {package} exited with {r.returncode}:\n{(r.stdout + r.stderr)[-2000:]}"
    return ""


def check_prerequisites():
    """What this machine lacks for the app, in words a person can act on; empty when nothing is missing.
    Before, a missing uv failed silently (the roles never answered) and an old Node only left a note in
    state["detail"] that the panel never showed once bothouse was up."""
    problems = []
    if not find_node():
        problems.append({"what": "缺 Node.js 22.5 或更新版本：频道页要用它（node:sqlite）。"
                                 "Node.js 22.5 or later is needed for the channel page.",
                         "fix": NODE_HINT})
    sdk = ensure_team_sdks()
    if sdk == "uv":
        problems.append({"what": "缺 uv：九问团队要用 uv 装 Claude Agent SDK 和 Codex SDK，没有它 Claude、Codex 角色起不来。"
                                 "uv is needed to install the Claude Agent SDK and the Codex SDK for the team's roles.",
                         "fix": UV_HINT})
    elif sdk:
        problems.append({"what": "装九问团队要用的 SDK 失败。Installing an SDK the team needs failed.",
                         "fix": sdk})
    return problems


def jiuwen_python():
    """The interpreter that has openJiuwen: the market starts this app with JiuwenSwarm's own Python."""
    import importlib.util
    if importlib.util.find_spec("openjiuwen") is None:
        return ""
    ensure_team_sdks()
    return sys.executable


def use_jiuwen_team():
    """Inside JiuwenSwarm the team runs on jiuwen swarm + harness: every Claude Code / Codex role gets the
    jiuwen team agent, an ACP agent that turns each message for the role into a round of a persistent swarm
    team it leads, with the other roles as teammates, all driven by the jiuwen harness. Only this app's
    config changes; the stock bothouse is untouched. Returns True when the config was changed."""
    text = CONFIG.read_text(encoding="utf-8")
    # a config this app wrote earlier carries the old card name
    relabeled = f'display_name = "{OLD_TEAM_LABEL}"' in text
    if relabeled:
        text = text.replace(f'display_name = "{OLD_TEAM_LABEL}"', f'display_name = "{TEAM_LABEL}"')
    # bothouse reads the generic BOTHOUSE_STANDS_IN_FOR; configs this app wrote earlier carry the old name
    if "JW_ORIGINAL_AGENT = " in text:
        text = text.replace("JW_ORIGINAL_AGENT = ", "BOTHOUSE_STANDS_IN_FOR = ")
        relabeled = True
    if relabeled:
        CONFIG.write_text(text, encoding="utf-8")
    projects = tomllib.loads(text).get("projects") or []
    if not any((p.get("agent") or {}).get("type") in AGENT_CLI for p in projects):
        return relabeled
    py = jiuwen_python()
    if not py:
        return False
    q = lambda v: json.dumps(v, ensure_ascii=False)
    parts = re.split(r"(?m)^(?=\[\[projects\]\])", text)
    for i, p in enumerate(projects, 1):
        agent = p.get("agent") or {}
        if agent.get("type") not in AGENT_CLI:
            continue  # already on the jiuwen team agent, or a CLI the harness cannot drive
        opts = agent.get("options") or {}
        env = {"JW_TEAM_HOME": str(TEAM_HOME), "JW_CONFIG": str(CONFIG), "BOARD_DIR": str(DATA_DIR / "team"),
               "PYTHONPATH": str(PYDEPS), "BOTHOUSE_STANDS_IN_FOR": agent["type"]}
        # An older bothouse's channel page puts the type back on start and leaves our cmd behind.
        cli = opts.get("cmd") if opts.get("cmd") != py else (opts.get("env") or {}).get("JW_CLI")
        if cli:
            env["JW_CLI"] = cli
        block = ("  [projects.agent]\n    type = \"acp\"\n\n    [projects.agent.options]\n"
                 f"      cmd = {q(py)}\n      args = [{q(str(TEAM_SCRIPT))}]\n"
                 f"      work_dir = {q(opts.get('work_dir') or str(DATA_DIR))}\n"
                 f"      display_name = {q(TEAM_LABEL)}\n"
                 "      env = { " + ", ".join(f"{k} = {q(v)}" for k, v in env.items()) + " }\n\n")
        # the agent's tables run up to the next table that is not [projects.agent...]
        m = re.search(r"(?ms)^[ \t]*\[projects\.agent\].*?(?=^[ \t]*\[(?!projects\.agent[.\]])|\Z)", parts[i])
        if m:
            parts[i] = parts[i][:m.start()] + block + parts[i][m.end():]
    text = "".join(parts)
    tomllib.loads(text)  # never write a config bothouse cannot read
    CONFIG.write_text(text, encoding="utf-8")
    return True


def share_team_memory():
    """One memory for the whole team: every role on the jiuwen team agent reads the app's team wiki (the one the
    memory forum lists and the team files corrections into) instead of a wiki of its own. Returns True when the
    config was changed."""
    wiki_index = str(DATA_DIR / "wiki" / "MEMORY.md")
    if not Path(wiki_index).exists():
        return False
    text = CONFIG.read_text(encoding="utf-8")
    parts = re.split(r"(?m)^(?=\[\[projects\]\])", text)
    changed = False
    for i in range(1, len(parts)):
        if str(TEAM_SCRIPT) not in parts[i]:
            continue
        line = f"  memory_index = {json.dumps(wiki_index, ensure_ascii=False)}\n"
        m = re.search(r"(?m)^[ \t]*memory_index\s*=.*\n", parts[i])
        new = parts[i][:m.start()] + line + parts[i][m.end():] if m else parts[i].replace("\n", "\n" + line, 1)
        changed |= new != parts[i]
        parts[i] = new
    if not changed:
        return False
    text = "".join(parts)
    tomllib.loads(text)  # never write a config bothouse cannot read
    CONFIG.write_text(text, encoding="utf-8")
    return True


TEAM_AVATARS = ("orange", "dragon", "rainbow", "whale", "lanxi", "grok")


def style_team_avatars():
    """The team's roles are all driven by the same CLI, so the channel page draws them the same. Give them
    different built-in pictures — only where a role has none, so a picture picked in the page stays."""
    try:
        text = CONFIG.read_text(encoding="utf-8")
        m = WS_URL.search(text)
        cfg = tomllib.loads(text)
        roles = [p for p in cfg.get("projects") or []
                 if ((p.get("agent") or {}).get("options") or {}).get("display_name") == TEAM_LABEL]
        if not m or not roles:
            return
        port = int(m.group(2))
        c = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
        c.request("GET", "/collab/api/state")
        state = json.loads(c.getresponse().read().decode("utf-8", "replace"))
        have = {x.get("id"): x.get("avatar") for x in state.get("members") or []}
        for i, role in enumerate(roles):
            name = role.get("name")
            if not name or have.get(name):
                continue
            body = json.dumps({"avatar": TEAM_AVATARS[i % len(TEAM_AVATARS)]}).encode()
            c = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
            c.request("PATCH", "/collab/api/members/" + urllib.parse.quote(name), body,
                      {"Content-Type": "application/json", "Content-Length": str(len(body))})
            c.getresponse().read()
    except (OSError, ValueError, KeyError, TypeError, json.JSONDecodeError):
        pass


def watch_jiuwen_team():
    """The setup wizard writes the first bots while bothouse runs: move them onto the jiuwen team
    agent then, and restart bothouse so it starts the new agent."""
    last = 0
    while True:
        time.sleep(2)  # 沿用 bothouse config_watch.go 的 2s 轮询
        try:
            m = CONFIG.stat().st_mtime
            if m == last:
                continue
            last = m
            changed = use_jiuwen_team()
            changed = share_team_memory() or changed
            if changed:
                style_team_avatars()
            if changed and child is not None and child.poll() is None:
                guarded_kill(child.pid, signal.SIGTERM, group=True)
                child.wait(30)  # bothouse's own graceful stop budget (沿用 stop_bothouse 的做法，放宽给会话收尾)
                start_bothouse()
        except (OSError, ValueError, subprocess.TimeoutExpired):
            pass


def start_bothouse():
    global child, backend_port
    binary = find_bothouse()
    if not binary:
        state.update(state="missing", install=INSTALL_HINT)
        return
    problems = check_prerequisites()
    if problems:
        state.update(state="prereq", problems=problems)
        return
    cfg = prepare_config()
    try:
        use_jiuwen_team()
        share_team_memory()
    except (OSError, ValueError) as e:
        state.update(detail=f"jiuwen team agent not set: {e}")
    backend_port = cfg["management"]["port"]
    token = cfg["management"]["token"]
    # CC_LOG_FILE also stops bothouse opening a browser tab; CONEST_COLLAB_DATA keeps the channel page's
    # data in this app instead of an older ~/.conest-collab. BOTHOUSE_DATA_DIR is needed as well: the
    # plugin copy and the channel page's state follow it, not config.toml's data_dir.
    env = dict(os.environ, CC_LOG_FILE=str(LOG), CONEST_COLLAB_DATA=str(COLLAB), BOTHOUSE_DATA_DIR=str(DATA_DIR))
    if cfg.get("projects"):
        start_channel_page(binary)  # first: it may move the port the roles dial, before bothouse reads them
        style_team_avatars()
    out = open(DATA_DIR / "stdout.log", "ab")
    child = subprocess.Popen([binary, "--config", str(CONFIG), "--headless"], env=env, stdout=out,
                             stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL, start_new_session=True)
    open_path = "/login?" + urllib.parse.urlencode({"token": token, "next": "/setup"})
    if cfg.get("projects"):
        # #2626: the panel opens our own channel page (the bridge serves the standalone page under
        # /dsh/collab when no DSH runs; the token there signs in, as the desktop window's dshUrl does),
        # not the web admin and not DSH's whole web app. /login?next= would route it inside the admin.
        open_path = "/dsh/collab?" + urllib.parse.urlencode({"token": token})
    deadline = time.time() + 120
    while time.time() < deadline:
        if child.poll() is not None:
            break
        try:
            c = http.client.HTTPConnection("127.0.0.1", backend_port, timeout=2)
            c.request("GET", "/")
            c.getresponse().read()
            state.update(state="ready", open_path=open_path)
            return
        except OSError:
            time.sleep(0.5)
    tail = b""
    for f in (DATA_DIR / "stdout.log", LOG):
        if f.exists():
            tail += f.read_bytes()[-3000:]
    state.update(state="failed", detail=f"bothouse exited with {child.poll()}" if child.poll() is not None
                 else "bothouse did not open its web admin within 120 seconds", log_tail=tail.decode("utf-8", "replace"))


CHANNEL_HOST = DATA_DIR / "dsh" / "collab" / "standalone.mjs"
WS_URL = re.compile(r'(ws_url\s*=\s*"ws://127\.0\.0\.1:)(\d+)(/cloud-web/ws)')


def channel_page_port(text):
    """The port the roles dial (their cloud_web ws_url); a free one when another process took it."""
    m = WS_URL.search(text)
    port = int(m.group(2)) if m else 0
    return port if port and port_free(port) else free_port()


def find_node():
    for p in (shutil.which("node"), str(Path.home() / ".local/node/bin/node"), "/opt/homebrew/bin/node",
              "/usr/local/bin/node"):
        if p and os.access(p, os.X_OK):
            try:
                v = subprocess.run([p, "--version"], capture_output=True, text=True, timeout=10).stdout
                major, minor = (int(x) for x in re.match(r"v(\d+)\.(\d+)", v).groups())
                if (major, minor) >= (22, 5):  # node:sqlite, as channel_page.go channelPageNodeMajor/Minor
                    return p
            except (OSError, AttributeError, ValueError, subprocess.TimeoutExpired):
                pass
    return ""


def start_channel_page(binary):
    """#2626: the channels run on BotHouse's own channel page (dsh/collab/standalone.mjs, the page a fresh
    install opens), not inside DSH's web app: no DSH window, sidebar or session list in the panel. Before,
    the shell asked bothouse to open DSH web (POST /api/v1/setup/dsh/open) and the panel showed all of DSH."""
    if not CHANNEL_HOST.exists():
        return  # a fresh install: bothouse starts the same page itself (startChannelPageFirst)
    try:
        page = json.loads((COLLAB / "standalone.json").read_text())
        os.kill(page["pid"], 0)
        c = http.client.HTTPConnection("127.0.0.1", page["port"], timeout=2)
        c.request("GET", "/collab/api/state")
        c.getresponse().read()
        return  # still up from before
    except (OSError, ValueError, KeyError):
        pass
    node = find_node()
    if not node:
        state.update(detail="Node.js 22.5 or later is needed for the channel page")
        return
    text = CONFIG.read_text(encoding="utf-8")
    port = channel_page_port(text)
    if WS_URL.search(text) and WS_URL.search(text).group(2) != str(port):
        CONFIG.write_text(WS_URL.sub(rf"\g<1>{port}\g<3>", text), encoding="utf-8")  # bothouse hot-reloads roles
    path = os.pathsep.join([str(Path(binary).parent), os.environ.get("PATH", ""), str(Path.home() / ".local/bin")])
    env = dict(os.environ, PATH=path, BOTHOUSE_BIN=binary, BOTHOUSE_CONFIG=str(CONFIG),
               CONEST_COLLAB_DATA=str(COLLAB), BOTHOUSE_DATA_DIR=str(DATA_DIR))
    with open(COLLAB / "standalone.log", "ab") as log:
        subprocess.Popen([node, str(CHANNEL_HOST), "--data", str(COLLAB), "--port", str(port), "--workspace",
                          str(Path.home())], env=env, stdout=log, stderr=subprocess.STDOUT,
                         stdin=subprocess.DEVNULL, start_new_session=True)
    deadline = time.time() + 60  # channel_page.go waits localHubStartWait; the page answers in a few seconds
    while time.time() < deadline:
        try:
            if json.loads((COLLAB / "standalone.json").read_text()).get("port") == port:
                return
        except (OSError, ValueError):
            pass
        time.sleep(0.5)
    state.update(detail=f"the channel page did not start (log {COLLAB / 'standalone.log'})")


def stop_bothouse():
    if child is not None and child.poll() is None:
        try:
            guarded_kill(child.pid, signal.SIGTERM, group=True)
            child.wait(6)
        except (ProcessLookupError, subprocess.TimeoutExpired):
            try:
                guarded_kill(child.pid, signal.SIGKILL, group=True)
            except ProcessLookupError:
                pass
    # The channel page is detached from bothouse on purpose (it outlives a restart): stop it after bothouse,
    # which would otherwise start it again.
    try:
        guarded_kill(json.loads((COLLAB / "collab.owner.json").read_text())["pid"], signal.SIGTERM)
    except (OSError, ValueError, KeyError):
        pass


CHANNEL_PAGE_API = "/api/v1/setup/channel-page"


def in_panel_channel_url(raw):
    """The setup wizard's 直接在这里用 (开始聊天) starts the channel page and goes to the address bothouse
    answers, http://127.0.0.1:<page port>/collab: in the market panel that is another origin with no sign-in,
    so the panel showed 「请先在同一个浏览器打开 DSH 网页登录」 (#2709). bothouse serves the same page under its
    own /dsh/collab, signed in by the token (the path start_bothouse opens once there are roles): go there."""
    try:
        data = json.loads(raw)
    except ValueError:
        return raw
    inner = data.get("data") if isinstance(data, dict) else None  # management API: {"ok": true, "data": {...}}
    if not isinstance(inner, dict) or not inner.get("url"):
        return raw
    try:
        token = tomllib.loads(CONFIG.read_text(encoding="utf-8"))["management"]["token"]
    except (OSError, ValueError, KeyError):
        return raw
    inner["url"] = "/dsh/collab?" + urllib.parse.urlencode({"token": token})
    return json.dumps(data, ensure_ascii=False).encode()


def host_allowed(host, port):
    if host in {f"127.0.0.1:{port}", f"localhost:{port}"}:
        return True
    name, _, p = host.rpartition(":")
    return bool(name) and p == str(port) and name.endswith(".localhost")


def make_handler(context, token):
    class Handler(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.0"

        def log_message(self, *args):
            pass

        def _send(self, status, body, ctype):
            self.send_response(status)
            self.send_header("Content-Type", ctype)
            self.send_header("Content-Length", str(len(body)))
            self.send_header("Cache-Control", "no-store")
            self.end_headers()
            self.wfile.write(body)

        def _json(self, status, data):
            self._send(status, json.dumps(data, ensure_ascii=False).encode(), "application/json; charset=utf-8")

        def _authorized(self):
            return hmac.compare_digest(self.headers.get("Authorization", ""), "Bearer " + token)

        def _lifecycle(self, st):
            return {"app_id": context["app_id"], "instance_id": context["instance_id"], "seq": 1, "state": st, "detail": ""}

        def handle_any(self):
            if not host_allowed(self.headers.get("Host", ""), self.server.server_port):
                self.send_error(403)
                return
            path = urllib.parse.urlsplit(self.path).path
            if path == "/_workswarm/status":
                return self._json(200, self._lifecycle("running")) if self._authorized() else self.send_error(401)
            if path == "/_workswarm/shutdown" and self.command == "POST":
                if not self._authorized():
                    return self.send_error(401)
                self._json(200, self._lifecycle("stopping"))
                threading.Thread(target=lambda: (stop_bothouse(), self.server.shutdown()), daemon=True).start()
                return
            if path == "/_bothouse/state":
                return self._json(200, state)
            if path in LOCAL_FILES and self.command == "GET":
                name, ctype = LOCAL_FILES[path]
                return self._send(200, (APP_DIR / name).read_bytes(), ctype)
            if state["state"] != "ready":
                return self._json(503, state)
            if self.headers.get("Upgrade", "").lower() == "websocket":
                return self._tunnel()
            self._forward()

        def _backend_headers(self):
            headers = {k: v for k, v in self.headers.items() if k.lower() not in HOP and k.lower() != "host"}
            headers["Host"] = f"127.0.0.1:{backend_port}"
            if "Origin" in headers:
                headers["Origin"] = f"http://127.0.0.1:{backend_port}"
            headers.pop("Accept-Encoding", None)  # plain bodies so PANEL_JS can be added to pages
            return headers

        def _forward(self):
            length = int(self.headers.get("Content-Length") or 0)
            body = self.rfile.read(length) if length else None
            conn = http.client.HTTPConnection("127.0.0.1", backend_port, timeout=600)
            try:
                conn.request(self.command, self.path, body=body, headers=self._backend_headers())
                resp = conn.getresponse()
            except OSError as e:
                return self._json(502, {"state": "failed", "detail": str(e)})
            html = resp.getheader("Content-Type", "").startswith("text/html")
            body = None
            if self.command == "POST" and urllib.parse.urlsplit(self.path).path == CHANNEL_PAGE_API and resp.status == 200:
                body = in_panel_channel_url(resp.read())
            elif html:
                body = resp.read()
                i = body.lower().find(b"<head>")
                body = body[:i + 6] + PANEL_JS + body[i + 6:] if i >= 0 else PANEL_JS + body
            self.send_response(resp.status, resp.reason)
            for k, v in resp.getheaders():
                if k.lower() in HOP or k.lower() in {"x-frame-options", "content-security-policy", "cache-control"}:
                    continue
                if body is not None and k.lower() == "content-length":
                    v = str(len(body))
                if k.lower() == "set-cookie":
                    # A SameSite=Lax cookie is never sent inside the cross-site market iframe (the channel
                    # page's login cookie was dropped and it showed "sign in first").
                    v = re.sub(r";\s*SameSite=\w+", "", v, flags=re.I) + "; SameSite=None; Secure; Partitioned"
                self.send_header(k, v)
            if body is not None and resp.getheader("Content-Length") is None:
                self.send_header("Content-Length", str(len(body)))
            self.send_header("Cache-Control", "no-store")
            self.end_headers()
            if body is not None:
                self.wfile.write(body)
                conn.close()
                return
            while True:  # read1 keeps server-sent events flowing instead of waiting for a full buffer
                chunk = resp.read1(65536)
                if not chunk:
                    break
                self.wfile.write(chunk)
                self.wfile.flush()
            conn.close()

        def _tunnel(self):
            up = socket.create_connection(("127.0.0.1", backend_port))
            lines = [f"{self.command} {self.path} HTTP/1.1"]
            headers = {k: v for k, v in self.headers.items() if k.lower() != "host"}
            headers["Host"] = f"127.0.0.1:{backend_port}"
            if "Origin" in headers:
                headers["Origin"] = f"http://127.0.0.1:{backend_port}"
            lines += [f"{k}: {v}" for k, v in headers.items()]
            up.sendall(("\r\n".join(lines) + "\r\n\r\n").encode("latin-1"))
            down = self.connection

            def pipe(src, dst):
                try:
                    while data := src.recv(65536):
                        dst.sendall(data)
                except OSError:
                    pass
                finally:
                    for s in (src, dst):
                        try:
                            s.shutdown(socket.SHUT_RDWR)
                        except OSError:
                            pass

            t = threading.Thread(target=pipe, args=(up, down), daemon=True)
            t.start()
            pipe(down, up)
            t.join()
            self.close_connection = True

    # http.server dispatches by "do_" + verb; one method serves them all.
    for verb in ("GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"):
        setattr(Handler, "do_" + verb, Handler.handle_any)
    return Handler


def main():
    context = json.loads(Path(os.environ["WORKSWARM_INSTANCE_CONTEXT"]).read_text(encoding="utf-8"))
    server = ThreadingHTTPServer(("127.0.0.1", int(os.environ["WORKSWARM_APP_PORT"])),
                                 make_handler(context, os.environ["WORKSWARM_STATUS_TOKEN"]))
    server.daemon_threads = True
    signal.signal(signal.SIGTERM, lambda *_: (stop_bothouse(), sys.exit(0)))
    threading.Thread(target=start_bothouse, daemon=True).start()
    threading.Thread(target=watch_jiuwen_team, daemon=True).start()
    try:
        server.serve_forever()
    finally:
        stop_bothouse()
        server.server_close()


if __name__ == "__main__":
    main()
