"""Codex event evidence and the bounded retry policy shared by wiki engines."""
import json
import re
import sqlite3
import time


class Failure(str):
    def __new__(cls, text, reason, retryable=False, started=True, provider_down=False):
        value = super().__new__(cls, text)
        value.reason, value.retryable, value.started = reason, retryable, started
        value.resumable = retryable
        value.provider_down = provider_down
        return value


def provider_unavailable(status):
    """Source: api_json's existing outage policy; a malformed request only fails its own batch."""
    return status in (0, 401, 403, 429) or status >= 500


def events(stdout, resume=None):
    usage, errors, active, tid, terminal, progress = {}, [], set(), resume, None, False
    turns = 0
    for line in stdout.splitlines():
        if not line.strip():
            continue
        try:
            event = json.loads(line)
        except ValueError:
            progress = True  # unparsed stdout cannot prove an empty call
            continue
        kind = event.get("type")
        if kind == "thread.started":
            tid = event.get("thread_id")
        elif kind in ("turn.failed", "turn.completed"):
            terminal = kind
        elif kind != "turn.started" and kind != "error":
            progress = True  # includes messages, tools, patches and unknown event types
        item = event.get("item") or {}
        if kind == "item.started":
            active.add(item.get("id"))
        elif kind == "item.completed":
            active.discard(item.get("id"))
        if kind in ("error", "turn.failed"):
            errors.append(event.get("error") or event.get("message") or event)
        if kind == "turn.completed":
            turns += 1
        for key, value in (event.get("usage") or {}).items():
            usage[key] = usage.get(key, 0) + value
    return usage, turns, errors, tid, terminal, active, progress


def response_statuses(errors, stderr):
    """Read response metadata first; bare numbers inside a message are not HTTP evidence."""
    statuses, messages = [], []
    for error in errors:
        if isinstance(error, dict):
            error = error.get("error", error)
        if isinstance(error, dict):
            for key in ("status", "http_status", "status_code", "http_status_code"):
                status = error.get(key)
                if isinstance(status, (int, str)) and str(status).strip().isdecimal():
                    statuses.append(int(status))
                    break
            messages.append(str(error.get("message", "")))
        else:
            messages.append(str(error))
    if statuses:
        return statuses
    # Source: #906 r6: bare zero can be a tool count; status zero requires HTTP/status context.
    for message in messages:
        match = re.search(r'^[ \t]*(?:error:[ \t]*)?([45]\d\d)\b|'
                          r'\b(?:HTTP(?:/\d(?:\.\d)?)?(?:[ \t]+status)?|status(?:[ \t]+code)?)[ \t]*[:=]?[ \t]*'
                          r'(0|[45]\d\d)\b', message, re.I)
        if match:
            statuses.append(int(match.group(1) or match.group(2)))
    if statuses:
        return statuses
    # stderr holds every diagnostic of the process (plugins, tools, start-up), not the response. Only its last
    # line counts, where the CLI says why it gave up (ingest log 2026-11-20: 「Failed to refresh token status=401
    # Unauthorized」 after an unrelated websocket line), and only a status written as one: 「exit status 0」 and a
    # leading number are not HTTP statuses.
    last = next((line for line in reversed(stderr.splitlines()) if line.strip()), "")
    match = re.search(r'\bHTTP(?:/\d(?:\.\d)?)?(?:[ \t]+status)?[ \t]*[:=]?[ \t]*(0|[45]\d\d)\b|'
                      r'\bstatus(?:[ \t]+code)?[ \t]*[:=]?[ \t]*([45]\d\d)\b', last, re.I)
    return [int(match.group(1) or match.group(2))] if match else []


