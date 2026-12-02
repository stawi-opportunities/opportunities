#!/usr/bin/env bash
# Visual regression in the pinned Playwright image, so every machine (and CI)
# renders pixel-identical baselines. Needs a built site (make ui-build).
#   ui/e2e/visual.sh            compare against ui/e2e/visual-baseline
#   ui/e2e/visual.sh --update   rewrite every baseline from this build (review the diff!)
set -euo pipefail
cd "$(dirname "$0")"
IMAGE=mcr.microsoft.com/playwright:v1.65.1-noble
#   ui/e2e/visual.sh [--update] [spec ...]   default: every visual*.spec.ts
ARGS=()
if [[ "${1:-}" == "--update" ]]; then ARGS+=(--update-snapshots=all); shift; fi
SPECS=("$@")
if [[ ${#SPECS[@]} -eq 0 ]]; then SPECS=(visual); fi
exec docker run --rm --init --ipc=host \
  --user "$(id -u):$(id -g)" -e HOME=/tmp -e CI=1 -e VISUAL=1 -e WRANGLER_SEND_METRICS=false \
  -v "$(cd ../.. && pwd)":/repo -w /repo/ui/e2e \
  "$IMAGE" npx playwright test "${SPECS[@]}" "${ARGS[@]}"
