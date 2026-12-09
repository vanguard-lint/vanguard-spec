package scout

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Invariant tests added after the independent code review: each one pins a
// design guarantee that was previously only prompt-enforced.

// specFixture is a minimal document used by lint tests.
func specFixture() string {
	return "---\nkind: spec\n---\n# Goal\ndo things.\n\n# Terms\nx: y.\n\n# Behavior\ndoes things.\n\n# Error cases\nbad input rejected.\n\n# Acceptance criteria\n1. Works.\n\n# Dependencies\nnone.\n"
}

// artifactForReview is a small document used by full-Review tests.
const artifactForReview = "# Goal\ndo the thing.\n\n# Steps\n1. Read the config.\n2. Apply it.\n"

func TestSecretScanFalsePositives(t *testing.T) {
	// Prose that merely mentions credentials must not be masked...
	cases := []string{
		"The password: must never be logged.",
		"Do not fetch external documents; the artifact is self-contained.",
		"Version `v1.1` and threshold `0.34` and host `127.0.0.1`.",
	}
	for _, line := range cases {
		clean, hits := SanitizeSecrets(specFixture() + "\n" + line + "\n")
		if len(hits) != 0 {
			t.Fatalf("%q: must not be redacted, got %+v", line, hits)
		}
		if clean != specFixture()+"\n"+line+"\n" {
			t.Fatalf("%q: text changed without a hit", line)
		}
	}
	// ...while real-looking secrets still are.
	clean, hits := SanitizeSecrets(specFixture() + "\npassword: hunter2222\n")
	if len(hits) == 0 || strings.Contains(clean, "hunter2222") {
		t.Fatalf("password literal must be redacted: %q / %+v", clean, hits)
	}
}

func TestExtractJSONPrefersObjectOverCitation(t *testing.T) {
	raw, err := extractJSON("Found [3] issues: {\"findings\":[]} done")
	if err != nil {
		t.Fatalf("extractJSON: %v", err)
	}
	if !strings.HasPrefix(raw, "{") {
		t.Fatalf("object must win over the [3] citation, got %q", raw)
	}
	if _, err := extractJSON("no json at all"); err == nil {
		t.Fatal("no JSON must fail")
	}
}

