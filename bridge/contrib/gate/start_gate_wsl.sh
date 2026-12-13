# 由 gate_switch.py 通过 `ssh <host> wsl bash -s < start_gate_wsl.sh` 在 WSL 里前台运行。
# 注意：SSH 断开后 WSL 不一定会结束这个进程（2026-10-16 实测残留过），
# 所以启动前先清理本目录留下的旧闸门，离开局域网时由 stop_gate_wsl.sh 主动按 PID 结束。
# Kill guard copied verbatim from bridge/contrib/lead/killguard.sh (#2740); test_killguard.py keeps it identical.
kg_kill() {
  local sig=-TERM grp= p me=$$ sub=${BASHPID:-$$} pp=$PPID pg rc=0
  while [ $# -gt 0 ]; do
    case "$1" in
      -g) grp=-; shift ;;
      -[A-Z]*) sig=$1; shift ;;
      --) shift; break ;;
      -*) echo "kg_kill: refused option '$1' (signals by name only); nothing sent" >&2; return 2 ;;
      *) break ;;
    esac
  done
  [ $# -gt 0 ] || { echo "kg_kill: no pid given; nothing sent" >&2; return 2; }
  pg=$(ps -o pgid= -p "$me" | tr -d ' ')
  for p in "$@"; do
    case "$p" in ''|*[!0-9]*) echo "kg_kill: refused '$p': not an exact pid; nothing sent" >&2; return 2 ;; esac
    if [ "$p" -le 1 ] || [ "$p" -eq "$me" ] || [ "$p" -eq "$sub" ] || [ "$p" -eq "$pp" ] || [ "$p" -eq "${pg:-0}" ]; then
      echo "kg_kill: refused pid $p (0/1, this shell, its parent or its own group leader); nothing sent" >&2
      return 2
    fi
  done
  for p in "$@"; do kill "$sig" -- "$grp$p" 2>/dev/null || rc=1; done
  return $rc
}

set -e
D="${GATE_DIR:-$HOME/work/gate-cuda-20261016-155207}"
PORT="${GATE_PORT:-9930}"
cd "$D"

# 端口被占：是本目录的旧闸门就按 PID 结束；是别的程序就报错退出，不动它
for pid in $(ss -ltnpH "sport = :$PORT" 2>/dev/null | grep -o 'pid=[0-9]*' | cut -d= -f2 | sort -u); do
  cwd=$(readlink -f "/proc/$pid/cwd" 2>/dev/null || true)
  if [ "$cwd" = "$(readlink -f "$D")" ] && grep -q "gate.py" "/proc/$pid/cmdline" 2>/dev/null; then
    echo "[$(date '+%F %T')] 结束残留的旧闸门 PID $pid"
    kg_kill -TERM "$pid"
    for _ in $(seq 1 20); do kill -0 "$pid" 2>/dev/null || break; sleep 0.5; done
  else
    echo "[$(date '+%F %T')] 端口 $PORT 被其他程序占用（PID ${pid}，目录 ${cwd}），不启动" >&2
    exit 3
  fi
done

export GATE_MODEL="${GATE_MODEL:-$HOME/models/Qwen3.5-4B}"
export GATE_TEAM="$D/gate-team.json"
export GATE_LOG="$D/gate.jsonl"
echo "[$(date '+%F %T')] 启动闸门：${D}，模型 $GATE_MODEL"
exec "$HOME/venvs/gate/bin/python" -u gate.py
