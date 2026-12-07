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
    CONFIG.write_text(text, encoding="utf-8")
    return cfg


def start_bothouse():
    global child, backend_port
    binary = find_bothouse()
    if not binary:
        state.update(state="missing", install=INSTALL_HINT)
        return
    cfg = prepare_config()
    backend_port = cfg["management"]["port"]
    token = cfg["management"]["token"]
    # CC_LOG_FILE also stops bothouse opening a browser tab; CONEST_COLLAB_DATA keeps the channel page's
    # data in this app instead of an older ~/.conest-collab. BOTHOUSE_DATA_DIR is needed as well: the DSH
    # host's state, log and plugin copy follow it, not config.toml's data_dir, and without it opening
    # DSH from this app wrote ~/.bothouse/dsh-web.json of the user's own bothouse.
    env = dict(os.environ, CC_LOG_FILE=str(LOG), CONEST_COLLAB_DATA=str(COLLAB), BOTHOUSE_DATA_DIR=str(DATA_DIR))
    out = open(DATA_DIR / "stdout.log", "ab")
    child = subprocess.Popen([binary, "--config", str(CONFIG), "--headless"], env=env, stdout=out,
                             stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL, start_new_session=True)
    next_path = "/setup" if not cfg.get("projects") else "/"
    deadline = time.time() + 120
    while time.time() < deadline:
        if child.poll() is not None:
            break
        try:
            c = http.client.HTTPConnection("127.0.0.1", backend_port, timeout=2)
            c.request("GET", "/")
            c.getresponse().read()
            state.update(state="ready", open_path="/login?" + urllib.parse.urlencode({"token": token, "next": next_path}))
            if (DATA_DIR / "dsh-web.json").exists():
                threading.Thread(target=reopen_dsh_web, args=(token,), daemon=True).start()
            return
        except OSError:
            time.sleep(0.5)
    tail = b""
    for f in (DATA_DIR / "stdout.log", LOG):
        if f.exists():
            tail += f.read_bytes()[-3000:]
    state.update(state="failed", detail=f"bothouse exited with {child.poll()}" if child.poll() is not None
                 else "bothouse did not open its web admin within 120 seconds", log_tail=tail.decode("utf-8", "replace"))


def reopen_dsh_web(token):
    """Channels set up on DSH web stay offline after the app restarts until "Open DSH" is clicked
    (stopping the app stops the DSH host too): ask bothouse to start it again, as that button does."""
    deadline = time.time() + 180
    while time.time() < deadline:
        try:
            c = http.client.HTTPConnection("127.0.0.1", backend_port, timeout=60)
            c.request("POST", "/api/v1/setup/dsh/open", body=b"{}",
                      headers={"Authorization": "Bearer " + token, "Content-Type": "application/json"})
            r = c.getresponse()
            body = r.read()
            if r.status != 200 or not (json.loads(body or b"{}").get("data") or {}).get("starting"):
                return
        except (OSError, ValueError):
            pass
        time.sleep(2)


def stop_bothouse():
    if child is not None and child.poll() is None:
        try:
            os.killpg(child.pid, signal.SIGTERM)
            child.wait(6)
        except (ProcessLookupError, subprocess.TimeoutExpired):
            try:
                os.killpg(child.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
    # The channel page is detached from bothouse on purpose (it outlives a restart): stop it after bothouse,
    # which would otherwise start it again.
    try:
        os.kill(json.loads((COLLAB / "collab.owner.json").read_text())["pid"], signal.SIGTERM)
    except (OSError, ValueError, KeyError):
        pass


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
            if html:
                body = resp.read()
                i = body.lower().find(b"<head>")
                body = body[:i + 6] + PANEL_JS + body[i + 6:] if i >= 0 else PANEL_JS + body
            self.send_response(resp.status, resp.reason)
            for k, v in resp.getheaders():
                if k.lower() in HOP or k.lower() in {"x-frame-options", "content-security-policy", "cache-control"}:
                    continue
                if html and k.lower() == "content-length":
                    v = str(len(body))
                if k.lower() == "set-cookie":
                    # A SameSite=Lax cookie is never sent inside the cross-site market iframe (the channel
                    # page's login cookie was dropped and it showed "sign in first").
                    v = re.sub(r";\s*SameSite=\w+", "", v, flags=re.I) + "; SameSite=None; Secure; Partitioned"
                self.send_header(k, v)
            if html and resp.getheader("Content-Length") is None:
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
    try:
        server.serve_forever()
    finally:
        stop_bothouse()
        server.server_close()


if __name__ == "__main__":
    main()
