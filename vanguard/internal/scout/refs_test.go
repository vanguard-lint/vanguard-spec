package scout

import (
	"os"
	"path/filepath"
	"testing"
)

// Relative refs are usually written relative to the DOC's own directory:
// `../README.md` from docs/x.md must resolve when the target exists — the
// artifact argument is the document CONTENT, so the directory comes from
// artifactDir. A line that disclaims the reference stays reported (with the
// Disclaimed flag) instead of silently counting as resolved.
func TestReferenceCheckDocRelativeAndDisclaimed(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("readme"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := ReferenceCheck("See `../README.md` for context.\n", root, filepath.Join(root, "docs"), scoutToolNames())
	if len(rep.Unresolved) != 0 {
		t.Fatalf("doc-relative ref must resolve, got unresolved %+v", rep.Unresolved)
	}
	if len(rep.Refs) != 1 || rep.Refs[0].Value != "../README.md" {
		t.Fatalf("doc-relative ref missing from refs: %+v", rep.Refs)
	}

	// A disclaimer phrase keeps the phantom ref visible but flagged, so it
	// can never drive a MAJOR verdict in either direction.
	disc := ReferenceCheck("Edit `src/missing.go` — this does not require migration.\n", root, filepath.Join(root, "docs"), scoutToolNames())
	if len(disc.Unresolved) != 1 || !disc.Unresolved[0].Disclaimed {
		t.Fatalf("disclaimed ref must stay unresolved with the flag, got %+v", disc.Unresolved)
	}
}

// Fenced code blocks are quoted material, not live references: a shell or
// code example inside a fence must not produce PHANTOM_REF findings. The
// lint stage already excludes fences; the ref sweep must stay consistent.
func TestReferenceCheckSkipsFencedBlocks(t *testing.T) {
	artifact := "Real ref: `README.md`.\n\n```sh\ncat `go.mod`\nls `missing-file.md`\n```\n\nDone.\n"
	rep := ReferenceCheck(artifact, ".", ".", scoutToolNames())
	for _, ref := range rep.Refs {
		if ref.Value == "go.mod" || ref.Value == "missing-file.md" {
			t.Fatalf("fenced code became a reference: %+v", ref)
		}
	}
	for _, ref := range rep.Unresolved {
		if ref.Value == "go.mod" || ref.Value == "missing-file.md" {
			t.Fatalf("fenced code became an unresolved ref: %+v", ref)
		}
	}
}
