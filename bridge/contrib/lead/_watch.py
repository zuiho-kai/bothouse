"""d10's event-driven wake registration on the local bridge."""
import http.client
import json
import os
import shutil
import socket
import subprocess
import sys
from pathlib import Path


class _CurlUnixResp:
    def __init__(self, status, body):
        self.status = status
        self._body = body

    def read(self):
        return self._body


def _curl_unix_http(sock_path, method, path, body=None, headers=None, timeout=10):
    curl = shutil.which("curl.exe") or shutil.which("curl") or r"C:\Windows\System32\curl.exe"
    if not os.path.isfile(curl) and not shutil.which("curl"):
        raise OSError("Windows AF_UNIX bridge requires curl.exe")
    cmd = [
        curl, "--unix-socket", str(sock_path), "-sS",
        "--max-time", str(max(1, int(timeout or 10))),
        "-w", "\n%{http_code}", "-X", method,
    ]
    for k, v in (headers or {}).items():
        cmd += ["-H", f"{k}: {v}"]
    stdin_bytes = None
    if body is not None:
        cmd += ["--data-binary", "@-"]
        stdin_bytes = body if isinstance(body, (bytes, bytearray)) else str(body).encode("utf-8")
    cmd.append(f"http://localhost{path}")
    flags = getattr(subprocess, "CREATE_NO_WINDOW", 0)
    try:
        proc = subprocess.run(cmd, input=stdin_bytes, capture_output=True, timeout=(timeout or 10) + 4, creationflags=flags)
    except subprocess.SubprocessError as e:
        raise OSError(f"curl unix socket failed: {e}") from e
    if proc.returncode != 0:
        err = proc.stderr.decode("utf-8", "replace").strip() or f"curl exited {proc.returncode}"
        raise OSError(err)
    raw = proc.stdout
    idx = raw.rfind(b"\n")
    if idx < 0:
        raise OSError("Unexpected unix socket response")
    status = int(raw[idx + 1:].decode("ascii", "replace").strip() or "0")
    return _CurlUnixResp(status, raw[:idx])


class _UnixHTTP(http.client.HTTPConnection):
    def __init__(self, host, timeout=10):
        super().__init__(host, timeout=timeout)
        self.socket_path = None
        self._fallback_resp = None

    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(self.timeout)
        self.sock.connect(str(self.socket_path))

    def request(self, method, url, body=None, headers=None, *, encode_chunked=False):
        if hasattr(socket, "AF_UNIX"):
            return super().request(method, url, body=body, headers=headers or {}, encode_chunked=encode_chunked)
        self._fallback_resp = _curl_unix_http(self.socket_path, method, url, body=body, headers=headers, timeout=self.timeout)

    def getresponse(self):
        if self._fallback_resp is not None:
            return self._fallback_resp
        return super().getresponse()


def socket_path():
    if os.environ.get("D10_API_SOCKET"):
        return Path(os.environ["D10_API_SOCKET"])
    base = os.environ.get("CC_DATA_DIR")
    try:
        import _team
    except ImportError:
        _team = None
    if base:
        if _team is not None:
            _team.datadir.guard(Path(base).expanduser())  # 测试不连线上桥（datadir.guard）
        return Path(base).expanduser() / "run" / "api.sock"
    try:
        import _team
    except ImportError:
        return Path.home() / ".cc-connect" / "run" / "api.sock"
    return _team.api_socket()


def request(action, project, session, owner, title, since):
    c = _UnixHTTP("localhost", timeout=10)
    c.socket_path = socket_path()
    try:
        payload = dict(action=action, project=project, session_key=session,
                       owner=owner, title=title, since=int(since))
        c.request("POST", "/team/watch", json.dumps(payload),
                  {"Content-Type": "application/json"})
        r = c.getresponse()
        body = r.read().decode("utf-8", "replace")
        if r.status == 404:  # older bridge: retain the existing deadline timer
            return None
        if r.status != 200:
            raise OSError(f"看门登记失败（{r.status}）：{body.strip()}")
        return json.loads(body)
    finally:
        c.close()


if __name__ == "__main__":
    if sys.argv[1:] == ["socket"]:
        print(socket_path())
    else:
        result = request(*sys.argv[1:])
        print("covered" if result and result.get("covered") else "registered" if result else "legacy")
