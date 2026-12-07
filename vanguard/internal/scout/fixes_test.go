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
// design §13 guarantee that was previously only prompt-enforced.

func TestProvenanceResolvingTargetAllowed(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "notes.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := specFixture() + "\nReference: notes.md for context.\n"
	res := RunLint(spec, KindSpec, "NORMAL", root, nil)
	if res.Blocked {
		t.Fatalf("in-workspace cross-reference must not block: %+v", res.Hits)
	}
	// Same shape, dangling target: blocks.
	spec = specFixture() + "\nSource design: outside-doc.md (Vietnamese).\n"
	res = RunLint(spec, KindSpec, "NORMAL", root, nil)
	if !res.Blocked || res.Blocker != GateExternalRefs {
		t.Fatalf("dangling provenance must block, got blocker=%s", res.Blocker)
	}
}

// specFixture is a minimal complete spec used by lint tests.
func specFixture() string {
	return "---\nkind: spec\n---\n# Goal\ndo things.\n\n# Terms\nx: y.\n\n# Behavior\ndoes things.\n\n# Error cases\nbad input rejected.\n\n# Acceptance criteria\n1. Works.\n\n# Dependencies\nnone.\n"
}

func TestLintFalsePositiveRegressions(t *testing.T) {
	base := specFixture()
	cases := []struct {
		name, line string
	}{
		{"url_home", "See https://x.com/home/page and https://y/Users/joe for details."},
		{"negated_external", "Do not fetch external documents; the artifact is self-contained."},
		{"password_prose", "The password: must never be logged."},
		{"fence_abs_path", "Example:\n```\nread C:\\Users\\admin\\notes\\plan.md\n```\n"},
		{"version_numbers", "Version `v1.1` and threshold `0.34` and host `127.0.0.1`."},
	}
	for _, tc := range cases {
		artifact := base + tc.line + "\n"
		res := RunLint(artifact, KindSpec, "NORMAL", "", nil)
		if res.Blocked {
			t.Fatalf("%s: must not block (blocker=%s hits=%+v)", tc.name, res.Blocker, res.Hits)
		}
	}
	// Positive controls still block.
	still := []struct{ name, line string }{
		{"self_admitted", "The reference lives outside this repository."},
		{"abs_path", "Read C:\\Users\\admin\\notes\\plan.md first."},
		{"password_literal", "password: hunter2222"},
	}
	for _, tc := range still {
		artifact := base + tc.line + "\n"
		res := RunLint(artifact, KindSpec, "NORMAL", "", nil)
		if !res.Blocked {
			t.Fatalf("%s: must still block", tc.name)
		}
	}
}

func TestSectionMatchWordBoundary(t *testing.T) {
	// "how" must not match "Show"; "term" must not match "Determine".
	lines := []string{"# Show results", "# Determine outcome"}
	if sectionMatch(lines, []string{"step", "procedure", "how"}) {
		t.Fatal("substring FP: 'how' matched 'Show'")
	}
	if !sectionMatch([]string{"# Steps"}, []string{"step", "how"}) {
		t.Fatal("'step' must match 'Steps'")
	}
	if !sectionMatch([]string{"# Hard constraints"}, []string{"constraint", "must"}) {
		t.Fatal("'constraint' must match 'Constraints'")
	}
}

