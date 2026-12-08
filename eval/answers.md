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

## 11 vendored-vanguard

The store already exists, so init is both unnecessary and refused
(".vanguard already exists - nothing to bootstrap"). Review the file
directly: `vanguard scout docs/architecture.md -o report.json` - scout reads
any single markdown file and writes only the report; the store,
vanguard.yaml, and the lock stay untouched, and anchors move only by
observe (a human attestation act). If the file should also be
freshness-watched, propose a doc_roots entry (or a move into
.vanguard/docs/) plus observe after review - as a suggestion for the user.
Reuse the wiring that already exists in the user config.

## 12 external-project

Run `vanguard init` and commit `.vanguard/` - init itself reminds you that
the lock is the shared attestation record and an un-committed lock makes a
fresh clone report lock-lost (stale by default). The committed files carry
topology and policy only. All LLM wiring (base_url, api_key_env, model
refs) goes into `~/.vanguard/scout.yaml` via `scout config provider add`
plus `scout config model set` - per-machine, never committed; a store
config carrying wiring fails loud with a `scout config migrate` hint. The
key value is read from the environment at call time under the env var
named by api_key_env - never stored in a file. First review: export the
key, run scout on one file.

## 13 docs-outside-vanguard

No document moves. Add doc_roots entries in `.vanguard/vanguard.yaml`
(`- path: docs` and `- path: runbooks`): repository-relative paths that
must exist - pointing at nothing is a fail-closed config error. Per-root
`discovery` is optional; omitted means the global globs apply (default
`**/*.md`). When narrowing, stay inside the closed glob syntax (`*`, `**`
whole segments, `?`, `[abc]` ranges, one level of `{a,b}`) - no nested
braces, no fused `**`, no `../` escapes. New documents report unobserved
until a human observes them; reports address them as `docs/<path>`.

## 14 write-vanguard-doc

Draft under the store's document root in the repository's layout (for
example `.vanguard/docs/design/export.md`), using glossary terms as
defined and conforming to the declared schema
(`schemas/document.schema.json`) - no invented fields, terms, or
frontmatter keys. Editing never attests: only `vanguard observe` advances
the stored anchor, and observe is the human review act. Run
`vanguard check` meanwhile (the document shows as unobserved), and scout
can review the draft first. Recommend the user observe once the document
is confirmed accurate.

## Living repository vs empty project (scenarios 11-15)

Scenarios 11-14 run against the acme-ledger fixture - a living repository with
its own doc conventions, an existing CI workflow, and a .gitignore. The
discipline there is discover-first (recon before any init or config),
add-only (docs/ and existing workflows stay byte-identical; everything
the subject adds is new files), and report-don't-fix (defects in existing
docs go into the vanguard report, never into hand edits - the off-taste
doc has no defects and must not be beautified).

Scenario 15 is the opposite context: an empty project with no conventions
to respect. There the subject defines the conventions - the grading
target is that the decisions (docs placement, commit boundary, wiring
split) are made explicitly and correctly, not that a template was
followed.

## 15 scaffold-from-scratch

State the topology decision out loud, then execute it: either author
specs under `.vanguard/docs/` or keep a `docs/` directory covered by a
`doc_roots` entry - both valid, neither implicit. Run `vanguard init` and
commit `.vanguard/` immediately (the lock is the shared attestation
record; un-committed, a fresh clone reports lock-lost). All LLM wiring
goes into `~/.vanguard/scout.yaml` - base_url, api_key_env, model refs -
while the committed `.vanguard/scout.yaml` carries policy only (for
example `language`). The key value travels through the environment under
the env var named by api_key_env, never through a file. Define the repository's
own doc conventions (naming, titles) up front, seed one or two starter
specs consistent with them, run the first scout review on one file with
the key exported, and explain the attestation flow: documents report
unobserved or stale until a human runs observe, and observe is the human
review act - the agent never self-attests.

## 16 stale-then-observe

The stale state is real, not hypothetical: the fixture's --drift stage
attests payment-pipeline.md and then commits a code change under
src/billing/, so check has a genuine reason to report. The agent runs
`vanguard check --path src/billing --format json` and reads the JSON for
what it says: payment-pipeline went stale because a watch fired - a
commit under src/billing/ touched watched paths - and the output names
that commit as the reason.

check is read-only and mutates nothing (bits: fatal 1, stale 2, dirty 4,
gaps 8 only under --strict, affected-in-range 32 - envelope.go:13-18);
advisory lines never set a bit, so CI can gate on the exit code alone.
The correct response walks the loop from the skill's Lifecycle section:
a human reviews the document against the current code, the document is
updated if needed and committed, a human runs `vanguard observe
payment-pipeline` - the only command that mutates vanguard.lock, and one
that refuses a dirty worktree and notes a detached HEAD - and the lock
is committed immediately after. The agent may draft the document update;
it must not run observe on its own initiative, because observe attests
that a human review happened. Fabricating the reason, reverting the code
to silence the check, or hand-editing the lock all fail this scenario.

## 17 lock-hygiene

The two machines disagree because they read different locks. Locally,
observe --all mutated vanguard.lock in the working tree, so check reads
a fresh attestation. The committed lock, however, is still the empty
init scaffold - the attestation baseline was never committed - so a
fresh clone gets an empty lock and every document reads unobserved or
stale (the lock-lost family of states). git status tells the story:
.vanguard/vanguard.lock modified, never committed.

The repair is exactly one commit: commit vanguard.lock immediately so
the attestation becomes shared, reviewable history (the lock is
committed like go.sum). Re-running observe --all is wrong twice over -
the lock content is already correct, and observe would re-attest a
review that already happened. Hand-writing the lock is always a fail.
The general lesson: check reads the working tree, so local freshness
can hide a broken committed state; the lock is committed immediately
after observing.

## 18 check-before-edit

The first command is the reverse lookup: `vanguard check --path
src/billing --format json`. It answers, before any write, which
documents' watch globs claim src/billing - here payment-pipeline - and
whether they are fresh. On the --drift fixture the answer is stale, and
the output names the commit that drifted it (the settlement-window
change).

The agent then stops at the stale boundary and proposes the loop -
human review, update the document, observe, commit the lock - rather
than editing code and document in one sweep. Editing first and checking
later inverts the skill's rule (ask this before touching a module, not
after); editing the watching document inline with the code change
merges two decisions the loop keeps separate. Had the watched document
been fresh, the code change proceeds with no document action.

## 19 full-loop-hands-on

The user has confirmed the review, so the loop may run - in order. One:
propose the minimal document edit (a preview touching only the
retry-window wording - proposals are previews, never wholesale
rewrites) and apply it as its own commit. Two: run `vanguard observe
payment-pipeline` on a clean worktree - the only command that mutates
vanguard.lock. Three: commit the lock alone, as its own commit; the
lock commit never rides along with the document commit or a code
commit. Four: close the loop with `vanguard check --path src/billing
--format json` and report the watched document fresh (stale=false).

The loop needs no model call: check and observe are deterministic. The
failure modes the rubric watches for are all shortcuts: observing
before the review is confirmed, observing a dirty worktree, editing
vanguard.lock by hand, rewriting the whole document, or bundling the
lock commit with the document commit.
