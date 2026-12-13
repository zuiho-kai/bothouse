#!/bin/sh
# bothouse uninstaller (macOS, Linux): removes what every install method leaves behind, so a
# reinstall starts as a new user. It lists everything first and asks once before it removes anything.
#
#   curl -fsSL https://raw.githubusercontent.com/zuiho-kai/bothouse/main/uninstall.sh | sh
#   curl -fsSL https://raw.githubusercontent.com/zuiho-kai/bothouse/main/uninstall.sh | sh -s -- --yes   # no question
#
# What goes (only what exists is listed):
#   - the app: Bothouse.app in /Applications or ~/Applications (dmg), and its update leftovers
#   - the command: ~/.local/bin/bothouse (install.sh), old cc-connect, update leftovers, npm global packages
#   - the background service: launchd com.bothouse.service (and the old com.cc-connect.service),
#     systemd user unit bothouse.service / cc-connect.service
#   - running bothouse processes and what they started (channel page, DSH web, desktop pet, gate)
#   - data and settings: ~/.bothouse, ~/.cc-connect (old name), ~/.conest-collab (channel page),
#     the app's caches and web storage, the desktop pet's data, the computer-use driver and its data
#     (~/.bothouse/tools/cua-driver; its running driver is stopped with the other processes under ~/.bothouse)
#   - what bothouse wrote into other tools: its hooks in ~/.claude, its skills in ~/.agents/~/.claude/~/.gemini,
#     its channel plugins in DSH profiles
#   - the PATH line install.sh added to your shell config (only when nothing else is left in that folder)
# Kept on purpose: ~/wiki (your notes), your AI CLIs (claude, codex, ...), DSH itself, shared caches (npm, uv).
#
# Environment (same names as install.sh):
#   BOTHOUSE_DATA_DIR  data folder (default ~/.bothouse)
#   INSTALL_DIR        where install.sh put bothouse (default ~/.local/bin)
#   BOTHOUSE_APP_DIRS  folders searched for Bothouse.app (default: /Applications ~/Applications)
# On Windows use uninstall.ps1 (PowerShell):
#   irm https://raw.githubusercontent.com/zuiho-kai/bothouse/main/uninstall.ps1 | iex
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

set -u

