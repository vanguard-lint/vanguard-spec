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
	release, err := acquireCAS(path)
	if err != nil {
		t.Fatal(err)
	}
	// Another process steals the token after the steal window (overwrite
	// with the stealer's own id, as acquireCAS would).
	time.Sleep(time.Millisecond)
	if err := os.WriteFile(path+".cas", []byte("other-owner"), 0o644); err != nil {
		t.Fatal(err)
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
	release2, err := acquireCAS(path)
	if err != nil {
		t.Fatalf("steal path broken: %v", err)
	}
	release2()
	if _, rerr := os.ReadFile(path + ".cas"); rerr == nil {
		t.Fatal("own token must be removed on release")
	}
}

// Regression: two writers serializing identical content must not share a tmp
// file name, and the rename must leave no temp behind.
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
