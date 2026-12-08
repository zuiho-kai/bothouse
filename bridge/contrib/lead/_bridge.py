"""调桥的唯一出口：找桥程序、当前会话、跑桥命令、挂定时叫醒、本地 api.sock 请求。th、_team、_model、_source、_watch 都用它。

只管「怎么跟桥说话」，不认任务板和团队名单（那是 board.py、_team.py），所以不导入它们、不碰数据目录。"""
import http.client, os, shutil, socket, subprocess


def cc_bin():
    """桥程序：CC_BIN，否则 PATH 里的 bothouse / cc-connect；都没有返回 None。"""
    return os.environ.get("CC_BIN") or shutil.which("bothouse") or shutil.which("cc-connect")


def cc():
    """同 cc_bin，找不到时给个名字，让跑它的地方报「没有这个命令」。"""
    return cc_bin() or "cc-connect"


def session_key():
    """这一轮所在的会话 key；DSH 会删掉名字带 KEY 的环境变量，入口另导出一份 CC_SESSION。"""
    return os.environ.get("CC_SESSION_KEY") or os.environ.get("CC_SESSION", "")


def run(*args, **kw):
    """<桥> <args>，收下输出（UTF-8）；退出码由调用方看。"""
    return subprocess.run([cc(), *args], capture_output=True, text=True, encoding="utf-8", errors="replace", **kw)


def why(r):
    """桥命令失败时它自己说的话。"""
    return r.stderr.strip() or r.stdout.strip()


def timer_add(project, session, desc, prompt, *flags, delay="1s"):
    """到点（默认一秒后）用 project 的身份叫醒 session。"""
    return run("timer", "add", "-p", project, "-s", session, "--delay", delay, "--timeout-mins", "0", *flags,
               "--desc", desc, "--prompt", prompt)


class _CurlUnixResp:
    def __init__(self, status, body):
        self.status = status
        self._body = body

    def read(self):
        return self._body


def _curl_unix_http(sock_path, method, path, body=None, headers=None, timeout=10):
    """Windows CPython builds without socket.AF_UNIX talk to Go's Unix socket via system curl.exe."""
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


class UnixHTTP(http.client.HTTPConnection):
    def __init__(self, path, timeout):
        super().__init__("localhost", timeout=timeout)
        self._path = path
        self._fallback_resp = None

    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(self.timeout)
        self.sock.connect(str(self._path))

    def request(self, method, url, body=None, headers=None, *, encode_chunked=False):
        if hasattr(socket, "AF_UNIX"):
            return super().request(method, url, body=body, headers=headers or {}, encode_chunked=encode_chunked)
        self._fallback_resp = _curl_unix_http(self._path, method, url, body=body, headers=headers, timeout=self.timeout)

    def getresponse(self):
        if self._fallback_resp is not None:
            return self._fallback_resp
        return super().getresponse()
