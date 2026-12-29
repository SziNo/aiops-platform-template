# AIOps platform template

An **AIOps layer on an Amazon EKS platform**: when an alert fires, an analyzer gathers the evidence around it
(metrics, logs, traces, Kubernetes events, recent deploys), narrows it down with rules, and a model writes the likely
cause, **citing the evidence for every claim**. It only reads; it never changes anything in the cluster. Any
application that follows a short contract is analyzed, with no code written for it.

> **Status:** done, tested live once (2026-12-29, [the checklist](docs/aiops/live-test.md), the results in
> [docs/aiops/notes.md](docs/aiops/notes.md), "Phase 7"): every part works end to end on a real cluster, and what the
> test found is fixed. The measurement and the tuning come with the first real project built on this template.

## Projects built from this template

| Project                                                                   | What it does on the platform                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          | Status      |
| ------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------- |
| [dishpatch-cloud-native](https://github.com/SziNo/dishpatch-cloud-native) | **The platform's first real application, and where the analyzer is measured and tuned.** Food ordering and delivery for a city: several .NET 10 services (the API with live tracking over SignalR, a simulated payment provider, kitchen and dispatch workers), a Vue frontend, PostgreSQL (RDS), Valkey, SQS queues with dead letters, Cognito sign-in, deployed by GitOps. OpenTelemetry in every service, one trace per order, faults that can be switched on from configuration, and a catalog of incidents with their causes and runbooks. On it: the platform's traces and alerts side by side with the app's own, incidents recorded with the platform's fault scenarios and the app's own faults, a dev collection for tuning, the holdout from elsewhere, and every platform fix made in this template first and merged back | in progress |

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

## How it is tested

- **Offline, every change:** incident snapshots with known causes, in the platform's own formats. The analyzer replays
  them, and the platform's scorer compares its answers with the truth. The bar: a naive diagnosis, scored the same way;
  the holdout set is scored once, at the end.
- **Live:** an example workload on a real cluster (three small services calling each other, a steady load), broken
  on purpose by app-independent fault scenarios that record each incident and write its truth, then torn down the same
  day ([the checklist](docs/aiops/live-test.md)).

## Phases

| Phase | What                                                                                                          | Status                                       |
| ----- | ------------------------------------------------------------------------------------------------------------- | -------------------------------------------- |
| P0    | the repository (the upstream link), this README, the docs, the Go frame and its CI                            | done                                         |
| P1    | the design                                                                                                    | done                                         |
| P2    | the formats, the snapshot reader, the scorer; steps 1-3, `replay`                                             | done (to be tuned on a recorded collection)  |
| P3    | the model step: Nova, the JSON shape, evidence ids, redaction, limits, the injection checks                   | done (to be scored on a recorded collection) |
| P4a   | the telemetry: Tempo and its metrics-generator, Beyla (eBPF), the general alerts, `enable_aiops`              | done, tried live                             |
| P4b   | the analyzer in the cluster: its webhook, Deployment, read-only rights, Bedrock role, the Alertmanager route  | done, tried live                             |
| P5a   | the live analysis: the collectors (Prometheus, Loki, Tempo, Kubernetes, Argo CD), a diagnosis per alert group | done, tried live                             |
| P5b   | the `record` mode (a live snapshot saved in the platform's format), the AIOps dashboard in Grafana            | done, tried live                             |
| P6    | app-independent fault scenarios that write the truth themselves, the example workload under `k8s/examples`    | done, tried live                             |
| P7    | a short live run on the example workload ([the checklist](docs/aiops/live-test.md)): the loop works; done     | done (2026-12-29), the findings fixed        |

## Repository structure

```text
apps/analyzer/      the analyzer (Go): the pipeline, replay and score, later the webhook and the collectors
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
