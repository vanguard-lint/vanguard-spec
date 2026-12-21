# Operational runbook

**How can on-call restore service safely?**

An alert without a bounded action forces improvisation. Use this for repeatable interventions. Keep one-off timelines and troubleshooting transcripts in the incident system.

**Example.** A shrinking queue with rising failed deliveries requires escalation before adding more consumers.

## Template

```markdown
---
id: runbook
schema: document
watches:
  paths:
    - "monitoring/alerts/**"
    - "ops/remediation/**"
---

# Operational runbook for [scope]

[Owning team] maintains this contract for [consumers].

## Entry conditions

Link [alert] and [impact query]. Confirm [environment, tenant and affected scope]. Require [permission]. If [conflicting signal], stop and page [role].

## Decision and action

Run [read-only check]. For [specific result], apply [bounded action] to [one target]. Wait [interval]. Stop at [limit] and undo with [rollback step] if [harm signal].

## Exit

Confirm [user probe] and [backlog or state invariant] for [window]. If either fails, escalate to [owner] with [safe diagnostic fields]. Link the rehearsal procedure.
```

Update the same document when an alert, permission, command or safe limit changes. See the [adoption and review workflow](../README.md#adopt-one-guide).