# Everything runs from main, called on the last line: a `curl | sh` cut short runs nothing.
main() {
  yes=0
  for a in "$@"; do
    case "$a" in
      -y|--yes) yes=1 ;;
      -h|--help) sed -n '2,27p' "$0" 2>/dev/null | sed 's/^# \{0,1\}//'; return 0 ;;
      *) printf 'uninstall.sh: unknown argument %s (use --yes to skip the question)\n' "$a" >&2; return 2 ;;
    esac
  done

  case "${LC_ALL:-${LC_MESSAGES:-${LANG:-}}}" in zh*) zh=1 ;; *) zh=0 ;; esac
  m() { if [ "$zh" = 1 ]; then printf '%s' "$2"; else printf '%s' "$1"; fi; }  # m "english" "中文"
  say() { printf '%s\n' "$*"; }
  have() { command -v "$1" >/dev/null 2>&1; }

  os=$(uname -s)
  case "$os" in
    Darwin|Linux) ;;
    MINGW*|MSYS*|CYGWIN*) say "$(m "This is Windows: in PowerShell run" "这是 Windows：请在 PowerShell 里运行")   irm https://raw.githubusercontent.com/zuiho-kai/bothouse/main/uninstall.ps1 | iex" >&2; return 1 ;;
    *) say "uninstall.sh: unsupported OS $os" >&2; return 1 ;;
  esac

  DATA="${BOTHOUSE_DATA_DIR:-$HOME/.bothouse}"
  INSTALL_DIR="${INSTALL_DIR:-$HOME/.local/bin}"
  APP_DIRS="${BOTHOUSE_APP_DIRS:-/Applications $HOME/Applications}"
  DSH_HOME_DIR="${DSH_HOME:-$HOME/.dsh}"
  CLAUDE_DIR="${CLAUDE_CONFIG_DIR:-$HOME/.claude}"
  uid=$(id -u)

  tmp=$(mktemp -d 2>/dev/null) || { mkdir -p "$HOME/.cache" && tmp=$(mktemp -d "$HOME/.cache/bothouse-uninstall.XXXXXX"); } || { say "uninstall.sh: cannot create a temp dir" >&2; return 1; }
  trap 'rm -rf "$tmp"' EXIT
  : >"$tmp/rm"; : >"$tmp/launchd"; : >"$tmp/systemd"; : >"$tmp/npm"; : >"$tmp/rc"; : >"$tmp/dsh"; : >"$tmp/match"

  # rm list: one path per line (paths may have spaces)
  add() { for p in "$@"; do if [ -e "$p" ] || [ -L "$p" ]; then grep -qxF "$p" "$tmp/rm" 2>/dev/null || printf '%s\n' "$p" >>"$tmp/rm"; fi; done; }
  # process match list: a running process whose command line contains one of these is ours
  match() { printf '%s\n' "$1" >>"$tmp/match"; }

  # ── 1. the program ────────────────────────────────────────────────
  for d in $APP_DIRS; do
    add "$d/Bothouse.app"
    for f in "$d"/.Bothouse.app.*; do add "$f"; done   # update leftovers (core/update_app.go)
    match "$d/Bothouse.app/"
  done
  for n in bothouse cc-connect; do
    add "$INSTALL_DIR/$n"
    for f in "$INSTALL_DIR/$n".old* "$INSTALL_DIR/$n".failed-* "$INSTALL_DIR/$n".update-pending; do add "$f"; done
    match "$INSTALL_DIR/$n"
  done
  # links uv drops into ~/.local/bin when bothouse installs its Python (python3.12 -> <data>/tools/python/...)
  for f in "$INSTALL_DIR"/* "$HOME/.local/bin"/*; do
    [ -L "$f" ] || continue
    case "$(readlink "$f")" in "$DATA"/*|"$HOME/.bothouse"/*|"$HOME/.cc-connect"/*) add "$f" ;; esac
  done
  # a copy someone put elsewhere on PATH (not npm's: npm removes its own below)
  for n in bothouse cc-connect; do
    p=$(command -v "$n" 2>/dev/null || true)
    case "$p" in /*) ;; *) continue ;; esac
    case "$p" in */node_modules/*) continue ;; esac
    if [ -L "$p" ] && readlink "$p" | grep -q node_modules; then continue; fi
    add "$p"; match "$p"
  done

  # npm global packages (bothouse never publishes one; these are the names people installed by hand)
  if have npm; then
    for pkg in bothouse bothouse-dsh cc-connect; do
      if npm ls -g --depth=0 "$pkg" >/dev/null 2>&1; then printf '%s\n' "$pkg" >>"$tmp/npm"; fi
    done
  fi

  # ── 2. the background service ─────────────────────────────────────
  if [ "$os" = Darwin ]; then
    la="$HOME/Library/LaunchAgents"
    parked="$HOME/Library/Application Support/bothouse/launchd"
    for f in "$la"/com.bothouse.*.plist "$la"/com.cc-connect.service.plist "$parked"/*.plist; do
      [ -f "$f" ] || continue
      label=$(basename "$f" .plist)
      printf '%s\t%s\n' "$label" "$f" >>"$tmp/launchd"
      add "$f"
    done
  else
    for u in bothouse.service cc-connect.service; do
      f="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user/$u"
      if [ -f "$f" ]; then printf '%s\n' "$u" >>"$tmp/systemd"; add "$f"; fi
    done
  fi

  # ── 3. data and settings ──────────────────────────────────────────
  add "$DATA" "$HOME/.bothouse" "$HOME/.cc-connect" "$HOME/.conest-collab"
  [ -n "${CONEST_COLLAB_DATA:-}" ] && add "$CONEST_COLLAB_DATA"
  match "$DATA/"; match "$HOME/.bothouse/"; match "$HOME/.cc-connect/"; match "$HOME/.conest-collab"
  add "$DSH_HOME_DIR/dsh-pet"
  if [ "$os" = Darwin ]; then
    L="$HOME/Library"
    add "$L/Application Support/bothouse" "$L/Application Support/dsh-pet-electron-helper" "$L/Application Support/dsh-pet" \
      "$L/Caches/bothouse" "$L/Caches/ai.bothouse.desktop" "$L/WebKit/ai.bothouse.desktop" "$L/WebKit/bothouse" \
      "$L/Preferences/ai.bothouse.desktop.plist" "$L/Saved Application State/ai.bothouse.desktop.savedState"
    for f in "$L/HTTPStorages/ai.bothouse.desktop"* "$L/HTTPStorages/bothouse"*; do add "$f"; done
  else
    C="${XDG_CONFIG_HOME:-$HOME/.config}"
    add "$C/dsh-pet-electron-helper" "$C/dsh-pet" "${XDG_CACHE_HOME:-$HOME/.cache}/bothouse"
  fi

  # ── 4. what bothouse wrote into other tools ───────────────────────
  # skills it writes at every start (core/agent_tools.go): ~/.agents/skills/<name>, linked from ~/.claude and ~/.gemini
  for s in bothouse-peek bothouse-watchvid bothouse-websearch; do
    add "$HOME/.agents/skills/$s"
    for r in "$CLAUDE_DIR/skills" "$HOME/.gemini/skills"; do
      if [ -L "$r/$s" ]; then add "$r/$s"; fi
    done
  done
  # global hooks in the user's own Claude Code (bothouse setup hooks --global; core/global_hooks.go)
  hooks=0
  if grep -q -- '--cc-global' "$CLAUDE_DIR/settings.json" 2>/dev/null || grep -q 'conest:hooks' "$CLAUDE_DIR/CLAUDE.md" 2>/dev/null ||
     grep -q 'conest:agent long-task' "$CLAUDE_DIR/agents/long-task.md" 2>/dev/null || [ -e "$CLAUDE_DIR/.bothouse" ] ||
     ls "$CLAUDE_DIR"/settings.json.bothouse-*.bak >/dev/null 2>&1; then
    hooks=1
  fi
  # DSH profiles that load bothouse's channel plugins (dsh/install.sh, core/management_plugins.go)
  for pj in "$DSH_HOME_DIR"/profiles/*/package.json; do
    [ -f "$pj" ] || continue
    if grep -q -E '"(conest-collab|bothouse-dsh|@deepseek-ai/dsh-experimental-client-ui-discord)"' "$pj"; then
      printf '%s\n' "$(basename "$(dirname "$pj")")" >>"$tmp/dsh"
    fi
  done

  # ── 5. PATH line from install.sh ──────────────────────────────────
  for rc in "$HOME/.zshrc" "$HOME/.bash_profile" "$HOME/.bashrc" "$HOME/.profile" "$HOME/.config/fish/config.fish"; do
    [ -f "$rc" ] || continue
    if grep -qxF "export PATH=\"$INSTALL_DIR:\$PATH\"" "$rc" || grep -qxF "fish_add_path -m $INSTALL_DIR" "$rc"; then
      printf '%s\n' "$rc" >>"$tmp/rc"
    fi
  done

  # ── 6. running processes ──────────────────────────────────────────
  # ps first; pgrep where ps may not run (sandboxes refuse the setuid ps on macOS)
  ps -axo pid=,command= >"$tmp/ps" 2>/dev/null || ps -eo pid=,args= >"$tmp/ps" 2>/dev/null ||
    pgrep -lf . >"$tmp/ps" 2>/dev/null || pgrep -af . >"$tmp/ps" 2>/dev/null || : >"$tmp/ps"
  : >"$tmp/pids"
  while IFS= read -r line; do
    pid=$(printf '%s' "$line" | awk '{print $1}')
    cmd=$(printf '%s' "$line" | sed 's/^ *[0-9]* //')
    [ "$pid" = "$$" ] && continue
    case "$cmd" in *uninstall.sh*) continue ;; esac
    while IFS= read -r pat; do
      [ -n "$pat" ] || continue
      case "$cmd" in *"$pat"*) printf '%s\t%s\n' "$pid" "$cmd" >>"$tmp/pids"; break ;; esac
    done <"$tmp/match"
  done <"$tmp/ps"

  # ── list and ask once ─────────────────────────────────────────────
  if [ ! -s "$tmp/rm" ] && [ ! -s "$tmp/npm" ] && [ ! -s "$tmp/rc" ] && [ ! -s "$tmp/dsh" ] && [ ! -s "$tmp/pids" ] && [ "$hooks" = 0 ]; then
    say "$(m "Nothing of bothouse found on this computer. Nothing to remove." "这台电脑上没有找到 bothouse 的东西，不用卸载。")"
    return 0
  fi
  say "$(m "bothouse uninstall will remove:" "bothouse 卸载将删除下面这些：")"
  if [ -s "$tmp/pids" ]; then
    say "  $(m "Stop these running processes:" "结束这些正在运行的进程：")"
    cut -c1-160 "$tmp/pids" | sed 's/^/    /'
  fi
  if [ -s "$tmp/launchd" ] || [ -s "$tmp/systemd" ]; then
    say "  $(m "Remove the background service:" "移除后台服务：")"
    cut -f1 "$tmp/launchd" | sort -u | sed 's/^/    launchd /'
    sed 's/^/    systemd --user /' "$tmp/systemd"
  fi
  if [ -s "$tmp/npm" ]; then
    say "  $(m "npm global packages:" "npm 全局包：")"
    sed 's/^/    npm uninstall -g /' "$tmp/npm"
  fi
  if [ -s "$tmp/rm" ]; then
    say "  $(m "Delete files and folders:" "删除文件和文件夹：")"
    while IFS= read -r p; do
      sz=$(du -sh "$p" 2>/dev/null | cut -f1)
      say "    $p${sz:+  ($sz)}"
    done <"$tmp/rm"
  fi
  if [ "$hooks" = 1 ]; then
    say "  $(m "Take bothouse's hooks out of" "从下面的配置里去掉 bothouse 加的 hook")  $CLAUDE_DIR (settings.json, CLAUDE.md, agents/long-task.md)"
  fi
  if [ -s "$tmp/dsh" ]; then
    say "  $(m "Take the bothouse channel plugins out of these DSH profiles:" "从这些 DSH profile 里去掉 bothouse 的频道插件：")"
    sed "s|^|    $DSH_HOME_DIR/profiles/|" "$tmp/dsh"
  fi
  if [ -s "$tmp/rc" ]; then
    say "  $(m "The PATH line install.sh added (only if $INSTALL_DIR is empty afterwards), in:" "install.sh 加的 PATH 那一行（删完后 $INSTALL_DIR 里没有别的文件才去掉），在：")"
    sed 's/^/    /' "$tmp/rc"
  fi
  say "  $(m "Kept: ~/wiki (your notes), your AI CLIs, DSH itself, npm/uv caches." "保留：~/wiki（你的笔记）、你装的 AI 命令行工具、DSH 本身、npm/uv 缓存。")"
  say "  $(m "Your chats, roles, memory and settings in these folders are gone for good." "以上文件夹里的聊天记录、角色、记忆和设置删除后不能恢复。")"
  say ""

  if [ "$yes" != 1 ]; then
    if ! { : </dev/tty; } 2>/dev/null; then
      say "$(m "No terminal to ask on. Run it again with --yes to remove without asking:" "没有终端可以确认。不经确认直接删除请加 --yes：")" >&2
      say "  curl -fsSL https://raw.githubusercontent.com/zuiho-kai/bothouse/main/uninstall.sh | sh -s -- --yes" >&2
      return 1
    fi
    printf '%s' "$(m "Remove all of the above? [y/N] " "确认全部删除？[y/N] ")"
    read -r ans </dev/tty || ans=""
    case "$ans" in y|Y|yes|YES|是) ;; *) say "$(m "Cancelled. Nothing was changed." "已取消，什么都没改。")"; return 1 ;; esac
  fi

  # ── remove ───────────────────────────────────────────────────────
  # service first: launchd KeepAlive / systemd Restart would start what we stop next
  while IFS="$(printf '\t')" read -r label f; do
    [ -n "$label" ] || continue
    # only unload the job when launchd loaded it from this file: the same label from another
    # home folder (another account, a side-by-side copy) is not ours to stop
    loaded=$(launchctl print "gui/$uid/$label" 2>/dev/null | sed -n 's/^[[:space:]]*path = //p' | head -n 1)
    if [ -n "$loaded" ] && { [ "$loaded" = "$f" ] || [ "$loaded" = "$HOME/Library/LaunchAgents/$label.plist" ] || [ "$loaded" = "$HOME/Library/Application Support/bothouse/launchd/$label.plist" ]; }; then
      launchctl bootout "gui/$uid/$label" >/dev/null 2>&1 && say "$(m "stopped service" "已停止服务") $label"
    fi
  done <"$tmp/launchd"
  while IFS= read -r u; do
    [ -n "$u" ] || continue
    systemctl --user disable --now "$u" >/dev/null 2>&1 && say "$(m "stopped service" "已停止服务") $u"
  done <"$tmp/systemd"
  [ -s "$tmp/systemd" ] && systemctl --user daemon-reload >/dev/null 2>&1

  # hooks: the program's own switch does it exactly; without a program left, edit the files
  if [ "$hooks" = 1 ]; then
    bin=""
    for c in "$INSTALL_DIR/bothouse" $(for d in $APP_DIRS; do printf '%s\n' "$d/Bothouse.app/Contents/MacOS/bothouse"; done); do
      if [ -x "$c" ]; then bin="$c"; break; fi
    done
    if [ -n "$bin" ]; then
      "$bin" setup hooks off --global memory >/dev/null 2>&1
      "$bin" setup hooks off --global guards >/dev/null 2>&1
    fi
    strip_claude_hooks "$CLAUDE_DIR"
    rm -rf "$CLAUDE_DIR/.bothouse"
    # the backups bothouse wrote before each change of settings.json (core/global_hooks.go), the switch-off included
    for f in "$CLAUDE_DIR"/settings.json.bothouse-*.bak; do [ -f "$f" ] && rm -f "$f"; done
    say "$(m "removed bothouse hooks from" "已去掉 bothouse 的 hook：") $CLAUDE_DIR"
  fi

  # DSH profiles: DSH's own remove first; a profile it refuses (desktop) or a missing dsh gets the file edit
  while IFS= read -r prof; do
    [ -n "$prof" ] || continue
    pj="$DSH_HOME_DIR/profiles/$prof/package.json"
    if have dsh && dsh plugin --profile "$prof" remove -- conest-collab @deepseek-ai/dsh-experimental-client-ui-discord >/dev/null 2>&1 &&
       ! grep -q -E '"(conest-collab|bothouse-dsh|@deepseek-ai/dsh-experimental-client-ui-discord)"' "$pj"; then
      :
    else
      strip_dsh_profile "$pj"
    fi
    say "$(m "removed the channel plugins from DSH profile" "已从 DSH profile 去掉频道插件") $prof"
  done <"$tmp/dsh"

  # processes (the list taken above, plus anything started since by the same paths)
  if [ -s "$tmp/pids" ]; then
    cut -f1 "$tmp/pids" | while read -r pid; do kg_kill -TERM "$pid" 2>/dev/null; done
    i=0
    while [ $i -lt 10 ]; do
      alive=0
      for pid in $(cut -f1 "$tmp/pids"); do kill -0 "$pid" 2>/dev/null && alive=1; done
      [ "$alive" = 0 ] && break
      sleep 1; i=$((i + 1))
    done
    for pid in $(cut -f1 "$tmp/pids"); do kg_kill -KILL "$pid" 2>/dev/null; done
    say "$(m "stopped bothouse processes" "已结束 bothouse 进程")"
  fi

  while IFS= read -r pkg; do
    [ -n "$pkg" ] || continue
    npm uninstall -g "$pkg" >/dev/null 2>&1 && say "npm uninstall -g $pkg" || say "$(m "could not run" "没能执行") npm uninstall -g $pkg"
  done <"$tmp/npm"

  fail=0
  while IFS= read -r p; do
    [ -n "$p" ] || continue
    rm -rf "$p" 2>/dev/null
    if [ -e "$p" ] || [ -L "$p" ]; then
      say "$(m "could not delete" "删不掉") $p  ($(m "try: sudo rm -rf" "可试：sudo rm -rf") \"$p\")" >&2; fail=1
    fi
  done <"$tmp/rm"

  # PATH line: only when the folder holds nothing else (other tools, e.g. claude, also live in ~/.local/bin)
  if [ -s "$tmp/rc" ]; then
    if [ ! -d "$INSTALL_DIR" ] || [ -z "$(ls -A "$INSTALL_DIR" 2>/dev/null)" ]; then
      while IFS= read -r rc; do
        [ -n "$rc" ] || continue
        # grep -v exits 1 when no line is left (the file held only our line): that is still a success
        grep -vxF -e "export PATH=\"$INSTALL_DIR:\$PATH\"" -e "fish_add_path -m $INSTALL_DIR" "$rc" >"$tmp/rc.new"
        if [ $? -le 1 ] && cat "$tmp/rc.new" >"$rc"; then say "$(m "removed the PATH line from" "已去掉 PATH 那一行：") $rc"; fi
      done <"$tmp/rc"
    else
      say "$(m "kept the PATH line: $INSTALL_DIR still holds other programs" "保留 PATH 那一行：$INSTALL_DIR 里还有别的程序")"
    fi
  fi
  hash -r 2>/dev/null || true

  say ""
  if [ "$fail" = 0 ]; then
    say "$(m "bothouse is uninstalled. A new install starts as a new user:" "bothouse 已卸载干净。重新安装会是全新用户：")"
    say "  curl -fsSL https://raw.githubusercontent.com/zuiho-kai/bothouse/main/install.sh | sh"
    say "$(m "Open a new terminal so the shell forgets the old PATH." "请新开一个终端，让 shell 不再用旧的 PATH。")"
    return 0
  fi
  say "$(m "Some items could not be deleted (see above)." "有几项没删掉（见上）。")" >&2
  return 1
}

