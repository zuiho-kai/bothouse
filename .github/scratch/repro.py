"""Run the installed reflector.py the way the bothouse cron does, with synthetic data, and print rc + stderr."""
import datetime, json, os, subprocess, sys, tempfile, time
from pathlib import Path

gate = Path(sys.argv[1]).resolve()          # <data>/gate with v0.1.97 files
data = gate.parent
home = data.parent
win = os.name == "nt"

def run(label):
    cmd = f"$env:GATE_DEFAULT_BOT='p'; $env:GATE_WIKI='{home/'wiki'}'; $env:CODEMAP_DIR='{data/'codemaps'}'; & '{sys.executable}' -X utf8 -I '{gate/'reflector.py'}'" if win else \
          f"GATE_DEFAULT_BOT=p GATE_WIKI='{home/'wiki'}' CODEMAP_DIR='{data/'codemaps'}' '{sys.executable}' -X utf8 -I '{gate/'reflector.py'}'"
    argv = ["powershell.exe", "-NoProfile", "-NonInteractive", "-Command", cmd] if win else ["sh", "-c", cmd]
    env = dict(os.environ, BOTHOUSE_DATA_DIR=str(data), GATE_SETUP_DIR=str(data))
    r = subprocess.run(argv, capture_output=True, text=True, encoding="utf-8", errors="replace", env=env)
    print(f"=== {label}: rc={r.returncode}\n--- stdout\n{r.stdout[-1500:]}\n--- stderr\n{r.stderr[-3000:]}", flush=True)
    return r.returncode

(data / "sessions").mkdir(parents=True, exist_ok=True)
(home / "wiki").mkdir(exist_ok=True)
(home / "wiki" / "a.md").write_text("line one\nline two\n", encoding="utf-8")
run("first run (init state)")
time.sleep(1.2)
key = "discord:111:222"
t0 = time.strftime("%Y-%m-%d %H:%M:%S")
with open(gate / "push.jsonl", "a", encoding="utf-8") as fh:
    fh.write(json.dumps({"t": t0, "key": key, "bot": "p", "refs": ["a.md:1"]}, ensure_ascii=False) + "\n")
time.sleep(1.2)
ts = datetime.datetime.now().astimezone().isoformat(timespec="microseconds")
ts9 = ts[:26] + "123" + ts[26:]  # Go RFC3339Nano: 9 fractional digits
sess = {"user_sessions": {key: ["s1"]}, "sessions": {"s1": {"agent_type": "codex", "agent_session_id": "x",
        "history": [{"role": "assistant", "timestamp": ts9, "content": "照 a.md 做了，看 core/foo.go:12"}]}}}
(data / "sessions" / "p_abc.json").write_text(json.dumps(sess, ensure_ascii=False), encoding="utf-8")
# a later push so the turn counts as ended
time.sleep(1.2)
with open(gate / "push.jsonl", "a", encoding="utf-8") as fh:
    fh.write(json.dumps({"t": time.strftime("%Y-%m-%d %H:%M:%S"), "key": key, "bot": "p", "refs": []}) + "\n")
rc = run("second run (one ended turn)")
rc2 = run("third run")
print("RESULT", rc, rc2)
