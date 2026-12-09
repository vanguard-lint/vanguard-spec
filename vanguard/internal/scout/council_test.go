package scout

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vanguard-lint/vanguard/internal/agentloop"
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
	clusters := clusterFindings(nil, findings)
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
	// Built through clusterFindings like production: the mechanical member
	// sets the severity, so it may self-confirm.
	f := mkFinding("F001", "refs", KindPhantomRef, SeverityMajor, EvidenceMechanical, LineSpan{1, 2})
	clusters := clusterFindings(nil, []Finding{f})
	caller.closeVerdicts(context.Background(), "artifact", clusters, []Finding{f})
	if len(clusters) != 1 || clusters[0].Verdict != VerdictConfirmed {
		t.Fatalf("mechanical evidence that sets the severity must confirm, got %+v", clusters)
	}
}

// A disclaimed mechanical MINOR riding a seat-raised MAJOR cluster must not
// turn the seat's claim into a judge-free CONFIRMED blocker: mechanical
// evidence self-confirms only when it set the severity.
func TestCloseVerdictsMixedSeverityStaysWithJudge(t *testing.T) {
	mech := mkFinding("F001", "refs", KindPhantomRef, SeverityMinor, EvidenceMechanical, LineSpan{10, 12})
	seat := mkFinding("F002", "implementer", KindPhantomRef, SeverityMajor, EvidenceQuoted, LineSpan{10, 14})
	clusters := clusterFindings(nil, []Finding{mech, seat})
	if len(clusters) != 1 {
		t.Fatalf("overlapping same-kind findings must cluster, got %+v", clusters)
	}
	if clusters[0].severityMech {
		t.Fatal("the seat member set the severity; mechanical must not own it")
	}
	t.Setenv("SCOUT_TEST_KEY", "test-key")
	calls := 0
	baseURL := newMockLLM(t, func(system, user, model string) string {
		calls++
		return `{"verdict":"CONFIRMED","rationale":"quote matches the artifact"}`
	})
	cfg := scoutTestConfig(baseURL)
	cfg.defaults()
	caller := newModelCaller(cfg, nil, &UsageTotals{}, &[]string{})
	caller.closeVerdicts(context.Background(), "artifact", clusters, []Finding{mech, seat})
	if calls != 1 {
		t.Fatalf("mixed cluster must reach the judge exactly once, got %d calls", calls)
	}
	if clusters[0].Verdict != VerdictConfirmed {
		t.Fatalf("judge verdict must land, got %s (%s)", clusters[0].Verdict, clusters[0].ClosingRule)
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
	// The sweep retries once; with nothing listening it fails again and the
	// cluster still closes as UNVERIFIED_SUSPICION.
	cfg := scoutTestConfig("http://127.0.0.1:1") // nothing listens
	cfg.defaults()
	caller := newModelCaller(cfg, nil, &UsageTotals{}, &[]string{})
	caller.sweepDelay = 10 * time.Millisecond
	clusters := []Cluster{{
		Kind: KindAmbiguous, Severity: SeverityMajor, Evidence: EvidenceQuoted,
		Span: LineSpan{1, 1}, Seats: []string{"clarity", "loophole"},
	}}
	caller.closeVerdicts(context.Background(), "x\n", clusters, nil)
	if clusters[0].Verdict != VerdictUnverifiedSuspicion {
		t.Fatalf("failed judge must degrade to UNVERIFIED_SUSPICION, got %s", clusters[0].Verdict)
	}
	// The surviving failure must surface in the report errors: an
	// unverified cluster must be distinguishable from one the judge has
	// not reached yet (design §error-cases 6).
	errs := survivingJudgeFailures(clusters)
	if len(errs) != 1 || !strings.Contains(errs[0], "judge call failed") {
		t.Fatalf("surviving judge failure must be recorded, got %v", errs)
	}
}

// Judge skips (deliberate non-MAJOR routing) are not failures: they must
// not pollute the report errors.
func TestSurvivingJudgeFailuresIgnoresJudgeSkips(t *testing.T) {
	clusters := []Cluster{
		{Kind: KindAmbiguous, Verdict: VerdictUnverifiedSuspicion, ClosingRule: "2+ seats agree but severity is non-MAJOR; judge skipped"},
		{Kind: KindBloat, Verdict: VerdictUnverifiedSuspicion, ClosingRule: "judge unavailable: no judge model"},
	}
	errs := survivingJudgeFailures(clusters)
	if len(errs) != 1 || !strings.Contains(errs[0], "judge unavailable") {
		t.Fatalf("only judge failures must be recorded, got %v", errs)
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

// flakyJudgeMock fails judge prompts with a provider error for the first
// failures calls, then serves the verdict JSON; non-judge prompts always
// succeed. Requests are counted.
func flakyJudgeMock(t *testing.T, failures int, calls *int) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Wire the request shape minimally; reuse the SSE reply format.
		*calls++
		if *calls <= failures {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprint(w, `[500 status=500] RATE_LIMIT Remaining: -931471 (reset after 0s)`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: %s\n\n", sseChunk(map[string]any{"co" + "ntent": `{"verdict":"CONFIRMED","rationale":"quote matches"}`}, ""))
		_, _ = fmt.Fprintf(w, "data: %s\n\n", sseChunk(map[string]any{}, "stop"))
		_, _ = fmt.Fprint(w, "data: [DO"+"NE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// The sweep must recover a MAJOR cluster whose judge wave died on provider
// errors: the first three attempts (one wave = ask's full retry budget)
// fail, the sweep's calls succeed, and the cluster closes CONFIRMED.
func TestSweepRecoversFailedJudge(t *testing.T) {
	t.Setenv("SCOUT_TEST_KEY", "test-key")
	old := rateLimitFloor
	rateLimitFloor = time.Millisecond
	t.Cleanup(func() { rateLimitFloor = old })
	calls := 0
	baseURL := flakyJudgeMock(t, 2*rateLimitAttempts, &calls)
	cfg := scoutTestConfig(baseURL)
	cfg.defaults()
	caller := newModelCaller(cfg, nil, &UsageTotals{}, &[]string{})
	caller.sweepDelay = 10 * time.Millisecond
	clusters := []Cluster{{
		Kind: KindAmbiguous, Severity: SeverityMajor, Evidence: EvidenceQuoted,
		Span: LineSpan{1, 1}, Seats: []string{"clarity", "loophole"},
	}}
	caller.closeVerdicts(context.Background(), "x\n", clusters, nil)
	if clusters[0].Verdict != VerdictConfirmed {
		t.Fatalf("sweep must recover a transient judge failure, got %s (%s)", clusters[0].Verdict, clusters[0].ClosingRule)
	}
	if calls < rateLimitAttempts+1 {
		t.Fatalf("expected wave retries plus a sweep call, got %d calls", calls)
	}
}

// unparseableJudgeMock serves HTTP 200 SSE streams whose content is prose
// (no JSON) for the first failures calls, then a clean verdict. Requests
// are counted.
func unparseableJudgeMock(t *testing.T, failures int, calls *int) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls++
		body := "I could not produce the requested JSON verdict."
		if *calls > failures {
			body = `{"verdict":"CONFIRMED","rationale":"quote matches"}`
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: %s\n\n", sseChunk(map[string]any{"co" + "ntent": body}, ""))
		_, _ = fmt.Fprintf(w, "data: %s\n\n", sseChunk(map[string]any{}, "stop"))
		_, _ = fmt.Fprint(w, "data: [DO"+"NE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// An unparseable judge answer is a transient formatting failure: the ask
// budget absorbs three attempts, the sweep gets one more, and the MAJOR
// cluster closes CONFIRMED (bug sweep: "judge answer unparseable" was
// terminal — never swept — so a formatting hiccup left the claim
// unverified forever, against the rc.3 contract that no MAJOR claim dies
// unverified for want of a retry).
func TestSweepRecoversUnparseableJudgeAnswer(t *testing.T) {
	t.Setenv("SCOUT_TEST_KEY", "test-key")
	calls := 0
	baseURL := unparseableJudgeMock(t, 3, &calls)
	cfg := scoutTestConfig(baseURL)
	cfg.defaults()
	caller := newModelCaller(cfg, nil, &UsageTotals{}, &[]string{})
	caller.sweepDelay = 10 * time.Millisecond
	clusters := []Cluster{{
		Kind: KindAmbiguous, Severity: SeverityMajor, Evidence: EvidenceQuoted,
		Span: LineSpan{1, 1}, Seats: []string{"clarity", "loophole"},
	}}
	caller.closeVerdicts(context.Background(), "x\n", clusters, nil)
	if clusters[0].Verdict != VerdictConfirmed {
		t.Fatalf("sweep must recover an unparseable judge answer, got %s (%s)", clusters[0].Verdict, clusters[0].ClosingRule)
	}
	if calls != 4 {
		t.Fatalf("expected three budget attempts plus one sweep call, got %d calls", calls)
	}
}

// When even the sweep's attempts fail to parse, the cluster stays
// UNVERIFIED_SUSPICION and the failure lands in the report errors — never
// fabricated into a verdict.
func TestUnparseableJudgeSurvivorIsReported(t *testing.T) {
	t.Setenv("SCOUT_TEST_KEY", "test-key")
	calls := 0
	baseURL := unparseableJudgeMock(t, 99, &calls)
	cfg := scoutTestConfig(baseURL)
	cfg.defaults()
	caller := newModelCaller(cfg, nil, &UsageTotals{}, &[]string{})
	caller.sweepDelay = 10 * time.Millisecond
	clusters := []Cluster{{
		Kind: KindAmbiguous, Severity: SeverityMajor, Evidence: EvidenceQuoted,
		Span: LineSpan{1, 1}, Seats: []string{"clarity", "loophole"},
	}}
	caller.closeVerdicts(context.Background(), "x\n", clusters, nil)
	if clusters[0].Verdict != VerdictUnverifiedSuspicion {
		t.Fatalf("permanently unparseable must stay UNVERIFIED_SUSPICION, got %s", clusters[0].Verdict)
	}
	errs := survivingJudgeFailures(clusters)
	found := false
	for _, e := range errs {
		if strings.Contains(e, "unparseable") {
			found = true
		}
	}
	if !found {
		t.Fatalf("surviving unparseable failure must be reported, got %v", errs)
	}
}

// retryDelay must wait out a provider-stated reset window instead of the
// fixed 300ms that dies inside it, and cap pathological values.
func TestRetryDelayHonorsResetWindow(t *testing.T) {
	d := retryDelay(fmt.Errorf("judge failed: [%s status=503] Rate limit exceeded. Remaining: -931471 (reset after 4s)", "RATE_LIMIT"), 0)
	if d < 4*time.Second || d > 5*time.Second {
		t.Fatalf("reset after 4s must yield ~4.5s, got %s", d)
	}
	if got := retryDelay(fmt.Errorf("[RATE_LIMIT status=503] (reset after 999s)"), 0); got != 30*time.Second {
		t.Fatalf("pathological reset must be capped at 30s, got %s", got)
	}
	if got := retryDelay(&emptyAnswerErr{ref: "m"}, 0); got != 5*time.Second {
		t.Fatalf("empty answer first retry must be 5s, got %s", got)
	}
	if got := retryDelay(&emptyAnswerErr{ref: "m"}, 1); got != 10*time.Second {
		t.Fatalf("empty answer second retry must be 10s, got %s", got)
	}
	// The engine's EMPTY_RESPONSE LlmError must back off identically to
	// scout's emptyAnswerErr wrapper — the classification and the delay
	// once disagreed and every empty retry rode the 300ms default.
	if got := retryDelay(&agentloop.LlmError{Code: agentloop.ErrCodeEmptyResponse, Message: "empty"}, 0); got != 5*time.Second {
		t.Fatalf("engine EMPTY_RESPONSE must back off like emptyAnswerErr, got %s", got)
	}
	if got := retryDelay(fmt.Errorf("connection refused"), 0); got != 300*time.Millisecond {
		t.Fatalf("plain errors keep the base delay, got %s", got)
	}
}

// confirmedJudgeMock answers every judge call with CONFIRMED on the first
// attempt; requests are counted atomically — judge calls run concurrently,
// and a plain int loses increments under that race.
func confirmedJudgeMock(t *testing.T, calls *atomic.Int64) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: %s\n\n", sseChunk(map[string]any{"co" + "ntent": `{"verdict":"CONFIRMED","rationale":"quote matches"}`}, ""))
		_, _ = fmt.Fprintf(w, "data: %s\n\n", sseChunk(map[string]any{}, "stop"))
		_, _ = fmt.Fprint(w, "data: [DO"+"NE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// A single seat's absence claim is speculation: the artifact contains no
// falsifier for it, so a judge review cannot genuinely confirm the claim.
// Only a corroborated absence (2+ seats) reaches the judge; a lone seat's
// MISSING_CONSTRAINT or UNASKED_GAP stays UNVERIFIED_SUSPICION with the
// reason recorded, and consumes no judge call.
func TestUncorroboratedAbsenceSkipsJudge(t *testing.T) {
	t.Setenv("SCOUT_TEST_KEY", "test-key")
	var calls atomic.Int64
	baseURL := confirmedJudgeMock(t, &calls)
	cfg := scoutTestConfig(baseURL)
	cfg.defaults()
	caller := newModelCaller(cfg, nil, &UsageTotals{}, &[]string{})
	clusters := []Cluster{
		{Kind: KindMissingConstraint, Severity: SeverityMajor, Evidence: EvidenceQuoted, Span: LineSpan{1, 1}, Seats: []string{"completeness"}},
		{Kind: KindUnaskedGap, Severity: SeverityMajor, Evidence: EvidenceQuoted, Span: LineSpan{2, 2}, Seats: []string{"completeness"}},
		{Kind: KindMissingConstraint, Severity: SeverityMajor, Evidence: EvidenceQuoted, Span: LineSpan{3, 3}, Seats: []string{"completeness", "economy"}},
		{Kind: KindAmbiguous, Severity: SeverityMajor, Evidence: EvidenceQuoted, Span: LineSpan{4, 4}, Seats: []string{"clarity"}},
		{Kind: KindUntestable, Severity: SeverityMajor, Evidence: EvidenceQuoted, Span: LineSpan{5, 5}, Seats: []string{"completeness"}},
	}
	caller.closeVerdicts(context.Background(), "x\n", clusters, nil)
	for i, want := range []Verdict{VerdictUnverifiedSuspicion, VerdictUnverifiedSuspicion, VerdictConfirmed, VerdictConfirmed, VerdictConfirmed} {
		if clusters[i].Verdict != want {
			t.Fatalf("cluster %d (%s): verdict %s, want %s (%s)", i, clusters[i].Kind, clusters[i].Verdict, want, clusters[i].ClosingRule)
		}
	}
	if s := clusters[0].ClosingRule; s != "single seat, uncorroborated absence claim; judge skipped" {
		t.Fatalf("closing rule for lone absence claim: %q", s)
	}
	if calls.Load() != 3 {
		t.Fatalf("expected judge calls only for corroborated absence + non-absence kinds, got %d", calls.Load())
	}
}

// The span-width cap: overlapping same-kind findings merge only while the
// union stays reviewable; a finding that would grow the union past the cap
// clusters alone. One fully inside the cluster's span still joins — the
// two-seat corroboration rule survives for nested evidence.
func TestClusterSpanWidthCap(t *testing.T) {
	narrow := []Finding{
		mkFinding("F001", "implementer", KindAmbiguous, SeverityMajor, EvidenceQuoted, LineSpan{10, 14}),
		mkFinding("F002", "clarity", KindAmbiguous, SeverityMajor, EvidenceQuoted, LineSpan{13, 15}),
	}
	merged := clusterFindings(nil, narrow)
	if len(merged) != 1 || merged[0].Span.FromLine != 10 || merged[0].Span.ToLine != 15 {
		t.Fatalf("overlapping narrow findings must merge, got %+v", merged)
	}

	wide := []Finding{
		mkFinding("F001", "implementer", KindAmbiguous, SeverityMajor, EvidenceQuoted, LineSpan{1, 60}),
		mkFinding("F002", "clarity", KindAmbiguous, SeverityMajor, EvidenceQuoted, LineSpan{50, 80}),
	}
	split := clusterFindings(nil, wide)
	if len(split) != 2 {
		t.Fatalf("a union past the cap must not merge, got %+v", split)
	}

	// Contained evidence joins a within-cap cluster: it grows nothing.
	contained := []Finding{
		mkFinding("F001", "implementer", KindAmbiguous, SeverityMajor, EvidenceQuoted, LineSpan{1, 60}),
		mkFinding("F002", "clarity", KindAmbiguous, SeverityMajor, EvidenceQuoted, LineSpan{5, 6}),
	}
	kept := clusterFindings(nil, contained)
	if len(kept) != 1 || len(kept[0].Members) != 2 || kept[0].Span.ToLine != 60 {
		t.Fatalf("a nested finding must join a within-cap cluster, got %+v", kept)
	}

	// Expanding evidence does not: the union would blow past the cap.
	growing := []Finding{
		mkFinding("F001", "implementer", KindAmbiguous, SeverityMajor, EvidenceQuoted, LineSpan{1, maxClusterSpan + 10}),
		mkFinding("F002", "clarity", KindAmbiguous, SeverityMajor, EvidenceQuoted, LineSpan{maxClusterSpan + 5, maxClusterSpan + 20}),
	}
	solo := clusterFindings(nil, growing)
	if len(solo) != 2 {
		t.Fatalf("a growth past the cap must not merge, got %+v", solo)
	}

	// A cluster already past the cap stays alone even for nested
	// evidence: containment into a giant cluster would resurrect the
	// swallowing the cap exists to prevent.
	swallow := []Finding{
		mkFinding("F001", "implementer", KindAmbiguous, SeverityMajor, EvidenceQuoted, LineSpan{1, 2000}),
		mkFinding("F002", "clarity", KindAmbiguous, SeverityMajor, EvidenceQuoted, LineSpan{5, 6}),
	}
	split2 := clusterFindings(nil, swallow)
	if len(split2) != 2 {
		t.Fatalf("a giant cluster must not absorb nested findings, got %+v", split2)
	}
}

// severityMech must not depend on sort order: a mechanical member arriving
// after an equal-severity seat member co-owns the severity.
func TestSeverityMechEqualSeverityOrderIndependent(t *testing.T) {
	seatFirst := []Finding{
		mkFinding("F001", "implementer", KindPhantomRef, SeverityMajor, EvidenceQuoted, LineSpan{1, 2}),
		mkFinding("F002", "refs", KindPhantomRef, SeverityMajor, EvidenceMechanical, LineSpan{1, 2}),
	}
	cl := clusterFindings(nil, seatFirst)
	if len(cl) != 1 || !cl[0].severityMech {
		t.Fatalf("mechanical member with equal severity must co-own it, got %+v", cl)
	}
	mechFirst := []Finding{
		mkFinding("F001", "refs", KindPhantomRef, SeverityMajor, EvidenceMechanical, LineSpan{1, 2}),
		mkFinding("F002", "implementer", KindPhantomRef, SeverityMajor, EvidenceQuoted, LineSpan{1, 2}),
	}
	cl2 := clusterFindings(nil, mechFirst)
	if len(cl2) != 1 || !cl2[0].severityMech {
		t.Fatalf("mechanical member that set the severity must own it, got %+v", cl2)
	}
	seatHigher := []Finding{
		mkFinding("F001", "refs", KindPhantomRef, SeverityMinor, EvidenceMechanical, LineSpan{1, 2}),
		mkFinding("F002", "implementer", KindPhantomRef, SeverityMajor, EvidenceQuoted, LineSpan{1, 2}),
	}
	cl3 := clusterFindings(nil, seatHigher)
	if len(cl3) != 1 || cl3[0].severityMech {
		t.Fatalf("seat MAJOR must own the severity over mechanical MINOR, got %+v", cl3)
	}
}
