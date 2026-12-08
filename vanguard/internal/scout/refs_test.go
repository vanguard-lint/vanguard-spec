package scout

import "testing"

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
