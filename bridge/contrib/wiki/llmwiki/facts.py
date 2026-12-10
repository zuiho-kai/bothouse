"""拆事实单元（#2727，默认关）：一段会话整理进 wiki 后，再逐句拆成「事实单元」，每个新单元找几条相近的旧单元，
让模型一次核对哪些真相关，连起来；记忆推送推出一个单元时，把连着的单元一起推（gate/ctxsvc.py _attach_links）。

为什么：LoCoMo 开精排后证据场已找回 97%，剩下的错在提炼和回答，多跳题严格只有 33%
（~/wiki/.../recall-experiments/recall-search-benchmarks.md）。Schema-Mem（arXiv 2612.03541）正对这块：
论文消融里换回话语摘要 F1 44.24→42.53，去掉模型核对链接 42.73（比不链接还低）。用户 12-10「可以」放进下一批记忆改动。

做法照原件（github.com/JiajunZhu530/Schema-Mem memory_layer.py add_note / batch_process_schemas，提示词在 fact_prompts.py）：
  1. 逐句（一条消息一句）：模型看上一句的摘要 + 这句，出关键词、一句摘要、标签（analysis_prompt）。
  2. 模型看这句 + 前 3 句 + 关键词，拆成命题（extract_propositions_prompt）；有说话人以外论元的命题才成单元
     （内容 + 谓词论元关键词 + 时间 + 标签）。
  3. 每个新单元按 α·向量相似 + (1-α)·BM25（两路各在候选池里归一）取前 LINK_K 条旧单元，只留和它有共同关键词的
     （原件 search_schema mode='process'）；这句的全部新单元连同近邻一次交模型核对，只连它挑的。
  4. 不抄原件的「合并改写」：原件核对时顺手改写新单元和近邻的内容（content_to_update、update_neighbor）。
     我们记忆不删不改（R-memory）：旧单元一个字不动；模型说新单元推翻了哪条旧的，新单元行尾追加「更正」，旧行原样留着。

存哪：wiki 顶层 facts/<年-月>.md 一行一个单元（记忆推送和事实行一起搜，同 episodes/）：
  - 2023-05-08 sid8「引文」[事实 1a2b3c4d] 内容 〔更正：之前记的「旧内容」〕
  sid8「引文」同 ingest.py 的 HAND_CITE（年份写全：LoCoMo 题问年份），推送附原对话（gate/sources.py）按它找回那句原话。
  链接、关键词、标签存 facts/units.jsonl（一行一个单元，只追加）；推送按单元编号查它。

开关：wiki 的 config.json "facts": true（默认 false）。每句话多调 2–3 次模型（论文：写入每句约 3061 token、贵约一倍），
走 forum_rules.free_ask 那条路由；向量服务（embed_svc.py /embed）地址 "facts_vector"，不给就只按 BM25 找近邻。
路由不通、回答不合格：这句不拆，记一行日志，整理照常。
"""
import hashlib
import json
import math
import re
import time
import urllib.request
from pathlib import Path

import fact_prompts as P
from episodes import messages, quote, _json  # 同一份会话文本切法、出处引文取法

DIR = "facts"
UNITS = "units.jsonl"
TAG = "[事实 "
LINK_K = 5  # 原件 link_k=5（论文实现细节：Schema Linking 和 Update 两步 k=5）
ALPHA = 0.7  # 原件 schema_alpha=0.7（论文图 3：α=0.7 最好）
PRIOR_TURNS = 3  # 原件 processed_utterance[-3:]
POOL = 50  # 向量只在 BM25 前这么多条里算（原件 process 模式也只留有共同关键词的，纯语义近邻本来就进不了）
OLD_CHARS = 80  # 更正里引旧单元内容的上限
_ID = re.compile(r"\[事实 ([0-9a-f]{8})\]")


def _ask_json(ask, prompt):
    return _json(ask(prompt))


def analyze(utt, prior, ask):
    """原件 MemoryNote.analyze_content：上一句的摘要 + 这句 → 关键词、一句摘要、标签。"""
    o = _ask_json(ask, P.ANALYSIS + "\nPrior Context: " + prior + "\nContent for Analysis: " + utt)
    kw = [str(k).strip() for k in o.get("keywords") or [] if str(k).strip()]
    tags = [str(k).strip() for k in o.get("tags") or [] if str(k).strip()]
    return kw, str(o.get("context") or "").strip(), tags


