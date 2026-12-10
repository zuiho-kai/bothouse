"""记忆推送向量一路的服务（vector_search.py 调它）：Qwen3-Embedding 把 wiki 每行和这轮的话转成向量，按余弦相似度排。

要带 torch、transformers、numpy 的 Python（gate 自己的 Python 不用装这些）：
    pip install torch transformers numpy
    python3 embed_svc.py            # 地址见下面 PORT，模型默认 Qwen/Qwen3-Embedding-0.6B（第一次自动下载）
再在 bothouse 配置里打开：[gate] vector = true（服务地址不是默认的再写 vector_url）。
环境变量：EMBED_MODEL（模型名或本地目录）、EMBED_PORT、EMBED_DIR（向量表存哪，默认本文件旁的 vec/）、
EMBED_IDLE（空闲多少秒卸载模型，0 = 不卸）、EMBED_MAX_MB（进程内存上限，0 = 不限）。

长期跑不涨内存（用户 11-27「搞一个内存限制…长期这样搞的话，我怕他会炸」）：
- 空闲卸载：模型空闲 EMBED_IDLE 秒就卸掉、还回显存，下次查询再加载（实测冷加载约 1.6 秒）；向量表留着（约 0.1GB）。
  照 Ollama（docs/faq.mdx「By default models are kept in memory for 5 minutes before being unloaded」，OLLAMA_KEEP_ALIVE 可改）
  和 qmd（README「Embedding/reranking contexts are disposed after 5 min idle and transparently recreated on the next request」）。
- 内存上限：每 10 秒量一次本进程内存，超了先卸模型、清显存缓存；还超就退出，由守护（launchd KeepAlive / systemd Restart）拉起。
  它是独立进程，回收它不影响 gate：这期间 gate 只用关键词推。
- 每算完一批清 MPS/CUDA 缓存：长度不同的批次各开一块缓存不还，是 rerank_svc 11-14 涨到 89G 的原因。

    POST /sync   {"table": 名, "rows": {键: 文本, ...}}  → {"ok": true, "n": 现有行数, "todo": 待算行数}
                 只算新键、删掉 rows 里没有的键；在后台算，算完存盘（重启不重算）。
    POST /search {"table": 名, "q": 这轮的话, "k": 取前几行}  → {"ready": true, "ids": [键, ...], "model": 名}
                 表还没建完回 {"ready": false}。
    POST /warm   {"embed": true, "rerank": true}  → {"embed": 已加载, "rerank": 已加载, "mem_mb": 进程内存}
                 先把模型加载好（gate 启动时 ctxsvc 调，#2442）：不然空闲卸载后第一轮要等冷加载，超了精排限时就退回关键词顺序。
                 带 "wait": false 不等：立刻回现在加载着没有，没加载的在后台开始加载（ctxsvc 每轮问一次，冷的这轮就不用向量和精排）。
    POST /rerank {"q": 这轮的话, "docs": [行, ...]}  → {"s": [每行分数, ...], "model": 名}
                 精排（[gate] rerank = true 时 ctxsvc 调）：交叉编码器给候选行打分，ctxsvc 按分重排。
                 模型 EMBED_RERANK_MODEL，默认 BAAI/bge-reranker-v2-m3（#2423 LoCoMo 实测：关键词+向量前 30 → 它重排取前 10，
                 1540 题严格 50.1%→64.4%）；第一次调才加载，和向量模型一起空闲卸载、受内存上限管。

做法照模型卡和离线实验 gen-memory/amr/v5/run.py：查询前加任务说明，取最后一个 token 的隐层，归一化。
离线实验实测（Mac Studio，0.6B）：2.67 万行建表 192 秒、表 109MB、每句查询中位 21ms、进程约 1.7GB。
"""
import gc, json, os, subprocess, sys, threading, time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

# 本文件和 gate 放在一个目录，gate 的 filelock.py 会顶掉 transformers 要的同名库（11-27 实测 ImportError）：先把本目录移出导入路径
_HERE = Path(__file__).resolve().parent
sys.path[:] = [p for p in sys.path if Path(p or ".").resolve() != _HERE]

