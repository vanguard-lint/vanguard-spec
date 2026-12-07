package scout

import (
	"context"
	"strings"
	"testing"
)

func mkFinding(id, seat string, kind ErrorKind, sev Severity, ev EvidenceLevel, span LineSpan) Finding {
	return Finding{ID: id, Seat: seat, Kind: kind, Severity: sev, Evidence: ev, Span: span, Quote: "q"}
}

func TestClusterByKindAndSpanOverlap(t *testing.T) {
	findings := []Finding{
		mkFinding("F001", "clarity", KindAmbiguous, SeverityMajor, EvidenceQuoted, LineSpan{2, 4}),
		mkFinding("F002", "loophole", KindAmbiguous, SeverityMinor, EvidenceOpinion, LineSpan{3, 6}),
		mkFinding("F003", "cutter", KindBloat, SeverityMinor, EvidenceQuoted, LineSpan{3, 6}),
	}
	clusters := clusterFindings(findings)
	if len(clusters) != 2 {
		t.Fatalf("expected 2 clusters (overlapping AMBIGUOUS merge, separate BLOAT), got %d: %+v", len(clusters), clusters)
	}
	var amb *Cluster
	for i := range clusters {
		if clusters[i].Kind == KindAmbiguous {
			amb = &clusters[i]
		}
	}
	if amb == nil || len(amb.Members) != 2 || len(amb.Seats) != 2 {
		t.Fatalf("AMBIGUOUS cluster must merge both findings: %+v", amb)
	}
	if amb.Severity != SeverityMajor {
		t.Fatalf("cluster severity must escalate to MAJOR, got %s", amb.Severity)
	}
	if amb.Evidence != EvidenceQuoted {
		t.Fatalf("cluster evidence must take the strongest, got %s", amb.Evidence)
	}
	if amb.Span != (LineSpan{2, 6}) {
		t.Fatalf("cluster span must widen, got %+v", amb.Span)
	}
}

func TestOpenMajorCount(t *testing.T) {
	clusters := []Cluster{
		{ID: "C01", Severity: SeverityMajor, Verdict: VerdictConfirmed},
		{ID: "C02", Severity: SeverityMajor, Verdict: VerdictUnverifiedSuspicion},
		{ID: "C03", Severity: SeverityMinor, Verdict: VerdictConfirmed},
	}
	if got := openMajorCount(clusters); got != 1 {
		t.Fatalf("openMajorCount = %d, want 1", got)
	}
}

func TestCloseVerdictsMechanicalConfirms(t *testing.T) {
	cfg := scoutTestConfig("http://unused") // Validate needs a provider; no calls happen
	cfg.defaults()
	caller := newModelCaller(cfg, nil, &UsageTotals{}, &[]string{})
	clusters := []Cluster{{Kind: KindPhantomRef, Severity: SeverityMajor, Evidence: EvidenceMechanical}}
	caller.closeVerdicts(context.Background(), "artifact", clusters, nil)
	if clusters[0].Verdict != VerdictConfirmed {
		t.Fatalf("mechanical evidence must confirm, got %s", clusters[0].Verdict)
	}
}

func TestCloseVerdictsSingleSoftSeat(t *testing.T) {
	cfg := scoutTestConfig("http://unused")
	cfg.defaults()
	caller := newModelCaller(cfg, nil, &UsageTotals{}, &[]string{})
	clusters := []Cluster{{Kind: KindAmbiguous, Severity: SeverityMinor, Evidence: EvidenceOpinion, Seats: []string{"clarity"}}}
	caller.closeVerdicts(context.Background(), "artifact", clusters, nil)
	if clusters[0].Verdict != VerdictUnverifiedSuspicion {
		t.Fatalf("single seat + non-MAJOR must stay UNVERIFIED_SUSPICION, got %s", clusters[0].Verdict)
	}
	if clusters[0].ClosingRule == "" {
		t.Fatal("closing rule must be recorded")
	}
}

