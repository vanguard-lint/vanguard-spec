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

// Bare backticked tokens count as tool mentions only inside the artifact's
// own tools section — from a tools heading to the next heading at or above
// its level. Elsewhere ("set `debug` to `true`") they are prose noise: the
// guard used to fire on any heading mentioning tools, turning every
// lowercase token in the whole document into a finding.
func TestToolMentionsScopedToToolsSection(t *testing.T) {
	artifact := "# Intro\n\nSet `debugflag` to `true` here.\n\n" +
		"## Tools\n\nRun `phantomtool` over the corpus.\n\n" +
		"### Notes\n\n`phantomtool` again — a deeper heading stays inside.\n\n" +
		"## Elsewhere\n\n`phantomtool` out here is prose again.\n"
	rep := ReferenceCheck(artifact, ".", ".", scoutToolNames())
	var got []string
	for _, r := range rep.Unresolved {
		if r.Type == "tool" {
			got = append(got, r.Value)
		}
	}
	if len(got) != 1 || got[0] != "phantomtool" {
		t.Fatalf("only in-section tokens may be tool mentions, got %v", got)
	}
}

// Section boundary cases: two adjacent same-level tools headings must both
// be scanned (the second reopens after closing the first), and a comment
// line inside a code fence is not a heading and must not close a section.
func TestToolMentionSectionBoundaries(t *testing.T) {
	adjacent := "### Tools (read)\n\nRun `phantomread` over the corpus.\n\n" +
		"### Tools (write)\n\nRun `phantomwrite` over the corpus.\n\n" +
		"## Elsewhere\n\n`phantomwrite` out here is prose again.\n"
	rep := ReferenceCheck(adjacent, ".", ".", scoutToolNames())
	var got []string
	for _, r := range rep.Unresolved {
		if r.Type == "tool" {
			got = append(got, r.Value)
		}
	}
	if len(got) != 2 {
		t.Fatalf("both adjacent tools sections must be scanned, got %v", got)
	}

	fenced := "## Tools\n\nUse `toolone` on the corpus.\n\n" +
		"```\n# not a heading, just an example\n```\n\n" +
		"Then `tooltwo` still counts as in-section.\n"
	rep2 := ReferenceCheck(fenced, ".", ".", scoutToolNames())
	var got2 []string
	for _, r := range rep2.Unresolved {
		if r.Type == "tool" {
			got2 = append(got2, r.Value)
		}
	}
	if len(got2) != 2 {
		t.Fatalf("a fenced comment line must not close the tools section, got %v", got2)
	}
}

// A document OUTSIDE the workspace root referencing a sibling in its own
// directory: containment against the doc's directory is the only usable
// root there (regression — the artifactDir fallback branch was dropped).
func TestReferenceCheckOutsideRootSibling(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "spec.md"), []byte("sibling"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := ReferenceCheck("Read `spec.md` first.\n", root, outside, scoutToolNames())
	if len(rep.Unresolved) != 0 {
		t.Fatalf("sibling of an out-of-root doc must resolve, got %+v", rep.Unresolved)
	}
	if len(rep.Refs) != 1 || rep.Refs[0].Value != "spec.md" {
		t.Fatalf("sibling ref missing from refs: %+v", rep.Refs)
	}
}
