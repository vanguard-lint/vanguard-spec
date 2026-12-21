# Architecture decisions

**Which irreversible architectural constraints are still in force, and what would overturn them?**

A system design shows the current topology but forgets why rejected options were ruled out, causing later teams to reintroduce broken trade-offs. Use one living decision ledger for choices that are costly to reverse across multiple modules or releases. Fold a local implementation trade-off into the feature contract or system design.

**Example.** A service switches from embedded local state to a shared remote cache without noticing an earlier decision that required offline-first startup during control-plane outages.

## Template

```markdown
---
id: architecture-decisions
schema: document
watches:
  paths:
    - "Cargo.toml"
    - "src/main.*"
    - "deploy/**"
---

# Architecture decisions for [scope]

[Owning team] maintains this living ledger for [consumers].

## Active decisions

For each decision record a stable ID, the enforced constraint, the rejected alternatives and the measured evidence that ruled them out. Link the code or deployment config that implements the decision.

## Invariants

State the non-negotiable properties code changes must preserve. Name the automated test, linter or runtime check that fails if an invariant breaks.

## Reconsideration triggers

Define the concrete load, cost, latency or dependency threshold that justifies revisiting a decision. When a decision is superseded, mark its status in place and link the replacement entry instead of creating draft files.
```

Update the same document when an active constraint changes, a trigger fires or an entry is superseded. See the [adoption and review workflow](../README.md#adopt-one-guide).