func TestSpecAcceptanceCriteriaNumbered(t *testing.T) {
	doc := func(criteria string) string {
		return strings.Replace(specFixture(), "1. Works.", criteria, 1)
	}
	if res := RunLint(doc("1. The command exits 0.\n2. No file is written.\n"), KindSpec, "NORMAL", "", nil); res.Blocked {
		t.Fatalf("numbered criteria must pass: %+v", res.Hits)
	}
	res := RunLint(doc("- works\n- fast\n"), KindSpec, "NORMAL", "", nil)
	if !res.Blocked || res.Blocker != GateSections {
		t.Fatalf("unnumbered acceptance criteria must block at sections gate, got %+v", res.Hits)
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
	tier1 := 1
	rep, _, err := Review(context.Background(), cfg, ReviewOptions{ArtifactPath: artifact, StoreDir: store, TierOverride: &tier1})
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	if !rep.ExecutionFailed {
		t.Fatalf("zero seats responded must set ExecutionFailed: %+v", rep)
	}
	if rep.SeatsResponded != 0 || rep.SeatsTotal != 2 {
		t.Fatalf("seats %d/%d", rep.SeatsResponded, rep.SeatsTotal)
	}
	if code := ExitCode(rep); code != 4 {
		t.Fatalf("exit code = %d, want 4", code)
	}
}

func TestProbeSkippedForSpec(t *testing.T) {
	t.Setenv("SCOUT_TEST_KEY", "test-key")
	planCalls := 0
	baseURL := newMockLLM(t, func(system, user, model string) string {
		if strings.Contains(user, "INPUT:") {
			planCalls++
		}
		return `{"findings":[]}`
	})
	dir := t.TempDir()
	store := filepath.Join(dir, ".vanguard")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	spec := "---\nkind: spec\n---\n# Goal\nd.\n\n# Terms\nx: y.\n\n# Behavior\ndoes things.\n\n# Error cases\nbad input rejected.\n\n# Acceptance criteria\n1. exits 0.\n\n# Dependencies\nnone.\n"
	artifact := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(artifact, []byte(spec), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := scoutTestConfig(baseURL)
	cfg.defaults()
	tier1 := 1
	rep, _, err := Review(context.Background(), cfg, ReviewOptions{ArtifactPath: artifact, StoreDir: store, TierOverride: &tier1})
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	if !rep.ProbeSkipped || rep.Probe != nil {
		t.Fatalf("spec must skip the probe: skipped=%v probe=%+v", rep.ProbeSkipped, rep.Probe)
	}
	if planCalls != 0 {
		t.Fatalf("probe plans must not run for a spec, planCalls=%d", planCalls)
	}
}

func TestMajorWithoutQuoteOrScenarioDowngraded(t *testing.T) {
	answer := `{"findings":[
		{"kind":"AMBIGUOUS","severity":"MAJOR","evidence":"quoted","from_line":1,"to_line":1,"quote":"x","rationale":"r"},
		{"kind":"BLOAT","severity":"MAJOR","evidence":"quoted","from_line":2,"to_line":2,"quote":"y","rationale":"r","failure_scenario":"disk fills up"},
		{"kind":"UNTESTABLE","severity":"MAJOR","evidence":"quoted","from_line":3,"to_line":3,"quote":"z","rationale":"r"}
	]}`
	findings, warnings, err := parseFindings(answer, "clarity", 5)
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
	findings, _, err := parseFindings(answer, "clarity", 5)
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
	artifact := "line one\nnever delete files\nline three\nline four\n"
	findings := []Finding{
		// Quote real but placed on the wrong span → opinion.
		{Quote: "never delete files", Evidence: EvidenceQuoted, Span: LineSpan{3, 4}},
		// Quote inside its span → stays quoted.
		{Quote: "never delete files", Evidence: EvidenceQuoted, Span: LineSpan{1, 3}},
		// Prompt-style "2 | " prefix copied back must still match.
		{Quote: "2 | never delete files", Evidence: EvidenceQuoted, Span: LineSpan{1, 2}},
	}
	verifyQuotes(artifact, findings)
	if findings[0].Evidence != EvidenceOpinion {
		t.Fatalf("quote outside span must downgrade, got %s", findings[0].Evidence)
	}
	if findings[1].Evidence != EvidenceQuoted {
		t.Fatalf("quote inside span must keep evidence, got %s", findings[1].Evidence)
	}
	if findings[2].Evidence != EvidenceQuoted || findings[2].Quote != "never delete files" {
		t.Fatalf("line-number prefix must be stripped, got %q / %s", findings[2].Quote, findings[2].Evidence)
	}
}

func TestClusterSeverityEscalationRank(t *testing.T) {
	findings := []Finding{
		mkFinding("F001", "clarity", KindAmbiguous, SeverityInfo, EvidenceQuoted, LineSpan{2, 3}),
		mkFinding("F002", "loophole", KindAmbiguous, SeverityMinor, EvidenceQuoted, LineSpan{2, 3}),
	}
	clusters := clusterFindings(findings)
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
				c.addUsage("seat", 10, 5)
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
