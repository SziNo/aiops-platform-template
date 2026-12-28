# AIOps 04. The analyzer in the cluster: its webhook, its image, its rights

> After [03-traces-and-general-alerts.md](03-traces-and-general-alerts.md): the alerts fire, now something must
> receive them.

## The problem

The general alerts go to Alertmanager, which by default sends them nowhere (the chart's `null` receiver). The analyzer
must get every notification, inside the cluster, without any other pod being able to feed it fake alerts. Later
(phase P5) it will read Prometheus, Loki, Tempo, Kubernetes and Argo CD, and call Bedrock: it needs exactly those
rights and no more, prepared now, so that P5 is code only.

## The pieces

| Piece                   | Where                                                                     | Job                                                                                |
| ----------------------- | ------------------------------------------------------------------------- | ---------------------------------------------------------------------------------- |
| `analyzer serve`        | `apps/analyzer/cmd/analyzer`, `internal/webhook`                          | the webhook: `POST /alertmanager` (token), `GET /recent` (token), `GET /healthz`   |
| the image               | `apps/analyzer/Dockerfile`, `.github/workflows/analyzer-image.yml`        | distroless, non-root; built and smoke-tested on every PR, pushed to GHCR from main |
| the Deployment, Service | `terraform/platform/modules/aiops/analyzer.tf`                            | one replica, the restricted profile, on an app node                                |
| the webhook token       | `analyzer.tf`                                                             | a generated password, one copy for the analyzer, one for Alertmanager              |
| read-only rights        | `analyzer.tf` (ClusterRole `aiops-analyzer-read`)                         | pods, events, workloads, nodes, Argo CD Applications: get, list, watch. No Secrets |
| the Bedrock role        | `analyzer.tf` (Pod Identity)                                              | `bedrock:InvokeModel` on one model, only through its EU inference profile          |
| Alertmanager's route    | `terraform/platform/aiops.tf` → the observability module's `extra_values` | every notification to the analyzer, with the token from a mounted Secret           |

## The picture

```mermaid
flowchart LR
    P["Prometheus<br/>the alert rules"] --> AM["Alertmanager<br/>route: aiops-analyzer"]
    S1["Secret aiops-webhook<br/>(monitoring)"] -. "mounted file" .-> AM
    AM -- "POST /alertmanager<br/>Authorization: Bearer token" --> A["analyzer<br/>(aiops)"]
    S2["Secret analyzer-webhook<br/>(aiops)"] -. "env" .-> A
    A -. "P5: get, list, watch<br/>(ClusterRole)" .-> K["Kubernetes API"]
    A -. "P5: InvokeModel<br/>(Pod Identity)" .-> B["Bedrock<br/>EU profile"]
```

## The code

**The webhook** reads Alertmanager's payload (version 4), turns each alert into the analyzer's own `Alert` (the same
shape a snapshot's `alerts.json` gives: the service from the `service` label, or `app`, `container`, `deployment`,
`job`), keeps the last 50 notifications in memory, and writes one JSON log line per notification (Loki collects it).
It refuses a request without the token (401), a body over 1 MiB (413), and anything that is not payload version 4
(400). The token is compared in constant time. On SIGTERM it lets the requests in flight finish, then exits.

**Why a token, not a NetworkPolicy:** the template's VPC CNI does not enforce NetworkPolicies, so a policy that says
"only Alertmanager" would be a comment, not a check. Any pod in the cluster can reach the Service; only the one with
the token is listened to. Alertmanager reads it from a file (`credentials_file`), so it is in no Helm value.

**The image** is one static binary on `distroless/static` (no shell, no package manager), user 65532. The Deployment
runs it with a read-only root filesystem, no capabilities, no privilege escalation and the default seccomp profile:
the restricted Pod Security profile. The namespace cannot enforce that profile, because Beyla, in the same namespace,
is privileged; the pod meets it on its own.

**Why GHCR:** the image belongs to the template, not to an AWS account. CI pushes it with `GITHUB_TOKEN` (no AWS role),
and the nodes pull it through the NAT like any public image. The tag is the commit SHA: what runs is always one
commit.

## Permissions in this part

| Who                 | What                                                                                                    | Why                                                         |
| ------------------- | ------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------- |
| the analyzer (K8s)  | get, list, watch: pods, services, endpoints, nodes, namespaces, events, workloads, Argo CD Applications | the collectors (P5): what runs, what happened, what changed |
| the analyzer (K8s)  | nothing on Secrets, ConfigMaps, and no write verb                                                       | apps keep sensitive settings there; the analyzer only reads |
| the analyzer (AWS)  | `bedrock:InvokeModel` on the inference profile, and on the model behind it only through it              | the model step (P5); one model, no `bedrock:*`              |
| the `push` job (CI) | `packages: write`, only on main                                                                         | pushing the image; pull requests build and test, no write   |

## Check it

Without a cluster:

```bash
cd apps/analyzer
go test ./internal/webhook/                     # token, payload, size limit, newest first, health
ANALYZER_WEBHOOK_TOKEN=a-local-token-of-16+ go run ./cmd/analyzer serve -listen 127.0.0.1:8080
```

**The first image** (once per repository): merge to main and wait for the `analyzer-image` workflow. The package
must be public, because the nodes have no credentials for GHCR. A package linked to a **public** repository (the
image's `org.opencontainers.image.source` label does that) comes out public by itself; from a **private** repository
it comes out private: then on GitHub, your profile → Packages → `<repo>/analyzer` → Package settings → Change
visibility → Public. The workflow's summary prints the line for `terraform/platform/terraform.tfvars`
(`analyzer_image = "ghcr.io/..."`).

On a live cluster (phase P7):

```bash
kubectl -n aiops get deploy analyzer                       # 1/1
kubectl -n aiops logs deploy/analyzer                      # "listening", then a "notification" line per alert group
terraform -chdir=terraform/platform output -raw aiops_analyzer_recent_command   # then run what it prints
```

Alertmanager's Watchdog alert always fires, and goes to `null`: the first notification the analyzer gets is a real
alert (or one caused on purpose).

## When it fails

| Symptom                                          | Cause, fix                                                                                                      |
| ------------------------------------------------ | --------------------------------------------------------------------------------------------------------------- |
| the analyzer pod `ImagePullBackOff`              | the GHCR package is still private, or the tag in tfvars is not pushed yet (the workflow's summary has the line) |
| Alertmanager pod `ContainerCreating` for minutes | it waits for the `aiops-webhook` Secret: on the first apply the AIOps module creates it after the stack         |
| the analyzer logs nothing when an alert fires    | Alertmanager's log: `401` means the two Secrets differ (re-apply), `no such host` means the Service is missing  |
| `unauthorized` from `/recent`                    | the token in the command is wrong or empty: read it from the `analyzer-webhook` Secret in `aiops`               |
| the pod is refused by the API server             | a Pod Security label was put on `aiops`: the analyzer meets restricted, Beyla needs privileged                  |
