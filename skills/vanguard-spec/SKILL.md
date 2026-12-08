---
name: vanguard-spec
description: Review specification documents with the vanguard CLI council reviewer (vanguard scout). Use when the user asks to review, audit, or quality-check a spec, design doc, runbook, or agent-facing rules file; mentions vanguard, scout, council seats, findings, clusters, exit codes, gate blocks, degraded runs, or judge failures; or wants spec review wired into CI. Covers setup, running reviews, reading JSON reports, failure modes, CI gating, and human triage.
---

# vanguard-spec

## What it is

`vanguard` is a standalone CLI that keeps specification documents honest. Its
`scout` command reviews ONE markdown artifact with a council of eight LLM
"seats" (reviewer roles: implementer, cutter, clarity, consistency,
completeness, loophole, economy, comprehension) plus an anonymous judge. A
deterministic "chairman" (code, not a model) clusters seat findings into
same-kind, overlapping-span clusters and closes each cluster with a verdict.
Scout never edits the artifact: it reports findings and fix proposals with
preview diffs only.

Use this skill when the user wants to:
- review a spec, design doc, runbook, or rules file with vanguard
- understand or triage `vanguard scout` output (exit codes, JSON report)
- diagnose gate blocks, judge failures, degraded councils, or rate-limit deaths
- wire vanguard spec review into CI

Do not use it for document freshness or attestation - that is `vanguard
check` / `vanguard observe`, a separate deterministic subsystem with no LLM.

## Concepts that appear in every report

| Term | Meaning |
|---|---|
| seat | one reviewer role; one model call per staffing instance |
| judge | anonymous model call that verifies MAJOR clusters (artifact text only, exact quotes) |
| chairman | code-only clustering and verdict bookkeeping |
| cluster | findings of the same error kind with overlapping line spans |
| verdict | CONFIRMED (mechanical evidence or judge), REJECTED (judge), UNVERIFIED_SUSPICION (everything else) |
| kind | fixed taxonomy: AMBIGUOUS, CONTRADICTION, MISSING_CONSTRAINT, BLOAT, PHANTOM_REF, UNTESTABLE, LOOPHOLE, UNASKED_GAP |
| severity | MAJOR, MINOR, INFO |
| evidence ladder | reproduced > mechanical > source > quoted > opinion; seats are capped at `quoted`; opinion alone never confirms |

A MAJOR finding without both an exact quote and a failure scenario is
downgraded to MINOR at parse time. Quotes are verified against the artifact
inside the claimed span.

## Setup

### 1. Install the binary

```sh
curl -fsSL -o vanguard \
  https://github.com/vanguard-lint/vanguard-spec/releases/latest/download/vanguard-<version>-linux-amd64
chmod +x vanguard && mv vanguard /usr/local/bin/
```

Asset names embed the version and ship a `.sha256` sidecar - verify before
running. From source: `go install
github.com/vanguard-lint/vanguard/cmd/vanguard@latest`.

Version discipline: the rc.2 release swallowed judge findings on rate limit
(fixed in rc.3 with retries, window waits, and a sweep retry) and the rc.4
release over-blocked at the gate (fixed in rc.5). Always run rc.5 or later
(tag `v0.5.0-rc.5` or newer); check the release notes when results look wrong.

### 2. Initialize the store

```sh
cd <repo-root>
vanguard init   # creates .vanguard/ (store, lock, docs/, schemas/)
```

### 3. Wire providers and models

LLM wiring lives in the user file `~/.vanguard/scout.yaml` - never commit
it. Review policy (the `language` key) lives in the committed
`.vanguard/scout.yaml`. A store file carrying wiring fails loud with a
`scout config migrate` hint.

```sh
vanguard scout config provider add --base-url <url> --api-key-env <ENV> --model <name>
vanguard scout config provider list
vanguard scout config model set <seat|judge> <provider>/<model>
vanguard scout config model add <seat> <provider>/<model>   # staff one seat with another model
vanguard scout config model clear <seat>
vanguard scout config migrate                               # one-time wiring split
```

- Model refs are `<provider>/<model>`; model ids may contain slashes.
- API keys are read from environment variables at call time and are never
  stored or sent in prompts. `--api-key-env` names the variable (for example
  `NINE_ROUTER_API_KEY`); export it in every shell or CI job that runs scout.