import numpy as np
import torch
from transformers import AutoModel, AutoModelForSequenceClassification, AutoTokenizer

MODEL = os.environ.get("EMBED_MODEL") or "Qwen/Qwen3-Embedding-0.6B"  # 来源：用户 11-27 认可「换成 0.6B 效果没掉」
PORT = int(os.environ.get("EMBED_PORT") or 9931)  # 来源：沿用 gate 默认 9930（gate.py），取紧挨着的下一个；同 config [gate] vector_url 默认
DIR = Path(os.environ.get("EMBED_DIR") or _HERE / "vec")
RR_MODEL = os.environ.get("EMBED_RERANK_MODEL") or "BAAI/bge-reranker-v2-m3"  # 来源：#2423 LoCoMo 全量实测用的精排模型
RR_MAX_TOK = 512  # 来源：bge-reranker-v2-m3 模型卡示例 max_length=512
# 模型卡要求按任务写一句说明，加在查询前；被检索的行不加（同离线实验 run.py）
INS = "Instruct: Given a user request to an AI assistant, retrieve memory notes that help answer it\nQuery: "
BATCH, MAX_TOK, Q_CHARS = 64, 2048, 2000  # 来源：离线实验 run.py 的同名设置
DEV = "mps" if torch.backends.mps.is_available() else "cuda" if torch.cuda.is_available() else "cpu"
IDLE = float(os.environ.get("EMBED_IDLE") or 300)  # 来源：Ollama 默认 keep_alive 5 分钟（docs/faq.mdx），qmd 同为空闲 5 分钟释放
# 来源：#2442 隔离实测（Mac MPS）向量和精排两个模型都加载、各跑一次查询，进程 4.2–4.4GB；取约两倍。
# 原值 4096 是只有向量模型时定的（峰值约 1.7GB），#2428 加了精排后两模型一加载就超，10 秒内被卸，下一轮又冷加载。
MAX_MB = float(os.environ.get("EMBED_MAX_MB") or 8192)
CHECK = 10  # 秒：多久量一次内存、看一次空闲；来源：同 IDLE 比够细（5 分钟里看 30 次），ps 一次几毫秒

tok = AutoTokenizer.from_pretrained(MODEL, padding_side="left")
model, _used = None, time.time()
rr_tok, rr_model = None, None  # 精排模型：第一次 /rerank 才加载（只开向量一路的不占这份内存）
_model = threading.Lock()  # 模型一次只跑一批：查询插在建表的两批之间；加载、卸载也在这把锁里


def _free():
    gc.collect()
    if DEV == "mps":
        torch.mps.empty_cache()
    elif DEV == "cuda":
        torch.cuda.empty_cache()


def _load():
    """锁内调：模型没加载就加载。"""
    global model, _used
    if model is None:
        t0 = time.time()
        model = AutoModel.from_pretrained(MODEL, torch_dtype=torch.float32 if DEV == "cpu" else torch.bfloat16).to(DEV).eval()
        print(f"embed_svc: loaded {MODEL} in {time.time() - t0:.1f}s", flush=True)
    _used = time.time()
    return model


def _load_rr():
    """锁内调：精排模型没加载就加载。"""
    global rr_tok, rr_model, _used
    if rr_model is None:
        t0 = time.time()
        rr_tok = rr_tok or AutoTokenizer.from_pretrained(RR_MODEL)
        rr_model = AutoModelForSequenceClassification.from_pretrained(
            RR_MODEL, torch_dtype=torch.float32 if DEV == "cpu" else torch.float16).to(DEV).eval()
        print(f"embed_svc: loaded {RR_MODEL} in {time.time() - t0:.1f}s", flush=True)
    _used = time.time()
    return rr_model


