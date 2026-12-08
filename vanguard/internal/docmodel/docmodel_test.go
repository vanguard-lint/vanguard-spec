package docmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeDoc(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mdFront(id string) string {
	return "---\nid: " + id + "\nwatches:\n  paths: [\"src/payments/**\"]\n  review_after: 90d\n---\n\n# Body\n"
}

func TestDiscover(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "b-second.md", mdFront("b-doc"))
	writeDoc(t, root, "a-first.md", mdFront("a-doc"))
	writeDoc(t, root, "skip.md", "no frontmatter block")

	docs, _, err := Discover(root, []string{"**/*.md"}, map[string]string{"md": "markdown"})
	// A markdown document without a frontmatter block is malformed — the
	// engine id cannot be found — and fails closed.
	if err == nil {
		t.Fatal("markdown without frontmatter must fail closed")
	}
	_ = docs
}

func TestDiscoverHappyPath(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "b-second.md", mdFront("b-doc"))
	writeDoc(t, root, "a-first.md", mdFront("a-doc"))

	docs, warnings, err := Discover(root, []string{"**/*.md"}, map[string]string{"md": "markdown"})
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 2 {
		t.Fatalf("discovered %d docs: %+v (warnings %v)", len(docs), docs, warnings)
	}
	// Lexicographic path order.
	if docs[0].RelPath != "a-first.md" || docs[1].RelPath != "b-second.md" {
		t.Fatalf("order: %s, %s", docs[0].RelPath, docs[1].RelPath)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %+v", warnings)
	}
	d := docs[1]
	if d.ID != "b-doc" || d.Format != "markdown" {
		t.Fatalf("doc = %+v", d)
	}
	if len(d.PathGlobs) != 1 || d.PathGlobs[0] != "src/payments/**" {
		t.Fatalf("path globs = %v", d.PathGlobs)
	}
	if d.ReviewAfterSeconds != 90*24*3600 {
		t.Fatalf("review_after seconds = %v", d.ReviewAfterSeconds)
	}
}

func TestDiscoverUnknownFormatSkips(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "x.toml", "---\nid: x\n---\n")
	_, warnings, err := Discover(root, []string{"**/*"}, map[string]string{"md": "markdown"})
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 || warnings[0].File != "x.toml" {
		t.Fatalf("warnings = %+v", warnings)
	}
}

func TestDuplicateIDIsFatal(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "one.md", mdFront("same"))
	writeDoc(t, root, "two.md", mdFront("same"))
	if _, _, err := Discover(root, []string{"**/*.md"}, map[string]string{"md": "markdown"}); err == nil {
		t.Fatal("duplicate id must be fatal")
	}
}

func TestIDGrammarEnforced(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "bad.md", "---\nid: Bad-ID\n---\nbody")
	if _, _, err := Discover(root, []string{"**/*.md"}, map[string]string{"md": "markdown"}); err == nil {
		t.Fatal("bad id must be fatal")
	}
}

func TestBraceWatchExpansion(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "d.md", "---\nid: d\nwatches:\n  paths: [\"src/{a,b}/**\"]\n---\n")
	docs, _, err := Discover(root, []string{"**/*.md"}, map[string]string{"md": "markdown"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"src/a/**", "src/b/**"}
	if len(docs[0].PathGlobs) != 2 {
		t.Fatalf("globs = %v", docs[0].PathGlobs)
	}
	for i := range want {
		if docs[0].PathGlobs[i] != want[i] {
			t.Fatalf("globs = %v", docs[0].PathGlobs)
		}
	}
}

func TestYAMLDocument(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "spec.yaml", "id: yaml-doc\nwatches:\n  paths: [\"api/**\"]\n")
	docs, _, err := Discover(root, []string{"**/*.yaml"}, map[string]string{"yaml": "yaml"})
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 || docs[0].ID != "yaml-doc" || docs[0].PathGlobs[0] != "api/**" {
		t.Fatalf("docs = %+v", docs)
	}
}

func TestDSLMetadataBlock(t *testing.T) {
	root := t.TempDir()
	content := "// id: c4-payments\n// schema: structurizr\nworkspace \"Payments\" {\n"
	writeDoc(t, root, "model.c4", content)
	docs, _, err := Discover(root, []string{"**/*.c4"}, map[string]string{"c4": "dsl"})
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 || docs[0].ID != "c4-payments" || docs[0].Schema != "structurizr" {
		t.Fatalf("docs = %+v", docs)
	}
}

func TestDSLFieldsOutsideLeadingBlockAreInvisible(t *testing.T) {
	raw := "workspace {\n// id: too-late\n}\n"
	if _, err := parseDocument("x.c4", "dsl", []byte(raw)); err == nil {
		t.Fatal("engine fields must live in the leading comment block")
	}
}

func TestAnchorAndAliasInFrontmatterRejected(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "a.md", "---\nbase: &x v\nid: *x\n---\n")
	if _, _, err := Discover(root, []string{"**/*.md"}, map[string]string{"md": "markdown"}); err == nil {
		t.Fatal("aliases must be fatal")
	}
}

// A merge key with an inline map carries no alias or anchor: without the
// merge check it silently merged its fields into the mapping — a construct
// declared fatal must not slip through.
func TestMergeKeyInFrontmatterRejected(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "m.md", "---\n<<: {id: merged, schema: document}\n---\nbody")
	if _, _, err := Discover(root, []string{"**/*.md"}, map[string]string{"md": "markdown"}); err == nil {
		t.Fatal("merge keys must be fatal")
	}
	writeDoc(t, root, "n.md", "---\nid: nested\nwatches:\n  <<: {paths: [\"x/**\"]}\n---\nbody")
	if _, _, err := Discover(root, []string{"**/*.md"}, map[string]string{"md": "markdown"}); err == nil {
		t.Fatal("nested merge keys must be fatal")
	}
}

