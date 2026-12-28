# The AIOps platform: notes

Every step, its decisions with the alternatives, and the fixes, in the order they happened. The platform underneath
has its own notes: [docs/notes.md](../notes.md) (the template's, kept unchanged here).

## Phase 0: the repository

**What was done**

- The repository is a **clone** of [eks-platform-template](https://github.com/SziNo/eks-platform-template) with its
  whole history, not a copy made with GitHub's "Use this template" button.
- Two remotes: `origin` (this repository) and `upstream` (the template, fetch only).
- The README is this project's; the template's guides and notes stay as they are, under `docs/`.
- This project's own documents live in `docs/aiops/`: the design, these notes, the check questions.
- The analyzer's frame: `apps/analyzer` (Go 1.27, standard library only so far), its CI (`analyzer-ci.yml`: vet and
  the tests with the race detector, golangci-lint, govulncheck).

```bash
gh repo create SziNo/aiops-platform-template --public --description "..."
git clone https://github.com/SziNo/eks-platform-template.git aiops-platform-template
cd aiops-platform-template
git remote rename origin upstream
git remote set-url --push upstream DISABLED   # nothing can be pushed to the template from here by mistake
git remote add origin https://github.com/SziNo/aiops-platform-template.git
git push -u origin main
```

**Why: the decisions**

| Decision                     | Chosen                               | Instead of                                                                                                                           |
| ---------------------------- | ------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------ |
| How the repository was made  | a clone, the template as `upstream`  | "Use this template": a repository with no shared history; the first `git merge upstream/main` refuses ("unrelated histories")        |
| Where this project's docs go | new files in `docs/aiops/`           | editing the template's `docs/notes.md`: every template update would conflict in it                                                   |
| The README                   | this project's own                   | the template's: it describes another repository; the one file that conflicts on an update, accepted                                  |
| The analyzer's CI            | its own workflow, no `paths:` filter | inside `terraform-pr.yml` (a template file: conflicts); a `paths:` filter (a required check that never starts blocks a pull request) |

**The upstream rule.** Nothing moves by itself. A change for every project on the platform (a Karpenter fix, a script)
goes into the template first, by a pull request there; then here:

```bash
git fetch upstream
git switch -c sync-template
git merge upstream/main
git push -u origin sync-template && gh pr create --fill
```

A change only for AIOps stays here, in new files wherever possible, so that the merge rarely conflicts. Nothing goes
from here to the template.

**Open**

- The analyzer's checks are not required by the ruleset yet: `github-setup.sh` (a template file) lists the required
  checks; they are added when the repository's settings are made (before the first live build).

## Phase 1: the design

[design.md](design.md): what the analyzer does, the three filters before the model, the data model, the model step and
its safety, how it is measured, what the platform gets, the app contract, the decisions, the phases.

**The two decisions that shape the rest**

- **Offline first.** Snapshots of incidents with known causes let the whole pipeline be built and scored on a laptop:
  no cluster, no cost, minutes per try, and a number for every change. Building against a live cluster instead would
  cost hours of EKS per try and give no ground truth.
- **The platform first, a project after it.** This repository is finished, tested live with generic example workloads
  and declared done before any application is put on it. A project on it is a separate repository with its own plan,
  made from this one the way the earlier projects were made from the template.

## Phase 2a: the formats, and no application built in

**What was done**

- [formats.md](formats.md): the platform's own three formats (snapshot, truth, diagnosis), the folder layout of a
  collection, where a project keeps its files, the closed lists, and the score.
- [examples/incidents](../../examples/incidents): two hand-written snapshots of a made-up shop (`web`, `cart`,
  `payments`) with their truth: a bad release found by a deploy, an error, a failed probe and a rollback; and a quiet
  window with no incident.
- `apps/analyzer/internal/model`: the analyzer's data shapes; `internal/snapshot`: the reader (the optional files may
  be missing, the line files plain or gzipped, `truth.json` never opened), with tests on the examples.

**Why: the decisions**

| Decision                           | Chosen                                                                                                    | Instead of                                                                                               |
| ---------------------------------- | --------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------- |
| Whose formats                      | **the platform's own**, versioned; a project writes them                                                  | reading one application's recorded dataset as it is: the platform would be built around that application |
| Whose scorer                       | the platform's, in Go, with the score described in formats.md                                             | an application's scorer: the analyzer's quality would be judged by rules the platform does not own       |
| Where the test incidents come from | hand-written examples here; collections that projects export; later, live incidents saved by the analyzer | only one project's recordings                                                                            |
| A Kubernetes event                 | a fifth kind of change (`event`, `service: platform` below the services)                                  | a separate file: one more format for the same question, "what happened just before?"                     |
| The service names                  | free text, from the data                                                                                  | a closed list: it would name one application's services                                                  |
| The categories and first steps     | closed lists, general ones (`bad_release`, `resource_contention`, `rollback`, `scale_out`...)             | free text: a program cannot score it                                                                     |

The first draft of this phase read one project's dataset directly. It was thrown away before it was committed: the
platform must not know any application. A project that wants its recordings scored exports them in these formats; the
README says how.

## Phase 2b: the scorer, the rules, replay

**What was done**

- `internal/diagnosis` (the answer's format and its validation), `internal/truth`, `internal/score` (the platform's
  scorer, by the rules of formats.md), `internal/pipeline` (`Naive`, the yardstick, and `Rules`, steps 1-3 with no
  model), `internal/run` and the two commands, `analyzer replay` and `analyzer score`.
