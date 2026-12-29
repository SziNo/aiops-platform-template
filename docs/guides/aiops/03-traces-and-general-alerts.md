# AIOps 03. Traces with no change in the app, and general alerts per service

> After [02-the-model-step.md](02-the-model-step.md). The analyzer is fed by what this part collects: the service
> graph is its topology, the general alerts are its triggers.

## The problem

The analyzer needs three things from every application: who calls whom, how each service is doing (requests, errors,
latency), and an alert when one of them goes wrong. The usual way is code in every app: an OpenTelemetry SDK, a
`/metrics` endpoint, alert rules written per app. The platform's rule is the opposite: **the app gives as little as
possible, the platform does as much as it can.** So all three must come from the cluster, with nothing in the app.

## The pieces

| Piece                       | Where                                                  | Job                                                                                            |
| --------------------------- | ------------------------------------------------------ | ---------------------------------------------------------------------------------------------- |
| `enable_aiops`, `aiops`     | `terraform/platform/aiops.tf`                          | the switch and the settings; the two lines that tie it to the observability and GitOps modules |
| Beyla (DaemonSet)           | `modules/aiops/beyla.tf`, `values/beyla.yaml`          | eBPF on every app node: a span for every HTTP / gRPC / SQL / Redis call of every process       |
| Tempo (one pod, gp3 volume) | `modules/aiops/tempo.tf`, `values/tempo.yaml`          | stores the traces (24 h); its metrics-generator turns spans into Prometheus metrics            |
| Prometheus' write receiver  | `aiops.tf` → the observability module's `extra_values` | lets Tempo write those metrics into the existing Prometheus                                    |
| the general alerts          | `modules/aiops/charts/aiops-alerts`                    | recording rules per service, two alerts; unit-tested (`tests/alerts-test.yaml`)                |
| Grafana's Tempo data source | `modules/aiops/grafana.tf`                             | traces, the service graph and the RED view in Grafana                                          |

## The picture

```mermaid
flowchart LR
    subgraph node["every app node"]
        A["app pods<br/>(no change)"]
        B["Beyla<br/>eBPF in the kernel"]
    end
    A -. "HTTP, gRPC, SQL calls<br/>seen in the kernel" .-> B
    S["an app with the SDK<br/>(optional, label<br/>aiops.platform/tracing=sdk)"]
    B -- "OTLP spans" --> T["Tempo<br/>traces, 24 h"]
    S -- "OTLP spans" --> T
    T -- "metrics-generator:<br/>span metrics,<br/>service graph<br/>(remote write)" --> P["Prometheus"]
    P --> R["recording rules<br/>aiops:service_*"]
    R --> AL["AIOpsServiceErrors<br/>AIOpsServiceSlow"]
    AL --> AM["Alertmanager"]
    G["Grafana"] --> T
    G --> P
```

## The code

