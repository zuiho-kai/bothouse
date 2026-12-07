#!/usr/bin/env python3
"""成品活的交付记录：先交一小段样，用户认了才铺开整版；认过的那份记下来，以后不许动（#1904）。

用户原话（2026-11-23）：「先交一小段让你点头，你认了才铺开整版。……你点过头的东西记下来，新会话也自动带上，不许改动。」

每件成品活一份 <任务板目录>/deliver/<编号>.json（任务板目录 = board.py 的 DIR）。格式是定死的，桥每轮注入认可记录、
交付前的对照件检查都读它，改字段前先和读的一方对齐：
  {"id": "1904", "title": "活名", "chat": "discord:<频道id>",          # chat = 任务板条目所属频道（board.channel_of）
   "stage": "样" | "全量",
   "product": "<当前成品路径或链接>", "refs": ["<原件路径或链接>", ...],
   "approvals": [{"file": "<认可的那份>", "sha256": "<文件指纹，链接则空>", "quote": "<用户原话>", "at": "<ISO 时间>",
                  "locked": ["<不许动的部分>", ...]}],
   "compares":  [{"product": "<成品>", "sha256": "<成品指纹>", "against": "<原件或认可样>",
                  "diffs": ["差别1", "差别2", "差别3"], "at": "<ISO 时间>"}]}
最新认可 = approvals 最后一条。进「全量」要求 approvals 非空。

写：board stage / board approve / board compare（board.py 调本文件的 cli）。
approvals 只能往后追加：save 发现盘上已有的认可记录被改或被删就拒绝，本文件也不提供改、删认可的入口。

对照件（用户 2026-11-23 认可的做法：「交之前，由一个只拿到你原话和原件的新人，把成品和原件并排比一遍，写出最大的三处差别，
跟成品一起交给你。」）：
- compare（board compare <编号>）：起一个不带工具、不读设置的干净模型（claude -p），只喂用户原话、原件或最新认可样、成品，
  让它写最大的三处差别，带成品指纹记进 compares。
- exit_check：交给用户的出口共用的判断（hooks/deliver-check.py 的 bothouse send 带附件、lead/ws-pass 放行都调它）：
  登记过的成品有原件或认可样，却没有和现在这份指纹一致的对照件 → 拦；没有原件也没有认可样 → 只许带一句问话。
  #2178：知道是哪件活（ws-pass 给 nid）时，交接写了「原件」节（照原片、原文做，不是照现成代码改）也要查，没登记也拦；
  登记的原件不在本机、或原件会动却只登记了图（如 #2172 只有一张手法总表、原片在卡死的存储盒里），也拦，先把原片取回本机。
"""
import base64, hashlib, json, os, re, shutil, subprocess, sys, tempfile
from contextlib import contextmanager, suppress
from datetime import datetime
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import filelock  # noqa: E402

STAGES = ("样", "全量")


class Refused(Exception):
    """这一步不做，str(e) 是给人看的一句原因。"""


def _board():
    import board  # 用到才载：board.py 直接当脚本跑时本文件是被它载进来的，顶层互相 import 会绕圈
    return board


def _dir():
    return _board().DIR / "deliver"


def path(nid):
    return _dir() / f"{int(str(nid).lstrip('#'))}.json"


@contextmanager
def _locked():
    # 自己一把锁，不用 board.lock：持锁时还要读任务板（board._read 自己会去拿 board.lock，同进程再拿一次会卡死）
    _dir().mkdir(parents=True, exist_ok=True)
    with open(_dir() / "deliver.lock", "w") as lk:
        filelock.lock(lk)
        yield


def _now():
    return datetime.now().astimezone().isoformat(timespec="seconds")


def _is_link(s):
    return "://" in str(s or "")


def _norm(s):
    """本地有的文件记绝对路径（读的一方不在同一个目录里跑），链接和别的写法原样留。"""
    s = str(s or "").strip()
    if not s or _is_link(s):
        return s
    p = Path(s).expanduser()
    return str(p.resolve()) if p.exists() else s