func TestBOMTolerated(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "bom.md", "\xEF\xBB\xBF---\nid: bom-doc\n---\nbody")
	docs, _, err := Discover(root, []string{"**/*.md"}, map[string]string{"md": "markdown"})
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 || docs[0].ID != "bom-doc" {
		t.Fatalf("docs = %+v", docs)
	}
}

func TestReviewAfterGrammarEnforced(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "bad.md", "---\nid: bad\nwatches:\n  review_after: 30s\n---\n")
	if _, _, err := Discover(root, []string{"**/*.md"}, map[string]string{"md": "markdown"}); err == nil {
		t.Fatal("seconds are not in the review_after grammar")
	}
}

// Whole-document formats: engine fields are a subset; user fields are opaque.
func TestYAMLUserFieldsAreOpaque(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "tree.yaml", "id: tree\nschema: none\nschema_version: 1\nsource: \"designs/x.md\"\nnodes:\n  - node_id: L0\n")
	docs, _, err := Discover(root, []string{"**/*"}, map[string]string{"yaml": "yaml", "md": "markdown"})
	if err != nil {
		t.Fatalf("user fields must be opaque to the engine: %v", err)
	}
	if len(docs) != 1 || docs[0].ID != "tree" || docs[0].Schema != "none" {
		t.Fatalf("docs = %+v", docs)
	}
}

func TestYAMLDuplicateKeyFatal(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "dup.yaml", "id: dup\nschema: none\nschema: none\n")
	if _, _, err := Discover(root, []string{"**/*"}, map[string]string{"yaml": "yaml", "md": "markdown"}); err == nil ||
		!strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("duplicate top-level key must be fatal, got %v", err)
	}
}

func TestYAMLAnchorInUserSectionStillFatal(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "anch.yaml", "id: anch\nschema: none\nuser_block: &a [1, 2]\nref: *a\n")
	if _, _, err := Discover(root, []string{"**/*"}, map[string]string{"yaml": "yaml", "md": "markdown"}); err == nil {
		t.Fatal("anchors/aliases anywhere in a yaml document must stay fatal")
	}
}

func TestDiscoverAllMultiRoot(t *testing.T) {
	store := t.TempDir()
	primary := filepath.Join(store, ".vanguard", "docs")
	extra := filepath.Join(store, "docs", "design")
	writeDoc(t, primary, "main.md", mdFront("main-doc"))
	writeDoc(t, extra, "extra.md", mdFront("extra-doc"))
	roots := []RootSpec{
		{Dir: primary, Globs: []string{"**/*.md"}},
		{Dir: extra, Globs: []string{"**/*.md"}, RepoRel: "docs/design"},
	}
	docs, warnings, err := DiscoverAll(roots, map[string]string{"md": "markdown"})
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %+v", warnings)
	}
	if len(docs) != 2 {
		t.Fatalf("docs = %+v", docs)
	}
	// Primary root first; additional-root documents carry the repo path.
	if docs[0].ID != "main-doc" || docs[0].RepoPath != "" {
		t.Fatalf("docs[0] = %+v", docs[0])
	}
	if docs[0].DisplayPath() != "main.md" {
		t.Fatalf("primary display path = %q, want main.md (0.4.1 behavior)", docs[0].DisplayPath())
	}
	if docs[1].ID != "extra-doc" || docs[1].RepoPath != "docs/design/extra.md" {
		t.Fatalf("docs[1] = %+v", docs[1])
	}
	if docs[1].DisplayPath() != "docs/design/extra.md" {
		t.Fatalf("extra display path = %q", docs[1].DisplayPath())
	}
}

func TestDiscoverAllDuplicateIDAcrossRootsFatal(t *testing.T) {
	store := t.TempDir()
	primary := filepath.Join(store, ".vanguard", "docs")
	extra := filepath.Join(store, "guides")
	writeDoc(t, primary, "a.md", mdFront("same"))
	writeDoc(t, extra, "b.md", mdFront("same"))
	roots := []RootSpec{
		{Dir: primary, Globs: []string{"**/*.md"}},
		{Dir: extra, Globs: []string{"**/*.md"}, RepoRel: "guides"},
	}
	if _, _, err := DiscoverAll(roots, map[string]string{"md": "markdown"}); err == nil ||
		!strings.Contains(err.Error(), "duplicate document id") {
		t.Fatalf("cross-root duplicate id must be fatal, got %v", err)
	}
}

func TestDiscoverAllWarningsCarryRootPrefix(t *testing.T) {
	store := t.TempDir()
	primary := filepath.Join(store, ".vanguard", "docs")
	extra := filepath.Join(store, "guides")
	writeDoc(t, primary, "keep.md", mdFront("keep"))
	writeDoc(t, extra, "scratch.toml", "id: x\n")
	roots := []RootSpec{
		{Dir: primary, Globs: []string{"**/*"}},
		{Dir: extra, Globs: []string{"**/*"}, RepoRel: "guides"},
	}
	_, warnings, err := DiscoverAll(roots, map[string]string{"md": "markdown"})
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 || warnings[0].File != "guides/scratch.toml" {
		t.Fatalf("warnings = %+v, want the root-prefixed location", warnings)
	}
}

// watches: in the comment DSL must fail loud — silently dropping the line
// would turn a watched document unwatched forever (check reads it as fresh).
func TestCommentDSLWatchesFailsLoud(t *testing.T) {
	src := "// id: x\n// schema: envelope-v1\n// target: .\n// watches: docs/**\n"
	if _, _, err := parseDSLBlock([]byte(src)); err == nil {
		t.Fatal("comment-DSL watches must fail loud, not be swallowed")
	}
}
