package check

// Additional document roots (0.4.2): documents discovered outside
// .vanguard/docs via doc_roots are full documents, and a doc edit never
// churns another document's watch — at any root.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5"
)

// scaffoldDocRoots builds an in-repo store with one additional root at
// docs/design. store-doc watches the whole repository (the form that used
// to see every doc edit as churn); extra-doc watches src/**.
func scaffoldDocRoots(t *testing.T) (store, root string) {
	t.Helper()
	root = t.TempDir()
	if _, err := git.PlainInit(root, false); err != nil {
		t.Fatal(err)
	}
	store = filepath.Join(root, ".vanguard")
	if err := os.MkdirAll(filepath.Join(store, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "docs", "design"), 0o755); err != nil {
		t.Fatal(err)
	}
	wf(t, root, ".vanguard/vanguard.yaml", "version: 1\ndoc_roots:\n  - path: docs/design\n")
	wf(t, root, ".vanguard/docs/store-doc.md",
		"---\nid: store-doc\nschema: none\nwatches:\n  paths: [\"**\"]\n---\n# store doc\n")
	wf(t, root, "docs/design/extra-doc.md",
		"---\nid: extra-doc\nschema: none\nwatches:\n  paths: [\"src/**\"]\n---\n# extra doc\n")
	wf(t, root, "src/main.go", "package main\n")
	commitAll(t, root)
	return store, root
}

func statusOf(t *testing.T, e *Engine, id string) Document {
	t.Helper()
	res, err := e.Check(Selection{Mode: ModeAll})
	if err != nil {
		t.Fatal(err)
	}
	for i := range res.Envelope.Documents {
		if res.Envelope.Documents[i].Doc == id {
			return res.Envelope.Documents[i]
		}
	}
	t.Fatalf("document %q missing from the envelope", id)
	return Document{}
}

