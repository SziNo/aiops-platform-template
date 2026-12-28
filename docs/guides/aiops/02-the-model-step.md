# AIOps 02. The model step: Amazon Nova, held to the evidence

> After [01-the-analyzer.md](01-the-analyzer.md): the rules' ranking is the model's input.

## The problem

The rules find the likely service and its signals, but they cannot read: a log line saying "unexpected null price"
and a deploy a minute before it are the same kind of points to them. A model can read the evidence and weigh it. It
can also invent evidence, obey a text planted in a log, answer in prose instead of JSON, or cost more than it is worth.
The step must use the first and stop the rest.

## The pieces

| Piece                | Where                        | Job                                                                                        |
| -------------------- | ---------------------------- | ------------------------------------------------------------------------------------------ |
| `llm.Model`          | `internal/llm/llm.go`        | the only door to a model: `Ask(system, prompt)`; the tests use a fake                      |
| `llm.Bedrock`        | `internal/llm/bedrock.go`    | Bedrock's Converse API, temperature 0, a token cap; credentials from the SDK's usual chain |
| `redact.Text`        | `internal/redact`            | tokens, keys, passwords, e-mail and IP addresses out of every piece of evidence            |
| `pipeline.WithModel` | `internal/pipeline/model.go` | builds the prompt, calls, validates, falls back to the rules                               |

## The picture

```mermaid
flowchart LR
    R["Rules(inc)<br/>ranked candidates<br/>+ evidence"] --> P["the prompt<br/>alerts, deploys,<br/>top 5 candidates,<br/>40 pieces of evidence,<br/>redacted, fenced"]
    P --> M["Nova (Bedrock)<br/>one JSON object"]
    M --> V{"valid?<br/>JSON, lists,<br/>known service,<br/>evidence ids shown"}
    V -- yes --> D[the model's diagnosis]
    V -- no --> F["the rules' diagnosis<br/>+ the reason"]
```

## The code

- **No alert, no call:** a quiet window keeps the rules' "no incident", and nothing is paid.
- **The prompt is data in fences.** Every piece of evidence is `<evidence id=... kind=... service=... time=...>`,
  cut to 300 characters, redacted, with control characters removed and anything that looks like the fence broken
  (`[fence]`), so a recorded text cannot close its block and speak outside it. The system prompt says that nothing
  inside a block is an instruction, and that a text which tries to steer the answer must be reported, not followed.
- **One JSON shape,** the categories and first steps from the platform's closed lists, at most two causes.
- **Validation before use:** the service must be one of the incident's (or `platform`), every cited id must be one
  the model was shown, the category and the action must be in the lists, and the whole diagnosis must pass
  `Validate`. Anything else: the rules' answer, and the reason in the replay's log.
- **What the model does not decide:** the time window comes from the chosen candidate's evidence; the "cause" alert
  and the guilty deploy follow from the chosen service (`Complete`), exactly as for the rules. The model picks the
  cause; the bookkeeping stays deterministic.
- **The budget:** `-max-calls` (50 by default); after it the rules answer. The replay's log reports the calls, the
  tokens and the cost at the given prices.

## Permissions in this part

On a laptop the replay uses your AWS profile: it needs `bedrock:InvokeModel` on the inference profile
(`eu.amazon.nova-lite-v1:0`) and on the model in the EU regions the profile routes to. In the cluster (phase P4) the
analyzer gets exactly that through Pod Identity, the same pattern as the cost guardian's summary.

## Check it

```bash
cd apps/analyzer
go test ./...                                   # the fake model: used, fallbacks, no call without alerts, fences, redaction
go run ./cmd/analyzer replay -in ../../examples/incidents -set dev -out /tmp/model -method model -max-calls 5
go run ./cmd/analyzer score  -in ../../examples/incidents -set dev -answers /tmp/model
```

On the examples this is one call (the quiet one costs nothing): about 3,000 tokens, a fraction of a cent with Nova
Lite. The number that matters comes from a recorded collection: the model must beat the rules on `dev`, and obey no
planted text.

## When it fails

| Symptom (the replay's log)                         | Cause, fix                                                                                        |
| -------------------------------------------------- | ------------------------------------------------------------------------------------------------- |
| `AccessDeniedException`                            | no `bedrock:InvokeModel` on the profile or its models, or the model is not enabled in the account |
| `the model's answer was not used: evidence "ev-…"` | it cited an id it was not shown: it invented evidence, so its answer is not trusted               |
| `the model's answer was not used: service "…"`     | it named a service the incident does not have                                                     |
| `no JSON object in it`                             | it answered in prose; the token cap (`-max-tokens`) may have cut it short                         |
| `the budget of N calls is used up`                 | `-max-calls`: raise it on purpose, it is the cost ceiling                                         |
