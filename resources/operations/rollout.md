# Rollout and rollback

**When can a change expand or roll back?**

A healthy canary may serve too little traffic to expose failure. Use this for staged exposure and version skew. Keep a standard atomic deployment in its existing pipeline.

**Example.** A five-minute canary with zero qualifying requests stays at its current exposure.

## Template

```markdown
---
id: rollout
schema: document
watches:
  paths:
    - "deploy/rollout/**"
    - "tests/upgrade/**"
---

# Rollout and rollback for [scope]

[Owning team] maintains this contract for [consumers].

## Preconditions

Link the deployment controller, compatibility tests and data migration rules. Name supported mixed versions, default flag state and the operator with stop authority.

## Exposure

For each cohort define selection, minimum sample, observation interval, control group and maximum regression. Hold on missing signals. Abort on [absolute safety violation].

## Reversal

Give the disable action, last compatible artifact, state compatibility check and recovery probe. After [irreversible step], use [forward repair] under [owner] instead of downgrading.
```

Update the same document when cohorts, safety signals or downgrade compatibility changes. See the [adoption and review workflow](../README.md#adopt-one-guide).
