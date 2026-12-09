---
id: vanguard-engine
schema: none
watches:
  paths:
    - "vanguard/**/*.go"
---

# The vanguard Engine

The Go module under `vanguard/` implements the design in `docs/designs/vanguard.md`
as a single binary. This document is the store-level map of what is implemented;
the design canon stays authoritative.

## Layout

- `cmd/vanguard` — the CLI surface: init, check, observe, and scout,
  wired with cobra.
  Package contracts live in `engine/` beside this document — one per
  subsystem, each bound by `schema: package-contract` in its frontmatter:
  [hashnorm](engine/hashnorm.md), [pathmatch](engine/pathmatch.md),
  [scope](engine/scope.md), [duration](engine/duration.md),
  [config](engine/config.md), [docmodel](engine/docmodel.md),
  [lockfile](engine/lockfile.md), [provider](engine/provider.md),
  [structure](engine/structure.md), [check](engine/check-engine.md), and the
  [command surface](engine/command-surface.md).
- `.vanguard/schemas/` holds the binding contracts: `document.schema.json`
  (the engine fields of every store document), `package-contract.schema.json`
  (structure of the engine/ contracts), `envelope-v1.schema.json` (the output
  envelope), `criteria-tree.schema.json` (the quality criteria tree),
  `quality-result.schema.json` (scorecard entries), and
  `design-canon.schema.json` (the design mirror).
- The quality artifacts live under `quality/`: the criteria tree and the
  scorecard; the quality plan itself lives beside this document
  ([quality-plan](quality-plan.md)); the rollout plan is
  [rollout-plan](rollout-plan.md).
- `cmd/probe` — a standalone diagnostic binary (not cobra wiring): drives
  the real streamer loop or a raw SSE read against `PROBE_ENDPOINT`,
  printing per-chunk timing and finish state; the instrument that located
  the router's ~180s stream kill [probe/main.go:main].
- `internal/hashnorm` — the normalization pipeline: binary detection on the
  first 8 KiB, BOM strip, CR fold, trailing-LF strip, streaming, no Unicode
  canonization. All eight mandatory vectors have tests.
- `internal/pathmatch` — the closed glob syntax: one-level brace expansion,
  normalization, classification into subtree, enumerated, and repository-wide
  strategies, the segment matcher, and the check --path decision procedure
  with all eleven mandatory vectors.
- `internal/scope` - the scope-hash formulas: the sorted entry-list hash, the
  multi-glob combination, and the store-exclusion filters.
- `internal/structure` - declared-schema enforcement: required sections,
  order, duplicates, citation-pattern bullets (one claim per bullet across
  its wrapped lines), format mismatch, and the declared max_depth heading
  bound (load-time validation cap 32); contracts load from the top level or
  one combinator branch, code fences are invisible to every rule, and the
  gate is wired fail-closed at load [engine.go].
- `internal/duration` — the review_after grammar (h, d, w, mo, y; a bare
  integer means days) plus Go-duration tunables.
- `internal/config` — strict vanguard.yaml loading: unknown keys, anchors,
  aliases, and merge keys are fatal; discovery globs cannot escape docs;
  named targets (`targets:` map) declare additional watch roots with the
  shared id grammar; `doc_roots` (0.4.2) declares additional document
  discovery roots with grammar-level path validation.
- `internal/docmodel` — engine-field extraction for markdown, json, yaml, and
  the dsl leading comment block; lexicographic discovery per root with
  fail-closed parse and id rules, `DiscoverAll` (0.4.2) spanning the
  primary root plus declared `doc_roots` under one id namespace; the
  optional `target:` key binds a document to one named target.
- `internal/lockfile` — canonical lockfile serialization (sorted ids, fixed
  field order), forward-compatible unknown fields, trailing data after
  the lock object rejected as corruption, compare-and-swap writes;
  entries carry an optional `target` field (omitted = primary, zero-migration
  both directions).
