#!/usr/bin/env bash
# Builds module.wasm out of people.ts, on Linux with an x86-64 processor. Javy has a program
# for others too, under its releases.
set -euo pipefail
cd "$(dirname "$0")"

# Dependabot reads neither of the two.
javy=9.1.0
sum=a68b122d48eb3dfc1b801d4e14c39271fde3638243d3272d206e376ac9189e39

made=$(mktemp -d)
trap 'rm -rf "$made"' EXIT
curl --proto '=https' -fsSL "https://github.com/bytecodealliance/javy/releases/download/v$javy/javy-x86_64-linux-v$javy.gz" -o "$made/javy.gz"
echo "$sum  $made/javy.gz" | sha256sum --check --quiet
gunzip "$made/javy.gz"
chmod +x "$made/javy"

npm ci --ignore-scripts --no-audit --no-fund
npx --no-install tsc
npx --no-install esbuild people.ts --bundle --format=esm --target=es2023 --outfile="$made/people.js"
"$made/javy" build "$made/people.js" -o module.wasm
