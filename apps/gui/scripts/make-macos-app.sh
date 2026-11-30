#!/usr/bin/env bash
# Bundle the release binary as PiNest.app.
#
# The app needs the bundle: macOS reads the identity (and therefore the
# notification permission and the `pinest://` activation scheme a needs_human
# toast click arrives on) from Info.plist, not from the process.
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$root"

version="${VERSION:-0.1.0}"
app="$root/dist/PiNest.app"

cargo build --release

rm -rf "$app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
cp target/release/pinest-gui "$app/Contents/MacOS/PiNest"
chmod +x "$app/Contents/MacOS/PiNest"
sed "s/@VERSION@/$version/g" packaging/macos/Info.plist > "$app/Contents/Info.plist"

# An ad-hoc signature is enough to run the bundle from this checkout; a
# distribution build signs with the developer identity instead.
codesign --force --sign - "$app" >/dev/null 2>&1 || true

echo "built $app"