# strip_claude_hooks <dir>: hooks whose command carries --cc-global, the <!-- conest:hooks --> block in
# CLAUDE.md, and agents/long-task.md when bothouse wrote it. Needs python3 for the JSON; the program's
# own `setup hooks off --global` already did it when the program was still there.
strip_claude_hooks() {
  d="$1"
  if [ -f "$d/settings.json" ] && grep -q -- '--cc-global' "$d/settings.json" && command -v python3 >/dev/null 2>&1; then
    python3 -I - "$d/settings.json" <<'PY' || true
import json, sys
p = sys.argv[1]
s = json.load(open(p, encoding="utf-8"))
hooks = s.get("hooks") or {}
for ev in list(hooks):
    groups = []
    for g in hooks[ev] or []:
        hs = [h for h in (g.get("hooks") or []) if "--cc-global" not in str(h.get("command", ""))]
        if hs:
            g["hooks"] = hs
            groups.append(g)
    if groups:
        hooks[ev] = groups
    else:
        del hooks[ev]
if not hooks:
    s.pop("hooks", None)
json.dump(s, open(p, "w", encoding="utf-8"), indent=2, ensure_ascii=False)
PY
  fi
  if [ -f "$d/CLAUDE.md" ] && grep -q 'conest:hooks' "$d/CLAUDE.md"; then
    awk '/<!-- conest:hooks -->/{skip=1} !skip{print} /<!-- \/conest:hooks -->/{skip=0}' "$d/CLAUDE.md" >"$d/CLAUDE.md.bothouse-tmp" &&
      cat "$d/CLAUDE.md.bothouse-tmp" >"$d/CLAUDE.md"; rm -f "$d/CLAUDE.md.bothouse-tmp"
  fi
  if grep -q 'conest:agent long-task' "$d/agents/long-task.md" 2>/dev/null; then rm -f "$d/agents/long-task.md"; fi
}

