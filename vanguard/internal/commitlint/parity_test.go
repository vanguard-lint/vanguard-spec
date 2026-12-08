package commitlint

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Golden corpus: every message is committed to a throwaway repo and run
// through BOTH checkers. A divergence means the hook and the CI checker
// disagree — exactly the drift this test exists to catch (bug sweep F11).
// The local hook may be stricter about nothing: accept/reject must match.
var corpus = []struct {
	name       string
	message    string
	wantAccept bool
}{
	{"valid", "fix(engine): valid lowercase subject\n", true},
	// The user-facing standard blocks an uppercase subject start — python
	// must reject it exactly like the hook does.
	{"uppercase start", "fix(engine): Subject starts uppercase\n", false},
	{"trailing period", "fix(engine): ends with a period.\n", false},
	{"ascii over limit", "fix(engine): " + strings.Repeat("a", 61) + "\n", false},
	// 72 chars but 92 bytes: byte-counting (wc -c) rejects what the
	// char-counting rule accepts. Diacritics must not trip the limit.
	{"utf8 under char limit", "fix(engine): cap nhat " + strings.Repeat("ớ", 20) + strings.Repeat("a", 30) + "\n", true},
	{"unknown type", "wibble(engine): not an allowlisted type\n", false},
	{"merge commit skipped", "Merge branch 'feature'\n", true},
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	root := filepath.Dir(thisFile) // vanguard/internal/commitlint
	for i := 0; i < 3; i++ {
		root = filepath.Dir(root)
	}
	if _, err := os.Stat(filepath.Join(root, ".githooks", "commit-msg")); err != nil {
		t.Fatalf("repo root not found from %s: %v", root, err)
	}
	return root
}

// runHook runs the commit-msg hook against a message file in dir.
func runHook(t *testing.T, sh, hook, dir, message string) error {
	t.Helper()
	msgFile := filepath.Join(dir, "commit-msg-file")
	if err := os.WriteFile(msgFile, []byte(message), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(sh, hook, msgFile)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+filepath.Dir(sh)+string(os.PathListSeparator)+os.Getenv("PATH"))
	return cmd.Run()
}

// runPython runs scripts/commitlint.py with the sha on stdin, inside dir.
// A traceback is a crash, not a verdict — fatal so parity is never judged
// on a crashed checker.
func runPython(t *testing.T, py, script, dir, sha string) error {
	t.Helper()
	cmd := exec.Command(py, script)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(sha + "\n")
	out, err := cmd.CombinedOutput()
	if strings.Contains(string(out), "Traceback") {
		t.Fatalf("commitlint.py crashed: %s", out)
	}
	return err
}


// probe runs argv with the first candidate's sibling bin dirs prepended to
// PATH (a raw sh.exe from Git's usr/bin has no MSYS PATH of its own).
func probe(t *testing.T, argv ...string) (string, bool) {
	t.Helper()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), "PATH="+filepath.Dir(argv[0])+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), false
	}
	return string(out), true
}

// findShell locates a Unix shell that can actually run the hook. On Windows
// the first "sh" on PATH may be a WSL shim, which cannot open Windows paths;
// accept MSYS/MINGW (Git for Windows) or real Linux (CI), never WSL.
func findShell(t *testing.T) string {
	t.Helper()
	try := func(path string) bool {
		if path == "" {
			return false
		}
		out, ok := probe(t, path, "-c", "uname -s; uname -r")
		if !ok {
			return false
		}
		if strings.Contains(out, "MINGW") || strings.Contains(out, "MSYS") {
			return true
		}
		return strings.HasPrefix(out, "Linux") && !strings.Contains(strings.ToLower(out), "microsoft")
	}
	for _, name := range []string{"sh", "bash"} {
		if p, err := exec.LookPath(name); err == nil && try(p) {
			return p
		}
	}
	if git, err := exec.LookPath("git"); err == nil && runtime.GOOS == "windows" {
		for _, cand := range []string{
			filepath.Join(filepath.Dir(git), "..", "usr", "bin", "sh.exe"),
			filepath.Join(filepath.Dir(git), "..", "..", "usr", "bin", "sh.exe"),
		} {
			if p, aerr := filepath.Abs(cand); aerr == nil && try(p) {
				return p
			}
		}
	}
	t.Skip("no usable Unix shell for the commit-msg hook")
	return ""
}

// findPython locates a working python (the Windows Store stub exits non-zero
// with no output, which the probe rejects).
func findPython(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"python3", "python"} {
		if p, err := exec.LookPath(name); err == nil {
			if out, ok := probe(t, p, "-c", "print(1)"); ok && strings.Contains(out, "1") {
				return p
			}
		}
	}
	t.Skip("no working python on PATH")
	return ""
}

func TestHookAndPythonAgree(t *testing.T) {
	sh := findShell(t)
	py := findPython(t)
	root := findRepoRoot(t)
	hook := filepath.Join(root, ".githooks", "commit-msg")
	lint := filepath.Join(root, "scripts", "commitlint.py")

	dir := t.TempDir()
	noHooks := filepath.Join(dir, "no-hooks")
	if err := os.MkdirAll(noHooks, 0o755); err != nil {
		t.Fatal(err)
	}
	gitcfg := []string{
		"-c", "user.email=test@example.com",
		"-c", "user.name=test",
		"-c", "commit.gpgsign=false",
		"-c", "core.hooksPath=" + noHooks,
	}
	run := func(args ...string) string {
		cmd := exec.Command("git", append(gitcfg, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init")
	run("config", "core.hooksPath", noHooks)

	runWithStdin := func(stdin string, args ...string) string {
		cmd := exec.Command("git", append(gitcfg, args...)...)
		cmd.Dir = dir
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	for _, tc := range corpus {
		t.Run(tc.name, func(t *testing.T) {
			file := strings.ReplaceAll(tc.name, " ", "-") + ".txt"
			if err := os.WriteFile(filepath.Join(dir, file), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			run("add", file)
			runWithStdin(tc.message, "commit", "-F", "-")
			sha := run("rev-parse", "HEAD")

			hookErr := runHook(t, sh, hook, dir, tc.message)
			hookAccept := hookErr == nil

			pyErr := runPython(t, py, lint, dir, sha)
			pyAccept := pyErr == nil

			if hookAccept != pyAccept {
				t.Errorf("hook and commitlint.py disagree on %q:\n  hook  accept=%v (err=%v)\n  python accept=%v (err=%v)\n(hook stderr above; python output not shown — rerun with python %s)",
					strings.TrimSpace(tc.message), hookAccept, hookErr, pyAccept, pyErr, lint)
			}
			if pyAccept != tc.wantAccept {
				t.Errorf("commitlint.py verdict wrong for %q: accept=%v want %v",
					strings.TrimSpace(tc.message), pyAccept, tc.wantAccept)
			}
			if hookAccept != tc.wantAccept {
				t.Errorf("hook verdict wrong for %q: accept=%v want %v",
					strings.TrimSpace(tc.message), hookAccept, tc.wantAccept)
			}
		})
	}
}
