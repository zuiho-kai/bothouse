#!/usr/bin/env python3
"""论坛每日任务（forum_daily.py 写帖、forum_vote.py 投票）共用的模型线路。

默认走显式配置的 OpenAI 兼容端点（FORUM_LLM_BASE/FORUM_LLM_MODEL/FORUM_LLM_API_KEY 或
BOTHOUSE_AUX_BASE_URL/BOTHOUSE_AUX_MODEL/BOTHOUSE_AUX_API_KEY），失败按 30/90/270 秒退避重试；
未配置时立即报错，不静默调用特定厂商或私有 CLI。设 FORUM_LLM_FREE=1 且配置 BOTHOUSE_AUX_FREE_PROVIDERS 时，
先尝试免费 provider 列表，全部失败再回退主端点。
"""
import json
import os
import sys
import threading
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(1, os.path.expanduser("~/wiki/bin"))
import llmjson  # noqa: E402

BASE = (os.environ.get("FORUM_LLM_BASE") or os.environ.get("BOTHOUSE_AUX_BASE_URL", "")).strip()
MODEL = (os.environ.get("FORUM_LLM_MODEL") or os.environ.get("BOTHOUSE_AUX_MODEL", "")).strip()
API_KEY = (os.environ.get("FORUM_LLM_API_KEY") or os.environ.get("BOTHOUSE_AUX_API_KEY", "")).strip()
BACKOFF = (30, 90, 270)
USE_FREE = os.environ.get("FORUM_LLM_FREE", "0") == "1"
# 花费估计单价（美元/百万 token）：仅作量级估计，调高调低用环境变量。
PRICE_IN = float(os.environ.get("FORUM_PRICE_IN", "0.30"))
PRICE_OUT = float(os.environ.get("FORUM_PRICE_OUT", "0.60"))
CHARS_PER_TOKEN = 1.5  # 中文为主，约 1.5 字 1 token（保守取小，估计偏高）


class Llm:
    def __init__(self, log_path=None, sleep=time.sleep, relay=None, backoff=BACKOFF, max_tokens=16000, use_free=None,
                 base=None, model=None, api_key=None):
        self.sleep, self.backoff, self.max_tokens = sleep, backoff, max_tokens
        self.use_free = USE_FREE if use_free is None else use_free
        self.base = BASE if base is None else base
        self.model = MODEL if model is None else model
        self.api_key = API_KEY if api_key is None else api_key
        self._builtin_relay = relay is None
        self.relay_fn = self._relay if relay is None else relay
        self.lock = threading.Lock()
        self.stats = {"free": 0, "relay": 0, "fail": 0, "chars_in": 0, "chars_out": 0, "relay_in": 0, "relay_out": 0}
        self.free = {j: llmjson.free_send(model=self.model or None, base=self.base or None, api_key=self.api_key or None,
                                          json_mode=j, log_path=log_path, task="forum_llm", extra={"max_tokens": max_tokens})
                     for j in (True, False)}

    def _add(self, **kw):
        with self.lock:
            for k, v in kw.items():
                self.stats[k] += v

    def _relay(self, messages, json_mode=False):
        base = (self.base or os.environ.get("FORUM_LLM_BASE") or os.environ.get("BOTHOUSE_AUX_BASE_URL", "")).strip() or None
        model = (self.model or os.environ.get("FORUM_LLM_MODEL") or os.environ.get("BOTHOUSE_AUX_MODEL", "")).strip() or None
        key = (self.api_key or os.environ.get("FORUM_LLM_API_KEY") or os.environ.get("BOTHOUSE_AUX_API_KEY", "")).strip() or None
        return llmjson.http_send(messages, base=base, model=model, api_key=key, json_mode=json_mode, task="forum_llm",
                                 extra={"max_tokens": self.max_tokens}, net_tries=1)

    def sender(self, json_mode):
        def _call_relay(messages):
            if self._builtin_relay:
                return self._relay(messages, json_mode=json_mode)
            return self.relay_fn(messages)

        def send(messages):
            cin = sum(len(m["content"]) for m in messages)
            err = None
            if not self.use_free:
                for n in range(len(self.backoff) + 1):
                    try:
                        out = _call_relay(messages)
                        self._add(relay=1, chars_in=cin, chars_out=len(out), relay_in=cin, relay_out=len(out))
                        return out
                    except ValueError:
                        self._add(fail=1)
                        raise
                    except Exception as e:
                        err = e
                        if n < len(self.backoff):
                            self.sleep(self.backoff[n])
                self._add(fail=1)
                raise RuntimeError(f"辅助模型端点不通：{repr(err)[:160]}")
            for n in range(len(self.backoff) + 1):
                try:
                    out = self.free[json_mode](messages)
                    self._add(free=1, chars_in=cin, chars_out=len(out))
                    return out
                except ValueError as e:
                    err = e
                    break
                except Exception as e:
                    err = e
                    if n < len(self.backoff):
                        self.sleep(self.backoff[n])
            try:
                out = _call_relay(messages)
            except ValueError:
                self._add(fail=1)
                raise
            except Exception as e:
                self._add(fail=1)
                raise RuntimeError(f"免费池和主端点都不通：免费={repr(err)[:120]} 主端点={repr(e)[:120]}")
            self._add(relay=1, chars_in=cin, chars_out=len(out), relay_in=cin, relay_out=len(out))
            return out
        return send

    def ask_json(self, prompt, label="", check=None):
        return llmjson.ask(prompt, label=label, check=check, send=self.sender(True))

    def ask_text(self, prompt, label="", parse=None, system=""):
        return llmjson.ask(prompt, label=label, parse=parse, system=system, send=self.sender(False))

    def cost(self):
        """花费估计（美元）：免费池 0；relay 按字数折 token。"""
        s = self.stats
        return (s["relay_in"] / CHARS_PER_TOKEN * PRICE_IN + s["relay_out"] / CHARS_PER_TOKEN * PRICE_OUT) / 1e6

    def tokens(self):
        s = self.stats
        return int((s["chars_in"] + s["chars_out"]) / CHARS_PER_TOKEN)


def log_line(path, *fields):
    """一轮一行：时间 | 任务 | 字段…（追加；目录不在就建）。"""
    os.makedirs(os.path.dirname(path), exist_ok=True)
    line = " | ".join([time.strftime("%F %T")] + [str(f) for f in fields])
    with open(path, "a", encoding="utf-8") as f:
        f.write(line + "\n")
    print(line, flush=True)
    return line


if __name__ == "__main__":  # 最小验证：回一句话
    llm = Llm()
    print(llm.sender(False)([{"role": "user", "content": "回一句话：你好"}]), llm.stats)