- [docs/guides/aiops/01-the-analyzer.md](../guides/aiops/01-the-analyzer.md): the first AIOps guide, beside the
  platform's guides (they stay as they are; the AIOps ones get their own folder, and an existing guide gets a few lines
  where AIOps touches it).
- On the hand-written examples: rules 100, naive 71.5.

**Why: the decisions**

| Decision                     | Chosen                                                                                 | Instead of                                                                                            |
| ---------------------------- | -------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------- |
| The first method             | rules, with points per signal                                                          | the model first: no number to beat, and no way to tell whether the model adds anything                |
| Where the cause is           | the deepest failing span, the most own time in slow traces, downstream of the alerting | the first alert's service (the naive method): the first alert is usually a symptom                    |
| The evidence                 | every signal used gets an id, and the cause cites them                                 | an explanation in prose only: a person could not check it, and the model step could not be held to it |
| The scorer's report          | `dev` incident by incident, `holdout` only as an average                               | every result: seeing holdout's single results is the first step of tuning on them                     |
| An invalid or missing answer | 0 points, and counted                                                                  | skipped: an analyzer that fails on hard incidents would look better than one that tries               |
| The verdict's penalty        | -50 times the verdict's confidence                                                     | a flat -50: "I am not sure there is an incident" should cost less than a confident mistake            |

**What this does not prove yet.** The points of the rules were written before any recorded collection was scored, and
the examples were written by hand: 100 on them shows that every signal is read and the scorer works end to end. The
real measure is a recorded collection with many incidents; a project exports one in the platform's formats, and the
rules are tuned on its `dev` set.

## The usage guide, and the smaller app contract

**What was done**

- [how-to-use.md](how-to-use.md): the user's guide, linked from the README. It separates the two uses: having an app's
  incidents analyzed (required: almost nothing) and measuring how well it is analyzed (optional, a quality check).
- The app contract shrank to one required line (deployed as a folder under `k8s/apps/<app>/`); JSON logs, the
  OpenTelemetry SDK, own alerts, runbooks and metrics became optional extras.
- The design's P4 got the zero-code telemetry, and three new open questions: the zero-code tracer, general alert
  thresholds, and where recorded test incidents come from.

**Why**

| Decision                 | Chosen                                                                        | Instead of                                                                                               |
| ------------------------ | ----------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------- |
| What an app must do      | be deployed the platform's way; everything else optional                      | five required things (SDK, JSON logs, metrics, rules, runbooks): every team pays before it gets anything |
| Traces without code      | zero-code instrumentation (the OpenTelemetry Operator or Beyla, P4)           | the SDK required: the deepest traces, but a code change in every service of every app                    |
| Alerts without app rules | general rules on Tempo's span metrics, per service                            | only the app's own rules: an app without rules would never be analyzed                                   |
| The usage guide          | its own file, `docs/aiops/how-to-use.md`, summarized and linked in the README | all in the README: the README is the front page; the guide is long and grows with every phase            |
| Test incidents           | recorded collections from more than one source, tuned on `dev` only           | one collection: the analyzer would quietly fit one application                                           |

## Phase 3: the model step

**What was done**

- `internal/llm`: the `Model` interface and the Bedrock client (Converse, temperature 0, a token cap). The first
  outside dependency of the analyzer: the AWS SDK for Go (`config`, `bedrockruntime`).
- `internal/redact`: tokens, keys, passwords, e-mail and IP addresses removed before anything reaches the model.
- `pipeline.WithModel`: the prompt (alerts, deploys, the rules' top 5 candidates, at most 40 pieces of evidence, each
  fenced, redacted and cut), the validation, and the fallback to the rules with the reason. `Rules` now also returns
  its ranked candidates; `Complete` does the deterministic part for both methods.
- `analyzer replay -method model` (`-model-id`, `-region`, `-max-calls`, `-max-tokens`, `-price-in`, `-price-out`),
  with a cost report.
- [docs/guides/aiops/02-the-model-step.md](../guides/aiops/02-the-model-step.md).

**Why: the decisions**

| Decision                      | Chosen                                                                     | Instead of                                                                                                      |
| ----------------------------- | -------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------- |
| What the model sees           | the rules' top candidates and their evidence, not the whole snapshot       | everything: thousands of log lines, a large bill, and the loudest symptom wins                                  |
| What the model decides        | the cause (service, kind, first step, confidence, evidence)                | the whole diagnosis: the alert roles and the guilty deploy follow from the cause; rules do that without error   |
| A planted text in the logs    | fenced evidence, fences broken inside it, and a system prompt that says so | trusting the model: the platform's own example in the design shows why                                          |
| An answer citing an unseen id | rejected, the rules answer                                                 | accepted: a model that invents evidence would be believed                                                       |
| A failed call                 | the rules answer, the reason logged                                        | no answer: 0 points and nothing for the person on call                                                          |
| The client                    | the AWS SDK for Go                                                         | a hand-written SigV4 signer: less code to carry, but the credential chain (profiles, Pod Identity) is the SDK's |
| Temperature                   | 0                                                                          | the default: the same snapshot would get different answers, and a score would not be repeatable                 |

**Not done yet:** a run on a recorded collection (the rules against the model on `dev`, and the planted texts).
The model was called only through the fake in the tests until the first live replay.
