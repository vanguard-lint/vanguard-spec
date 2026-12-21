# Observability contract

**Which signals prove the service is healthy, and which alerts page a human?**

Dashboards and alerts break silently when someone renames a metric, adds an unbounded label or logs sensitive payloads. Use this for any production service with automated alerting, SLIs or shared dashboards. Fold a single local debug flag into the configuration contract.

**Example.** Adding a raw request ID as a metric label explodes time-series cardinality, drops scrapes and blinds paging alerts during an incident.

## Template

```markdown
---
id: observability
schema: document
watches:
  paths:
    - "src/metrics/**"
    - "src/telemetry/**"
    - "deploy/alerts/**"
---

# Observability contract for [service]

[Owning team] maintains this contract for [on-call engineers and platform owners].

## Metrics and cardinality

List stable metric names, types, units and allowed label sets. State maximum cardinality bounds and forbid unbounded labels (user IDs, raw paths, request IDs).

## Logs and traces

Define required structured log fields (correlation ID, error code, latency), sampling rules and redaction rules forbidding secrets, tokens or raw personal payloads.

## Alerts and verification

Map every paging alert to its symptom, threshold, severity and target runbook section. Link tests that assert metric names, redaction behavior and alert rule syntax.
```

Update the same document when a metric name, label set, redaction rule or paging alert changes. See the [adoption and review workflow](../README.md#adopt-one-guide).
