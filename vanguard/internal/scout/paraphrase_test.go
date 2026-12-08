package scout

import (
	"strings"
	"testing"
)

// The comprehension seat's paraphrase is a report deliverable: parsed from
// the seat answer, carried only by that seat, and printed first in the text
// report even when the seat raised no findings (design §Council).
func TestParaphraseParsedForComprehensionOnly(t *testing.T) {
	answer := `{"paraphrase":"The document asks to rotate keys; it assumes CI access.","findings":[]}`
	findings, _, paraphrase, err := parseFindings(answer, "comprehension", 5)
	if err != nil {
		t.Fatalf("parseFindings: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("no findings expected, got %+v", findings)
	}
	if !strings.Contains(paraphrase, "rotate keys") {
		t.Fatalf("paraphrase lost: %q", paraphrase)
	}
	if _, _, p, err := parseFindings(answer, "clarity", 5); err != nil || p != "" {
		t.Fatalf("non-comprehension seat must not carry a paraphrase, got %q err=%v", p, err)
	}
}

func TestRenderTextLeadsWithParaphrase(t *testing.T) {
	rep := &RunReport{
		Artifact:    "spec.md",
		Paraphrases: []string{"The document asks to rotate keys; it assumes CI access."},
		OpenMajor:   0,
	}
	out := RenderText(rep, nil)
	head := firstLine(out)
	if head != "scout: spec.md" {
		t.Fatalf("title must stay first, got %q", head)
	}
	if !strings.Contains(out, "== How a fresh reader reads this document ==") {
		t.Fatalf("paraphrase section missing:\n%s", out)
	}
	if idx := strings.Index(out, "How a fresh reader"); idx >= 0 {
		if other := strings.Index(out, "Mechanical checks"); other >= 0 && other < idx {
			t.Fatal("paraphrase must lead the report body")
		}
	}
	if !strings.Contains(out, "rotate keys") {
		t.Fatalf("paraphrase body lost:\n%s", out)
	}

	// A report without paraphrases must not print the section.
	plain := RenderText(&RunReport{Artifact: "spec.md"}, nil)
	if strings.Contains(plain, "fresh reader") {
		t.Fatalf("empty paraphrase must omit the section:\n%s", plain)
	}
}
