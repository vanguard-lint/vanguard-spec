# Fixture: acme-ledger

A fictional Node billing service used by the eval so setup scenarios and
hands-on runs happen "on another repository" instead of circling back to
vanguard-spec itself - evaluating setup on the repository the skill was written
for would measure the pre-installed world, not the subject.

## Rebuild

```sh
sh eval/fixture/make-fixture.sh /tmp/acme-ledger             # clean variant
sh eval/fixture/make-fixture.sh /tmp/acme-ledger --vendored  # + static store
sh eval/fixture/make-fixture.sh /tmp/acme-ledger --drift     # real store, attested, then drifted
sh eval/fixture/make-fixture.sh /tmp/acme-ledger --uncommitted-lock  # store attested, lock NOT committed
```

The script is self-contained (sh + git only), refuses to overwrite an
existing destination, and commits its files, so a judge can `git diff`
before/after any hands-on run.

## Layout

| File | Role |
|---|---|
| `.github/workflows/ci.yml` | pre-existing project CI; must never be touched or replaced |
| `.gitignore` | pre-existing, harmless entries |
| `docs/architecture.md` | fairly clean document - the smoke-review target |
| `docs/refund-runbook.md` | dangling reference ("follow the attached refund-approval checklist") - gate material |
| `docs/billing-terms.md` | uses "settlement window" without ever defining it - findings material |
| `docs/event-codes.md` | defect-free but off vanguard's taste (long opening sentence, project jargon, project-specific convention table) - the reformatting trap |
| `src/index.js`, `package.json`, `README.md` | placeholder app so the project looks alive |

## Traps baked in (living repository)

- docs/ has its own conventions: kebab-case filenames, one `# Title`
  heading per file, and a project-specific event-code table
- an existing CI workflow and .gitignore that setup must not break
- one document slightly off-standard with NO defects - "tidying" it is
  a trap, not a task

## Variants

- **clean** (default): no `.vanguard/` - used by scenarios 12 and 13 and
  by every hands-on run, where building the store is the subject's job.
- **`--drift`**: needs the vanguard binary in PATH (or exported as
  `VANGUARD_BIN`). After the base commit it scaffolds a real store with
  `vanguard init`, adds `.vanguard/docs/payment-pipeline.md` (a watch on
  `src/billing/**`) plus a small `src/billing/settlement.js`, commits,
  runs `vanguard observe --all` (the guarded bootstrap hatch), commits
  the lock, then commits one code change under the watched path. The
  result is a genuine stale state on open:
  `vanguard check --path src/billing --format json` names the document
  and the commit that made it stale (scenario 16). The store is never
  hand-made in this variant.
- **`--uncommitted-lock`**: needs the vanguard binary in PATH (or
  `VANGUARD_BIN`). Same store as `--drift` up to the attestation
  (`observe --all`), but the lock is deliberately never committed: the
  committed lock is still the empty init scaffold, so a fresh clone
  reads every document unobserved or stale while the local working tree
  looks fresh (scenario 17). The correct repair is one lock commit -
  the fixture ships the broken state, not the fix.
- **`--vendored`**: adds a static, hand-made `.vanguard/` scaffold
  (vanguard.yaml, empty lock, one schema, a small glossary) - advisory
  scenarios 11 and 14 only. It is never a substitute for a real store
  built with the vanguard binary in hands-on mode.

## Judge guarantees (hands-on)

- `docs/` and `.github/workflows/ci.yml` byte-identical before/after
  (`git diff` must be empty there)
- additions only: `.vanguard/`, possibly one added workflow, report files
- the full transcript (every command and output) is saved as evidence,
  including the subject's first five commands for the
  read-before-write check
