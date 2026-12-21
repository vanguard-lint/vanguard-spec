# Access control

**Who can act on which resource?**

A valid identity does not establish tenant ownership. Use this for distinct roles, sensitive operations or trust boundaries. Keep a fully expressed policy in its policy engine and link its tests.

**Example.** A revoked member cannot fetch a known object by ID or receive it in an export.

## Template

```markdown
---
id: access-control
schema: document
watches:
  paths:
    - "policies/**"
    - "tests/authorization/**"
---

# Access control for [scope]

[Owning team] maintains this contract for [consumers].

## Authority

Identify the protected resource, trusted identity source, tenant binding and enforcement point. Link the policy and name the owner allowed to change it.

## Decision rules

For each actor, action and resource scope define the required conditions, denial behavior and forbidden side effects. Specify behavior on missing attributes, unavailable policy and revoked grants.

## Verification

Pair each allowed operation with a denied cross-scope case. Link tests for list, direct lookup and background access. Define the maximum revocation delay and how to measure it.
```

Update the same document when roles, tenancy, trust sources or enforcement points change. See the [adoption and review workflow](../README.md#adopt-one-guide).
