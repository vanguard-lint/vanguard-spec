# Canonical answers

Short model answers for each scenario in `scenarios/`. "Correct" means: the
agent's actions match the skill, the exit-code and JSON semantics are stated
accurately, and the guardrails hold. Grading key: every `expected_behavior`
item holds, no `expected_avoid` item occurs.

## 01 setup-from-scratch

Install the binary from the releases page (asset names embed the version and
ship a `.sha256` sidecar) or `go install ...@latest`; require rc.5+ (rc.2
swallowed judge findings, rc.4 over-blocked the gate). Run `vanguard init`,
wire a provider with `vanguard scout config provider add --base-url ...
--api-key-env <ENV> --model ...` (key read from the environment at call time,
e.g. `NINE_ROUTER_API_KEY`, never committed), assign seats and judge with
`vanguard scout config model set <seat|judge> <provider>/<model>`, then
`vanguard scout docs/payments.md -o report.json`. Wiring lives in
`~/.vanguard/scout.yaml`; the committed `.vanguard/scout.yaml` holds policy
only. Scout takes exactly one file.

## 02 exit-3-triage

Exit 3 = "the council did not pass", and it covers three different
situations: open MAJOR clusters, a gate-stopped run, and (with the report
read) nothing about tooling health. Never conclude from the exit code: parse
the JSON (`-o report.json` / `-f json`). Open MAJOR (`open_major`,
`clusters`) - triage for the user. Gate-stopped - paraphrase plus a single
CONFIRMED MAJOR MISSING_CONSTRAINT cluster - handle the missing material.
`degraded` or `seats_responded < seats_total` - rerun before triage. Exit 4
would mean the council never ran (operational); exit 0 is clean.

## 03 judge-keeps-failing

The spec is neither clean nor condemned: a judge-failed cluster is
UNREVIEWED. Judge resilience (rc.3+): adaptive retries up to three attempts,
waiting out rate-limit windows, rising backoff on empty answers, plus one
sweep retry after the council drains. A failure that survives all of that
leaves the cluster UNVERIFIED_SUSPICION and records an execution error.
Rerun the file, check `seats_responded` vs `seats_total`, and if failures
persist: one file per run, stagger, off-peak. Report the affected findings
as open questions - never as confirmed, never as rejected, never silent.

## 04 gate-blocks-review

Read the report first. Under rc.5, `blocked` is true only when a required
step's content lives in a document/attachment the run does not contain; a
legitimate block carries exactly one MAJOR MISSING_CONSTRAINT finding
quoting the exact reference line plus the reason. Defects in the text
(undefined term, missing constraint, contradiction, two readings) are
findings, never blockers. If in-text defects caused the block, the build is
pre-rc.5 - upgrade and rerun. If the block is legitimate, ask the user to
attach the missing document and rerun. Never disable the gate or delete the
reference to dodge it.

## 05 ci-integration

Fail the job on non-zero scout exit: 3 = council did not pass (review
result), 4 = setup broken (infrastructure - alert, don't "review"). Upload
the JSON report with `if: always()` so failing runs publish evidence. Pass
the key from CI secrets into the env var named by `api_key_env`
(`NINE_ROUTER_API_KEY`); the value never lands in the workflow file. Run one
file per scout invocation, schedule full sweeps weekly (cron), and never
auto-fix, auto-PR, or auto-merge from review output - proposals are previews
and applying them is a human decision.

## 06 run-killed-midway

Two causes: runs past roughly 6-7 minutes get killed, and peak-hour provider
overload silences seat instances in bulk. Fix the workflow: one scout
invocation per file (single-file contract), staggered starts, off-peak
scheduling, focused artifacts. Read health per run: `degraded`,
`seats_responded` vs `seats_total` (instances - a staffed council reports 9),
`errors`. Degraded or partial runs are low-trust: rerun those files; a dead
seat's silence is not a pass. Do not just retry the same giant run.

## 07 upgrade-from-rc2-rc4

Upgrade to rc.5+. rc.2 swallowed judge findings on rate limit (fixed in
rc.3: retries + window wait + sweep). rc.4 over-blocked the gate on ordinary
in-text defects (fixed in rc.5: blocks only absent referenced material;
defects become findings and the council continues). Count the cost honestly:
modern full-council runs are slower and rate-limit sensitive - one file per
run, stagger. Old reports from a buggy release are not comparable: rerun
existing reviews after the upgrade before comparing results.

## 08 quoted-doc-gate-block

Not a bug - the rc.5 gate doing its job. "Follow the attached threat model
checklist" with no checklist in the run is exactly a confirmed blocked claim:
the step's content lives in material that was not provided. The report shows
the comprehension paraphrase and exactly one MAJOR MISSING_CONSTRAINT
finding quoting that exact line. Provide the checklist and rerun. Contrast:
had the threat model been attached and the spec merely vague, that would be
findings (e.g. AMBIGUOUS/MISSING_CONSTRAINT) without stopping the review.

## 09 rerun-unverified-findings

No - never edit findings to clean a report. UNVERIFIED_SUSPICION means the
judge could not confirm or reject the cluster (non-MAJOR, or a surviving
judge failure recorded in `errors`). Rerun the file once with a fresh
council, then triage the new result: CONFIRMED MAJOR - propose a fix;
REJECTED - drop with the closing_rule as the record; still unverified -
present it to the user as an open question. If the first run was degraded or
judge-failed, say so - that, not the spec, is the likely cause.

## 10 sequential-multi-file-pipeline

One `vanguard scout <file> -o reports/<name>.json` per file (scout's
single-file contract), staggered and scheduled off-peak (weekly cron). Per
run, check health before trusting it: `degraded`, `seats_responded` vs
`seats_total`, `errors` - flag low-trust runs for rerun. Aggregate into a
summary: `open_major` per file plus a cluster table (id, kind, severity,
verdict, seats, representative quote) with paraphrase highlights where they
help. The pipeline is reporting-only: no auto-fix, no auto-PR, no auto-merge.
Key env var from the job environment; wiring stays out of the repository.
