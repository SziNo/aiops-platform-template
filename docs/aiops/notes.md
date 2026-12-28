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

- **Offline first.** The recorded Dishpatch dataset (22 scenarios with known causes) lets the whole pipeline be built
  and scored on a laptop: no cluster, no cost, minutes per try, and a number for every change. Building against a live
  cluster instead would cost hours of EKS per try and give no ground truth.
- **The platform first, a project after it.** This repository is finished, tested live with generic example workloads
  and declared done before any application is put on it. Dishpatch on EKS (`dishpatch-cloud-native`) is a separate
  repository with its own plan, made from this one the way the earlier projects were made from the template.