def rerank(q, docs):
    """每行一个分数（模型原始 logit，越大越相关），顺序同 docs；做法照离线实验 locomo-2409/run.py Ret.search。"""
    if not docs:
        return {"s": [], "model": RR_MODEL}
    with _model, torch.no_grad():
        m = _load_rr()
        b = rr_tok([[q[:Q_CHARS], d] for d in docs], padding=True, truncation=True, max_length=RR_MAX_TOK,
                   return_tensors="pt").to(DEV)
        s = m(**b).logits.view(-1).float().cpu().tolist()
        del b
        _free()
    return {"s": s, "model": RR_MODEL}


_bg_warm = threading.Lock()  # 后台加载一次只起一个


def warm_nowait(embed, rr):
    """立刻回要的模型现在加载着没有；没加载的在后台开始加载（#2442 打回：冷态这轮不能等加载，
    等了整块推送超时被丢，比不用精排还差）。都加载着就只把空闲计时清零。"""
    global _used
    have = {"embed": model is not None, "rerank": rr_model is not None}
    if (embed and not have["embed"]) or (rr and not have["rerank"]):
        if _bg_warm.acquire(blocking=False):
            def run():
                try:
                    warm(embed, rr)
                finally:
                    _bg_warm.release()
            threading.Thread(target=run, daemon=True).start()
    else:
        _used = time.time()
    return have


def warm(embed, rr):
    """把要的模型加载好，回现在各自加载着没有。刚加载的先空跑一句：MPS 第一次推理要编译算子，
    不空跑的话这份开销落到会话第一轮（#2442 实测冷态首轮 3.7 秒、整块超时被丢，热态 0.4–1.0 秒）。"""
    cold = embed and model is None, rr and rr_model is None
    if cold[0]:
        enc([INS + "warm"])
    if cold[1]:
        rerank("warm", ["warm"])
    with _model:
        if embed:
            _load()
        if rr:
            _load_rr()
        return {"embed": model is not None, "rerank": rr_model is not None, "mem_mb": round(mem_mb())}


def unload(why):
    global model, rr_model
    with _model:
        if model is None and rr_model is None:
            return
        model, rr_model = None, None
        _free()
    print(f"embed_svc: unloaded model ({why}), memory {mem_mb():.0f}MB", flush=True)


def mem_mb():
    """本进程占的内存（MB）：常驻内存 + MPS 驱动占的显存（Mac 上统一内存，常驻里不全算它）。"""
    try:
        if sys.platform == "linux":
            rss = int(open("/proc/self/statm").read().split()[1]) * os.sysconf("SC_PAGE_SIZE") / 2**20
        else:
            rss = int(subprocess.run(["ps", "-o", "rss=", "-p", str(os.getpid())], capture_output=True, text=True).stdout) / 1024
    except (OSError, ValueError):
        return 0.0
    return rss + (torch.mps.driver_allocated_memory() / 2**20 if DEV == "mps" else 0)


def _watch():
    while True:
        time.sleep(CHECK)
        if (model is not None or rr_model is not None) and IDLE > 0 and time.time() - _used >= IDLE:
            unload(f"idle {IDLE:.0f}s")
        if MAX_MB > 0 and mem_mb() > MAX_MB:
            unload(f"over {MAX_MB:.0f}MB")
            m = mem_mb()
            if m > MAX_MB:  # 卸了模型还超：只剩重启能还内存，守护会拉起，向量表从盘上读回
                print(f"embed_svc: still {m:.0f}MB > {MAX_MB:.0f}MB after unloading, exiting for a restart", flush=True)
                os._exit(75)


def enc(texts):
    out = None
    order = np.argsort([len(t) for t in texts])
    for s in range(0, len(texts), BATCH):
        ix = order[s:s + BATCH]
        with _model, torch.no_grad():
            m = _load()
            if out is None:
                out = np.zeros((len(texts), m.config.hidden_size), np.float32)
            b = tok([texts[i] for i in ix], padding=True, truncation=True, max_length=MAX_TOK, return_tensors="pt").to(DEV)
            out[ix] = torch.nn.functional.normalize(m(**b).last_hidden_state[:, -1].float(), dim=-1).cpu().numpy()
            del b
            _free()
    return out


