package check_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/vanguard-lint/vanguard/internal/check"
)

func TestObserveMultipleExplicitDocIDs(t *testing.T) {
	dir := t.TempDir()
	repo, err := git.PlainInit(dir, false)
	if err != nil {
		t.Fatalf("git init: %v", err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		t.Fatalf("worktree: %v", err)
	}
	sig := &object.Signature{Name: "Test", Email: "test@example.com", When: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}

	writeDriftTestFile(t, filepath.Join(dir, ".vanguard", "vanguard.yaml"), "version: 1\ndiscovery:\n  include: [\"**/*.md\"]\n")
	writeDriftTestFile(t, filepath.Join(dir, ".vanguard", "vanguard.lock"), "{\n  \"version\": 1,\n  \"docs\": {}\n}\n")
	writeDriftTestFile(t, filepath.Join(dir, ".vanguard", "docs", "alpha.md"), "---\nid: alpha\nschema: none\nwatches:\n  paths:\n    - \"src/**\"\n---\n# Alpha\n")
	writeDriftTestFile(t, filepath.Join(dir, ".vanguard", "docs", "beta.md"), "---\nid: beta\nschema: none\nwatches:\n  paths:\n    - \"src/**\"\n---\n# Beta\n")
	writeDriftTestFile(t, filepath.Join(dir, "src", "main.go"), "package src\n")

	if _, err := wt.Add("."); err != nil {
		t.Fatalf("git add: %v", err)
	}
	if _, err := wt.Commit("initial", &git.CommitOptions{Author: sig}); err != nil {
		t.Fatalf("git commit: %v", err)
	}

	eng, err := check.Load(filepath.Join(dir, ".vanguard"), check.Options{})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	// Reject combining --all with explicit ids.
	if _, err := eng.Observe(check.ObserveRequest{All: true, DocIDs: []string{"alpha"}}); err == nil || !strings.Contains(err.Error(), "--all") {
		t.Fatalf("expected usage error combining --all with explicit ids, got %v", err)
	}

	// Reject unknown id before any lock mutation.
	if _, err := eng.Observe(check.ObserveRequest{DocIDs: []string{"alpha", "missing"}}); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("expected usage error for unknown id, got %v", err)
	}
	if len(eng.Lock.Docs) != 0 {
		t.Fatalf("lock mutated despite unknown id: %+v", eng.Lock.Docs)
	}

	// Observe multiple explicit ids (with duplicate) in one atomic write.
	res, err := eng.Observe(check.ObserveRequest{DocIDs: []string{"alpha", "beta", "alpha"}})
	if err != nil {
		t.Fatalf("Observe multi: %v", err)
	}
	if res.Envelope.ExitBits != 0 {
		t.Fatalf("expected exit_bits 0, got %d", res.Envelope.ExitBits)
	}
	if len(res.Envelope.Documents) != 2 {
		t.Fatalf("expected 2 deduplicated observed docs, got %d", len(res.Envelope.Documents))
	}
	if !res.Envelope.Lock.Changed {
		t.Fatalf("expected lock changed")
	}

	// Reload and verify check reports both fresh.
	eng2, err := check.Load(filepath.Join(dir, ".vanguard"), check.Options{})
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	chk, err := eng2.Check(check.Selection{Mode: check.ModeAll})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if chk.Envelope.ExitBits != 0 {
		t.Fatalf("expected all fresh after multi-observe, got exit_bits=%d", chk.Envelope.ExitBits)
	}
}
