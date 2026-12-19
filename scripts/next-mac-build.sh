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
  mkdir -p "$app/MacOS" "$res/bin"
  git archive "$sha" next LICENSE LICENSES LICENSING.md NOTICE SOURCE_ORIGINS.md \
    THIRD-PARTY-LICENSES.md bridge/LICENSE-MIT-upstream CONTRIBUTING.md DCO SECURITY.md | tar -xf - -C "$res"
  cp bridge/assets/brand/bothouse.icns "$res/"
  node_bin=$(node -p 'process.execPath')
  cp "$node_bin" "$res/bin/node"
  cp "$(dirname "$node_bin")/../LICENSE" "$res/bin/NODE-LICENSE"
  printf '%s\n' '{"op":"ping"}' | env -i "$res/bin/node" "$res/next/runtime/serve.mjs" ':memory:' | \
    python3 -I -c 'import json,sys; sys.exit(json.load(sys.stdin).get("ok") is not True)'
  "$res/bin/node" "$res/next/examples/journey.mjs"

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
      go build -buildvcs=true -trimpath -tags goolm \
      -ldflags "-s -w -X main.version=$version -X main.commit=$sha -X main.buildTime=$built" \
      -o "$binary" ./cmd/cc-connect
  )
  metadata=$(go version -m "$binary")
  grep -F "vcs.revision=$sha" <<<"$metadata"
  grep -F 'vcs.modified=false' <<<"$metadata"
  "$binary" web --check
  "$binary" --version | grep -Fx "commit:  $sha"
fi

cd "$dist"
test -z "$(find "$stage" -type l -print -quit)"
COPYFILE_DISABLE=1 tar -czf next-mac.tar.gz -C "$stage" .
shasum -a 256 next-mac.tar.gz > SHA256SUMS
shasum -a 256 -c SHA256SUMS
echo "sha256=$(cut -d' ' -f1 SHA256SUMS)" >> "$GITHUB_OUTPUT"
