# Behavioral parity

**What would disprove equivalence?**

Matching responses can conceal missing writes. Use this when replacing a system against an authorized reference. Use feature acceptance tests alone when there is no reference.

**Example.** A matching HTTP response with a missing post-restart record fails parity. A black-box match cannot establish index equivalence.

## Template

```markdown
---
id: behavior-parity
schema: document
watches:
  paths:
    - "tests/parity/**"
    - "fixtures/reference/**"
---

# Behavioral parity for [scope]

[Owning team] maintains this contract for [consumers].

## Reference boundary

Pin the reference digest, configuration, clock, initial state and permitted observations. Distinguish observed behavior from inferred internals. Record which claims cannot be verified.

## Coverage

Map each requirement to stable fixture IDs for normal, boundary, invalid, retry and concurrent inputs. Justify exclusions. Define independent expected case IDs and checkpoint IDs before execution.

## Comparison gate

Compare response, durable state, emitted events and forbidden effects at each checkpoint. Name each volatile field and explain its normalization. Fail on missing, skipped, duplicate or unexpected IDs, unavailable evidence or unapproved differences. Link the comparator and CI job.
```

Update the same document when the reference, normalization rules or coverage boundary changes. See the [adoption and review workflow](../README.md#adopt-one-guide).
