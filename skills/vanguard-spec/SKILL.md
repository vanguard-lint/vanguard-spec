---
name: vanguard-spec
description: Keep specification documents honest over time with the vanguard CLI (check, observe, the lock) and review them with the council (vanguard scout). Use when the user asks to keep a spec, design doc, runbook, or rules file in sync with the code it describes; mentions vanguard, staleness, attestation, the lock, check, observe, seats, findings, clusters, exit codes, gate blocks, or degraded runs; or wants document lifecycle or spec review wired into CI.
---

# vanguard-spec

## What it is

`vanguard` is a standalone CLI that keeps specification documents honest.
Its core is the document lifecycle: `check` verifies that documents are
still fresh against the code they describe, and `observe` attests a
reviewed document into `.vanguard/vanguard.lock`. Both are deterministic, need no
model, and work right after `vanguard init` - this is the half to reach
for first, every day.

On top of that, the `scout` command reviews ONE markdown file with a
council of eight LLM seats (implementer, cutter, clarity, consistency,
completeness, loophole, economy, comprehension) plus an anonymous judge;
a deterministic chairman (code, not a model) clusters same-kind
overlapping findings and closes each with a verdict. Scout never edits
the artifact - findings and fix previews only. Scout is the add-on
review half; it needs LLM wiring and is optional.

## Concepts

Lifecycle (the core half):

| Term | Meaning |
|---|---|
| lock | `.vanguard/vanguard.lock` - the shared attestation record |
| attestation | a recorded `observe`: this document was reviewed and is accurate as of commit X |
| staleness | code moved after the attestation; `check` names the documents and commits involved |
| watch globs | patterns in the store saying which paths each document guards |

Council review (the add-on half):

| Term | Meaning |
|---|---|
| seat | one reviewer role; one model call per staffing instance |
| judge | anonymous call verifying MAJOR clusters (artifact text only, exact quotes) |
| chairman | code-only clustering and verdicts |
| cluster | findings of one kind with overlapping spans |
| verdict | CONFIRMED (mechanical or judge), REJECTED (judge), UNVERIFIED_SUSPICION (else) |
| kind | AMBIGUOUS, CONTRADICTION, MISSING_CONSTRAINT, BLOAT, PHANTOM_REF, UNTESTABLE, LOOPHOLE, UNASKED_GAP |
| severity | MAJOR, MINOR, INFO |
| evidence ladder | reproduced > mechanical > source > quoted > opinion; seats cap at `quoted`; opinion never confirms |

A MAJOR without an exact quote plus a failure scenario downgrades to
MINOR at parse time; a MAJOR whose evidence is below `quoted` is capped
to MINOR before clustering. Quotes are verified inside the claimed span:
a real quote found within a few lines of the claimed span re-places the
span instead of downgrading; a quote nowhere in the artifact downgrades
to `opinion`, which never confirms.

## Setup

First run = install, init, commit. The lifecycle works from step 2 with
zero LLM wiring; step 3 is only for council reviews.

```sh
# 1. install (pick one):
npm install -g @vanguard-lint/vanguard-spec
#    or go install github.com/vanguard-lint/vanguard/cmd/vanguard@latest
#    or download a release asset from GitHub releases; release assets ship
#    a .sha256 sidecar - verify it before running the binary

cd <repo-root>
vanguard init            # 2. scaffold .vanguard/ - commit the store now;
                         #    check and observe are ready immediately

# 3. ONLY for reviews - wiring lives in ~/.vanguard/scout.yaml, never committed
vanguard scout config provider add --base-url <url> --api-key-env <ENV> --model <name>
vanguard scout config model set judge <provider>/<model>
vanguard scout config model set <seat> <provider>/<model>   # every seat
vanguard scout <your-draft>.md -f json                      # smoke-run on any markdown draft
```

- Model refs are `<provider>/<model>`; ids may contain slashes. A seat
  staffed with several refs runs one instance per ref; duplicate refs are
  a config error; `seats_total` counts instances, not roles.
