#!/bin/bash
# 一键同步闸门：gate.py / scorer_torch.py / gate-team.json 改了以后运行。
#   bash ~/cc-connect/contrib/gate/sync_gate.sh
# 顺序很重要：先停切换器（它退出时会按 PID 停掉 Windows 上旧目录的闸门），
# 再部署到 Windows 的一个新目录（不覆盖旧目录），改脚本默认目录，最后启动切换器。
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

set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# 必须给：GPU 机器的 SSH 目标、它的 Windows 用户目录在 WSL 里的路径（scp 传到 Windows 用户目录）
HOST="${SWITCH_HOST:?先设 SWITCH_HOST=<user@GPU 机器>（SSH 目标）}"
: "${SWITCH_TS_IP:?先设 SWITCH_TS_IP=<GPU 机器的 tailscale IP>（第 4 步启动的切换器要用）}"
WIN_HOME="${SWITCH_WIN_HOME:?先设 SWITCH_WIN_HOME=<WSL 里看到的 Windows 用户目录，形如 /mnt/c/Users/<你的用户名>>}"
TEAM="${GATE_TEAM_FILE:-$HOME/.cc-connect/gate-team.json}"  # 默认：向导写的团队文件
PORT="${SWITCH_PORT:-9930}"
NAME="gate-cuda-$(date +%Y%m%d-%H%M%S)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

python3 -c "import json,sys; json.load(open(sys.argv[1]))" "$TEAM" || { echo "团队文件不是合法 JSON：$TEAM"; exit 1; }

# 1. 停切换器
PID="$(lsof -nP -iTCP:"$PORT" -sTCP:LISTEN -t 2>/dev/null || true)"
if [ -n "$PID" ]; then
  echo "停切换器 PID $PID"
  kg_kill -TERM $PID
  for _ in $(seq 1 30); do kill -0 "$PID" 2>/dev/null || break; sleep 1; done
  kill -0 "$PID" 2>/dev/null && { echo "切换器 30 秒没退出，停止同步"; exit 1; }
fi

# 2. 打包并部署到 Windows 新目录
mkdir -p "$TMP/$NAME"
cp "$HERE/gate.py" "$TMP/$NAME/gate.py"
cp "$HERE/scorer_torch.py" "$TMP/$NAME/scorer.py"
# gate.py 运行时要 import 的同目录模块（ctxsvc 又用到 wiki_search，gate/lead 用 datadir）；漏一个远端闸门就起不来。
GATE_MODULES="ctxsvc.py standing_limits.json datadir.py filelock.py forum_page.py forum_scores.py forum_threads.py lead.py memvote.py reflector.py score_night.py scorecard.py scorer_remote.py wiki_search.py vector_search.py sources.py dshcat.js"
for f in $GATE_MODULES; do cp "$HERE/$f" "$TMP/$NAME/$f"; done
cp "$HERE/../wiki/llmwiki/forum_rules.py" "$TMP/$NAME/forum_rules.py"  # forum_scores 引的标注规则，在 wiki 程序目录
cp "$TEAM" "$TMP/$NAME/gate-team.json"
COPYFILE_DISABLE=1 tar -C "$TMP" -czf "$TMP/$NAME.tgz" "$NAME"
scp -q -o BatchMode=yes "$TMP/$NAME.tgz" "$HOST:$NAME.tgz"
cat > "$TMP/deploy.sh" <<EOF
set -e
D=\$HOME/work/$NAME
[ -e "\$D" ] && { echo "\$D 已存在，不覆盖"; exit 1; }
mkdir -p "\$D" && tar -xzf $WIN_HOME/$NAME.tgz -C "\$D" --strip-components=1 2>/dev/null
echo "已部署到 \${D}：\$(ls "\$D" | tr '\n' ' ')"
EOF
ssh -o BatchMode=yes "$HOST" wsl bash -s < "$TMP/deploy.sh"

# 3. 启动/停止脚本指向新目录
sed -i '' -E "s#(GATE_DIR:-\\\$HOME/work/)[^}]*}#\1$NAME}#" "$HERE/start_gate_wsl.sh" "$HERE/stop_gate_wsl.sh"
grep -h "GATE_DIR:-" "$HERE/start_gate_wsl.sh"

# 4. 启动切换器（不挂在任何会话上）
mkdir -p "$HOME/.cc-connect-gate-switch"
nohup python3 -u "$HERE/gate_switch.py" > "$HOME/.cc-connect-gate-switch/switch.out" 2>&1 &
echo "切换器已启动 PID $!，等待远端闸门加载…"
for _ in $(seq 1 40); do
  s="$(curl -s -m 2 "localhost:$PORT/status" || true)"
  case "$s" in *'"mode": "gpu"'*) echo "$s"; exit 0;; esac
  sleep 3
done
echo "2 分钟内没进入 GPU 模式（离线时这是正常的，会用本地规则）：$s"
