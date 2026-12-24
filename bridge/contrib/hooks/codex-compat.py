"""Codex command/rollout adapter. Output decisions use the shared hook protocol.
Source: https://learn.chatgpt.com/docs/hooks (transcripts are version-dependent).
Dispatch uses spawn_agent.message; hook output must restore that argument name.
"""
import json
import os
import re
import tempfile


# A snapshot from Codex, never user text or shell output. Use only the latest one.
SESSION = r"(?:running|exited; poll to collect) [0-9]+(?:, *[0-9]+)*"
SNAPSHOT = re.compile(rf"<command_sessions>({SESSION}(?: \| {SESSION})*)</command_sessions>")


def adapt(payload):
    payload = dict(payload)
    inp = dict(payload.get("tool_input") or {})
    if payload.get("tool_name") in ("Bash", "exec_command", "shell_command", "shell"):
        payload["tool_name"] = "Bash"
        cmd = inp.get("command", inp.get("cmd", ""))
        # Codex canonical Bash input uses a string command. Never interpret an
        # argv list as shell syntax; it can contain quoted data.
        if isinstance(cmd, str):
            inp["command"] = cmd
        payload["tool_input"] = inp
    if payload.get("tool_name") in ("spawn_agent", "Agent"):
        payload["tool_name"] = "Agent"
        payload["tool_input"] = inp
    source = payload.get("transcript_path")
    if payload.get("hook_event_name") == "SubagentStop":
        source = payload.get("agent_transcript_path") or source
    entries = []
    pending = ""
    try:
        with open(source or "", encoding="utf-8") as f:
            for line in f:
                try:
                    event = json.loads(line)
                except ValueError:
                    continue
                if event.get("type") == "turn_context":
                    pending = ""
                elif event.get("type") in ("user", "assistant"):
                    entries.append(event)  # already a chat transcript
                elif event.get("type") == "response_item":
                    item = event.get("payload") or {}
                    if item.get("type") == "message" and item.get("role") == "user":
                        pending = ""
                    if item.get("type") == "message" and item.get("role") == "developer":
                        for part in item.get("content", []):
                            text = part.get("text", "") if isinstance(part, dict) else ""
                            if text.startswith("<command_sessions>"):
                                match = SNAPSHOT.fullmatch(text)
                                pending = match.group(1) if match else ""
                    elif item.get("type") == "message" and item.get("role") in ("user", "assistant"):
                        text = "\n".join(c.get("text", "") for c in item.get("content", [])
                                         if isinstance(c, dict) and c.get("type") in ("input_text", "output_text", "text"))
                        if text:
                            entries.append({"type": item["role"], "message": {"content": [{"type": "text", "text": text}]}})
                    elif item.get("type") in ("custom_tool_call", "local_shell_call"):
                        # 实看 11-06 rollout：codex 的 exec 是 custom_tool_call，input 是一段调 tools.exec_command 的脚本
                        cmd = item.get("input") or (item.get("action") or {}).get("command") or ""
                        entries.append({"type": "assistant", "message": {"content": [{
                            "type": "tool_use", "id": item.get("call_id"), "name": "Bash",
                            "input": {"command": cmd if isinstance(cmd, str) else " ".join(map(str, cmd))}}]}})
                    elif item.get("type") == "function_call":
                        try:
                            args = json.loads(item.get("arguments") or "{}")
                        except ValueError:
                            continue
                        name = item.get("name") or ""
                        if name in ("exec_command", "shell_command"):
                            name = "Bash"
                            args = dict(args, command=args.get("cmd", args.get("command", "")))
                        entries.append({"type": "assistant", "message": {"content": [{
                            "type": "tool_use", "id": item.get("call_id"), "name": name, "input": args}]}})
    except OSError:
        return payload, None
    fd, path = tempfile.mkstemp(prefix="codex-hook-", suffix=".jsonl")
    with os.fdopen(fd, "w", encoding="utf-8") as f:
        for event in entries:
            f.write(json.dumps(event, ensure_ascii=False) + "\n")
    if payload.get("hook_event_name") == "Stop" and not payload.get("stop_hook_active") and pending:
        payload["pending_commands"] = pending
    payload["transcript_path"] = path
    if payload.get("hook_event_name") == "SubagentStop":
        payload["agent_transcript_path"] = path
    return payload, path