// A lone-seat MAJOR cluster goes to the judge: some seats are alone by rule
// (clarity withdraws from loophole clusters), and the finding must not die
// unverified for lack of company.
func TestCloseVerdictsLoneMajorGoesToJudge(t *testing.T) {
	t.Setenv("SCOUT_TEST_KEY", "test-key")
	baseURL := newMockLLM(t, func(system, user, model string) string {
		if !strings.Contains(system, "JUDGE") {
			t.Errorf("expected judge prompt, got %q", firstLine(system))
		}
		return `{"verdict":"CONFIRMED","rationale":"quote matches the artifact"}`
	})
	cfg := scoutTestConfig(baseURL)
	cfg.defaults()
	caller := newModelCaller(cfg, nil, &UsageTotals{}, &[]string{})
	artifact := "line one\nline two\n"
	clusters := []Cluster{{
		Kind: KindLoophole, Severity: SeverityMajor, Evidence: EvidenceQuoted,
		Span: LineSpan{1, 1}, Seats: []string{"loophole"},
	}}
	caller.closeVerdicts(context.Background(), artifact, clusters, nil)
	if clusters[0].Verdict != VerdictConfirmed {
		t.Fatalf("lone-seat MAJOR must reach the judge, got %s (%s)", clusters[0].Verdict, clusters[0].ClosingRule)
	}
}

func TestCloseVerdictsSplitGoesToJudge(t *testing.T) {
	t.Setenv("SCOUT_TEST_KEY", "test-key")
	baseURL := newMockLLM(t, func(system, user, model string) string {
		if !strings.Contains(system, "JUDGE") {
			t.Errorf("expected judge prompt, got %q", firstLine(system))
		}
		return `{"verdict":"CONFIRMED","rationale":"quote matches the artifact"}`
	})
	cfg := scoutTestConfig(baseURL)
	cfg.defaults()
	caller := newModelCaller(cfg, nil, &UsageTotals{}, &[]string{})
	artifact := "line one\nline two\nline three\n"
	clusters := []Cluster{{
		Kind: KindAmbiguous, Severity: SeverityMajor, Evidence: EvidenceQuoted,
		Span: LineSpan{1, 2}, Seats: []string{"clarity", "loophole"},
	}}
	caller.closeVerdicts(context.Background(), artifact, clusters, nil)
	if clusters[0].Verdict != VerdictConfirmed {
		t.Fatalf("judge CONFIRMED must propagate, got %s (%s)", clusters[0].Verdict, clusters[0].ClosingRule)
	}
}

func TestCloseVerdictsJudgeFailureDegrades(t *testing.T) {
	// Empty key env → judge call fails → degrade to UNVERIFIED_SUSPICION, never fabricate.
	cfg := scoutTestConfig("http://127.0.0.1:1") // nothing listens
	cfg.defaults()
	caller := newModelCaller(cfg, nil, &UsageTotals{}, &[]string{})
	clusters := []Cluster{{
		Kind: KindAmbiguous, Severity: SeverityMajor, Evidence: EvidenceQuoted,
		Span: LineSpan{1, 1}, Seats: []string{"clarity", "loophole"},
	}}
	caller.closeVerdicts(context.Background(), "x\n", clusters, nil)
	if clusters[0].Verdict != VerdictUnverifiedSuspicion {
		t.Fatalf("failed judge must degrade to UNVERIFIED_SUSPICION, got %s", clusters[0].Verdict)
	}
}

func TestCloseVerdictsMinorTwoSeatsSkipsJudge(t *testing.T) {
	t.Setenv("SCOUT_TEST_KEY", "test-key")
	calls := 0
	baseURL := newMockLLM(t, func(system, user, model string) string {
		calls++
		return `{"verdict":"CONFIRMED","rationale":"x"}`
	})
	cfg := scoutTestConfig(baseURL)
	cfg.defaults()
	caller := newModelCaller(cfg, nil, &UsageTotals{}, &[]string{})
	clusters := []Cluster{{
		Kind: KindAmbiguous, Severity: SeverityMinor, Evidence: EvidenceQuoted,
		Span: LineSpan{1, 1}, Seats: []string{"clarity", "loophole"},
	}}
	caller.closeVerdicts(context.Background(), "x\n", clusters, nil)
	if clusters[0].Verdict != VerdictUnverifiedSuspicion {
		t.Fatalf("non-MAJOR 2-seat cluster must stay UNVERIFIED_SUSPICION, got %s", clusters[0].Verdict)
	}
	if calls != 0 {
		t.Fatalf("judge must not be called for non-MAJOR clusters, calls=%d", calls)
	}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
