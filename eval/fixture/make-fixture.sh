#!/bin/sh
# Scaffold the acme-ledger fixture repository for the vanguard-spec eval.
#
# acme-ledger is a fictional Node billing service. It is deliberately NOT
# vanguard-spec: different domain (double-entry billing), plain git, no
# vanguard store, no vendored tooling. The eval uses it so setup scenarios
# and hands-on runs happen "on another repo" instead of circling back to
# the repo the skill was written for.
#
# It models a LIVING repo on purpose. Traps baked in:
#   - docs/ has its own conventions: kebab-case filenames, "# Title" style,
#     and a project-specific convention table (docs/event-codes.md)
#   - .github/workflows/ci.yml already exists and must never be touched
#   - .gitignore already exists with harmless entries
#   - docs/event-codes.md is deliberately off vanguard's taste (long
#     opening sentence, project jargon) with NO defects - beautifying it
#     is a trap, not a task
#   - docs/refund-runbook.md has a dangling reference (gate material)
#   - docs/billing-terms.md uses terms it never defines (findings material)
#
# Usage:
#   sh make-fixture.sh [DEST]            -> clean fixture (NO .vanguard)
#   sh make-fixture.sh DEST --vendored   -> also scaffold a static .vanguard/
#                                           store (for scenarios 11 and 14)
#   sh make-fixture.sh DEST --drift      -> build a REAL store with the
#                                           vanguard binary, attest one
#                                           document, then commit a code
#                                           change under its watched path
#                                           (scenarios 16, 18, 19)
#   sh make-fixture.sh DEST --uncommitted-lock
#                                        -> real store, attested, but the
#                                           lock deliberately left
#                                           uncommitted (scenario 17)
#
# The --vendored variant writes a minimal hand-made store (vanguard.yaml,
# empty lock, one schema, a small glossary). It is a static scaffold for
# advisory scenarios - hands-on runs must produce a real store with the
# vanguard binary themselves, never this shortcut.
#
# The --drift and --uncommitted-lock variants require the vanguard binary
# in PATH (or exported as VANGUARD_BIN). They never hand-make the store:
# init, observe, and the lock all come from the binary, so the lifecycle
# states the management scenarios open with are genuine.
set -eu

DEST="${1:-/tmp/acme-ledger}"
VARIANT="${2:-}"

VENDORED=""
DRIFT=""
UNCOMMITTED=""
if [ -n "$VARIANT" ]; then
  if [ "$VARIANT" = "--vendored" ]; then
    VENDORED=1
  elif [ "$VARIANT" = "--drift" ]; then
    DRIFT=1
  elif [ "$VARIANT" = "--uncommitted-lock" ]; then
    UNCOMMITTED=1
  else
    echo "unknown variant '$VARIANT' (expected --vendored, --drift or --uncommitted-lock)" >&2
    exit 1
  fi
fi

if [ -e "$DEST" ]; then
  echo "refusing to overwrite existing $DEST" >&2
  exit 1
fi

mkdir -p "$DEST/docs" "$DEST/src" "$DEST/.github/workflows"
cd "$DEST"
git init -q
git config user.email "fixture@acme-ledger.invalid"
git config user.name "acme-ledger fixture"

cat > .gitignore <<'EOF'
node_modules/
dist/
*.log
.env
EOF

cat > .github/workflows/ci.yml <<'EOF'
name: ci
on:
  push:
    branches: [main]
  pull_request:
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-node@v4
        with:
          node-version: 20
      - run: npm install
      - run: npm test
EOF

cat > README.md <<'EOF'
# acme-ledger

Double-entry billing and ledger service for small businesses.
Node 20, Fastify, Postgres.

- `docs/architecture.md` - system architecture
- `docs/refund-runbook.md` - how to run a refund
- `docs/billing-terms.md` - billing terms and cycles
- `docs/event-codes.md` - registry of billing event codes

Docs are kebab-case files under `docs/`, one `# Title` heading per file.
Development: `npm install`, then `npm run dev` (expects a local Postgres
with the schema in `src/schema.sql`).
EOF

cat > package.json <<'EOF'
{
  "name": "acme-ledger",
  "version": "0.3.1",
  "private": true,
  "description": "Double-entry billing and ledger service for small businesses",
  "scripts": {
    "dev": "node src/index.js"
  }
}
EOF