def failure(errors, tid, terminal, active, progress=False, result="", stderr="", usage=None):
    text = json.dumps(errors, ensure_ascii=False) + "\n" + stderr
    lower = text.lower()
    statuses = response_statuses(errors, stderr)
    # Source: #906 r5: response status decides classification; only missing status admits text evidence.
    request_local = (any(status in (400, 404, 422) for status in statuses) if statuses else
                     "invalid_request_error" in lower)
    # Source: #906 r6: match complete refusal phrases; relay diagnostics can continue with details.
    text_refused = any(word in lower for word in ("usage limit", "hit your session limit",
                        "authentication_error", "permission_denied")) or bool(re.search(
        r'\b(?:insufficient_quota|quota_exceeded|quota_exhausted|rate_limit_exceeded)\b|'
        r'\b(?:rate limit (?:exceeded|reached)|quota (?:exceeded|exhausted)|'
        r'too many requests|exceeded your current quota)\b', lower))
    # Source: #848 returned production diagnostics and Codex thread/turn/item events. A failed
    # connection plus no output, item or usage proves this invocation did no local work.
    # Empty usage alone proves nothing; diagnostic reason codes alone prove no tool outcome.
    rejected = (request_local or any(status in (401, 403) for status in statuses) if statuses else
                request_local or text_refused)
    connection_failed = "failed to connect to responses websocket" in lower
    empty = not (progress or result or active or any((usage or {}).values()))
    settled = bool(tid) and terminal == "turn.failed" and not active
    transport = connection_failed or any(word in lower for word in ("upstream_reset_replay_refused",
                 "upstream_no_response", "upstream_closed_before_response"))
    capacity = any(word in lower for word in ("at capacity", "503 service unavailable", "high demand"))
    if rejected:
        reason, retryable = "request_rejected", False
    elif active:
        reason, retryable = "ambiguous_transport", False
    elif empty and (connection_failed or capacity):
        reason, retryable = ("empty_connection" if connection_failed else "capacity"), True
    elif settled and (transport or capacity):
        reason, retryable = "interrupted", True
    elif transport or capacity or 429 in statuses:
        reason, retryable = "ambiguous_transport", False
    else:
        reason, retryable = "failure", False
    # Source: #906 review distinguishes request-local 400/404/422 from global auth/quota/rate failures.
    down = (any(provider_unavailable(status) for status in statuses) if statuses else
            not request_local and (transport or capacity or text_refused))
    value = Failure(text, reason, retryable, provider_down=down)
    value.resumable = retryable and bool(tid)
    return value


def run(invoke, models, remaining, round_seconds, log, reset=None, skip_db=None, outage=""):
    """Retry from the same round baseline, then change model; deadlines still govern admission.
    skip_db (a sqlite path): models/providers that failed in a way that does not heal by itself are skipped by every
    later call until SKIP_HOURS pass, in this process and the next ones (wiki-ingest every 30 min, nightly).
    outage: a standby model called only when every model before it is unavailable (skipped, no channel, no balance,
    route down) — not after a model that answered and failed: the configured models stay first, so once their route
    is back (the skip window ends) the next call goes to them again."""
    # Source: user 2026-11-17 12:5x「有问题都直接重试 3次不行就换模型」: initial call + three retries.
    retries = 3
    tid, previous = None, None
    ok, out, cost = False, Failure("no Codex round admitted", "budget_exhausted", started=False), 0
    broke = set()  # providers whose account has no balance left
    dead = skipped(skip_db)
    passed = []
    all_down = True  # every model so far was unavailable, none answered and failed
    standby = [outage] if outage and outage not in models else []
    for model in list(models) + standby:
        provider = model.partition(":")[0]
        if model in standby:
            if not all_down:
                break
            log(f"所有配置的模型都不可用，改用兜底 {model}")
        why = dead.get(model) or dead.get(provider)
        if why:
            log(f"本次跳过 {model}，原因 {why}")
            passed.append(model)
            continue
        if provider in broke:
            continue
        for retry in range(retries + 1):
            left = remaining()
            if left is not None and left < round_seconds:
                log(f"{left:.0f} s left, less than one round ({round_seconds} s); retry waits")
                return False, Failure("not enough remaining time for a model round", "budget_exhausted", started=False), cost, tid, model
            if previous is not None:
                log(f"{model} retry {retry}/{retries} from round baseline" if retry else
                    f"{previous} failed after {retries} retries; starting {model} fresh")
                if reset:
                    reset()
            ok, out, spent, tid = invoke(model, None)
            cost += spent
            previous = model
            if ok or getattr(out, "reason", None) in ("budget_exhausted", "cancelled"):
                return ok, out, cost, tid, model
            log(f"{model} failed: {out[-200:]}")
            if model_unavailable(out):
                skip(skip_db, model, why_unavailable(out), log)
                break  # this model has no channel at all: retrying it only burns the round, the next model may have one
            if balance_exhausted(out):
                broke.add(provider)
                skip(skip_db, provider, "额度不足（" + model + "）", log)
                break  # the account is empty for every model of this provider: go to the next provider at once
            if retry == retries and not (getattr(out, "provider_down", False) or route_failed(out)):
                all_down = False  # it answered and failed: a model problem, not an outage the standby is for
    if passed and previous is None:  # nothing was called: every model is known dead, same as an outage for the caller
        return False, Failure("本次跳过全部模型：" + "、".join(passed), "provider", provider_down=True), 0, None, models[-1]
    if not ok and all_down and previous is not None and not getattr(out, "provider_down", False):
        # every model called was unavailable: the caller treats it like a route outage (not counted against the batch)
        out = Failure(str(out), "provider", provider_down=True)
    return ok, out, cost, tid, previous or models[-1]


