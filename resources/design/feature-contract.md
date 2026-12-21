# Feature contract

**Which user outcome must survive a rewrite?**

Two implementations can agree on the happy path and disagree on cancellation. Use this when scope or acceptance crosses components. Keep a single local rule beside its existing test if that already answers the question.

**Example.** Cancel after dispatch must leave exactly one shipment and return the documented refusal.

## Template

```markdown
---
id: feature-contract
schema: document
watches:
  paths:
    - "src/orders/**"
    - "tests/checkout/**"
---

# Feature contract for [scope]

[Owning team] maintains this contract for [consumers].

## Outcome and limits

[Actor] starts with [state] and needs [observable result] within [bound]. Exclude [adjacent behavior] because [scope boundary].

## Transitions

For each success, rejection and retry, give the initial state, input, response, durable effect and forbidden effect. Link the acceptance test for each transition.

## Acceptance

[Probe] measures [user outcome] against [baseline and target]. Reject the change if [counterexample] occurs, even when the aggregate target passes.
```

Update the same document when a user promise or a reachable state changes. See the [adoption and review workflow](../README.md#adopt-one-guide).
