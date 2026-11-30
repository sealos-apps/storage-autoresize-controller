#!/usr/bin/env bash
set -euo pipefail

if command -v sealos >/dev/null 2>&1; then
  sealos version
  exit 0
fi

tmp_dir="$(mktemp -d)"
trap 'rm -rf "${tmp_dir}"' EXIT

case "$(uname -m)" in
  x86_64|amd64) sealos_arch=amd64 ;;
  aarch64|arm64) sealos_arch=arm64 ;;
  *) echo 'Unsupported architecture for Sealos installation.' >&2; exit 1 ;;
esac

cd "$tmp_dir"
curl -fSL --retry 5 --retry-delay 3 --connect-timeout 15 --max-time 180 \
  -o sealos.tar.gz \
  "https://github.com/labring/sealos/releases/download/v5.1.2-rc5/sealos_5.1.2-rc5_linux_${sealos_arch}.tar.gz"
tar -zxf sealos.tar.gz sealos
install -m 0755 sealos /usr/bin/sealos
sealos version