- Staffing: a seat may be staffed with several model refs - the council then
  runs one independent instance per ref. Duplicate refs inside one seat are
  a config error. `seats_total` counts instances, not roles: a council with
  cutter staffed twice reports `seats_total: 9`.
- Configuration errors fail closed before any model call (exit 4, never a
  partial or "clean" run).

### First-run checklist

1. `vanguard init` at the repository root.
2. `vanguard scout config provider add --base-url <url> --api-key-env <ENV> --model <name>`.
3. `vanguard scout config model set judge <provider>/<model>`.
4. `vanguard scout config model set <seat> <provider>/<model>` for every seat.
5. Export the API key under the env var named by `--api-key-env`.
6. Smoke-run one small file: `vanguard scout docs/short-spec.md -f json`.

### Setup topologies

- **Fresh repository**: `vanguard init` scaffolds `.vanguard/` (vanguard.yaml,
  empty lock, schemas/) and reminds you to commit it immediately - the lock
  is the shared attestation record; un-committed, a fresh clone reports
  lock-lost and every document reads stale.
- **Repository that already vendors vanguard**: `init` refuses when
  `.vanguard` exists. Keep the store as-is - scout reviews any single file
  without touching the store, and anchors move only by `observe`, a human
  attestation act. To bring more documents under freshness coverage, add a
  `doc_roots` entry instead of re-initializing.
- **Committed vs user-side**: committed files carry topology and policy
  only (`.vanguard/vanguard.yaml` for discovery/doc_roots/targets, the
  committed `.vanguard/scout.yaml` for policy such as `language`). All LLM
  wiring - base_url, api_key_env, models - lives in `~/.vanguard/scout.yaml`;
  a store config carrying wiring fails loud with a `scout config migrate`
  hint.
- **Documents outside the store**: `doc_roots` adds repository-relative
  roots (for example `docs/`) beside the primary `.vanguard/docs/` root;
  per-root `discovery` globs are optional and inherit the global globs
  (default `**/*.md`). Globs use a closed syntax - no nested braces, no
  fused `**`, no `../` escapes.

### Lifecycle: check, observe, and the lock

Scout judges quality. Two more commands manage document state over time,
and they never call a model. Setup above creates the lock; these two keep
it true.

- **`vanguard check [doc-id]`** - read-only, two phases: structure
  verification, then freshness. It mutates nothing. Store-level advisories
  are reported but never set the exit bit, so CI can gate on the exit code
  alone.
- **`vanguard observe DOC-ID`** - attest a document. This is the ONLY
  command that mutates `vanguard.lock`: it records that the document was
  reviewed and is accurate as of the commit HEAD points to.

The loop that gives the lock its meaning:

1. Code changes are committed.
2. `vanguard check` names the documents that went stale and the commits
   that made them stale.
3. A human reviews the flagged document against the current code. Scout
   findings are an input to that review, not a substitute for it.
4. The document is updated if needed, and committed.
5. `vanguard observe DOC-ID` re-attests at the new commit.
6. The lock is committed, so the attestation becomes reviewable history.

The engine enforces the discipline - do not work around it:

- observe refuses a dirty worktree: never anchor against uncommitted
  churn. Stand on the commit you reviewed, then attest.
- A detached HEAD is accepted but noted; re-attest on the intended branch.
- Editing a document never clears staleness. Only observe does.
- Commit the lock immediately after observing. An un-committed lock is
  invisible to CI and vanishes in a fresh clone, where every document
  reports stale - a lost lock must fail loud, never silently fresh.

Flags worth knowing (verify with `--help`; never invent):

- `vanguard check --path DIR --format json` - reverse lookup BEFORE
  editing: which documents' watch globs claim this path, and are they
  stale? Ask this before touching a module, not after.
- `vanguard check --strict` - elevate unwatched and unobserved gaps to
  exit bit 8.
- `vanguard observe --all` - one-shot bootstrap hatch that attests only
  documents currently unobserved; use once after init, not as a habit.
- `vanguard observe --prune` - drop lock entries whose id no longer
  exists.

Agent etiquette: run `check` freely and report exactly what it says.
`observe` attests that a human review happened - never fabricate it, and
never edit `vanguard.lock` by hand. If the user asks for an observe,
confirm the review actually happened first.

## Running a review

`scout` takes exactly one file per invocation:

