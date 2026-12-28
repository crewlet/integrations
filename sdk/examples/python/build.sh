#!/usr/bin/env bash
# Builds module.wasm out of people.py. It takes Python 3.11, the only one that py2wasm works
# with, and Linux or macOS.
set -euo pipefail
cd "$(dirname "$0")"

made=$(mktemp -d)
trap 'rm -rf "$made"' EXIT
python3.11 -m venv "$made"
"$made/bin/pip" install --quiet --requirement requirements.txt
PATH=$made/bin:$PATH py2wasm people.py -o module.wasm
