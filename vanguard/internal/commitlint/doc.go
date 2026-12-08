// Package commitlint guards the parity between the local commit-msg hook
// (.githooks/commit-msg) and the CI checker (scripts/commitlint.py): both
// must reach the same verdict on the same message corpus, or one of them
// has drifted from .vanguard/rules/git-commit-message.md.
package commitlint