func TestAllSeatsFailedIsExecutionFailure(t *testing.T) {
	t.Setenv("SCOUT_TEST_KEY", "test-key")
	baseURL := newMockLLM(t, func(system, user, model string) string {
		return "" // every call returns an empty answer
	})
	dir := t.TempDir()
	store := filepath.Join(dir, ".vanguard")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(dir, "ok.md")
	if err := os.WriteFile(artifact, []byte(artifactForReview), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := scoutTestConfig(baseURL)
	cfg.defaults()
	rep, _, err := Review(context.Background(), cfg, ReviewOptions{ArtifactPath: artifact, StoreDir: store})
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	if !rep.ExecutionFailed {
		t.Fatalf("zero seats responded must set ExecutionFailed: %+v", rep)
	}
	if rep.SeatsResponded != 0 || rep.SeatsTotal != len(CouncilSeats) {
		t.Fatalf("seats %d/%d", rep.SeatsResponded, rep.SeatsTotal)
	}
	if code := ExitCode(rep); code != 4 {
		t.Fatalf("exit code = %d, want 4", code)
	}
}

// A partial council - some seats silenced by provider failures - must never
// read as a clean full-council review: the report carries the degraded flag
// and an errors line, with exit codes unchanged.
func TestPartialCouncilMarksDegraded(t *testing.T) {
	t.Setenv("SCOUT_TEST_KEY", "test-key")
	baseURL := newMockLLM(t, func(system, user, model string) string {
		// The word COMPREHENSION also appears in the shared output contract,
		// so discriminate by the lens-unique rule id instead.
		if strings.Contains(system, "CMPR-01") {
			return `{"paraphrase":"It asks to deploy a service.","findings":[]}`
		}
		return "not json" // every other seat's answer fails to parse: seat silenced
	})
	dir := t.TempDir()
	store := filepath.Join(dir, ".vanguard")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(dir, "ok.md")
	if err := os.WriteFile(artifact, []byte(artifactForReview), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := scoutTestConfig(baseURL)
	cfg.defaults()
	rep, _, err := Review(context.Background(), cfg, ReviewOptions{ArtifactPath: artifact, StoreDir: store})
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	if rep.ExecutionFailed {
		t.Fatal("a responded seat must not be an execution failure")
	}
	if rep.SeatsResponded != 1 || rep.SeatsTotal != len(CouncilSeats) {
		t.Fatalf("seats %d/%d", rep.SeatsResponded, rep.SeatsTotal)
	}
	if !rep.Degraded {
		t.Fatalf("a partial council must set Degraded: %+v", rep)
	}
	found := false
	for _, e := range rep.Errors {
		if strings.Contains(e, "council degraded") {
			found = true
		}
	}
	if !found {
		t.Fatalf("degraded must be recorded in the errors: %v", rep.Errors)
	}
	if ExitCode(rep) != 0 {
		t.Fatalf("degraded must not change the exit code, got %d", ExitCode(rep))
	}
}

func TestMajorWithoutQuoteOrScenarioDowngraded(t *testing.T) {
	answer := `{"findings":[
		{"kind":"AMBIGUOUS","severity":"MAJOR","evidence":"quoted","from_line":1,"to_line":1,"quote":"x","rationale":"r"},
		{"kind":"BLOAT","severity":"MAJOR","evidence":"quoted","from_line":2,"to_line":2,"quote":"y","rationale":"r","failure_scenario":"disk fills up"},
		{"kind":"UNTESTABLE","severity":"MAJOR","evidence":"quoted","from_line":3,"to_line":3,"quote":"z","rationale":"r"}
	]}`
	findings, warnings, _, err := parseFindings(answer, "clarity", 5)
	if err != nil {
		t.Fatalf("parseFindings: %v", err)
	}
	if findings[0].Severity != SeverityMinor || findings[2].Severity != SeverityMinor {
		t.Fatalf("MAJOR without quote/scenario must downgrade: %+v", findings)
	}
	if findings[1].Severity != SeverityMajor {
		t.Fatalf("MAJOR with quote AND scenario must stay MAJOR: %+v", findings[1])
	}
	if len(warnings) != 2 {
		t.Fatalf("expected 2 downgrade warnings, got %v", warnings)
	}
}

func TestSeatEvidenceCappedAtQuoted(t *testing.T) {
	answer := `{"findings":[
		{"kind":"AMBIGUOUS","severity":"MAJOR","evidence":"mechanical","from_line":1,"to_line":1,"quote":"x","rationale":"r","failure_scenario":"s"},
		{"kind":"BLOAT","severity":"MAJOR","evidence":"reproduced","from_line":2,"to_line":2,"quote":"y","rationale":"r","failure_scenario":"s"}
	]}`
	findings, _, _, err := parseFindings(answer, "clarity", 5)
	if err != nil {
		t.Fatalf("parseFindings: %v", err)
	}
	for _, f := range findings {
		if f.Evidence.Rank() > EvidenceQuoted.Rank() {
			t.Fatalf("seat evidence must be capped at quoted, got %s", f.Evidence)
		}
	}
}

func TestVerifyQuotesSpanCheck(t *testing.T) {
	artifact := "line one\nnever delete files\nline three\nline four\nline five\n" +
		"line six\nline seven\nline eight\nline nine\nline ten\nFAR-QUOTED-TOKEN\n" +
		"line twelve\nSHARED-PHRASE alpha\nSHARED-PHRASE beta\n"
	findings := []Finding{
		// Quote real but span off by one → re-placed, evidence stays quoted.
		{Quote: "never delete files", Evidence: EvidenceQuoted, Span: LineSpan{3, 4}},
		// Quote inside its span → stays quoted.
		{Quote: "never delete files", Evidence: EvidenceQuoted, Span: LineSpan{1, 3}},
		// Prompt-style "2 | " prefix copied back must still match.
		{Quote: "2 | never delete files", Evidence: EvidenceQuoted, Span: LineSpan{1, 2}},
		// Real text far outside the claimed span: the ±3 window misses, but the
		// quote matches exactly one location in the artifact → re-placed, stays
		// quoted (the degenerate-span rule: the quote is the evidence).
		{Quote: "FAR-QUOTED-TOKEN", Evidence: EvidenceQuoted, Span: LineSpan{1, 1}},
		// Real text matching TWO locations: ambiguous placement → opinion.
		{Quote: "SHARED-PHRASE", Evidence: EvidenceQuoted, Span: LineSpan{1, 1}},
		// Text that exists nowhere in the artifact → opinion.
		{Quote: "GHOST-TEXT-NOWHERE", Evidence: EvidenceQuoted, Span: LineSpan{1, 2}},
	}
	verifyQuotes(artifact, findings)
	// Re-placement prefers the window nearest the claimed span: the quote
	// lives on line 2 and the claimed span starts at line 3, so the size-2
	// window lines 2-3 wins over lines 1-2.
	if findings[0].Evidence != EvidenceQuoted || findings[0].Span.FromLine != 2 || findings[0].Span.ToLine != 3 {
		t.Fatalf("nearby real quote must re-place span, got %s span %+v", findings[0].Evidence, findings[0].Span)
	}
	if findings[1].Evidence != EvidenceQuoted {
		t.Fatalf("quote inside span must keep evidence, got %s", findings[1].Evidence)
	}
	if findings[2].Evidence != EvidenceQuoted || findings[2].Quote != "never delete files" {
		t.Fatalf("line-number prefix must be stripped, got %q / %s", findings[2].Quote, findings[2].Evidence)
	}
	if findings[3].Evidence != EvidenceQuoted || findings[3].Span.FromLine != 11 || findings[3].Span.ToLine != 11 {
		t.Fatalf("unique far quote must re-place to its one location, got %s span %+v", findings[3].Evidence, findings[3].Span)
	}
	if findings[4].Evidence != EvidenceOpinion {
		t.Fatalf("quote matching two locations must downgrade (ambiguous), got %s", findings[4].Evidence)
	}
	if findings[5].Evidence != EvidenceOpinion {
		t.Fatalf("quote absent from the artifact must downgrade, got %s", findings[5].Evidence)
	}
}

// The severity cap must hold on every path through the quote check,
// including the early returns: a ghost quote (continue) and a self-declared
// low-evidence MAJOR (early return) both used to reach clustering still
// MAJOR, where they could merge with an INFO/quoted member.
func TestVerifyQuotesCapsSubQuotedMajor(t *testing.T) {
	artifact := "alpha\nbeta\ngamma\n"
	findings := []Finding{
		// Ghost quote: the check downgrades to opinion and returns early —
		// the cap must still run.
		{Kind: KindContradiction, Severity: SeverityMajor, Evidence: EvidenceQuoted,
			Quote: "GHOST-TEXT-NOWHERE", Span: LineSpan{1, 2}},
		// Self-declared sub-quoted evidence: the check returns before
		// touching the quote — the cap must still run.
		{Kind: KindContradiction, Severity: SeverityMajor, Evidence: EvidenceOpinion,
			Quote: "alpha", Span: LineSpan{1, 1}},
	}
	verifyQuotes(artifact, findings)
	for i, want := range []string{"ghost quote", "self-declared opinion"} {
		if findings[i].Severity != SeverityMinor {
			t.Fatalf("%s: MAJOR with sub-quoted evidence must cap to MINOR, got %s", want, findings[i].Severity)
		}
	}
}

// A genuine "12 | x" text line must survive: unconditional stripping mangled
// the quote and downgraded real quoted evidence to opinion — which also
// starved the comprehension gate of quotable evidence.
func TestVerifyQuotesKeepsGenuineNumberedLines(t *testing.T) {
	artifact := "decision table:\n12 | risk accepted\ntrailing line\n"
	findings := []Finding{
		{Quote: "decision table:\n12 | risk accepted", Evidence: EvidenceQuoted, Span: LineSpan{1, 2}},
	}
	verifyQuotes(artifact, findings)
	if findings[0].Evidence != EvidenceQuoted {
		t.Fatalf("genuine numbered line must keep evidence, got %s", findings[0].Evidence)
	}
	if findings[0].Quote != "decision table:\n12 | risk accepted" {
		t.Fatalf("genuine numbered line must not be stripped, got %q", findings[0].Quote)
	}
}

func TestClusterSeverityEscalationRank(t *testing.T) {
	findings := []Finding{
		mkFinding("F001", "clarity", KindAmbiguous, SeverityInfo, EvidenceQuoted, LineSpan{2, 3}),
		mkFinding("F002", "loophole", KindAmbiguous, SeverityMinor, EvidenceQuoted, LineSpan{2, 3}),
	}
	clusters := clusterFindings(nil, findings)
	if len(clusters) != 1 || clusters[0].Severity != SeverityMinor {
		t.Fatalf("severity must escalate INFO→MINOR, got %+v", clusters)
	}
}

func TestSensitivePathsBlocked(t *testing.T) {
	for _, p := range []string{".env", ".env.local", "certs/server.pem", "id_rsa", "keys/api.key", "config/.netrc", "creds.p12"} {
		if !isSensitivePath(p) {
			t.Fatalf("%q must be sensitive", p)
		}
	}
	for _, p := range []string{"main.go", "docs/readme.md", "sub/envvar.go"} {
		if isSensitivePath(p) {
			t.Fatalf("%q must not be sensitive", p)
		}
	}
}

func TestReadFileRedactsSecrets(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "cfg.yaml"), []byte("password: hunter2222\nok: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("SECRET=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w := wsTools(t, root)
	out, err := (readFileTool{w}).Execute(context.Background(), json.RawMessage(`{"path":"cfg.yaml"}`))
	if err != nil {
		t.Fatalf("read_file: %v", err)
	}
	if !strings.Contains(out, "[REDACTED:generic_password]") || strings.Contains(out, "hunter2222") {
		t.Fatalf("secret must be redacted in tool output: %q", out)
	}
	if _, err := (readFileTool{w}).Execute(context.Background(), json.RawMessage(`{"path":".env"}`)); err == nil {
		t.Fatal(".env must be refused")
	}
}

// A from/to window that opens INSIDE a PEM key block must not receive the
// raw body: redaction runs on the whole file before any slicing.
func TestReadFileRedactsKeyBodyInsideWindow(t *testing.T) {
	root := t.TempDir()
	pem := "-----BEGIN " + "RSA PRIVATE KEY-----\n" +
		"Proc-Type: 4,ENCRYPTED\n" +
		"DEK-Info: DES-EDE3-CBC,0000AABB\n" +
		"FAKEBODY0000000000000000000000000\n" +
		"FAKEBODY1111111111111111111111111\n" +
		"-----END " + "RSA PRIVATE KEY-----\n" +
		"after: value\n"
	if err := os.WriteFile(filepath.Join(root, "service.yaml"), []byte(pem), 0o644); err != nil {
		t.Fatal(err)
	}
	w := wsTools(t, root)
	out, err := (readFileTool{w}).Execute(context.Background(), json.RawMessage(`{"path":"service.yaml","from_line":3,"to_line":5}`))
	if err != nil {
		t.Fatalf("read_file: %v", err)
	}
	if strings.Contains(out, "FAKEBODY") {
		t.Fatalf("key body must never reach the model, got %q", out)
	}
	// The body lines collapse to empty lines (newlines preserved), and the
	// window that does contain the masked block shows the marker.
	if !strings.HasPrefix(out, "   3 | \n") {
		t.Fatalf("in-block lines must be empty after masking, got %q", out)
	}
	head, err := (readFileTool{w}).Execute(context.Background(), json.RawMessage(`{"path":"service.yaml","from_line":1,"to_line":1}`))
	if err != nil {
		t.Fatalf("read_file head: %v", err)
	}
	if !strings.Contains(head, "[REDACTED:private_key_block]") || strings.Contains(head, "BEGIN") {
		t.Fatalf("masked marker expected at the block's first line, got %q", head)
	}
}

func TestGrepRepoLineNumbersOnly(t *testing.T) {
	w := wsTools(t, testWorkspace(t))
	out, err := (grepRepoTool{w}).Execute(context.Background(), json.RawMessage(`{"pattern":"TODO"}`))
	if err != nil {
		t.Fatalf("grep: %v", err)
	}
	if !strings.Contains(out, "doc.md:2\n") {
		t.Fatalf("expected path:line output, got %q", out)
	}
	if strings.Contains(out, "TODO") && strings.Contains(out, "doc.md:2:") {
		t.Fatalf("content must not be exposed, got %q", out)
	}
}

func TestUsageAccountedByTag(t *testing.T) {
	t.Setenv("SCOUT_TEST_KEY", "test-key")
	var counts int
	baseURL := newMockLLM(t, func(system, user, model string) string {
		counts++
		if strings.Contains(system, "JUDGE") {
			return `{"verdict":"CONFIRMED","rationale":"ok"}`
		}
		return `{"findings":[{"kind":"AMBIGUOUS","severity":"MAJOR","evidence":"quoted","from_line":1,"to_line":1,"quote":"q","rationale":"r","failure_scenario":"s"}]}`
	})
	cfg := scoutTestConfig(baseURL)
	cfg.defaults()
	usage := &UsageTotals{}
	errs := []string{}
	caller := newModelCaller(cfg, nil, usage, &errs)
	clusters := []Cluster{{
		Kind: KindAmbiguous, Severity: SeverityMajor, Evidence: EvidenceQuoted,
		Span: LineSpan{1, 2}, Seats: []string{"clarity", "loophole"},
	}}
	findings := []Finding{
		{ID: "F001", Seat: "clarity", Kind: KindAmbiguous, Severity: SeverityMajor, Evidence: EvidenceQuoted, Span: LineSpan{1, 2}, Quote: "q"},
		{ID: "F002", Seat: "loophole", Kind: KindAmbiguous, Severity: SeverityMajor, Evidence: EvidenceQuoted, Span: LineSpan{1, 2}, Quote: "q"},
	}
	caller.closeVerdicts(context.Background(), "a\nb\n", clusters, findings)
	if usage.Calls == 0 {
		t.Fatal("usage must be accounted")
	}
	tags := caller.usageTags()
	if _, ok := tags["judge"]; !ok {
		t.Fatalf("judge usage must be tagged, tags=%v", tags)
	}
}

// Regression: withTools clones share one accounting sink (one lock), so
// concurrent seat callers neither lose usage updates nor split per-tag maps.
func TestWithToolsClonesShareSink(t *testing.T) {
	cfg := &Config{}
	usage := &UsageTotals{}
	errs := []string{}
	caller := newModelCaller(cfg, nil, usage, &errs)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c := caller.withTools(nil)
			for j := 0; j < 50; j++ {
				c.addUsage("seat", 10, 5, 3)
				c.recordError("e%d-%d", i, j)
			}
		}(i)
	}
	wg.Wait()
	if usage.Calls != 400 || usage.InputTokens != 4000 || usage.OutputTokens != 2000 {
		t.Fatalf("lost usage updates: %+v", usage)
	}
	tags := caller.usageTags()
	if tags["seat"].Calls != 400 {
		t.Fatalf("per-tag accounting split across clones: %+v", tags)
	}
	if len(errs) != 400 {
		t.Fatalf("lost error records: %d", len(errs))
	}
}

