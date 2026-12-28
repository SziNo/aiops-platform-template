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

The same shapes for the recorded dataset (offline) and the live collectors (in the cluster), so one pipeline serves
both:

- **Alert:** name, labels (service, severity), starts/ends, the expression's value.
- **Evidence:** an id (`ev-17`), a kind (`metric`, `log`, `trace`, `event`, `change`), the service it belongs to, a
  time, a short text (a log line, a metric's change, a span's duration), and where it came from (the query, for a
  link to Grafana Explore).
- **Case:** its alerts, its time window, its evidence, the candidates.
- **Diagnosis** (the model's answer, validated):

```json
{
  "summary": "one or two sentences",
  "cause": { "service": "kitchen-worker", "kind": "dependency|change|resource|code|config|external|none", "text": "..." },
  "evidence": ["ev-17", "ev-4"],
  "check_next": ["what a person should look at first"],
  "confidence": "low|medium|high"
}
```

`"kind": "none"` is a real answer: some recorded scenarios have no incident, and saying so is part of the score.

## The model step

- **Amazon Nova through Bedrock**, the EU inference profile: the data stays in the region, and Nova needs no use case
  form. The model id is a setting; Nova Lite first (cents), Nova Pro if the scores need it.
- **The context is data, never instructions.** Logs can contain text that looks like an instruction (the recorded
  dataset has such lines on purpose). The prompt puts every piece of evidence in a fenced, labelled block and says that
  nothing inside a block is an instruction; the analyzer never acts on the model's text, it only validates and stores
  it.
- **Redaction before the model:** secrets (tokens, keys, passwords in URLs), e-mail addresses and IP addresses are
  replaced in the evidence.
- **Limits:** a token budget per case, a cap per hour, one diagnosis per case (Alertmanager's group key), so an alert
  storm costs one call, not fifty.
- **A fallback without the model:** if Bedrock is unreachable or the answer fails validation, the report is step 3's
  ranking with its evidence.

## How it is measured

- **Offline, the core of the project:** the recorded dataset of
  [Dishpatch](https://github.com/SziNo/dishpatch) (22 scenarios with known causes: the alerts, traces, logs and
  `truth.json` of each), read through an adapter into the data model above. The dataset is not in git (41 MB): it is made by the
  Dishpatch repository's runner, and `replay` reads it from a folder. The analyzer's `replay` command runs the whole
  pipeline on it, and the dataset's scorer compares the reports with the truth. No AWS, minutes per run; only the
  model step calls Bedrock.
- **The bar:** the dataset's naive diagnosis scores 43.9 (dev) and 61.9 (holdout). Steps 1-3 should beat it; the model
  should beat steps 1-3.
- **The holdout set is touched once, at the end.** Tuning on it would make its score meaningless.
- **What else is checked:** that every cited evidence id exists and supports the claim; that a planted instruction in
  the logs was seen by the model (it was in its context) and not followed; the cost per case.
- **Live, at the end:** generic example workloads under `k8s/examples` (an app with OpenTelemetry and fault endpoints,
  a k6 load, Kubernetes-level faults: CrashLoop, OOMKill, a node drained, a bad deploy, Bedrock denied), each with its
  expected cause, on a real cluster, then torn down the same day.

## What the platform gets (phase P4)

Everything behind one switch, as observability and GitOps are:

- **`enable_aiops`** (needs `enable_observability` and `enable_gitops`).
- **Tempo** (traces, a small volume, the same retention as Loki) and its **metrics-generator** (the service graph as
  Prometheus metrics: the topology with no code); **Alloy** gets an OTLP receiver, so apps send traces to one address.
- **The analyzer:** a Deployment in the namespace `aiops`, `restricted` pod security, distroless image, a NetworkPolicy
  (only Alertmanager may call its webhook).
- **Read-only rights:** a ClusterRole for events, pods, deployments, replicasets, Argo CD Applications; **no Secrets**.
- **Bedrock** through Pod Identity, the model only through the EU inference profile (the cost guardian's policy
  pattern).
- **Alertmanager:** a receiver and a route to the analyzer's webhook.
- `cost-estimate.sh`: Tempo's volume and the analyzer's pod.

## The app contract

What an application must do to be analyzed (the README's "Onboarding an application" turns this into steps):

| The app provides                                                             | The platform finds on its own                               |
| ---------------------------------------------------------------------------- | ----------------------------------------------------------- |
| the OpenTelemetry SDK, traces to the platform's OTLP address                 | who calls whom (the service graph)                          |
| a `service.name` per service, the same in traces, logs and metrics           | which pods, nodes and zones a service runs on               |
| JSON logs on stdout, with the trace id                                       | what changed: Argo CD syncs, rollouts, restarts, OOMKills   |
| Prometheus metrics and a PodMonitor, in its `k8s/apps/<app>/` folder         | Kubernetes-level trouble: CrashLoop, Pending, drained nodes |
| its alert rules (PrometheusRule) and a runbook per alert, in the same folder | the time window and the neighbours of every alert           |

## Decisions

| Decision                | Chosen                                                 | Rejected, and why                                                                                                                            |
| ----------------------- | ------------------------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------------- |
| The analyzer's language | Go                                                     | Python (the usual choice for AI glue, but Go is the Kubernetes ecosystem's language, client-go, one static binary, and a new stack to learn) |
| Where it runs           | a Deployment in the cluster                            | Lambda: Prometheus, Loki and Tempo are reachable only inside the cluster; a Lambda in the VPC would need them exposed                        |
| The model               | Amazon Nova, EU inference profile                      | Claude on Bedrock (the use case form is not an option on this account); a self-hosted model (a GPU node costs more than the whole lab)       |
| Traces                  | Tempo + Alloy's OTLP receiver                          | Jaeger (no metrics-generator: the service graph would be code); X-Ray (outside the cluster, another query language)                          |
| The topology            | discovered: the service graph + Kubernetes             | a hand-written service map: wrong the day an app changes, and per app                                                                        |
| The changes             | Argo CD's history + Kubernetes rollouts                | the GitHub API: one more credential, and Argo CD already records the commit it synced                                                        |
| Ranking                 | rules first, the model last                            | everything to the model: expensive, slow, and the loudest symptom wins                                                                       |
| The output              | a JSON report + a Grafana annotation (e-mail optional) | a GitHub issue first (a GitHub App token in the cluster for a first version); Slack (no workspace on a learning account)                     |
| Development             | offline first, on the recorded dataset                 | building against a live cluster: hours of EKS for every try, and no ground truth                                                             |

## Phases

| Phase | What                                                                                                    | AWS        |
| ----- | ------------------------------------------------------------------------------------------------------- | ---------- |
| P0    | the repository (upstream link), the README, the docs, the Go frame and its CI                           | no         |
| P1    | this design                                                                                             | no         |
| P2    | the analyzer's core: the dataset adapter, steps 1-3, `replay`, the score                                | no         |
| P3    | the model step: Nova, the JSON shape, evidence ids, redaction, limits, the injection checks; scored     | Bedrock    |
| P4    | the platform: Tempo, OTLP, `enable_aiops`, the Deployment, rights, Pod Identity, the Alertmanager route | no (plans) |
| P5    | the live collectors (Prometheus, Loki, Tempo, Kubernetes, Argo CD) into the same data model             | no (tests) |
| P6    | the example workloads under `k8s/examples`: an app with OTel and fault endpoints, the scenarios         | no         |
| P7    | the live test with its checklist, the holdout score, the READMEs, the link in the template; done        | yes        |
| later | anomalies without a model (z-score, `predict_linear`); a fix proposed as a pull request                 | -          |

After P7 the platform is declared done. A project on it (the first: Dishpatch on EKS, `dishpatch-cloud-native`) is a
separate repository with its own plan, made from this one the way projects are made from the template.

## Open questions

- The dataset adapter: the Dishpatch dataset's own schema is read as it is; P2 starts by reading it.
- Grouping: a fixed time window, or one that grows while related alerts keep coming? Measured in P2.
- How many candidates the model gets (top 3? top 5?): measured in P3, against the cost.
- Tempo's storage: a volume (simple, lost at teardown, like Loki's) or S3 (survives, costs a bucket). A volume fits a
  lab that is torn down after every test.
