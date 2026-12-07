package scout

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestEmbeddedRulesComplete guards the shipped defaults: every roster seat
// and the judge must have a non-empty embedded rule file, so a missing or
// emptied markdown file breaks the build here instead of silently degrading
// a seat to the generic lens.
func TestEmbeddedRulesComplete(t *testing.T) {
	roster := append(append([]SeatName{}, Tier1Seats...), Tier2Seats...)
	for _, seat := range roster {
		lens, ok := embeddedLens(string(seat))
		if !ok {
			t.Errorf("embedded rule file missing for seat %s (internal/scout/rules/%s.md)", seat, seat)
		}
		if !strings.Contains(lens, "You are the") {
			t.Errorf("rule file for %s lost its identity line: %q", seat, lens)
		}
	}
	if _, ok := embeddedLens(judgeRuleName); !ok {
		t.Error("embedded rule file missing for judge (internal/scout/rules/judge.md)")
	}
	// The shipped judge lens must reach the prompt when no store file exists.
	if jsys := judgePrompt("en", ""); !strings.Contains(jsys, "You are the JUDGE") {
		t.Fatalf("judge prompt must embed the shipped lens, got %q", firstLine(jsys))
	}
	// Severity vocabulary must match the output schema (MAJOR/MINOR/INFO).
	// OCR-style [BLOCK]/[WARN] labels would force the model to guess a mapping.
	for _, name := range []string{"implementer", "cutter", "clarity", "consistency",
		"completeness", "loophole", "economy", judgeRuleName} {
		lens, _ := embeddedLens(name)
		if strings.Contains(lens, "[BLOCK]") || strings.Contains(lens, "[WARN]") {
			t.Errorf("rule file %s.md uses [BLOCK]/[WARN]; use the schema severities [MAJOR]/[MINOR]", name)
		}
	}
}

func TestLoadLensesMissingFilesFallBack(t *testing.T) {
	lenses, fromFiles, err := LoadLenses(t.TempDir(), Tier1Seats)
	if err != nil {
		t.Fatalf("empty store must load clean, got %v", err)
	}
	if len(fromFiles) != 0 {
		t.Fatalf("no files written, got %v", fromFiles)
	}
	for _, s := range Tier1Seats {
		if lenses[string(s)] != "" {
			t.Fatalf("missing file must map to built-in (empty), got %q for %s", lenses[string(s)], s)
		}
	}
}

func TestLoadLensesOverrideAndJudge(t *testing.T) {
	store := t.TempDir()
	rulesDir := filepath.Join(store, ScoutRulesDir)
	if err := os.MkdirAll(rulesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(rulesDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("clarity.md", "You are the CLARITY seat.\r\nChecklist:\r\n- CLAR-01 [BLOCK] undefined term used as defined.\r\n")
	write("judge.md", "You are the JUDGE. Rule files version with the store.")
	roster := append(append([]SeatName{}, Tier1Seats...), Tier2Seats...)
	lenses, fromFiles, err := LoadLenses(store, roster)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(fromFiles) != 2 {
		t.Fatalf("fromFiles = %v, want clarity + judge", fromFiles)
	}
	if !strings.Contains(lenses["clarity"], "CLAR-01") {
		t.Fatalf("lens body lost: %q", lenses["clarity"])
	}
	if strings.Contains(lenses["clarity"], "\r") {
		t.Fatalf("CRLF must be normalized: %q", lenses["clarity"])
	}
	// The lens override actually reaches the system prompt, contract intact.
	sys := seatPrompt(SeatClarity, "en", lenses["clarity"])
	if !strings.Contains(sys, "CLAR-01") || !strings.Contains(sys, "STRICT JSON") {
		t.Fatalf("override must carry file text and keep the contract: %q", sys)
	}
	jsys := judgePrompt("en", lenses["judge"])
	if !strings.Contains(jsys, "version with the store") || !strings.Contains(jsys, `"verdict"`) {
		t.Fatalf("judge override broken: %q", jsys)
	}
	// Empty lens = built-in fallback.
	if seatPrompt(SeatClarity, "en", "") == sys {
		t.Fatal("built-in lens must differ from the override")
	}
}

func TestLoadLensesEmptyFileFailsLoud(t *testing.T) {
	store := t.TempDir()
	rulesDir := filepath.Join(store, ScoutRulesDir)
	if err := os.MkdirAll(rulesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rulesDir, "cutter.md"), []byte("   \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadLenses(store, Tier1Seats); err == nil {
		t.Fatal("empty rule file must fail loud")
	}
}

func TestLoadLensesOversizedFailsLoud(t *testing.T) {
	store := t.TempDir()
	rulesDir := filepath.Join(store, ScoutRulesDir)
	if err := os.MkdirAll(rulesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("x", maxRuleFileBytes+1)
	if err := os.WriteFile(filepath.Join(rulesDir, "judge.md"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadLenses(store, nil); err == nil {
		t.Fatal("oversized rule file must fail loud")
	}
}
