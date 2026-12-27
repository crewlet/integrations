#!/usr/bin/env bash
# What a job has to look at after the commits since $1, as its outputs: `sdk` and `store`
# are true or false, `touched` lists the modules those commits change, as JSON, and
# `modules` the ones to check.
#
# A change to the checks themselves, or no $1, checks everything. It touches no module, so it
# publishes none.
set -euo pipefail

since=${1:-}
files=
if [ -n "$since" ]; then
  files=$(git diff --name-only --no-renames "$since" HEAD)
fi

# The modules among the files on standard input. One that is gone has nothing to check.
modules() {
  sed -n 's|^modules/\([^/]*\)/.*|\1|p' | sort -u | while read -r name; do
    if [ -d "modules/$name" ]; then echo "$name"; fi
  done | jq -Rnc '[inputs]'
}

touched=$(modules <<<"$files")
if [ -z "$since" ] || grep -qE '^(\.github/workflows/ci\.yml|\.golangci\.yml|scripts/.*)$' <<<"$files"; then
  files=$(git ls-files)
fi

under() { if grep -q "^$1/" <<<"$files"; then echo true; else echo false; fi; }

{
  echo "sdk=$(under sdk)"
  echo "store=$(under store)"
  echo "touched=$touched"
  echo "modules=$(modules <<<"$files")"
} | tee -a "${GITHUB_OUTPUT:-/dev/null}"
