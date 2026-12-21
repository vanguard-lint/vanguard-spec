# Data retention

**Which data is sensitive, how long may it live and how is deletion proved?**

A storage model describes how data is written and queried, not when it must disappear across databases, search indexes, exports and backups. Use this when the service stores personal data, credentials, audit records or regulated payloads. Fold ephemeral in-memory caches into the storage model.

**Example.** Deleting a customer row removes it from the primary database while their personal details remain indefinitely in search indexes, analytics buckets and unrotated backups.

## Template

```markdown
---
id: data-retention
schema: document
watches:
  paths:
    - "db/**"
    - "src/retention/**"
    - "deploy/cron/**"
---

# Data retention for [scope]

[Owning team] maintains this contract for [security, legal and platform owners].

## Classification

List each stored dataset, its sensitivity class (public, internal, personal, secret), authoritative store and downstream copies (indexes, caches, logs, exports, backups).

## Lifecycle and erasure

For each dataset state the retention window, archival or anonymization rule, deletion mechanism (hard delete, tombstone, cryptographic erasure) and maximum propagation delay across secondary stores and backups.

## Verification

Link the scheduled purge job, its monitoring alert and an automated test proving a deleted or expired record cannot be read from primary or derived stores after the deadline.
```

Update the same document when a new sensitive field, downstream copy, retention window or purge job changes. See the [adoption and review workflow](../README.md#adopt-one-guide).
