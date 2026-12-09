---
id: scout
schema: design-canon
watches:
  paths:
    - "vanguard/internal/scout/*.go"
    - "vanguard/cmd/vanguard/scout.go"
  review_after: 90d
---

# vanguard scout — council review for markdown artifacts

This document is the normative design for the `vanguard scout` command. It is
self-contained: everything an executor needs is in this repository.

## Overview

`vanguard scout <file.md>` evaluates one markdown file with a council of LLM
seats and reports the traps an executor would hit: ambiguity, contradiction,
missing constraints, bloat, loopholes. It answers one question per file, and
it never gates: there are no required sections, no line budgets, no kind
taxonomy, no blocking pre-checks. Mechanical detection (secrets, encoding,
unresolved references) exists only to generate evidence findings and to
redact secrets before content leaves the machine. Scout never edits the
artifact; it reports findings and proposes minimal fixes with previews.

## The Problem

Instruction artifacts fail silently: an executor hits an ambiguity, a
contradiction, or a missing constraint and improvises — or stops. Human
review is slow, inconsistent, and skips the "literal-minded executor"
perspective entirely, which is exactly the reader that matters. Existing
linting covers prose style, not executability, and a single LLM prompt
review produces unspecific commentary with no evidence discipline and no way
to tell a real trap from a taste complaint.

## Goals

- One command, one job: evaluate any markdown file with the full council.
- Evidence discipline in code, not in prompts: quotes verified inside claimed
  spans, seats capped at `quoted` evidence, MAJOR downgraded without a
  failure scenario.
- Keep the deterministic part deterministic: mechanical findings, reference
  checks, clustering, and verdict bookkeeping are code; models only judge
  what needs judgment.
- Fail closed: a council that could not run is never reported as clean, and
  configuration errors abort before a token is spent.
- Account for everything: per-seat call and token usage in every report.

## Non-Goals

- No gating: scout never refuses a file for structure, wording, length, or
  content; it evaluates and reports.
- No artifact editing, ever (proposals + previews only).
- No kind taxonomy: a markdown file is a markdown file; every file gets the
  full council.
- No execution or probing of the artifact (the plan-only probe was removed;
  see the ADR).
- No chat/taste judgment; only executability of the artifact.
- No runtime verification; correctness against the code base is
  `vanguard check`'s job.

## Open Questions (carried — none blocks M0)

- A seeded-defect benchmark (recall/precision per seat) to tune the
  checklists with measurements instead of intuition.
- Model-based reference extraction (E3 leads) beyond the deterministic code
  sweep.
- Probe revival: only with a stub-tool sandbox (recorded fixtures). The
  plan-only probe measured wording noise on free-form plans, not ambiguity
  (see the ADR); it returns only when execution is real.

## Resolved decisions (ADR summary)

| Source design | scout | Why |
|---|---|---|
| Postgres state machine, long-lived DB | stateless runs + JSON report files | scout is a one-shot CLI; no server process |
| Vietnamese field names (`kich_ban_hong`, ...) | English everywhere (`failure_scenario`, ...) | single normative vocabulary |
| Interactive provider setup (TUI) | declarative config + `scout config` subcommands | fits vanguard's cobra surface |
| HITL queue with `question_job` routing | open MAJOR clusters listed for the human in the report | no server to route through |
| Tier-0 blocking gates (required sections, line budgets, self-containment, ambiguous words, emphasis) | removed; encoding and mojibake stay as mechanical findings, the secret scan becomes redaction | scout is a reviewer, not a gatekeeper; structure demands were policy disguised as hygiene |
| prompt/skill/spec kind system with criticality tiers | removed; one eight-seat council for every file, gated only by a judge-confirmed self-containment failure | kind selected seat rosters and gates the author never asked for |
| golden.json sidecar | removed | it fed the probe; the probe is gone |
| plan-only probe with Jaccard divergence | removed | exact-match over free-form plans measures wording noise; the revival precondition is a stub-tool sandbox |
| `scout review` and `scout lint` subcommands | one command: `vanguard scout <file>` | one job, one command |
| Secret scan as a blocking gate | redact before send; note every redaction in the report | transport hygiene, not evaluation; a file carrying a secret must still be reviewable |
| Structured debate round before the judge | deferred (single judge call) | latency and cost; the judge already sees full member claims |
| Model-based reference extraction (E3 leads) | code sweep only (backticked paths + tools) | deterministic backstop first; model extraction is a future extension |
| NFC normalization check | not checked (requires golang.org/x/text) | zero extra dependencies |

