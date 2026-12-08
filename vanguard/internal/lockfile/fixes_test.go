package lockfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Regression: CAS release must not remove a stolen token — a slow writer past
// the steal window no longer owns it, and blind removal opened the critical
// section to a third writer.
func TestCASReleaseSparesStolenToken(t *testing.T) {
	path := t.TempDir() + "/vanguard.lock"
	guard, release, err := acquireCAS(path)
	if err != nil {
		t.Fatal(err)
	}
	// Another process steals the token after the steal window (overwrite
	// with the stealer's own id, as acquireCAS would).
	time.Sleep(time.Millisecond)
	if err := os.WriteFile(path+".cas", []byte("other-owner"), 0o644); err != nil {
		t.Fatal(err)
	}
	if guard.held() {
		t.Fatal("a stolen token must fail the ownership fence")
	}
	release()
	data, rerr := os.ReadFile(path + ".cas")
	if rerr != nil || string(data) != "other-owner" {
		t.Fatalf("stolen token must survive foreign release: %q %v", data, rerr)
	}
	// The new owner acquires via the steal path (age the token past the
	// steal window, as a slow writer's token would be).
	old := time.Now().Add(-(casStealAfter + time.Second))
	if err := os.Chtimes(path+".cas", old, old); err != nil {
		t.Fatal(err)
	}
	_, release2, err := acquireCAS(path)
	if err != nil {
		t.Fatalf("steal path broken: %v", err)
	}
	release2()
	if _, rerr := os.ReadFile(path + ".cas"); rerr == nil {
		t.Fatal("own token must be removed on release")
	}
}

// Regression: a writer whose CAS token was stolen mid-run must abort at the
// fence instead of trampling the new owner's write (bug sweep F8).
func TestFenceAbortsWhenTokenStolen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vanguard.lock")
	if err := Save(path, &Lock{Version: Version, Docs: map[string]Entry{}}, nil); err != nil {
		t.Fatal(err)
	}
	// Writer A holds the token; a slow-writer steal replaces it with the
	guard, releaseA, err := acquireCAS(path)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseA()
	if err := os.WriteFile(path+".cas", []byte("thief"), 0o644); err != nil {
		t.Fatal(err)
	}
	err = fencedWrite(guard, path, &Lock{Version: Version, Docs: map[string]Entry{}})
	if err == nil || !strings.Contains(err.Error(), "cas token lost") {
		t.Fatalf("stolen token must abort the write, got: %v", err)
	}
}
func TestAtomicWriteUniqueTmp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vanguard.lock")
	data := []byte("{\"version\": 1, \"docs\": {}}")
	done := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { done <- atomicWrite(path, data) }()
	}
	for i := 0; i < 2; i++ {
		if err := <-done; err != nil {
			t.Fatalf("atomicWrite: %v", err)
		}
	}
	if got, rerr := os.ReadFile(path); rerr != nil || !strings.Contains(string(got), "version") {
		t.Fatalf("final content wrong: %q %v", got, rerr)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Fatalf("orphan tmp left behind: %s", e.Name())
		}
	}
}
