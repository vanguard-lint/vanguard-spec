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
	findings, _, claim, err := parseFindings(answer, "comprehension", 5)
	if err != nil {
		t.Fatalf("parseFindings: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("no findings expected, got %+v", findings)
	}
	if claim == nil || !strings.Contains(claim.Paraphrase, "rotate keys") {
		t.Fatalf("paraphrase lost: %+v", claim)
	}
	if claim.Blocked {
		t.Fatal("a plain paraphrase must not claim blocked")
	}
	if _, _, p, err := parseFindings(answer, "clarity", 5); err != nil || p != nil {
		t.Fatalf("non-comprehension seat must not carry a claim, got %+v err=%v", p, err)
	}
}

// The blocked claim is a comprehension-seat deliverable: parsed with the
// reason, defaulting to false when the field is absent.
func TestBlockedClaimParsed(t *testing.T) {
	answer := `{"paraphrase":"The artifact asks to follow the attached checklist, which is absent.","blocked":true,"blocked_reason":"the referenced checklist is not part of the envelope","findings":[]}`
	_, _, claim, err := parseFindings(answer, "comprehension", 5)
	if err != nil {
		t.Fatalf("parseFindings: %v", err)
	}
	if claim == nil || !claim.Blocked {
		t.Fatalf("blocked claim lost: %+v", claim)
	}
	if !strings.Contains(claim.Reason, "checklist") {
		t.Fatalf("blocked_reason lost: %q", claim.Reason)
	}
	// Absent field defaults to false — a model that ignores the new
	// fields can only ever hand off to the council.
	_, _, plain, err := parseFindings(`{"paraphrase":"ok","findings":[]}`, "comprehension", 5)
	if err != nil {
		t.Fatalf("parseFindings: %v", err)
	}
	if plain.Blocked {
		t.Fatal("absent blocked field must default to false")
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
