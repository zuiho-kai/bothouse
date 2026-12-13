#!/usr/bin/env -S uv run -q --script
# /// script
# requires-python = ">=3.11"
# dependencies = ["requests"]
# ///
"""videoread <video_path> [--prompt TEXT] [--model MODEL] [--base-url URL] [--json]

Analyze a local video via OpenAI Responses API native `video_read` (server mode):
  1. Upload via Files API (purpose=user_data)
  2. Call Responses API with `{"type": "video_read", "execution": "server"}`
  3. Delete the uploaded file in `finally` (logging sanitized cleanup failures)

Credentials (never passed on CLI): $VIDEOREAD_API_KEY, $OPENAI_API_KEY, or
~/.config/bothouse/videoread.env (mode 0600, optional API_KEY / BASE_URL / MODEL).
"""
import argparse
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
DEFAULT_MODEL = "gpt-6.3-astra"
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
        if k in ("API_KEY", "BASE_URL", "MODEL"):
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


def read_video(video_path: str, prompt: str, model: str, base_url: str, api_key: str) -> dict:
    p = Path(video_path).expanduser()
    if not p.exists() or not stat.S_ISREG(p.stat().st_mode):
        raise ValueError(f"video must be an existing regular file: {p}")
    base = _normalize_base(base_url)
    headers = {"Authorization": f"Bearer {api_key}", "User-Agent": "bothouse-videoread/0.1"}
    mime = mimetypes.guess_type(p.name)[0] or "video/mp4"

    with requests.Session() as s:
        s.trust_env = urlsplit(base).hostname not in ("127.0.0.1", "localhost", "::1")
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
            res = s.post(
                f"{base}/responses",
                headers={**headers, "Content-Type": "application/json"},
                json={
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
                allow_redirects=False,
                timeout=READ_TIMEOUT,
            )
            if not 200 <= res.status_code < 300:
                raise RuntimeError(f"responses failed (HTTP {res.status_code}): {_redact(res.text, api_key)}")
            body = res.json()
            if body.get("status") != "completed":
                err_detail = _redact(json.dumps(body.get("error") or ""), api_key)
                raise RuntimeError(f"response status={body.get('status')!r} {err_detail}".strip())
            answer, calls = _extract_answer(body)
            return {"answer": answer, "model": model, "calls": calls, "file_id": file_id}
        finally:
            try:
                d = s.delete(f"{base}/files/{file_id}", headers=headers, allow_redirects=False, timeout=DELETE_TIMEOUT)
                if not 200 <= d.status_code < 300:
                    print(f"[videoread] cleanup DELETE /files/{file_id} HTTP {d.status_code}: {_redact(d.text, api_key)}", file=sys.stderr)
            except Exception as exc:
                print(f"[videoread] cleanup DELETE /files/{file_id} error: {_redact(str(exc), api_key)}", file=sys.stderr)


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description="Analyze a local video via Responses API native video_read (server mode).")
    ap.add_argument("video", help="path to local video file")
    ap.add_argument("--prompt", default=DEFAULT_PROMPT, help="question or analysis prompt")
    ap.add_argument("--model", default="", help=f"model name (default: {DEFAULT_MODEL})")
    ap.add_argument("--base-url", default="", help=f"OpenAI-compatible base URL (default: {DEFAULT_BASE_URL})")
    ap.add_argument("--json", action="store_true", dest="json_out", help="emit JSON output")
    args = ap.parse_args(argv)

    api_key = ""
    try:
        file_cfg = _load_env_file(ENV_FILE)
        api_key = (os.environ.get("VIDEOREAD_API_KEY") or os.environ.get("OPENAI_API_KEY") or file_cfg.get("API_KEY", "")).strip()
        if not api_key:
            raise ValueError("missing API key: set VIDEOREAD_API_KEY, OPENAI_API_KEY, or ~/.config/bothouse/videoread.env")
        base_url = args.base_url or os.environ.get("VIDEOREAD_BASE_URL") or os.environ.get("OPENAI_BASE_URL") or file_cfg.get("BASE_URL") or DEFAULT_BASE_URL
        model = args.model or os.environ.get("VIDEOREAD_MODEL") or file_cfg.get("MODEL") or DEFAULT_MODEL
        result = read_video(args.video, args.prompt, model, base_url, api_key)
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
