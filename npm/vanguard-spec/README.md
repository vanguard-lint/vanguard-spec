# vanguard

`vanguard` is a standalone CLI that keeps specification documents honest.
`check` decides which docs went stale against the code they describe;
`observe` attests freshness into a committed lock; `scout` runs an
eight-seat LLM council review over a markdown artifact.

## Install

```sh
npm install -g @vanguard-lint/vanguard-spec
```

This meta package is a distribution shell: npm installs the prebuilt Go
binary for your platform (Windows, macOS, Linux) from the matching
`@vanguard-lint/vanguard-<platform>` package and the JS launcher forwards
every run to it. Node >= 14 is needed only for the launcher.

Other channels: a prebuilt binary from the
[releases page](https://github.com/vanguard-lint/vanguard-spec/releases)
(every asset ships a `.sha256` sidecar), or from source with
`go install github.com/vanguard-lint/vanguard/cmd/vanguard@latest`.

## Quickstart

```sh
cd <repo-root>
vanguard init        # scaffold the .vanguard/ store — commit it now

vanguard check       # which documents are stale, and why
vanguard observe <doc-id>   # attest one document after re-reading it
```

Every watched document gets exactly one verdict — `fresh`, `stale`,
`dirty`, `unobserved`, or `lock lost` — composed into the exit bitmask, so
CI and agents act on the exit code, not on prose.

## Council review

```sh
vanguard scout docs/design/auth.md --log run.jsonl -o report.json
```

Mechanical gates plus eight LLM seats (comprehension, implementer,
completeness, consistency, clarity, economy, cutter, loophole) with an
anonymous judge. Proposes minimal fixes, never edits the artifact.
Exit 0 clean, 3 open MAJOR findings, 4 execution error.

## Learn more

- [Design document](https://github.com/vanguard-lint/vanguard-spec/blob/main/.vanguard/docs/design/vanguard.md) — the full contract.
- [Scout design](https://github.com/vanguard-lint/vanguard-spec/blob/main/.vanguard/docs/design/scout.md) — the council-review contract.
- [Repository](https://github.com/vanguard-lint/vanguard-spec)

## License

[Apache 2.0](https://github.com/vanguard-lint/vanguard-spec/blob/main/LICENSE)
