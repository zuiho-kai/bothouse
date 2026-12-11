# Kill guard for shell scripts (#2740). Source this file, or keep a byte-identical copy of kg_kill
# (test_killguard.py compares every copy with this one).
#
#   kg_kill [-SIGNAL] [-g] PID...
#
# -SIGNAL is a name (-TERM, -KILL, -HUP ...); numbers are refused so `-1` can never mean anything.
# -g sends to the process group whose id is PID. Every PID is checked before anything is sent: exact
# digits only, not 0/1, not this shell or subshell, not its parent, not its own process group leader.
# 12-10 21:26 an empty pid became `ps -o pgid= -p 1` -> `kill -9 -1` and killed every process of the user.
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