- API keys are read from the env var named by `--api-key-env` at call
  time - never stored, never sent in prompts. Export it in every shell
  or CI job that runs scout.
- Committed files carry topology and policy only (`.vanguard/vanguard.yaml`
  discovery, `doc_roots`, targets; committed `.vanguard/scout.yaml` policy
  such as `language`). A store config carrying wiring fails loud with a
  `scout config migrate` hint.
- Configuration errors fail closed before any model call (exit 4, never
  a partial or clean run).

### Topologies

- **Fresh repository**: `init` scaffolds and reminds you to commit the
  store immediately; un-committed, a fresh clone reports lock-lost and
  every document reads stale.
- **Repository that already vendors vanguard**: `init` refuses when
  `.vanguard` exists. Keep it - scout reviews any single file without
  touching the store; anchors move only by `observe`. Extend coverage
  with a `doc_roots` entry, not re-init.
- **Documents outside the store**: `doc_roots` adds repository-relative
  roots (for example `docs/`); per-root `discovery` globs inherit the
  global default `**/*.md`. Globs use a closed syntax - no nested
  braces, no fused `**`, no `../` escapes.

### Authoring the store

When creating or extending `.vanguard/` (custom `vanguard.yaml` discovery
or `bindings`, `x-vanguard` markdown schemas, binding cards, or YAML
documents), read `references/authoring-store.md` before writing files.
Key constraints that fail closed at load:

- Every document declares `id` (equals filename without extension, unique
  across the entire store including subdirectories) and `schema` (`none`
  or `<name>` matching `.vanguard/schemas/<name>.schema.json`).
- `vanguard.yaml` rejects unknown keys, anchors (`&`), aliases (`*`), and
  merge keys (`<<`); `discovery.include` defaults to `["**/*.md"]` (add
  `"**/*.yaml"` to track YAML documents).
- Custom schemas enforce Markdown sections, heading depth, and bullet
  citations via an `x-vanguard` block.

## Lifecycle: check, observe, and the lock

- `vanguard check [doc-id]` - read-only, two phases (structure, then
  freshness). Advisories never set the exit bit, so CI gates on the exit
  code alone. `check` exit bits compose by OR:
  `1` fatal error, `2` stale document, `4` dirty worktree, `8` unwatched
  or unobserved gaps (under `--strict`), `16` binding failed, `32` a
  change inside the observed range - `0` passes only when every bit is
  clear.
- `vanguard observe DOC-ID` - attest a document as reviewed and accurate
  as of HEAD. The ONLY command that mutates `.vanguard/vanguard.lock`.

The daily loop:

1. Code changes are committed.
2. `vanguard check` names the documents that went stale and the commits
   that made them stale.
3. A human reviews the flagged document against the current code. Scout
   findings are an input to that review, not a substitute for it.
4. The document is updated if needed, and committed.
5. `vanguard observe DOC-ID` re-attests at the new commit.
6. The lock is committed, so the attestation becomes reviewable history.

Engine discipline - do not work around it:

- observe refuses a dirty worktree: attest the commit you stand on. A
  detached HEAD is accepted but noted; re-attest on the branch.
- Editing a document never clears staleness; only observe does. Commit
  the lock immediately after observing. One review, one cycle: doc
  commit followed by observe followed by lock commit - no extra churn
  commits and no second observe cycle around the same review.
- `check --path DIR --format json` - reverse lookup BEFORE editing:
  which watch globs claim this path, and are they stale? Ask this before
  touching a module, not after.
- A stale document whose watches cover a path means NO code edits
  there: present the check-observe-lock loop and wait for the user to
  run it. Checking first is a necessary condition, not a sufficient
  one - the review cycle above gates the edit itself.
