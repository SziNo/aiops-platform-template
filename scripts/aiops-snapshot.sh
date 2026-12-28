#!/usr/bin/env bash
# ==========================================================================================
# The analyzer's recordings (phase P5b): every live analysis saves its snapshot and its diagnosis in the pod. This
# lists them, or downloads them laid out for the offline tools (replay, score). Read-only: nothing in the cluster
# changes. The recordings live as long as the analyzer's pod: download what you want to keep.
#
#   ./scripts/aiops-snapshot.sh list                      # the recordings, newest first
#   ./scripts/aiops-snapshot.sh get <id> [folder]         # one recording, into [folder] (default: ./recordings)
#   ./scripts/aiops-snapshot.sh get-all [folder]          # every recording
#   ./scripts/aiops-snapshot.sh diagnoses                 # the last diagnoses (JSON)
#
# A download gives <folder>/snapshot/<id>/ (move it into <collection>/<set>/, add truth.json) and
# <folder>/answers/<id>.json (the live diagnosis: `analyzer score -answers <folder>/answers` scores it as it was).
# The snapshots hold the logs as they were (the model step redacts what it sends; these files are not redacted):
# look them over before you share a collection.
# ==========================================================================================
source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"

require_tools kubectl curl tar
kubectl -n aiops get deployment analyzer > /dev/null 2>&1 \
  || fail "no analyzer in the cluster: enable_aiops = true and aiops.analyzer_image set in terraform/platform/terraform.tfvars?"

# The webhook token, read from the analyzer's own Secret (never printed)
token=$(kubectl -n aiops get secret analyzer-webhook -o jsonpath='{.data.token}' | base64 -d) \
  || fail "cannot read the analyzer-webhook Secret in aiops"
[ -n "$token" ] || fail "the analyzer-webhook Secret is empty"

# A port-forward for this run only, on a free local port
port=18080
kubectl -n aiops port-forward service/analyzer "$port:8080" > /dev/null 2>&1 &
forward=$!
trap 'kill "$forward" 2> /dev/null || true' EXIT
for _ in $(seq 1 20); do
  curl -fsS "http://127.0.0.1:$port/healthz" > /dev/null 2>&1 && break
  sleep 0.5
done
curl -fsS "http://127.0.0.1:$port/healthz" > /dev/null 2>&1 || fail "the port-forward to the analyzer did not come up"

api() { curl -fsS --noproxy 127.0.0.1 -H "Authorization: Bearer $token" "http://127.0.0.1:$port$1"; }

get_one() {
  local id="$1" folder="$2"
  [[ "$id" =~ ^live-[0-9]{8}T[0-9]{6}Z-[0-9a-f]{8}$ ]] || fail "not a recording id: $id (see: $0 list)"
  mkdir -p "$folder"
  api "/snapshots/$id" | tar -xzf - -C "$folder"
  log "$id -> $folder/snapshot/$id, $folder/answers/$id.json"
}

case "${1:-}" in
  list)
    api /snapshots
    echo
    ;;
  diagnoses)
    api /diagnoses
    echo
    ;;
  get)
    [ -n "${2:-}" ] || fail "usage: $0 get <id> [folder]"
    get_one "$2" "${3:-recordings}"
    ;;
  get-all)
    folder="${2:-recordings}"
    ids=$(api /snapshots | grep -o '"id":"[^"]*"' | cut -d'"' -f4)
    [ -n "$ids" ] || { info "no recordings yet"; exit 0; }
    for id in $ids; do get_one "$id" "$folder"; done
    ;;
  *)
    fail "usage: $0 list | get <id> [folder] | get-all [folder] | diagnoses"
    ;;
esac