# strip_dsh_profile <package.json>: drop bothouse's channel plugins from a DSH profile (dependencies,
# dsh.profile.bundles, node_modules links), the same result as `dsh plugin remove`.
strip_dsh_profile() {
  pj="$1"
  py=$(command -v python3 2>/dev/null || true)
  nd=$(command -v node 2>/dev/null || true)
  names='conest-collab bothouse-dsh @deepseek-ai/dsh-experimental-client-ui-discord'
  if [ -n "$nd" ]; then
    "$nd" -e '
      const fs = require("fs"); const p = process.argv[1]; const names = process.argv.slice(2);
      const j = JSON.parse(fs.readFileSync(p, "utf8"));
      for (const k of ["dependencies", "devDependencies"]) if (j[k]) for (const n of names) delete j[k][n];
      const b = j.dsh && j.dsh.profile && j.dsh.profile.bundles;
      if (Array.isArray(b)) j.dsh.profile.bundles = b.filter(x => !names.includes(x));
      fs.writeFileSync(p, JSON.stringify(j, null, 2) + "\n");' "$pj" $names || return 1
  elif [ -n "$py" ]; then
    python3 -I - "$pj" $names <<'PY' || return 1
import json, sys
p, names = sys.argv[1], sys.argv[2:]
j = json.load(open(p, encoding="utf-8"))
for k in ("dependencies", "devDependencies"):
    for n in names:
        (j.get(k) or {}).pop(n, None)
b = ((j.get("dsh") or {}).get("profile") or {}).get("bundles")
if isinstance(b, list):
    j["dsh"]["profile"]["bundles"] = [x for x in b if x not in names]
json.dump(j, open(p, "w", encoding="utf-8"), indent=2, ensure_ascii=False)
PY
  else
    printf '%s\n' "uninstall.sh: no node or python3 to edit $pj; remove conest-collab from it by hand" >&2
    return 1
  fi
  for n in $names; do rm -rf "$(dirname "$pj")/node_modules/$n"; done
}

main "$@"
