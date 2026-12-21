# Production document guides

Start with a decision someone needs to make. If an existing document answers it, update that document in place. Each guide explains when to use it, gives a concrete failure case and includes a copyable Vanguard document.

## Choose by question

| Decision | Guide |
| --- | --- |
| Which user outcome must survive a rewrite? | [Feature contract](design/feature-contract.md) |
| Who owns each boundary and failure? | [System design](design/system-design.md) |
| Which irreversible architectural constraints are still in force? | [Architecture decisions](design/architecture-decisions.md) |
| What can an existing client rely on? | [API compatibility](contracts/api-contract.md) |
| What happens to delayed or duplicate messages? | [Event delivery](contracts/event-delivery.md) |
| Which environment variables, flags and defaults are safe to change? | [Configuration contract](contracts/configuration-contract.md) |
| Which schema and indexes support each access path? | [Storage model](data/storage-model.md) |
| Can old and new writers coexist safely? | [Online migration](data/online-migration.md) |
| Which data is sensitive, how long may it live and how is deletion proved? | [Data retention](data/data-retention.md) |
| What would disprove equivalence? | [Behavioral parity](assurance/behavior-parity.md) |
| Who can act on which resource? | [Access control](assurance/access-control.md) |
| What attacks must the design block, and what residual risk is accepted? | [Threat model](assurance/threat-model.md) |
| When should reliability change a release decision? | [Service objectives](operations/service-objectives.md) |
| What load, latency, memory and cost bounds must the service hold? | [Capacity and performance budget](operations/capacity-budget.md) |
| Which signals prove the service is healthy, and which alerts page a human? | [Observability contract](operations/observability.md) |
| How can on-call restore service safely? | [Operational runbook](operations/runbook.md) |
| How do we know a restore is safe to serve? | [Data recovery](operations/recovery.md) |
| When can a change expand or roll back? | [Rollout and rollback](operations/rollout.md) |

## Keep one authority

For a checkout service, start with the feature contract. Link the executable API schema for field types. If retries can double-charge a customer, specify retry semantics once in the API contract and reference them from the feature test. Add a storage model only when the team needs to explain how the database enforces uniqueness or meets a query bound.

For a replacement service, start with behavioral parity. A matching response says nothing about the original database layout. Document the replacement's storage choices separately and label any inference about the original.

## Adopt one guide

1. Search the store and repository for the existing owner of the decision. If one exists, merge only the missing rules into it. Split when ownership or review triggers differ.
2. In a repository without a store, run `vanguard init`. For a new document copy only the fenced block into `.vanguard/docs/<id>.md`. Keep a stable unique ID. For example, use `.vanguard/docs/storage-model.md` for `storage-model`.
3. Replace the sample paths with tracked inputs that can invalidate the claims. Resolve every prompt into project facts, executable checks and explicit bounds. Remove irrelevant sections. If the authority lives outside the store, use a short binding card watching that file instead of duplicating its contents.
4. Run `vanguard check --format json`. Confirm discovery and inspect the verdict for the ID. A new, unobserved document still needs human review. A successful structural check cannot prove the claims.
5. Commit the reviewed content and watched changes. After a human verifies the claims against that revision, the reviewer can run `vanguard observe storage-model` for that example. Commit the resulting lock change and run `vanguard check --strict --show-drift`. Investigate any remaining verdicts.

When a watched input changes, inspect the diff and rerun the relevant checks. Correct the same document if necessary before attesting again. Keep execution logs in CI, review discussion in the pull request and work items in the tracker. Use Git history for prior versions. Never create a new document for each run, draft, review or release.

## Design references

- [Google Elephant–Goldfish resources](https://github.com/google/elephant-goldfish-model/tree/main/resources) separate document standards from execution guidance. Here the selection rule travels with each template.
- [Kubernetes enhancement template](https://github.com/kubernetes/enhancements/blob/master/keps/NNNN-kep-template/README.md) connects scope and tests to production readiness. The feature and rollout guides separate those decisions when they have different owners.
- [GitLab migration guidance](https://docs.gitlab.com/development/database/avoiding_downtime_in_migrations/) illustrates why column removal needs compatibility across releases.
- [Google SRE Workbook](https://sre.google/workbook/implementing-slos/) connects user-facing indicators to budget decisions in the service objectives guide.
- [PostgreSQL continuous archiving](https://www.postgresql.org/docs/current/continuous-archiving.html) illustrates the dependencies between backups and replay that the recovery guide asks teams to verify.
- [OWASP Threat Modeling Process](https://owasp.org/www-community/Threat_Modeling_Process) informs the separation between trust-boundary threat models and role-level access-control rules.
- [Prometheus instrumentation best practices](https://prometheus.io/docs/practices/naming/) motivate pinning metric names and label cardinality bounds in an observability contract.