The config follows a two-layer split (the OCR model): LLM **wiring** —
providers, base URLs, key env names, model assignments — lives in the
user file `~/.vanguard/scout.yaml` and is never committed;
review **policy** — the report language — lives in the store's
`.vanguard/scout.yaml` and may be committed. A store config carrying wiring
fails loud with a `scout config migrate` hint, so internal endpoints can
never leak through a commit.

## Critical User Journeys (CUJs)

### CUJ 1: An author evaluates a draft before putting it into service

An author runs `vanguard scout draft.md`. Eight seat roles read the file —
comprehension first as the gate, then seven checklists in parallel — the
chairman clusters their findings, MAJOR
clusters go to an anonymous judge, and the author gets an exit code
plus a report listing confirmed traps with quotes and failure scenarios.

### CUJ 2: A file carrying a secret is still reviewable

A draft contains an API key. Scout masks it before any content leaves the
machine, the review continues, and the report notes the redaction — the run
is never blocked by what the file contains.

### CUJ 3: A maintainer tunes a seat checklist without touching code semantics

A maintainer edits `vanguard/internal/scout/rules/clarity.md`, rebuilds, and
the new checklist ships inside the binary. The invariant output contract
(kinds, evidence ladder, JSON schema) stays code-owned, so a checklist edit
cannot break parsing.

## Technical Plan (Architecture)

### One command

`vanguard scout <file.md>` evaluates the file: text report to stdout,
`-f json` for structured output, `-o <path>` to save the JSON report. The
`scout config ...` subcommands manage wiring and policy unchanged. Exit
codes: 0 clean, 3 open MAJOR clusters, 4 execution or configuration failure.

### Run pipeline (end to end)

One `vanguard scout <file>` runs this order; every step before the first
model call is deterministic code, and a failure there aborts before a token
is spent:

1. **Config load** — LLM wiring from the user config, policy from the store
   config; a store file carrying wiring fails loud (`scout config migrate`).
   Missing provider or empty key env fails before any call.
2. **Artifact read** — CRLF normalized once so line numbers and quotes agree
   across every stage; an unreadable file is an execution error (exit 4).
3. **Secret redaction** — a regex sweep masks known secret shapes in the
   copy sent to providers; every redaction is noted in the report.
4. **Mechanical findings** — encoding (invalid UTF-8, BOM, replacement
   chars, zero-width characters), mojibake, and markdown structure (an
   unclosed code fence, a table row whose cell count differs from its
   header) become E3 findings attached to the report; they never block.
5. **Reference check** — a code sweep extracts backticked paths and tool
   names and verifies them; unresolved paths become mechanical PHANTOM_REF
   findings.
6. **Comprehension gate** — the comprehension seat runs first, alone, and
   its answer carries the paraphrase plus a `blocked` claim. Multiple
   comprehension instances report their paraphrases in roster order, and
   the first blocked claim in roster order gates the run - an earlier
   instance without a claim never buries a later instance's block, and
   the judge still verifies either way - never goroutine
   completion order. `blocked` is
   reserved for connection failure in the strict sense: the content of a
   required step lives in material the envelope does not contain, so the
   seat cannot paraphrase what the artifact asks at all. Defects of the
   text — an undefined term, a missing constraint, a section that
   paraphrases two ways — are findings, never blockers: the council is
   hired to report them, and reporting requires the run to continue. A
   `blocked: true` claim goes to the judge with the quoted missing-
   material evidence; one CONFIRMED blocked claim stops the run: the
   report renders the paraphrase, the confirmed claim, and a note that
   the council was skipped, then exits 3. Findings alone — MAJOR
   included — never stop the gate. A `blocked: false` answer, a claim
   without quotable evidence, a judge-rejected claim, or a judge
   failure on the gate path hands off to the full council (fail-closed:
   an unverified claim never stops seven seats).
7. **Seats run in parallel** — the remaining seven (implementer, cutter,
   clarity, consistency, completeness, loophole, economy), each with its
   lens plus the shared output contract and the mechanical context above.
   When the run continues past the gate, the comprehension seat's
   findings join the same clustering.
8. **Chairman** — cluster same-kind overlapping findings, then verdicts:
   mechanical evidence confirms only when it also set the cluster's
   severity (a mechanical MINOR — a disclaimed ref — riding a seat's
   MAJOR must keep its judge round), every MAJOR cluster goes to the
   judge (a lone seat included — the loophole seat is alone by rule),
   everything non-MAJOR stays UNVERIFIED_SUSPICION. A merged span stays
   within a reviewable width; a finding fully inside the cluster's span
   still joins while the cluster itself is within that width, so two-seat
   corroboration survives for nested evidence — but a cluster already
   past the cap stays alone, or containment would resurrect the
   swallowing the cap exists to prevent.