def sha256_of(s):
    """本地文件的指纹；链接、不存在的路径、目录返回空串。"""
    if _is_link(s):
        return ""
    p = Path(str(s or "")).expanduser()
    if not p.is_file():
        return ""
    h = hashlib.sha256()
    with open(p, "rb") as fh:
        for chunk in iter(lambda: fh.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def _read(nid):
    try:
        return json.loads(path(nid).read_text(encoding="utf-8"))
    except FileNotFoundError:
        return None
    except ValueError:
        raise Refused(f"交付记录 {path(nid)} 读不出来（不是合法 JSON），先看一眼这个文件，没动它")


def load(nid):
    """编号 nid 的交付记录；没登记过返回 None。"""
    return _read(nid)


def latest_approval(rec):
    """最新一次认可（approvals 最后一条）；rec 可以是记录或编号。没有返回 None。"""
    if not isinstance(rec, dict):
        rec = load(rec)
    got = (rec or {}).get("approvals") or []
    return got[-1] if got else None


def _save_locked(rec):
    old = _read(rec["id"])
    was = (old or {}).get("approvals") or []
    if rec.get("approvals", [])[:len(was)] != was:
        raise Refused(f"#{rec['id']} 用户认可过的记录不能改、不能删，只能往后追加；没写")
    target = path(rec["id"])
    fd, tmp = tempfile.mkstemp(prefix=target.stem + ".", suffix=".tmp", dir=str(target.parent))
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as fh:
            fh.write(json.dumps(rec, ensure_ascii=False, indent=2) + "\n")
        with suppress(OSError):
            os.chmod(tmp, _board()._default_file_mode())  # mkstemp 建的是 0600，别的角色和桥也要读
        _board()._replace_with_retry(tmp, target)
    except BaseException:
        with suppress(OSError):
            os.unlink(tmp)
        raise
    return rec


def save(rec):
    """整份原子写回；盘上已有的认可记录被改或被删就拒绝（Refused）。"""
    with _locked():
        return _save_locked(rec)


def _new(nid):
    b = _board()
    it = b.item_by_id(nid)
    if not it:
        raise Refused(f"没有 #{nid}，先跑 board 看编号")
    return {"id": str(it["id"]), "title": b.short(it), "chat": b.channel_of(it), "stage": "样",
            "product": "", "refs": [], "approvals": [], "compares": []}


def _change(nid, fn):
    """读（没有就照任务板条目新建）→ fn 改 → 写，整段在一把锁里。"""
    nid = int(str(nid).lstrip("#"))
    with _locked():
        rec = _read(nid) or _new(nid)
        fn(rec)
        return _save_locked(rec)


def set_stage(nid, stage, product=None, refs=None):
    """切到「样」或「全量」；product、refs 给了才改（refs 给了就整份换成这次给的）。
    进「全量」时还没有用户认可记录就拒绝（Refused），记录不动。"""
    if stage not in STAGES:
        raise Refused(f"阶段只有「样」和「全量」，没有「{stage}」")

    def fn(rec):
        if stage == "全量" and not rec.get("approvals"):
            raise Refused(f"#{rec['id']} 还不能铺开全量：用户还没对样点过头。先交一小段样给用户看，"
                          f"他认了用 board approve {rec['id']} --file <他认的那份> --quote \"<他的原话>\" 记下，再进全量")
        rec["stage"] = stage
        if product is not None:
            rec["product"] = _norm(product)
        if refs:
            rec["refs"] = [_norm(r) for r in refs]
    return _change(nid, fn)


def approve(nid, file, quote, locked=()):
    """记一次用户认可：追加到 approvals，不动前面的。file 是本地文件就记指纹，是链接指纹留空。"""
    file, quote = str(file or "").strip(), str(quote or "").strip()
    if not quote:
        raise Refused("要写 --quote：用户认可时的原话，照抄，不要概括")
    if not file:
        raise Refused("要写 --file：用户认的是哪一份（本地文件或链接）")
    if not _is_link(file) and not Path(file).expanduser().is_file():
        raise Refused(f"找不到 {file}：--file 写用户认的那份文件的路径，或者它的链接")
    one = {"file": _norm(file), "sha256": sha256_of(file), "quote": quote, "at": _now(),
           "locked": [s.strip() for s in locked if str(s).strip()]}
    return _change(nid, lambda rec: rec.setdefault("approvals", []).append(one))


def add_compare(nid, product, against, diffs, said=(), judge="", same=False):
    """记一份对照件：成品 product 对着原件或认可样 against 比出的差别 diffs（最大的三处），追加到 compares。
    said 和 diffs 一一对应：这处差别落在用户原话点名要的东西上时，是那句原话片段；不是就空串（#2225）。"""
    said = list(said or [])
    pairs = [(str(d).strip(), str(said[k] if k < len(said) else "").strip()) for k, d in enumerate(diffs)]
    pairs = [x for x in pairs if x[0]]
    one = {"product": _norm(product), "sha256": sha256_of(product), "against": _norm(against),
           "diffs": [d for d, _ in pairs], "said": [w for _, w in pairs], "at": _now()}
    if judge:  # #2287：谁比的、是不是和干活的同一家（同家时给用户的话里说明）
        one.update(judge=judge, same_vendor=bool(same))
    return _change(nid, lambda rec: rec.setdefault("compares", []).append(one))


def skip(nid, product, reason):
    """#2287 这件成品不比了：理由带成品指纹记进 skips，成品一改就要重写；理由随成品给用户看，每次跳过记一行计数。"""
    reason = " ".join(str(reason or "").split())
    if not reason:
        raise Refused("要写跳过理由：board compare <编号> --skip \"<为什么不用比>\" --product <成品>")
    product = _norm(product or "")
    if not product or _is_link(product) or not Path(product).expanduser().is_file():
        raise Refused(f"跳过也要指明本机成品文件（--product）：{product or '没给'}")
    one = {"product": product, "sha256": sha256_of(product), "reason": reason, "at": _now()}
    rec = _change(nid, lambda r: r.setdefault("skips", []).append(one))
    _trial_log("skip", f"#{rec['id']} {reason}", product)
    return rec


def _skip_of(rec, sha):
    return next((k for k in reversed(rec.get("skips") or []) if sha and k.get("sha256") == sha), None)


def _hooks_mod(name):
    """钩子目录里的共用模块（gate_trials.py、judge_model.py）：仓库里在 ../hooks；装好后本文件在 runtime/lead，
    模块在数据目录的 hooks/ 下（桥装钩子的地方），也认平铺同目录。找不到返回 None。"""
    import importlib.util
    here = Path(__file__).resolve().parent
    data = os.environ.get("CC_DATA_DIR") or os.environ.get("BOTHOUSE_DATA_DIR") or os.path.expanduser("~/.bothouse")
    for d in (here, here.parent / "hooks", Path(data) / "hooks"):
        f = d / f"{name}.py"
        if f.is_file():
            spec = importlib.util.spec_from_file_location(name, str(f))
            mod = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(mod)
            return mod
    return None


def _trials():
    """hooks/gate_trials.py（先只记录、回放达标才拦的登记表）。"""
    return _hooks_mod("gate_trials")


TRIAL = "exit-default"  # #2287 没登记的成品也查：新检查，回放达标前只记录不拦


def _trial_log(action, why, text=""):
    with suppress(Exception):
        gt = _trials()
        if gt is not None:
            gt.log(TRIAL, action, os.environ.get("CC_SESSION_KEY", ""), why, text)


def _may_block():
    with suppress(Exception):
        gt = _trials()
        return bool(gt and gt.may_block(TRIAL))
    return False


# ---- 对照件：干净模型把成品和原件并排比，写最大的三处差别 ----
MODEL = "sonnet"         # judge=claudecode 且没配 model 时用
TIMEOUT = 300
CLI_BIN = {"codex": "codex", "gemini": "gemini", "claudecode": "claude"}
TEXT_MAX = 60000        # 文字材料最多喂这么多字，超出的截掉并写明
IMG_MAX = 3 << 20       # 图片超过这么大先缩小再喂
FRAMES = 6              # 视频按时长均匀抽这么多帧
IMG_MIME = {".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp"}
VIDEO = (".mp4", ".mov", ".webm", ".mkv", ".m4v")

SYSTEM = """你是交付前的对照人。你手上只有三样东西：用户的原话、原件（或用户认可过的样品）、这次要交给用户的成品。你没参与制作，不知道制作过程，不替任何人说话。
把成品和原件并排比一遍，写出两者之间最大的三处差别，从大到小排。

规则：
1. 每处差别具体到指得出的地方：哪一段、哪个位置，原件是什么样，成品是什么样。一条一句大白话，不超过 80 字，不换行。
2. 先看用户原话要的是什么：原话要、成品没做到的差别排最前。
3. 只写差别。不评价好坏，不给修改建议，不写客套话。
4. 两份几乎一样、找不出三处时，有几处写几处；一处也找不出就只写一条「没看出差别」。
5. said 和 diffs 一一对应，标这处差别落没落在用户原话提到的东西上：差别讲的那样东西（标题、内容、回答、页面、画面、字幕、配乐……）
   用户原话里提到过，就照抄原话里提到它的那一小段（不超过 40 字）；只有原话完全没提到这样东西、或原话明说这里可以不一样，才写空串 ""。
   拿不准时照抄，不写空串。「没看出差别」那条写空串。

只输出一个 JSON 对象，不要别的字：{"diffs":["差别1","差别2","差别3"],"said":["点到差别1的原话片段","",""]}"""


def _ffmpeg(name="ffmpeg"):
    return shutil.which(name) or str(Path.home() / ".local" / "bin" / name)


def _img(data, mime="image/jpeg"):
    return {"type": "image", "source": {"type": "base64", "media_type": mime, "data": base64.b64encode(data).decode()}}


def _run_media(args):
    try:
        r = subprocess.run(args, capture_output=True, timeout=120)
    except (OSError, subprocess.TimeoutExpired) as e:
        raise Refused(f"{Path(args[0]).name} 没跑成（{type(e).__name__}），图太大或视频要靠它抽帧才能比")
    return r


def _frames(p):
    """视频按时长均匀抽 FRAMES 帧（宽不超过 768 的 JPEG）；返回 [(秒, 图片字节)]。"""
    r = _run_media([_ffmpeg("ffprobe"), "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", str(p)])
    try:
        dur = float(r.stdout.decode().strip())
    except ValueError:
        raise Refused(f"读不出 {p} 的时长，没法抽帧来比")
    out = []
    with tempfile.TemporaryDirectory(prefix="deliver-cmp-") as d:
        for k in range(FRAMES):
            t, f = dur * (k + 0.5) / FRAMES, Path(d) / f"{k}.jpg"
            _run_media([_ffmpeg(), "-y", "-loglevel", "error", "-ss", f"{t:.2f}", "-i", str(p), "-frames:v", "1",
                        "-vf", "scale='min(768,iw)':-2", str(f)])
            if f.is_file():
                out.append((t, f.read_bytes()))
    if not out:
        raise Refused(f"{p} 一帧也抽不出来，没法比")
    return out


def _material(label, src):
    """一份材料（本地文件）变成喂给模型的内容块；模型看不了的格式拒绝（Refused）。"""
    p = Path(str(src)).expanduser()
    if _is_link(src) or not p.is_file():
        raise Refused(f"{label}「{src}」不是本机上的文件：干净模型不带工具，打不开链接，先把它落到本地再比")
    ext = p.suffix.lower()
    if ext in IMG_MIME:
        data, mime = p.read_bytes(), IMG_MIME[ext]
        if len(data) > IMG_MAX:
            with tempfile.TemporaryDirectory(prefix="deliver-cmp-") as d:
                small = Path(d) / "small.jpg"
                _run_media([_ffmpeg(), "-y", "-loglevel", "error", "-i", str(p), "-frames:v", "1",
                            "-vf", "scale='min(1568,iw)':-2", str(small)])
                if not small.is_file():
                    raise Refused(f"{label} {p} 太大，缩小也没成，没法比")
                data, mime = small.read_bytes(), "image/jpeg"
        return [{"type": "text", "text": f"【{label}】（图片）"}, _img(data, mime)]
    if ext == ".pdf":
        return [{"type": "text", "text": f"【{label}】（PDF）"},
                {"type": "document", "source": {"type": "base64", "media_type": "application/pdf",
                                                "data": base64.b64encode(p.read_bytes()).decode()}}]
    if ext in VIDEO:
        out = [{"type": "text", "text": f"【{label}】（视频，按时长均匀抽的 {FRAMES} 帧，依次是）"}]
        for t, data in _frames(p):
            out += [{"type": "text", "text": f"第 {t:.1f} 秒："}, _img(data)]
        return out
    try:
        text = p.read_bytes().decode("utf-8")
    except UnicodeDecodeError:
        raise Refused(f"{label} {p} 这种格式干净模型看不了：先转成图片、PDF 或文字，再用那一份比")
    more = f"\n（后面还有 {len(text) - TEXT_MAX} 字没给）" if len(text) > TEXT_MAX else ""
    return [{"type": "text", "text": f"【{label}】（文字，全文如下）\n{text[:TEXT_MAX]}{more}"}]


def _full_config():
    """整份 config.toml，读法和回复对账同一处（hooks/judge_model.py）。读不了按全默认（开关关）。"""
    with suppress(Exception):
        jm = _hooks_mod("judge_model")
        if jm is not None:
            return jm.load_config()
    return {}


def _config():
    """config.toml 的 [exit_compare]（#2287）。"""
    return _full_config().get("exit_compare") or {}


def enabled():
    """「交付前并排对照」开着没有（bothouse features 的 exit_compare.enabled，默认关）。"""
    return _config().get("enabled") is True


VENDOR_WORD = {"claudecode": "claude", "codex": "gpt", "gemini": "gemini", "antigravity": "gemini", "dsh": "deepseek"}


def judge_for(author=None, cfg=None, which=shutil.which):
    """#2287 谁来比：(judge, model, 同家否)；用不了返回 (None, "", False)。"""
    got = judges(author, cfg, which)
    return got[0] if got else (None, "", False)


def judges(author=None, cfg=None, which=shutil.which):
    """判定模型和回复对账共用一套选法（hooks/judge_model.pick，用户 12-02「用户可选自己配……然后我们用ds」）：
    [exit_compare] 里 judge 填了本机 CLI（codex / gemini / claudecode）就用它的干净会话，没装就没有对照人，不偷换别家；
    没填（或填 api）→ 走 judge_model：本节 model 优先，没填用 DS。cfg 是整份配置。
    同家 = 判定模型和干活的是同一家（作者 = CC_AGENT），给用户的话里写明。"""
    cfg = _full_config() if cfg is None else cfg
    sec = cfg.get("exit_compare") or {}
    author = author if author is not None else os.environ.get("CC_AGENT", "")
    want = str(sec.get("judge") or "")
    if want in CLI_BIN:
        return [(want, str(sec.get("model") or ""), want == author)] if which(CLI_BIN[want]) else []
    jm = _hooks_mod("judge_model")
    if jm is None:
        return []
    model = jm.pick(cfg, "exit_compare")[2]
    word = VENDOR_WORD.get(author, "")
    return [("api", model, bool(word) and word in model.lower())]


def _texts_imgs(content, d):
    """内容块拆成文字和落盘的图片路径（codex / gemini 只收文件）。"""
    texts, imgs = [], []
    for c in content:
        if c.get("type") == "text":
            texts.append(c["text"])
        elif c.get("type") == "image":
            ext = {"image/png": ".png", "image/gif": ".gif", "image/webp": ".webp"}.get(c["source"]["media_type"], ".jpg")
            f = Path(d) / f"img{len(imgs) + 1}{ext}"
            f.write_bytes(base64.b64decode(c["source"]["data"]))
            imgs.append(str(f))
            texts.append(f"（第 {len(imgs)} 张图：{f.name}）")
    return "\n\n".join(texts), imgs


def _parse(txt):
    j = json.loads(txt[txt.find("{"):txt.rfind("}") + 1])
    raw = (j.get("diffs") if isinstance(j, dict) else None) or []
    said = (j.get("said") if isinstance(j, dict) else None) or []
    pairs = [(" ".join(str(d).split()), " ".join(str(said[k] if k < len(said) else "").split())) for k, d in enumerate(raw)]
    pairs = [x for x in pairs if x[0]][:3]
    if not pairs:
        raise ValueError("结果里没有 diffs")
    return [d for d, _ in pairs], [w for _, w in pairs]


def _ask_codex(content, model):
    with tempfile.TemporaryDirectory(prefix="deliver-codex-") as d:
        text, imgs = _texts_imgs(content, d)
        out = Path(d) / "out.txt"
        args = ["codex", "exec", "--ephemeral", "--skip-git-repo-check", "-s", "read-only", "-C", d, "-o", str(out)]
        args += [x for f in imgs for x in ("-i", f)] + (["-m", model] if model else []) + ["-"]
        p = subprocess.run(args, input=SYSTEM + "\n\n" + text, capture_output=True, text=True, timeout=TIMEOUT, cwd=d)
        if p.returncode != 0 or not out.is_file():
            raise RuntimeError(f"codex 退出码 {p.returncode}：{(p.stderr or p.stdout).strip()[-200:]}")
        return _parse(out.read_text(encoding="utf-8"))


def _ask_gemini(content, model):
    with tempfile.TemporaryDirectory(prefix="deliver-gemini-") as d:
        text, imgs = _texts_imgs(content, d)
        prompt = SYSTEM + "\n\n" + text + "".join(f" @{Path(f).name}" for f in imgs)
        args = ["gemini", "-p", prompt, "-o", "json", "--approval-mode", "plan"] + (["-m", model] if model else [])
        p = subprocess.run(args, capture_output=True, text=True, timeout=TIMEOUT, cwd=d)
        if p.returncode != 0:
            raise RuntimeError(f"gemini 退出码 {p.returncode}：{(p.stderr or p.stdout).strip()[-200:]}")
        with suppress(ValueError):
            return _parse(json.loads(p.stdout).get("response") or "")
        return _parse(p.stdout)


def _ask_api(content, model, cfg):
    """判定模型（默认 DS）经 hooks/judge_model.ask 问，和回复对账同一处选模型；图按 image_url 喂：12-03 实测本机中转的
    deepseek-v4.1-flash 能读出截图里的字（notes/runs/2287/ds-img.log）。接口不收图会报错，算没比成，照常只记一行 nojudge，
    不改成只喂文字装作比过。model 由 judges 选好，这里同一份 cfg 再选一次结果一致。"""
    parts = [{"type": "text", "text": c["text"]} if c.get("type") == "text" else
             {"type": "image_url", "image_url": {"url": f"data:{c['source']['media_type']};base64,{c['source']['data']}"}}
             if c.get("type") == "image" else {"type": "text", "text": "（这里有一份 PDF，接口不收，按看不到处理）"}
             for c in content]
    msgs = [{"role": "system", "content": SYSTEM}, {"role": "user", "content": parts}]
    return _hooks_mod("judge_model").ask(cfg, "exit_compare", msgs, parse=_parse, timeout=TIMEOUT)


def _ask_model(content, judge="claudecode", model="", cfg=None):
    """按 judge 分派（#2287）；返回 (差别列表, 每条点到的用户原话片段)。没装、超时、输出读不出都算没比成（Refused），不编差别。"""
    try:
        if judge == "codex":
            return _ask_codex(content, model)
        if judge == "gemini":
            return _ask_gemini(content, model)
        if judge == "api":
            return _ask_api(content, model, cfg if cfg is not None else _full_config())
        return _ask_claude(content, model or MODEL)
    except Refused:
        raise
    except Exception as e:  # noqa: BLE001
        raise Refused(f"对照模型（{judge}）没比成（{type(e).__name__}: {str(e)[:200]}），没记对照件；过一会儿重跑")


def _ask_claude(content, model=MODEL):
    """不带工具、不读设置、不挂 hook 的 claude -p 问一次（写法同 lead/_added_judge.py；有图所以走 stream-json）。"""
    msg = {"type": "user", "message": {"role": "user", "content": content}}
    p = subprocess.run(["claude", "-p", "--model", model, "--tools", "", "--setting-sources", "", "--strict-mcp-config",
                        "--no-session-persistence", "--system-prompt", SYSTEM, "--input-format", "stream-json",
                        "--output-format", "stream-json", "--verbose"],
                       input=json.dumps(msg, ensure_ascii=False) + "\n", capture_output=True, text=True,
                       timeout=TIMEOUT, cwd=tempfile.gettempdir())
    res = None
    for l in p.stdout.splitlines():
        with suppress(ValueError):
            j = json.loads(l)
            if isinstance(j, dict) and j.get("type") == "result":
                res = j
    if res is None or p.returncode != 0 or res.get("is_error"):
        raise RuntimeError(f"claude 退出码 {p.returncode}：{(p.stderr or p.stdout).strip()[-200:]}")
    return _parse((res.get("result") or "").strip())


def _handoff_quotes(nid):
    """这件活的交接文件里「用户原话」节的内容（任务板路径栏是本机交接文件时才有）；没有返回空串。"""
    try:
        b = _board()
        f = b.handoff_of(b.item_by_id(int(nid)))
        lines = Path(f).read_text(encoding="utf-8").splitlines() if f else []
    except Exception:  # noqa: BLE001
        return ""
    out, on = [], False
    for l in lines:
        if l.lstrip().startswith("#"):
            on = "用户原话" in l
            continue
        if on and l.strip():
            out.append(l)
    return "\n".join(out).strip()


# #2178 交接「原件」节一行：「<东西>：原件=<料>；我们=<料>；证据=<路径>」。照现成代码、自写的不算要对原件的成品活。
ORIG_ROW = re.compile(r"原件\s*[=＝:：]\s*([^；;｜|]+)")
NOT_ORIG = re.compile(r"现成实现|参照实现|现成代码|复用|自写|新写|自己写|原创|自己发挥|新编")
MOVING = re.compile(r"编排|逐字|分镜|动作表|动图|gif|循环动画|逐帧|手绘动画|手书|视频|实拍|拍摄|录屏|动效|3D|三维|建模", re.I)
MOVING_EXT = VIDEO + (".gif", ".avi")


def handoff_orig_rows(nid):
    """这件活交接「原件」节里要对原件的行（料不是现成实现、自写的）：[(原件的料, 整行)]；没有交接或没有这节返回 []。"""
    try:
        b = _board()
        f = b.handoff_of(b.item_by_id(int(nid)))
        lines = Path(f).read_text(encoding="utf-8").splitlines() if f else []
    except Exception:  # noqa: BLE001
        return []
    out, on = [], False
    for l in lines:
        if l.lstrip().startswith("#"):
            on = l.lstrip("#").strip() == "原件"
            continue
        m = ORIG_ROW.search(l) if on else None
        if m and not NOT_ORIG.search(m.group(1)):
            out.append((m.group(1).strip(), l.strip().lstrip("-*").strip()))
    return out


def ref_problems(rid, rec, rows):
    """原件节要对原件时，登记的原件够不够拿来比：本机要有；原件会动的，登记的里面要有本机视频（图只是截的、拆的，不算原片）。"""
    refs = [r for r in rec.get("refs") or [] if r]
    local = [r for r in refs if not _is_link(r)]
    gone = [r for r in local if not Path(r).expanduser().is_file()]
    have = [r for r in local if r not in gone]
    fix = (f"先把原片取回本机（B 站视频用 yt-dlp 下，存储盒里的走 SSH 拷），再 board stage {rid} "
           f"{rec.get('stage') or '样'} --ref <本机原片> 重登记，然后 board compare {rid}")
    if gone and not have:
        return [f"【原件不在本机】#{rid} 登记的原件 {'、'.join(gone)} 打不开：{fix}"]
    moving = [a for a, _ in rows if MOVING.search(a)]
    if moving and not any(r.lower().endswith(MOVING_EXT) for r in have):
        got = "、".join(have or refs) or "什么都没登记"
        return [f"【原件是会动的，没登记原片】#{rid} 交接「原件」节写原件是「{moving[0]}」，登记的原件只有 {got}，"
                f"截图、拆解表不算原片：{fix}"]
    return []


def register_handoff_refs(nid):
    """#2178 交活时（ws-handoff）按交接「原件」节自动登记原件，不靠人记：会动的原件只登记本机视频，别的登记本机文件。
    登记了返回登记的原件列表；没有要对原件的行、或节里没有本机原件文件返回 []（放行时 exit_check 会拦着要先取回原片）。"""
    refs = []
    for kind, row in handoff_orig_rows(nid):
        for raw in re.findall(r"(?:~|/)[^\s<>()（）「」，,、；;]+", row):
            p = Path(re.sub(r":[0-9][0-9,-]*$", "", raw.rstrip(".,;:：，。；）)"))).expanduser()
            if p.is_file() and (not MOVING.search(kind) or p.name.lower().endswith(MOVING_EXT)):
                refs.append(str(p))
    refs = list(dict.fromkeys(refs))
    if refs:
        set_stage(nid, (load(nid) or {}).get("stage") or "样", refs=refs)
    return refs


def against_of(rec):
    """拿什么来比：登记的原件（refs 里第一份本机文件），没有原件就用最新认可的那份；都没有返回空串。"""
    refs = [r for r in rec.get("refs") or [] if r]
    for r in refs:
        if not _is_link(r) and Path(r).expanduser().is_file():
            return r
    last = latest_approval(rec)
    if last and last.get("file") and not _is_link(last["file"]) and Path(last["file"]).expanduser().is_file():
        return last["file"]
    return refs[0] if refs else ((last or {}).get("file") or "")


def compare(nid, product=None, quotes=()):
    """出一份对照件：干净模型只看用户原话、原件或最新认可样、成品，写最大的三处差别，记进 compares（带成品指纹）。
    用户原话 = quotes（board compare --quote）+ 交接文件「用户原话」节 + 认可记录里的原话；一句都没有就拒绝。"""
    nid = int(str(nid).lstrip("#"))
    rec = load(nid)
    if rec is None:
        raise Refused(f"#{nid} 还没有交付记录：先 board stage {nid} 样 --product <成品> --ref <原件>")
    product = _norm(product or rec.get("product") or "")
    if not product:
        raise Refused(f"#{nid} 没登记成品：board compare {nid} --product <成品文件>，或先 board stage {nid} 样 --product <成品>")
    against = against_of(rec)
    if not against:
        raise Refused(f"#{nid} 没有原件、用户也没认过样，没有东西可比：只发最小的一段样，带一句问话让用户看；"
                      f"有原件就 board stage {nid} {rec.get('stage') or '样'} --ref <原件> 登记")
    said = [str(q).strip() for q in quotes if str(q).strip()]
    said += [q for q in (_handoff_quotes(nid),) if q]
    said += [a["quote"] for a in rec.get("approvals") or [] if a.get("quote")]
    if not said:
        raise Refused(f"要写 --quote：用户对这件活的原话，照抄，不要概括（board compare {nid} --quote \"<原话>\"）")
    kind = "原件" if against in (rec.get("refs") or []) else "用户认可过的样品"
    content = [{"type": "text", "text": "【用户原话】\n" + "\n".join(dict.fromkeys(said))}]
    content += _material(kind, against) + _material("成品", product)
    if enabled():
        cfg, why = _full_config(), []
        for judge, model, same in judges(cfg=cfg):
            try:
                diffs, said = _ask_model(content, judge, model, cfg)
            except Refused as e:
                why.append(str(e))
                continue
            return add_compare(nid, product, against, diffs, said, judge, same)
        _trial_log("nojudge", f"#{nid} 没有能用的对照模型：" + "；".join(why), product)
        raise Refused("没有能用的对照模型：" + ("；".join(why) or "[exit_compare] 指定的那家本机没装"))
    diffs, said = _ask_model(content)
    return add_compare(nid, product, against, diffs, said)


def diff_text(c):
    """一份对照件写成跟成品一起交给用户的那段话。"""
    same = f"\n（这次是 {c.get('judge')} 比的，和干活的同一家：本机只配了这一家）" if c.get("same_vendor") else ""
    return (f"和「{os.path.basename(str(c.get('against') or '')) or '原件'}」并排比，最大的差别：\n"
            + "\n".join(f"{k}. {d}" for k, d in enumerate(c.get("diffs") or [], 1)) + same)


def skip_text(k):
    """跳过对照的那份成品，交给用户时带的一句（#2287：理由用户看得到）。"""
    return f"【没比过】{os.path.basename(str(k.get('product') or ''))} 没有和原件并排比，理由：{k.get('reason')}"


def hits(c):
    """对照件里落在用户点名要的东西上的差别：[(差别, 点到它的原话片段)]。"""
    said = c.get("said") or []
    return [(d, said[k]) for k, d in enumerate(c.get("diffs") or []) if k < len(said) and str(said[k]).strip()]


def hit_problem(name, rec, c, sha):
    """对照件比出的差别落在用户点名的东西上、这份成品又没被用户认可过 → 一句拦下的理由；不拦返回空串（#2225）。
    用户 12-01「你都知道问题了，你妈还搞」：#2223 比出三处差别全落在用户点名的标题、内容上，仍被放行给了用户。"""
    got = hits(c)
    last = latest_approval(rec) or {}
    if not got or (sha and last.get("sha256") == sha):
        return ""
    return (f"【对照比出用户点名的差别】{name}：\n    " + "\n    ".join(f"{d}（用户原话：「{w}」）" for d, w in got)
            + "\n  改完重比（board compare 会自动按新成品重跑）；用户看过明说就这样，用 board approve 记下他的原话和这份成品再交")


def sample_ask(rec, c, msg):
    """还在「样」、用户没认过、给用户的话带问话且带上了对照件的每一处差别 → 放行给用户看（不算交付）。
    #2422：差别落在用户点名的东西上就拦，可用户不看到这份样就没法 board approve，拦死在认可前一步。
    工作区交回（handback_block 只给一个「？」）带不上差别，照旧拦。"""
    return ((rec.get("stage") or "样") == "样" and not rec.get("approvals")
            and any(q in str(msg or "") for q in "？?") and carried(msg, c))


def _squash(s):
    return "".join(ch for ch in str(s or "") if not ch.isspace() and ch not in "\"'`\\")


def carried(msg, c):
    """给用户的话里是不是带上了这份对照件的每一处差别（不看空白和引号）。"""
    m = _squash(msg)
    return all(_squash(d) in m for d in c.get("diffs") or [])


def _same_file(a, b):
    try:
        return os.path.realpath(os.path.expanduser(str(a))) == os.path.realpath(os.path.expanduser(str(b)))
    except (OSError, ValueError):
        return False


def _records():
    out = []
    for f in sorted(_dir().glob("*.json")):
        with suppress(OSError, ValueError):
            rec = json.loads(f.read_text(encoding="utf-8"))
            if isinstance(rec, dict):
                rec.setdefault("id", f.stem)
                out.append(rec)
    return out


def exit_check(files, msg="", nid=None):
    """交给用户的出口共用的判断。files：要发出去的本地文件；msg：跟着发的话；nid：知道是哪件活时给（ws-pass）。
    管哪些：files 里是某份记录登记的成品（product）的，加上 nid 那份记录登记的本机成品；nid 那件活交接有「原件」节的，
    没登记也管（#2178：#2172 交接写了原件、没人登记，这里当没登记的不管放了行）。
    返回 (拦下的理由, 过了的对照件)：
      有原件或认可样，却没有和现在这份成品指纹一致的对照件 → 拦，先 board compare；
      没有原件也没有认可样 → msg 里没有一句问话就拦；
      过了的对照件 [{"id", "file", "compare", "text"}]，调的一方保证 text（三处差别）跟成品一起到用户手里。"""
    todo = {}
    for rec in _records():
        prod = rec.get("product") or ""
        if not prod or _is_link(prod):
            continue
        hit = next((f for f in files if _same_file(f, prod)), None)
        if hit or (nid is not None and str(rec.get("id")) == str(nid) and Path(prod).expanduser().is_file()):
            todo[str(rec.get("id"))] = (rec, hit or prod)
    problems, passed = [], []
    rows = handoff_orig_rows(nid) if nid is not None else []
    if rows and str(nid) not in todo:
        rec = load(nid) or {}
        ours = [f for f in files if not _is_link(f)]
        if not rec.get("refs"):
            problems.append(f"【有原件没登记】#{nid} 交接「原件」节写了照原件做（{rows[0][1]}），任务板上没登记原件和成品，"
                            f"没对过原件不能交给用户：先 board stage {nid} 样 --product <成品> --ref <本机原片>，"
                            f"再 board compare {nid}（干净模型把成品和原片并排比，写最大的三处差别）")
            return problems, passed
        if not ours:
            return problems + [f"【有原件没登记成品】#{nid} 登记了原件，没登记成品：board stage {nid} "
                               f"{rec.get('stage') or '样'} --product <成品>，再 board compare {nid}"], passed
        todo[str(nid)] = (dict(rec, id=str(nid)), ours[0])
    elif nid is not None and str(nid) not in todo:
        # #2225：知道是哪件活、登记了原件或认可样却没登记成品（#2223 只记了原件）时，拿带的第一个本机文件当成品查
        rec = load(nid) or {}
        ours = [f for f in files if not _is_link(f) and Path(f).expanduser().is_file()]
        if (rec.get("refs") or rec.get("approvals")) and ours:
            todo[str(nid)] = (dict(rec, id=str(nid)), ours[0])
    if enabled():
        # #2287 默认全查：没命中任何记录的本机文件也是交给用户的成品（#2279 首屏截图没登记，整套对照没管到它）
        covered = {os.path.realpath(os.path.expanduser(str(v[1]))) for v in todo.values()}
        for f in files:
            if _is_link(f) or not Path(f).expanduser().is_file() or os.path.realpath(os.path.expanduser(f)) in covered:
                continue
            rec = load(nid) if nid is not None else None
            rid = str(nid) if nid is not None else "?"
            k = _skip_of(rec or {}, sha256_of(f))
            if k:
                passed.append({"id": rid, "file": f, "compare": {"diffs": [skip_text(k)]}, "text": skip_text(k)})
                continue
            if any(q in str(msg or "") for q in "？?"):
                continue  # 小样带问话：照旧放行
            why = (f"【成品没对照】#{rid} 的成品 {f} 没有原件、也没有用户认过的样，可以三选一：有原件或找到同类真样本就 "
                   f"board stage {rid} 样 --product <成品> --ref <原件或样本>，再 board compare {rid}；找不到就只交一小段样，"
                   f"话里带一句问话；确实不用比就 board compare {rid} --skip \"<理由>\" --product <成品>（理由会跟成品一起给用户看）")
            if _may_block():
                problems.append(why)
            else:
                _trial_log("observe", why, f)
    for rid, (rec, f) in todo.items():
        name = f"#{rid}「{rec.get('title') or ''}」的成品 {f}"
        if rows and rid == str(nid):
            bad = ref_problems(rid, rec, rows)
            if bad:
                problems += bad
                continue
        if not (rec.get("refs") or rec.get("approvals")):
            k = _skip_of(rec, sha256_of(f))
            if k:
                passed.append({"id": rid, "file": f, "compare": {"diffs": [skip_text(k)]}, "text": skip_text(k)})
                continue
            if not any(q in str(msg or "") for q in "？?"):
                problems.append(f"【没有原件也没有认可样】{name}：没有原件、用户也没认过样，只许发最小的一段样，"
                                f"话里带一句问话（问用户这样行不行）。有原件就 board stage {rid} {rec.get('stage') or '样'} "
                                f"--ref <原件> 登记，再跑 board compare {rid}")
            continue
        sha = sha256_of(f)
        # 没有 said 的是 #2225 以前的旧对照件，分不出差别落没落在用户点名的东西上，按没比过算，重比
        fresh = [c for c in rec.get("compares") or [] if sha and c.get("sha256") == sha and c.get("diffs") and "said" in c]
        if not fresh:
            problems.append(f"【没有对照件】{name}：有原件或用户认可过的样，但还没有和现在这份一致的对照件（成品改过要重比）。"
                            f"先跑 board compare {rid}（干净模型只看用户原话、原件、成品，写最大的三处差别），再发")
            continue
        bad = hit_problem(name, rec, fresh[-1], sha)
        if bad and sample_ask(rec, fresh[-1], msg):
            bad = ""  # 拿样问用户认不认：这一步就是 board approve 的前一步，差别原样跟着到用户手里，由他定
        if bad:
            problems.append(bad)
            continue
        passed.append({"id": rid, "file": f, "compare": fresh[-1], "text": diff_text(fresh[-1])})
    return problems, passed


def handback_block(nid, files=(), msg="？"):
    """#2225 工作区交回（ws-up --report）前的对照：比出的差别落在用户点名的东西上就退回工作区，到不了验收人和用户。
    成品取登记的 product，没登记就取交回带的第一个本机文件；没有对照件就当场跑一次 compare。
    没原件也没认可样、或对照没跑成（比不出）：放行，打一行提示。返回拦下的理由，不拦返回空串。"""
    nid = int(str(nid).lstrip("#"))
    rec = load(nid) or {}
    rows = handoff_orig_rows(nid)
    if not (rec.get("refs") or rec.get("approvals") or rows):
        if not enabled():
            return ""
        # #2287 默认全查：没原件没认可样的交回也过出口（只记录模式下只写一行，不拦）
        ours = [f for f in files if f and not _is_link(f) and Path(f).expanduser().is_file()]
        problems, _ = exit_check(ours, msg, nid)
        return "\n".join(problems)
    ours = [f for f in files if f and not _is_link(f) and Path(f).expanduser().is_file()]
    prod = rec.get("product") or ""
    prod = prod if prod and not _is_link(prod) and Path(prod).expanduser().is_file() else (ours[0] if ours else "")
    if not prod:
        if rows:
            return (f"#{nid} 交接「原件」节写了照原件做，交回没登记也没带成品，比不了：board stage {nid} "
                    f"{rec.get('stage') or '样'} --product <成品>，或交回时 --file/--image 带上成品")
        return ""
    problems, _ = exit_check([prod], "？", nid)
    stale = [p for p in problems if p.startswith("【没有对照件】") or p.startswith("【有原件没登记成品】")]
    if stale and len(stale) == len(problems):
        try:
            print(f"deliver: #{nid} 正在把成品 {prod} 和原件并排比（干净模型，最多 {TIMEOUT // 60} 分钟）…", file=sys.stderr)
            compare(nid, prod)
        except Refused as e:
            print(f"deliver: #{nid} 对照没比成，按比不出放行：{e}", file=sys.stderr)
            return ""
        problems, _ = exit_check([prod], "？", nid)
    return "\n".join(problems)


def _pop_opts(argv, single=(), multi=()):
    """从 argv 里取出 --名字 值：single 只留最后一个，multi 攒成列表。返回（剩下的位置参数，取到的选项）。"""
    rest, got, k = [], {m: [] for m in multi}, 0
    while k < len(argv):
        a = argv[k]
        if a in single or a in multi:
            if k + 1 >= len(argv):
                raise Refused(f"{a} 后面要写内容")
            if a in multi:
                got[a].append(argv[k + 1])
            else:
                got[a] = argv[k + 1]
            k += 2
            continue
        rest.append(a)
        k += 1
    return rest, got


def cli(cmd, argv):
    """board stage / approve / compare / deliver 的命令行：返回要打印的字；不做的事 sys.exit 一句人话（退出码 1）。"""
    try:
        if cmd == "stage":
            rest, o = _pop_opts(argv, single=("--product",), multi=("--ref",))
            if len(rest) != 2:
                raise Refused("用法：board stage <编号> 样|全量 [--product 成品路径或链接] [--ref 原件路径或链接 ...]")
            rec = set_stage(rest[0], rest[1], o.get("--product"), o["--ref"])
            return f"#{rec['id']} 现在是「{rec['stage']}」" + (f"，成品 {rec['product']}" if rec.get("product") else "")
        if cmd == "approve":
            rest, o = _pop_opts(argv, single=("--file", "--quote"), multi=("--locked",))
            if len(rest) != 1:
                raise Refused("用法：board approve <编号> --file <用户认的那份> --quote \"<用户原话>\" [--locked \"<不许动的部分>\" ...]")
            rec = approve(rest[0], o.get("--file"), o.get("--quote"), o["--locked"])
            a = rec["approvals"][-1]
            return (f"#{rec['id']} 已记下用户认可（第 {len(rec['approvals'])} 次）：{a['file']}"
                    + ("，不许动：" + "；".join(a["locked"]) if a["locked"] else ""))
        if cmd == "compare":
            rest, o = _pop_opts(argv, single=("--product", "--skip"), multi=("--quote",))
            if len(rest) != 1:
                raise Refused("用法：board compare <编号> [--product 成品文件] [--quote \"<用户原话>\" ...] [--skip \"<不用比的理由>\"]")
            if o.get("--skip") is not None:
                prod = o.get("--product") or (load(int(rest[0].lstrip("#"))) or {}).get("product")
                rec = skip(rest[0], prod, o["--skip"])
                return f"#{rec['id']} 记下不比的理由，交给用户时会带上这句：\n" + skip_text(rec["skips"][-1])
            rec = compare(rest[0], o.get("--product"), o["--quote"])
            return (f"#{rec['id']} 已记下对照件（成品 {rec['compares'][-1]['product']}）。发成品时把下面这段原样带在给用户的话里：\n"
                    + diff_text(rec["compares"][-1]))
        if cmd == "deliver":
            if len(argv) != 1:
                raise Refused("用法：board deliver <编号>")
            rec = load(int(argv[0].lstrip("#")))
            if rec is None:
                raise Refused(f"#{argv[0].lstrip('#')} 还没有交付记录：先 board stage {argv[0].lstrip('#')} 样")
            return json.dumps(rec, ensure_ascii=False, indent=2)
    except Refused as e:
        sys.exit(str(e))
    raise Refused(f"没有 board {cmd}")