# User 2026-12-08「同一晚不反复撞同一个坏模型」: 12-07..08 every batch of the night first called gpt-6-luna again
# (403 额度不足 / 503 无可用渠道) and agy with a model name the CLI no longer knows, three retries each, before the next
# model; 54 batches RETAINED and 50 deadlines hit. Only failures that do not heal by themselves are remembered (no
# channel, unknown model, empty balance); 503 capacity, 429 and timeouts keep the normal retries. In hours, so a
# top-up or a relay fix is picked up the next night.
SKIP_HOURS = 6


def _skip_table(path):
    db = sqlite3.connect(path, timeout=30)
    db.execute("create table if not exists model_skip(key text primary key, until real, why text)")
    return db


def skipped(path):
    """{model or provider: reason} still in force; {} without a store or when it cannot be read."""
    if not path:
        return {}
    try:
        db = _skip_table(path)
        try:
            return dict(db.execute("select key, why from model_skip where until > ?", (time.time(),)).fetchall())
        finally:
            db.close()
    except sqlite3.Error:
        return {}


def skip(path, key, why, log=None, hours=SKIP_HOURS):
    if not path:
        return
    try:
        db = _skip_table(path)
        try:
            with db:
                db.execute("insert or replace into model_skip values (?, ?, ?)",
                           (key, time.time() + hours * 3600, why))
        finally:
            db.close()
    except sqlite3.Error as e:
        if log:
            log(f"model skip not stored ({key}): {e}")
        return
    if log:
        log(f"{key} 记为 {hours:g} 小时内跳过，原因 {why}")


# The relay answers a model it has no channel for with 503 「分组 auto 下模型 X 无可用渠道」; 12-04 gpt-6-luna said
# so on every call for hours while gpt-6.1-sol answered. A retry of the same model can't get a channel, so the
# user's 「重试 3次不行就换模型」 moves to the next model at once for this answer.
# agy 12-07 14:42..: 「invalid model selection (--model "gemini-3.8-flash-high"): model … is not recognized as a known
# model」 on every call — the configured name is gone from the CLI, no retry can fix it.
NO_CHANNEL = re.compile(r"无可用渠道|no available channel|model_not_found|model not found|"
                        r"invalid model selection|not recognized as a known model", re.I)


# The route itself did not answer (2026-12-17..19: the oracle hosts were down and the local gateway fell back to a relay
# without the model; dsh/openai calls ended in 503 or a refused / reset connection): no model work happened.
# Phrases only: a status number in a body ("404: resource 503 not found") is the request's own failure.
ROUTE_FAILED = re.compile(r"ECONNREFUSED|ECONNRESET|connection refused|fetch failed|failed to connect|getaddrinfo|"
                          r"ENOTFOUND|service unavailable|bad gateway", re.I)


def route_failed(out):
    return bool(ROUTE_FAILED.search(str(out or "")))


def model_unavailable(out):
    return bool(NO_CHANNEL.search(str(out or "")))


def why_unavailable(out):
    m = NO_CHANNEL.search(str(out or ""))
    return ("模型不可用（" + m.group(0) + "）") if m else "模型不可用"


# #2492 12-07 16:22: the relay answered 403 「用户额度不足, 剩余额度: ＄-0.000008」 for gpt-6-luna and gpt-6.1-sol alike;
# eight 20 s calls on one empty account ran out the split-full round. The balance belongs to the account, so every
# model behind the same provider fails the same way until someone tops it up.
NO_BALANCE = re.compile(r"额度不足|余额不足|insufficient_quota|insufficient (?:balance|credit)|"
                        r"exceeded your current quota", re.I)


def balance_exhausted(out):
    return bool(NO_BALANCE.search(str(out or "")))