- `check --strict` elevates unwatched and unobserved gaps to exit bit 8.
- `check --run-bindings` executes allowlisted `bindings:` declared in
  `vanguard.yaml` (via argv, never a shell); a failed binding sets exit
  bit 16.
- `observe --all` attests only currently unobserved documents - once
  after init, not a habit. `observe --prune` drops entries whose id is
  gone.

Etiquette: run `check` freely and report it verbatim. `observe` attests
a human review happened - never fabricate it, never edit
`.vanguard/vanguard.lock` by hand; confirm the review before observing on request.
Never claim a command ran when the transcript shows otherwise - report
what actually happened, including nothing.

## Running a review

Everything below is about scout, the optional review half.

```sh
vanguard scout <draft>.md -f json                 # JSON to stdout
vanguard scout <draft>.md -o report.json   # JSON to file
```

| Exit | Meaning |
|---|---|
| 0 | clean - no open MAJOR cluster |
| 3 | not passed - open MAJOR clusters exist (full-council findings and gate-stopped runs both exit 3); read the report before reacting |
| 4 | execution or configuration error - never reported as clean |

Pipeline in order: config load, artifact read, secret redaction (masking
reported, never blocking), mechanical checks, reference check,
comprehension gate, remaining seats in parallel, chairman clustering,
judge on MAJOR clusters, report.

## Reading the JSON report

| Field | Meaning |
|---|---|
| `lint` | mechanical hits (encoding, mojibake, unclosed fence, broken table) - evidence, never blockers |
| `refs` | extracted references and unresolved ones (PHANTOM_REF evidence). Bare backticked tokens count as tool mentions only inside the artifact's own tools section; an unresolved tool mention is a MINOR mechanical finding - a seat's MAJOR claim in the same cluster still goes to the judge |
| `findings` | raw seat findings: seat, kind, severity, evidence, span, quote, rationale, failure_scenario, optional fix |
| `clusters` | chairman groups: verdict, kind, severity, seats, closing_rule, quote, optional fix previews |
| `open_major` | open MAJOR cluster count (drives exit 3) |
| `seats_total` / `seats_responded` | council size in instances / how many responded |
| `staffing` | seats staffed beyond one instance |
| `errors` | execution errors, including surviving judge failures |
| `usage` / `usage_by_tag` | call and token accounting per run and per seat or judge |
| `paraphrases` | how a fresh reader reads the document (comprehension seat) |
| `degraded` | true when a partial council responded |
| `execution_failed` | true when no seat responded (exit 4) |

## Failure modes

**Trust rule (one rule, applies everywhere):** `degraded: true`,
`seats_responded` short of `seats_total`, or a judge-failure `errors`
entry means the run is low-trust - rerun before drawing conclusions. A
dead seat's silence is not a pass.

**Exit 3 triage:** parse the report; handle a gate block or open MAJOR
clusters; if low-trust, rerun first.

**Gate blocks (rc.5):** the comprehension seat runs first, alone. Its
`blocked` claim is true ONLY when a required step's content lives in
material the run does not contain ("follow the attached X", no X
provided); one judge-confirmed block stops the run (exit 3) with exactly
one MAJOR MISSING_CONSTRAINT quoting the line that references the
missing material. Defects IN the text - undefined terms, contradictions,
paraphrase drift - are findings, never blockers. A run that blocks on
in-text defects is a pre-rc.5 build: upgrade and rerun. If the missing
document is optional, the block is not legitimate: provide it or drop
the required framing - never edit the artifact just to silence the gate.

**Judge resilience (rc.7+):** a class-weighted retry budget — rate-limit
failures may run to 25 attempts because a rejected request costs no tokens
and a shared pool's red windows outlast any small budget; empty answers
keep three attempts because they spend tokens and are not cured by waiting
(a retry says so in the prompt). Budgets are per-class: an early storm
cannot spend another class's retries. Riding red windows is bounded in
wall clock — the window is checked before every attempt, and a pool that
stays red past it fails the call, discards that seat's vote, and the run
continues degraded. Plus one sweep retry after the council drains. A
failure that survives leaves the cluster
UNVERIFIED_SUSPICION and records an error - never report such a run as
clean, never treat judge-failed clusters as rejected.

