#!/bin/sh
set -eu
cd "$(dirname "$0")"
mkdir -p dist
case "${1:-all}" in
all)
 for target in darwin windows linux; do
   printf '\n==> %s\n' "$target"
   ./build.sh "$target"
 done
 printf '\nBuilt macOS, Windows and Linux in dist/\n'
 ;;
darwin)
 app="dist/DKST Agent Room.app/Contents"
 mkdir -p "$app/MacOS" "$app/Resources"
 go build -trimpath -ldflags="-s -w" -o "$app/MacOS/room" .
 cat > "$app/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>com.dinkisstyle.agentroom</string>
<key>CFBundleDisplayName</key><string>DKST Agent Room</string>
<key>NSHumanReadableCopyright</key><string>2026 (C) DINKI'ssTyle</string>
<key>CFBundleIconName</key><string>appicon</string>
<key>CFBundleName</key><string>DKST Agent Room</string>
<key>CFBundleExecutable</key><string>room</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleIconFile</key><string>room.icns</string>
<key>CFBundleVersion</key><string>1</string>
<key>CFBundleShortVersionString</key><string>0.1.0</string>
<key>NSHighResolutionCapable</key><true/>
<key>NSLocalNetworkUsageDescription</key><string>같은 네트워크에서 채팅 서버와 에이전트를 연결합니다.</string>
</dict></plist>
PLIST
 tmp=$(mktemp -d)
 trap 'rm -rf "$tmp"' EXIT
 wails3 generate icons -input build/appicon.png -iconcomposerinput build/appicon.icon \
   -macfilename "$tmp/icon.icns" -macassetdir "$tmp" -windowsfilename ""
 cp "$tmp/Assets.car" "$app/Resources/Assets.car"
 cp "$tmp/icons.icns" "$app/Resources/room.icns"
 codesign --force --sign - "$app/.."
 ;;
windows)
 wails3 task windows:resources
 CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w -H windowsgui" -o dist/DKST-Agent-Room.exe . ;;
linux)
 CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags purego -trimpath -ldflags="-s -w" -o dist/dkst-room-linux .
 mkdir -p dist/share/applications dist/share/icons/hicolor/512x512/apps
 cp build/linux/com.dinkisstyle.agentroom.desktop dist/share/applications/
 cp web/icon-512.png dist/share/icons/hicolor/512x512/apps/com.dinkisstyle.agentroom.png
 ;;
*) echo "Usage: ./build.sh [all|darwin|windows|linux]";exit 1;;
esac
