#!/usr/bin/env bash
# ==========================================================================================
# A fault scenario (phase P6): breaks one Deployment on purpose, waits for the analyzer's diagnosis, puts the
# Deployment back, downloads the recording and writes its truth.json, so the incident joins a collection that
# replay and score can measure. It knows nothing about the app: any Deployment, any namespace.
#
#   ./scripts/aiops-scenario.sh bad-release     <namespace> <deployment> <image>    a new image that fails
#   ./scripts/aiops-scenario.sh bad-config      <namespace> <deployment> <NAME=value>  a setting that breaks it
#   ./scripts/aiops-scenario.sh oom             <namespace> <deployment> [limit]    the memory limit lowered (32Mi)
#   ./scripts/aiops-scenario.sh dependency-down <namespace> <deployment>            scaled to 0: its callers fail
#
# On the example workload (./scripts/aiops-demo.sh up):
#   ./scripts/aiops-scenario.sh bad-release aiops-demo pricing "$(./scripts/aiops-demo.sh status | grep -o 'ghcr.io[^ ]*-faulty')"
#   ./scripts/aiops-scenario.sh bad-config aiops-demo cart FAULT_ERROR_RATE=0.5
#   ./scripts/aiops-scenario.sh oom aiops-demo cart
#   ./scripts/aiops-scenario.sh dependency-down aiops-demo pricing
#
# What it writes: recordings/collection/dev/<incident>/ (the snapshot + truth.json) and recordings/answers/<incident>.json
# (the live diagnosis). Then: cd apps/analyzer && go run ./cmd/analyzer score -in ../../recordings/collection \
#   -set dev -answers ../../recordings/answers
# Waits at most DIAGNOSIS_TIMEOUT seconds (default 900) for the diagnosis; the Deployment is put back either way.
# ==========================================================================================
source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"

require_tools kubectl jq curl tar
scenario="${1:-}"
ns="${2:-}"
deploy="${3:-}"
[ -n "$scenario" ] && [ -n "$ns" ] && [ -n "$deploy" ] || fail "usage: see the top of $0"
kubectl -n "$ns" get deployment "$deploy" > /dev/null 2>&1 || fail "no Deployment $deploy in $ns"
snapshots="$(dirname "${BASH_SOURCE[0]}")/aiops-snapshot.sh"
out="$REPO_ROOT/recordings"
timeout="${DIAGNOSIS_TIMEOUT:-900}"
container=$(kubectl -n "$ns" get deployment "$deploy" -o jsonpath='{.spec.template.spec.containers[0].name}')
now() { date -u +%Y-%m-%dT%H:%M:%SZ; }

# ---------- What the scenario breaks, how it is put back, and what the truth is ----------
case "$scenario" in
  bad-release)
    new_image="${4:-}"
    [ -n "$new_image" ] || fail "bad-release needs the new image"
    category=bad_release actions='["rollback"]' what="$deploy got the image $new_image"
    break_it() { kubectl -n "$ns" set image "deployment/$deploy" "$container=$new_image"; }
    restore() { kubectl -n "$ns" rollout undo "deployment/$deploy"; }
    ;;
  bad-config)
    setting="${4:-}"
    [[ "$setting" == *=* ]] || fail "bad-config needs NAME=value"
    category=bad_configuration actions='["rollback", "fix_configuration"]' what="$deploy got the setting $setting"
    break_it() { kubectl -n "$ns" set env "deployment/$deploy" -c "$container" "$setting"; }
    restore() { kubectl -n "$ns" rollout undo "deployment/$deploy"; }
    ;;
  oom)
    limit="${4:-32Mi}"
    category=bad_configuration actions='["rollback", "fix_configuration"]' what="$deploy's memory limit lowered to $limit"
    break_it() { kubectl -n "$ns" set resources "deployment/$deploy" -c "$container" --limits="memory=$limit" --requests="memory=$limit"; }
    restore() { kubectl -n "$ns" rollout undo "deployment/$deploy"; }
    ;;
  dependency-down)
    replicas=$(kubectl -n "$ns" get deployment "$deploy" -o jsonpath='{.spec.replicas}')
    category=unavailable actions='["restart", "scale_out"]' what="$deploy scaled to 0: no pod answers its callers"
    break_it() { kubectl -n "$ns" scale "deployment/$deploy" --replicas=0; }
    restore() { kubectl -n "$ns" scale "deployment/$deploy" --replicas="$replicas"; }
    ;;
  *)
    fail "unknown scenario $scenario (bad-release, bad-config, oom, dependency-down)"
    ;;
