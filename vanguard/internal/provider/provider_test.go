package provider

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

func signature() *object.Signature {
	return &object.Signature{Name: "t", Email: "t@t", When: time.Now()}
}

// initRepo creates a git repository with one committed file layout:
// src/payments/api.go, src/payments/README.md, docs/guide.md
// and returns (root, commit1 SHA).
func initRepo(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	repo, err := git.PlainInit(root, false)
	if err != nil {
		t.Fatal(err)
	}
	w, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, "src/payments/api.go", "package payments\n")
	write(t, root, "src/payments/README.md", "# payments\n")
	write(t, root, "docs/guide.md", "# guide\n")
	if _, err := w.Add("."); err != nil {
		t.Fatal(err)
	}
	c, err := w.Commit("initial", &git.CommitOptions{Author: signature()})
	if err != nil {
		t.Fatal(err)
	}
	return root, c.String()
}

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func openGit(t *testing.T, root string) *GitProvider {
	t.Helper()
	p, err := OpenGit(root, ".vanguard")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestGitHead(t *testing.T) {
	root, c1 := initRepo(t)
	p := openGit(t, root)
	head, err := p.HEAD()
	if err != nil {
		t.Fatal(err)
	}
	if head != c1 {
		t.Fatalf("HEAD = %s, want %s", head, c1)
	}
}

func TestScopeHashSubtreeVsEnumerated(t *testing.T) {
	root, _ := initRepo(t)
	p := openGit(t, root)

	sub, err := p.ScopeHash([]string{"src/payments/**"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sub, "sha256v2:") {
		t.Fatalf("combined hash must be kind-prefixed: %s", sub)
	}
	// A different scope must hash differently.
	other, err := p.ScopeHash([]string{"docs/**"})
	if err != nil {
		t.Fatal(err)
	}
	if other == sub {
		t.Fatal("different scopes must hash differently")
	}
	// Same content, same hash: deterministic across calls.
	again, err := p.ScopeHash([]string{"src/payments/**"})
	if err != nil || again != sub {
		t.Fatalf("scope hash must be deterministic: %s vs %s", again, sub)
	}
}

func TestScopeHashReactsToChange(t *testing.T) {
	root, _ := initRepo(t)
	p := openGit(t, root)
	before, err := p.ScopeHash([]string{"src/payments/**/*.go"})
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, "src/payments/gateway.go", "package payments\n")
	// Worktree changes do not move the HEAD tree: the hash is decided at
	// HEAD — commit to see it move.
	commitAll(t, p, "add gateway")
	// The commit is an external state change: a provider is one run's
	// snapshot (canon: "Memoization within a run"), so the next run
	// re-opens.
	p = openGit(t, root)
	after, err := p.ScopeHash([]string{"src/payments/**/*.go"})
	if err != nil {
		t.Fatal(err)
	}
	if before == after {
		t.Fatal("committed churn must move the scope hash")
	}
}

func TestDirtyDetection(t *testing.T) {
	root, _ := initRepo(t)
	p := openGit(t, root)

	// Clean worktree → no churn in scope.
	dirty, _, err := p.Dirty([]string{"src/payments/**"})
	if err != nil || len(dirty) != 0 {
		t.Fatalf("clean worktree: %v %v", dirty, err)
	}

	// Uncommitted churn inside the scope.
	write(t, root, "src/payments/api.go", "package payments // changed\n")
	p = openGit(t, root) // new run snapshot after external churn
	dirty, _, err = p.Dirty([]string{"src/payments/**"})
	if err != nil || len(dirty) != 1 || dirty[0] != "src/payments/api.go" {
		t.Fatalf("dirty = %v %v", dirty, err)
	}

	// Unrelated churn stays out of the scope.
	write(t, root, "docs/guide.md", "# changed\n")
	p = openGit(t, root) // new run snapshot after external churn
	dirty, _, err = p.Dirty([]string{"src/payments/**"})
	if err != nil || len(dirty) != 1 {
		t.Fatalf("scope filtering failed: %v", dirty)
	}

	// Untracked files count as churn (git's classification).
	write(t, root, "src/payments/new.go", "package payments\n")
	p = openGit(t, root) // new run snapshot after external churn
	dirty, _, err = p.Dirty([]string{"src/payments/**"})
	if err != nil || len(dirty) != 2 {
		t.Fatalf("untracked must count: %v", dirty)
	}
}

// A committed file deleted from the worktree must read as churn, not as an
// IO failure: FileStatus rides the same byte-comparison helper and used to
// surface the ENOENT as a fatal "unreadable" during observe (bug sweep F3
// fixed Dirty; the same pattern lived here).
func TestFileStatusReportsDeletedCommittedFile(t *testing.T) {
	root, _ := initRepo(t)
	p := openGit(t, root)
	write(t, root, "docs/watched.md", "# watched\n")
	commitAll(t, p, "add watched doc")
	p = openGit(t, root)

	status, err := p.FileStatus("docs/watched.md")
	if err != nil || status != "clean" {
		t.Fatalf("committed clean file: %q %v", status, err)
	}

	if err := os.Remove(filepath.Join(root, "docs", "watched.md")); err != nil {
		t.Fatal(err)
	}
	p = openGit(t, root) // new run snapshot after external churn
	status, err = p.FileStatus("docs/watched.md")
	if err != nil {
		t.Fatalf("deleted committed file must not be an io failure: %v", err)
	}
	if status == "clean" {
		t.Fatalf("deleted committed file must not read clean: %q", status)
	}
}

func TestAnchorReachable(t *testing.T) {
	root, c1 := initRepo(t)
	p := openGit(t, root)
	if ok, err := p.AnchorReachable(c1); err != nil || !ok {
		t.Fatalf("initial commit is an ancestor: %v %v", ok, err)
	}
	// A dangling commit (not in HEAD's history) is not reachable.
	dangling := t.TempDir()
	repo2, err := git.PlainInit(dangling, false)
	if err != nil {
		t.Fatal(err)
	}
	w, _ := repo2.Worktree()
	write(t, dangling, "x.txt", "x")
	_, _ = w.Add(".")
	c2, err := w.Commit("dangling", &git.CommitOptions{Author: signature()})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := p.AnchorReachable(c2.String()); err != nil || ok {
		t.Fatalf("foreign commit must not be reachable: %v %v", ok, err)
	}
}

func TestAttribution(t *testing.T) {
	root, c1 := initRepo(t)
	p := openGit(t, root)
	write(t, root, "src/payments/gateway.go", "package payments\n")
	c2 := commitAll(t, p, "add gateway")
	write(t, root, "docs/guide.md", "# guide v2\n")
	c3 := commitAll(t, p, "docs update")

	paths, commits, err := p.Attribution(c1, "", []string{"src/payments/**"})
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || paths[0] != "src/payments/gateway.go" {
		t.Fatalf("changed paths = %v", paths)
	}
	if len(commits) != 1 || commits[0] != c2.String() {
		t.Fatalf("introducing commits = %v (want %s)", commits, c2.String())
	}
	_ = c3
}

// Chronological order: introducing commits list oldest → newest, ties
// broken by OID — the design contract, not an alphabetical accident.
func TestAttributionChronological(t *testing.T) {
	root, c1 := initRepo(t)
	p := openGit(t, root)
	base := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	write(t, root, "src/payments/a.go", "package payments\n")
	w, err := p.repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Add("."); err != nil {
		t.Fatal(err)
	}
	c2, err := w.Commit("first", &git.CommitOptions{
		Author:            signature(),
		Committer:         &object.Signature{Name: "t", Email: "t@x", When: base},
		AllowEmptyCommits: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, "src/payments/b.go", "package payments\n")
	if _, err := w.Add("."); err != nil {
		t.Fatal(err)
	}
	c3, err := w.Commit("second", &git.CommitOptions{
		Author:            signature(),
		Committer:         &object.Signature{Name: "t", Email: "t@x", When: base.Add(2 * time.Hour)},
		AllowEmptyCommits: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, commits, err := p.Attribution(c1, "", []string{"src/payments/**"})
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 2 || commits[0] != c2.String() || commits[1] != c3.String() {
		t.Fatalf("commits must read oldest → newest, got %v (want [%s %s])", commits, c2, c3)
	}
	// The OID tie-break: two commits with identical committer instants
	// still yield a deterministic, OID-sorted list.
	write(t, root, "src/payments/a.go", "package payments // v2\n")
	if _, err := w.Add("."); err != nil {
		t.Fatal(err)
	}
	c4, err := w.Commit("tie-a", &git.CommitOptions{
		Author:            signature(),
		Committer:         &object.Signature{Name: "t", Email: "t@x", When: base.Add(4 * time.Hour)},
		AllowEmptyCommits: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, "src/payments/b.go", "package payments // v2\n")
	if _, err := w.Add("."); err != nil {
		t.Fatal(err)
	}
	c5, err := w.Commit("tie-b", &git.CommitOptions{
		Author:            signature(),
		Committer:         &object.Signature{Name: "t", Email: "t@x", When: base.Add(4 * time.Hour)},
		AllowEmptyCommits: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Two more commits are an external state change: the next attribution
	// is a new run and re-opens the provider (one snapshot per run).
	p = openGit(t, root)
	_, commits, err = p.Attribution(c1, "", []string{"src/payments/**"})
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 4 {
		t.Fatalf("expected [c2 c3 tie-a tie-b], got %v", commits)
	}
	tail := map[string]bool{c4.String(): true, c5.String(): true}
	if !tail[commits[2]] || !tail[commits[3]] {
		t.Fatalf("the equal-instant pair must fill the tail, got %v", commits)
	}
	if commits[2] >= commits[3] {
		t.Fatalf("equal-instant commits must break ties by OID, got %v", commits[2:])
	}
}

// History-question caches (canon: "History questions are cached per answer,
// not per document"): asking the same question repeatedly on one provider —
// one snapshot per run — returns identical answers, the per-commit
// changed-path cache is pre-glob so a different document's globs filter it
// without cross-contamination, and a later anchor walks a suffix through the
// same cache.
func TestHistoryCachesReturnIdenticalAnswers(t *testing.T) {
	root, c1 := initRepo(t)
	p := openGit(t, root)
	// Explicit committer instants: attribution sorts by committer time,
	// and commits created in the same nanosecond would fall to the OID
	// tie-break, making the expected order nondeterministic.
	base := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	write(t, root, "src/payments/gateway.go", "package payments\n")
	c2 := commitAllAt(t, p, "add gateway", base)
	write(t, root, "src/other/thing.go", "package other\n")
	c3 := commitAllAt(t, p, "add thing", base.Add(time.Hour))
	write(t, root, "src/payments/refund.go", "package payments\n")
	c4 := commitAllAt(t, p, "add refund", base.Add(2*time.Hour))

	// Reachability: hit or miss, every ask of the same anchor agrees.
	for i := 0; i < 2; i++ {
		if ok, err := p.AnchorReachable(c1); err != nil || !ok {
			t.Fatalf("c1 must be reachable (ask %d): %v %v", i+1, ok, err)
		}
		if ok, err := p.AnchorReachable(c2.String()); err != nil || !ok {
			t.Fatalf("c2 must be reachable (ask %d): %v %v", i+1, ok, err)
		}
	}

	// The same attribution asked twice — the second walk rides the cache —
	// returns identical paths and commits.
	wantPaths := []string{"src/payments/gateway.go", "src/payments/refund.go"}
	wantCommits := []string{c2.String(), c4.String()}
	for i := 0; i < 2; i++ {
		paths, commits, err := p.Attribution(c1, "", []string{"src/payments/**"})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(paths, wantPaths) || !reflect.DeepEqual(commits, wantCommits) {
			t.Fatalf("attribution ask %d = %v %v, want %v %v", i+1, paths, commits, wantPaths, wantCommits)
		}
	}

	// The cache is pre-glob: another document's globs filter the same
	// cached per-commit sets and must see only its own scope.
	paths, commits, err := p.Attribution(c1, "", []string{"src/other/**"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(paths, []string{"src/other/thing.go"}) || !reflect.DeepEqual(commits, []string{c3.String()}) {
		t.Fatalf("other-scope attribution = %v %v, want [thing] [%s]", paths, commits, c3)
	}

	// A later anchor's attribution is a suffix of the same walk: c2's side
	// of history is the baseline, so only the refund commit survives.
	paths, commits, err = p.Attribution(c2.String(), "", []string{"src/payments/**"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(paths, []string{"src/payments/refund.go"}) || !reflect.DeepEqual(commits, []string{c4.String()}) {
		t.Fatalf("suffix attribution = %v %v, want [refund] [%s]", paths, commits, c4)
	}
}

// commitAllAt commits everything with an explicit committer instant so
// attribution ordering tests are deterministic.
func commitAllAt(t *testing.T, p *GitProvider, msg string, when time.Time) plumbing.Hash {
	t.Helper()
	w, err := p.repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Add("."); err != nil {
		t.Fatal(err)
	}
	c, err := w.Commit(msg, &git.CommitOptions{
		Author:            signature(),
		Committer:         &object.Signature{Name: "t", Email: "t@t", When: when},
		AllowEmptyCommits: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func commitAll(t *testing.T, p *GitProvider, msg string) plumbing.Hash {
	t.Helper()
	w, err := p.repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Add("."); err != nil {
		t.Fatal(err)
	}
	c, err := w.Commit(msg, &git.CommitOptions{Author: signature(), AllowEmptyCommits: true})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestHashProvider(t *testing.T) {
	root := t.TempDir()
	write(t, root, "src/a.go", "package a\n")
	write(t, root, "src/b.go", "package b\n")
	write(t, root, ".vanguard/vanguard.lock", "{}")
	p := OpenHash(root, ".vanguard")

	if p.GitMode() {
		t.Fatal("hash provider is not git mode")
	}
	snap, err := p.Snapshot([]string{"src/*.go"})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap) != 2 {
		t.Fatalf("snapshot = %v", snap)
	}
	for _, sum := range snap {
		if !strings.HasPrefix(sum, "sha256:") {
			t.Fatalf("snapshot hash must be prefixed: %s", sum)
		}
	}
	hash, err := p.ScopeHash([]string{"src/*.go"})
	if err != nil || !strings.HasPrefix(hash, "sha256v2:") {
		t.Fatalf("scope hash = %s %v", hash, err)
	}
	if _, _, err := p.Attribution("a", "b", []string{"**"}); err == nil {
		t.Fatal("attribution must be reported unavailable in hash mode")
	}
	if dirty, _, err := p.Dirty([]string{"**"}); err != nil || dirty != nil {
		t.Fatalf("hash mode has no dirty concept: %v %v", dirty, err)
	}
}

func TestUnbornRepository(t *testing.T) {
	root := t.TempDir()
	if _, err := git.PlainInit(root, false); err != nil {
		t.Fatal(err)
	}
	p := openGit(t, root)
	head, err := p.HEAD()
	if err != nil || head != "" {
		t.Fatalf("unborn HEAD = %q %v", head, err)
	}
}

// A tracked file deleted from the worktree (or the index) has no bytes to
// compare: it is churn outright, not an IO failure. Falling through to the
// byte comparison read the missing file as an error and refused observe
// instead of listing the deletion (bug sweep F3).
func TestDirtyDeletedTrackedFile(t *testing.T) {
	t.Run("worktree delete", func(t *testing.T) {
		root, _ := initRepo(t)
		if err := os.Remove(filepath.Join(root, "docs", "guide.md")); err != nil {
			t.Fatal(err)
		}
		p := openGit(t, root)
		dirty, warnings, err := p.Dirty([]string{"docs/**"})
		if err != nil {
			t.Fatalf("a deleted tracked file must be churn, got error: %v", err)
		}
		if len(warnings) != 0 {
			t.Fatalf("unexpected warnings: %v", warnings)
		}
		if len(dirty) != 1 || dirty[0] != "docs/guide.md" {
			t.Fatalf("dirty = %v, want docs/guide.md", dirty)
		}
	})
	t.Run("staged delete", func(t *testing.T) {
		root, _ := initRepo(t)
		repo, err := git.PlainOpen(root)
		if err != nil {
			t.Fatal(err)
		}
		w, err := repo.Worktree()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Remove("docs/guide.md"); err != nil {
			t.Fatal(err)
		}
		p := openGit(t, root)
		dirty, _, err := p.Dirty([]string{"docs/**"})
		if err != nil {
			t.Fatalf("a staged deletion must be churn, got error: %v", err)
		}
		if len(dirty) != 1 || dirty[0] != "docs/guide.md" {
			t.Fatalf("dirty = %v, want docs/guide.md", dirty)
		}
	})
}
