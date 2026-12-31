# AIOps platform template

An **AIOps layer on an Amazon EKS platform**: when an alert fires, an analyzer gathers the evidence around it
(metrics, logs, traces, Kubernetes events, recent deploys), narrows it down with rules, and a model writes the likely
cause, **citing the evidence for every claim**. It only reads; it never changes anything in the cluster. Any
application that follows a short contract is analyzed, with no code written for it.

> **Status:** done, measured and tuned on a real application. Dishpatch, the first project built on it, recorded
> fifteen incidents with known causes in two live sessions (2026-12-30 and 31). After four rounds of tuning the right
> service comes first in all fifteen and the right kind of problem in thirteen; on the eight that ran live without
> having been seen by the tuning, the score went from 44 to 81 out of 100 (a naive guess gets 39). How:
> [docs/guides/aiops/09-tuning-on-real-incidents.md](docs/guides/aiops/09-tuning-on-real-incidents.md).

**New to this? Start with [docs/guides/aiops/00-start-here.md](docs/guides/aiops/00-start-here.md):** what AIOps is,
what happens step by step when something breaks, what is in which folder, why there is a Go program here, where the
AI sits, and the words used everywhere.

## Projects built from this template

| Project                                                                   | What it does on the platform                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          | Status                                   |
| ------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------- |
| [dishpatch-cloud-native](https://github.com/SziNo/dishpatch-cloud-native) | **The platform's first real application, and where the analyzer is measured and tuned.** Food ordering and delivery for a city: several .NET 10 services (the API with live tracking over SignalR, a simulated payment provider, kitchen and dispatch workers), a Vue frontend, PostgreSQL (RDS), Valkey, SQS queues with dead letters, Cognito sign-in, deployed by GitOps. OpenTelemetry in every service, one trace per order, faults that can be switched on from configuration, and a catalog of incidents with their causes and runbooks. On it: the platform's traces and alerts side by side with the app's own, incidents recorded with the platform's fault scenarios and the app's own faults, a dev collection for tuning, the holdout from elsewhere, and every platform fix made in this template first and merged back | measured and tuned: 15 incidents, 81/100 |

A project is a clone of this repository with its whole history, this template as its `upstream`: the platform's
fixes reach it with `git merge upstream/main`. Each project keeps its own story in `docs/project-notes.md` and its
check questions in `docs/project-questions.md`; the platform's material stays as it comes.

## Built on

The cluster, Karpenter, the Gateway, Prometheus, Loki, Grafana, Argo CD, the CI and the lifecycle scripts come from
**[eks-platform-template](https://github.com/SziNo/eks-platform-template)**, tested live with three projects. This
repository is a clone of it with the whole history: the template is its `upstream`.

- A change for every project on the platform goes into the template first, then comes here with
  `git merge upstream/main` in a pull request.
- A change only for AIOps stays here, in new files wherever possible (`apps/analyzer`, `docs/aiops`, its own modules),
  so the merge rarely conflicts.
- Nothing moves by itself, and nothing goes from here to the template.

The platform's learning material (the guides, the notes, the permissions guide) is kept under [docs/](docs/README.md);
the AIOps guides are added beside them, in [docs/guides/aiops](docs/guides/aiops/01-the-analyzer.md).

## How it works

| Step                  | What                                                                                                               |
| --------------------- | ------------------------------------------------------------------------------------------------------------------ |
| 1. Group, deduplicate | the alerts of one incident become one case                                                                         |
| 2. Topology, changes  | who calls whom (Tempo's service graph), what runs where (Kubernetes), what changed just before (Argo CD, rollouts) |
| 3. Rank               | rules pick the likely causes and their evidence, no model yet                                                      |
| 4. The model          | Amazon Nova (Bedrock, EU profile) writes the diagnosis in a fixed JSON shape, citing evidence ids that are checked |

Logs are treated as data, never as instructions; secrets, e-mail addresses and IPs are removed before the model sees
anything; one call per incident, with a budget. The details and the decisions:
[docs/aiops/design.md](docs/aiops/design.md).

**What is what.** The analyzer is a small program of our own in Go (`apps/analyzer`): the one part of this template
that has to think, so it is code, not configuration. Go because it is the language of Kubernetes and of every tool
it talks to, and it builds one small binary. **The AI is in one place only**, `apps/analyzer/internal/llm`: one call
per incident, after the rules have ranked the services; any other Bedrock model is a setting
(`aiops.bedrock_model_id`), a model outside AWS one more file
([guide 02, "Another model"](docs/guides/aiops/02-the-model-step.md#another-model)). Every tool used, why, and the
alternatives: [guide 08](docs/guides/aiops/08-tools-and-alternatives.md).

**In production.** A diagnosis arrives about a minute after the first alert of an incident, on the Grafana dashboard
"AIOps: alerts and diagnoses" (and `./scripts/aiops-snapshot.sh diagnoses`). **Nobody is notified yet:** Alertmanager
sends the alerts only to the analyzer, the analyzer writes only to Grafana. For a team on call, add a second
Alertmanager receiver (e-mail, Slack, SNS) and the diagnosis in the same message: [guide 00, "What happens when
something breaks"](docs/guides/aiops/00-start-here.md#what-happens-when-something-breaks-in-production).

## How to use it

**The application gives as little as possible, the platform does as much as it can.** Two independent uses:

- **Have an application's incidents analyzed:** deploy it as a folder under `k8s/apps/<app>/`. The platform collects
  its logs, traces it with zero-code instrumentation, derives its request rate, errors and latency, discovers who calls
  whom, alerts on it in general terms, and watches Kubernetes and Argo CD for what changed. JSON
  logs, the OpenTelemetry SDK, the app's own alerts and runbooks are optional extras that make the diagnosis better.
- **Measure how well it is analyzed (optional, a quality check):** provide incidents with known causes (a snapshot
  and a `truth.json` each, in the platform's formats), and run `replay` and `score`. This works today.

The full guide, with what the platform does, what the app may add, where to keep the files and how to run it:
**[docs/aiops/how-to-use.md](docs/aiops/how-to-use.md)**. The file formats: [docs/aiops/formats.md](docs/aiops/formats.md).
Examples to copy: [examples/incidents](examples/incidents).

## When something goes wrong

The platform's own cases (an outside server down during an apply, a half-made Helm release, Argo CD's 3-minute look
at git) are in the README of [eks-platform-template](https://github.com/SziNo/eks-platform-template#when-something-goes-wrong):
none of them is a bug in this code. The AIOps layer's own:

| Symptom                                                                         | Likely cause                                                                                             | Fix                                                                                                    |
| ------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------ |
| an incident is blamed on one you caused a few minutes earlier                   | the earlier one is still in the analyzer's evidence window (`aiops.analyzer_lookback`, 10 minutes)       | keep tested incidents further apart than the window, counted from when the last alert resolved         |
| a diagnosis with no fault on: `memory_leak` or `unavailable` of Beyla, Alloy    | Karpenter emptied a node ("Evicted pod: Empty"): the eviction and node alerts fired, nothing was broken  | not an incident; look at `kubectl get events -A --field-selector reason=Evicted` before you count it   |
| a diagnosis names Tempo, or one has no traces (`warnings`: connection refused)  | Tempo was OOMKilled under load                                                                           | `aiops.tempo_memory_limit` (2Gi by default; raise it for longer or heavier load)                       |
| no diagnosis at all                                                             | no alert fired, the webhook token, or the model's hourly budget is used up (then the rules answer alone) | Grafana, Alerting; `kubectl -n aiops logs deploy/analyzer`; `./scripts/aiops-snapshot.sh diagnoses`    |
| a diagnosis names Beyla (`memory_leak`) during a build, before any app incident | Beyla was OOMKilled while Karpenter filled fresh nodes with many pods at once (limit 512Mi)              | a platform event, not the app's; if it repeats, raise Beyla's memory limit in `values/beyla.yaml`      |
| alerts keep firing after a tested fault was switched off                        | its effects stay: leaked memory until the pods restart, poisoned messages in a dead-letter queue         | do what a person would: restart the service; purge the dead-letter queue; then the next test can start |

## The twelve factors

The [twelve-factor app](https://12factor.net) is a checklist for apps that run well on a platform like this one. The
platform gives each factor a place; whether an app meets it is up to the app.

| Factor                 | What the platform gives                                                                                                        | What the app does                                                                   |
| ---------------------- | ------------------------------------------------------------------------------------------------------------------------------ | ----------------------------------------------------------------------------------- |
| 1. Codebase            | one repository per project, created from this template, later template changes merged in (`upstream`)                          | one app or a few related ones per repository, deployed from `main`                  |
| 2. Dependencies        | pinned versions everywhere: provider lock files, chart versions in `terraform.tfvars`, actions by commit SHA, images by tag    | its own lock file (package-lock, poetry.lock, pom.xml), a pinned base image         |
| 3. Config              | `terraform.tfvars` out of git, ConfigMaps, Secrets Manager read with Pod Identity (or External Secrets)                        | reads settings from the environment or a mounted file, never from the image         |
| 4. Backing services    | a separate root (`terraform/app/`) for databases, queues, caches; their addresses reach the app as config                      | treats each as a URL and credentials it can be given, no address in the code        |
| 5. Build, release, run | CI builds an image tagged with the commit SHA; the release is that tag in git; Argo CD runs what git says                      | one image for every environment; no build step at start-up                          |
| 6. Processes           | pods are replaced at any time (Karpenter, spot); state belongs in RDS, S3 or a queue                                           | keeps nothing it needs on the local disk or in memory between requests              |
| 7. Port binding        | a Service and an HTTPRoute through the Gateway (internal or internet-facing NLB)                                               | listens on its own port, serves HTTP itself                                         |
| 8. Concurrency         | the HPA adds pods, Karpenter adds nodes for them                                                                               | one Deployment per kind of work (web, worker), resource requests on every container |
| 9. Disposability       | spot nodes with a 2-minute warning, PodDisruptionBudgets, spread by node                                                       | starts fast, stops cleanly on SIGTERM, readiness and liveness probes                |
| 10. Dev/prod parity    | the whole environment from the same Terraform and manifests, built from scratch for each test; only `terraform.tfvars` differs | no "only in production" code paths                                                  |
| 11. Logs               | everything a container writes to stdout goes to Loki (Alloy), searchable in Grafana                                            | writes to stdout, one event per line (JSON is better), no log files                 |
| 12. Admin processes    | one-off Jobs and Argo CD hooks (a migration before the new version), in the app's namespace                                    | ships admin tasks in the same image, run as a Job, not by hand on a pod             |

**What the AIOps layer adds to them:** the factors are also what makes an app easy to diagnose. Logs on stdout (11)
are evidence the analyzer reads; one image per commit and the release as a tag in git (5) make every deploy a change
it can put next to an incident; one Deployment per kind of work (8) gives each its own service name in traces and
alerts. **The analyzer is itself a twelve-factor app:** its settings come from Terraform as flags (3), it logs JSON to
stdout (11), it keeps no state it needs (6) except the recordings, which live as long as its pod and are downloaded
to keep (`scripts/aiops-snapshot.sh`), and the offline tools (`replay`, `score`) are the same binary run once (12).

## How it is tested

- **Offline, every change:** incident snapshots with known causes, in the platform's own formats. The analyzer replays
  them, and the platform's scorer compares its answers with the truth. The bar: a naive diagnosis, scored the same way.
  Dishpatch's fifteen recordings are the measured set ([guide 09](docs/guides/aiops/09-tuning-on-real-incidents.md)).
- **Live:** an example workload on a real cluster (three small services calling each other, a steady load), broken
  on purpose by app-independent fault scenarios that record each incident and write its truth, then torn down the same
  day ([the checklist](docs/aiops/live-test.md)).

## Phases

| Phase | What                                                                                                          | Status                                        |
| ----- | ------------------------------------------------------------------------------------------------------------- | --------------------------------------------- |
| P0    | the repository (the upstream link), this README, the docs, the Go frame and its CI                            | done                                          |
| P1    | the design                                                                                                    | done                                          |
| P2    | the formats, the snapshot reader, the scorer; steps 1-3, `replay`                                             | done (to be tuned on a recorded collection)   |
| P3    | the model step: Nova, the JSON shape, evidence ids, redaction, limits, the injection checks                   | done (to be scored on a recorded collection)  |
| P4a   | the telemetry: Tempo and its metrics-generator, Beyla (eBPF), the general alerts, `enable_aiops`              | done, tried live                              |
| P4b   | the analyzer in the cluster: its webhook, Deployment, read-only rights, Bedrock role, the Alertmanager route  | done, tried live                              |
| P5a   | the live analysis: the collectors (Prometheus, Loki, Tempo, Kubernetes, Argo CD), a diagnosis per alert group | done, tried live                              |
| P5b   | the `record` mode (a live snapshot saved in the platform's format), the AIOps dashboard in Grafana            | done, tried live                              |
| P6    | app-independent fault scenarios that write the truth themselves, the example workload under `k8s/examples`    | done, tried live                              |
| P7    | a short live run on the example workload ([the checklist](docs/aiops/live-test.md)): the loop works; done     | done (2026-12-29), the findings fixed         |
| P8    | measured and tuned on a real application's fifteen incidents (Dishpatch), four rounds                         | done (2026-12-31): 44 → 81 on the unseen ones |

## Repository structure

```text
apps/analyzer/      the analyzer (Go): the pipeline, the model step, the collectors, the webhook, replay and score
examples/incidents/ example snapshots with their truth, in the platform's formats (a made-up shop)
docs/aiops/         this project: how to use it, the design, the file formats, the notes, the check questions
terraform/          the platform's roots, from the template (P4 adds the AIOps parts)
k8s/                the applications' manifests (Argo CD) and the examples (P6 adds the test workloads)
scripts/            the lifecycle scripts, from the template
docs/               the platform's guides and notes, from the template
```

## How it is built

Like the template: step by step with Claude in a chat, every phase planned first, then put in place, run and checked
by hand; every phase a pull request with its notes ([docs/aiops/notes.md](docs/aiops/notes.md)) and check questions
([docs/aiops/questions.md](docs/aiops/questions.md)).

## License

[MIT](LICENSE)