def propositions(utt, keywords, before, ask):
    """原件 extract_propositions：这句 + 前 3 句 + 关键词 → [{"statement", "predicates", "augments"}]。"""
    o = _ask_json(ask, P.PROPOSITIONS.format(context="\n".join(before), dialogue=utt,
                                              keywords=json.dumps(keywords, ensure_ascii=False)) + P.PROPOSITIONS_FORMAT)
    out = o.get("propositions") or []
    if not isinstance(out, list):
        raise ValueError("propositions is not a list")
    return [p for p in out if isinstance(p, dict)]


def _strs(x):
    if isinstance(x, str):
        return [x]
    return [str(v) for v in x or [] if str(v).strip()]


def utterances(it):
    """会话 → [(说话人, 「说话人: 正文」)]，照原件 conversation_tmp = f"{speaker}: {text}"。"""
    return [(sp, f"{sp}: {tx}") for sp, tx in messages(it["text"])]


def extract(it, ask, log=lambda m: None):
    """一段会话逐句拆单元（第 1、2 步，不连）：[(这句在会话里的序号, 这句原文, [单元])]。单元还没编号、没连。
    这句的摘要要接着给下一句用，所以同一段会话按顺序走；不同会话之间互不依赖。"""
    utts = utterances(it)
    speakers = sorted({sp for sp, _ in utts})
    prior, done, out = "", [], []
    for i, (sp, utt) in enumerate(utts):
        units = []
        try:
            kw, ctx, tags = analyze(utt, prior, ask)
            prior = ctx
            cleaned = [k for k in kw if k not in speakers]
            if cleaned:  # 原件：关键词全是说话人的句子不拆
                ents = kw if sp in kw else kw + [sp]
                seen = set()
                for p in propositions(utt, ents, done[-PRIOR_TURNS:], ask):
                    st = " ".join(_strs(p.get("statement"))).strip()
                    if not st or st in seen:
                        continue
                    seen.add(st)
                    args = [a for a in _strs(p.get("augments")) if a not in speakers]
                    if not args:  # 原件：没有说话人以外论元的命题不成单元
                        continue
                    kws = sorted(set(_strs(p.get("predicates")) + _strs(p.get("augments"))) - set(speakers))
                    who = sorted({sp} | {s for s in speakers if s in st})
                    units.append({"content": re.sub(r"\s+", " ", st), "keywords": kws, "speakers": who, "tags": tags})
        except Exception as e:  # noqa: BLE001 — 这句拆不出：跳过这句，整段照常
            log(f"facts {it['id'][:8]}#{i}: skipped ({type(e).__name__}: {str(e)[:150]})")
        done.append(utt)
        if units:
            out.append((i, utt, units))
    return out


# ---- 存储：facts/units.jsonl 一行一个单元，只追加 ----

def toks(text):
    """同 gate/wiki_search.toks：中文二字切分、英文取 >=2 字符的词、数字 >=3 位。"""
    text = text.lower()
    out = []
    for s in re.findall(r"[一-鿿]+", text):
        out += [s[i:i + 2] for i in range(len(s) - 1)]
    out += re.findall(r"[a-z][a-z0-9_.\-]{1,}|\d{3,}", text)
    return out