```sh
vanguard scout docs/auth-spec.md                  # text report to stdout
vanguard scout docs/auth-spec.md -f json          # JSON report to stdout
vanguard scout docs/auth-spec.md -o report.json   # JSON report saved to file
```

Exit codes (CI reads the process status, never just the report file):

| Code | Meaning |
|---|---|
| 0 | clean - no open MAJOR cluster |
| 3 | not passed - open MAJOR clusters exist; full-council findings and gate-stopped runs both exit 3 |
| 4 | execution or configuration error - the council could not run; never reported as clean |

Exit 3 covers different outcomes - always read the report before reacting.
Run pipeline, in order: config load, artifact read, secret redaction (masking
before send; redactions are reported, never blockers), mechanical checks,
reference check, comprehension gate, remaining seats in parallel, chairman
clustering, judge on MAJOR clusters, report.

## Reading the JSON report

| Field | Meaning |
|---|---|
| `artifact` | reviewed file |
| `lint` | mechanical check hits (encoding, mojibake, unclosed fence, broken table) - evidence, never blockers |
| `refs` | extracted references and the unresolved ones (PHANTOM_REF evidence) |
| `findings` | raw seat findings: `seat`, `kind`, `severity`, `evidence`, `span`, `quote`, `rationale`, `failure_scenario`, optional `fix` |
| `clusters` | chairman's groups: `verdict`, `kind`, `severity`, `seats`, `closing_rule`, `quote`, optional fix previews |
| `open_major` | count of open MAJOR clusters (drives exit 3) |
| `seats_total` / `seats_responded` | council size in staffing instances / how many responded |
| `staffing` | seats staffed beyond one instance (seat, instances) |
| `errors` | execution errors, including surviving judge failures |
| `usage` / `usage_by_tag` | call and token accounting per run and per seat/judge |
| `paraphrases` | how a fresh reader reads the document (comprehension seat) |
| `degraded` | true when a partial council responded (provider failures silenced some instances) |
| `execution_failed` | true when no seat responded (exit 4) |

## Interpreting results

- `closing_rule` states why a cluster closed: a judge verdict, mechanical
  confirmation, or a surviving judge failure. A judge failure never
  fabricates CONFIRMED or REJECTED - the cluster stays UNVERIFIED_SUSPICION
  and an `errors` entry records it.
- The judge confirms only what the artifact text alone supports with exact
  quotes; it rejects claims that read intent into the text or lean on
  outside knowledge.
- Trust rules: `seats_responded < seats_total`, `degraded: true`, or a
  judge-failure `errors` entry means the run is low-trust - rerun before
  drawing conclusions. A dead seat's silence is not a pass.
- A gate-stopped run exits 3 and leads with the comprehension paraphrase and
  a single CONFIRMED MAJOR MISSING_CONSTRAINT cluster; the other seats never
  ran.

## Failure modes and how to handle them

### Exit 3 - triage before reacting
1. Parse the report (`-o report.json` or `-f json`).
2. Gate-stopped - handle the blocked claim (below).
3. Open MAJOR clusters - triage for the user (below).
4. `degraded` or low `seats_responded` - rerun the file before triage.

### Judge failures
- Built-in resilience (rc.3+): each judge call retries adaptively (up to
  three attempts, waiting out provider rate-limit reset windows, rising
  backoff on empty answers); after the council drains, every transiently
  failed judge call gets exactly one sweep retry.
- A failure that survives the sweep leaves the cluster UNVERIFIED_SUSPICION
  and records an execution error. Rerun the file; never report such a run as
  clean and never treat judge-failed clusters as rejected findings.
- Pair this with the seat-health check (`seats_responded` vs
  `seats_total`) and the Degraded-councils guidance below - provider
  trouble rarely hits the judge alone.

### Gate blocks (rc.5 semantics)
- The comprehension seat runs first, alone. Its `blocked` claim is true ONLY
  when the content of a required step lives in material the run does not
  contain - the artifact says "follow the attached X" and no X was provided.
  One judge-confirmed blocked claim stops the run (exit 3).
- A legitimate block carries exactly one MAJOR MISSING_CONSTRAINT finding
  quoting the exact line that references the missing material, plus a reason
  naming what is absent.
- Defects IN the text - an undefined term, a missing constraint, a
  contradiction, a section that paraphrases two ways - are findings, never
  blockers: the council continues and reports them.
- If a run blocks on in-text defects, you are on a pre-rc.5 build: upgrade
  and rerun. If the block is legitimate, ask the user to attach the missing
  document and rerun.
