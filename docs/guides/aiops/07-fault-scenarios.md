# AIOps 07. Fault scenarios and the example workload: incidents with a known cause

> After [06-recordings-and-the-dashboard.md](06-recordings-and-the-dashboard.md): the analyzer records every
> incident. To measure it, the incidents must have a known cause: so we cause them.

## The problem

A diagnosis can only be scored against the truth, and the truth of a real incident is known only after a postmortem.
A fault caused on purpose has a known truth from the start: which service, what kind, when it began and ended. If
the platform causes it, and writes the truth itself, any project can build a collection of measured incidents
without writing a converter or labelling anything by hand. And the platform needs something to break before a
project exists: an example workload.

## The pieces

| Piece                | Where                              | Job                                                                                                    |
| -------------------- | ---------------------------------- | ------------------------------------------------------------------------------------------------------ |
| the demo service     | `apps/demo`                        | one small Go binary: `serve` (calls its downstream services; faults from env), `load` (steady traffic) |
| its images           | `.github/workflows/demo-image.yml` | `demo:<sha>` and `demo:<sha>-faulty` (30 % of requests fail) on GHCR, tested and smoke-tested          |
| the example workload | `k8s/examples/aiops-demo`          | frontend → cart → pricing, and a load of 5 requests a second                                           |
| `aiops-demo.sh`      | `scripts/aiops-demo.sh`            | applies it with the newest image (`up`), shows it (`status`), deletes it (`down`)                      |
| `aiops-scenario.sh`  | `scripts/aiops-scenario.sh`        | break, wait for the diagnosis, put back, download the recording, write `truth.json`                    |

## The picture

```mermaid
sequenceDiagram
    participant S as aiops-scenario.sh
    participant K as Kubernetes
    participant P as the platform (alerts, analyzer)
    participant R as recordings/
    S->>K: break it (new image, setting, lower limit, 0 replicas)
    Note over S: started = now
    K-->>P: errors, OOM kills, failed calls
    P->>P: general alert fires, analyzer collects and diagnoses (records the snapshot)
    S->>P: poll GET /diagnoses until a new one
    S->>K: put it back (rollout undo, or the old replica count)
    Note over S: ended = now
    S->>P: GET /snapshots/<incident>
    S->>R: collection/dev/<incident>/ + truth.json, answers/<incident>.json
```

## The code

**The scenarios know nothing about the app.** Each takes a namespace and a Deployment:

| Scenario          | What it does                               | The truth it writes                                    |
| ----------------- | ------------------------------------------ | ------------------------------------------------------ |
| `bad-release`     | `kubectl set image` to the image you give  | the Deployment, `bad_release`, first step `rollback`   |
| `bad-config`      | `kubectl set env NAME=value`               | `bad_configuration`, `rollback` or `fix_configuration` |
| `oom`             | the memory limit lowered (32Mi by default) | `bad_configuration` (a lower limit, then OOM kills)    |
| `dependency-down` | scaled to 0                                | `unavailable`, `restart` or `scale_out`                |

**Before it breaks anything, the script waits until no general alert fires** (at most 15 minutes): a new incident on
top of a firing one would join its alert group (the live test, P7).

Every change goes through a ReplicaSet (except the scaling), so the analyzer sees it as a deploy with what changed:
the image tag, or `configuration`. Putting it back is `kubectl rollout undo` (the analyzer sees a rollback), or the
old replica count. If the script stops early, it puts the Deployment back on exit.

**The truth is written from the recording itself:** the alerts of the broken Deployment are the cause's (`cause`),
every other alert a `symptom`; a deploy of it within two minutes of the break is the guilty change, every other
deploy or rollback not. The time window is the break to the repair.

**The demo service** calls its `CALLS` in turn on every request and fails as told: `FAULT_ERROR_RATE`,
`FAULT_LATENCY_MS`, `FAULT_MESSAGE`. `BALLAST_MB` holds memory from the start (40 MiB in the example, under a 96 MiB
limit), so a lower limit really kills it. The faulty image is the same code built with a 30 % error rate as its
default: a new version that fails, which is what a bad release looks like from outside. No tracing code: Beyla
traces it, which is the point.

**`dependency-down` is the hard one, on purpose:** the broken service has no pod, so it has no alert, no log and no
server span of its own; only its callers fail. A good diagnosis still names it.

## Permissions in this part

Your own kubectl rights (an admin's): the scenarios change Deployments in the namespace you name. The demo pods run
with the restricted profile, no service account token, a read-only root filesystem. The images are public on GHCR.

## Check it

Without a cluster: `cd apps/demo && go test ./...` (the chain, the faults, the latency); CI builds both images and
checks that the faulty one fails about 30 % of its requests and the healthy chain answers 200.

On a live cluster: [docs/aiops/live-test.md](../../aiops/live-test.md), sections 3 to 5.

## When it fails

| Symptom                                       | Cause, fix                                                                                                         |
| --------------------------------------------- | ------------------------------------------------------------------------------------------------------------------ |
| `no diagnosis within 900s`                    | no alert fired: too little traffic (the load pod?), or `for_duration` long; DIAGNOSIS_TIMEOUT=1500 waits more      |
| the scenario picked up an unrelated diagnosis | another alert group was diagnosed meanwhile: the newest diagnosis is taken; run scenarios on a quiet cluster       |
| `oom` does not kill                           | the app uses less memory than the limit: a smaller limit (`oom <ns> <deploy> 16Mi`)                                |
| `oom` kills, but no diagnosis                 | before P7's fix there was no fast alert for it (`AIOpsContainerOOMKilled` now): check it fires (Grafana, Alerting) |
| `still firing ... waiting` for minutes        | an earlier incident's alerts resolve slowly (the 5-minute rate window): it goes on by itself                       |
| `aiops-demo.sh up` waits for ever             | the image is not pushed (`demo-image.yml` on main), or no app node yet: `kubectl -n aiops-demo get events`         |
