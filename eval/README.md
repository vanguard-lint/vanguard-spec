# Eval suite — vanguard-spec agent skill

## Purpose

This directory evaluates the agent skill in `skills/vanguard-spec/SKILL.md`:
does an agent that has loaded the skill behave correctly on the requests
vanguard users actually make — first-time setup, running reviews, reading
exit codes and JSON reports, surviving judge/gate/rate-limit failure modes,
wiring CI, and triaging findings with a human.

The scenarios encode failure modes observed while benchmarking vanguard:
provider overload killing seats in bulk, long runs being killed mid-review,
exit 3 being misread as "the tool is broken", pre-rc.5 gates blocking on
ordinary in-text defects, and unverified findings being silently dropped.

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

## Known gaps and planned improvements

Gaps identified while writing the scenarios (self-review of the skill):

1. **No end-to-end example report** — the JSON fields are tabled but not
   shown as one worked example, so an agent may mis-nest `clusters` vs
   `findings`. Planned: bundle `examples/report.json` as a level-3
   reference file.
2. **MINOR/INFO reporting rules are thin** — exit codes only care about
   MAJOR; when to surface lower severities to the user is underspecified.
   Planned: add a severity-based presentation rule.
3. **No copy-paste aggregation script for weekly sweeps** — the multi-file
   pipeline scenario expects a summary table but the skill only describes
   it. Planned: add a `scripts/` helper (deterministic, run-not-load) once
   a runner exists.
4. **Runtime version check unverified** — the skill mandates rc.5+ but does
   not show how to print the current version reliably; a preflight check
   needs the exact flag verified against the binary.
5. **Store lens overrides not covered** — a store may override seat
   checklists via `scout/rules/<name>.md` (rare; affects which lens a seat
   used, visible in the `rules` report field). Planned: one paragraph.
6. **Non-English report language** — the `language` policy key exists but
   the skill does not operationalize it for multilingual teams. Planned:
   short subsection under Setup.
