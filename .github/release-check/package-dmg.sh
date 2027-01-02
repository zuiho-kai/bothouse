#!/bin/bash
# Usage: package-dmg.sh UNIVERSAL_BINARY OUTPUT TAG [STAGE_DIR] [WINDOW_BINARY] (run on macOS).
# STAGE_DIR (optional, recreated) keeps the staged Bothouse.app so the smoke test can check it
# without mounting the dmg.
# WINDOW_BINARY (optional, or WINDOW_BINARY env var) bundles the standalone BothouseWindow helper
# into Contents/MacOS/BothouseWindow and signs it before sealing the app bundle.
# Needs the release signing identity, like the step that calls it: SIGN_ID and SIGN_HASH
# (release.yml:93-94) plus the keychain at $HOME/.config/bothouse-signing (release.yml:169-170).
set -euo pipefail
binary="$(cd "$(dirname "$1")" && pwd)/$(basename "$1")"
output=$2
tag=$3
stage_dir=${4:-}
window_binary=${5:-${WINDOW_BINARY:-}}
if [ -n "$window_binary" ]; then
  window_binary="$(cd "$(dirname "$window_binary")" && pwd)/$(basename "$window_binary")"
fi
lipo "$binary" -verify_arch arm64
lipo "$binary" -verify_arch x86_64
if [ -n "$window_binary" ]; then
  lipo "$window_binary" -verify_arch arm64
  lipo "$window_binary" -verify_arch x86_64
fi
# API-only binaries can pass --version but cannot serve the desktop dashboard.
# Check before touching the staging directory or accessing the signing keychain.
"$binary" web --check
if [ -n "$stage_dir" ]; then rm -rf "$stage_dir"; mkdir "$stage_dir"; stage=$(cd "$stage_dir" && pwd); else stage=$(mktemp -d); fi
app="$stage/Bothouse.app"
mkdir -p "$app/Contents/MacOS"
cp "$binary" "$app/Contents/MacOS/bothouse"
chmod 755 "$app/Contents/MacOS/bothouse"
if [ -n "$window_binary" ]; then
  cp "$window_binary" "$app/Contents/MacOS/BothouseWindow"
  chmod 755 "$app/Contents/MacOS/BothouseWindow"
fi
mkdir -p "$app/Contents/Resources"
cp "$(cd "$(dirname "$0")/../.." && pwd)/bridge/assets/brand/bothouse.icns" "$app/Contents/Resources/bothouse.icns"
cat > "$app/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>bothouse</string>
<key>CFBundleIdentifier</key><string>ai.bothouse.desktop</string>
<key>CFBundleIconFile</key><string>bothouse</string>
<key>CFBundleName</key><string>Bothouse</string>
<key>CFBundleDisplayName</key><string>Bothouse</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>${tag#v}</string>
<key>CFBundleVersion</key><string>${tag#v}</string>
<key>LSMinimumSystemVersion</key><string>13.0</string>
<key>LSUIElement</key><true/>
<key>NSHighResolutionCapable</key><true/>
<key>NSLocalNetworkUsageDescription</key><string>Bothouse 要连同一个 Wi-Fi 里的另一台电脑和手机，配对和聊天都走这条加密直连。</string>
<key>NSAppleEventsUsageDescription</key><string>Bothouse 的角色需要读取和操作你打开的应用（如浏览器标签页）来完成你交代的任务。</string>
</dict></plist>
PLIST
# Sign the assembled bundle, not only the executable. Until v0.1.50 the only codesign call was
# release.yml:175 on build/bothouse-universal, so the .app shipped without Contents/_CodeSignature
# and `codesign -v --strict Bothouse.app` failed with "code has no resources but signature
# indicates they must be present" (measured on the v0.1.50 dmg, 2026-11).
# Everything that ends up in the seal must exist first: signing with no Info.plist yet seals the
# executable plus the icon, and writing the plist afterwards makes strict verification fail with
# "a sealed resource is missing or invalid" (measured), so the plist is written above, before here.
# Identity, hash and keychain are the same ones the calling step uses (release.yml:169-174), but
# that step locks the keychain again before it gets here, so unlock it for this signature and lock
# it right after: password from stdin, never in argv, exactly as release.yml:173. --force is needed
# because the copied-in executable still carries release.yml:175's signature.
signdir="$HOME/.config/bothouse-signing"
keychain="$signdir/bothouse-signing.keychain-db"
security unlock-keychain "$keychain" < "$signdir/keychain.pass" >/dev/null
trap 'security lock-keychain "$keychain"' EXIT
if [ -f "$app/Contents/MacOS/BothouseWindow" ]; then
  codesign --force --keychain "$keychain" --sign "$SIGN_HASH" --identifier "${SIGN_ID}.window" "$app/Contents/MacOS/BothouseWindow"
fi
codesign --force --keychain "$keychain" --sign "$SIGN_HASH" --identifier "$SIGN_ID" "$app"
security lock-keychain "$keychain"
# The bundle signing re-signs Contents/MacOS/bothouse with the same identity and adds an Info.plist
# binding to it (measured: nSpecial slots go 2 -> 3, the binary's cdhash changes). Inside the app it
# still satisfies the update guard's requirement (bridge/core/update_sign.go:66 verifies with
# --ignore-resources), but the same file copied out of the app no longer passes a plain
# `codesign --verify` because its plist binding has nothing to bind to. Verify the bundle here:
# that is the artifact this script ships, and nothing may modify it after this line.
codesign --verify --strict "$app"
ln -s /Applications "$stage/Applications"
# Build the image without mounting anything. `hdiutil create -srcfolder` creates a writable image
# and attaches it, and on the Mac Studio runner every writable attach hung (release runs 42484153070
# and 42486759821 timed out at 30 min; a 2 MB `hdiutil create` hung the same way, read-only attach
# was fine). makehybrid writes the HFS+ image directly and convert only reads it.
raw=$(mktemp -d)/raw.dmg
hdiutil makehybrid -hfs -hfs-volume-name Bothouse -o "$raw" "$stage"
hdiutil convert "$raw" -format UDZO -ov -o "$output"
rm -f "$raw"
hdiutil verify "$output"