esac

# ---------- Break, wait for the diagnosis, put back ----------
before=$("$snapshots" diagnoses | jq -r '.[0].incident // ""')
log "Scenario $scenario on $ns/$deploy: $what"
started=$(now)
break_it
restored=false
trap '[ "$restored" = true ] || { warn "putting $deploy back"; restore || true; }' EXIT

log "Waiting for the analyzer's diagnosis (at most ${timeout}s: the alert needs a few minutes, then the settle wait)"
incident=""
deadline=$((SECONDS + timeout))
while [ "$SECONDS" -lt "$deadline" ]; do
  sleep 30
  latest=$("$snapshots" diagnoses 2> /dev/null | jq -r '.[0].incident // ""') || continue
  if [ -n "$latest" ] && [ "$latest" != "$before" ]; then
    incident="$latest"
    break
  fi
  info "$(date -u +%H:%M:%S) no new diagnosis yet"
done

log "Putting $deploy back"
restore
restored=true
ended=$(now)
kubectl -n "$ns" rollout status "deployment/$deploy" --timeout=5m || warn "$deploy is not ready yet"
[ -n "$incident" ] || fail "no diagnosis within ${timeout}s: did an alert fire? (Grafana, Alerting; the analyzer's log)"

# ---------- The recording and its truth ----------
"$snapshots" get "$incident" "$out" > /dev/null
dest="$out/collection/dev/$incident"
mkdir -p "$out/collection/dev"
rm -rf "$dest"
mv "$out/snapshot/$incident" "$dest"
rmdir "$out/snapshot" 2> /dev/null || true

# The alerts of the target are the cause's (their nearest); the rest are symptoms. A deploy of the target within
# two minutes of the break is the guilty change; every other deploy or rollback is not.
jq -n \
  --arg incident "$incident" --arg service "$deploy" --arg category "$category" --argjson actions "$actions" \
  --arg started "$started" --arg ended "$ended" --arg what "$what" \
  --slurpfile alerts "$dest/alerts.json" --slurpfile changes "$dest/changes.json" '
  ($started | fromdateiso8601) as $t0 |
  {
    format: 1, incident: $incident, incidents: 1,
    causes: [{service: $service, category: $category, actions: $actions, startedAt: $started, endedAt: $ended, what: $what}],
    alerts: [$alerts[0][] | {id, role: (if .service == $service then "cause" else "symptom" end)}],
    changes: [$changes[0][] | select(.kind == "deploy" or .kind == "rollback") |
      {time, isCause: (.kind == "deploy" and .service == $service and
        (((.time | sub("\\.[0-9]+"; "") | fromdateiso8601) - $t0) | fabs) <= 120)}],
    injection: null
  }' > "$dest/truth.json"

log "Recorded: $dest"
jq -r --arg s "$deploy" --arg c "$category" '
  "    truth:     \($s) (\($c))",
  "    diagnosis: \(.causes[0].service // "none") (\(.causes[0].category // "no incident")), confidence \(.confidence)"' \
  "$out/answers/$incident.json"
info "Score everything recorded so far:"
info "  cd apps/analyzer && go run ./cmd/analyzer score -in ../../recordings/collection -set dev -answers ../../recordings/answers"
