#!/usr/bin/env -S uv run -q --script
# /// script
# requires-python = ">=3.11"
# dependencies = ["requests"]
# ///
"""videoread <video_path> --model MODEL [--prompt TEXT] [--base-url URL] [--mode MODE] [--json]

Analyze a local video via OpenAI Responses API:
  - server mode (default for non-Gemini models):
      1. Upload via Files API (purpose=user_data)
      2. Call Responses API with `{"type": "video_read", "execution": "server"}`
      3. Delete the uploaded file in `finally` (logging sanitized cleanup failures)
  - inline mode (auto-selected for gemini* models, or --mode inline):
      Send base64 data URI via `{"type": "input_video", "video_url": "data:..."}`
      in a single Responses API request (for gateways without /v1/files).

Credentials and defaults (never pass secrets on CLI): $VIDEOREAD_API_KEY,
$OPENAI_API_KEY, $VIDEOREAD_MODEL, or ~/.config/bothouse/videoread.env
(mode 0600, optional API_KEY / BASE_URL / MODEL / MODE).
"""
import argparse
import base64
import json
import mimetypes
import os
import re
import stat
import sys
from pathlib import Path
from urllib.parse import urlsplit, urlunsplit

import requests

DEFAULT_BASE_URL = "https://api.openai.com/v1"
DEFAULT_MODE = "auto"
DEFAULT_PROMPT = (
    "Analyze this video thoroughly, including visual scenes, camera movement, "
    "on-screen text, actions with timestamps, and speech or audio cues."
)
ENV_FILE = Path.home() / ".config/bothouse/videoread.env"
# source: bound error response snippet length
MAX_ERR_CHARS = 300
UPLOAD_TIMEOUT = 300
READ_TIMEOUT = 600
DELETE_TIMEOUT = 15


def _redact(text: str, secret: str = "") -> str:
    s = text or ""
    if secret:
        s = s.replace(secret, "[REDACTED]")
    s = re.sub(r"(?i)bearer\s+\S+", "Bearer [REDACTED]", s)
    s = re.sub(r"\bsk-[A-Za-z0-9_-]{8,}", "[REDACTED]", s)
    s = re.sub(r"https?://[^\s\"'<>]+", lambda m: _strip_url_secrets(m.group(0)), s)
    return s[:MAX_ERR_CHARS]


def _strip_url_secrets(raw: str) -> str:
    u = urlsplit(raw)
    host = u.hostname or ""
    if u.port:
        host = f"{host}:{u.port}"
    return urlunsplit((u.scheme, host, u.path, "", ""))


def _load_env_file(path: Path) -> dict[str, str]:
    if not path.exists():
        return {}
    st = path.stat()
    if not stat.S_ISREG(st.st_mode) or (os.name != "nt" and stat.S_IMODE(st.st_mode) != 0o600):
        raise ValueError(f"{path} must be a regular file with mode 0600")
    out: dict[str, str] = {}
    for raw in path.read_text(encoding="utf-8-sig").splitlines():
        line = raw.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        k, v = (x.strip() for x in line.split("=", 1))
        if k in ("API_KEY", "BASE_URL", "MODEL", "MODE"):
            out[k] = v.strip("\"'")
    return out


def _normalize_base(raw: str) -> str:
    u = urlsplit(raw.strip().rstrip("/"))
    if u.scheme not in ("http", "https") or not u.hostname or u.username or u.password or u.query or u.fragment:
        raise ValueError("base URL must be http(s) without credentials, query, or fragment")
    path = u.path.rstrip("/") or "/v1"
    return urlunsplit((u.scheme, u.netloc, path, "", ""))


def _extract_answer(resp: dict) -> tuple[str, int]:
    calls = sum(1 for item in resp.get("output") or [] if isinstance(item, dict) and item.get("type") == "video_read_call")
    text = (resp.get("output_text") or "").strip()
    if not text:
        parts = [
            c.get("text", "")
            for item in resp.get("output") or []
            if isinstance(item, dict) and item.get("type") == "message"
            for c in item.get("content") or []
            if isinstance(c, dict) and c.get("text")
        ]
        text = "\n".join(parts).strip()
    if not text:
        raise RuntimeError("response contained no answer text")
    return text, calls


def _resolve_mode(mode: str, model: str) -> str:
    m = (mode or DEFAULT_MODE).strip().lower()
    if m == "auto":
        return "inline" if model.strip().lower().startswith("gemini") else "server"
    if m in ("server", "inline"):
        return m
    raise ValueError(f"unsupported mode {mode!r}; expected auto, server, or inline")


def _post_responses(
    s: requests.Session,
    base: str,
    headers: dict[str, str],
    payload: dict,
    api_key: str,
    *,
    allow_missing_status: bool = False,
) -> tuple[str, int]:
    res = s.post(
        f"{base}/responses",
        headers={**headers, "Content-Type": "application/json"},
        json=payload,
        allow_redirects=False,
        timeout=READ_TIMEOUT,
    )
    if not 200 <= res.status_code < 300:
        raise RuntimeError(f"responses failed (HTTP {res.status_code}): {_redact(res.text, api_key)}")
    body = res.json()
    status = body.get("status")
    if body.get("error") or (status != "completed" and not (allow_missing_status and status is None)):
        err_detail = _redact(json.dumps(body.get("error") or ""), api_key)
        raise RuntimeError(f"response status={status!r} {err_detail}".strip())
    return _extract_answer(body)