class Store:
    def __init__(self, wiki):
        self.dir = Path(wiki) / DIR
        self.units = []
        f = self.dir / UNITS
        if f.exists():
            for line in f.read_text(encoding="utf-8").splitlines():
                try:
                    self.units.append(json.loads(line))
                except ValueError:
                    continue
        self.by_id = {u["id"]: u for u in self.units}
        self._docs = [self._doc(u) for u in self.units]
        self._df = {}
        for d in self._docs:
            for t in set(d):
                self._df[t] = self._df.get(t, 0) + 1
        self._len = sum(len(d) for d in self._docs)
        self._vec = {}

    @staticmethod
    def _doc(u):
        return toks(" ".join(u.get("keywords") or []) + " " + u["content"])

    def bm25(self, q, k1=1.5, b=0.75):
        """原件 BM25Okapi 默认参数；返回 [(下标, 分)]，分 > 0 的。"""
        n = len(self._docs)
        if not n:
            return []
        avg = self._len / n
        qt = set(toks(q))
        out = []
        for i, d in enumerate(self._docs):
            s = 0.0
            tf = {}
            for t in d:
                if t in qt:
                    tf[t] = tf.get(t, 0) + 1
            for t, f in tf.items():
                df = self._df.get(t, 0)
                idf = math.log((n - df + 0.5) / (df + 0.5) + 1)
                s += idf * f * (k1 + 1) / (f + k1 * (1 - b + b * len(d) / avg))
            if s > 0:
                out.append((i, s))
        return out

    def neighbors(self, unit, embed=None):
        """原件 search_schema(mode='process')：α·余弦 + (1-α)·BM25，各在候选池里 min-max 归一，取前 LINK_K，
        只留和新单元有共同关键词（去掉说话人）的。"""
        q = " ".join(unit["keywords"]) + " " + unit["content"]
        pool = sorted(self.bm25(q), key=lambda x: -x[1])[:POOL]
        if not pool:
            return []
        bm = _minmax([s for _, s in pool])
        sem = [0.0] * len(pool)
        alpha = 0.0
        if embed:
            try:
                vs = self._vectors([self.units[i] for i, _ in pool] + [unit], embed)
                sem = _minmax([sum(a * b for a, b in zip(vs[-1], v)) for v in vs[:-1]])
                alpha = ALPHA
            except Exception:  # noqa: BLE001 — 向量服务不通：只用 BM25
                alpha = 0.0
        fused = sorted(range(len(pool)), key=lambda j: -(alpha * sem[j] + (1 - alpha) * bm[j]))[:LINK_K]
        mine = {k.lower() for k in unit["keywords"]} - {s.lower() for s in unit["speakers"]}
        return [self.units[pool[j][0]] for j in fused if mine & {k.lower() for k in self.units[pool[j][0]].get("keywords") or []}]

    def _vectors(self, units, embed):
        need = [u for u in units if u.get("id") not in self._vec]
        if need:
            got = embed([u["content"] for u in need])
            for u, v in zip(need, got):
                if u.get("id"):
                    self._vec[u["id"]] = v
                else:
                    u["_vec"] = v
        return [self._vec.get(u.get("id")) or u.get("_vec") for u in units]

    def add(self, u):
        self.units.append(u)
        self.by_id[u["id"]] = u
        d = self._doc(u)
        self._docs.append(d)
        for t in set(d):
            self._df[t] = self._df.get(t, 0) + 1
        self._len += len(d)


def _minmax(xs):
    if not xs:
        return []
    lo, hi = min(xs), max(xs)
    return [1.0 if hi == lo else (x - lo) / (hi - lo) for x in xs]


def link(units, store, ask, embed=None):
    """这句的全部新单元连同各自近邻一次交模型（原件 batch_process_schemas 的输入写法）：
    返回每个单元的 (相连的旧单元编号, 被它更正的旧单元编号)。没有近邻的单元不问。"""
    near = [store.neighbors(u, embed) for u in units]
    todo = [i for i, n in enumerate(near) if n]
    out = [([], []) for _ in units]
    if not todo:
        return out
    text = ""
    for k, i in enumerate(todo):
        u = units[i]
        nb = "".join(f"  Neighbor {j}: content='{n['content']}', keywords={n.get('keywords') or []}\n"
                     for j, n in enumerate(near[i]))
        text += f"""
--- Memory {k} ---
Time: {u['time']}
Content: {u['content']}
Keywords: {u['keywords']}
Neighbors ({len(near[i])}):
{nb}
"""
    o = _ask_json(ask, P.LINK.format(batch_memories=text, num_memories=len(todo)))
    for d in o.get("decisions") or []:
        try:
            k = int(d.get("memory_index"))
        except (TypeError, ValueError):
            continue
        if not 0 <= k < len(todo):
            continue
        nb = near[todo[k]]

        def pick(key):
            got = []
            for x in d.get(key) or []:
                try:
                    j = int(x)
                except (TypeError, ValueError):
                    continue
                if 0 <= j < len(nb) and nb[j]["id"] not in got:
                    got.append(nb[j]["id"])
            return got
        fix = pick("corrects")
        out[todo[k]] = (sorted(set(pick("suggested_connections")) | set(fix)), fix)
    return out


