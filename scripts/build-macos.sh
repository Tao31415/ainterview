#!/bin/bash
# Build the installed app on macOS. No development server or runtime is shipped.
set -euo pipefail
cd "$(dirname "$0")/.."
root="$PWD"
if [[ "$(uname -s)" != Darwin ]]; then
    echo 'Build the macOS app on a Mac with Xcode Command Line Tools.' >&2
    exit 1
fi

mkdir -p dist
stage="$(mktemp -d "$root/dist/.macos.XXXXXXXX")"
assets="$root/core/cmd/core/dist"
trap 'rm -rf "$stage"' EXIT
# Never reuse a previous build's assets or remove a directory we did not create.
mkdir "$assets"
trap 'rm -rf "$stage" "$assets"' EXIT
app="AI 面试机.app"
contents="$stage/$app/Contents"
mkdir -p "$contents/MacOS" "$contents/Resources"
plutil -lint macos/Info.plist
cp macos/Info.plist "$contents/Info.plist"

(cd ui && node_modules/.bin/tsc -b && node_modules/.bin/vite build --emptyOutDir --outDir "$assets")
(cd core && CGO_ENABLED=1 go build -trimpath -buildvcs=false -tags=desktop -o "$contents/MacOS/ainterview" ./cmd/core)

icons="$stage/AppIcon.iconset"
mkdir "$icons"
sips -s format png -z 1024 1024 ui/public/wave.svg --out "$stage/icon.png" >/dev/null
for size in 16 32 128 256 512; do
    for scale in 1 2; do
        suffix=""
        if [[ $scale == 2 ]]; then suffix="@2x"; fi
        px=$((size * scale))
        sips -z "$px" "$px" "$stage/icon.png" --out "$icons/icon_${size}x${size}${suffix}.png" >/dev/null
    done
done
iconutil -c icns "$icons" -o "$contents/Resources/AppIcon.icns"
codesign --force --sign - "$stage/$app"
codesign --verify --strict "$stage/$app"
zip="ainterview-macos-$(go env GOARCH).zip"
ditto -c -k --keepParent "$stage/$app" "$stage/$zip"
if [[ -e "dist/$app" ]]; then mv "dist/$app" "$stage/previous.app"; fi
mv "$stage/$app" "$stage/$zip" dist/
printf 'Built %s\nArchive %s\n' "$root/dist/$app" "$root/dist/$zip"
