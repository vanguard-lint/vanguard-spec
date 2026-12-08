package scout

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// The comprehension gate (design §Run pipeline): the seat runs alone
// first; a judge-confirmed MAJOR blocker stops the run before the other
// seven seats, while a clean or rejected gate hands off to the full
// council. The gate path always renders a report.
const gateArtifact = "Deploy the bundle to staging.\nThe pipeline handles it automatically.\nRollback is manual.\n"

func gateSetup(t *testing.T, answer func(system, user, model string) string) (*RunReport, int) {
	t.Helper()
	t.Setenv("SCOUT_TEST_KEY", "test-key")
	var mu sync.Mutex
	calls := 0
	baseURL := newMockLLM(t, func(system, user, model string) string {
		mu.Lock()
		calls++
		mu.Unlock()
		return answer(system, user, model)
	})
	dir := t.TempDir()
	artifact := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(artifact, []byte(gateArtifact), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := scoutTestConfig(baseURL)
	rep, _, err := Review(context.Background(), cfg, ReviewOptions{ArtifactPath: artifact, StoreDir: filepath.Join(dir, ".vanguard")})
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	return rep, calls
}

const gateMajorFinding = `{"kind":"MISSING_CONSTRAINT","severity":"MAJOR","evidence":"quoted",
	 "span":{"from_line":2,"to_line":2},
	 "quote":"The pipeline handles it automatically.",
	 "rationale":"CMPR-02: the artifact assumes a pipeline exists and is reachable; nothing defines it.",
	 "failure_scenario":"An operator without the assumed pipeline cannot execute step 1 and stops."}`

// The blocked claim rides with the paraphrase; the lens mandates one MAJOR
// missing-material finding as the claim's quotable evidence.
const gateBlocker = `{"paraphrase":"It asks to deploy a bundle; it assumes pipeline access exists.","blocked":true,"blocked_reason":"the artifact directs every step at 'the pipeline', a system the envelope never provides; the steps cannot be retold concretely without it.","findings":[
	` + gateMajorFinding + `]}`

// The same MAJOR defect without the blocked claim: a finding, never a
// blocker — the council must run and report it.
const gateFindingOnly = `{"paraphrase":"It asks to deploy a bundle; it assumes pipeline access exists.","findings":[
	` + gateMajorFinding + `]}`

// A blocked claim without quotable evidence fails closed: no judge call,
// the full council runs.
const gateBlockedNoEvidence = `{"paraphrase":"It asks to do something with an attached checklist.","blocked":true,"blocked_reason":"the checklist is missing","findings":[]}`

func seatAnswer(system string) string {
	switch {
	case strings.Contains(system, "COMPREHENSION"):
		return gateBlocker
	case strings.Contains(system, "JUDGE"):
		return "" // set per test
	default:
		return `{"findings":[]}`
	}
}

// A confirmed blocked claim skips the remaining council: only the
// comprehension seat and the gate judge run, the report still renders,
// and the exit code is 3.
func TestGateConfirmedStopsBeforeCouncil(t *testing.T) {
	rep, calls := gateSetup(t, func(system, user, model string) string {
		if strings.Contains(system, "JUDGE") {
			return `{"verdict":"CONFIRMED","rationale":"the assumption is absent from the artifact"}`
		}
		return seatAnswer(system)
	})
	if calls != 2 {
		t.Fatalf("gate abort must run exactly comprehension + judge, got %d calls", calls)
	}
	if rep.OpenMajor != 1 || rep.SeatsResponded != 1 {
		t.Fatalf("open_major=%d responded=%d, want 1/1", rep.OpenMajor, rep.SeatsResponded)
	}
	if ExitCode(rep) != 3 {
		t.Fatalf("exit = %d, want 3", ExitCode(rep))
	}
	if len(rep.Errors) == 0 || !strings.Contains(rep.Errors[0], "council skipped") {
		t.Fatalf("report must name the skip, got %v", rep.Errors)
	}
	if len(rep.Paraphrases) == 0 {
		t.Fatal("the gate-stopped report must still carry the paraphrase")
	}
	out := RenderText(rep, nil)
	if !strings.Contains(out, "How a fresh reader reads this document") {
		t.Fatalf("gate-stopped report lost the paraphrase section:\n%s", out)
	}
}

// A rejected blocker was a misreading: the run continues with the full
// council and closes clean.
func TestGateRejectedHandsOffToCouncil(t *testing.T) {
	rep, calls := gateSetup(t, func(system, user, model string) string {
		if strings.Contains(system, "JUDGE") {
			return `{"verdict":"REJECTED","rationale":"the pipeline is defined in section 4"}`
		}
		return seatAnswer(system)
	})
	// comprehension + gate judge + seven seats + the comprehension MAJOR
	// cluster re-judged whole inside the final clustering (its verdict
	// from the gate pass is superseded by the merged-cluster verdict).
	if calls != 10 {
		t.Fatalf("rejected gate must run the full council, got %d calls", calls)
	}
	if rep.OpenMajor != 0 || ExitCode(rep) != 0 {
		t.Fatalf("open_major=%d exit=%d, want clean", rep.OpenMajor, ExitCode(rep))
	}
	if rep.SeatsResponded != 8 {
		t.Fatalf("responded=%d, want 8", rep.SeatsResponded)
	}
}

// The regression for the rc.4 gate bug: a MAJOR comprehension finding is a
// finding, not a blocker. Even with a judge that would confirm it, the run
// must pass the gate and let the full council report it — the stop decision
// rides on the blocked claim alone.
func TestGateFindingsNeverStopCouncil(t *testing.T) {
	rep, calls := gateSetup(t, func(system, user, model string) string {
		if strings.Contains(system, "COMPREHENSION") {
			return gateFindingOnly
		}
		if strings.Contains(system, "JUDGE") {
			return `{"verdict":"CONFIRMED","rationale":"the pipeline is indeed undefined"}`
		}
		return `{"findings":[]}`
	})
	// comprehension + seven seats + the comprehension MAJOR cluster judged
	// in the final clustering. No gate-judge call: there is no blocked
	// claim to verify.
	if calls != 9 {
		t.Fatalf("findings must never stop the gate, got %d calls", calls)
	}
	if rep.SeatsResponded != 8 {
		t.Fatalf("responded=%d, want the full council", rep.SeatsResponded)
	}
	if ExitCode(rep) != 3 {
		t.Fatalf("exit = %d, want 3 (the finding stays open for the author)", ExitCode(rep))
	}
}

// A blocked claim without quotable evidence cannot be verified: fail closed
// to the council, and never call the judge.
func TestGateBlockedWithoutEvidenceHandsOff(t *testing.T) {
	rep, calls := gateSetup(t, func(system, user, model string) string {
		if strings.Contains(system, "COMPREHENSION") {
			return gateBlockedNoEvidence
		}
		if strings.Contains(system, "JUDGE") {
			t.Fatal("the judge must not be called for an unevidenced claim")
		}
		return `{"findings":[]}`
	})
	if calls != 8 {
		t.Fatalf("unevidenced claim must hand off to the council, got %d calls", calls)
	}
	if rep.OpenMajor != 0 || ExitCode(rep) != 0 {
		t.Fatalf("open_major=%d exit=%d, want clean", rep.OpenMajor, ExitCode(rep))
	}
	if rep.SeatsResponded != 8 {
		t.Fatalf("responded=%d, want 8", rep.SeatsResponded)
	}
}

// A clean gate (no findings) never calls the judge and runs the full
// council.
func TestGateCleanRunsFullCouncil(t *testing.T) {
	rep, calls := gateSetup(t, func(system, user, model string) string {
		if strings.Contains(system, "COMPREHENSION") {
			return `{"paraphrase":"It asks to deploy a bundle with manual rollback.","findings":[]}`
		}
		return `{"findings":[]}`
	})
	if calls != 8 {
		t.Fatalf("clean gate must run all eight seats and no judge, got %d calls", calls)
	}
	if rep.OpenMajor != 0 || ExitCode(rep) != 0 {
		t.Fatalf("open_major=%d exit=%d, want clean", rep.OpenMajor, ExitCode(rep))
	}
	if len(rep.Paraphrases) != 1 {
		t.Fatalf("paraphrase must travel to the report, got %v", rep.Paraphrases)
	}
}