**Beyla** loads eBPF programs into the node's kernel and attaches them to every process there. It sees each request a
process answers and each call it makes, in any language, and sends them to Tempo as spans. With `contextPropagation`
(the chart's default) it also writes the trace id into the outgoing requests, so the spans of one request through
several services become one trace: that is what the service graph is built from. The price: the pod is privileged,
with the node's process list (`hostPID`). It runs only on the app nodes (`node-role: apps`), and leaves the platform's
namespaces alone.

What Beyla cannot see is what happens inside a process (a function, a lookup in memory). An app that wants that uses
the OpenTelemetry SDK, sends to Tempo itself (`terraform output aiops_otlp_endpoint`), and carries the pod label
`aiops.platform/tracing: sdk`, so Beyla does not trace it a second time.

**Tempo** receives OTLP on 4317 (gRPC) and 4318 (HTTP). Its metrics-generator writes, every 15 seconds:

- `traces_spanmetrics_calls_total` and `traces_spanmetrics_latency_bucket`: requests and latency per service,
  operation, span kind and status, plus one extra label, `k8s_namespace_name`;
- `traces_service_graph_request_total` and its failed and latency siblings: every edge, client to server.

**The general alerts** use only SERVER spans: what a service answered, not what it asked others (a failing call to
another service is that service's own SERVER error). The recording rules give the same numbers to the alerts, Grafana
and later the analyzer:

| Rule                               | What                                           |
| ---------------------------------- | ---------------------------------------------- |
| `aiops:service_requests:rate5m`    | requests per second, per service and namespace |
| `aiops:service_errors:rate5m`      | failing requests per second                    |
| `aiops:service_error_ratio:rate5m` | the share of them                              |
| `aiops:service_latency_p95:5m`     | the 95th percentile of the latency             |

| Alert                      | Fires when (the tfvars defaults), for 5 minutes                                                                      |
| -------------------------- | -------------------------------------------------------------------------------------------------------------------- |
| `AIOpsServiceErrors`       | more than 5 % of the requests fail                                                                                   |
| `AIOpsServiceSlow`         | p95 above 0.5 s AND twice the service's own last hour (looked at 10 minutes back); with no past yet, the floor alone |
| `AIOpsContainerRestarting` | a container restarted at least twice in 10 minutes (kube-state-metrics; the container's name is the alert's service) |
| `AIOpsContainerOOMKilled`  | a container was killed for memory and restarted in the last 10 minutes                                               |

The two request alerts need at least 0.1 request per second: one failure out of three requests is no incident. The
two container alerts were added after the live test (P7): a bad rollout often hurts no user at first (the old pod
keeps serving while the new one crash-loops), so the request alerts stay quiet, and kube-prometheus-stack's own
`KubePodCrashLooping` waits 15 minutes. Errors use a fixed share
(5 % failing is bad for any service); latency also compares the service with itself, because a report endpoint that
always takes a second would fire all day against a fixed number.

## Permissions in this part

No AWS rights: everything runs inside the cluster, from public images. Kubernetes rights come with the charts: Beyla's
ServiceAccount reads pods, nodes, services and replica sets cluster-wide (to name the spans), and its pod is
privileged. No application may deploy into `aiops` (the GitOps deny list, from `aiops.tf`).

## Check it

Without a cluster, the alerts' unit test (what CI's `alert-rules` job runs). It needs Helm, `yq` and `promtool`
(from a Prometheus release):

```bash
cd terraform/platform/modules/aiops
helm template test charts/aiops-alerts -f charts/aiops-alerts/ci/test-values.yaml | yq '{"groups": .spec.groups}' > tests/rules.yaml
promtool test rules tests/alerts-test.yaml
```

On a live cluster (phase P7), after an app has had some traffic:

```bash
kubectl -n aiops get pods                                  # tempo-0 and one beyla pod per app node, all Running
kubectl -n aiops logs ds/beyla | grep -i instrument        # the processes it attached to
./scripts/ui.sh grafana                                    # Explore -> Tempo: Service Graph; Prometheus: aiops:service_requests:rate5m
```

## When it fails

| Symptom                                                     | Cause, fix                                                                                                                         |
| ----------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------- |
| no traces at all, Beyla's log shows no instrumented process | the app is in an excluded namespace, or carries the `sdk` label; or the node's kernel refused the eBPF programs (Beyla's log says) |
| traces, but every service is a separate trace               | context propagation is off or blocked; without it the service graph has no edges                                                   |
| traces in Tempo, no `traces_spanmetrics_*` in Prometheus    | Prometheus' write receiver is off (`enable_aiops` sets it through `extra_values`), or Tempo's log shows remote-write errors        |
| an app's spans appear twice                                 | it uses the SDK but lacks the `aiops.platform/tracing: sdk` pod label                                                              |
| `/orders/123`, `/orders/124` ... as separate operations     | Beyla's route heuristic did not catch the pattern; many series in Prometheus. The SDK names the route itself                       |
