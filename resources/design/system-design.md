# System design

**Who owns each boundary and failure?**

A component list leaves ownership ambiguous during partial failure. Use this for multiple trust or deployment boundaries. Fold a single-process flow into the feature contract.

**Example.** If publishing fails after commit, the order service retains the pending event until delivery succeeds.

## Template

```markdown
---
id: system-design
schema: document
watches:
  paths:
    - "deploy/**"
    - "src/routing/**"
---

# System design for [scope]

[Owning team] maintains this contract for [consumers].

## Context

Name the caller, entry point, authoritative writer and downstream consumers. Trace one request through each network and trust boundary.

## Decision

[Constraint] rules out [alternative] because [measured limit]. We accept [cost] until [reconsideration threshold]. Link the deployment definition.

## Failure path

At [failed hop], [component] detects [signal] within [time]. It returns [result], preserves [invariant] and delegates reconciliation to [owner]. Link a failure test.
```

Update the same document when a boundary, constraint or recovery owner moves. See the [adoption and review workflow](../README.md#adopt-one-guide).
