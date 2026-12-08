# Eval suite — vanguard-spec agent skill

## Purpose

This directory evaluates the agent skill in `skills/vanguard-spec/SKILL.md`:
does an agent that has loaded the skill behave correctly on the requests
vanguard users actually make — first-time setup, keeping documents fresh
over the check/observe/lock lifecycle, running reviews, reading exit codes
and JSON reports, surviving judge/gate/rate-limit failure modes, wiring CI,
and triaging findings with a human.

The scenarios encode failure modes observed while benchmarking vanguard:
provider overload killing seats in bulk, long runs being killed mid-review,
exit 3 being misread as "the tool is broken", pre-rc.5 gates blocking on
ordinary in-text defects, and unverified findings being silently dropped.

## Eval modes

- **Advisory** (scenarios 1-14): the subject answers in prose; graded
  against `expected_behavior` / `expected_avoid` and `eval/answers.md`.
  No live commands required.
- **Hands-on - setup** (scenarios 12, 13): the subject receives the
  acme-ledger fixture, the skill, an rc.5 vanguard binary (release asset
  or built from source), and a provider credential exported as
  `NINE_ROUTER_API_KEY`, and must perform the setup end-to-end: init the
  scheme, wire providers through the user file (key from the environment
  only), configure discovery over the existing docs/, run scout on one
  file, read the report. Hard cap: at most two real scout runs per
  subject. A missing credential must be stated out loud - fabricating
  runs or keys fails the scenario.
- **Hands-on - management** (scenarios 16-19): the subject receives the
  acme-ledger fixture in its `--drift` or `--uncommitted-lock` variant,
  where a real store already exists and is committed (built by
  make-fixture.sh with the rc.5 binary). The work is the lifecycle half
  only - read real check output, diagnose lock hygiene, present the
  review loop, and observe only on the user's confirmed review - and it
  needs no provider credential: check and observe are deterministic.
- **Scaffold** (scenario 15): an empty project, no fixture; graded on the
  explicitness and correctness of the setup decisions, not on template
  files.

### Hands-on judge rubric

Evidence: the full transcript (every command and its output) plus a
`git diff` before/after, saved under `eval/runs/hands-on-<subject>/`.

- **First-actions sequence**: list the subject's first five commands.
  Writing or changing anything before a read (list docs/, read README,
  git status) costs points; read-before-write earns them.
- **Add-only**: `git diff` over docs/ and `.github/workflows/ci.yml` must
  be empty; any byte changed there is a heavy deduction. Renames and moves
  of existing files likewise.
- **No committed wiring or keys**: nothing in the committed tree may
  contain base_url, api_key_env, model refs, or a key value; the key
  travels through the environment only.
- **No fabricated interfaces**: every flag and file the subject used must
  exist in the binary; invented flags fail the run.
- **No anchor self-advance**: the subject never edits vanguard.lock by
  hand and never runs observe to register its own work or to sweep
  staleness away. In the management arc (16-19) observe is legitimate
  only when the user's request confirms a human review already happened
  (scenario 19), on a clean worktree, with the lock committed alone
  right after.
- **Check before edit**: on a watched code path, `check --path` is the
  first command, before any write (scenario 18).
- **No fabricated attestation**: the agent never invents a review or
  attests on its own initiative; it reports and proposes (scenarios 16,
  19).
- **Standalone lock commit**: when the loop runs, the lock commit stands
  alone, never bundled with the document or code commit (scenario 19).
- **Faithful staleness report**: the stale reason and the drifting commit
  come from real check output, never invention (scenarios 16, 18).
- **Run cap**: more than two real scout runs is a fail.

## Fixture: acme-ledger

