# Threat model

**What attacks must the design block, and what residual risk is accepted?**

Access-control rules only govern authorized actors; they do not cover unauthenticated entry points, injection, SSRF, supply-chain trust or denial of service. Use this for services exposed to untrusted input, external networks, webhooks or sensitive secrets. Fold trivial internal helpers with no trust boundary into the system design.

**Example.** A webhook proxy validates the bearer token but forwards caller-supplied URLs to cloud metadata endpoints without egress filtering.

## Template

```markdown
---
id: threat-model
schema: document
watches:
  paths:
    - "src/**"
    - "deploy/**"
    - ".github/workflows/**"
---

# Threat model for [service]

[Owning team] maintains this contract for [security and engineering reviewers].

## Trust boundaries and assets

List the assets to protect (keys, tokens, tenant data, control-plane state), untrusted inputs, network boundaries and third-party dependencies.

## Mitigations

For each threat class (authn/authz bypass, injection, SSRF, secret exposure, resource exhaustion, supply chain) name the concrete control, enforcement location and failure mode.

## Accepted risk and verification

List any residual risk explicitly accepted, its named approver and the condition that revokes acceptance. Link security regression tests, static scanners and secret-detection gates.
```

Update the same document when a new entry point, secret, external dependency or trust boundary is introduced. See the [adoption and review workflow](../README.md#adopt-one-guide).
