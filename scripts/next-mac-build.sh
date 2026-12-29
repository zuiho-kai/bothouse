#!/bin/bash
# Run in a clean GitHub-hosted checkout. The Mac Studio signs the verified app.
set -euo pipefail
cd "$(dirname "$0")/.."
sha=$(git rev-parse HEAD)
test "$sha" = "$GITHUB_SHA"
test -z "$(git status --porcelain)"
stage=$(mktemp -d "$RUNNER_TEMP/next-stage.XXXXXXXX")
dist="$RUNNER_TEMP/next-mac-dist"
mkdir "$dist"

# Rollback uses the same audited scripts without rebuilding a failed application.
printf '%s\n' "$sha" > "$stage/VERSION"
git archive "$sha" scripts/next-mac-{switch.sh,switch.py,check.py} | tar -xf - -C "$stage"
bash -n "$stage/scripts/next-mac-switch.sh"
python3 -I - "$stage"/scripts/*.py <<'PY'
import ast, pathlib, sys
for path in sys.argv[1:]:
    ast.parse(pathlib.Path(path).read_bytes(), filename=path)
PY

if [[ "$1" != rollback ]]; then
  test "$(uname -sm)" = 'Darwin arm64'
  test "$(node -p 'process.platform + "-" + process.arch + "-" + process.versions.node.split(".")[0]')" = darwin-arm64-24
  app="$stage/Bothouse.app/Contents"
  res="$app/Resources"
  mkdir -p "$app/MacOS" "$res/next"
  git archive "$sha" LICENSE LICENSES LICENSING.md NOTICE SOURCE_ORIGINS.md \
    THIRD-PARTY-LICENSES.md bridge/LICENSE-MIT-upstream CONTRIBUTING.md DCO SECURITY.md | tar -xf - -C "$res"
  cp bridge/assets/brand/bothouse.icns "$res/"
  node next/examples/journey.mjs

  # Keep the desktop bundle's privacy descriptions aligned with the release installer.
  version=$(git describe --tags --match 'v[0-9]*' --abbrev=9 --long)
  [[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+-[0-9]+-g[0-9a-f]+$ ]]
  python3 -I - "$app/Info.plist" "$version" <<'PY'
from pathlib import Path
import plistlib, sys
source = Path('.github/release-check/package-dmg.sh').read_text()
template = source.split("<<PLIST\n", 1)[1].split("\nPLIST", 1)[0]
plist = plistlib.loads(template.encode())
plist.update(CFBundleShortVersionString=sys.argv[2][1:].split('-')[0],
             CFBundleVersion=sys.argv[2][1:], LSMinimumSystemVersion='13.5')
Path(sys.argv[1]).write_bytes(plistlib.dumps(plist))
PY
  plutil -lint "$app/Info.plist"

  binary="$app/MacOS/bothouse"
  (
    cd bridge
    test -s web/dist/index.html
    test -s internal/rhhub/src/rh/hub.py
    test -s core/dsh_bundle/collab/plugin.mjs
    test -s core/dsh_bundle/packages/client-ui-discord/lib/client.js
    # This private full-bundle channel updates via main, never via public release assets.
    built=$(date -u '+%Y-%m-%dT%H:%M:%SZ')
    MACOSX_DEPLOYMENT_TARGET=13.5 CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 \
      go build -buildvcs=true -trimpath -tags goolm,nextmac \
      -ldflags "-s -w -X main.version=$version -X main.commit=$sha -X main.buildTime=$built" \
      -o "$binary" ./cmd/cc-connect
  )
  metadata=$(go version -m "$binary")
  grep -F "vcs.revision=$sha" <<<"$metadata"
  grep -F 'vcs.modified=false' <<<"$metadata"
  # A build without its JS must fail closed. Exercise the exact packaged core
  # with the native runtime before allowing the app to leave this runner.
  probe=$(mktemp -d "$RUNNER_TEMP/next-check.XXXXXXXX")
  check_core() {
    env -i HOME="$probe" TMPDIR="$probe" PATH=/usr/bin:/bin "$binary" next-self-check
  }
  if check_core; then
    echo "Missing Next core unexpectedly accepted" >&2
    exit 1
  fi
  node scripts/next-mac-core.mjs "$res/next/core.js"
  NEXT_MAC_CORE="$res/next/core.js" node --test next/runtime/mac.test.mjs
  (
    cd bridge
    # Test the actual resource and build tags. Keep the runner's Go caches
    # while fixtures and provider stand-ins use disposable homes.
    export GOMODCACHE="$(go env GOMODCACHE)" GOCACHE="$(go env GOCACHE)"
    export HOME="$probe" CC_RUN_PROVIDER_INTEGRATION=0 NEXT_MAC_CORE="$res/next/core.js"
    export MACOSX_DEPLOYMENT_TARGET=13.5 CGO_ENABLED=1 GOOS=darwin GOARCH=arm64
    go test -count=1 -tags goolm,nextmac ./internal/nextjs
    go test -count=1 -tags goolm,nextmac -run '^TestNext' ./cmd/cc-connect ./core

    # Replay four workspace journeys with each scheduler and the packaged CLI.
    # Short paths fit macOS Unix sockets. The CLI's update probe stays offline.
    log="$probe/workspace-cli.log"
    TMPDIR=/tmp CONEST_PROGRESS_BINARY="$binary" \
      HTTPS_PROXY=http://127.0.0.1:1 NO_PROXY=localhost,127.0.0.1 \
      go test -count=1 -tags goolm,nextmac -timeout 3m -v \
        -run '^TestCUJ_(Next)?(AskInTurnCLI|AskBgWakeCLI|ThCLI|WorkspaceBatchCLI)$' ./core \
        > "$log" 2>&1 || { cat "$log"; exit 1; }
    grep '^--- ' "$log"
    test "$(grep -c '^--- PASS: TestCUJ_' "$log")" -eq 8
  )
  check_core | python3 -I -c '
import json, sys
result = json.load(sys.stdin)
sys.exit(not (result["next_ready"] is True and result["next_clock"] is True
              and result["next_runtime"] == "in_process"))'
  "$binary" web --check
  "$binary" --version | grep -Fx "commit:  $sha"
fi

cd "$dist"
test -z "$(find "$stage" -type l -print -quit)"
COPYFILE_DISABLE=1 tar -czf next-mac.tar.gz -C "$stage" .
shasum -a 256 next-mac.tar.gz > SHA256SUMS
shasum -a 256 -c SHA256SUMS
echo "sha256=$(cut -d' ' -f1 SHA256SUMS)" >> "$GITHUB_OUTPUT"