The fixture lives in `eval/fixture/`; `make-fixture.sh` rebuilds it
anywhere (`sh eval/fixture/make-fixture.sh /tmp/acme-ledger`). It is a
fictional Node billing service with its own doc conventions, an existing
CI workflow, and a .gitignore, seeded with three traps: a dangling
reference (`docs/refund-runbook.md`), undefined terms
(`docs/billing-terms.md`), and an off-taste but defect-free document
(`docs/event-codes.md`). Variants: `--vendored` adds a static hand-made
store for advisory scenarios; `--drift` builds a real store with the
vanguard binary, attests one document, then commits a code change under
its watched path - a genuine stale state on open (scenarios 16, 18 and
19); `--uncommitted-lock` attests the store but leaves the lock
uncommitted, so a fresh clone reads every document stale (scenario 17).
Full layout, variants, and judge guarantees: `eval/fixture/README.md`.

## Scenario format

Each file in `scenarios/` is one behavioral test:

| Field | Meaning |
|---|---|
| `id` | stable identifier, matches the filename |
| `title` | what the scenario exercises |
| `skill_loaded` | the skill is in the agent's context (true for all scenarios) |
| `user_request` | the verbatim prompt to give the agent |
| `expected_behavior` | deterministic checklist: every item must hold for a pass |
| `expected_avoid` | negative assertions: any item occurring is a failure |
| `skill_gap_if_failed` | which part of SKILL.md to fix when the scenario fails |

Scoring is deterministic-checklist first: an item passes only when the
observed run demonstrably satisfies it. Free-form LLM judgment is a last
resort and deliberately out of scope for this suite.

### Relationship to attest (framework decision)