// Regression: read_file refuses oversized files instead of buffering them.
func TestReadFileToolStatCap(t *testing.T) {
	root := testWorkspace(t)
	big := filepath.Join(root, "big.bin")
	if err := os.WriteFile(big, make([]byte, maxReadFileStatBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	w := wsTools(t, root)
	if _, err := (readFileTool{w}).Execute(context.Background(), json.RawMessage(`{"path":"big.bin"}`)); err == nil {
		t.Fatal("oversized file must be refused, not buffered")
	}
	// Files under the cap keep working.
	if _, err := (readFileTool{w}).Execute(context.Background(), json.RawMessage(`{"path":"doc.md"}`)); err != nil {
		t.Fatalf("normal read broken: %v", err)
	}
}

// Regression: grep_repo stats before reading; oversized files are skipped
// without allocating their full size.
func TestGrepRepoSkipsOversized(t *testing.T) {
	root := testWorkspace(t)
	big := filepath.Join(root, "big.log")
	if err := os.WriteFile(big, []byte(strings.Repeat("TODO\n", 1+((1<<20)/5))), 0o644); err != nil {
		t.Fatal(err)
	}
	w := wsTools(t, root)
	out, err := (grepRepoTool{w}).Execute(context.Background(), json.RawMessage(`{"pattern":"TODO"}`))
	if err != nil {
		t.Fatalf("grep: %v", err)
	}
	if strings.Contains(out, "big.log") {
		t.Fatalf("oversized file must be skipped, got %q", out)
	}
	if !strings.Contains(out, "doc.md") {
		t.Fatalf("normal files must still be searched, got %q", out)
	}
}
