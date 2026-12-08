package scout

import (
	"testing"
)

func TestExtractJSONPlain(t *testing.T) {
	got, err := extractJSON(`{"findings":[]}`)
	if err != nil || got != `{"findings":[]}` {
		t.Fatalf("got %q err %v", got, err)
	}
}

func TestExtractJSONFenced(t *testing.T) {
	in := "```json\n{\"a\":1}\n```"
	got, err := extractJSON(in)
	if err != nil || got != `{"a":1}` {
		t.Fatalf("got %q err %v", got, err)
	}
}

func TestExtractJSONWithProse(t *testing.T) {
	in := "Here is my answer:\n{\"a\":{\"b\":\"x{y}z\"}}\nThanks!"
	got, err := extractJSON(in)
	if err != nil || got != `{"a":{"b":"x{y}z"}}` {
		t.Fatalf("got %q err %v", got, err)
	}
}

func TestExtractJSONBracesInsideStrings(t *testing.T) {
	in := `{"q":"a } brace {"}`
	got, err := extractJSON(in)
	if err != nil || got != in {
		t.Fatalf("got %q err %v", got, err)
	}
}

func TestExtractJSONFailures(t *testing.T) {
	for _, in := range []string{"no json here", `{"unbalanced`} {
		if _, err := extractJSON(in); err == nil {
			t.Fatalf("expected error for %q", in)
		}
	}
}

func TestValidateFinding(t *testing.T) {
	f := Finding{Kind: KindAmbiguous, Severity: SeverityMinor, Evidence: EvidenceQuoted, Span: LineSpan{FromLine: 3, ToLine: 2}}
	if err := validateFinding(&f, 10); err != nil {
		t.Fatalf("valid finding rejected: %v", err)
	}
	if f.Span.ToLine < f.Span.FromLine {
		t.Fatal("to_line below from_line must be clamped up")
	}
	f.Span = LineSpan{FromLine: 99, ToLine: 100}
	if err := validateFinding(&f, 10); err == nil {
		t.Fatal("span beyond artifact must fail")
	}
	f.Kind = "MADE_UP"
	if err := validateFinding(&f, 10); err == nil {
		t.Fatal("unknown kind must fail")
	}
	f.Kind = KindBloat
	f.Evidence = "hunch"
	if err := validateFinding(&f, 10); err == nil {
		t.Fatal("unknown evidence must fail")
	}
}

func TestParseFindingsDiscardsInvalid(t *testing.T) {
	answer := `{"findings":[
		{"kind":"AMBIGUOUS","severity":"MINOR","evidence":"quoted","from_line":1,"to_line":1,"quote":"x","rationale":"r"},
		{"kind":"NOPE","severity":"MINOR","evidence":"quoted","from_line":1,"to_line":1,"quote":"x"},
		{"kind":"BLOAT","severity":"WEIRD","evidence":"quoted","from_line":2,"to_line":2,"quote":"y"}
	]}`
	findings, warnings, _, err := parseFindings(answer, "clarity", 5)
	if err != nil {
		t.Fatalf("parseFindings: %v", err)
	}
	if len(findings) != 1 || findings[0].Kind != KindAmbiguous {
		t.Fatalf("findings = %+v", findings)
	}
	if len(warnings) != 2 {
		t.Fatalf("expected 2 warnings, got %v", warnings)
	}
}
