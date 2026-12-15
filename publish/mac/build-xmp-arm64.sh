#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
[[ "$(uname -s)" == Darwin && "$(uname -m)" == arm64 ]] || { echo "Native macOS arm64 runner required" >&2; exit 1; }
cd "$ROOT"
xcrun --sdk macosx --show-sdk-path
export CGO_ENABLED=1 GOOS=darwin GOARCH=arm64
export CARGO_BUILD_JOBS="${CARGO_BUILD_JOBS:-2}" GOMAXPROCS="${GOMAXPROCS:-2}"
python3 publish/mac/xmp_arm64.py prepare
cargo build --manifest-path third_party/nowhere/Cargo.toml --locked --release --target aarch64-apple-darwin
npm --prefix frontend ci --no-audit --no-fund
(cd frontend && node --max-old-space-size=1024 node_modules/typescript/bin/tsc && node node_modules/vite/bin/vite.js build --emptyOutDir)
wails build -s -m -skipbindings -nosyncgomod -platform darwin/arm64 -o Ant-Browser-Local -nocolour
python3 publish/mac/xmp_arm64.py assemble