class Table:
    def __init__(self, name):
        self.name, self.lock, self.busy = name, threading.Lock(), False
        self.keys, self.E, self.ready, self.todo = [], np.zeros((0, 0), np.float32), False, 0
        f = DIR / f"{name}.npz"
        if f.exists():
            try:
                z = np.load(f)
                if str(z["model"]) == MODEL:  # 换了模型：整表重算
                    self.keys, self.E, self.ready = list(z["keys"]), z["E"], True
            except Exception:  # 存盘坏了：整表重算
                pass

    def sync(self, rows):
        with self.lock:
            have = set(self.keys)
            new = [k for k in rows if k not in have]
            gone = have - set(rows)
            self.todo = len(new)
            if (new or gone or not self.ready) and not self.busy:
                self.busy = True
                threading.Thread(target=self._build, args=(rows, new), daemon=True).start()
            return {"ok": True, "n": len(self.keys), "todo": self.todo}

    def _build(self, rows, new):
        try:
            E_new = enc([rows[k] for k in new]) if new else np.zeros((0, self.E.shape[1]), np.float32)
            _free()
            with self.lock:
                pos = {k: i for i, k in enumerate(self.keys)}
                keep = [k for k in self.keys if k in rows]
                keys = keep + new
                E = np.concatenate([self.E[[pos[k] for k in keep]], E_new]) if keep else E_new
                self.keys, self.E, self.ready, self.todo = keys, E, True, 0
            DIR.mkdir(parents=True, exist_ok=True)
            tmp = DIR / f"{self.name}.tmp.npz"
            np.savez(tmp, keys=np.array(keys), E=E, model=np.array(MODEL))
            os.replace(tmp, DIR / f"{self.name}.npz")
        finally:
            with self.lock:
                self.busy = False

    def search(self, q, k):
        with self.lock:
            if not self.ready or not self.keys:
                return {"ready": False}
            keys, E = self.keys, self.E
        cos = E @ enc([INS + q[:Q_CHARS]])[0]
        top = np.argsort(-cos)[:k]
        return {"ready": True, "ids": [keys[i] for i in top], "model": MODEL}


_tables, _tables_lock = {}, threading.Lock()


def get(name):
    with _tables_lock:
        if name not in _tables:
            _tables[name] = Table(name)
        return _tables[name]


class H(BaseHTTPRequestHandler):
    def do_POST(self):
        try:
            req = json.loads(self.rfile.read(int(self.headers.get("Content-Length") or 0)))
            if self.path == "/warm":
                out = (warm if req.get("wait", True) else warm_nowait)(bool(req.get("embed")), bool(req.get("rerank")))
            elif self.path == "/rerank":
                out = rerank(str(req.get("q") or ""), [str(d) for d in req.get("docs") or ()])
            elif self.path == "/sync":
                out = get(str(req["table"])).sync(req["rows"])
            elif self.path == "/search":
                out = get(str(req["table"])).search(str(req.get("q") or ""), int(req["k"]))
            elif self.path == "/embed":  # 拆事实单元（wiki 程序 facts.py，#2727）找近邻：几条文本 → 单位向量（文档写法，不加查询指令）
                out = {"vecs": enc([str(t) for t in req.get("texts") or ()]).tolist() if req.get("texts") else [], "model": MODEL}
            else:
                self.send_error(404)
                return
            b, code = json.dumps(out).encode(), 200
        except Exception as e:
            b, code = json.dumps({"error": str(e)}).encode(), 400
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(b)))
        self.end_headers()
        self.wfile.write(b)

    def log_message(self, *a):
        pass


if __name__ == "__main__":
    print(f"embed_svc: {MODEL} on {DEV}, 127.0.0.1:{PORT}, unload after {IDLE:.0f}s idle, memory cap {MAX_MB:.0f}MB", flush=True)
    threading.Thread(target=_watch, daemon=True).start()
    ThreadingHTTPServer(("127.0.0.1", PORT), H).serve_forever()
