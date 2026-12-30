#!/bin/sh
# bothouse installer: downloads the prebuilt binary (with the setup wizard)
# from the GitHub Release and puts it in ~/.local/bin. No Go or Node needed.
#
#   curl -fsSL https://raw.githubusercontent.com/zuiho-kai/bothouse/main/install.sh | sh
#
# Environment:
#   BOTHOUSE_VERSION   tag to install (default: the newest release, pre-releases included)
#   INSTALL_DIR      where to put bothouse (default: ~/.local/bin)
# macOS and Linux (arm64, amd64). On Windows use install.ps1 (PowerShell):
#   irm https://raw.githubusercontent.com/zuiho-kai/bothouse/main/install.ps1 | iex
set -eu

# Everything runs from main, called on the last line: if a `curl | sh` download is cut
# short, the shell never reaches the call and runs nothing.
main() {
  REPO="zuiho-kai/bothouse"
  INSTALL_DIR="${INSTALL_DIR:-$HOME/.local/bin}"

  # Messages are English, or Chinese when the system language (LC_ALL, LC_MESSAGES, LANG) starts with zh.
  case "${LC_ALL:-${LC_MESSAGES:-${LANG:-}}}" in zh*) zh=1 ;; *) zh=0 ;; esac
  m() { if [ "$zh" = 1 ]; then printf '%s' "$2"; else printf '%s' "$1"; fi; }  # m "english" "中文"
  say() { printf '%s\n' "$*"; }
  die() { printf 'install.sh: %s\n' "$*" >&2; exit 1; }

  # add_path_rc: put "$1" first on PATH in the user's shell config file (zsh: ~/.zshrc; bash: ~/.bash_profile
  # on macOS, ~/.bashrc elsewhere; fish: ~/.config/fish/config.fish; else ~/.profile). Returns 1 if it cannot be written.
  # A file that already has the line is left as it is (reported, not written twice).
  add_path_rc() {
    line="export PATH=\"$1:\$PATH\""
    case "${SHELL:-}" in
      */bash) if [ "$(uname -s)" = Darwin ]; then rc="$HOME/.bash_profile"; else rc="$HOME/.bashrc"; fi ;;
      */zsh) rc="$HOME/.zshrc" ;;
      */fish) rc="$HOME/.config/fish/config.fish"; line="fish_add_path -m $1"; mkdir -p "$HOME/.config/fish" 2>/dev/null || return 1 ;;
      *) rc="$HOME/.profile" ;;
    esac
    rc_new=1
    if [ -f "$rc" ] && grep -qxF "$line" "$rc" 2>/dev/null; then rc_new=0; return 0; fi
    { [ ! -s "$rc" ] || [ -z "$(tail -c 1 "$rc")" ] || printf '\n' >> "$rc"; printf '%s\n' "$line" >> "$rc"; } 2>/dev/null || return 1
  }

  case "$(uname -s)" in
    Darwin) os=darwin ;;
    Linux) os=linux ;;
    MINGW*|MSYS*|CYGWIN*) die "$(m "this is Windows: in PowerShell run" "这是 Windows：请在 PowerShell 里运行")   irm https://raw.githubusercontent.com/$REPO/main/install.ps1 | iex   (see docs/GETTING_STARTED.md step 1)" ;;
    *) die "$(m "unsupported OS $(uname -s): this script is for macOS and Linux; on Windows use install.ps1 (docs/GETTING_STARTED.md)" "不支持的系统 $(uname -s)：此脚本只用于 macOS 和 Linux；Windows 请用 install.ps1（见 docs/GETTING_STARTED.md）")" ;;
  esac
  case "$(uname -m)" in
    arm64|aarch64) arch=arm64 ;;
    x86_64|amd64) arch=amd64 ;;
    *) die "$(m "unsupported CPU $(uname -m): arm64 and amd64 only" "不支持的 CPU $(uname -m)：只支持 arm64 和 amd64")" ;;
  esac

  have() { command -v "$1" >/dev/null 2>&1; }
  use_gh() { have gh && gh auth status >/dev/null 2>&1; }

  # Agent sandboxes (DSH, some CLIs) often deny writes to the system temp dir; fall back to one under $HOME.
  tmp=$(mktemp -d 2>/dev/null) || { mkdir -p "$HOME/.cache" && tmp=$(mktemp -d "$HOME/.cache/bothouse-install.XXXXXX"); } || die "$(m "cannot create a temp dir (set TMPDIR to a writable dir and run this again)" "无法创建临时目录（请把 TMPDIR 设为可写目录后重新运行）")"
  asset=""
  trap 'rm -f "$tmp/bothouse" "$tmp/BothouseWindow" "$tmp/SHA256SUMS" "$tmp/curl.err" 2>/dev/null; [ -n "$asset" ] && rm -f "$tmp/$asset"; rmdir "$tmp" 2>/dev/null || true' EXIT

  # 1. which release: public API first; if that is unavailable (a 404 or a proxy), fall back to the logged-in gh
  tag="${BOTHOUSE_VERSION:-${CONEST_VERSION:-}}"  # CONEST_VERSION: old name, still honored
  via=curl
  if [ -z "$tag" ]; then
    api="https://api.github.com/repos/$REPO/releases?per_page=1"
    if have curl && body=$(curl -fsSL "$api" 2>/dev/null); then
      tag=$(printf '%s' "$body" | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -n 1)
    fi
    if [ -z "$tag" ] && use_gh; then
      tag=$(gh api "repos/$REPO/releases?per_page=1" --jq '.[0].tag_name' 2>/dev/null || true)
      via=gh
    fi
    [ -n "$tag" ] || die "$(m "no release found for $REPO. Check the network or proxy; if the GitHub API is blocked, install the GitHub CLI (gh) and run 'gh auth login', then run this again." "找不到 $REPO 的发布版本。请检查网络或代理；若 GitHub API 被屏蔽，请安装 GitHub CLI (gh) 并执行 'gh auth login'，然后重新运行。")"
  fi

  case "$os/$arch" in
    darwin/*) asset=bothouse-mac.dmg ;;
    linux/amd64) asset=bothouse-linux-x64 ;;
    linux/arm64) asset=bothouse-linux-arm64 ;;
  esac
  say "$(m "Installing bothouse $tag ($os/$arch) into $INSTALL_DIR" "正在安装 bothouse ${tag}（$os/${arch}）到 $INSTALL_DIR")"
  say "$(m "Downloading $asset" "正在下载 $asset")"

  # 2. download
  # A 404 on the public URL means the asset is not served there; that one error stays quiet and the
  # gh fallback below says what happens instead. Any other curl error (network, proxy, TLS) is shown.
  public404=0
  fetch_curl() {
    have curl || return 1
    base="https://github.com/$REPO/releases/download/$tag"
    for f in "$asset" SHA256SUMS; do
      if ! curl -fsSL -o "$tmp/$f" "$base/$f" 2>"$tmp/curl.err"; then
        if grep -q 'error: 404' "$tmp/curl.err"; then public404=1; else cat "$tmp/curl.err" >&2; fi
        return 1
      fi
    done
  }
  fetch_gh() {
    use_gh || return 1
    gh release download "$tag" -R "$REPO" -p "$asset" -p SHA256SUMS -D "$tmp" --clobber
  }
  if [ "$via" = gh ]; then
    fetch_gh || die "$(m "download failed" "下载失败"): gh release download $tag -R $REPO -p $asset"
  else
    if ! fetch_curl; then
      if ! use_gh; then
        [ "$public404" = 1 ] || die "$(m "download failed: $asset of $tag (curl error above). Check the network or proxy and run this again." "下载失败：$tag 的 ${asset}（curl 错误见上）。请检查网络或代理后重新运行。")"
        die "$(m "download failed: $asset of $tag is not on the public URL. If GitHub is blocked, install the GitHub CLI (gh), run 'gh auth login', and run this again." "下载失败：$tag 的 $asset 不在公开下载地址上。若 GitHub 被屏蔽，请安装 GitHub CLI (gh)，执行 'gh auth login' 后重新运行。")"
      fi
      if [ "$public404" = 1 ]; then
        say "$(m "Not on the public download URL; downloading with gh instead." "公开下载地址上没有该文件，改用 gh 下载。")"
      else
        say "$(m "Public download failed (error above); trying gh instead." "公开下载失败（错误见上），改用 gh 重试。")"
      fi
      fetch_gh || die "$(m "download failed" "下载失败"): gh release download $tag -R $REPO -p $asset"
    fi
  fi

  # 3. verify and install
  expected=$(grep " $asset\$" "$tmp/SHA256SUMS" | cut -d' ' -f1)
  if have shasum; then actual=$(shasum -a 256 "$tmp/$asset" | cut -d' ' -f1); else actual=$(sha256sum "$tmp/$asset" | cut -d' ' -f1); fi
  [ -n "$expected" ] && [ "$expected" = "$actual" ] || die "$(m "checksum mismatch for $asset" "$asset 校验和不一致")"
  say "$(m "Checksum OK" "校验通过") ($asset sha256 $actual)"
  if [ "$os" = darwin ]; then
    mkdir -p "$tmp/volume"
    hdiutil attach -readonly -nobrowse -mountpoint "$tmp/volume" "$tmp/$asset" >/dev/null
    if ! cp "$tmp/volume/Bothouse.app/Contents/MacOS/bothouse" "$tmp/bothouse"; then
      hdiutil detach "$tmp/volume" >/dev/null
      die "$(m "Bothouse.app binary missing in $asset" "$asset 里没有 Bothouse.app 程序文件")"
    fi
    if [ -f "$tmp/volume/Bothouse.app/Contents/MacOS/BothouseWindow" ]; then
      if ! cp "$tmp/volume/Bothouse.app/Contents/MacOS/BothouseWindow" "$tmp/BothouseWindow"; then
        hdiutil detach "$tmp/volume" >/dev/null
        die "$(m "failed to copy BothouseWindow from $asset" "无法从 $asset 复制 BothouseWindow")"
      fi
    fi
    hdiutil detach "$tmp/volume" >/dev/null
    rmdir "$tmp/volume"
  else
    cp "$tmp/$asset" "$tmp/bothouse"
  fi
  mkdir -p "$INSTALL_DIR"
  mv -f "$tmp/bothouse" "$INSTALL_DIR/bothouse"
  chmod 755 "$INSTALL_DIR/bothouse"
  if [ -f "$tmp/BothouseWindow" ]; then
    mv -f "$tmp/BothouseWindow" "$INSTALL_DIR/BothouseWindow"
    chmod 755 "$INSTALL_DIR/BothouseWindow"
  fi
  "$INSTALL_DIR/bothouse" --version >/dev/null || die "$(m "installed, but $INSTALL_DIR/bothouse does not run" "已安装，但 $INSTALL_DIR/bothouse 无法运行")"

  say "$(m "Installed" "已安装"): $INSTALL_DIR/bothouse ($tag)"
  run="$INSTALL_DIR/bothouse"
  first=$(command -v bothouse 2>/dev/null || true)
  case ":$PATH:" in
    *":$INSTALL_DIR:"*) on_path=1 ;;
    *) on_path=0 ;;
  esac
  if [ "$on_path" = 1 ] && [ "$first" = "$INSTALL_DIR/bothouse" ]; then
    run=bothouse
  else
    say ""
    if [ -n "$first" ] && [ "$first" != "$INSTALL_DIR/bothouse" ]; then
      say "$(m "WARNING: typing 'bothouse' runs another copy first: $first" "注意：现在输入 bothouse 会先运行另一个副本：$first")"
      say "$(m "  ($("$first" --version 2>/dev/null | head -n 1 || echo 'unknown version')) — an older or upstream build without the setup wizard." "  （$("$first" --version 2>/dev/null | head -n 1 || echo '版本未知')）——是没有设置向导的旧版或上游版本。")"
    else
      say "$(m "$INSTALL_DIR is not on your PATH." "$INSTALL_DIR 不在你的 PATH 里。")"
    fi
    # put INSTALL_DIR first on PATH in the shell config file, so new terminals find this copy
    if add_path_rc "$INSTALL_DIR"; then
      if [ "$rc_new" = 1 ]; then
        say "$(m "Added it to $rc (PATH now starts with $INSTALL_DIR)." "已把它写入 ${rc}（PATH 以 $INSTALL_DIR 开头）。")"
      else
        say "$(m "$rc already has this PATH line; nothing was changed." "$rc 里已有这行 PATH 设置，没有改动。")"
      fi
      say "$(m "Open a new terminal, or run:  source $rc" "请新开一个终端，或执行：source $rc")"
      say "$(m "Then check: command -v bothouse   should print $INSTALL_DIR/bothouse" "然后检查：command -v bothouse   应输出 $INSTALL_DIR/bothouse")"
      say "$(m "Until then, use the full path: $INSTALL_DIR/bothouse" "在此之前请用完整路径：$INSTALL_DIR/bothouse")"
    else
      say "$(m "Could not write $rc. Copy this line into your terminal:" "无法写入 ${rc}。请把下面这行复制到终端执行：")"
      say ""
      say "  export PATH=\"$INSTALL_DIR:\$PATH\"; hash -r; echo 'export PATH=\"$INSTALL_DIR:\$PATH\"' >> $rc"
      say ""
      say "$(m "Then check: command -v bothouse   should print $INSTALL_DIR/bothouse" "然后检查：command -v bothouse   应输出 $INSTALL_DIR/bothouse")"
      say "$(m "Until then, use the full path: $INSTALL_DIR/bothouse" "在此之前请用完整路径：$INSTALL_DIR/bothouse")"
    fi
  fi
  say ""
  # #2185: a fresh install starts bothouse at once, and it opens the channel page in the browser: chat
  # right there, nothing to configure. Only for a person at a terminal on a desktop (the DSH plugin runs this
  # script with its output piped and starts bothouse itself); an existing setup is left alone.
  data="${BOTHOUSE_DATA_DIR:-$HOME/.bothouse}"
  if [ -t 1 ] && [ -z "${SSH_CONNECTION:-}" ] && [ ! -e "$data/config.toml" ] &&
     { [ "$(uname -s)" = Darwin ] || [ -n "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ]; }; then
    mkdir -p "$data"
    nohup "$INSTALL_DIR/bothouse" >>"$data/first-run.log" 2>&1 </dev/null &
    say "$(m "Started bothouse: the channel page opens in your browser, type a message there to chat." "已启动 bothouse：聊天页会在浏览器里自动打开，在里面输入消息即可对话。")"
    say "$(m "Its output: $data/first-run.log   Discord, Feishu and the rest: the setup wizard (link in $data/setup-link.txt)." "运行日志：$data/first-run.log   接入 Discord、飞书等：用设置向导（链接在 $data/setup-link.txt）。")"
    say "$(m "Guide (for this version): https://github.com/$REPO/blob/$tag/docs/GETTING_STARTED.md" "本版本使用指南：https://github.com/$REPO/blob/$tag/docs/GETTING_STARTED.md")"
    return 0
  fi
  say "$(m "Next: run   $run" "下一步：运行   $run")"
  say "$(m "It opens the channel page in your browser. Guide (for this version): https://github.com/$REPO/blob/$tag/docs/GETTING_STARTED.md" "它会在浏览器里打开聊天页。本版本使用指南：https://github.com/$REPO/blob/$tag/docs/GETTING_STARTED.md")"
}

main "$@"
