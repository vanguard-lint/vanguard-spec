---
name: writing-skill
description: Before writing or heavily editing a spec, design doc, runbook, checklist, or agent-facing rules file — load the vanguard seat rule files as writing constraints so the draft satisfies them. Use when the user asks to follow writing-skill while writing, or asks for rule-compliant spec/doc drafting.
---

# writing-skill

Load the vanguard seat rules, then write what the user asked for — the
rules shape the writing, the user's request drives it.

## Load the rules

Read all eight lens files, in this precedence (first match wins):

1. `<repo-root>/.vanguard/scout/rules/<seat>.md` — store override
2. `vanguard/internal/scout/rules/<seat>.md` — local vanguard-spec checkout
3. `https://raw.githubusercontent.com/vanguard-lint/vanguard-spec/v0.5.1/vanguard/internal/scout/rules/<seat>.md`

Seats: `comprehension`, `implementer`, `completeness`, `consistency`,
`clarity`, `economy`, `cutter`, `loophole`.

## Write

Draft normally per the user's request, but every line must survive the
loaded rules: no filler, no decoration, no dense table cells (CUT-04..07),
no restatement, no contradiction, no dangling references, every operative
"must" closed against loopholes, everything an executor needs present.
When the user's explicit request and a rule conflict, the user wins —
note the trade-off in one sentence and move on.

Before delivering, re-read the draft once against the rules that had
obvious exposure; fix, then deliver.