- If the referenced document is optional, the block is not legitimate:
  provide it, or drop the framing that presents it as required. Never edit
  the artifact just to silence the gate.

### Degraded councils and rate limits
- `degraded: true` or `seats_responded < seats_total`: provider failures
  (often rate limits or router overload) silenced some seat instances.
  Findings stand, but treat the run as low-trust and rerun the affected file.
- Long runs are fragile: reviews past roughly 6-7 minutes can be killed
  mid-run, and peak-hour provider overload kills seats en masse. Mitigate:
  one file per scout invocation, stagger consecutive runs, avoid peak hours,
  keep artifacts focused.

### Exit 4
- Configuration or execution failure: missing provider, unset API key env,
  unknown model ref, unreadable artifact, or no seat responding. Check
  `scout config provider list` and the env var, then re-run.

## Multi-file sweeps

`scout` reviews one file per invocation - a sweep is a loop, not a bigger
command. For each file: run scout, then check the report's health before
trusting it (`degraded`, `seats_responded` vs `seats_total`, `errors`);
flag low-trust runs for a rerun instead of summarizing them as normal.
Then aggregate: `open_major` per file plus a cluster table (id, kind,
severity, verdict, seats, representative quote), leading with the
comprehension paraphrase where it helps. Post the summary for humans; the
sweep is reporting-only - no auto-fix, no auto-PR. Stagger runs and
schedule off-peak to dodge rate limits and killed runs.

## CI/CD

```yaml
- name: Spec review
  env:
    NINE_ROUTER_API_KEY: ${{ secrets.NINE_ROUTER_API_KEY }}
  run: vanguard scout docs/auth-spec.md -o vanguard-report.json
  # exit 3 fails the job: the council did not pass. exit 4 also fails: setup is broken.
- uses: actions/upload-artifact@v4
  if: always()
  with:
    name: vanguard-report
    path: vanguard-report.json
```

- Gate on exit codes; upload the JSON report with `if: always()` so a
  failing run still publishes evidence. To distinguish exit 3 from 4 in
  notifications, capture `$?` and branch.
- Treat exit 4 as an infrastructure failure (alert), not a review result.
- Schedule full sweeps weekly (cron); keep each run small (one file).
- Never auto-fix, auto-PR, or auto-merge from review output - scout
  proposals are previews; applying them is a human decision.
- Only the key env var name is ever committed; the key itself comes from CI
  secrets at run time.

## Working with humans

- Stop and ask when:
  - the gate blocks on a missing referenced document (ask the user to attach it),
  - the council was degraded (`seats_responded < seats_total`) - ask whether to rerun now,
  - exit 4 persists after wiring checks (ask for credentials or infra, do not guess),
  - triage would change something the user owns (applying fixes, editing the spec).
- Present findings as a table: cluster id, kind, severity, verdict, seats,
  and the representative quote. Summarize with `open_major` and lead with the
  comprehension paraphrase when present. Never paste raw JSON at the user.
- Triage workflow:
  - CONFIRMED MAJOR - propose the fix (cluster fix previews are a starting point).
  - REJECTED - drop it and note why; the closing_rule is the record.
  - UNVERIFIED_SUSPICION - rerun that file once; if it persists, surface it
    as an open question. Never delete or rewrite findings to clean a report.
- Version pitfalls (always run rc.5+):

  | Version | Known bug | Fixed in |
  |---|---|---|
  | rc.2 | judge swallowed findings on rate limit | rc.3 (retries + window wait + sweep) |
  | rc.4 | gate blocked on ordinary in-text defects | rc.5 (blocks only absent referenced material) |

  After upgrading, rerun previous reviews: reports from buggy versions are
  not comparable, and pre-upgrade findings must be re-verified. The modern
  full council costs more - runs are slower and rate-limit sensitive. One
  file per invocation, stagger consecutive runs, schedule off-peak.

## Quick reference

```sh
vanguard init                                    # scaffold .vanguard/
vanguard scout FILE -o report.json               # review one file, save JSON
vanguard scout config provider add|list|remove   # LLM wiring (keys stay in env)
vanguard scout config model set|add|clear ...    # assign / staff seats and judge
vanguard check [doc-id] --format json            # freshness two-phase (no LLM)
vanguard observe DOC-ID                          # attest: only lock-mutating command
```
