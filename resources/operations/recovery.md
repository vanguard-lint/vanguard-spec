# Data recovery

**How do we know a restore is safe to serve?**

A completed backup gives no proof of usable recovery. Use this when state loss affects users. Link a shared platform procedure if it fully covers the service.

**Example.** A restored orders table with missing ledger entries blocks cutover even if the database accepts queries.

## Template

```markdown
---
id: recovery
schema: document
watches:
  paths:
    - "ops/backup/**"
    - "ops/restore/**"
---

# Data recovery for [scope]

[Owning team] maintains this contract for [consumers].

## Recovery boundary

Define the failure scenario, maximum data loss and maximum recovery time. Inventory required snapshots, replay segments, configuration and key access by reference. Name the recovery authority.

## Isolation and replay

Fence writes and external effects. Select [consistent restore point] and verify [archive continuity]. Restore into [isolated target]. On a gap, halt and escalate to [role].

## Return to service

Check [business invariant], [replay position] and [smoke query]. Measure loss and elapsed time against both objectives. Define cutover authority, fallback and drill cadence. Link the automated restore test.
```

Update the same document when backup topology, retention, replay dependencies or objectives change. See the [adoption and review workflow](../README.md#adopt-one-guide).
