package scout

import (
	"fmt"
	"strings"
	"testing"
)

func TestQuoteSpanFindsMultiLineQuote(t *testing.T) {
	artifact := "# Spec\n\nDeploy the service quickly.\nThe rollout should be fast.\n"
	from, to, ok := quoteSpan(artifact, "Deploy the service quickly.\nThe rollout should be fast.")
	if !ok {
		t.Fatal("quote must be located")
	}
	if from != 3 || to != 4 {
		t.Fatalf("span = %d-%d, want 3-4", from, to)
	}
}

func TestQuoteSpanNormalizesLinePrefixes(t *testing.T) {
	artifact := "line one\nline two\nline three\n"
	from, _, ok := quoteSpan(artifact, "  2 | line two")
	if !ok || from != 2 {
		t.Fatalf("ok=%v from=%d, want true/2", ok, from)
	}
}

func TestQuoteSpanMissingQuote(t *testing.T) {
	if _, _, ok := quoteSpan("alpha\nbeta\n", "gamma delta"); ok {
		t.Fatal("absent quote must not be located")
	}
}

func TestBuildClaimExcerptAnchorsOnQuotes(t *testing.T) {
	// A seat reported span 1-1 for a quote that lives on line 250 of a large
	// artifact; the judge excerpt must still contain the quoted line while
	// staying a window (large artifacts never ship in full).
	lines := make([]string, 0, 251)
	lines = append(lines, "# Spec")
	for i := 2; i < 251; i++ {
		lines = append(lines, fmt.Sprintf("filler %d", i))
	}
	lines = append(lines, "The health check must respond within 30 seconds.")
	artifact := strings.Join(lines, "\n")
	cl := Cluster{
		Kind:     KindContradiction,
		Severity: SeverityMajor,
		Evidence: EvidenceOpinion,
		Span:     LineSpan{FromLine: 1, ToLine: 1},
		Members:  []string{"F1"},
	}
	byID := map[string]Finding{
		"F1": {ID: "F1", Quote: "The health check must respond within 30 seconds."},
	}
	claim := buildClaim(artifact, cl, byID)
	if !strings.Contains(claim, "The health check must respond within 30 seconds.") {
		t.Fatal("judge excerpt must contain the member quote even when the reported span misses it")
	}
	if strings.Contains(claim, "filler 100") {
		t.Fatal("large artifacts must not ship in full to the judge")
	}
}

func TestBuildClaimSmallArtifactShipsWhole(t *testing.T) {
	artifact := "# Spec\n\nSay hello, then exit.\n"
	cl := Cluster{
		Kind:     KindAmbiguous,
		Severity: SeverityMajor,
		Evidence: EvidenceOpinion,
		Span:     LineSpan{FromLine: 1, ToLine: 1},
		Members:  []string{"F1"},
	}
	byID := map[string]Finding{"F1": {ID: "F1", Quote: "Say hello, then exit."}}
	claim := buildClaim(artifact, cl, byID)
	if !strings.Contains(claim, "Say hello, then exit.") {
		t.Fatal("small artifact excerpt must contain the quote")
	}
	if strings.Contains(claim, "...") {
		t.Fatal("small artifacts must ship without gap markers")
	}
}
