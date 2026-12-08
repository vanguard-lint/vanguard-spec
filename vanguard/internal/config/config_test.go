package config

import (
	"strings"
	"testing"
)

// A second YAML document after "---" must be fatal: a single Decode call
// silently ignored it, so config the reviewer approved was never applied.
func TestMultiDocumentConfigRejected(t *testing.T) {
	if _, err := Decode([]byte("version: 1\n---\nversion: 1\n")); err == nil {
		t.Fatal("a second yaml document must be fatal")
	}
	if _, err := Decode([]byte("version: 1\n")); err != nil {
		t.Fatalf("single-document config rejected: %v", err)
	}
}

func TestDefaults(t *testing.T) {
	cfg, err := Decode([]byte("version: 1\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Version != 1 {
		t.Fatalf("version = %d", cfg.Version)
	}
	if len(cfg.Discovery) != 1 || cfg.Discovery[0] != "**/*.md" {
		t.Fatalf("default discovery = %v", cfg.Discovery)
	}
	if cfg.ClockSkewTolerance.String() != "5m0s" {
		t.Fatalf("default skew tolerance = %v", cfg.ClockSkewTolerance)
	}
	if cfg.Formats["md"] != "markdown" {
		t.Fatalf("default formats = %v", cfg.Formats)
	}
}

func TestMissingVersionIsAdvisory(t *testing.T) {
	cfg, err := Decode([]byte("discovery:\n  include: [\"specs/*.md\"]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Warnings) == 0 {
		t.Fatal("missing version must warn")
	}
	if cfg.Version != 1 {
		t.Fatalf("missing version assumes 1, got %d", cfg.Version)
	}
}

func TestUnknownMajorVersionFails(t *testing.T) {
	if _, err := Decode([]byte("version: 2\n")); err == nil {
		t.Fatal("version 2 must fail closed")
	}
}

func TestBindings(t *testing.T) {
	cfg, err := Decode([]byte(
		"version: 1\n" +
			"bindings:\n" +
			"  refund-suite:\n" +
			"    cmd: [go, test, ./payments/...]\n" +
			"    cwd: store\n" +
			"    timeout: 30s\n"))
	if err != nil {
		t.Fatal(err)
	}
	b, ok := cfg.Bindings["refund-suite"]
	if !ok {
		t.Fatal("binding missing")
	}
	if len(b.Cmd) != 3 || b.Cmd[0] != "go" || b.Cmd[2] != "./payments/..." {
		t.Fatalf("cmd = %v", b.Cmd)
	}
	if b.CWD != "store" {
		t.Fatalf("cwd = %q", b.CWD)
	}
	if b.Timeout.String() != "30s" {
		t.Fatalf("timeout = %v", b.Timeout)
	}
}

func TestBindingRejections(t *testing.T) {
	cases := map[string]string{
		"empty cmd":     "version: 1\nbindings:\n  x:\n    cmd: []\n",
		"bad cwd":       "version: 1\nbindings:\n  x:\n    cmd: [go]\n    cwd: docs\n",
		"bad name":      "version: 1\nbindings:\n  \"Bad Name\":\n    cmd: [go]\n",
		"bad timeout":   "version: 1\nbindings:\n  x:\n    cmd: [go]\n    timeout: 5minutes\n",
		"unknown field": "version: 1\nbindings:\n  x:\n    cmd: [go]\n    shell: bash\n",
	}
	for name, doc := range cases {
		if _, err := Decode([]byte(doc)); err == nil {
			t.Fatalf("%s: must fail", name)
		}
	}
}

func TestAnchorsAndAliasesRejected(t *testing.T) {
	anchorDoc := "version: 1\ndiscovery: &d\n  include: [\"**/*.md\"]\nother: *d\n"
	// "other" is an unknown key too; the alias check must fire regardless of order.
	if _, err := Decode([]byte(anchorDoc)); err == nil {
		t.Fatal("aliases must be rejected")
	}
}

func TestDiscoveryCannotEscapeDocs(t *testing.T) {
	for _, g := range []string{"../outside/**", "specs/../../etc/**"} {
		if _, err := Decode([]byte("version: 1\ndiscovery:\n  include: [\"" + g + "\"]\n")); err == nil {
			t.Fatalf("discovery glob %q must be rejected", g)
		}
	}
}

// The escape guard must see through brace expansion: {..,docs}/** expands
// to ["../**", "docs/**"], and the raw glob never contains a literal "../"
// (bug sweep: the lexical check ran on the raw string and the expanded
// result was discarded, so the brace form slipped an out-of-docs pattern
// into discovery).
func TestDiscoveryCannotEscapeViaBraceExpansion(t *testing.T) {
	cases := []string{
		"{..,docs}/**",
		"{docs,../secrets}/**/*.md",
		"specs/{a,..}/*.md",
	}
	for _, g := range cases {
		err := validateDiscoveryGlob(g)
		if err == nil {
			t.Fatalf("discovery glob %q must be rejected", g)
		}
		if !strings.Contains(err.Error(), "must not escape") {
			t.Fatalf("rejection of %q must name the escape, got: %v", g, err)
		}
	}
	// The benign half of the same syntax keeps working.
	cfg, err := Decode([]byte("version: 1\ndiscovery:\n  include: [\"{docs,guides}/**/*.md\"]\n"))
	if err != nil {
		t.Fatalf("benign brace glob rejected: %v", err)
	}
	if len(cfg.Discovery) != 1 || cfg.Discovery[0] != "{docs,guides}/**/*.md" {
		t.Fatalf("discovery = %v", cfg.Discovery)
	}
}

func TestUnknownFormatRejected(t *testing.T) {
	if _, err := Decode([]byte("version: 1\nformats:\n  md: prose\n")); err == nil {
		t.Fatal("unknown format must fail")
	}
}

func TestFormatOverridesMerge(t *testing.T) {
	cfg, err := Decode([]byte("version: 1\nformats:\n  mdx: markdown\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Formats["md"] != "markdown" || cfg.Formats["mdx"] != "markdown" {
		t.Fatalf("formats = %v", cfg.Formats)
	}
}

func TestIDGrammar(t *testing.T) {
	good := []string{"a", "payments-spec", "glossary.core", "x_1-y", "0abc"}
	for _, id := range good {
		if err := validateID(id); err != nil {
			t.Fatalf("validateID(%q): %v", id, err)
		}
	}
	bad := []string{"", "_lead", "-lead", ".lead", "Has-Upper", "has space", "a/b", "toolong-" + string(make([]byte, 120))}
	for _, id := range bad {
		if err := validateID(id); err == nil {
			t.Fatalf("validateID(%q) must fail", id)
		}
	}
}

func TestDocRootsDecoded(t *testing.T) {
	cfg, err := Decode([]byte(
		"version: 1\n" +
			"doc_roots:\n" +
			"  - path: docs/design\n" +
			"  - path: guides\n" +
			"    discovery: [\"**/*.md\"]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.DocRoots) != 2 {
		t.Fatalf("doc_roots = %+v", cfg.DocRoots)
	}
	if cfg.DocRoots[0].Path != "docs/design" || cfg.DocRoots[0].Discovery != nil {
		t.Fatalf("root[0] = %+v", cfg.DocRoots[0])
	}
	if cfg.DocRoots[1].Path != "guides" || len(cfg.DocRoots[1].Discovery) != 1 {
		t.Fatalf("root[1] = %+v", cfg.DocRoots[1])
	}
}

func TestDocRootsGrammarFatals(t *testing.T) {
	cases := []struct{ name, yaml string }{
		{"empty path", "version: 1\ndoc_roots:\n  - path: \"\"\n"},
		{"absolute", "version: 1\ndoc_roots:\n  - path: /etc/specs\n"},
		{"windows drive", "version: 1\ndoc_roots:\n  - path: C:/specs\n"},
		{"escape", "version: 1\ndoc_roots:\n  - path: ../outside\n"},
		{"duplicate after normalization", "version: 1\ndoc_roots:\n  - path: docs\n  - path: ./docs/\n"},
		{"bad per-root glob", "version: 1\ndoc_roots:\n  - path: docs\n    discovery: [\"../x/**\"]\n"},
	}
	for _, tc := range cases {
		if _, err := Decode([]byte(tc.yaml)); err == nil {
			t.Errorf("%s: must fail closed", tc.name)
		}
	}
}
