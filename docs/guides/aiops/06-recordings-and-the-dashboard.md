# AIOps 06. Recordings and the dashboard: keeping a live incident, showing the diagnosis

> After [05-the-live-analysis.md](05-the-live-analysis.md): the analyzer diagnoses every alert group. Two things
> were missing: a way to keep what it saw, and a place where a person sees what it said.

## The problem

A live diagnosis that cannot be checked later is a claim. To measure the analyzer on real incidents (a project's
own, or the fault scenarios of phase P6), the incident must be kept **in the platform's own snapshot format**, so
`replay` and `score` work on it exactly as on the examples. And the person on call should not have to read a pod's
logs to find the diagnosis: it belongs on a dashboard, next to the alerts and the numbers it came from.

## The pieces

| Piece                   | Where                                                        | Job                                                                                         |
| ----------------------- | ------------------------------------------------------------ | ------------------------------------------------------------------------------------------- |
| `snapshot.Write`        | `apps/analyzer/internal/snapshot/write.go`                   | writes an incident as a snapshot folder that `snapshot.Read` reads back (tested round trip) |
| `-record`               | `internal/live/record.go`, `analyzer serve`                  | after each analysis: the snapshot and the live diagnosis, the newest 30 kept                |
| `GET /snapshots[/{id}]` | `internal/live/record.go`                                    | the list; one recording as a `.tar.gz` laid out for the offline tools (token)               |
| `aiops-snapshot.sh`     | `scripts/aiops-snapshot.sh`                                  | list, download one or all, show the last diagnoses: a port-forward and the token, no typing |
| the recordings' volume  | `modules/aiops/analyzer.tf`                                  | an `emptyDir` (1 GiB at most): the one writable place of a read-only container              |
| the AIOps dashboard     | `modules/aiops/dashboards/aiops-overview.json`, `grafana.tf` | the diagnoses, the general alerts firing, the RED series per service                        |

## The picture

```mermaid
flowchart LR
    L["live analysis<br/>(one alert group)"] --> S["snapshot.Write<br/>/var/lib/analyzer/snapshots/&lt;id&gt;/"]
    L --> D["live-diagnosis.json"]
    L --> J["JSON log line<br/>msg=diagnosis"]
    S & D --> G["GET /snapshots/&lt;id&gt;<br/>.tar.gz"]
    G --> X["aiops-snapshot.sh get<br/>recordings/snapshot/&lt;id&gt;<br/>recordings/answers/&lt;id&gt;.json"]
    X --> C["your collection:<br/>+ truth.json<br/>replay, score"]
    J --> K["Loki"] --> B["Grafana: AIOps dashboard<br/>diagnoses, alerts, RED"]
```

## The code

**The snapshot is the format of `formats.md`,** written by the same package that reads it, and a test reads the
examples, writes them, reads them back and compares: what the live analyzer records, `replay` reads. The line files
are gzipped. An alert that names no service is written as the `platform`'s (the format needs one).

**The download is laid out for the offline tools:** `snapshot/<id>/` goes into a collection's `dev` or `holdout`
folder, where you add the `truth.json`; `answers/<id>.json` is the diagnosis the analyzer gave live, so
`analyzer score -answers recordings/answers` scores it as it was, and `replay` with a newer analyzer can be compared
with it. The id in the URL must look like a live incident id (`live-<time>-<hash>`); anything else is refused before
a file is touched.

**The recordings live as long as the pod,** on an `emptyDir`: a restart, a new image or a teardown loses them, on
purpose (no bucket, no extra role, nothing left behind). Download what you want to keep. The newest 30 are kept.

**The files are not redacted.** The model step redacts what it sends to Bedrock; a recording keeps the logs as they
were, so a replay sees the same thing. Look a collection over before you share it.

**The dashboard reads the diagnoses from Loki,** where every pod's logs already go: the analyzer's
`"msg":"diagnosis"` lines, parsed, one per row, and as marks on the time axis of every panel. Under them: the general
alerts firing now, and the error ratio, the p95 latency and the requests per second of every service (the AIOps
recording rules). The data sources are chosen in the dashboard's drop-downs, so it does not depend on their ids.

## Permissions in this part

Nothing new in AWS or Kubernetes. The downloads need the webhook token, which the script reads from the
`analyzer-webhook` Secret with your own kubectl rights (an admin's).

## Check it

Without a cluster:

```bash
cd apps/analyzer
go test ./internal/snapshot/ ./internal/live/      # the round trip; record, keep 2 of 3, download, a bad id refused
ANALYZER_WEBHOOK_TOKEN=a-local-token-of-16+ go run ./cmd/analyzer serve -listen 127.0.0.1:8080 -settle 5s -record /tmp/rec
```

On a live cluster (phase P7), after an alert:

```bash
./scripts/aiops-snapshot.sh list
./scripts/aiops-snapshot.sh get-all                 # into ./recordings (git-ignored)
./scripts/ui.sh grafana                             # Dashboards -> "AIOps: alerts and diagnoses"
```

## When it fails

| Symptom                                     | Cause, fix                                                                                                       |
| ------------------------------------------- | ---------------------------------------------------------------------------------------------------------------- |
| `recorded` missing, a warning `record: ...` | the volume is full (1 GiB) or not mounted: `kubectl -n aiops describe pod -l app.kubernetes.io/name=analyzer`    |
| `list` is empty after a restart             | the recordings lived in the old pod: download them before a restart, a new image or a teardown                   |
| the dashboard's diagnoses panel is empty    | no alert group yet, or the Loki drop-down points elsewhere; Explore: `{namespace="aiops", container="analyzer"}` |
| `replay` refuses a downloaded snapshot      | it was moved without its folder: `<collection>/<set>/<id>/incident.json` is the layout                           |
