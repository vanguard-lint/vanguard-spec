# Capacity and performance budget

**What load, latency, memory and cost bounds must the service hold before scaling or shedding?**

Service objectives measure user-facing availability, not the resource envelope that keeps the process from crashing or spiking bills under burst traffic. Use this when latency, memory footprint, image size, connection pools or rate limits constrain architecture or deployment. Fold simple CRUD endpoints without tight budgets into service objectives.

**Example.** A new dependency triples container memory usage and triggers OOM kills during normal peak traffic before any error-budget alert fires.

## Template

```markdown
---
id: capacity-budget
schema: document
watches:
  paths:
    - "Cargo.toml"
    - "deploy/**"
    - "benches/**"
---

# Capacity and performance budget for [service]

[Owning team] maintains this contract for [service owners and SRE].

## Resource envelope

State hard ceilings for steady-state and burst load: throughput, p95/p99 latency, resident memory, CPU, disk headroom, binary or image footprint and external API cost per unit of work.

## Backpressure and load shedding

Specify queue bounds, connection-pool caps, rate limits and the exact shedding behavior (status code, retry-after header, priority class) when a ceiling is reached.

## Verification

Link the repeatable benchmark or load test, hardware profile and CI footprint gate that fail when a change breaches the budget.
```

Update the same document when traffic assumptions, hardware sizing, shedding thresholds or heavy dependencies change. See the [adoption and review workflow](../README.md#adopt-one-guide).
