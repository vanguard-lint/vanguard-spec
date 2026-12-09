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
		if _, _, err := w.resolveInside(p); err == nil {
			t.Fatalf("path %q must be rejected", p)
		}
	}
	if _, _, err := w.resolveInside("sub/nested.txt"); err != nil {
		t.Fatalf("valid path rejected: %v", err)
	}
}

// A symlink inside the workspace that resolves outside it must refuse, and
// an internal symlink must keep working (bug sweep: the containment check
// was lexical, so read_file followed evil -> ../secrets).
func TestReadFileRefusesSymlinkEscape(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("top secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "inside.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "evil")); err != nil {
		t.Fatal(err)
	}
	w := wsTools(t, root)
	if _, err := (readFileTool{w}).Execute(context.Background(), json.RawMessage(`{"path":"evil"}`)); err == nil {
		t.Fatal("read_file must refuse a symlink that resolves outside the workspace")
	} else if !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("refusal must name the symlink escape, got: %v", err)
	}
	// An internal symlink keeps working.
	if err := os.Symlink(filepath.Join(root, "inside.txt"), filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	if out, err := (readFileTool{w}).Execute(context.Background(), json.RawMessage(`{"path":"alias"}`)); err != nil || !strings.Contains(out, "hello") {
		t.Fatalf("internal symlink must stay readable, got %q, %v", out, err)
	}
}

// The sensitive-file check must also fire on the resolved location: a
// symlink with an innocuous name that targets credential material refuses.
func TestReadFileRefusesSensitiveViaSymlink(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".aws"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".aws", "credentials"), []byte("[default]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, ".aws", "credentials"), filepath.Join(root, "creds")); err != nil {
		t.Fatal(err)
	}
	w := wsTools(t, root)
	if _, err := (readFileTool{w}).Execute(context.Background(), json.RawMessage(`{"path":"creds"}`)); err == nil || !strings.Contains(err.Error(), "sensitive") {
		t.Fatalf("resolved sensitive target must refuse, got: %v", err)
	}
}

// grep_repo walks the workspace without following symlinks: a link to a
// file outside the workspace must not leak content into tool output.
func TestGrepRepoSkipsSymlinks(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "needle.txt"), []byte("NEEDLE_TOKEN\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "doc.md"), []byte("nothing here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "needle.txt"), filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}
	w := wsTools(t, root)
	out, err := (grepRepoTool{w}).Execute(context.Background(), json.RawMessage(`{"pattern":"NEEDLE_TOKEN"}`))
	if err != nil {
		t.Fatalf("grep: %v", err)
	}
	if strings.Contains(out, "NEEDLE_TOKEN") || strings.Contains(out, "link.txt") {
		t.Fatalf("grep must not follow symlinks out of the workspace: %q", out)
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
	if reg.Len() != 6 {
		t.Fatalf("expected 6 tools, got %d", reg.Len())
	}
	for _, name := range []string{ToolReadFile, ToolListDir, ToolGrepRepo, ToolGetLintReport, ToolGetRefReport, ToolProposeFix} {
		if _, ok := reg.Get(name); !ok {
			t.Fatalf("tool %s missing", name)
		}
	}
}

// Credential material beyond the classic names must be refused:
// .git/config carries remote URLs that can embed tokens, and terraform
// state files carry everything they ever created.
func TestSensitivePathsConfigAndTfstate(t *testing.T) {
	for _, p := range []string{".git/config", "infra/main.tfstate", "infra/main.tfstate.backup"} {
		if !isSensitivePath(p) {
			t.Fatalf("%q must be sensitive", p)
		}
	}
	if isSensitivePath("docs/git-config-guide.md") {
		t.Fatal("prose about config must stay readable")
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "config"), []byte("[remote \"o\"]\nurl = https://user:token@host/repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w := wsTools(t, root)
	if _, err := (readFileTool{w}).Execute(context.Background(), json.RawMessage(`{"path":".git/config"}`)); err == nil {
		t.Fatal(".git/config must be refused")
	}
}

// list_dir hides credential material from the model even as a name: a
// listing is a menu of what to read next.
func TestListDirHidesSensitiveFiles(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"doc.md", ".env", "state.tfstate"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w := wsTools(t, root)
	out, err := (listDirTool{w}).Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("list_dir: %v", err)
	}
	if !strings.Contains(out, "doc.md") || strings.Contains(out, ".env") || strings.Contains(out, "state.tfstate") {
		t.Fatalf("sensitive names must be hidden from listings: %q", out)
	}
}

// A byte-cap-truncated read must say so: a silent prefix reads as the
// whole file.
func TestReadFileTruncationNotice(t *testing.T) {
	root := t.TempDir()
	big := strings.Repeat("line\n", maxReadFileBytes/4)
	if err := os.WriteFile(filepath.Join(root, "big.md"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	w := wsTools(t, root)
	out, err := (readFileTool{w}).Execute(context.Background(), json.RawMessage(`{"path":"big.md"}`))
	if err != nil {
		t.Fatalf("read_file: %v", err)
	}
	if !strings.Contains(out, "(file truncated at ") {
		t.Fatalf("truncation must be reported: %q", out[len(out)-120:])
	}
}

// Git config is credential material at ANY depth: a submodule's or nested
// checkout's .git/config carries the same remote-URL tokens as the root
// one.
func TestSensitivePathGitConfigAtDepth(t *testing.T) {
	for _, p := range []string{"sub/.git/config", "vendor/pkg/.git/config", ".git/gitcredentials"} {
		if !isSensitivePath(p) {
			t.Fatalf("%q must be sensitive", p)
		}
	}
	if isSensitivePath("docs/advanced/git/config-notes.md") {
		t.Fatal("prose directories must stay readable")
	}
}
