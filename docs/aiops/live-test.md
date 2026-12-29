# The AIOps live test (phase P7): the checklist

One pass, from an empty account to an empty account again: build the platform with the AIOps layer, run the example
workload, break it on purpose a few times, and see every step of the loop work: **traces → alerts → collection →
diagnosis → recording → dashboard**. It is a proof that the loop works, not a measurement (the measurement comes with a
real project built on this platform). Plan about **2-3 hours**; the cluster costs about **0.45 USD an hour**
(`./scripts/cost-estimate.sh` prints the exact figure for your tfvars), Bedrock a fraction of a cent.

Every command runs from the repository root, in **WSL**. Tick each box; write down what differs (it goes into
`docs/aiops/notes.md`, "Phase 7: the live test").

## 0. Before

- [ ] `main` is up to date: `git switch main && git pull --ff-only`
- [ ] The images exist (both workflows green on main):
  ```bash
  echo "ghcr.io/szino/aiops-platform-template/analyzer:$(git log -1 --format=%H origin/main -- apps/analyzer .github/workflows/analyzer-image.yml)"
  echo "ghcr.io/szino/aiops-platform-template/demo:$(git log -1 --format=%H origin/main -- apps/demo .github/workflows/demo-image.yml)"
  # public, no login: GHCR's anonymous token, then the manifest (HTTP 200)
  for name in analyzer demo; do
    sha=$(git log -1 --format=%H origin/main -- apps/$name .github/workflows/$name-image.yml)
    token=$(curl -fsS "https://ghcr.io/token?scope=repository:szino/aiops-platform-template/$name:pull" | jq -r .token)
    curl -s -o /dev/null -w "$name: %{http_code}\n" -H "Authorization: Bearer $token" \
      -H "Accept: application/vnd.oci.image.index.v1+json,application/vnd.oci.image.manifest.v1+json" \
      "https://ghcr.io/v2/szino/aiops-platform-template/$name/manifests/$sha"
  done
  ```
- [ ] AWS: logged in with your profile (`aws sts get-caller-identity`), Amazon Nova enabled in the region (it is: the
      cost guardian uses it).