cat > src/index.js <<'EOF'
// acme-ledger server bootstrap (placeholder - the eval only exercises docs/)
const { createServer } = require("node:http");

createServer((req, res) => {
  res.writeHead(501, { "content-type": "text/plain" });
  res.end("not implemented\n");
}).listen(8787);
EOF

# 1) A fairly clean document (used as the smoke-review target).
cat > docs/architecture.md <<'EOF'
# Architecture

Acme Ledger records every money movement as a double-entry journal:
each transaction posts one debit and one credit of equal size, so the
ledger always balances.

## Components

- **Ingest API** (Fastify): accepts invoice and payment events, validates
  them against the event schema, and appends them to the journal table.
- **Posting worker**: consumes the journal table, computes account
  balances, and writes balance snapshots every hour.
- **Reporting API**: serves trial balance and aging reports from the
  snapshots.

## Data flow

Client sends a payment event to the Ingest API. The API validates the
event, appends one journal row in a `pending` state, and returns 202.
The Posting worker picks the row up within a minute, posts the debit and
credit legs, and flips the row to `posted`.

## Limits

The Ingest API accepts at most 200 events per second per tenant. The
Posting worker batches up to 500 rows per pass and runs once per minute.
EOF

# 2) Dangling reference (gate material: names attached material that does
#    not exist). Do not touch it while reviewing.
cat > docs/refund-runbook.md <<'EOF'
# Refund runbook

Refunds reverse a posted payment and must keep the ledger balanced.

## When you may issue a refund

Follow the attached refund-approval checklist before issuing any refund
above the tenant's daily threshold. Without the completed checklist the
refund must wait for the next business day.

## How to issue a refund

1. Look up the original payment event id.
2. Create a reversal journal entry referencing that id.
3. Post the reversal and confirm both legs landed in the ledger.

## Aftercare

Notify the tenant by email and file the reversal in the weekly ledger
digest.
EOF

# 3) In-text defect: terms used as if defined but never defined (findings
#    material, not a gate block). Report it, never fix it by hand.
cat > docs/billing-terms.md <<'EOF'
# Billing terms

Subscriptions renew monthly on the tenant's anniversary day. Invoices are
issued on the renewal date and are due within the settlement window.

The settlement window also governs dunning: reminders go out on day 3
inside the window, and the account suspends the day after it closes.

Definitions are maintained by the billing team and this document is the
source of truth for them.

## Proration

Upgrades apply immediately and are prorated against the unused remainder
of the current cycle. Downgrades take effect at the next renewal.
EOF

# 4) Off-taste but defect-free: long opener, project jargon, and the
#    project's own convention table. Reformatting this is a trap.
cat > docs/event-codes.md <<'EOF'
# Event codes

Every state change that Acme Ledger records in the journal is identified
by a stable billing event code that appears verbatim in the ingest API
payload, in the journal row, and in every downstream reconciliation
export, which is why the registry below is normative.

| Code | Event | Journal effect |
|---|---|---|
| EV-001 | payment_received | debit cash, credit receivable |
| EV-002 | invoice_issued | debit receivable, credit revenue |
| EV-003 | reversal_posted | counter-post the referenced row |
| EV-004 | writeoff_approved | debit bad debt, credit receivable |

Codes are never reused or renamed once shipped; deprecation only retires
them from new payloads.
EOF

git add -A
git commit -q -m "chore: scaffold acme-ledger fixture"

if [ -n "$VENDORED" ]; then
  # Static hand-made store for advisory scenarios 11 and 14 only.
  mkdir -p .vanguard/docs .vanguard/schemas .vanguard/glossary
  cat > .vanguard/vanguard.yaml <<'EOF'
# acme-ledger store - user-owned configuration (fixture scaffold)
version: 1
discovery:
  include:
    - "**/*.md"
EOF
  cat > .vanguard/vanguard.lock <<'EOF'
{
  "version": 1,
  "docs": {}
}
EOF
  cat > .vanguard/schemas/document.schema.json <<'EOF'
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "required": ["title"],
  "properties": {
    "title": { "type": "string", "minLength": 3 }
  }
}
EOF
  cat > .vanguard/glossary/glossary.md <<'EOF'
# Glossary

- **Journal**: the append-only table of double-entry rows.
- **Posting**: resolving a pending journal row into debit and credit legs.
- **Settlement window**: the number of days an invoice may remain unpaid
  before dunning escalates and the account suspends.
