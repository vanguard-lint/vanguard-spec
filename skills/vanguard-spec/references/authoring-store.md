# Authoring a `.vanguard/` Store

Reference for creating `vanguard.yaml`, custom schemas, watched Markdown documents, binding cards, and YAML state documents from scratch.

## 1. Store configuration (`.vanguard/vanguard.yaml`)

`vanguard init` defaults `discovery.include` to `["**/*.md"]`. Add `**/*.yaml` when the store manages YAML documents, and declare allowlisted commands under `bindings:` so documents can reference them by name (never inline shell commands).

```yaml
version: 1
discovery:
  include:
    - "**/*.md"
    - "**/*.yaml"
doc_roots:
  - path: "docs"
bindings:
  unit-tests:
    cmd: ["go", "test", "./..."]
    cwd: "target"      # "target", "store", or ""
    timeout: "120s"    # default 600s; units: s, m, h
```

Strict YAML rules (fail closed at load):

- Unknown top-level or nested keys are fatal.
- Anchors (`&`), aliases (`*`), merge keys (`<<`), and multi-document YAML (`---`) are fatal.
- Binding names follow `^[a-z0-9][a-z0-9._-]*$`; `cmd` must be a non-empty argv array (executed without a shell).
- `doc_roots` paths must be relative and cannot contain `..` or overlap `.vanguard/docs`.

## 2. Document contract (Markdown and YAML)

Every file discovered under `.vanguard/docs/` (or a `doc_roots` entry) must declare `id` and `schema`:

- `id`: matches `^[a-z0-9][a-z0-9._-]*$`, must equal the filename without extension, and must be **unique across the entire store** (including across subdirectories). Duplicate IDs fail load.
- `schema`: required. Use `none` to opt out, or `<name>` to bind `.vanguard/schemas/<name>.schema.json`. Omitting `schema` is a fatal error.
- `watches`: optional object requiring `paths` (non-empty glob list), `review_after` (`<int>[h|d|w|mo|y]`, bare integer means days), or both.
- `bindings`: optional list of binding names declared in `vanguard.yaml`. Run them with `vanguard check --run-bindings` (failure sets exit bit `16`).

### Watched Markdown document

```markdown
---
id: auth-service
schema: module-contract
watches:
  paths:
    - "src/auth/**/*.go"
  review_after: 60d
bindings:
  - unit-tests
---

# auth-service — Token Verification
...
```

### Binding card (watching a file outside `.vanguard/`)

Keep root files (`README.md`, `AGENTS.md`) at the repository root and watch them via a short card under `.vanguard/docs/`:

```markdown
---
id: readme
schema: document
watches:
  paths:
    - "README.md"
  review_after: 180d
---

Binding card: `README.md` is maintained at the repository root. This card turns stale when `README.md` changes.
```

### YAML document (state or structured data)

YAML files place `id` and `schema` as top-level keys (no `---` frontmatter wrapper):

```yaml
id: fingerprints
schema: fingerprint-ledger
schema_version: 1
fingerprints: []
```

## 3. Custom schemas with `x-vanguard`

Place JSON Schema files at `.vanguard/schemas/<name>.schema.json`. A schema without an `x-vanguard` block binds existence only; adding `x-vanguard` enables deterministic Markdown structure checks during `vanguard check`:

```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "Module contract",
  "type": "object",
  "x-vanguard": {
    "format": "markdown",
    "required_sections": ["Interface", "Invariants", "Side effects", "Verification"],
    "citation_sections": ["Interface", "Invariants", "Side effects"],
    "citation_pattern": "\\[[A-Za-z0-9_./-]+\\.(go|py|ts):[A-Za-z0-9_.]+\\]",
    "max_depth": 3
  }
}
```

`x-vanguard` fields:

- `format`: `"markdown"` (non-markdown files under a markdown contract fail validation).
- `required_sections`: exact, case-sensitive H2 titles that must appear once and in the listed order.
- `citation_sections`: sections where every `- ` bullet (including wrapped continuation lines) must match `citation_pattern`.
- `citation_pattern`: Go RE2 regex enforced on bullets inside `citation_sections`.
- `max_depth`: maximum allowed ATX heading level (`0` disables depth checking; maximum cap is `32`).

Code fences and YAML frontmatter are invisible to all `x-vanguard` rules.