- `internal/provider` — the git provider over go-git (tree OIDs, reachability,
  bounded recovery, chronological range attribution that stops at the
  anchor's reachable set) and the hash provider over plain directories;
  dirty detection spawns no process — go-git status supplies the candidate
  set only; modified candidates are confirmed by comparing worktree bytes
  against the HEAD blob over the hashnorm pipeline, while untracked files
  and deleted tracked files are churn outright (a deletion has no worktree
  bytes to compare), so `core.autocrlf` renormalization
  cannot report phantom churn; within a run HEAD, the head tree, the
  status scan, the attribution baselines, anchor-reachability answers, and
  per-commit changed-path sets are captured once per target and shared by
  every document (canon: "Memoization within a run", extended by the
  per-answer history caches); since 0.4.2 discovered-document paths are
  excluded from every scope hash, dirty set, and attribution.
- `internal/check` — the two-phase check engine, the observe attestation
  engine, bindings, the text and pretty renderers, and the output contract.
  Since 0.4.0 the engine splits providers by role: a store provider (the
  repository containing `.vanguard`) answers the document-side observe
  preconditions, and one target provider per named target answers every
  staleness question — a store may live outside the repositories it watches
  and attest N targets, each with or without git. Since 0.4.2 discovery
  spans additional `doc_roots` roots, validated fail-closed at load, with
  every additional-root document excluded from every watch scope.
- `internal/scout` — the council reviewer behind `vanguard scout`: seat
  staffing over OpenAI-compatible providers, mechanical lint gates, the
  comprehension gate (the seat runs alone first; a judge-confirmed
  blocked claim stops the run before the council spends tokens, exit 3,
  while findings — MAJOR included — never stop it),
  chairman clustering with judge verdicts, and the text/json report with
  the design exit codes 0/3/4. Hardened against red-team findings: PEM and
  PGP key
  blocks are redacted whole (inline escaped-`\n` forms and truncated
  bodies included, tool output
  included), references resolve against the artifact's own directory with
  same-line disclaimers honored, quote spans are re-placed within a small
  window, then by a unique whole-artifact location, before a downgrade,
  and the judge prompt frames the artifact as
  data, not instructions. Retry steering is session-level: one agent
  session spans every attempt of a call; a killed attempt's partial
  reasoning is appended to the history as the model's own assistant
  message and the retry prompt is only a continue instruction
  (`AppendAssistantDraft` + wake-up steering), a documented deviation
  from the deepseek-harness retract-and-reissue rule, which cannot
  converge under a hard per-stream kill; the empty-answer budget is six
  windows because each window now carries progress. The opt-in `--log`
  run trace (internal/scout runlog.go) records every model call attempt —
  prompt, raw answer, error, duration, usage with cache-read accounting —
  plus engine-internal retries and live stream progress, as JSON lines,
  optionally mirrored to stderr as human-readable lines by the console
  tee; none of it changes any verdict.
  Specified by [scout](design/scout.md),
  not by a package contract.
- `internal/agentloop` — the tool-calling loop the scout seats run on:
  sessions, streaming, retries, and the tool surface. Model calls always
  carry an explicit, generous `max_tokens` ceiling (default 32768, the
  deepseek-harness catalog default) — the field is never omitted, because
  a request without it lets the provider apply its own, often much lower,
  default: a reasoning model then spends that whole ceiling on invisible
  reasoning and finishes with an empty visible answer. The ceiling is a
  floor against provider defaults, not a budget: callers may raise it per
  request, and the loop never applies a low fixed budget (a fixed low
  ceiling truncated reasoning models mid-JSON or returned an empty visible
  answer on long documents). Streaming is single-transport: an empty
  completion is never rescued by a second `stream=false` wire, whose
  response headers arrive only after the whole generation. The idle
  watchdog measures semantic progress — parsed deltas with real payload —
  never raw bytes, so a router dribbling SSE keep-alives cannot pin an
  attempt. Usage accounting surfaces provider prompt-cache reads
  (`prompt_tokens_details.cached_tokens`). Session persistence
  follows the deepseek-harness contract: appends must continue the stored
  log contiguously and are rejected as a whole otherwise; nothing is
  dropped by seq, and a header never materializes without events;
  `AppendAssistantDraft` commits an assistant text message into a named
  session — the driver's wake-up steering after a killed stream.

## Guarantees already guarded by tests

- The net-state rule decides staleness from the scope hash at HEAD; history
  is attribution only.
- Observe is the only lock writer, with per-document refusals, monotonic
  observed_at, the skew guard, fail-closed refusal when a git state
  query errors, and an atomic compare-and-swap write whose ownership
  fence aborts a stolen-token writer before the rename.
- In the agent loop, a turn queued behind a running one is rejected
  when a session reset lands first: ResetSession bumps an epoch on the
  agent and queued turns from before the reset abort instead of running
  on the deleted session and resurrecting it with their final persist.
- Exit bits compose by OR: 1 fatal, 2 stale, 4 dirty, 8 gaps under strict,
  16 binding failed, 32 affected in range.

## Not yet implemented

Provisioning (install), goldmark-AST structure rules, JSON Schema 2020-12
enforcement for json/yaml documents, and the full anchor-recovery surface
are later milestones of the plan; the x-vanguard markdown structure rules
(required sections, order, duplicates, citation patterns) are implemented
today and enforced fail-closed at load. This document updates as they land.
