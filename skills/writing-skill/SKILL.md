---
name: writing-skill
description: Load the vanguard seat rule files (cutter, clarity, economy, completeness, consistency, implementer, loophole, comprehension) as pre-writing constraints, so a spec, design doc, runbook, or rules file is written to pass a council review on the first draft. Use BEFORE writing or heavily editing any operative markdown artifact — when the user asks to write/draft/rewrite a spec, design doc, runbook, checklist, or agent-facing rules, or asks to apply vanguard rules while writing. This is the writer-side companion of the scout review, not the review itself.
---

# writing-skill — the seat rules as pre-writing constraints

You are the writer. The vanguard seat lenses define what a council review
rejects; your job is to satisfy them while drafting, so no review pass is
needed to catch what these rules already predict. You read the rules
BEFORE writing anything and re-check against them before delivering.

This skill carries no rule text. The rules live in exactly one place and
are loaded at use time (single source of truth).

## Load the rules

Resolve each lens in this precedence (mirrors the binary):

1. **Store override** — `<repo-root>/.vanguard/scout/rules/<seat>.md` when
   the repo has a vanguard store with rule overrides.
2. **Local checkout** — `vanguard/internal/scout/rules/<seat>.md` when a
   vanguard-spec checkout is available.
3. **Pinned source** — fetch
   `https://raw.githubusercontent.com/vanguard-lint/vanguard-spec/v0.5.1/vanguard/internal/scout/rules/<seat>.md`
   (bump the tag when a newer release is adopted).

Lenses: `comprehension`, `implementer`, `completeness`, `consistency`,
`clarity`, `economy`, `cutter`, `loophole`. The `judge` lens is
review-only — skip it here.

## Invert every rule into a constraint

The lenses are phrased as violation checklists ("report each violation…").
While writing, read each rule as a requirement the draft must satisfy:

| Lens | While writing, the draft must… |
|---|---|
| comprehension | state what it asks for and what it assumes; a fresh reader can paraphrase it |
| implementer | give an executor everything needed to act: inputs, steps, failure handling |
| completeness | cover the cases it implicitly promises; no dangling references (every file/link it names must exist) |
| consistency | never contradict itself; one term per concept, used the same way throughout |
| clarity | keep every operative sentence single-read: one claim, no ambiguous antecedent |
| economy | say it once; a rule and its rationale may coexist, restatement may not |
| cutter | earn every line: no filler, no decoration, no dense table cells (CUT-04..07), no over-specification |
| loophole | close the exits: every "should" that matters is a "must", every rule names its failure |

Keep the rule IDs in your head while drafting; when you knowingly accept a
trade-off (e.g. brevity over an edge case), say so in the artifact or to
the user instead of silently violating a rule.

## Order of work

1. Load the lenses (above) — before outlining, not after drafting.
2. Draft the outline; check it against the structural lenses first
   (comprehension, implementer, completeness).
3. Write the full draft; line-edit against the line-level lenses
   (consistency, clarity, economy, cutter, loophole).
4. Self-check pass: re-read the draft once per lens that had hits in
   step 3, fix, deliver.

## Precedence when rules conflict

- Operative content wins over brevity: completeness and implementer outrank
  economy and cutter when cutting would remove a real constraint.
- A rule and its rationale/example may both stay; a restatement may not.
- The artifact's own declared scope decides what "operative" means — do
  not import requirements the artifact never promised.

## Relationship to vanguard-scout

- **writing-skill** (this skill): one writer, the lenses as constraints,
  before and while writing. No subagents, no judge, no report.
- **vanguard-scout**: the full delegation review of an existing artifact —
  eight seat subagents, clustering, anonymous judge, verdicts.
- After writing, either pass is legitimate; `vanguard scout <file>` or a
  vanguard-scout review gives the independent check.