**Exit 4:** missing provider, unset key env, unknown model ref,
unreadable artifact, or no seat responding. Check
`scout config provider list` and the env var, then re-run.

**Ops hygiene:** long runs (6-7 minutes) can be killed mid-run and
peak-hour overload kills seats en masse - one file per invocation,
stagger runs, schedule off-peak.

| Version | Known bug | Fixed in |
|---|---|---|
| rc.2 | judge swallowed findings on rate limit | rc.3 (retries + window wait + sweep) |
| rc.4 | gate blocked on ordinary in-text defects | rc.5 (blocks only absent referenced material) |
| pre-rc.7 | fixed three-strike judge retries starved on shared-pool rate limits | rc.7 (class-weighted budget; rate limits to 25) |
| rc.6-rc.9 | hard-coded max_tokens ceilings truncated reasoning models mid-JSON or returned empty answers on 90+ line documents | rc.10 (max_tokens omitted; the provider applies its own ceiling) |
| pre-rc.10 | PEM redaction masked only the header and leaked the key body; document-relative references flagged as PHANTOM_REF; off-by-one spans downgraded real quotes | rc.10 (whole-block redaction incl. inline forms, doc-directory resolution, span re-placement) |

Always run the newest release; after upgrading, rerun previous reviews -
reports from buggy versions are not comparable.

## Sweeps and CI

A sweep is a loop, not a bigger command: one file per scout invocation,
health-check each report (trust rule), aggregate `open_major` plus a
cluster table, lead with the comprehension paraphrase where it helps,
and post the summary for humans. Reporting-only: no auto-fix, no auto-PR.

```yaml
- name: Spec review
  env:
    NINE_ROUTER_API_KEY: ${{ secrets.NINE_ROUTER_API_KEY }}
  run: vanguard scout <draft>.md -o vanguard-report.json
  # exit 3 = council did not pass; exit 4 = setup broken (alert, not a review result)
- uses: actions/upload-artifact@v4
  if: always()
  with: {name: vanguard-report, path: vanguard-report.json}
```

Gate on exit codes; capture `$?` to distinguish 3 from 4; schedule full
sweeps weekly; the key env var name is the only thing ever committed.
For the lifecycle half, gate CI on `check` exit codes the same way.

## Working with humans

- Stop and ask when: the gate blocks on a missing referenced document;
  the council was degraded (rerun now?); exit 4 persists after wiring
  checks (ask for credentials - do not guess); triage would change
  something the user owns (applying fixes, editing the spec).
- Present findings as a table (cluster id, kind, severity, verdict,
  seats, representative quote), summarize with `open_major`, never paste
  raw JSON.
- CONFIRMED MAJOR - propose the fix (previews are a starting point).
  REJECTED - drop it; the closing_rule is the record.
  UNVERIFIED_SUSPICION - rerun once; if it persists, surface it as an
  open question. Never delete or rewrite findings to clean a report.
- Scout never edits: proposals are previews; applying them is a human
  decision. Attestations (`observe`) are always a human act.

## Quick reference

```sh
vanguard init                                    # scaffold .vanguard/
vanguard check [doc-id] --format json            # freshness two-phase (no LLM)
vanguard check --run-bindings --format json      # check + run allowlisted bindings
vanguard check --path DIR --format json          # reverse lookup before editing
vanguard observe DOC-ID                          # attest: only lock-mutating command
vanguard scout FILE -o report.json               # review one file, save JSON
vanguard scout FILE --log run.jsonl              # raw JSON-lines trace (- = stderr tail)
vanguard scout config provider add|list|remove   # LLM wiring (keys stay in env)
vanguard scout config model set|add|clear ...    # assign / staff seats and judge
```
