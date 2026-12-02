#!/usr/bin/env bash
# Render design/og/og.html to static/images/og-default.png (1200x630).
set -euo pipefail
cd "$(dirname "$0")/../.."
CHROME="${CHROME:-google-chrome}"
"$CHROME" --headless=new --disable-gpu --hide-scrollbars --allow-file-access-from-files \
  --virtual-time-budget=3000 --window-size=1200,630 \
  --screenshot="$PWD/static/images/og-default.png" "file://$PWD/design/og/og.html"
