---
id: lockfile
schema: package-contract
watches:
  paths:
    - "vanguard/internal/lockfile/**/*.go"
  review_after: 30d
---

# lockfile — Canonical Attestation Record

Reads and writes `vanguard.lock`, the git-committed attestation record.
Defines a canonical serialization (ids sorted lexicographically, fixed field
order, 2-space indent, LF endings, trailing newline, no comments), preserves
unknown forward-compatibility fields across read-modify-write, and performs
compare-and-swap atomic writes so concurrent observes cannot trample each
other.

## Interface

- `Version = 1` — lock schema version; an unknown major fails closed
  [lockfile.go:Version].
- `Entry{Anchor, ObservedAt, ScopeTreeHash, ScopeFileCount, ContentHash,
  ScopeSnapshot, Target, unknown}` — anchor present = git mode, scope_snapshot
  present = hash mode, review_after-only entries store observed_at +
  content_hash only; `Target` names a non-primary target (0.4.0), omitted
  means primary, and older binaries read it as unknown data
  [lockfile.go:Entry].
- `Load(path) (*Lock, []byte, error)` — parse plus the exact on-disk bytes
  for the compare-and-swap [lockfile.go:Load].
- `Lock{Version, Docs}` — the parsed lock: schema version and the id →
  `Entry` map [lockfile.go:Lock].
- `Parse(raw) (*Lock, error)` — decode lock bytes; unknown version fails
  closed, and trailing data after the lock object is corruption (a second
  JSON value fails; trailing whitespace stays legal) [lockfile.go:Parse].
- `Serialize(lock) []byte` — the canonical, byte-deterministic form
  [lockfile.go:Serialize].
- `Save(path, lock, captured) error` — CAS write: captured nil requires the
  file absent; otherwise on-disk bytes must equal captured; writers serialize
  through an exclusive `.cas` token (stolen after 10s, so a crashed writer
  never wedges the store) and re-check token ownership immediately before the
  rename; temp file + rename [lockfile.go:Save, lockfile.go:acquireCAS,
  lockfile.go:fencedWrite].

## Invariants

- Canonical serialization is byte-deterministic: sorted ids, fixed field
  order, sorted scope_snapshot and unknown keys, 2-space indent, LF, trailing
  newline [lockfile.go:Serialize, lockfile.go:entryJSON].
- Zero-valued known fields are omitted; observed_at and content_hash always
  emit; target emits only when non-empty, so 0.3.0 primary-target entries
  serialize byte-identically [lockfile.go:entryJSON].
- Unknown fields ride along sorted after the known ones and survive a
  parse-serialize round trip [lockfile.go:parseEntry].
- Empty docs serialize to the exact init scaffold bytes [lockfile.go:Serialize].
- The check-then-write window is mutual exclusion, not hope: a concurrent
  loser must observe the winner canonical bytes unchanged (0 lost updates)
  [loser_test.go:TestCASLoserLeavesWinnerBytes].
- A CAS conflict aborts with "lock changed during observe - re-run"; writes
  are atomic via temp file + rename [lockfile.go:Save, lockfile.go:atomicWrite].
- A writer whose token was stolen mid-run aborts at the fence: ownership is
  re-checked immediately before the rename, so a slow writer past the steal
  window fails loud with a re-run hint instead of trampling the new owner's
  result — the fence narrows the race to microseconds, not an OS guarantee
  [lockfile.go:fencedWrite].

## Side effects

Reads and writes the lock file; atomic writes through os.CreateTemp + fsync +
os.Rename with a bounded sharing-violation retry
[lockfile.go:Load, lockfile.go:atomicWrite].

## Verification

Canonical form byte-stability, round trips, empty-lock scaffold bytes,
unknown-field preservation, corrupt-lock failures including trailing data
after the lock object, CAS pass/abort with no temp leftovers, the
stolen-token fence abort, and the snapshot shape [lockfile_test.go,
fixes_test.go].
