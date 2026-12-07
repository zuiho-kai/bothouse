"""jev / 任意 OpenAI 兼容模型当打分器：一次只要 1 个 token，读 top_logprobs 里几个选项的概率。

接口和 scorer.py 的本地 Qwen 打分器一样（prepare → task.score → Score），gate.py 按这个顺序选：
  1. <GATE_SETUP_DIR>/jev.json（安装向导写的；logprobs 测试没过的不用）→ RemoteScorer
  2. 显式设了 GATE_MODEL → 本机 scorer.Scorer（不设就不用，不自动下载）
  3. 都没有 → gate 启动时报错退出，提示去向导填 jev
不打日志、不记 key。
"""
import http.client, io, json, math, os, re, ssl, threading, time, urllib.error, urllib.parse, urllib.request
from dataclasses import dataclass
from pathlib import Path


@dataclass
class Score:  # 和 scorer.Score 同字段
    choice: int
    probs: list
    logprobs: list
    option_mass: float
    cached_tokens: int
    input_tokens: int
    ms: float


def load_jev(path, require_logprobs=True):
    """读向导写的 jev.json；没有、没 url、或测试时没拿到概率 → None。"""
    try:
        j = json.loads(Path(path).expanduser().read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return None
    if not j.get("url") or (require_logprobs and not j.get("logprobs")):
        return None
    return j


# OpenAI 接口 top_logprobs 的上限是 20（来源：OpenAI chat completions 文档）；选项要落在前 20 个候选里才读得到。
TOP_LOGPROBS = 20
# 来源：沿用 cc-connect gate_timeout_ms 默认 3000ms（core/gate.go SetGate），打分要比它快才有意义。
TIMEOUT_S = 2.5

# 空闲长连接保活上限：短于常见反代 60s idle timeout，避免撞半开连接。
POOL_MAX_IDLE = 4
POOL_IDLE_TTL_S = 55.0

# 服务在 400 里写明的 top_logprobs 上限（mlx_lm.server："top_logprobs must be at most 11"）。
TOP_LIMIT = re.compile(r"top_logprobs[^0-9]*(?:at most|<=|maximum(?: of)?|max(?:imum)?)\s*(\d+)", re.I)


class _KeepAliveResponse(io.BytesIO):
    """Wrap raw response bytes with context-manager API compatible with urllib.request.urlopen."""
    def __enter__(self):
        return self

    def __exit__(self, *a):
        return False


class _KeepAlivePool:
    """Thread-safe HTTP/HTTPS 1.1 Keep-Alive connection pool using stdlib http.client only.

    Eliminates repeated TCP + TLS handshakes on every gate scoring call while keeping
    zero third-party dependencies. Falls back to urllib.request.urlopen if a proxy is
    configured for the target scheme.
    """
    def __init__(self, url, max_idle=POOL_MAX_IDLE, idle_ttl=POOL_IDLE_TTL_S):
        parsed = urllib.parse.urlsplit(url)
        self.scheme = parsed.scheme.lower()
        self.host = parsed.hostname or ""
        self.port = parsed.port or (443 if self.scheme == "https" else 80)
        self.path = parsed.path or "/"
        if parsed.query:
            self.path += "?" + parsed.query
        self.max_idle = max_idle
        self.idle_ttl = idle_ttl
        self._lock = threading.Lock()
        self._idle = []  # [(conn, last_used_monotonic), ...]
        self._ssl_ctx = ssl.create_default_context() if self.scheme == "https" else None

    def _has_proxy(self):
        if self.scheme not in ("http", "https"):
            return True
        proxies = urllib.request.getproxies()
        return bool(proxies.get(self.scheme) or proxies.get("all"))

    def _new_conn(self, timeout):
        if self.scheme == "https":
            return http.client.HTTPSConnection(self.host, self.port, timeout=timeout, context=self._ssl_ctx)
        return http.client.HTTPConnection(self.host, self.port, timeout=timeout)

    def _acquire(self, timeout):
        now = time.monotonic()
        stale = []
        chosen = None
        with self._lock:
            while self._idle:
                conn, ts = self._idle.pop()
                if now - ts <= self.idle_ttl and conn.sock is not None:
                    chosen = conn
                    break
                stale.append(conn)
        for conn in stale:
            try:
                conn.close()
            except Exception:
                pass
        if chosen is not None:
            chosen.timeout = timeout
            try:
                if chosen.sock is not None:
                    chosen.sock.settimeout(timeout)
            except OSError:
                try:
                    chosen.close()
                except Exception:
                    pass
                return self._new_conn(timeout), False
            return chosen, True
        return self._new_conn(timeout), False

    def _release(self, conn):
        now = time.monotonic()
        drop = None
        with self._lock:
            if len(self._idle) >= self.max_idle:
                drop = self._idle.pop(0)[0]
            self._idle.append((conn, now))
        if drop is not None:
            try:
                drop.close()
            except Exception:
                pass

    def close_all(self):
        with self._lock:
            conns = [c for c, _ in self._idle]
            self._idle.clear()
        for c in conns:
            try:
                c.close()
            except Exception:
                pass

    def __call__(self, req, timeout=TIMEOUT_S):
        if self._has_proxy():
            return urllib.request.urlopen(req, timeout=timeout)
        headers = dict(req.header_items())
        headers.setdefault("Connection", "keep-alive")
        body = req.data or b""
        for attempt in range(2):
            conn, reused = self._acquire(timeout)
            try:
                conn.request("POST", self.path, body=body, headers=headers)
                resp = conn.getresponse()
                data = resp.read()
                status, reason = resp.status, resp.reason
                will_close = resp.will_close
            except (http.client.HTTPException, OSError) as e:
                try:
                    conn.close()
                except Exception:
                    pass
                # A timeout means the server is slow, not that the socket went stale: retrying would
                # double the wait past gate_timeout_ms, so only retry on a dropped keep-alive socket.
                if reused and attempt == 0 and not isinstance(e, TimeoutError):
                    # Stale keep-alive socket closed by server: retry once on a fresh connection.
                    continue
                raise
            if will_close:
                try:
                    conn.close()
                except Exception:
                    pass
            else:
                self._release(conn)
            if status >= 400:
                raise urllib.error.HTTPError(req.full_url, status, reason, resp.headers, io.BytesIO(data))
            return _KeepAliveResponse(data)
        raise http.client.RemoteDisconnected("keep-alive retry exhausted")


_POOL_LOCK = threading.Lock()
_POOLS = {}


def pool_for(url):
    """Return a shared thread-safe _KeepAlivePool instance keyed by endpoint URL."""
    with _POOL_LOCK:
        pool = _POOLS.get(url)
        if pool is None:
            pool = _KeepAlivePool(url)
            _POOLS[url] = pool
        return pool


def chat_completions_request(url, payload, api_key="", no_thinking=True):
    """Build an OpenAI-compatible JSON POST Request, injecting enable_thinking=false when needed."""
    body = dict(payload)
    if no_thinking:
        body["chat_template_kwargs"] = {"enable_thinking": False}
    headers = {"Content-Type": "application/json"}
    if api_key:
        headers["Authorization"] = "Bearer " + api_key
    return urllib.request.Request(url, json.dumps(body, ensure_ascii=False).encode(), headers)


def open_chat_completions(url, payload, api_key="", no_thinking=True, timeout=TIMEOUT_S, opener=None):
    """Send an OpenAI-compatible chat/completions request over the shared keep-alive pool."""
    req = chat_completions_request(url, payload, api_key=api_key, no_thinking=no_thinking)
    return (opener or pool_for(url))(req, timeout=timeout)


class RemoteScorer:
    def __init__(self, jev, opener=None):
        self.url = jev["url"].rstrip("/") + "/chat/completions"
        self.key, self.model = jev.get("api_key", ""), jev.get("model", "")
        self._pool = pool_for(self.url) if opener is None else None
        self.open = self._pool if opener is None else opener
        # 安装向导测试时找到的请求参数（jev.json），和 cc-connect 的 TestJevEndpoint 一致：
        # top_logprobs 用服务允许的数；no_thinking = 传 chat_template_kwargs enable_thinking=false，
        # Qwen3 类模板否则先出 <think>，第一个 token 不是选项。
        self.top = int(jev.get("top_logprobs") or TOP_LOGPROBS)
        self.no_thinking = bool(jev.get("no_thinking", True))

    def adjust(self, err_body):
        """服务回 400 并说明了原因时调整参数，返回是否值得重试。"""
        m = TOP_LIMIT.search(err_body)
        if m and 0 < int(m.group(1)) < self.top:
            self.top = int(m.group(1))
            return True
        if self.no_thinking and "chat_template_kwargs" in err_body:
            self.no_thinking = False
            return True
        return False

    def prepare(self, prefix, options, prefill=""):
        return RemoteTask(self, prefix, list(options), prefill)


class RemoteTask:
    def __init__(self, s, prefix, options, prefill):
        self.s, self.prefix, self.options, self.prefill = s, prefix, options, prefill

    def score(self, text):
        t = time.perf_counter()
        for _ in range(3):  # 最多按服务的 400 说明调整两次（上限、chat_template_kwargs）
            body = {"model": self.s.model, "max_tokens": 1, "temperature": 0, "logprobs": True, "top_logprobs": self.s.top,
                    "messages": [{"role": "user", "content": self.prefix + text + "\n" + self.prefill}]}
            req = chat_completions_request(self.s.url, body, api_key=self.s.key, no_thinking=self.s.no_thinking)
            try:
                with self.s.open(req, timeout=TIMEOUT_S) as r:
                    out = json.loads(r.read())
                top = out["choices"][0]["logprobs"]["content"][0]["top_logprobs"]
                break
            except urllib.error.HTTPError as e:
                detail = e.read().decode("utf-8", "replace") if e.code == 400 else ""
                if e.code == 400 and self.s.adjust(detail):
                    continue
                raise ValueError(f"jev: HTTP {e.code}") from None
            except Exception as e:  # 网络、超时、没给概率：交给 gate 的出错路径
                raise ValueError(f"jev: {type(e).__name__}") from None
        else:
            raise ValueError("jev: 服务一直拒绝请求")
        best = {}
        for c in top:
            tok = c.get("token", "").strip()
            if tok in self.options and tok not in best:
                best[tok] = c["logprob"]
        if not best:
            raise ValueError("jev: 前几个候选里没有选项")
        lps = [best.get(o, -1e9) for o in self.options]
        mass = sum(math.exp(x) for x in lps)
        probs = [round(math.exp(x) / mass, 3) for x in lps]
        return Score(choice=max(range(len(probs)), key=probs.__getitem__), probs=probs, logprobs=[round(x, 4) for x in lps],
                     option_mass=round(mass, 3), cached_tokens=0, input_tokens=0, ms=round((time.perf_counter() - t) * 1000, 1))
