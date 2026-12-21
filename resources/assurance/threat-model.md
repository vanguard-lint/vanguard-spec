# Threat model

**What attacks must the design block, which gaps remain open and what residual risk is accepted?**

Access-control rules only govern authorized actors; they do not cover unauthenticated entry points, injection, SSRF, supply-chain trust or denial of service. Use one living threat register for services exposed to untrusted input, external networks, webhooks or sensitive secrets, updating each threat's lifecycle status in place as mitigations land. Fold trivial internal helpers with no trust boundary into the system design.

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

[Owning team] maintains this living register for [security and engineering reviewers].

## Trust boundaries and assets

List the assets to protect (keys, tokens, tenant data, control-plane state), untrusted inputs, network boundaries and third-party dependencies.

## Threat register

Track every known threat in one table using explicit lifecycle states: `OPEN` (unmitigated; blocks release at S0/S1), `MITIGATED` (enforced in code and verified by test), `ACCEPTED` (residual risk approved by a named owner until a stated trigger) or `OUT-OF-SCOPE` (eliminated by boundary with proof).

| ID | Surface / threat | Severity | Status | Control / owner | Verification or revisit trigger |
| --- | --- | --- | --- | --- | --- |
| T-01 | [Unauthenticated or cross-tenant bypass] | S0 | OPEN | [Target module + owner] | [Blocking test or pentest repro] |
| T-02 | [Proxy SSRF or egress escape] | S1 | MITIGATED | [Allowlist + path guard] | [Link to regression test] |
| T-03 | [Residual abuse or DoS vector] | S2 | ACCEPTED | [Approver name] | [Traffic/cost threshold that revokes acceptance] |

## Verification

Link automated security tests, static scanners and secret-detection gates. Update row statuses in place as fixes merge or new threats appear; never create per-audit report files.
```

Update the same document when a new entry point, secret, external dependency, trust boundary or threat status changes. See the [adoption and review workflow](../README.md#adopt-one-guide).
