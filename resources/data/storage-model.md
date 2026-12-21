# Storage model

**Which schema and indexes support each access path?**

Matching API output can hide a missing uniqueness constraint or a full scan. Use this for durable state with nontrivial integrity or cost requirements. Keep simple field descriptions in the schema.

**Example.** For the latest 20 orders per tenant, test tied timestamps and bound rows examined on the largest tenant.

## Template

```markdown
---
id: storage-model
schema: document
watches:
  paths:
    - "db/schema/**"
    - "src/repository/**"
---

# Storage model for [scope]

[Owning team] maintains this contract for [consumers].

## Authority and identity

Link the executable schema. For each entity identify its stable key, tenant boundary, relationship cardinality, null semantics and deletion behavior. Mark unverified assumptions explicitly.

## Integrity

For [invariant], identify the enforcing constraint or transaction, isolation level, competing writes and expected loser outcome. Link a concurrency test.

## Access paths

For each critical query give filters, sort, expected cardinality, index column order and cost ceiling. Link a reproducible plan check at representative scale. Explain any accepted scan and index write cost.
```

Update the same document when keys, query shapes, cardinality assumptions or isolation change. See the [adoption and review workflow](../README.md#adopt-one-guide).
