---
id: check-engine
schema: package-contract
watches:
  paths:
    - "vanguard/internal/check/**/*.go"
  review_after: 30d
---

# check — The Engine Core

Two-phase check (structure fails closed during discovery, then per-document
freshness over the document, clock, and paths axes), the observe attestation
engine (the only lockfile-mutating path), binding execution, and the output
contract. All check modes (all/doc/path/range) plus observe emit one envelope
that is identical in JSON and YAML, with exit bits composing by OR. Since
0.4.0 the engine instantiates providers per role: a store provider (the
repository containing `.vanguard`) answers the document-side observe
preconditions, and one target provider per named target answers every
staleness question — a document bound to a named target is evaluated entirely
against its own target's provider [engine.go:Load, check.go:ProvFor].

## Interface

- `Load(storeDir, Options)` — reads config, target, providers (git with hash
  fallback, per role), discovery, and the lock; a missing lock is an empty
  in-memory lock with `LockSeen=false`, a corrupt one is fatal
  [engine.go:Load]. Named targets from the `targets:` map open one provider
  each; a declared target path that does not exist is a fatal at load, a
  frontmatter naming an unknown target is fatal at discovery, and a lock
  entry naming an unconfigured target is fatal at load [engine.go:Load].
  Since 0.4.2 discovery spans the primary root plus declared `doc_roots`:
  `resolveDocRoots` validates each additional root fail-closed (missing
  directory, store overlap in either direction, nested roots, and
  `doc_roots` on a store outside any repository are fatals), and every
  document discovered at an additional root is excluded from every watch
  scope, scope hash, dirty set, and attribution of providers rooted at the
  store's repository [engine.go:resolveDocRoots, engine.go:applyExclusions].
  Load is also the structure gate: a document without `schema:` is fatal,
  `none` opts out explicitly, any other name must resolve to a schema file
  (missing, corrupt, or regex-invalid is fatal), a profile declaring
  `max_depth` below 0 or above the 32 cap is fatal, and its x-vanguard
  violations land in `StructureViolations` [engine.go:Load].
- `Check(Selection) (*Result, error)` — dispatches to checkAll/checkDoc/
  checkPath/checkRange; unknown mode is a usage error [check.go:Check].
- `Observe(ObserveRequest) (*Result, error)` - attests documents; per-document
  refusals; a compare-and-swap conflict aborts the whole run with no partial
  write, and so does an unreadable git state on the write path: a HeadState
  error refuses every document of that target with the fatal bit and writes
  nothing [observe.go:Observe]. `Prune` on the request is a standalone gc pass
  that drops lock entries for ids no longer in discovery and refuses to
  combine with a doc id or `--all` [observe.go:prune].
- `Result{Envelope, Fatals, Refusals}` — one run's envelope plus run-level
  reports [check.go:Result]; `Selection` names the run [check.go:Selection],
  `ObserveRequest` the attestation [observe.go:ObserveRequest].
- Exit bits (compose by OR): fatal=1, stale=2, dirty=4, gaps=8 (`--strict`
  only), binding_failed=16, affected_in_range=32 [envelope.go:BitStale].
- `ApplyBindings(env)` / `RunBindings(docID, target, names)` — pending
  notation for referenced-but-not-run bindings; direct-argv execution of
  allowlisted commands, exit code is the only decision input; `cwd: target`
  resolves to the document's own target root
  [bindings.go:RunBindings, check.go:ApplyBindings].
- `Render(env, format)` — json, yaml, text, or pretty; pretty collapses to
  the text rendering when stdout is piped or NoColor is set; unknown format
  is a usage error [render.go:Render].
- `Envelope` — mode, schema, exit_bits, documents[], unwatched[],
  unobserved[], affected_in_range[], lock_lost, warnings[], hints[], lock,
  refused[], pruned[] [envelope.go:Envelope].

## Invariants

- Freshness precedence: stale (any axis) over dirty (uncommitted churn only)
  over fresh; a dirty-query error is never fresh — it reports stale with a
  `dirty-query` violation on the document [check.go:evaluateObserved].
