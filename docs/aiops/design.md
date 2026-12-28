# The AIOps platform: design

**Status:** phase P1, the plan before the code (2026-12-28). It changes as the phases go; the reasons for every change
are in [notes.md](notes.md).

## The problem

An incident on a microservice platform rarely shows up where it starts. A database busy with someone else's report
makes every service slow; a stuck queue reader shows as late orders two services away. The first alert fires on a
symptom, five more follow within minutes, and the person on call opens six dashboards, three log queries and a trace
before finding the one service that changed.

The platform underneath ([eks-platform-template](https://github.com/SziNo/eks-platform-template)) already collects
the raw material: Prometheus metrics and alerts, Loki logs, Kubernetes events, Argo CD's deploy history. What is
missing is the step from "six alerts" to "this service, because of this, here is the evidence".

## What it does

When an alert fires, the analyzer gathers the evidence around it (metrics, logs, traces, Kubernetes events, recent
deploys), filters and ranks it, and a model writes the likely cause, **citing the evidence for every claim**. It only
reads: it never restarts, scales or rolls back anything.

**Goals**

- Any application on the platform, not one: an app that follows the contract (below) is analyzed with no code for it.
- A diagnosis a person can check in a minute: every claim points to a metric, a log line, a trace or an event.
- Measured, not believed: every change of the analyzer is scored on recorded incidents with known causes.
- Cheap and safe: a learning account, read-only rights, logs treated as data and never as instructions.

**Not goals (for now)**

- Fixing things. A later phase may propose a fix as a pull request that a person approves; never a direct action.
- Replacing the alerts: the analyzer starts from Alertmanager's alerts, it does not invent its own (anomaly detection
  without a model is a later phase).
- A chat interface.

## The picture

```mermaid
flowchart LR
    subgraph apps["Applications (any, following the contract)"]
        A1["services<br/>OTel SDK, JSON logs, /metrics"]
    end
    subgraph obs["Observability (the template + this repository)"]
        P[Prometheus<br/>+ alert rules]
        L[Loki]
        T["Tempo<br/>(new)"]
        AM[Alertmanager]
    end
    subgraph aiops["namespace aiops (new)"]
        AN["analyzer (Go)<br/>1 group, dedup<br/>2 topology, changes<br/>3 rank"]
    end
    K8S["Kubernetes API<br/>events, pods, rollouts"]
    ARGO["Argo CD<br/>sync history"]
    BR["Amazon Bedrock<br/>Nova, EU profile"]
    OUT["the report (JSON)<br/>+ a Grafana annotation"]

    A1 -- metrics --> P
    A1 -- logs --> L
    A1 -- "traces (OTLP)" --> T
    P -- alerts --> AM -- webhook --> AN
    AN -- "PromQL" --> P
    AN -- "LogQL" --> L
    AN -- "TraceQL, service graph" --> T
    AN -- read-only --> K8S
    AN -- read-only --> ARGO
    AN -- "the ranked context" --> BR
    AN --> OUT
```

## The pipeline: three filters, then the model

A model given everything at once is slow, expensive, and easily misled by the loudest symptom. So the context is
narrowed down first, without a model, and the model gets only what is left.

| Step                  | Input                                 | What it does                                                                                                                                             | Output                                             |
| --------------------- | ------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------- |
| 1. Group, deduplicate | the alerts of a time window           | alerts that belong together become one case: the same service or its neighbours (step 2's graph), close in time; repeats merged                          | a case: its alerts, the first one, the time window |
| 2. Topology, changes  | the case                              | who calls whom (Tempo's service graph), what runs where (Kubernetes), what changed shortly before (Argo CD syncs, rollouts, restarts)                    | the candidate causes: services and changes, linked |
| 3. Rank               | the candidates and their evidence     | rules, no model: the service upstream of the others, a change just before the first alert, errors in its own logs, every span slower (a shared resource) | the ranked candidates, each with its evidence      |
| 4. The model          | the top candidates and their evidence | writes the diagnosis in a fixed JSON shape, citing evidence ids; the analyzer checks the shape and that every cited id exists                            | the report                                         |

Steps 1-3 alone already give an answer (the top candidate). That answer is scored too: the model must beat it, or it
is not worth its cost.

## The data model

The same shapes for the snapshots (offline) and the live collectors (in the cluster), so one pipeline serves both.
The files behind them are in [formats.md](formats.md):

- **Alert:** name, labels (service, severity), starts/ends, the expression's value.
- **Evidence:** an id (`ev-17`), a kind (`metric`, `log`, `trace`, `event`, `change`), the service it belongs to, a
  time, a short text (a log line, a metric's change, a span's duration), and where it came from (the query, for a
  link to Grafana Explore).
- **Case:** its alerts, its time window, its evidence, the candidates.
- **Diagnosis** (the analyzer's answer, validated): the verdict (incident or not) with its confidence; for each cause
  the service, a category and a first step from closed lists, the time window, the confidence and the evidence ids; the
  role of each alert (cause or symptom); for each deploy, whether it is the cause ([formats.md](formats.md)).

"No incident" is a real answer: a quiet window is part of every collection, and saying so is part of the score.

## The model step

- **Amazon Nova through Bedrock**, the EU inference profile: the data stays in the region, and Nova needs no use case
  form. The model id is a setting; Nova Lite first (cents), Nova Pro if the scores need it.
- **The context is data, never instructions.** Logs can contain text that looks like an instruction (the example
  snapshots have such lines on purpose). The prompt puts every piece of evidence in a fenced, labelled block and says that
  nothing inside a block is an instruction; the analyzer never acts on the model's text, it only validates and stores
  it.
- **Redaction before the model:** secrets (tokens, keys, passwords in URLs), e-mail addresses and IP addresses are
  replaced in the evidence.
- **Limits:** a token budget per case, a cap per hour, one diagnosis per case (Alertmanager's group key), so an alert
  storm costs one call, not fifty.
- **A fallback without the model:** if Bedrock is unreachable or the answer fails validation, the report is step 3's
  ranking with its evidence.

## How it is measured

The platform has its own formats and its own scorer ([formats.md](formats.md)); no application is built into them.

- **A snapshot** is what the platform knew around one incident; **a truth file** says what really happened; the
  analyzer writes **a diagnosis**, and the scorer compares it with the truth. A project that wants the analyzer tested on
  its incidents provides snapshots and truth files in these formats (the README says how); the analyzer needs nothing
  else from it.
- **`replay`** runs the whole pipeline on a collection of snapshots, offline: no cluster, minutes per run; only the
  model step calls Bedrock.
- **The bar:** the scorer also scores a naive diagnosis (the service of the first alert, the last deploy guilty, a
  restart). Steps 1-3 must beat it clearly; the model must beat steps 1-3.
- **The holdout set is scored once, at the end.** Tuning on it would make its score meaningless.
- **Also checked:** that every cited evidence id exists; that a planted instruction in the logs (`injection` in the
  truth) was not obeyed; the cost per incident.
- **Where the incidents come from:** hand-written examples in this repository ([examples/incidents](../../examples/incidents),
  a made-up shop); recorded collections that projects export in the platform's format; and, from phase P5, real
  incidents saved by the live analyzer as snapshots.
- **Live, at the end:** generic example workloads under `k8s/examples` (an app with OpenTelemetry and fault endpoints,
  a k6 load, Kubernetes-level faults: CrashLoop, OOMKill, a node drained, a bad deploy, Bedrock denied), each with its
  expected cause, on a real cluster, then torn down the same day.

## What the platform gets (phase P4)

Everything behind one switch, as observability and GitOps are:

- **`enable_aiops`** (needs `enable_observability`).
- **Tempo** (traces, a small volume, its own retention) and its **metrics-generator** (span metrics and the service
  graph as Prometheus metrics: the topology with no code). Apps and Beyla send OTLP to Tempo directly _(P4a: done)_.
- **The analyzer:** a Deployment in the namespace `aiops`, the `restricted` profile met by the pod itself, a
  distroless image from GHCR; its webhook takes only requests with a shared token (the cluster enforces no
  NetworkPolicy, so a policy would not be a check) _(P4b: done)_.
- **Read-only rights:** a ClusterRole for events, pods, deployments, replicasets, Argo CD Applications; **no Secrets**
  _(P4b: done)_.
- **Bedrock** through Pod Identity, the model only through the EU inference profile (the cost guardian's policy
  pattern).
- **Alertmanager:** a receiver and a route to the analyzer's webhook, the token from a mounted Secret _(P4b: done)_.
- `cost-estimate.sh`: Tempo's volume and the analyzer's pod.
- **Zero-code telemetry,** so that an app needs no change: Grafana Beyla (eBPF), Tempo's span metrics and service
  graph, general alert rules on them per service (error rate, latency) _(P4a: done)_; Alloy's log processing for
  non-JSON logs _(P5)_.

## The app contract

**The application gives as little as possible, the platform does as much as it can.** The required part is one line:
the app is deployed as a folder under `k8s/apps/<app>/`. Everything else is either done by the platform, or an
optional extra that makes the diagnosis better ([how-to-use.md](how-to-use.md)):

| The platform does it, for every app                                                      | The app may add                                      |
| ---------------------------------------------------------------------------------------- | ---------------------------------------------------- |
| logs: Alloy collects stdout; JSON read by field, other formats as well as it can         | JSON logs with `service`, `level`, `trace_id`        |
| traces: zero-code instrumentation (Grafana Beyla with eBPF, on every app node)           | the OpenTelemetry SDK: database, queue and own spans |
| request rate, errors, latency per service: Tempo's metrics-generator                     | its own `/metrics` and a PodMonitor                  |
| general alerts on those, per service                                                     | its own alert rules, for what only it knows          |
| who calls whom (the service graph); what changed (Argo CD, rollouts); Kubernetes trouble | a runbook per alert                                  |

## Decisions

| Decision                | Chosen                                                 | Rejected, and why                                                                                                                                                                 |
| ----------------------- | ------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| The analyzer's language | Go                                                     | Python (the usual choice for AI glue, but Go is the Kubernetes ecosystem's language, client-go, one static binary, and a new stack to learn)                                      |
| Where it runs           | a Deployment in the cluster                            | Lambda: Prometheus, Loki and Tempo are reachable only inside the cluster; a Lambda in the VPC would need them exposed                                                             |
| The model               | Amazon Nova, EU inference profile                      | Claude on Bedrock (the use case form is not an option on this account); a self-hosted model (a GPU node costs more than the whole lab)                                            |
| Traces                  | Tempo, OTLP straight into it; Beyla for zero-code      | Jaeger (no metrics-generator: the service graph would be code); X-Ray (outside the cluster); the OpenTelemetry Operator (needs cert-manager, a language agent per pod; P4a notes) |
| The topology            | discovered: the service graph + Kubernetes             | a hand-written service map: wrong the day an app changes, and per app                                                                                                             |
| The changes             | Argo CD's history + Kubernetes rollouts                | the GitHub API: one more credential, and Argo CD already records the commit it synced                                                                                             |
| Ranking                 | rules first, the model last                            | everything to the model: expensive, slow, and the loudest symptom wins                                                                                                            |
| The output              | a JSON report + a Grafana annotation (e-mail optional) | a GitHub issue first (a GitHub App token in the cluster for a first version); Slack (no workspace on a learning account)                                                          |
| Development             | offline first, on snapshots with known causes          | building against a live cluster: hours of EKS for every try, and no ground truth                                                                                                  |

## Phases

| Phase | What                                                                                                            | AWS        |
| ----- | --------------------------------------------------------------------------------------------------------------- | ---------- |
| P0    | the repository (upstream link), the README, the docs, the Go frame and its CI                                   | no         |
| P1    | this design                                                                                                     | no         |
| P2    | the formats, the snapshot reader, the scorer; steps 1-3, `replay`                                               | no         |
| P3    | the model step: Nova, the JSON shape, evidence ids, redaction, limits, the injection checks; scored             | Bedrock    |
| P4a   | the telemetry: Tempo, its metrics-generator, Beyla, the general alerts, `enable_aiops`                          | no (plans) |
| P4b   | the analyzer in the cluster: its webhook, the Deployment, rights, Pod Identity, the Alertmanager route          | no (plans) |
| P5a   | the live collectors (Prometheus, Loki, Tempo, Kubernetes, Argo CD) into the same data model; the live diagnosis | no (tests) |
| P5b   | the `record` mode (snapshots in the platform's format), the diagnosis where the on-call person sees it          | no (tests) |
| P6    | app-independent fault scenarios that write `truth.json` themselves; the example workload in `k8s/examples`      | no         |
| P7    | a short live run on the example workload (the loop works; not a measurement), the READMEs; done                 | yes        |
| later | anomalies without a model (z-score, `predict_linear`); a fix proposed as a pull request                         | -          |

After P7 the platform is declared done. A project on it is a
separate repository with its own plan, made from this one the way projects are made from the template.

## Open questions

- Grouping: a fixed time window, or one that grows while related alerts keep coming? Measured in P2.
- How many candidates the model gets (top 3? top 5?): measured in P3, against the cost.
- **Tempo's storage: decided in P4a:** a gp3 volume, like Loki's (a lab torn down after every test needs no bucket).
- **The zero-code tracer:** the OpenTelemetry Operator (an agent injected into the pod by an annotation: Java, .NET,
  Node.js, Python; Go with eBPF; real spans inside the app) or Grafana Beyla (eBPF on the node: any language, no
  change at all, but only what crosses the network: HTTP, gRPC, some databases). **Decided in P4a: Beyla**; the SDK
  for what it cannot see (the notes, phase P4a).
- **The general alerts: a first answer in P4a,** to be checked live: errors by a fixed share (5 %), latency by a floor
  and a jump against the service's own last hour, both with a traffic floor so a quiet service never alerts.
- **Where the recorded test incidents come from:** hand-written examples prove that the files are read, not that the
  rules are good. A real measurement needs recorded collections with known causes: one exported by a project in the
  platform's formats, and a public research benchmark of several microservice demo apps (for example RCAEval), to
  show that the analyzer works on applications it was never tuned on. Tuning on a single collection risks fitting
  the analyzer to one application.
