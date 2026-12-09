---
id: command-surface
schema: package-contract
watches:
  paths:
    - "vanguard/cmd/**/*.go"
  review_after: 30d
---

# command-surface — Command Surface

Cobra wiring for init, check, observe, and scout. The CLI locates the
store, maps flags onto the engine's Selection and ObserveRequest, renders
the envelope, and exits with the composed exit bits. Check and observe
logic lives in internal/check; scout logic lives in internal/scout; this
package is wiring only.

## Interface

- `vanguard init` — scaffolds `.vanguard/` (store, docs/, schemas/, default
  vanguard.yaml, empty vanguard.lock); refuses to overwrite an existing store
  [main.go:initCmd].
- `vanguard check [doc-id]` — mode precedence: `--from` → range, `--path` →
  path, positional id → doc, else all [main.go:checkCmd].
- `vanguard observe <doc-id>` — the only lockfile-mutating command; flags
  `--all` (guarded bootstrap hatch), `--prune` (standalone), `--at`
  (RFC3339), `--format`, `--no-color` [main.go:observeCmd].
- `emit(engine, env, format, output)` — renders to `--output` or stdout,
  then exits with `env.ExitBits` when non-zero [main.go:emit].
- `resolvePathArg(targetDir, arg)` — resolves the `--path` argument against
  the target root: absolute paths must land inside it, `..` segments
  rejected; reports whether the path is a directory [main.go:resolvePathArg].
- `vanguard scout <file>` — council review of one markdown file; never
  edits artifacts. Flags `--format` (text|json), `--output`, and the
  opt-in `--log <path>` (`-` = stderr) writing the raw JSON-lines run
  log without changing any verdict; exits 0 clean, 3 on open MAJOR
  clusters, 4 when the council could not run (config incomplete,
  artifact unreadable) — never a generic cobra exit 1 [scout.go:scoutCmd].
- `vanguard scout config` — manages scout wiring: `provider add|list|remove`
  (API keys stay in env vars), `model set|add|clear` (seats and the judge),
  and `migrate` (one-time move of LLM wiring to ~/.vanguard/scout.yaml)
  [scout.go:scoutConfigCmd].
- `cmd/probe` — a standalone diagnostic binary, outside the cobra CLI and
  not part of the released command surface: drives the real streamer loop
  or a raw SSE read against `PROBE_ENDPOINT` (endpoint and key from the
  environment, never the source tree), printing per-chunk timing and
  finish state [probe/main.go:main].

## Invariants

- `--now` and `--at` must parse as RFC3339 or the command errors
  [main.go:checkCmd, main.go:observeCmd].
- `--strict` combined with `--from`/`--to` is a usage error
  [main.go:checkCmd].
- `--max-recovery-walk` (default 1000) is parsed into both the engine's
  `Options.MaxRecoveryWalk` and the run's `Selection.MaxRecoveryWalk`
  [main.go:checkCmd]; it bounds the anchor recovery walk.
- `--fail-on-affected` sets exit bit 32 when affected_in_range is non-empty
  (range mode only) [main.go:checkCmd].
- `--run-bindings` executes the allowlisted bindings for documents in scope;
  combined with `--from`/`--to` (range mode) it is a usage error, not a
  silent ignore [main.go:checkCmd].
- `--format` accepts text, pretty, json, or yaml; `--no-color` strips ANSI
  from the pretty rendering (the `NO_COLOR` environment convention works
  too) and is read inside RunE so it takes effect on every invocation
  [main.go:checkCmd].
- Bare `observe` (no id, no `--all`, no `--prune`) is refused by the engine
  as a usage error [main.go:observeCmd].
- `findStore` walks upward to the filesystem root and errors with "run
  vanguard init first" [main.go:findStore].
- The process exit code is the envelope's exit bits [main.go:emit].

## Side effects

init creates the store directories and writes vanguard.yaml, an empty
vanguard.lock, and schemas/document.schema.json [main.go:initCmd]; emit
writes the output file or stdout and may exit the process [main.go:emit].

## Verification

Check and observe are covered indirectly by the engine-level end-to-end
tests in internal/check (check_test.go) driving the same entry points;
the CLI adds flag parsing and store discovery on top. scout carries its
own unit tests (scout_test.go) for the model-ref parsing.
