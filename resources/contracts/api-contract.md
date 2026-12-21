# API compatibility

**What can an existing client rely on?**

A schema can validate a response that breaks a retrying caller. Use this for independently upgraded clients. Extend the interface specification directly when it already expresses these semantics.

**Example.** A timed-out create retried with the same key returns the original resource ID.

## Template

```markdown
---
id: api-contract
schema: document
watches:
  paths:
    - "api/openapi.yaml"
    - "tests/compat/**"
---

# API compatibility for [scope]

[Owning team] maintains this contract for [consumers].

## Authority

[Interface file and operation] defines the wire format. Identify supported client versions, authorization scope and the compatibility window.

## Behavior

Give preconditions, ordering, pagination stability, error meaning and retry limits. Define the idempotency key scope, expiry and behavior on a conflicting payload.

## Change gate

Run [old client fixture] against [new provider]. Block on [observable difference]. Remove an operation only after [usage threshold over window] and [consumer migration condition].
```

Update the same document when client support, error semantics or retry behavior changes. See the [adoption and review workflow](../README.md#adopt-one-guide).
