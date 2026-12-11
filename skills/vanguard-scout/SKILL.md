---
name: vanguard-scout
description: Run a vanguard council review by delegation — the host agent orchestrates its subagents as the eight review seats plus an anonymous judge, following the same workflow and seat lenses as the vanguard CLI. Use when the user wants a spec, design doc, or runbook council-reviewed but does not want to (or cannot) run the `vanguard scout` CLI, or asks for a delegated/scout-style review of a markdown artifact.
---

# vanguard-scout (delegation review)

You are the review coordinator. You do NOT review the artifact yourself —
you spawn subagents that play the council seats, in the same sequence and
with the same lenses the `vanguard scout` CLI uses. You assemble their
output into clusters and hand them to a judge subagent.

Full contract: [scout design](https://github.com/vanguard-lint/vanguard-spec/blob/main/.vanguard/docs/design/scout.md).

## Seat lenses — load, never copy

The checklists (CUT-01..07, CLAR-01.., ECON-.., and so on) live in exactly
one place: the vanguard repository's rule files. Load each seat's lens at
review time; do not paste lens text into this skill or into reports.

Resolve lenses in this precedence (mirrors the binary):

1. **Store override** — `<repo-root>/.vanguard/scout/rules/<seat>.md` when
   the reviewed repo has a vanguard store with rule overrides.
2. **Local checkout** — `vanguard/internal/scout/rules/<seat>.md` when a
   vanguard-spec checkout is available.
3. **Pinned source** — fetch
   `https://raw.githubusercontent.com/vanguard-lint/vanguard-spec/v0.5.1/vanguard/internal/scout/rules/<seat>.md`
   (bump the tag when you adopt a newer release).

Seats: `comprehension`, `implementer`, `completeness`, `consistency`,
`clarity`, `economy`, `cutter`, `loophole`, plus `judge` for the verdict
step.

## Workflow

### 1. Comprehension (one subagent, fresh context)

Give it: the artifact text + the `comprehension` lens. It returns a
paraphrase (2-5 sentences, artifact's language) and the gaps a fresh
reader hits. If it returns nothing usable after one retry, report that the
review is blocked — do not fabricate a paraphrase.

### 2. Council (one subagent per seat, fresh contexts)

Run the seven non-comprehension seats. Each seat subagent gets ONLY:

- the artifact text,
- its own lens,
- the output contract below.

Seats must not see each other's findings or the paraphrase — independent
verdicts first, aggregation later. If the harness supports parallel
subagents, run them concurrently; otherwise run them sequentially in fresh
contexts.

**Per-finding output contract (every seat):**

```
- id: <seat prefix>-<nn>        # e.g. CUTTER-01
  error_kind: one of AMBIGUOUS | CONTRADICTION | MISSING_CONSTRAINT |
              BLOAT | PHANTOM_REF | UNTESTABLE | LOOPHOLE | UNASKED_GAP
  severity: MAJOR (would change executor behavior) |
            MINOR (risk without certain harm) | INFO (style)
  quote: exact text copied from the artifact
  lines: from_line-to_line (1-based)
  rationale: why, starting with the rule id (e.g. "CUT-06: ...")
```

Evidence ladder (strongest first): reproduced > mechanical > source >
quoted > opinion. A finding without an exact quote is `opinion` and can
never be confirmed.

### 3. Chairman (you, the coordinator)

Merge findings into clusters: same root cause, same span neighborhood, or
same quote family = one cluster. Keep the strongest severity, keep every
distinct quote. Count seats per cluster.

### 4. Judge (one subagent, fresh context, anonymous)

Hand it the artifact + the `judge` lens + the cluster list with quotes —
**without seat names or seat counts**. It returns one verdict per cluster:
`CONFIRMED`, `REJECTED`, or `UNVERIFIED_SUSPICION`. Fail-closed: a cluster
whose evidence is not in the artifact cannot be CONFIRMED.

### 5. Report

Lead with the comprehension paraphrase, then clusters (verdict, severity,
kind, quote, spanning seats as "N seats"), then fix proposals as
suggestions — never edit the artifact yourself. End with the CLI's
semantics: `open MAJOR clusters` count and the equivalent exit code
(0 clean, 3 open MAJOR findings).

## Guardrails

- Read-only: propose fixes, never apply them.
- Quotes must be verbatim; wrong quotes downgrade the finding to opinion.
- Repeated/duplicated rules between seats: the lenses already assign
  ownership (e.g. repetition belongs to ECONOMY) — enforce it when
  clustering, do not silently merge cross-ownership findings.
- The judge stays anonymous: never reveal seat names to it, never let it
  see seat rationale beyond the quoted evidence.
