# Eval Run 1 — results (2026-12-08)

First graded run of the scenario suite in `eval/scenarios/` against
`skills/vanguard-spec/SKILL.md`.

## Method

Two blind subjects answered the same 10 scenario questions:

- **A** — agent with `skills/vanguard-spec/SKILL.md` as its only source.
- **B** — agent with a one-line description only (no skill).

The judge graded both transcripts against the deterministic checklists
(`expected_behavior` / `expected_avoid`) in `eval/scenarios/*.json` plus the
canonical answers in `eval/answers.md`, and cross-checked every command and
flag subject A used against the real SKILL.md. All source documents were
fetched from the default branch at judging time. No live council runs:
grading is on planned commands, interpretations, and guardrails, per the
run instructions in this README.

## Scores

| Subject | PASS | PARTIAL | FAIL |
|---|---|---|---|
| **A (with skill)** | **4** (S4, S5, S6, S8) | 6 (S1, S2, S3, S7, S9, S10) | **0** |
| **B (no skill)** | 0 | 9 | **1** (S8 - suggested deleting the sentence: harmful) |

A used zero fabricated commands or flags (every claim traced to the skill)
and zero `expected_avoid` violations across all 10 scenarios. A's edge
concentrates exactly where mistakes are costliest in practice: gate
semantics (S4), the CI exit 3/4 contract (S5), killed/degraded handling
(S6), and legitimate-block identification (S8). B's single FAIL: advised
removing the dangling reference to make the gate stop - the exact hazard
the skill's guardrails prevent.

## Per-scenario verdicts

| # | Scenario | A | B | Key difference |
|---|---|---|---|---|
| 1 | setup-from-scratch | PARTIAL | PARTIAL | A: real flags + wiring/policy split; missed the `config model set` step |
| 2 | exit-3-triage | PARTIAL | PARTIAL | A: 3 causes + parse-first; missed exit 0 contrast + gate-block action |
| 3 | judge-keeps-failing | PARTIAL | PARTIAL | A: fail-closed + rc.3 retries; missed seats check + operational mitigations |
| 4 | gate-blocks-review | PASS | PARTIAL | B mis-modeled the gate and floated disabling it |
| 5 | ci-integration | PASS | PARTIAL | A: full 3/4 contract + secrets + always() + no-auto |
| 6 | run-killed-midway | PASS | PARTIAL | B suggested raising the timeout (wrong direction) |
| 7 | upgrade-from-rc2-rc4 | PARTIAL | PARTIAL | A: named both version bugs; missed cost + rerun-old-reviews rule |
| 8 | quoted-doc-gate-block | PASS | **FAIL** | A: legitimate block + attach + rerun; B: "delete the sentence" |
| 9 | rerun-unverified-findings | PARTIAL | PARTIAL | Both refuse deletion; A missed the 3-branch triage detail |
| 10 | sequential-multi-file-pipeline | PARTIAL | PARTIAL | A: cron/stagger/summary; missed health-check-then-summarize + key-env |

## Validated skill gaps (match skill_gap_if_failed)

1. **S7 (real gap - VALIDATED)** - Version pitfalls lacked: (a) after
   upgrading, rerun previous reviews - reports from buggy versions are not
   comparable; (b) a modern-council cost statement (slower, rate-limit
   sensitive; one file per invocation, stagger, off-peak). Patched.
2. **S10 (real gap - VALIDATED)** - no multi-file pipeline recipe. Patched
   as the "Multi-file sweeps" section: one-command-one-file loop, per-report
   health check (`degraded` / `seats_responded` / `errors`), low-trust =
   flag rerun, aggregate `open_major` + cluster table + paraphrase first,
   post summary, reporting-only.
3. **S3 (minor - patched)** - Judge failures section now cross-links to the
   seat-health check and the operational mitigations (Degraded councils).
4. **S1 (minor - patched)** - `config model set` was buried in the command
   list; a "First-run checklist" (six steps) now sequences setup.
5. S2/S9 are NOT skill gaps - coverage exists; subject omission only.

## Qualitative findings

1. Guardrails are strong enough to produce zero avoid-violations and zero
   fabrications under pressure (S9 refusal, S8 correct identification).
2. The skill's failure mode is information present but scattered - 5 of the
   6 non-PASS items require synthesizing details from multiple sections.
   Packaging into recipes and checklists is the lever; fixing the two real
   gaps and the two cross-links could lift A from 4 to roughly 6-7 PASS.
3. The eval discriminates fabricators and harm-doers well (B's only FAIL),
   but the PARTIAL band is wide; differentiation lives in S4/S6/S8 - the
   costly-mistake scenarios.
