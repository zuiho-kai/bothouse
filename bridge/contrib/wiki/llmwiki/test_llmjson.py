"""llmjson: local JSON repair, error pinpointing, re-ask loop, and hand-rolled call guard."""
import json, os, subprocess, sys, tempfile
from pathlib import Path

import pytest

sys.path.insert(0, str(Path(__file__).resolve().parent))
import llmjson

HERE = Path(__file__).resolve().parent


def test_unescaped_inner_quotes_fixture_parses():
    # Synthetic model reply containing unescaped ASCII double quotes inside a JSON string value.
    raw = (HERE / "fixtures/llmjson/unescaped-quotes.txt").read_text(encoding="utf-8")
    with pytest.raises(json.JSONDecodeError):
        json.loads(raw[raw.find("{"):])
    d = llmjson.loads(raw)
    assert 'toggle "on" once verified' in d["pending"][0]["source"]


@pytest.mark.parametrize("raw,want", [
    ('```json\n{"a": 1,}\n```', {"a": 1}),
    ('好的，结果如下：{"a": "x\ny"} 以上', {"a": "x\ny"}),
    ('{"a": [1, 2', {"a": [1, 2]}),
    ('{"a": "b"}\n{"c": 1}', {"a": "b"}),
    ('{"why": "他说"好"。", "n": 1}', {"why": '他说"好"。', "n": 1}),
])
def test_loads_repairs(raw, want):
    assert llmjson.loads(raw) == want


def test_loads_names_the_place():
    with pytest.raises(ValueError) as e:
        llmjson.loads('{"why":"他说"好","了"}')
    assert "第 1 行" in str(e.value) and "⟦这里⟧" in str(e.value)


def test_ask_reasks_with_error_then_succeeds():
    seen = []

    def send(messages):
        seen.append(messages)
        return "我觉得是 yes" if len(seen) == 1 else '{"answer": "yes"}'

    assert llmjson.ask("判一下", send=send) == {"answer": "yes"}
    second = seen[1]
    assert second[-2] == {"role": "assistant", "content": "我觉得是 yes"}
    assert "没有 JSON" in second[-1]["content"]


def test_ask_check_feedback_and_failed_label():
    replies = iter(['{"x": 1}'] * 3)
    with pytest.raises(llmjson.Failed) as e:
        llmjson.ask("p", label="题 17", send=lambda m: next(replies), check=lambda o: "缺 answer")
    assert e.value.label == "题 17" and len(e.value.errors) == 3 and "题 17" in str(e.value)


def test_ask_clips_long_material():
    got = []
    llmjson.ask("字" * 100, limit=10, send=lambda m: got.append(m) or "{}")
    assert got[0][-1]["content"].startswith("字" * 10) and "截掉 90 字" in got[0][-1]["content"]


def test_ask_custom_parse():
    def parse(t):
        if "===TITLE===" not in t:
            raise ValueError("缺 ===TITLE=== 段")
        return t.split("===TITLE===")[1].strip()
    replies = iter(["随便写写", "===TITLE===\n标题"])
    assert llmjson.ask("p", parse=parse, send=lambda m: next(replies)) == "标题"


def test_guard_blocks_new_handrolled_call(tmp_path):
    git = lambda *a: subprocess.run(["git", "-C", str(tmp_path), *a], check=True, capture_output=True)
    git("init", "-q"); git("config", "user.email", "t@t"); git("config", "user.name", "t")
    (tmp_path / "old.py").write_text('URL = "http://x/v1/chat/completions"\n')
    git("add", "."); git("-c", "core.hooksPath=/dev/null", "commit", "-qm", "old")
    assert llmjson.guard(str(tmp_path)) == 0
    (tmp_path / "old.py").write_text('URL = "http://x/v1/chat/completions"\nprint(1)\n')  # 老行不动：放行
    (tmp_path / "ok.py").write_text("import llmjson\nllmjson.ask('p')\n")
    git("add", ".")
    assert llmjson.guard(str(tmp_path)) == 0
    (tmp_path / "new.py").write_text('import requests\nr = requests.post(u, json={"response_format": 1})\n')
    git("add", ".")
    assert llmjson.guard(str(tmp_path)) == 1


def test_http_send_and_free_send_require_config(monkeypatch):
    monkeypatch.delenv("BOTHOUSE_AUX_BASE_URL", raising=False)
    monkeypatch.delenv("BOTHOUSE_AUX_MODEL", raising=False)
    monkeypatch.delenv("BOTHOUSE_AUX_FREE_PROVIDERS", raising=False)
    monkeypatch.setattr(llmjson, "BASE", "")
    monkeypatch.setattr(llmjson, "MODEL", "")
    monkeypatch.setattr(llmjson, "FREE_PROVIDERS", ())
    with pytest.raises(ValueError, match="not configured"):
        llmjson.http_send([{"role": "user", "content": "x"}])
    send = llmjson.free_send()
    with pytest.raises(ValueError, match="configured providers"):
        send([{"role": "user", "content": "x"}])


def test_free_send_skips_busy_provider_never_relay(tmp_path, monkeypatch):
    import urllib.error
    asked = []

    def fake(messages, model=None, meta=None, **kw):
        asked.append(model)
        if model.startswith("pool-a/"):
            raise urllib.error.HTTPError("u", 429, "busy", {}, None)
        meta["provider"] = model.split("/")[0]
        return '{"a": 1}'

    monkeypatch.setattr(llmjson, "http_send", fake)
    log = tmp_path / "calls.jsonl"
    send = llmjson.free_send(model="fast-model", providers=("pool-a", "pool-b"), log_path=str(log))
    assert send([{"role": "user", "content": "x"}]) == '{"a": 1}'
    assert asked == ["pool-a/fast-model", "pool-b/fast-model"]
    recs = [json.loads(l) for l in log.read_text().splitlines()]
    assert [(r["asked"], r["ok"]) for r in recs] == [("pool-a", False), ("pool-b", True)]
    assert recs[0]["status"] == 429 and recs[1]["provider"] == "pool-b"
    assert all("relay" not in m for m in asked)
