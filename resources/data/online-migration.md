# Online migration

**Can old and new writers coexist safely?**

A successful migration can leave the previous binary unable to read new rows. Use this for mixed versions or long backfills. Keep atomic, offline changes in the migration itself.

**Example.** An old writer updating a row behind the backfill cursor must still produce the correct new value.

## Template

```markdown
---
id: online-migration
schema: document
watches:
  paths:
    - "db/migrations/**"
    - "src/backfill/**"
---

# Online migration for [scope]

[Owning team] maintains this contract for [consumers].

## Compatibility

Link the migration and name the source of truth. For each supported reader and writer pair state which representation it reads and writes during expansion, backfill and cutover.

## Convergence

Define the cursor, restart behavior, concurrent write reconciliation, batch limit and pause threshold. Compare [population] using [invariant query] before switching reads.

## Removal gate

Require [old writer count over interval] and [mismatch limit]. Identify the last reversible step, fallback read path and recovery procedure after destructive changes.
```

Update the same document when the supported version overlap or irreversible boundary changes. See the [adoption and review workflow](../README.md#adopt-one-guide).
