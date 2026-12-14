#!/usr/bin/env bash
# Zero-Trust Independent Verification of ALL Kling Self-Block & Anti-Computer Proofs!
# Requires ONLY Node.js (zero npm packages, zero shared code with the Go solver).
set -euo pipefail

DIR="$(cd "$(dirname "$0")" && pwd)"
cd "$DIR"

NODE_BIN="${NODE_BIN:-$(command -v node || true)}"
if [ -z "$NODE_BIN" ] && [ -x "$HOME/.local/tools/node/bin/node" ]; then
  NODE_BIN="$HOME/.local/tools/node/bin/node"
fi
if [ -z "$NODE_BIN" ]; then
  echo "ERROR: node not found in PATH. Install Node.js 18+ and retry." >&2
  exit 1
fi

echo "=== 1. Verifying SHA-256 Integrity Checksums ==="
if [ -f SHA256SUMS.txt ]; then
  if command -v shasum >/dev/null 2>&1; then
    shasum -a 256 -c SHA256SUMS.txt
  elif command -v sha256sum >/dev/null 2>&1; then
    sha256sum -c SHA256SUMS.txt
  fi
fi

echo ""
echo "=== 2. Running Zero-Shared-Code Pure-JS Verifier on ALL .proof Certificates ==="
COUNT=0
for f in proofs/*.proof; do
  "$NODE_BIN" scripts/independent_verify.mjs "$f"
  COUNT=$((COUNT + 1))
done

echo ""
echo "=== 3. Running Zero-Shared-Code Pure-JS Fortress Verifier on Penrose (+28) ==="
"$NODE_BIN" scripts/independent_fortress_verify.mjs proofs/std8x8_penrose2017_v4a.json

echo ""
echo "========================================================================"
echo "ALL $COUNT DIRECTMATE/REFUTATION .proof CERTIFICATES + PENROSE v4A PASSED!"
echo "Zero trust placed in the Go solver: verified independently in pure JS."
echo "========================================================================"
