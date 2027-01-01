#!/bin/sh
# Run from the repository root on macOS. --prebuilt consumes the two Go
# cross-builds under build/macos, leaving Swift compilation on the Mac.
set -eu
umask 022
out=build/macos
app="$out/LinkFlow.app"
bin="$app/Contents/MacOS"
res="$app/Contents/Resources"
mkdir -p "$bin" "$res"
if [ "${1:-}" != --prebuilt ]; then
  for a in amd64 arm64; do
    GOOS=darwin GOARCH="$a" CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w" -o "$out/core-$a" .
  done
fi
for a in arm64 x86_64; do
  swiftc -parse-as-library -swift-version 5 -O -target "$a-apple-macosx13.0" macos/main.swift -o "$out/shell-$a"
done
lipo -create "$out/shell-arm64" "$out/shell-x86_64" -output "$bin/LinkFlow"
lipo -create "$out/core-arm64" "$out/core-amd64" -output "$bin/LinkFlowCore"
chmod 755 "$bin/LinkFlow" "$bin/LinkFlowCore"
cp macos/Info.plist "$app/Contents/Info.plist"
cp LICENSE THIRD_PARTY_NOTICES.txt "$res/"
plutil -lint "$app/Contents/Info.plist"
if [ -f assets/LinkFlow.icns ]; then
  cp assets/LinkFlow.icns "$res/LinkFlow.icns"
fi
# Without a Developer ID, sign only for local execution. This does not notarize.
codesign --force --sign - "$bin/LinkFlowCore"
codesign --force --sign - "$app"
codesign --verify --strict --deep --verbose=2 "$app"
lipo -info "$bin/LinkFlow"
lipo -info "$bin/LinkFlowCore"
"$bin/LinkFlowCore" -version
ditto -c -k --norsrc --keepParent "$app" "$out/LinkFlow-macOS-universal.zip"
