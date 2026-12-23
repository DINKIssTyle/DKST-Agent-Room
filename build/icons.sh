#!/bin/sh
# Refresh embedded platform and PWA sizes after replacing the source artwork.
set -eu
cd "$(dirname "$0")/.."
for n in 32 180 192 512; do
  sips -z "$n" "$n" build/appicon.png --out "web/icon-$n.png" >/dev/null
done
rsvg-convert -w 48 -h 48 build/trayicon.svg > build/tray.png
printf 'path {fill:white}' | rsvg-convert -w 48 -h 48 --stylesheet /dev/stdin build/trayicon.svg > build/tray-dark.png
wails3 generate icons -input build/appicon.png -macfilename "" -windowsfilename build/windows/app.ico