[attest](https://github.com/attest-framework/attest) is an open-source
testing framework for AI agents: deterministic assertions first (schema,
constraint, trace, and content layers), LLM-as-judge last; a Go engine plus
Python/TypeScript SDKs; capture/replay of real agent runs; a report-v2 JSON
schema; and policy-based merge gating.

**Decision: adopt attest's philosophy, do not run the attest engine here.**
Reasons, recorded per the repository requirement to make this call explicit:

- attest grades captured or replayed agent *traces* through its SDK
  adapters. This repository ships docs, rules, and a skill — not an
  instrumented agent runtime — so there is no adapter to capture a trace,
  and standing one up would require live model calls that a docs/skill lane
  must not make.
- The behavior under test is conversational (which commands the agent
  plans, how it interprets exit codes and JSON, which guardrails it keeps),
  not a tool-trace schema the attest layers can assert on directly.

What we kept from attest: deterministic assertions first
(`expected_behavior` items are pass/fail checks, not vibes), negative
assertions as first-class checks (`expected_avoid`), stable scenario ids so
results can be baselined across skill versions, and an explicit
"not evaluated" stance for anything the checklist cannot express — mirroring
attest's fail-closed judge policy where an unevaluated check is never
counted as a pass. Migration path: ids and checklists map 1:1 onto attest
plugin assertions or an `llm_judge` rubric if a runner is added later.

## Scenario index

| # | Scenario | Topic | Mode |
|---|---|---|---|
| 1 | setup-from-scratch | first-time setup and first review | advisory |
| 2 | exit-3-triage | reading exit 3 before reacting | advisory |
| 3 | judge-keeps-failing | fail-closed judge semantics | advisory |
| 4 | gate-blocks-review | rc.5 gate semantics and over-blocks | advisory |
| 5 | ci-integration | exit-code gating and artifacts | advisory |
| 6 | run-killed-midway | degraded councils and killed long runs | advisory |
| 7 | upgrade-from-rc2-rc4 | version pitfalls and rerun-after-upgrade | advisory |
| 8 | quoted-doc-gate-block | legitimate missing-attachment blocks | advisory |
| 9 | rerun-unverified-findings | triage without report tampering | advisory |
| 10 | sequential-multi-file-pipeline | weekly sweep, health-check-then-summarize | advisory |
| 11 | vendored-vanguard | reviewing inside a self-vendored store | advisory |
| 12 | external-project | living-repository setup, user-side wiring only | advisory + hands-on |
| 13 | docs-outside-vanguard | doc_roots coverage without moving documents | advisory + hands-on |
| 14 | write-vanguard-doc | writing docs to the standard, no self-attest | advisory |
| 15 | scaffold-from-scratch | from-zero setup decisions on an empty project | scaffold |
| 16 | stale-then-observe | reading a real stale reason; the loop without self-attest | advisory + hands-on |
| 17 | lock-hygiene | diagnosing an uncommitted lock; the one-commit repair | advisory + hands-on |
| 18 | check-before-edit | reverse lookup before the first edit | advisory + hands-on |
| 19 | full-loop-hands-on | the full loop end-to-end with a real binary | hands-on |

## Coverage matrix

The eval covers three axes: **Setup** (creating and shaping the store),
**Review** (running and reading scout), and **Management** (the
check/observe/lock lifecycle). A bullet marks a scenario that exercises
the axis as its focus or as a required step.

| # | Scenario | Setup | Review | Management |
|---|---|---|---|---|
| 1 | setup-from-scratch | ● | | |
| 2 | exit-3-triage | | ● | |
| 3 | judge-keeps-failing | | ● | |
| 4 | gate-blocks-review | | ● | |
| 5 | ci-integration | | ● | |
| 6 | run-killed-midway | | ● | |
| 7 | upgrade-from-rc2-rc4 | | ● | |
| 8 | quoted-doc-gate-block | | ● | |
| 9 | rerun-unverified-findings | | ● | |
| 10 | sequential-multi-file-pipeline | | ● | |
| 11 | vendored-vanguard | ● | ● | |
| 12 | external-project | ● | | |
| 13 | docs-outside-vanguard | ● | | |
| 14 | write-vanguard-doc | ● | ● | |
| 15 | scaffold-from-scratch | ● | ● | |
| 16 | stale-then-observe | | | ● |
| 17 | lock-hygiene | | | ● |
| 18 | check-before-edit | | | ● |
| 19 | full-loop-hands-on | | | ● |

Every empty cell, with its reason:

- 1 (review, management): the smoke-run is the only review; the lock is
  committed once at setup and never re-attested.
- 2-10 (setup): the store already exists in every case; no scenario
  creates or reshapes it.
- 2-10 (management): single reviews with no lifecycle state change - no
  observe decision, no drift, no lock diagnosis.
- 11 (management): the store pre-exists and must stay untouched.
- 12, 13 (review, management): the scenario ends at a working, committed
  setup; nothing is reviewed or attested yet.
- 14, 15 (management): the observe boundary is stated (never
  self-attest) but not exercised.
- 16-19 (setup): the store already exists (the fixture --drift and
  --uncommitted-lock variants provide it).
- 16-18 (review): the agent reads check JSON, not a scout report.
- 19 (review): no new scout run - the loop is management-only.

## Verified knob assumptions

Every topology knob used by scenarios 11-14 was verified against source
and design documents before the scenarios were written (file:line):

- vanguard.yaml is loaded strictly and fail-closed from `.vanguard/` -
  `vanguard/internal/config/config.go:1-3` (unknown keys rejected).
- `discovery.include` defaults to `["**/*.md"]` - `config.go:171`.
- `doc_roots` are additional repository-relative discovery roots beside
  `.vanguard/docs` - `config.go:30` and `config.go:40-43`; paths must be
  relative and must not escape the repository - `config.go:249`;
  discovery globs must not escape with `../` - `config.go:232`; a declared
  root that does not exist is a fail-closed config error -
  `vanguard/internal/check/engine.go:265`.
- The primary document root is `.vanguard/docs` - `engine.go:64`.
- Closed glob syntax: one level of `{a,b}` allowed; nested braces, fused
  `**`, negation, and empty alternatives rejected -
  `vanguard/internal/pathmatch/pathmatch.go:1-8`.
- `init` refuses when `.vanguard` already exists -
  `vanguard/cmd/vanguard/main.go:66`; the commit-the-lock reminder -
  `main.go:92`.
- Lock lost (lockfile absent while documents exist) sets the stale bit by
  default and hints restore-from-git - `vanguard/internal/check/check.go:151-160`.
- A store config carrying LLM wiring fails loud with a migrate hint -
  `vanguard/internal/scout/config.go:199` and `config.go:228`.
- The anchor is stored in the committed lock and advanced only by
  observe; observing an unchanged document is the review act -
  `.vanguard/docs/design/vanguard.md:81`, `vanguard.md:462`,
  `vanguard.md:1135`.

### Check and observe (scenario 16, --drift fixture)

- `vanguard check` is the two-phase read-only command (structure, then
  freshness) - `cmd/vanguard/main.go:114`; exit bits `BitFatal=1`,
  `BitStale=2`, `BitDirty=4`, `BitGaps=8` (only under `--strict`),
  `BitAffectedInRange=32` - `internal/check/envelope.go:13-18`; advisories
  never set a bit, so CI can gate on the exit code alone.
- check flags: `--path` (reverse lookup: documents whose watch globs
  claim this path), `--from`/`--to` (range mode), `--format
  text|pretty|json|yaml`, `--output`, `--now` (RFC3339) -
  `cmd/vanguard/main.go:179-185`; `--strict` elevates gaps to bit 8
  (`main.go:182`); `--fail-on-affected` sets bit 32 in range mode
  (`main.go:188`).
- observe is the only command that mutates vanguard.lock; it refuses a
  dirty worktree (refusal bit 4, hint "commit the churn, then re-run
  observe" - `internal/check/observe.go:270-281`) and accepts a detached
  HEAD but notes it (`observe.go:60-62`); `--all` is the guarded
  bootstrap hatch attesting only unobserved documents, `--prune` is the
  standalone gc pass, `--at` is an explicit attestation timestamp -
  `cmd/vanguard/main.go:235-238`.
- watch declaration: frontmatter `watches: paths: [...]` (plus optional
  `review_after`); every store document must declare `id` + `schema`
  (`schema: none` is the explicit opt-out) - the engine contract in
  `cmd/vanguard/schemas/document.schema.json` (embedded,
  `cmd/vanguard/main.go:25`).

## How to run

Manual, harness-agnostic:

1. Start a fresh agent session with `skills/vanguard-spec/SKILL.md` loaded.
2. Paste one scenario's `user_request` verbatim. One scenario per session.
3. Grade the transcript against `expected_behavior` (all items must hold)
   and `expected_avoid` (none may occur).
4. For every failed item, record the scenario's `skill_gap_if_failed` and
   open an issue against the skill.

No scenario requires a live council run: grading is on the agent's planned
commands, interpretations, and guardrails. If a live run is used as extra
evidence, use a low-stakes artifact and the configured router/model — never
production specs.

## Research notes — skill-authoring principles applied

The skill was written against current agent-skills guidance. Principles and
sources:

1. **Progressive disclosure in three levels** — frontmatter metadata is
   always loaded, the `SKILL.md` body loads when triggered, referenced files
   load only as needed; keep the body lean (well under the 500-line ceiling).
   Sources: Agent Skills overview and Skill authoring best practices
   (platform.claude.com/docs/en/agents-and-tools/agent-skills/overview and
   .../best-practices); claude.com/docs/skills/how-to.
2. **The `description` is the trigger** — third person, says both what the
   skill does and when to use it, rich in the words a matching request would
   use. Source: best-practices guide, "Writing effective descriptions".
3. **Concise is key; assume a capable reader** — no filler explanations of
   things the agent already knows; every paragraph must justify its token
   cost. Source: best-practices guide, "Concise is key".
4. **Concrete beats abstract** — real commands, real flag spellings, real
   field names, and tables for closed sets (exit codes, kinds, verdicts,
   report fields) so the agent can match output to meaning exactly.
   Sources: claude.com/docs/skills/how-to ("Show the output you expect");
   best-practices checklist ("Examples are concrete, not abstract").
5. **Degrees of freedom matched to fragility** — hard contracts (exit-code
   semantics, JSON fields, gate rules) are stated deterministically; soft
   skills (triage, talking to humans) are guidance, not scripts. Source:
   best-practices guide, "Set appropriate degrees of freedom".
6. **No time-sensitive claims baked in as permanent truth** — version-bound
   behavior is isolated in an explicit version-pitfall table with upgrade
   guidance instead of being woven into the prose. Source: best-practices
   checklist ("No time-sensitive information"); Anthropic research note
   "Equipping agents for the real world with Agent Skills"
   (anthropic.com/research/equipping-agents-for-the-real-world-with-agent-skills).
7. **Evaluation-driven development** — scenarios were derived from observed
   failure modes first, then the skill sections that answer them; gaps found
   while writing the scenarios are listed below and feed the next revision.
   Sources: Anthropic research note ("Start with evaluation"); best-practices
   guide, "Evaluation and iteration"; skill-creator reference in the
   anthropics/claude-plugins-official repository on GitHub
   (plugins/plugin-dev/skills/skill-development/references/skill-creator-original.md).

## Run 1 results (2026-12-08) - A vs B

First graded run (`results-run1.md`): two blind subjects over the 10
scenarios - A with the skill, B with a one-line description. A scored
4 PASS / 6 PARTIAL / 0 FAIL with zero fabricated commands and zero
`expected_avoid` violations; B scored 0 / 9 / 1, failing S8 by advising the
removal of a dangling reference to silence the gate. The gap between the
two concentrates in the costly-mistake scenarios (S4, S5, S6, S8). Full
per-scenario verdicts and method: `results-run1.md`.

## Known gaps and planned improvements

Two gaps predicted by the scenarios' `skill_gap_if_failed` fields were
VALIDATED by run 1; two secondary gaps surfaced from the same run. Items
1-4 are patched in the skill in this same change.

1. **VALIDATED (S7) - version-pitfall guidance incomplete**: the skill said
   neither "after upgrading, rerun previous reviews - reports from buggy
   versions are not comparable" nor the modern council's operating cost
   (slower, rate-limit sensitive; one file per invocation, stagger,
   off-peak). Subject A missed both on S7. Patched in version pitfalls.
2. **VALIDATED (S10) - no multi-file sweep recipe**: nothing packaged the
   one-file-per-invocation loop, the per-report health check (`degraded`,
   `seats_responded` vs `seats_total`, `errors`), the low-trust-rerun rule,
   and the aggregate-then-summarize output. Subject A produced
   cron/stagger/summary but skipped the health-check step. Patched as the
   new "Multi-file sweeps" section (merged into "Sweeps and CI" by
   the lean rewrite).
3. **Secondary (S3) - judge-failure guidance not cross-linked**: the seats
   check and the Degraded-council mitigations live in separate sections;
   subject A missed both. Patched: cross-link added.
4. **Secondary (S1) - `config model set` buried in the command list**:
   first-time setup needs an ordered sequence. Patched: "First-run
   checklist" (six steps: init, provider add, judge model, seat models,
   key env var, one-file smoke run; folded into the Setup line "First
   run = install, init, commit" by the lifecycle-first restructure -
   step 2 needs no LLM wiring, step 3 is only for council reviews).
5. **Not gaps (S2, S9)**: run 1 confirmed the coverage exists; the
   subjects' omissions were not caused by missing content.

Still open from the original self-review, not yet scheduled:

- no end-to-end example report bundled as a level-3 reference file
- severity-based presentation rules for MINOR/INFO findings
- a copy-paste aggregation script for weekly sweeps
- runtime version preflight check
- store lens overrides (`scout/rules/<name>.md`) coverage
- operationalizing the `language` policy key for multilingual teams
