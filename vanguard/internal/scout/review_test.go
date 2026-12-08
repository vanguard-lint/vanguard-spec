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

// Multi-byte runes must not skew the byte-offset-to-line mapping: the
// normalized index is a byte offset, the line map counts runes.
func TestQuoteSpanMultibyteArtifacts(t *testing.T) {
	artifact := "# Tài liệu\n\nDòng hai có dấu tiếng Việt.\nDòng ba.\n"
	from, to, ok := quoteSpan(artifact, "Dòng hai có dấu tiếng Việt.")
	if !ok {
		t.Fatal("quote in an accented artifact must be located")
	}
	if from != 3 || to != 3 {
		t.Fatalf("span = %d-%d, want 3-3", from, to)
	}
	// CJK: three bytes per rune, five lines before the quote.
	artifact = "一\n二\n三\n四\n五\n六の行に引用がある\n"
	from, to, ok = quoteSpan(artifact, "六の行に引用がある")
	if !ok {
		t.Fatal("quote in a CJK artifact must be located")
	}
	if from != 6 || to != 6 {
		t.Fatalf("span = %d-%d, want 6-6", from, to)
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
