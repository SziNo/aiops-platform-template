# AIOps platform template

An **AIOps layer on an Amazon EKS platform**: when an alert fires, an analyzer gathers the evidence around it
(metrics, logs, traces, Kubernetes events, recent deploys), narrows it down with rules, and a model writes the likely
cause, **citing the evidence for every claim**. It only reads; it never changes anything in the cluster. Any
application that follows a short contract is analyzed, with no code written for it.

> **Status:** in progress. Phase P1, the design: [docs/aiops/design.md](docs/aiops/design.md). Nothing here is built
> or tested live yet beyond the platform underneath, which is.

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

## How it works (planned)

| Step                  | What                                                                                                               |
| --------------------- | ------------------------------------------------------------------------------------------------------------------ |
| 1. Group, deduplicate | the alerts of one incident become one case                                                                         |
| 2. Topology, changes  | who calls whom (Tempo's service graph), what runs where (Kubernetes), what changed just before (Argo CD, rollouts) |
| 3. Rank               | rules pick the likely causes and their evidence, no model yet                                                      |
| 4. The model          | Amazon Nova (Bedrock, EU profile) writes the diagnosis in a fixed JSON shape, citing evidence ids that are checked |

Logs are treated as data, never as instructions; secrets, e-mail addresses and IPs are removed before the model sees
anything; one call per incident, with a budget. The details and the decisions:
[docs/aiops/design.md](docs/aiops/design.md).

## Onboarding an application (planned)

An application is analyzed when it does five things; the platform finds the rest on its own.

| The app provides                                                     | The platform finds on its own                               |
| -------------------------------------------------------------------- | ----------------------------------------------------------- |
| the OpenTelemetry SDK, traces to the platform's OTLP address         | who calls whom (the service graph)                          |
| a `service.name` per service, the same in traces, logs and metrics   | which pods, nodes and zones a service runs on               |
| JSON logs on stdout, with the trace id                               | what changed: Argo CD syncs, rollouts, restarts, OOMKills   |
| Prometheus metrics and a PodMonitor, in its `k8s/apps/<app>/` folder | Kubernetes-level trouble: CrashLoop, Pending, drained nodes |
| its alert rules and a runbook per alert, in the same folder          | the time window and the neighbours of every alert           |

The step-by-step version (the folder, the merge, how to see that the analyzer covers the app, and how to cause an
alert once to check it) comes with phase P5.

## How it is tested

- **Offline, every change:** incident snapshots with known causes, in the platform's own formats. The analyzer replays
  them, and the platform's scorer compares its answers with the truth. The bar: a naive diagnosis, scored the same way;
  the holdout set is scored once, at the end.
- **Live, at the end:** generic example workloads on a real cluster (an app with OpenTelemetry and fault endpoints, a
  load, Kubernetes-level faults), each with its expected cause, then torn down the same day.

## Phases

| Phase | What                                                                                                 | Status                                      |
| ----- | ---------------------------------------------------------------------------------------------------- | ------------------------------------------- |
| P0    | the repository (the upstream link), this README, the docs, the Go frame and its CI                   | done                                        |
| P1    | the design                                                                                           | done                                        |
| P2    | the formats, the snapshot reader, the scorer; steps 1-3, `replay`                                    | done (to be tuned on a recorded collection) |
| P3    | the model step: Nova, the JSON shape, evidence ids, redaction, limits, the injection checks          |                                             |
| P4    | the platform: Tempo, OTLP, `enable_aiops`, the analyzer's Deployment, rights, the Alertmanager route |                                             |
| P5    | the live collectors, the onboarding guide                                                            |                                             |
| P6    | the example workloads under `k8s/examples`                                                           |                                             |
| P7    | the live test, the holdout score, done                                                               |                                             |

## Testing the analyzer with your own incidents

The analyzer can be scored on any project's incidents. The project provides, for each incident:

- **a snapshot:** what the platform knew around it (alerts, changes, metrics, logs, traces);
- **a truth file:** what really happened (the causes, the role of each alert, which deploy was guilty, or "no incident").

Both in the platform's formats, in one folder per incident, the incidents split into `dev` (to work with) and
`holdout` (scored once). The formats, the folder layout, where to keep the files, and how the score works:
**[docs/aiops/formats.md](docs/aiops/formats.md)**. Working examples to copy:
**[examples/incidents](examples/incidents)** (a made-up shop: a bad release, and a quiet window).

```bash
cd apps/analyzer
go run ./cmd/analyzer replay -in <collection> -set dev -out answers
go run ./cmd/analyzer score -in <collection> -set dev -answers answers
```

## Projects built on this platform

None yet. The first one comes after P7: a separate repository with its own
plan, made from this one the way the earlier projects were made from the template.

## Repository structure

```text
apps/analyzer/      the analyzer (Go): the pipeline, replay and score, later the webhook and the collectors
examples/incidents/ example snapshots with their truth, in the platform's formats (a made-up shop)
docs/aiops/         this project: the design, the file formats, the notes, the check questions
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
