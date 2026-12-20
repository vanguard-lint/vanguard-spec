package check_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/vanguard-lint/vanguard/internal/check"
)

func writeDriftTestFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", p, err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}

func TestShowDriftPopulatesCommitSubjectsAndRendersText(t *testing.T) {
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
	writeDriftTestFile(t, filepath.Join(dir, ".vanguard", "docs", "api.md"), "---\nid: api\nschema: none\nwatches:\n  paths:\n    - \"src/**\"\n---\n# API\n")
	writeDriftTestFile(t, filepath.Join(dir, "src", "handler.go"), "package src\n// v1\n")

	if _, err := wt.Add("."); err != nil {
		t.Fatalf("git add: %v", err)
	}
	if _, err := wt.Commit("init api and handler", &git.CommitOptions{Author: sig, Committer: sig}); err != nil {
		t.Fatalf("commit 1: %v", err)
	}

	store := filepath.Join(dir, ".vanguard")
	eng, err := check.Load(store, check.Options{Now: sig.When})
	if err != nil {
		t.Fatalf("load 1: %v", err)
	}
	if _, err := eng.Observe(check.ObserveRequest{DocID: "api"}); err != nil {
		t.Fatalf("observe: %v", err)
	}

	// Modify watched file and commit with a clear subject
	writeDriftTestFile(t, filepath.Join(dir, "src", "handler.go"), "package src\n// v2\n")
	if _, err := wt.Add("src/handler.go"); err != nil {
		t.Fatalf("git add v2: %v", err)
	}
	sig2 := &object.Signature{Name: "Test", Email: "test@example.com", When: sig.When.Add(time.Minute)}
	if _, err := wt.Commit("feat(api): add rate limit header\n\nbody line ignored", &git.CommitOptions{Author: sig2, Committer: sig2}); err != nil {
		t.Fatalf("commit 2: %v", err)
	}

	eng2, err := check.Load(store, check.Options{Now: sig2.When})
	if err != nil {
		t.Fatalf("load 2: %v", err)
	}

	// Default (ShowDrift=false): DriftCommits stays empty
	resDefault, err := eng2.Check(check.Selection{Mode: check.ModeDoc, DocID: "api"})
	if err != nil {
		t.Fatalf("check default: %v", err)
	}
	if len(resDefault.Envelope.Documents) != 1 || len(resDefault.Envelope.Documents[0].DriftCommits) != 0 {
		t.Fatalf("expected empty DriftCommits when ShowDrift=false, got %+v", resDefault.Envelope.Documents)
	}

	// ShowDrift=true: DriftCommits carries full SHA + first-line subject and renders in text
	resDrift, err := eng2.Check(check.Selection{Mode: check.ModeDoc, DocID: "api", ShowDrift: true})
	if err != nil {
		t.Fatalf("check --show-drift: %v", err)
	}
	doc := resDrift.Envelope.Documents[0]
	if doc.Status != check.StatusStale {
		t.Fatalf("expected stale, got %s", doc.Status)
	}
	if len(doc.DriftCommits) != 1 {
		t.Fatalf("expected 1 drift commit, got %+v", doc.DriftCommits)
	}
	if doc.DriftCommits[0].Subject != "feat(api): add rate limit header" {
		t.Fatalf("unexpected drift subject: %q", doc.DriftCommits[0].Subject)
	}
	txt, err := check.Render(resDrift.Envelope, "text")
	if err != nil {
		t.Fatalf("render text: %v", err)
	}
	if !strings.Contains(txt, "paths: src/handler.go") || !strings.Contains(txt, "feat(api): add rate limit header") {
		t.Fatalf("expected paths and drift subject in text output:\n%s", txt)
	}
}
