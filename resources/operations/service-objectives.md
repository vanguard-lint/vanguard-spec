# Service objectives

**When should reliability change a release decision?**

Host health can stay green while users experience failures. Use this when a team owns a measurable service promise. Keep local performance assertions in tests.

**Example.** At 99.9% over 100,000 eligible requests, 100 failures exhaust the budget. Missing telemetry cannot establish success.

## Template

```markdown
---
id: service-objectives
schema: document
watches:
  paths:
    - "monitoring/rules/**"
    - "src/metrics/**"
---

# Service objectives for [scope]

[Owning team] maintains this contract for [consumers].

## Indicator

For [user journey], define eligible events, good events, exclusions and measurement point. Link the query. Explain treatment of retries, low traffic and absent telemetry.

## Objective

Over [rolling window], require [target fraction] good events. The failure budget equals eligible events multiplied by one minus the target fraction. State why users tolerate that bound.

## Action

When [budget consumption over interval] exceeds [threshold], [role] pauses [change] and follows [runbook]. Resume only after [measurable condition].
```

Update the same document when the journey, denominator, target or escalation policy changes. See the [adoption and review workflow](../README.md#adopt-one-guide).
