#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")"
command -v python3 >/dev/null
command -v kubectl >/dev/null
command -v helm >/dev/null
python3 render.py "${ACTION:-install}" ${CONTROLLER_CONFIG:+--config "$CONTROLLER_CONFIG"}
