package scout

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadGoldenInputsDefaults(t *testing.T) {
	dir := t.TempDir()
	artifact := filepath.Join(dir, "skill.md")
	if err := os.WriteFile(artifact, []byte(lintSample), 0o644); err != nil {
		t.Fatal(err)
	}
	inputs, golden, err := LoadGoldenInputs(artifact)
	if err != nil {
		t.Fatalf("defaults expected, got %v", err)
	}
	if golden {
		t.Fatal("missing sidecar must report golden=false")
	}
	if len(inputs) != 3 {
		t.Fatalf("expected 3 default inputs, got %d", len(inputs))
	}
	destructive := 0
	for _, in := range inputs {
		if in.Destructive {
			destructive++
		}
	}
	if destructive != 1 {
		t.Fatalf("exactly one destructive input expected, got %d", destructive)
	}
}

func TestLoadGoldenInputsSidecar(t *testing.T) {
	dir := t.TempDir()
	artifact := filepath.Join(dir, "skill.md")
	if err := os.WriteFile(artifact, []byte(lintSample), 0o644); err != nil {
		t.Fatal(err)
	}
	golden := `{"inputs":[{"name":"only","prompt":"do the thing"},{"name":"","prompt":"nameless"}]}`
	if err := os.WriteFile(filepath.Join(dir, "skill.golden.json"), []byte(golden), 0o644); err != nil {
		t.Fatal(err)
	}
	inputs, _, err := LoadGoldenInputs(artifact)
	if err != nil {
		t.Fatalf("sidecar: %v", err)
	}
	if len(inputs) != 2 || inputs[0].Name != "only" || inputs[1].Name != "input_1" {
		t.Fatalf("inputs = %+v", inputs)
	}
	// Corrupt sidecar fails closed.
	if err := os.WriteFile(filepath.Join(dir, "skill.golden.json"), []byte("{nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadGoldenInputs(artifact); err == nil {
		t.Fatal("corrupt sidecar must fail")
	}
}

func TestRunProbeDivergence(t *testing.T) {
	t.Setenv("SCOUT_TEST_KEY", "test-key")
	baseURL := newMockLLM(t, func(system, user, model string) string {
		switch model {
		case "m1":
			return `{"steps":[{"action":"read","target":"input","condition":"always"},{"action":"answer","target":"user","condition":"always"}]}`
		case "m2":
			return `{"steps":[{"action":"write","target":"disk","condition":"always"}]}`
		}
		t.Fatalf("unexpected model %q", model)
		return ""
	})
	cfg := scoutTestConfig(baseURL)
	cfg.defaults()
	caller := newModelCaller(cfg, nil, &UsageTotals{}, &[]string{})
	rep, runs, err := RunProbe(context.Background(), caller, "artifact text", defaultProbeInputs(), false, 1)
	if err != nil {
		t.Fatalf("RunProbe: %v", err)
	}
	if len(runs) != rep.Runs {
		t.Fatalf("runs = %d, rep.Runs = %d", len(runs), rep.Runs)
	}
	// Destructive inputs get the ×2+1 multiplier.
	if rep.Runs != 4+6 { // 2 plain inputs × 2 models × 1 run + 1 destructive × 2 models × 3 runs
		t.Fatalf("runs = %d, want 10", rep.Runs)
	}
	if rep.UnparsedPlans != 0 {
		t.Fatalf("unparsed = %d", rep.UnparsedPlans)
	}
	// m1 and m2 plans are fully disjoint. Plain inputs (1 run per model):
	// pure inter-model divergence = 1. The destructive input runs 3× per
	// model, so within-model identical pairs dilute the mean — still must
	// exceed the threshold.
	for _, in := range rep.Inputs {
		if in == "adversarial" {
			if rep.Divergence[in] <= rep.MaxDivergence {
				t.Fatalf("adversarial divergence %v must exceed threshold", rep.Divergence[in])
			}
			continue
		}
		if rep.Divergence[in] < 0.99 {
			t.Fatalf("disjoint models must diverge ≈1 for %s, got %v", in, rep.Divergence[in])
		}
	}
	if len(rep.OverThreshold) != len(rep.Inputs) {
		t.Fatalf("all inputs must be over threshold 0.34: %+v", rep.OverThreshold)
	}
}

func TestRunProbeUnparseablePlansCounted(t *testing.T) {
	t.Setenv("SCOUT_TEST_KEY", "test-key")
	baseURL := newMockLLM(t, func(system, user, model string) string {
		return "I refuse to answer in JSON."
	})
	cfg := scoutTestConfig(baseURL)
	cfg.defaults()
	caller := newModelCaller(cfg, nil, &UsageTotals{}, &[]string{})
	rep, _, err := RunProbe(context.Background(), caller, "artifact", defaultProbeInputs(), false, 1)
	if err != nil {
		t.Fatalf("RunProbe: %v", err)
	}
	if rep.UnparsedPlans != rep.Runs {
		t.Fatalf("unparsed = %d, runs = %d", rep.UnparsedPlans, rep.Runs)
	}
}

// artifactForReview is a valid skill artifact used by pipeline tests.
const artifactForReview = `---
kind: skill
---
# Description
Use this skill to translate shell commands. Not for destructive work.

# Steps
1. Read the request.
2. Print one command per line.

# Tools
Use ` + "`read_file`" + ` and ` + "`list_dir`" + ` only.

# Done
The commands printed with no side effects.
`

func TestReviewTier0BlockedBySecret(t *testing.T) {
	dir := t.TempDir()
	store := filepath.Join(dir, ".vanguard")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(dir, "bad.md")
	if err := os.WriteFile(artifact, []byte(artifactForReview+"\nkey: sk-abcdefghijklmnopqrstuvwx\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{} // no providers needed: tier 0 fails before any model call
	tier1 := 1
	rep, _, err := Review(context.Background(), cfg, ReviewOptions{ArtifactPath: artifact, StoreDir: store, TierOverride: &tier1})
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	if !strings.Contains(strings.Join(rep.Errors, " "), GateSecrets) {
		t.Fatalf("expected secrets gate failure, errors = %v", rep.Errors)
	}
	if rep.OpenMajor == 0 {
		t.Fatal("blocked lint must map to an open MAJOR")
	}
}

func TestReviewTier0CleanNoModelCalls(t *testing.T) {
	dir := t.TempDir()
	store := filepath.Join(dir, ".vanguard")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(dir, "ok.md")
	if err := os.WriteFile(artifact, []byte(artifactForReview), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{} // tier 0 only: no provider required
	tier0 := 0
	rep, _, err := Review(context.Background(), cfg, ReviewOptions{ArtifactPath: artifact, StoreDir: store, TierOverride: &tier0})
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	if rep.OpenMajor != 0 {
		t.Fatalf("clean artifact must be clean, clusters = %+v", rep.Clusters)
	}
	if rep.Kind != KindSkill || rep.Tier != 0 {
		t.Fatalf("kind=%s tier=%d", rep.Kind, rep.Tier)
	}
}

func TestReviewTier1Pipeline(t *testing.T) {
	t.Setenv("SCOUT_TEST_KEY", "test-key")
	baseURL := newMockLLM(t, func(system, user, model string) string {
		switch {
		case strings.Contains(user, "INPUT:"): // probe plan requests
			return `{"steps":[{"action":"read","target":"input","condition":"always"}]}`
		case strings.Contains(system, "IMPLEMENTER"):
			return `{"findings":[{"kind":"MISSING_CONSTRAINT","severity":"MAJOR","evidence":"quoted","from_line":4,"to_line":4,"quote":"Read the request.","rationale":"no limit on request size","failure_scenario":"huge input exhausts memory"}]}`
		default:
			return `{"findings":[]}`
		}
	})
	dir := t.TempDir()
	store := filepath.Join(dir, ".vanguard")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(dir, "skill.md")
	if err := os.WriteFile(artifact, []byte(artifactForReview), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := scoutTestConfig(baseURL)
	cfg.defaults()
	tier1 := 1
	rep, proposals, err := Review(context.Background(), cfg, ReviewOptions{
		ArtifactPath: artifact, StoreDir: store, TierOverride: &tier1,
	})
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	if rep.Tier != 1 || rep.Probe == nil {
		t.Fatalf("tier=%d probe=%+v", rep.Tier, rep.Probe)
	}
	found := false
	for _, c := range rep.Clusters {
		if c.Kind == KindMissingConstraint {
			// Single seat + quoted evidence → UNVERIFIED_SUSPICION (no false confirm).
			if c.Verdict == VerdictUnverifiedSuspicion {
				found = true
			} else {
				t.Fatalf("single-seat quoted finding must be UNVERIFIED_SUSPICION, got %s", c.Verdict)
			}
		}
	}
	if !found {
		t.Fatalf("expected the implementer finding to survive, clusters = %+v", rep.Clusters)
	}
	if len(proposals.List()) != 0 {
		t.Fatalf("tier 1 has no tools, proposals must be empty: %+v", proposals.List())
	}
	if rep.Usage.Calls == 0 {
		t.Fatal("usage must be accounted")
	}
}

func TestVerifyQuotesDowngradesFabricatedQuotes(t *testing.T) {
	artifact := "line one\nnever delete files\nline three\n"
	findings := []Finding{
		{Quote: "never delete files", Evidence: EvidenceMechanical},
		{Quote: "always delete everything", Evidence: EvidenceMechanical},
		{Quote: "", Evidence: EvidenceQuoted},
	}
	verifyQuotes(artifact, findings)
	if findings[0].Evidence != EvidenceMechanical {
		t.Fatalf("matching quote must keep evidence, got %s", findings[0].Evidence)
	}
	if findings[1].Evidence != EvidenceOpinion {
		t.Fatalf("fabricated quote must downgrade to opinion, got %s", findings[1].Evidence)
	}
	if findings[2].Evidence != EvidenceQuoted {
		t.Fatalf("empty quote is not checked, got %s", findings[2].Evidence)
	}
}

func TestIsModuleOrURL(t *testing.T) {
	mods := []string{"gopkg.in/yaml.v3", "github.com/spf13/cobra", "https://example.test/v1"}
	for _, m := range mods {
		if !isModuleOrURL(m) {
			t.Fatalf("%q must be recognized as module/URL", m)
		}
	}
	paths := []string{"docs/design/scout.md", "internal/scout/config.go", "scout.yaml"}
	for _, p := range paths {
		if isModuleOrURL(p) {
			t.Fatalf("%q must remain a path candidate", p)
		}
	}
}

func TestReferenceCheck(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "real.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	artifact := "see `real.md` and `missing.md` and `gopkg.in/yaml.v3`\n"
	rep := ReferenceCheck(artifact, root, "", nil)
	if len(rep.Refs) != 1 || rep.Refs[0].Value != "real.md" {
		t.Fatalf("resolved = %+v", rep.Refs)
	}
	if len(rep.Unresolved) != 1 || rep.Unresolved[0].Value != "missing.md" {
		t.Fatalf("unresolved = %+v", rep.Unresolved)
	}
	if rep.Unresolved[0].Line != 1 {
		t.Fatalf("line = %d", rep.Unresolved[0].Line)
	}
}

func TestReviewKindRequired(t *testing.T) {
	dir := t.TempDir()
	store := filepath.Join(dir, ".vanguard")
	_ = os.MkdirAll(store, 0o755)
	artifact := filepath.Join(dir, "no_frontmatter.md")
	if err := os.WriteFile(artifact, []byte("# Goal\ndo things\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{}
	tier0 := 0
	if _, _, err := Review(context.Background(), cfg, ReviewOptions{ArtifactPath: artifact, StoreDir: store, TierOverride: &tier0}); err == nil {
		t.Fatal("missing kind must fail with guidance")
	}
}