def unit_id(it, i, content):
    return hashlib.sha1(f"{it['id']}\0{i}\0{content}".encode()).hexdigest()[:8]


def line_of(u, store):
    fix = "".join(f" 〔更正：之前记的「{store.by_id[x]['content'][:OLD_CHARS]}」〕" for x in u.get("corrects") or []
                  if x in store.by_id)
    return f"- {u['cite']} {TAG}{u['id']}] {u['content']}{fix}"


def write(store, rows):
    """新单元追加进 units.jsonl 和 facts/<年-月>.md；旧行一个字不动。返回写过的相对路径。"""
    if not rows:
        return []
    store.dir.mkdir(parents=True, exist_ok=True)
    pages = {}
    for u in rows:
        pages.setdefault(f"{DIR}/{u['time'][:7]}.md", []).append(line_of(u, store))
    with open(store.dir / UNITS, "a", encoding="utf-8") as f:
        for u in rows:
            f.write(json.dumps({k: v for k, v in u.items() if not k.startswith("_")}, ensure_ascii=False) + "\n")
    for rel, lines in pages.items():
        with open(store.dir.parent / rel, "a", encoding="utf-8") as f:
            f.write("\n".join(lines) + "\n")
    return sorted(pages) + [f"{DIR}/{UNITS}"]


def link_session(it, extracted, store, ask, embed=None, log=lambda m: None):
    """第 3 步：按句子顺序给单元编号、找近邻、核对链接，加进 store（后面的句子能连到前面的）。返回这段会话的新单元。"""
    day = it["date"]
    rows = []
    for i, utt, units in extracted:
        q = quote([("", utt.split(": ", 1)[-1])])
        cite = f"{day} {it['id'][:8]}「{q}」" if q else day
        for u in units:
            u.update(id=unit_id(it, i, u["content"]), time=day, cite=cite, links=[], corrects=[])
        try:
            got = link(units, store, ask, embed)
        except Exception as e:  # noqa: BLE001 — 核对不出：这句的单元照存，不连
            log(f"facts {it['id'][:8]}#{i}: link skipped ({type(e).__name__}: {str(e)[:150]})")
            got = [([], [])] * len(units)
        for u, (ln, fix) in zip(units, got):
            u["links"], u["corrects"] = ln, fix
            if u["id"] in store.by_id:  # 同一段会话重跑：同句同内容不重复记
                continue
            store.add(u)
            rows.append(u)
    return rows


def embedder(url, timeout=30):
    """embed_svc.py 的 /embed：[文本] → [单位向量]。url 空 = 不用向量。"""
    if not url:
        return None
    url = url.rstrip("/")

    def embed(texts):
        req = urllib.request.Request(url + "/embed", json.dumps({"texts": texts}, ensure_ascii=False).encode(),
                                     {"Content-Type": "application/json"})
        opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        with opener.open(req, timeout=timeout) as r:
            return json.loads(r.read())["vecs"]
    return embed


def run(wiki, items, ask, log, embed=None):
    """整理通过的会话逐句拆单元、连好，追加进 wiki/facts/；返回写过的相对路径。一句失败只跳过这句。"""
    store = Store(wiki)
    files = set()
    for it in items:
        t0 = time.time()
        rows = link_session(it, extract(it, ask, log), store, ask, embed, log)
        files.update(write(store, rows))
        log(f"facts {it['id'][:8]}: {len(rows)} units, {sum(bool(u['links']) for u in rows)} linked, "
            f"{time.time() - t0:.0f}s")
    return sorted(files)


# ---- 推送读：编号 → 单元、反向链接（gate 也照这个读法，见 ctxsvc._fact_links） ----

def unit_of_line(line):
    m = _ID.search(line or "")
    return m.group(1) if m else None
