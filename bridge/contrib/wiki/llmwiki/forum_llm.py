#!/usr/bin/env python3
"""论坛每日任务（forum_daily.py 写帖、forum_vote.py 投票）共用的模型线路。

线路：默认直接走 `ask ds`（relay 的 DeepSeek，付费，用户 12-08「用ds，我冲了」），失败按 30/90/270 秒退避重试。
不碰本机 magpie 的免费国模池：线上角色的轮也走那个池（每窗口 16 次请求），12-08 凌晨论坛投票开 12 线程
把它打满，线上 jingyu 连着 5 轮 Rate limit exceeded。要回到「先免费池、用完再 relay」设 FORUM_LLM_FREE=1。
每次调用都记进 stats：免费几次、relay 几次、字符数；cost() 给花费估计（只有 relay 调用算钱）。
密钥不在这里：relay 的 key 由 `ask` 自己从 ~/.cc-connect/secrets.env 读。
"""
import json
import os
import shutil
import subprocess
import sys
import threading
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(1, os.path.expanduser("~/wiki/bin"))
import llmjson  # noqa: E402

MODEL = "deepseek-v4.1-flash"
BACKOFF = (30, 90, 270)
USE_FREE = os.environ.get("FORUM_LLM_FREE", "0") == "1"
# 花费估计单价（美元/百万 token）：DeepSeek 官方价目是量级估计，不是账单；调高调低用环境变量。
PRICE_IN = float(os.environ.get("FORUM_PRICE_IN", "0.30"))
PRICE_OUT = float(os.environ.get("FORUM_PRICE_OUT", "0.60"))
CHARS_PER_TOKEN = 1.5  # 中文为主，约 1.5 字 1 token（保守取小，估计偏高）


class Llm:
    def __init__(self, log_path=None, sleep=time.sleep, relay=None, backoff=BACKOFF, max_tokens=16000, use_free=None):
        self.sleep, self.backoff, self.max_tokens = sleep, backoff, max_tokens
        self.use_free = USE_FREE if use_free is None else use_free
        self.relay_fn = relay or self._relay
        self.lock = threading.Lock()
        self.stats = {"free": 0, "relay": 0, "fail": 0, "chars_in": 0, "chars_out": 0, "relay_in": 0, "relay_out": 0}
        self.free = {j: llmjson.free_send(model=MODEL, json_mode=j, log_path=log_path, extra={"max_tokens": max_tokens})
                     for j in (True, False)}

    def _add(self, **kw):
        with self.lock:
            for k, v in kw.items():
                self.stats[k] += v

    @staticmethod
    def _flat(messages):
        if len(messages) == 1:
            return messages[0]["content"]
        return "\n\n".join(f"[{m['role']}]\n{m['content']}" for m in messages if m["role"] != "system")

    def _relay(self, messages):
        r = subprocess.run([shutil.which("ask") or "ask", "-t", str(self.max_tokens), "ds", self._flat(messages)],
                           capture_output=True, text=True, timeout=900)
        if r.returncode != 0 or not r.stdout.strip():
            raise RuntimeError("relay ask ds 失败：" + r.stderr[-200:])
        return r.stdout

    def sender(self, json_mode):
        def send(messages):
            cin = sum(len(m["content"]) for m in messages)
            err = None
            if not self.use_free:  # 默认：只走付费 DS，失败退避重试
                for n in range(len(self.backoff) + 1):
                    try:
                        out = self.relay_fn(messages)
                        self._add(relay=1, chars_in=cin, chars_out=len(out), relay_in=cin, relay_out=len(out))
                        return out
                    except Exception as e:
                        err = e
                        if n < len(self.backoff):
                            self.sleep(self.backoff[n])
                self._add(fail=1)
                raise RuntimeError(f"relay 的 DS 不通：{repr(err)[:160]}")
            for n in range(len(self.backoff) + 1):
                try:
                    out = self.free[json_mode](messages)
                    self._add(free=1, chars_in=cin, chars_out=len(out))
                    return out
                except Exception as e:  # 免费池一轮全断：429/5xx/断连/超时
                    err = e
                    if n < len(self.backoff):
                        self.sleep(self.backoff[n])
            try:  # 退避用完：付费 relay 的 DS
                out = self.relay_fn(messages)
            except Exception as e:
                self._add(fail=1)
                raise RuntimeError(f"免费池和 relay 都不通：免费={repr(err)[:120]} relay={repr(e)[:120]}")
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