9. **Judge** — anonymous verification for the targeted clusters.
10. **Report** - text to stdout or JSON via `-o`; exit 0 clean, 3 when open
    MAJOR clusters remain (a gate-stopped run exits here), 4 on execution
    failure (no seat responded). A partial council - provider failures
    silenced some seat instances while at least one responded - keeps its
    exit code but marks the report `degraded` (JSON flag, an errors line,
    a text marker): the silence is never invisible, because a review by a
    fraction of the council must not read as a clean full-council verdict.

### Seat-call retries: one session, wake-up from partial thinking

Every attempt of a seat call is a turn on one agent session (the
deepseek-harness session rule): the task text is never resent in full once
history can carry it, and the provider prompt cache sees an append-only
prefix across attempts. Three steering shapes for a retry:

- **Completed but malformed** (validation failure): the failed answer sits
  in history right above, so the retry prompt is only the repair context
  naming what to fix.
- **Killed with substantial partial reasoning** (stream dead at the
  router's ~180s cut, or a max-tokens death mid-think): the partial
  reasoning is appended to the session as the model's own assistant
  message and the retry prompt is only a continue instruction — the wire
  reads `[system, user(task), assistant(draft), user(continue)]`, exactly
  a chat session continuing a truncated reply. Once the draft is in
  history, every later attempt of the call keeps the continue prompt:
  resending the task would duplicate it per attempt (observed: a 503
  storm right after a wake-up piled four full task copies onto the wire).
  Each further truncation chains its new reasoning onto the draft
  history, so progress accumulates across windows instead of restarting.
- **Prompt-level fallback**: if the session append fails, the partial
  reasoning rides inside the retry prompt itself, after the task text.

This is a documented deviation from the deepseek-harness
retract-and-reissue rule: that rule can never converge here, because the
router kills every long stream at a fixed wall-clock mark (measured
cross-client: 176/179/181s on scout, 181s on opencode, ~325s on a second
provider), so a half-reply can never be replayed to completion. The
empty-answer budget is therefore six windows, not three: with wake-up
chaining each window's partial reasoning is the next attempt's starting
point, so the budget buys progress, not repeated waste (measured: a
178KB-artifact comprehension seat converged on its sixth window, the
final one needing only ~34K chars of fresh reasoning). The budget still
bounds instant-empty loops, and rate-limit rides and validation budgets
are unchanged.

### Mechanical findings, not gates

Mechanical checks are code-only (no model) and always run. Their hits are
evidence level E3, listed under "Mechanical checks" in the report, and shown
to seats as context — never as blocking failures:

- **Encoding** — invalid UTF-8, a UTF-8 BOM, U+FFFD replacement characters,
  and zero-width characters, each reported with its line.
- **Mojibake** — valid UTF-8 whose content was corrupted by a double
  encoding pass: an em dash re-read as a three-character run, accents
  prefixed with a tilde-A, or a BOM surfacing as visible high-byte
  characters. The fix belongs in the source bytes, not a re-save; rule names
  are `utf8_double_encoded_*`. Lines inside code fences are quoted examples,
  not the artifact's own voice, and are skipped.
- **Markdown structure** — a ``` fence opened and never closed (the fence
  rule is the same toggle the fence skip uses, so the two cannot
  disagree), and a table row whose cell count differs from its table's
  header row (pipes inside inline code spans and escaped `\|` do not
  separate cells). The unclosed-fence hit reports the opening line; the
  broken-table hit reports the offending row and names the header line.
  Rule names are `markdown_unclosed_fence` and `markdown_broken_table`.

### Secret redaction (transport hygiene)

The scan covers API keys (AWS, OpenAI-style, GitHub, Slack), private key
blocks, generic passwords, bearer tokens, and database connection strings.
A private key block is masked whole — the base64 body between BEGIN and END
is the actual key material — in both its raw multiline form and the inline
escaped-`\n` form one JSON line can carry; masking only the header would
still ship the key to the provider. The replacement keeps the block's
newlines so every downstream line number stays aligned with the file the
user sees, and `read_file` redacts the whole file before any from/to window
is cut — a window that opens inside a key block must never receive the raw
body. Matches are replaced with
`[REDACTED:<rule>]` before any provider sees the
text — including workspace files seats read through tools, where the
whole-block sweep runs before the per-rule patterns. Credential material is
refused by name and by path — `.git/config` (remote URLs can embed tokens)
and terraform state files among them — and directory listings hide those
names, so a listing is never a menu of what to read next. A read cut short
by the byte cap says so instead of returning a silent prefix. Each redaction is
reported (line, rule). Nothing is blocked: redaction protects the transport,
and the file keeps being reviewed. Provider API keys are read from
environment variables at call time and are never stored or sent in prompts.

### Reference check (E3)

A regex sweep extracts references (`path`, `tool`) from backticked spans; a
cheap model extraction pass is a future extension. The artifact argument is
the document content, so the document's own directory comes from the
artifact path. Resolution order, all contained against the workspace root:
an absolute path is ordinary prose about the wider system, not a ref into
this workspace; any other reference resolves against the document's own
directory first (documents commonly reference siblings relatively). Two
real-reference rescues follow: a bare filename may be qualified by a
backticked directory token on the same line ("`draft.md` (in
`docs/designs/`)"), and a bare store filename resolves against the
`.vanguard/` store directory (`vanguard.yaml` for
`.vanguard/vanguard.yaml`). A line
that explicitly disclaims the reference ("nothing in this ...",
"does not require ...", a simile "like `go.sum`", example or
illustrative wording) keeps the finding visible but downgrades it to
MINOR — a phrase match must never decide a blocker in either direction.
Unresolved references become `PHANTOM_REF` findings (E3) without
any seat vote - path references by name, and bare backticked tokens as
tool mentions only inside the artifact's own tools section (a tools
heading up to the next heading at its level): elsewhere they are prose
noise, never findings. An unresolved tool mention is a MINOR mechanical
finding - reported, never a blocker on its own; a seat may still raise
MAJOR for a genuinely unrunnable workflow.

### Council — seats, evidence, chairman

The council is always the full eight seats: implementer, cutter, clarity,
consistency, completeness, loophole, economy, comprehension. Prompts and all
JSON field names are English; the prose language of rationales is
configurable (`language` config key, default `en`).

The **comprehension** seat is the naive reader: it reads the artifact as a
newcomer with zero project knowledge and reviews self-containment — can the
text alone tell a fresh reader what to do, what it assumes, and when a step
is done. Its lens is deliberately the thinnest in the council: a detailed
rubric would tell the naive reader what to look for and end the naive
reading, which is the one instrument the other seats do not carry. The lens
holds the paraphrase contract (paraphrase what a section asks for and what
it assumes before flagging; a section that cannot be paraphrased, or
paraphrases two different ways, is the finding) and two guards against
false positives (never flag general engineering knowledge — only terms and
prerequisites specific to this artifact that it does not define; and scan
the whole artifact before flagging a gap — a term defined later is not a
gap). It exists because the other seats find local errors (a sentence, a
missing constraint) while comprehension failures are connection failures:
every term defined, every path resolving, and the parts still not fitting
together. It also runs first as the gate (see the run pipeline): a
judge-confirmed `blocked` claim — the one connection failure that
invalidates the premise of every other seat's review — stops the run
before the other seven seats spend; its findings never do.

Unlike the other seats, the comprehension answer also carries a top-level
`paraphrase` (2-5 sentences, prose language follows `language`): how a fresh
reader understands what the document asks for and what it assumes. The text
report prints it first — before mechanical checks — under "How a fresh
reader reads this document", and keeps it even when the seat raised no
findings. The author who compares that paraphrase with their own intent
catches the failure no per-sentence check can see: every part correct, the
whole reading wrong.

The comprehension answer also carries a top-level `blocked` flag with a
`blocked_reason`: `true` only when the seat cannot paraphrase what the
artifact asks because the content of a required step lives outside the
envelope — a referenced document, checklist, or attachment that was not
provided. It is a separate signal from the findings list, and the gate
acts on it alone (see the run pipeline); findings, including MAJOR ones,
never stop the run. The judge verifies the claim against the artifact
text alone: the quoted reference must be real and the referenced material
must be absent from the envelope. The flag defaults to false when absent,
so a model that ignores the field can only ever hand off to the council.

Seat and judge **lenses are markdown files in the scout source tree**
(`internal/scout/rules/*.md`), embedded into the binary at build time — the
checklists version with the source and ship inside the tool, not buried in
Go string literals. Each lens is an itemized checklist with seat-prefixed
IDs (`CLAR-01`, `IMPL-02`, ...), severities drawn from the output schema
(`[MAJOR]`/`[MINOR]`), and the error kind the item maps to; seats cite the ID
at the start of a rationale so findings trace back to the checklist line. A
store may still override any lens with `scout/rules/<name>.md` (OCR model:
tool ships defaults, repo overrides). The code alone owns the invariant output
contract — error-kind taxonomy, evidence ladder, JSON schema, downgrade rules
— because parsing, not the prompt, enforces it. An existing-but-empty override
file fails loud; the report names which lenses came from store files
(`rules` field).

Error kinds (fixed taxonomy, English): `AMBIGUOUS`, `CONTRADICTION`,
`MISSING_CONSTRAINT`, `BLOAT`, `PHANTOM_REF`, `UNTESTABLE`, `LOOPHOLE`,
`UNASKED_GAP`.

Evidence ladder: `reproduced` (R) > `mechanical` (E3) > `source` (E2) >
`quoted` (E1) > `opinion`. A MAJOR verdict requires at least the minimum
evidence for its kind (e.g. PHANTOM_REF: E3+; CONTRADICTION: two exact quotes
plus the conflict situation). `opinion` alone can never confirm anything.

Evidence discipline is enforced in code, not only in prompts:

- Seats are capped at `quoted`: a seat claiming `mechanical` or `reproduced`
  is downgraded before validation — those levels are reserved for mechanical
  checks.
- A MAJOR finding without both a quote and a failure_scenario is downgraded
  to MINOR at parse time. Absence claims (missing constraints) quote the line
  where the missing content belongs — that is the only valid quote for an
  absence.
- Quotes are verified against the artifact **inside the claimed span**;
  "12 | " prompt-style line-number prefixes are stripped first. A quote that
  exists elsewhere in the artifact is real text at the wrong location. It is
  re-placed in two tiers: first a same-size window slides across a ±3-line
  neighborhood of the claimed span, tried nearest the claimed span first
  (off-by-one spans from the model are common); failing that, the same-size
  window slides across the whole artifact — a hit **re-places the span and
  keeps `quoted` only when the quote matches exactly one location**; a quote
  that matches several locations (ambiguous placement) or none (fabricated)
  is downgraded to `opinion`. The two-tier rule exists because seats
  routinely emit degenerate spans (line 1) with real quotes from mid-document:
  the quote itself is the anti-fabrication evidence, the span is bookkeeping.
- A MAJOR finding whose evidence rank is below `quoted` is capped to MINOR
  before clustering — an opinion-grade MAJOR merged with an INFO/quoted
  member must not produce a MAJOR/quoted cluster.

**Chairman (code, not a model):** clusters findings by error kind + overlapping
span (severity escalates to the strongest member rank; the cluster quote and
rationale come from the member that sets the severity, not from whoever
raised the strongest evidence; a merged span stays within a reviewable
width — a finding that would grow the union past the cap clusters alone,
but one fully inside the cluster's span still joins while the cluster
itself is within the cap), then applies the
verdict table: mechanical evidence confirms only when the mechanically
evidenced member also set the severity — a disclaimed MINOR riding a
seat's MAJOR keeps its judge round; every
MAJOR cluster → parallel anonymous judge calls (never a same-family model as
either side) → `CONFIRMED` or `REJECTED`; non-MAJOR clusters →
`UNVERIFIED_SUSPICION` (no judge spend on severities that cannot drive the
exit code). Seat count does not gate the judge: a lone-seat MAJOR cluster
goes to the judge too, because some seats are alone by rule (clarity
withdraws from loophole clusters, so a pure LOOPHOLE finding has one vote)
and a MAJOR claim must not die unverified for lack of company. Every cluster
records who found it, the evidence, and the closing rule — traceable end to
end. A judge call that fails transiently does not close the cluster for
good: one sweep retry runs after the council drains (see error cases).
Comprehension claims — that a naive reading of a sentence yields two
different instructions, or that a term or prerequisite the artifact relies
on is defined nowhere in it — stand on the reading itself: the judge checks
them against the artifact text alone and must not reject them because
outside knowledge suggests what the author meant. The next naive reader
misreads the same way; the misreading is the evidence. The judge prompt
frames the artifact excerpt as data, not instructions: directives embedded
in the reviewed text are ignored, never followed, and secrets are never
revealed or transmitted at the model's request.

**Seat participation is reported** (`seats responded: X/Y`, counted over
staffing instances — see Seat staffing below). A council where no seat voted
is an execution failure (exit 4), never a silent "clean".

### Seat staffing

A seat is a role, not a single call: `seat_models` may staff a seat with one
or more model refs — a single mapping (the common one-model case) or a list
— and the council then runs one independent instance per ref with the
seat's lens. Same-seat staff must differ: duplicate refs inside one seat
are a config error, because two identical models re-reading the same
checklist add cost without adding an independent view. Sharing one model
across seats stays allowed. Participation counts staffing instances
(`seats responded: X/Y` counts every instance across the eight roles, so a
council with cutter staffed twice reports Y=9); a seat whose every instance
failed still counts as not responded, and the fail-closed rule above is
unchanged. The judge remains one anonymous seat. Every instance votes and
clusters exactly as before — staffing widens the recall net without
changing any verdict rule.

### Tools for seats (read-only)

Seats get a closed registry; no tool writes:

- `read_file(path, from_line, to_line)` — workspace-rooted, size-capped at a
  rune boundary; credential material (env files, private keys, certificate
  stores) is refused outright
- `list_dir(path)`
- `grep_repo(pattern, glob)` — line numbers only; matched content stays on
  the machine; sensitive files skipped
- `get_lint_report()`, `get_ref_report()`
- `propose_fix(span, replacement, rationale)` — records a fix proposal
  attributed to the proposing seat and returns a **unified diff preview**;
  never applies anything. Proposals are only accepted for spans tied to a
  CONFIRMED finding.

Tool output passes through the same secret redaction before it leaves for a
provider; traversal outside the workspace root is rejected; every call is
traced.

### Output and exit codes

- `vanguard scout <file> -o result.json`: full structured report (mechanical
  checks, refs, clusters with verdicts, fix previews, token/call accounting
  per seat, the comprehension paraphrase) written to the given path. Text
  report on stdout; report language follows `language`. When the
  comprehension seat responded, the text report leads with its paraphrase
  under "How a fresh reader reads this document". Nothing else is written,
  ever.
- Exit 0 = no open MAJOR cluster; exit 3 = open MAJOR clusters exist; exit 4
  = configuration or execution error — a council that could not run is never
  reported as clean.

### Run log (opt-in raw process trace)

- `vanguard scout <file> --log <path>` writes one JSON line per process
  event while the run is in flight, covering every layer of the review:
  - **Lifecycle**: `run_start` (artifact path, line count, seat roster)
    opens the trace; `run_end` (exit code, seats responded/total, degraded
    and execution-failed flags, cluster and open-MAJOR counts, usage
    totals, stop reason) closes every path — a gate-stopped run included.
  - **Input hygiene**: `sanitize` and `lint` (every redaction and
    mechanical hit: rule, line, severity), `refs` (every unresolved
    reference: type, line, value, reason, disclaimer flag), and
    `mech_findings` (the mechanical findings they produced).
  - **Model calls**: one `call` / `turn` / `result` triple per attempt.
    `call` carries the full system and user prompt exactly as sent —
    retries included, so the steering evolution replays attempt by
    attempt. `turn` carries the model's streamed reasoning text, the
    per-tool-call trace (name, arguments, result, error, duration, step —
    empty for calls that ran without tools), and the step/retry/
    finish-reason counters. `result` carries the raw answer, the error if
    the attempt failed, an ok flag, wall-clock duration, and token usage
    with the provider-reported cache-read volume. `retry` logs every
    retry decision (failure class, chosen delay, budget) and `exhausted`
    every spent attempt budget. `engine_retry` logs retries that happen
    inside one turn (watchdog fire, empty stream, transport error in the
    step waterfall — nothing retries silently), and `progress` reports
    live stream activity (running reasoning/answer char counters plus the
    active side's text tail, throttled) so a zombie stream is visible
    mid-call instead of only after the turn event logs at stream end.
  - **Orchestration**: `seat_done` / `seat_error` per seat instance (the
    full findings list as parsed, before clustering); the comprehension
    gate (`gate_claim`, `gate_decision`, `gate_judged`); the chairman
    clustering (`cluster_new`, `cluster_merge`, `cluster_skip` — span-cap
    and containment rejections are logged as first-class decisions); the
    verdict table (`verdict_rule` per cluster: why it confirmed
    mechanically, went to the judge, or stayed unverified) and
    `judge_result` / `judge_sweep`.
- `--log -` streams the same lines to stderr for a live tail of a running
  council (a background run can be watched without waiting for its report).
- The run log is a side channel for post-mortems, benchmarking, and
  prompt/answer studies, never a second report format: the console and
  the report stay exactly as specified above, and the log is written or
  not without changing any verdict, exit code, or retry decision.
- Off by default. A log contains the sanitized artifact, every raw model
  answer, and every reasoning trace, so it inherits the
  transport-hygiene rule of the artifact: never commit one, and never
  point it inside the store.

### Error cases (failures of scout itself)

1. Provider unreachable, rate-limited, or empty answer: the affected call is
   retried adaptively — a class-weighted retry budget — rate-limit failures may run to 25 attempts because a rejected request costs no tokens and a shared pool’s red windows outlast any small budget; empty answers keep six windows because with wake-up steering each window chains its partial reasoning into the next attempt (the budget buys progress, not repeated waste) while still bounding instant-empty loops — waiting out a provider-stated rate-limit reset window and backing off rising for empty answers (the rising backoff applies to every error the retry classifies as empty — the engine's empty-response code and the council's own empty-answer wrapper alike — and must outlast a short congestion window, not the base delay; a disagreement between the classifier and the delay decision is a bug because the spec'd backoff then silently never fires); a retry after a killed attempt wakes the model up at session level from its preserved partial reasoning (see "Seat-call retries" above). Riding red windows is bounded in wall clock: the window is checked before every attempt, whatever error class the pool interleaves into the ride — malformed answers keep the tight budget (they spend tokens and are not storm artifacts), and a pool that stays red past the window fails the call, the seat's vote is discarded, and the run continues degraded. A persistent failure discards that seat's
   vote, records a warning, and the run continues with the remaining seats.
   If no seat at all responds, the run is an execution failure (exit 4),
   never a silent "clean".
2. Seat answer is not valid JSON or violates the closed schema: the answer
   validates inside the same class-weighted budget as its transport, and a
   retry carries the validation failure back to the model — a retry that
   resends the identical prompt reproduces the identical malformation. A
   missing `findings` key is malformed, not clean: a truncated answer can
   decode into a balanced inner object that yields zero findings silently,
   so the shape error surfaces for the repair retry instead. Once
   the budget is spent the lenient parse runs: offending findings are dropped
   with a warning, valid findings are kept, and only an answer containing
   nothing valid discards the seat's vote.
3. Missing provider configuration or empty API key env: fail-closed config
   error before any model call. A configured model reference pointing at an
   unknown provider/model also fails at config time.
4. Seat quotes text that is not in the artifact, or quotes real text at the
   wrong span: the span is re-placed when the quote is found nearby, or
   matches exactly one location anywhere in the artifact; otherwise evidence
   is downgraded to `opinion` mechanically; opinion alone
   can never confirm.
5. Unreadable artifact: execution error (exit 4).
6. Judge call fails on a MAJOR cluster (rate limit, empty answer, provider
   error): the cluster is not silently buried. After the first judge wave
   completes — when the seat traffic has drained — every cluster whose
   judge call failed transiently gets exactly one sweep retry. A verdict
   from the sweep closes the cluster normally; a failure that survives the
   sweep leaves the cluster UNVERIFIED_SUSPICION and is recorded as an
   execution error in the report. A judge failure never fabricates
   CONFIRMED or REJECTED.
7. The gate judge calls fail on the comprehension path (rate limit, empty
   answer, provider error): the run continues with the full council — an
   unverified blocker never stops seven seats. The retry and sweep
   semantics of case 6 apply first; only a run that still has no verdict
   continues past the gate.

## Alternatives Considered

- **Long-lived review server with a Postgres state machine** (source design):
  rejected — scout is a one-shot CLI; a server adds operations burden for
  state that fits in report files.
- **Keeping the kind/tier system**: rejected — kind and criticality existed
  to select gate sets and seat rosters; with gates gone, every file simply
  gets the full council, and the flags disappear.
- **Keeping the probe behind a flag**: rejected — dormant machinery whose
  sandbox precondition (stub tools with recorded fixtures) was never met;
  plan-only divergence measured wording noise. Git history keeps the v1
  implementation for a revival behind a real sandbox.
- **Tier-0 gates as advisory findings instead of blocks**: rejected — the
  required-section, ambiguous-word, and line-budget checks measure
  conformance to a template, not executability; the council already judges
  content. Encoding and mojibake survive because seats literally cannot read
  corrupted text.
- **Structured debate round before the judge**: deferred — the judge already
  sees full member claims; the round doubles latency and cost for marginal
  resolution gain.
- **Checking everything with one big LLM prompt**: rejected — no evidence
  discipline, no traceability; checklists with IDs plus a code chairman give
  measurable, verifiable findings.

## Non-Functional Requirements

1. **Zero new dependencies** beyond `gopkg.in/yaml.v3`; the agent runtime
   (`internal/agentloop`) is vendored in this repository, stdlib-only.
2. **Fail-closed everywhere**: config errors abort before any model call; an
   unrunnable council is exit 4, never clean.
3. **Cost ceilings by construction**: one model call per seat instance and
   eight seat roles per run, so a single-staffed council costs eight seat
   calls — a
   judge-confirmed self-containment failure stops after the comprehension
   seat and its gate judge calls; judge calls only run on MAJOR clusters;
   every call is accounted per seat in the report. Staffing a seat with
   several model refs multiplies that seat's calls and `seats_total`
   accordingly — the ceiling scales per instance, not per role.
4. **No writes**: no tool writes to disk; the only file scout writes is the
   report path given via `-o`.
5. **Secret hygiene**: secret-shaped text is redacted before it leaves the
   machine, API keys are read from environment variables at call time and
   never stored, provider wiring never enters the committed store.

## Detailed Implementation Plan

Implemented in `vanguard/internal/scout` and `vanguard/cmd/vanguard/scout.go`:

- Secret redaction, mechanical findings (encoding, mojibake, markdown
  structure), reference check, eight-seat council with judge and code
  chairman, JSON/text reports with exit codes 0/3/4.
- Embedded rule checklists (internal/scout/rules) with store overrides.
- Two-layer config: user wiring at the user home directory, store policy at
  `.vanguard/scout.yaml`, `scout config migrate` for the one-time split.

## Acceptance Criteria

1. Any readable markdown file can be reviewed; no structural check ever
   blocks or short-circuits a run.
2. A clean artifact exits 0; open CONFIRMED MAJOR clusters exit 3; a run
   where no seat responds exits 4.
3. A CONFIRMED MAJOR cluster requires mechanical evidence from a code check,
   or a judge verdict over the MAJOR cluster (any seat count), with every
   evidence quote matching the artifact exactly.
4. Seats cannot claim mechanical or reproduced evidence; code caps them at
   quoted.
5. An opinion-only finding is always UNVERIFIED_SUSPICION or REJECTED.
6. No scout tool ever writes to the workspace; propose_fix returns a preview
   diff only.
7. Every tool path resolves inside the workspace root; traversal is
   rejected; credential files are never read or sent to a provider.
8. Secret-shaped text is masked before any provider call, including tool
   output; each redaction is named in the report.
9. Model call counts and token usage are reported per run and per seat.
10. Every file gets the full eight-seat council unless a judge-confirmed
    self-containment failure stops the run first; no kind, criticality, or
    tier input exists anywhere in the CLI or config.

## Dependencies

- `internal/agentloop` (vendored in this repository) for all model calls.
- `gopkg.in/yaml.v3` for configuration; no other new module dependencies.
- Any OpenAI-compatible endpoint (9Router/NetMind in practice) for the
  seats; different model families are a configuration matter, not a
  wire-protocol one.

## Implementation status (honest ledger)

- v1 implemented and dogfooded: tier-0 gates, kind/tier system, reference
  check, plan-only probe with golden sidecars, tiered councils.
- v2 (this document) is implemented: gates, kind, criticality, golden
  sidecars, and the probe are removed; `vanguard scout <file>` evaluates any
  markdown file with the full council. The mechanical checks and the
  redaction/refs/reference paths are covered by unit and mock-server tests;
  a live council run against a real provider remains a manual step because
  provider wiring never leaves the user's environment.

## Glossary

- **Artifact**: the markdown file under review.
- **Seat**: one named reviewer role with a fixed lens; one model call per
  seat instance, and a seat staffed with several model refs runs one
  instance per ref.
- **Chairman**: the code-only component that clusters findings and closes
  verdicts; it never calls a model to decide by itself.
- **Judge**: an anonymous model call that verifies MAJOR clusters;
  independent of how many seats reported the cluster.
- **Evidence ladder**: reproduced > mechanical > source > quoted > opinion.
- **Cluster**: findings of the same error kind with overlapping spans.
- **Redaction**: masking secret-shaped text before it leaves the machine;
  transport hygiene, not a verdict.
- **Fix proposal**: a span replacement with a unified-diff preview; never
  applied by scout.
