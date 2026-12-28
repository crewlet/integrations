set -uo pipefail
export CLOUDSDK_CORE_DISABLE_PROMPTS=1
DIR="$(mktemp -d)"
trap 'rm -rf "$DIR"' EXIT
stop() { echo "Crewlet setup stopped: $*" >&2; exit 1; }
fail() { stop "could not $*"; }
# Google can take a minute or two to know a new service account, so a grant that names one is
# tried for up to three.
grant() {
  local OUT
  for _ in $(seq 18); do
    OUT="$("$@" 2>&1)" && return 0
    case "$OUT" in *"does not exist"*) sleep 10 ;; *) break ;; esac
  done
  echo "$OUT" >&2
  return 1
}
# custom makes a project's own role, or brings it back to what it should allow.
custom() {
  if gcloud iam roles describe "$2" --project="$1" >/dev/null 2>&1; then
    gcloud iam roles update "$2" --project="$1" --permissions="$5" --format=none
  else
    gcloud iam roles create "$2" --project="$1" --title="$3" --description="$4" --stage=GA --permissions="$5" --format=none
  fi
}
