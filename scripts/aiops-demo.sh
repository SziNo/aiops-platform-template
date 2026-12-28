#!/usr/bin/env bash
# ==========================================================================================
# The AIOps example workload (k8s/examples/aiops-demo) in the namespace aiops-demo: frontend -> cart -> pricing, and a
# load of 5 requests a second. Applied with kubectl, not Argo CD: the fault scenarios change it by hand.
#
#   ./scripts/aiops-demo.sh up        # apply it with the newest demo image, wait until it is ready
#   ./scripts/aiops-demo.sh status    # pods, and the faulty image's name (for the bad-release scenario)
#   ./scripts/aiops-demo.sh down      # delete the namespace (teardown.sh does it too)
#
# The image: ghcr.io/<owner>/<repo>/demo:<sha>, where <sha> is the last commit on origin/main that touched apps/demo
# or its workflow (demo-image.yml pushes exactly those). The faulty one is <sha>-faulty.
# ==========================================================================================
source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"

NAMESPACE=aiops-demo
DEMO_DIR="$REPO_ROOT/k8s/examples/aiops-demo"

require_tools kubectl git
kubectl get nodes > /dev/null 2>&1 || fail "kubectl cannot reach the cluster (kubeconfig? your IP in public_access_cidrs?)"

image() {
  local repo sha
  repo=$(git -C "$REPO_ROOT" remote get-url origin | sed -E 's#(git@github.com:|https://github.com/)##; s#\.git$##' | tr '[:upper:]' '[:lower:]')
  git -C "$REPO_ROOT" fetch --quiet origin main
  sha=$(git -C "$REPO_ROOT" log -1 --format=%H origin/main -- apps/demo .github/workflows/demo-image.yml)
  [ -n "$sha" ] || fail "no commit on origin/main touches apps/demo: is the demo merged?"
  echo "ghcr.io/$repo/demo:$sha"
}

case "${1:-}" in
  up)
    img=$(image)
    log "Applying the example workload into $NAMESPACE with $img"
    kubectl create namespace "$NAMESPACE" --dry-run=client -o yaml | kubectl apply -f - > /dev/null
    kubectl kustomize "$DEMO_DIR" | sed "s#image: demo\$#image: $img#" | kubectl -n "$NAMESPACE" apply -f -
    log "Waiting for the rollouts (a Karpenter node may have to start first)"
    for d in pricing cart frontend load; do
      kubectl -n "$NAMESPACE" rollout status "deployment/$d" --timeout=10m
    done
    info "The faulty image (bad-release scenario): $img-faulty"
    info "Give it 5-10 minutes of traffic before a scenario: the latency alert compares with the last hour"
    ;;
  status)
    kubectl -n "$NAMESPACE" get pods -o wide
    info "The faulty image (bad-release scenario): $(image)-faulty"
    ;;
  down)
    kubectl delete namespace "$NAMESPACE" --ignore-not-found --wait=true
    ;;
  *)
    fail "usage: $0 up | status | down"
    ;;
esac