- [ ] The tfvars (copied from the `.example` files if missing; they are git-ignored, your values stay local):
  - `terraform/bootstrap/terraform.tfvars`, `terraform/infra/terraform.tfvars`: as in the earlier live tests (your IP
    in `public_access_cidrs`).
  - `terraform/platform/terraform.tfvars`:
    - `enable_karpenter = true`, `enable_observability = true`, `enable_aiops = true`
    - `enable_gitops = false` (not needed for this test; Argo CD's commits are tried in the real project)
    - `aiops.analyzer_image` = the analyzer image above
    - `aiops.model_calls_per_hour = 20` (0 tests the rules alone)
    - `aiops.alerts.for_duration = "2m"` for this test (faster alerts; back to `"5m"` afterwards is not needed:
      the file stays local)
- [ ] `./scripts/cost-estimate.sh`: note the hourly figure.

## 1. Build (about 25 minutes)

- [ ] `./scripts/apply-all.sh`: read each plan, approve it (a fresh build: `0 to change, 0 to destroy`). Answer
      its GitHub CI question with **N**: the test needs no CI access to AWS. Note the time it started: ________
- [ ] `./scripts/smoke-test.sh`: the template's own checks pass.

## 2. The AIOps layer is there

- [ ] `kubectl -n aiops get pods`: `tempo-0`, one `beyla-*` per app node, `analyzer-*`, all `Running`.
- [ ] `kubectl -n aiops logs deploy/analyzer | head`: a `"live analysis"` line with `prometheus`, `loki`, `tempo`,
      `kubernetes` all `true`, `"method":"model"`, `"record":"/var/lib/analyzer/snapshots"`.
- [ ] `kubectl -n aiops get prometheusrule aiops-general`: exists.
- [ ] `kubectl -n monitoring get pods | grep alertmanager`: `Running` (it waited for the `aiops-webhook` Secret on the
      first apply; it should be up now).
- [ ] `./scripts/ui.sh grafana` (a second terminal): Dashboards → **AIOps: alerts and diagnoses** exists; Connections →
      Data sources → **Tempo** exists.

## 3. The example workload

- [ ] `./scripts/aiops-demo.sh up`: four Deployments ready. Note the faulty image it prints.
- [ ] Wait **10 minutes** (traffic for the metrics and the latency baseline).
- [ ] Grafana → Explore → **Tempo** → Service Graph: `load → frontend → cart → pricing`.
- [ ] Grafana → the AIOps dashboard: requests per second about 5 for frontend, cart, pricing; error ratio 0.
- [ ] Explore → Loki: `{namespace="aiops-demo"}`: JSON lines from the four services.

## 4. The scenarios (about 10 minutes each)

Each one waits until no general alert fires, breaks a Deployment, waits for the diagnosis, puts it back, and records
the incident with its truth.

- [ ] `./scripts/aiops-scenario.sh bad-config aiops-demo cart FAULT_ERROR_RATE=0.5`
  - truth: cart, bad_configuration · diagnosis: ________ · method: ________
- [ ] `./scripts/aiops-scenario.sh bad-release aiops-demo pricing <the faulty image>`
  - truth: pricing, bad_release · diagnosis: ________
- [ ] `./scripts/aiops-scenario.sh oom aiops-demo cart`
  - truth: cart, bad_configuration (an OOM kill after a lower limit) · diagnosis: ________
- [ ] (if time allows) `./scripts/aiops-scenario.sh dependency-down aiops-demo pricing`
  - truth: pricing, unavailable · diagnosis: ________ (the hard one: pricing has no pod, so no alert of its own)

After the first scenario, look at:

- [ ] The AIOps dashboard: a diagnosis row and a mark on the time axis; the alerts table showed the general alerts.
- [ ] `./scripts/aiops-snapshot.sh diagnoses | jq '.[0] | {method, fallback, warnings, collected, tokens}'`: no
      warnings (every source answered), `collected` has changes, logs, traces; `tokens` shows the model's use.

## 5. Score what was recorded

- [ ] `cd apps/analyzer && go run ./cmd/analyzer score -in ../../recordings/collection -set dev -answers ../../recordings/answers; cd ../..`
      (the live diagnoses as they were)
- [ ] `cd apps/analyzer && go run ./cmd/analyzer replay -in ../../recordings/collection -set dev -out /tmp/rules -method rules && go run ./cmd/analyzer score -in ../../recordings/collection -set dev -answers /tmp/rules; cd ../..`
      (the same incidents offline: the rules alone)
- [ ] Note the averages: live ________ · rules offline ________

## 6. Teardown (about 15 minutes), the same day

- [ ] `./scripts/teardown.sh` (it deletes `aiops-demo` with the other project namespaces, then the roots).
- [ ] `./scripts/leftovers.sh`: nothing of this project is left.
- [ ] Note the time it ended: ________ · hours × the hourly figure = about ________ USD.
- [ ] The recordings stay in `recordings/` (git-ignored): keep them or delete them.
- [ ] The next day: Cost Explorer for the day (the cost guardian's weekly summary will show it too).

## 7. Afterwards

- [ ] `docs/aiops/notes.md`: a "Phase 7: the live test" section: what worked, what did not, what was fixed, the
      scores, the cost.
- [ ] Fixes in pull requests; the README status of P7 and the template README's "Templates built on this template"
      row: **done**.

## If something fails

| Where                        | Look at                                                                                                            |
| ---------------------------- | ------------------------------------------------------------------------------------------------------------------ |
| a pod in `aiops` not Running | `kubectl -n aiops describe pod <pod>`; Beyla: its log says if the kernel refused the eBPF programs                 |
| no traces                    | Beyla's log (`instrumenting`), Tempo's log (`remote write` errors), guide 03's table                               |
| no alert after 5 minutes     | Grafana → Alerting → the rule's state; Prometheus: `aiops:service_error_ratio:rate5m`; guide 03                    |
| no diagnosis                 | the analyzer's log (`notification`, then `diagnosis`); Alertmanager's log for `401` or `no such host`; guide 04/05 |
| a diagnosis with warnings    | the source named in the warning; guide 05's table                                                                  |
| the scenario script stops    | it puts the Deployment back on exit; `kubectl -n aiops-demo rollout history deployment/<name>`                     |