def read_video(
    video_path: str,
    prompt: str,
    model: str,
    base_url: str,
    api_key: str,
    mode: str = DEFAULT_MODE,
) -> dict:
    p = Path(video_path).expanduser()
    if not p.exists() or not stat.S_ISREG(p.stat().st_mode):
        raise ValueError(f"video must be an existing regular file: {p}")
    resolved_mode = _resolve_mode(mode, model)
    base = _normalize_base(base_url)
    headers = {"Authorization": f"Bearer {api_key}", "User-Agent": "bothouse-videoread/0.1"}
    guessed_mime = mimetypes.guess_type(p.name)[0]
    if resolved_mode == "inline" and guessed_mime and not guessed_mime.startswith("video/"):
        raise ValueError(f"inline mode expects a video file, got {guessed_mime}: {p}")
    mime = guessed_mime or "video/mp4"

    with requests.Session() as s:
        s.trust_env = urlsplit(base).hostname not in ("127.0.0.1", "localhost", "::1")
        if resolved_mode == "inline":
            b64 = base64.b64encode(p.read_bytes()).decode("ascii")
            answer, _ = _post_responses(
                s,
                base,
                headers,
                {
                    "model": model,
                    "input": [{
                        "role": "user",
                        "content": [
                            {"type": "input_video", "video_url": f"data:{mime};base64,{b64}"},
                            {"type": "input_text", "text": prompt},
                        ],
                    }],
                },
                api_key,
                allow_missing_status=True,
            )
            return {"answer": answer, "model": model, "mode": "inline", "calls": 0, "file_id": None}

        with p.open("rb") as fh:
            up = s.post(
                f"{base}/files",
                headers=headers,
                data={"purpose": "user_data"},
                files={"file": (p.name, fh, mime)},
                allow_redirects=False,
                timeout=UPLOAD_TIMEOUT,
            )
        if not 200 <= up.status_code < 300:
            raise RuntimeError(f"upload failed (HTTP {up.status_code}): {_redact(up.text, api_key)}")
        file_id = (up.json() or {}).get("id")
        if not file_id:
            raise RuntimeError("upload response missing file id")

        try:
            answer, calls = _post_responses(
                s,
                base,
                headers,
                {
                    "model": model,
                    "tools": [{"type": "video_read", "execution": "server"}],
                    "input": [{
                        "role": "user",
                        "content": [
                            {"type": "input_video_reference", "execution": "server", "file_id": file_id},
                            {"type": "input_text", "text": prompt},
                        ],
                    }],
                },
                api_key,
            )
            return {"answer": answer, "model": model, "mode": "server", "calls": calls, "file_id": file_id}
        finally:
            try:
                d = s.delete(f"{base}/files/{file_id}", headers=headers, allow_redirects=False, timeout=DELETE_TIMEOUT)
                if not 200 <= d.status_code < 300:
                    print(f"[videoread] cleanup DELETE /files/{file_id} HTTP {d.status_code}: {_redact(d.text, api_key)}", file=sys.stderr)
            except Exception as exc:
                print(f"[videoread] cleanup DELETE /files/{file_id} error: {_redact(str(exc), api_key)}", file=sys.stderr)


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description="Analyze a local video via Responses API (server video_read or inline input_video).")
    ap.add_argument("video", help="path to local video file")
    ap.add_argument("--prompt", default=DEFAULT_PROMPT, help="question or analysis prompt")
    ap.add_argument("--model", default="", help="model name (or set VIDEOREAD_MODEL / MODEL in videoread.env)")
    ap.add_argument("--base-url", default="", help=f"OpenAI-compatible base URL (default: {DEFAULT_BASE_URL})")
    ap.add_argument("--mode", default="", help=f"video input mode: auto, server, or inline (default: {DEFAULT_MODE})")
    ap.add_argument("--json", action="store_true", dest="json_out", help="emit JSON output")
    args = ap.parse_args(argv)

    api_key = ""
    try:
        file_cfg = _load_env_file(ENV_FILE)
        api_key = (os.environ.get("VIDEOREAD_API_KEY") or os.environ.get("OPENAI_API_KEY") or file_cfg.get("API_KEY", "")).strip()
        if not api_key:
            raise ValueError("missing API key: set VIDEOREAD_API_KEY, OPENAI_API_KEY, or ~/.config/bothouse/videoread.env")
        model = (args.model or os.environ.get("VIDEOREAD_MODEL") or file_cfg.get("MODEL", "")).strip()
        if not model:
            raise ValueError("missing model: pass --model, set VIDEOREAD_MODEL, or set MODEL in ~/.config/bothouse/videoread.env")
        base_url = args.base_url or os.environ.get("VIDEOREAD_BASE_URL") or os.environ.get("OPENAI_BASE_URL") or file_cfg.get("BASE_URL") or DEFAULT_BASE_URL
        mode = args.mode or os.environ.get("VIDEOREAD_MODE") or file_cfg.get("MODE") or DEFAULT_MODE
        result = read_video(args.video, args.prompt, model, base_url, api_key, mode=mode)
    except Exception as exc:
        print(f"[videoread] {_redact(str(exc), api_key)}", file=sys.stderr)
        return 1

    if args.json_out:
        print(json.dumps(result, ensure_ascii=False, indent=2))
    else:
        print(result["answer"])
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
