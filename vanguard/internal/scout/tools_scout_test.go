package scout

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"doc.md":         "# Title\nhello world TODO\n",
		"sub/nested.txt": "nested content\n",
		"secret.bin":     "\xff\xfe\x01not utf8",
		"artifact.md":    "line one\nold rule\nline three\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func wsTools(t *testing.T, root string) *workspaceTools {
	t.Helper()
	return &workspaceTools{root: root, artifact: "line one\nold rule\nline three\n", proposals: &Proposals{}}
}

func TestResolveInsideRejectsTraversal(t *testing.T) {
	w := wsTools(t, testWorkspace(t))
	for _, p := range []string{"..", "../outside.txt", "sub/../../escape", "/abs/path", ""} {
		if _, err := w.resolveInside(p); err == nil {
			t.Fatalf("path %q must be rejected", p)
		}
	}
	if _, err := w.resolveInside("sub/nested.txt"); err != nil {
		t.Fatalf("valid path rejected: %v", err)
	}
}

func TestReadFileTool(t *testing.T) {
	w := wsTools(t, testWorkspace(t))
	out, err := (readFileTool{w}).Execute(context.Background(), json.RawMessage(`{"path":"doc.md","from_line":2,"to_line":2}`))
	if err != nil {
		t.Fatalf("read_file: %v", err)
	}
	if !strings.Contains(out, "hello world TODO") || strings.Contains(out, "# Title") {
		t.Fatalf("line range not honored: %q", out)
	}
	if _, err := (readFileTool{w}).Execute(context.Background(), json.RawMessage(`{"path":"../escape.txt"}`)); err == nil {
		t.Fatal("traversal must fail")
	}
	if _, err := (readFileTool{w}).Execute(context.Background(), json.RawMessage(`{"path":"secret.bin"}`)); err == nil {
		t.Fatal("binary file must fail the UTF-8 check")
	}
	if _, err := (readFileTool{w}).Execute(context.Background(), json.RawMessage(`{"path":"missing.txt"}`)); err == nil {
		t.Fatal("missing file must fail")
	}
}

func TestGrepRepoTool(t *testing.T) {
	w := wsTools(t, testWorkspace(t))
	out, err := (grepRepoTool{w}).Execute(context.Background(), json.RawMessage(`{"pattern":"TODO"}`))
	if err != nil {
		t.Fatalf("grep: %v", err)
	}
	if !strings.Contains(out, "doc.md:2\n") {
		t.Fatalf("expected doc.md:2 hit, got %q", out)
	}
	// Glob restricts candidates; secret.bin never matches anyway (binary).
	out, err = (grepRepoTool{w}).Execute(context.Background(), json.RawMessage(`{"pattern":".","glob":"*.md"}`))
	if err != nil {
		t.Fatalf("grep glob: %v", err)
	}
	if strings.Contains(out, "secret.bin") {
		t.Fatalf("binary must be skipped: %q", out)
	}
	if _, err := (grepRepoTool{w}).Execute(context.Background(), json.RawMessage(`{"pattern":"["}`)); err == nil {
		t.Fatal("bad regex must fail")
	}
}

func TestProposeFixPreview(t *testing.T) {
	w := wsTools(t, testWorkspace(t))
	out, err := (proposeFixTool{w}).Execute(context.Background(),
		json.RawMessage(`{"from_line":2,"to_line":2,"replacement":"new rule","rationale":"the old rule contradicts line 1"}`))
	if err != nil {
		t.Fatalf("propose_fix: %v", err)
	}
	if !strings.Contains(out, "-old rule") || !strings.Contains(out, "+new rule") {
		t.Fatalf("preview diff wrong: %q", out)
	}
	pl := w.proposals.List()
	if len(pl) != 1 || pl[0].Span.FromLine != 2 || pl[0].Replacement != "new rule" {
		t.Fatalf("proposal not recorded: %+v", pl)
	}
	// Edge cases: empty rationale, invalid span.
	if _, err := (proposeFixTool{w}).Execute(context.Background(),
		json.RawMessage(`{"from_line":2,"to_line":2,"replacement":"x","rationale":"  "}`)); err == nil {
		t.Fatal("empty rationale must fail")
	}
	if _, err := (proposeFixTool{w}).Execute(context.Background(),
		json.RawMessage(`{"from_line":99,"to_line":100,"replacement":"x","rationale":"r"}`)); err == nil {
		t.Fatal("out-of-range span must fail")
	}
	// The artifact on disk must be untouched.
	data, _ := os.ReadFile(filepath.Join(w.root, "artifact.md"))
	if !strings.Contains(string(data), "old rule") {
		t.Fatal("propose_fix must never write to disk")
	}
}

func TestSeatToolRegistry(t *testing.T) {
	w := wsTools(t, testWorkspace(t))
	reg, err := buildSeatTools(w, "clarity")
	if err != nil {
		t.Fatalf("buildSeatTools: %v", err)
	}
	if reg.Len() != 7 {
		t.Fatalf("expected 7 tools, got %d", reg.Len())
	}
	for _, name := range []string{ToolReadFile, ToolListDir, ToolGrepRepo, ToolGetLintReport, ToolGetRefReport, ToolGetProbeReport, ToolProposeFix} {
		if _, ok := reg.Get(name); !ok {
			t.Fatalf("tool %s missing", name)
		}
	}
}
