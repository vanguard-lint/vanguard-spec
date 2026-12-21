# Configuration contract

**Which environment variables, flags and defaults are safe to change without a redeploy?**

Undocumented configuration precedence or silent defaults turn routine environment edits into production outages. Use this when operators, deployment manifests or external callers configure the service through environment variables, CLI flags or config files. Fold a single internal constant into the module code and tests.

**Example.** Renaming a timeout environment variable silently falls back to an unbounded default and exhausts worker threads under load.

## Template

```markdown
---
id: configuration-contract
schema: document
watches:
  paths:
    - "src/config/**"
    - "config/**"
    - "deploy/**"
---

# Configuration contract for [service]

[Owning team] maintains this contract for [operators and deployment owners].

## Precedence and sources

State the exact resolution order across CLI arguments, environment variables, config files and secret stores. Specify how unknown keys, malformed values and missing required keys fail (fail-closed startup vs default).

## Parameters

For each supported key list its name, type, valid bounds, safe default, reload behavior (hot-reload vs restart required) and sensitivity (public vs secret). Mark deprecated keys and their removal version.

## Verification

Link startup validation tests covering missing required keys, out-of-range values, precedence overrides and secret redaction in startup logs.
```

Update the same document when a key, default, validation bound, precedence rule or reload behavior changes. See the [adoption and review workflow](../README.md#adopt-one-guide).