func TestDocRootsFullLifecycle(t *testing.T) {
	store, root := scaffoldDocRoots(t)
	e := load(t, store)
	if len(e.Docs) != 2 {
		t.Fatalf("discovered %d docs, want 2 (primary + doc_roots)", len(e.Docs))
	}
	// The additional-root document observes like any store document.
	res, err := e.Observe(ObserveRequest{DocID: "extra-doc"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Refusals) > 0 {
		t.Fatalf("extra-root observe refused: %+v", res.Refusals)
	}
	if _, ok := e.Lock.Docs["extra-doc"]; !ok {
		t.Fatal("no lock entry for the extra-root document")
	}
	if _, err := e.Observe(ObserveRequest{DocID: "store-doc"}); err != nil {
		t.Fatal(err)
	}

	// Editing the extra-root document and committing makes IT stale
	// (content axis) but must never churn store-doc's repository-wide
	// watch — the 0.4.2 exclusion.
	wf(t, root, "docs/design/extra-doc.md",
		"---\nid: extra-doc\nschema: none\nwatches:\n  paths: [\"src/**\"]\n---\n# extra doc v2\n")
	commitAll(t, root)

	e2 := load(t, store)
	d := statusOf(t, e2, "extra-doc")
	if d.Status != StatusStale || !d.DocumentChanged {
		t.Fatalf("extra-doc = %s (document_changed=%v), want stale via the content axis", d.Status, d.DocumentChanged)
	}
	sd := statusOf(t, e2, "store-doc")
	if sd.Status != StatusFresh {
		t.Fatalf("store-doc = %s with changed paths %v — a doc edit must never churn a repo-wide watch", sd.Status, sd.ChangedPaths)
	}

	// Code churn under src/** makes both stale: the repo-wide watch and
	// the extra doc's own scope.
	wf(t, root, "src/main.go", "package main // v2\n")
	commitAll(t, root)
	e3 := load(t, store)
	if d := statusOf(t, e3, "store-doc"); d.Status != StatusStale {
		t.Fatalf("store-doc = %s after code churn, want stale", d.Status)
	}
	if d := statusOf(t, e3, "extra-doc"); d.Status != StatusStale {
		t.Fatalf("extra-doc = %s after code churn, want stale", d.Status)
	}
}

func TestDocRootsRefusesUncommittedExtraDoc(t *testing.T) {
	store, root := scaffoldDocRoots(t)
	wf(t, root, "docs/design/late.md",
		"---\nid: late\nschema: none\nwatches:\n  paths: [\"src/**\"]\n---\n# not committed\n")
	e := load(t, store)
	res, err := e.Observe(ObserveRequest{DocID: "late"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Refusals) != 1 || res.Refusals[0].Reason != "document not committed" {
		t.Fatalf("want a document-not-committed refusal, got %+v", res.Refusals)
	}
}

func TestDocRootsDuplicateIDAcrossRootsIsFatal(t *testing.T) {
	store, root := scaffoldDocRoots(t)
	wf(t, root, "docs/design/collide.md",
		"---\nid: store-doc\nschema: none\n---\n# same id, other root\n")
	if _, err := Load(store, Options{}); err == nil || !strings.Contains(err.Error(), "duplicate document id") {
		t.Fatalf("cross-root duplicate id must be fatal, got %v", err)
	}
}

func TestDocRootsValidationFatals(t *testing.T) {
	base := func(mutate func(root string)) func(t *testing.T) (string, string) {
		return func(t *testing.T) (string, string) {
			store, root := scaffoldDocRoots(t)
			mutate(root)
			return store, root
		}
	}
	cases := []struct {
		name string
		mut  func(root string)
		want string
	}{
		{"missing root dir", func(root string) {
			wf(t, root, ".vanguard/vanguard.yaml", "version: 1\ndoc_roots:\n  - path: docs/nowhere\n")
		}, "does not exist or is not a directory"},
		{"root inside the store", func(root string) {
			wf(t, root, ".vanguard/vanguard.yaml", "version: 1\ndoc_roots:\n  - path: .vanguard/docs\n")
		}, "overlaps the store directory"},
		{"root containing the store", func(root string) {
			// "." contains .vanguard — overlap, and nested with docs/design.
			wf(t, root, ".vanguard/vanguard.yaml", "version: 1\ndoc_roots:\n  - path: .\n")
		}, "overlaps the store directory"},
		{"nested roots", func(root string) {
			if err := os.MkdirAll(filepath.Join(root, "docs", "design", "deeper"), 0o755); err != nil {
				t.Fatal(err)
			}
			wf(t, root, ".vanguard/vanguard.yaml",
				"version: 1\ndoc_roots:\n  - path: docs/design\n  - path: docs/design/deeper\n")
		}, "nested document roots are ambiguous"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, root := base(tc.mut)(t)
			_ = root
			_, err := Load(store, Options{})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want fatal containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestDocRootsInheritedDiscoveryGlobs(t *testing.T) {
	root := t.TempDir()
	if _, err := git.PlainInit(root, false); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(root, ".vanguard")
	if err := os.MkdirAll(filepath.Join(store, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The root declares no per-root discovery — it inherits **/*.md.
	wf(t, root, ".vanguard/vanguard.yaml", "version: 1\ndoc_roots:\n  - path: guides\n")
	wf(t, root, ".vanguard/docs/plain.md", "---\nid: plain\nschema: none\n---\n# plain\n")
	wf(t, root, "guides/howto.md", "---\nid: howto\nschema: none\n---\n# howto\n")
	commitAll(t, root)
	e := load(t, store)
	if len(e.Docs) != 2 {
		t.Fatalf("discovered %d docs, want 2 — per-root discovery must inherit the global globs", len(e.Docs))
	}
	for i := range e.Docs {
		if e.Docs[i].ID == "howto" && e.Docs[i].RepoPath != "guides/howto.md" {
			t.Fatalf("repo path = %q, want guides/howto.md", e.Docs[i].RepoPath)
		}
	}
}
