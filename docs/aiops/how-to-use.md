# How to use the AIOps platform

Two things a project can do with it, and they are independent:

| You want to                                                | What your application has to give                         | Needed?  |
| ---------------------------------------------------------- | --------------------------------------------------------- | -------- |
| **have its incidents analyzed** (the analyzer works on it) | almost nothing: be deployed as a folder under `k8s/apps/` | yes      |
| **measure how well it is analyzed** (a quality check)      | incidents with known causes, in the platform's files      | optional |

> **Status:** the analyzer's offline part works today (phase P2: `replay` and `score`). The live part (the webhook,
> the collectors, the zero-code telemetry) comes with phases P4-P5; until then the sections marked _(planned)_ describe
> the target, not something you can run.

## 1. Have its incidents analyzed

**The rule of the platform: the application gives as little as possible, the platform does as much as it can.**

### What the platform does for every application, with no code in it _(planned, P4-P5)_

| What                                          | How the platform gets it                                                                                                                                                                                     |
| --------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| **logs**                                      | Alloy collects every pod's stdout into Loki; JSON is read field by field, other formats (logfmt, common patterns) as well as it can                                                                          |
| **traces**                                    | zero-code instrumentation: the OpenTelemetry Operator injects the agent into the pod (Java, .NET, Node.js, Python; Go with eBPF), or Grafana Beyla watches the HTTP and gRPC traffic with eBPF, any language |
| **request rate, errors, latency per service** | Tempo's metrics-generator, from the traces: no `/metrics` needed for these                                                                                                                                   |
| **who calls whom**                            | Tempo's service graph, from the traces                                                                                                                                                                       |
| **general alerts**                            | the platform's own rules on the above: a service's error rate jumped, a service slowed down                                                                                                                  |
| **Kubernetes-level trouble**                  | kube-state-metrics and the events: CrashLoop, OOMKill, Pending pods, drained nodes, a stuck Argo CD sync                                                                                                     |
| **what changed**                              | Argo CD's sync history (the commit), rollouts, restarts                                                                                                                                                      |

Which of the two zero-code tracers is used is decided in phase P4 (the design's open questions).

### What the application does

The minimum: it is deployed the platform's way, as a folder under `k8s/apps/<app>/` that Argo CD syncs (the template's
README, "Building a project"). Nothing else is required.

Each of these makes the diagnosis better, and none is required:

| Extra                                                           | What it adds                                                                                        |
| --------------------------------------------------------------- | --------------------------------------------------------------------------------------------------- |
| **JSON logs** with `timestamp`, `service`, `level`, `trace_id`  | every field is evidence; a log line is linked to its trace                                          |
| **the OpenTelemetry SDK** in the code                           | richer traces than zero-code: the database queries, the queues, your own spans and attributes       |
| **its own alert rules** (a PrometheusRule in its folder)        | alerts on what only the app knows ("orders are not being paid"), beside the platform's general ones |
| **a runbook per alert**, linked from the rule (`runbook_url`)   | the diagnosis can point a person to the right page                                                  |
| **its own metrics** (`/metrics` and a PodMonitor in its folder) | numbers the traces do not have: queue depths, pool sizes, business counters                         |
| **the same service name everywhere** (`service.name`)           | the analyzer joins the alerts, logs, traces and metrics of a service by its name                    |

### Checking that it works _(planned, P5)_

1. Deploy the app (merge its folder).
2. Check that its services show up in Tempo's service graph and its logs in Loki (`./scripts/ui.sh grafana`).
3. **Cause one alert on purpose** (an error, a slow call, a killed pod) and read the analyzer's report: a Grafana
   annotation on the dashboards, and the report itself. An alert that never fired has never been tested.

## 2. Measure how well it is analyzed (optional)

A quality check: incidents whose cause you know, the analyzer's answers for them, and the platform's scorer comparing
the two. Nothing here is needed for the analyzer to work.

### What to provide

For each incident, a folder with:

- **a snapshot**: what the platform knew around the incident (alerts, changes, metrics, logs, traces);
- **a `truth.json`**: what really happened (the cause's service, kind, first step and time window; which alert is
  nearest to the cause; which deploy was guilty; or "no incident").

The formats, field by field: [formats.md](formats.md). Two working examples to copy:
[examples/incidents](../../examples/incidents).

### Where to keep the files

```text
<collection>/
  dev/<incident-id>/        incident.json, alerts.json, changes.json, metrics.jsonl, logs.jsonl, traces.jsonl, truth.json
  holdout/<incident-id>/    the same; about a quarter of the incidents, scored once at the end
```

- **Small, hand-written incidents** can live in your repository, e.g. `aiops/incidents/`.
- **Recorded incidents** are usually too big for git: keep them outside it (a folder in `.gitignore`), and commit the
  program that makes them.
- **Do not let the names give the answer away:** `incident-07`, not `bad-release-3`.
- **Put a quiet window in each set** (a snapshot with no incident, `"incidents": 0`): saying "nothing is wrong" is part
  of the job.

### Where the incidents can come from

| Source                                                                                                               | Good for                                                     |
| -------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------ |
| hand-written snapshots, like the examples                                                                            | checking that the files are read; not a real measurement     |
| faults injected on purpose, while a recorder saves what the platform saw                                             | a real measurement: you know the cause because you caused it |
| real incidents, saved by the live analyzer as snapshots _(planned, P5)_, with the truth written after the postmortem | the most honest test: incidents nobody planned               |

### Running it

```bash
cd apps/analyzer
go run ./cmd/analyzer replay -in <collection> -set dev -out /tmp/answers                  # the analyzer's answers
go run ./cmd/analyzer score  -in <collection> -set dev -answers /tmp/answers              # the report
go run ./cmd/analyzer replay -in <collection> -set dev -out /tmp/naive -method naive      # the yardstick
go run ./cmd/analyzer score  -in <collection> -set dev -answers /tmp/naive
```

- **With the model** (Amazon Nova through Bedrock: your AWS profile needs `bedrock:InvokeModel` on the inference
  profile; a call costs a fraction of a cent):
  `go run ./cmd/analyzer replay -in <collection> -set dev -out /tmp/model -method model -max-calls 50`. The log
  reports the calls, the tokens, the cost, and every answer that fell back to the rules, with the reason.
- **The yardstick:** `naive` blames the first alert's service and the last deploy. The analyzer is worth something
  only if it beats it clearly.
- **`holdout` once, at the end:** change rules and prompts while looking at `dev` only. The report shows `holdout`
  only as an average, so nobody starts tuning on its single results.
- **Below 0 is worse than no answer:** a confident wrong diagnosis loses points; "unknown" with a low confidence does
  not.
