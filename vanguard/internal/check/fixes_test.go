package check

import (
	"errors"
	"testing"

	"github.com/vanguard-lint/vanguard/internal/provider"
	"github.com/vanguard-lint/vanguard/internal/structure"
)

var errGitBroken = errors.New("broken git")

// A provider whose Dirty() always fails — the "git is broken" oracle.
type dirtyErrProv struct {
	provider.Provider
}

func (dirtyErrProv) Dirty(globs []string) (dirty, warnings []string, err error) {
	return nil, nil, errGitBroken
}

// Regression: a Dirty() query error must surface as stale + violation, never
// as "fresh" (the old fail-open read an IO failure as a clean tree).
func TestDirtyQueryErrorIsFailClosed(t *testing.T) {
	_, store := scaffold(t)
	e := load(t, store)
	if _, err := e.Observe(ObserveRequest{DocID: "payments"}); err != nil {
		t.Fatal(err)
	}
	e2 := load(t, store)
	e2.Prov = dirtyErrProv{e2.Prov}
	res, err := e2.Check(Selection{Mode: ModeAll})
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	found := false
	for _, d := range res.Envelope.Documents {
		if d.Doc != "payments" {
			continue
		}
		found = true
		if d.Status != StatusStale {
			t.Fatalf("broken worktree must read stale, got %q", d.Status)
		}
		hasViolation := false
		for _, v := range d.Violations {
			if v.Rule == "dirty-query" {
				hasViolation = true
			}
		}
		if !hasViolation {
			t.Fatalf("query error must surface as a violation, violations=%+v", d.Violations)
		}
	}
	if !found {
		t.Fatal("payments document missing from envelope")
	}
}

// Regression: an unwatched document with a structure violation must appear in
// documents[] — dropping the entry left BitFatal set with zero evidence.
func TestUnwatchedViolationStaysInEnvelope(t *testing.T) {
	_, store := scaffold(t)
	e := load(t, store)
	e.StructureViolations["payments"] = []structure.Violation{
		{Rule: "schema-x", File: ".vanguard/docs/payments.md", Line: 1, Message: "boom"},
	}
	// Make the document unwatched so its status is empty.
	for i := range e.Docs {
		e.Docs[i].PathGlobs = nil
	}
	res, err := e.Check(Selection{Mode: ModeAll})
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	var doc *Document
	for i := range res.Envelope.Documents {
		if res.Envelope.Documents[i].Doc == "payments" {
			doc = &res.Envelope.Documents[i]
		}
	}
	if doc == nil {
		t.Fatal("violating document was dropped from the envelope")
	}
	if len(doc.Violations) == 0 {
		t.Fatal("violations missing on the envelope entry")
	}
	if res.Envelope.ExitBits&BitFatal == 0 {
		t.Fatal("BitFatal expected")
	}
}