- A dirty document carries its what and its next command on the envelope:
  `changed_paths` names the churned files and the document hints name the
  recovery (`commit or stash ... then re-run check`) — a machine consumer
  never needs a second observe run to locate the churn [check.go:checkDoc].
- The paths axis is the net-state rule: the scope hash at HEAD against the
  lock; history is attribution only, and attribution is reported on the
  fresh net-state too (A->B->A is fresh with the introducing commits
  named) [check.go:gitPathsAxis].
- A git query failure inside the paths axis (HEAD or scope-hash read) never
  masquerades as a watch trigger: it reports stale with a `paths-query`
  violation and its own recovery hint, and the commit-hunt advice is
  suppressed — the same contract the dirty-query error enforces
  [check.go:gitPathsAxis].
- Anchor attribution follows three paths — reachable, recovered within the
  bound (default 1000), orphaned [check.go:gitPathsAxis].
- Gap categories (unobserved, unwatched) set no bit by default; `--strict`
  elevates them to bit 8 [check.go:checkAll].
- Lock-lost: absent lockfile with every document unobserved sets bit 2 in all
  mode only [engine.go:lockLost].
- Attestation monotonicity: a timestamp before the previous observed_at is
  refused; an `--at` beyond clock_skew_tolerance in the future is refused
  [observe.go:attest].
- Observe preconditions, split by provider role since 0.4.0: the store
  provider answers document committed and document clean (a decoupled store
  asks its own repository — the v1 engine asked the target and refused
  forever; since 0.4.2 an additional-root document is addressed at its
  repository-relative path [observe.go:attest]); the document's target
  provider answers HEAD exists, no merge or
  rebase in progress (a mid-merge target refuses the documents bound to it —
  attesting over an unstable worktree would launder it), watch scope
  dirty-free, non-empty scope — each refusal carries its reason and hint;
  dirty scope refusals also name the offending paths; a detached HEAD warns
  but proceeds; a document violating its declared schema is refused
  (attesting garbage would launder it into fresh) [observe.go:attest]. Every
  git query on this write path fails closed: a HeadState error refuses all
  documents of that target with the fatal bit ("IO failure") and aborts the
  run before any write, and a store-provider FileStatus error refuses the
  document the same way — a git failure never skips its precondition and
  attests into the unknown [observe.go:Observe, observe.go:attest].
- Structure violations surface per document as {rule, file, line, message}
  with rules structure_missing_section, structure_section_order,
  structure_duplicate_section, structure_missing_citation,
  structure_schema_format_mismatch, structure_max_depth, and always set the
  fatal bit [check.go:applyStructure].
- `--all` attests only the currently unobserved set, never stale documents
  [observe.go:Observe].
- Bindings never interpolate a shell and their results never become
  staleness [bindings.go:RunBindings].
- Envelope arrays are sorted by id bytes [check.go:sortDocs].

## Side effects

Mutates and writes `vanguard.lock` via `lockfile.Save` (the only mutating
path) [observe.go:Observe]; executes allowlisted binding commands with
VANGUARD_TARGET/VANGUARD_DOC/VANGUARD_STORE in the environment
[bindings.go:RunBindings]; prints the provenance line to stderr
[check.go:ApplyBindings].

## Verification

Initless check, observe-then-fresh, code churn, document edit, dirty vs
stale, observe refusals, lock-lost, review_after, strict gaps, path reverse
lookup, lock-free range mode, the JSON envelope shape, the schema
enforcement vectors (missing/unknown/corrupt schema fatal, violations as
fatal bit plus per-document findings, refusal at observe, compliant docs
clean), and the 0.4.0 multi-target suite (decoupled two-repo lifecycle,
uncommitted-document refusal via the store provider, git + hash targets
side by side, primary-target lock byte-identity, fatal vectors for unknown
target names / missing target paths / lock entries outliving a rename),
and the fail-closed vectors (a deleted tracked file as churn, the
HeadState and FileStatus IO-failure refusals, a dirty-query reported stale)
[check_test.go, multi_target_test.go].
