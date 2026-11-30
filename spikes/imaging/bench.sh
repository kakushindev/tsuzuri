#!/usr/bin/env bash
# Runs every engine on every input in a fresh process; prints JSON lines.
set -euo pipefail
N=${N:-15}
imaging-go gen /tmp/in
ls -l /tmp/in
for input in /tmp/in/photo.jpg /tmp/in/logo.png; do
  imaging-go run go "$input" "$N"
  imaging-go run go-nativewebp "$input" "$N"
  imaging-vips run vips "$input" "$N"
  imaging-vips run vips-shrink "$input" "$N"
done
imaging-go bomb go
imaging-vips bomb vips
dpkg-query -W -f='${Package} ${Version}\n' libvips42 libheif1 libwebp7 2>/dev/null || true