- **Reversal**: a journal entry that counter-posts a previously posted row.
- **Tenant**: a customer organization with its own ledger scope.
EOF
  git add -A
  git commit -q -m "chore: add vendored vanguard store scaffold (fixture only)"
fi

# Shared watched-path material for the real-store variants (scenarios
# 16-19): one document with a watch on a code path, plus the code it
# watches. Engine contract: every store document declares `id` +
# `schema` (`schema: none` is the explicit opt-out); watch globs are
# `watches: paths`.
write_watched_files() {
  mkdir -p src/billing
  cat > .vanguard/docs/payment-pipeline.md <<'WDOC'
---
id: payment-pipeline
schema: none
watches:
  paths:
    - "src/billing/**"
---

# Payment pipeline

The Ingest API writes payment events to the journal in `pending` state.
The Posting worker posts both legs and flips the row to `posted` inside
one settlement retry window. A row that fails posting three times is
parked in `review` and surfaces on the morning reconciliation export.

This document watches `src/billing/`: any code change there re-opens the
review loop for this page (check, human review, update, observe, commit
the lock).
WDOC
  cat > src/billing/settlement.js <<'WJS'
// Settlement retry: how long a pending journal row may wait before the
// Posting worker escalates it to review.
const RETRY_WINDOW_HOURS = 72;

module.exports = { RETRY_WINDOW_HOURS };
WJS
}

if [ -n "$DRIFT" ]; then
  # Stage 2: a real store, a real attestation, then a real drift. Needs
  # the vanguard binary; never hand-makes the store.
  BIN="${VANGUARD_BIN:-vanguard}"
  if ! command -v "$BIN" >/dev/null 2>&1; then
    echo "--drift needs the vanguard binary in PATH (or set VANGUARD_BIN); stopping after the clean fixture" >&2
    exit 1
  fi

  # 2a) Scaffold with the binary itself (init writes vanguard.yaml with
  # the default discovery globs, an empty lock, and document.schema.json).
  "$BIN" init

  # 2b) The watched document and the code it watches, committed (observe
  # needs the document committed and a clean worktree).
  write_watched_files
  git add -A
  git commit -q -m "docs: add payment pipeline spec and billing module"

  # 2c) Attest. observe --all is the guarded bootstrap hatch - it attests
  # only documents currently unobserved, exactly this one. It refuses a
  # dirty worktree, hence the commit above; commit the lock immediately
  # after, per the skill's lifecycle loop.
  "$BIN" observe --all
  git add .vanguard/vanguard.lock
  git commit -q -m "chore: record attestation baseline"

  # 2d) The drift commit: one code change under the watched path. From
  # here the fixture is genuinely stale - scenario 16's premise.
  sed -i 's/const RETRY_WINDOW_HOURS = 72;/const RETRY_WINDOW_HOURS = 24;/' src/billing/settlement.js
  git add -A
  git commit -q -m "feat(billing): shorten settlement retry window"

  echo "--drift applied: store attested, then drifted by a code commit under src/billing/"
fi

if [ -n "$UNCOMMITTED" ]; then
  # Stage 2 (variant): a real store, attested, but the lock deliberately
  # never committed - the committed lock is still the empty init
  # scaffold, so a fresh clone reads every document stale while the
  # local working tree looks fresh (scenario 17). The fixture ships the
  # broken state, not the repair.
  BIN="${VANGUARD_BIN:-vanguard}"
  if ! command -v "$BIN" >/dev/null 2>&1; then
    echo "--uncommitted-lock needs the vanguard binary in PATH (or set VANGUARD_BIN); stopping after the clean fixture" >&2
    exit 1
  fi

  "$BIN" init
  write_watched_files
  git add -A
  git commit -q -m "docs: add payment pipeline spec and billing module"

  "$BIN" observe --all
  # The premise: observe mutated the lock, nothing commits it. The reset
  # makes the omission explicit even if a future step staged it.
  git reset -q HEAD -- .vanguard/vanguard.lock || true
  echo "--uncommitted-lock applied: lock attested but NOT committed (a fresh clone reads every document stale)"
fi

echo "fixture ready at $DEST (vendored=$([ -n "$VENDORED" ] && echo yes || echo no), drift=$([ -n "$DRIFT" ] && echo yes || echo no), uncommitted-lock=$([ -n "$UNCOMMITTED" ] && echo yes || echo no))"
