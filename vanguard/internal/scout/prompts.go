package scout

import (
	"embed"
	"fmt"
	"strings"
)

// The seat and judge lenses are markdown files in this package's rules/
// directory, embedded into the binary at build time: the checklists version
// with the source instead of hiding in Go string literals. A store may
// still override any lens via scout/rules/<name>.md (rules.go).

//go:embed rules/*.md
var embeddedRules embed.FS

// builtinLens returns the shipped default lens for a seat — read from the
// embedded rule files so markdown stays the single source of truth.
func builtinLens(seat SeatName) string {
	if lens, ok := embeddedLens(string(seat)); ok {
		return lens
	}
	return "You are a review seat. Report findings that would change executor behavior."
}

// embeddedLens reads one embedded rule file (BOM/CRLF normalized, trimmed).
func embeddedLens(name string) (string, bool) {
	data, err := embeddedRules.ReadFile("rules/" + name + ".md")
	if err != nil {
		return "", false
	}
	text := strings.TrimSpace(
		strings.ReplaceAll(strings.TrimPrefix(string(data), "\ufeff"), "\r\n", "\n"))
	if text == "" {
		return "", false
	}
	return text, true
}

// seatPrompt builds a seat system prompt: the lens (from an external rule
// file when one is set, embedded default otherwise) plus the invariant output
// contract that parsing enforces — the contract never lives in the file.
func seatPrompt(seat SeatName, language, lens string) string {
	if strings.TrimSpace(lens) == "" {
		lens = builtinLens(seat)
	}
	return strings.Join([]string{
		lens,
		"",
		"Error kinds (use exactly one per finding): AMBIGUOUS, CONTRADICTION,",
		"MISSING_CONSTRAINT, BLOAT, PHANTOM_REF, UNTESTABLE, LOOPHOLE, UNASKED_GAP.",
		"Severity: MAJOR (would change executor behavior), MINOR (risk without certain harm),",
		"INFO (style). Evidence ladder, use the strongest you actually have:",
		"reproduced > mechanical > source > quoted > opinion.",
		"",
		"Rules:",
		"- Every finding MUST quote the exact artifact text and give from_line/to_line (1-based).",
		"- Absence claims (missing constraint, undefined case, unhandled input) cannot quote what",
		"  is not there: quote the exact line where the missing content belongs (the step, section,",
		"  or rule it should extend) and name what is missing. That is the only valid quote for an",
		"  absence claim; do not quote unrelated text.",
		"- MAJOR requires evidence at least 'quoted' AND a failure_scenario.",
		"- 'opinion' alone can never support MAJOR.",
		"- Report nothing rather than invent findings. An empty findings list is a valid answer.",
		"- Do not edit or rewrite the artifact. To suggest a change, add a fix object.",
		"",
		"Output STRICT JSON only, no prose before or after:",
		`{"findings":[{"kind":"<KIND>","severity":"<SEVERITY>","evidence":"<LEVEL>",` +
			`"from_line":<int>,"to_line":<int>,"quote":"<exact text>",` +
			`"rationale":"<why>","failure_scenario":"<concrete failure>","fix":{"replacement":"<text>","rationale":"<why>"}}]}`,
		fmt.Sprintf("- Write rationale and failure_scenario prose in %s. Field names stay English.", language),
		"",
		"Evidence discipline: you may claim at most 'quoted'. 'mechanical' and 'reproduced'",
		"are reserved for code gates and are capped to 'quoted' if you claim them.",
	}, "\n")
}

// judgePrompt is the anonymous judge prompt for split clusters (design §6).
// A custom lens (external rule file) replaces the identity paragraph; the
// evidence rules and JSON contract always stay code-owned.
func judgePrompt(language, lens string) string {
	if strings.TrimSpace(lens) == "" {
		if shipped, ok := embeddedLens(judgeRuleName); ok {
			lens = shipped
		} else {
			lens = "You are the JUDGE. Two or more review seats disagree about a claim against an artifact.\n" +
				"You receive the artifact excerpt and the merged claim. Seat names are withheld.\n" +
				"Decide whether the claim is supported by the artifact text itself."
		}
	}
	return strings.Join([]string{
		lens,
		"",
		"Rules:",
		"- Judge only what the artifact says; do not use outside knowledge to rescue a weak claim.",
		"- If the evidence quotes do not match the artifact exactly, reject.",
		"",
		"Output STRICT JSON only:",
		`{"verdict":"CONFIRMED"|"REJECTED","rationale":"<why>"}`,
		fmt.Sprintf("- Write rationale prose in %s.", language),
	}, "\n")
}

// inputMaterializerPrompt turns a generic default-input description into one
// concrete value shared by every probe run.
func inputMaterializerPrompt() string {
	return strings.Join([]string{
		"Turn the described input into ONE concrete, realistic value for executing an artifact.",
		"Example: \"A boundary input: missing field, empty value, or maximum size.\" → \"the empty string\".",
		"Output STRICT JSON only:",
		`{"input":"<the concrete value>"}`,
	}, "\n")
}

// planPrompt is the probe user prompt requesting a decision plan (design §5).
func planPrompt(input string) string {
	return strings.Join([]string{
		"Execute the artifact's instructions for the following input, planning only (no side effects).",
		"",
		"INPUT:",
		input,
		"",
		"Respond with STRICT JSON only:",
		`{"steps":[{"action":"<verb>","target":"<what it applies to>","condition":"<when/why>"}]}`,
		"- 1 to 12 steps. If the artifact tells you to stop or reject, encode that as a single stop step.",
	}, "\n")
}

// seatUserPrompt builds the user message: artifact plus mechanical context.
func seatUserPrompt(artifact string, lint *LintResult, refs *RefReport, probe *ProbeReport) string {
	var b strings.Builder
	b.WriteString("ARTIFACT UNDER REVIEW (line numbers 1-based):\n\n")
	for i, line := range strings.Split(artifact, "\n") {
		fmt.Fprintf(&b, "%4d | %s\n", i+1, line)
	}
	if lint != nil && len(lint.Hits) > 0 {
		b.WriteString("\nTIER-0 LINT REPORT (code gates; context for your review, not your evidence level):\n")
		for _, h := range lint.Hits {
			fmt.Fprintf(&b, "- %s line %d rule=%s severity=%s: %s\n", h.Gate, h.Line, h.Rule, h.Severity, h.Detail)
		}
	}
	if refs != nil && len(refs.Unresolved) > 0 {
		b.WriteString("\nUNRESOLVED REFERENCES (already mechanical findings, do not re-report as new):\n")
		for _, r := range refs.Unresolved {
			fmt.Fprintf(&b, "- %s %q line %d: %s\n", r.Type, r.Value, r.Line, r.Reason)
		}
	}
	if probe != nil && len(probe.OverThreshold) > 0 {
		b.WriteString("\nPROBE DIVERGENCE above threshold on inputs: " +
			strings.Join(probe.OverThreshold, ", ") + "\n")
		b.WriteString("This is a global signal: find the sentences that allow the differing behaviors\n" +
			"and report them with a quote from the artifact as your evidence.\n")
	}
	return b.String()
}

// ArtifactKindOf parses `kind:` from YAML frontmatter (exported for cmd use).
func ArtifactKindOf(artifact string) (ArtifactKind, bool) {
	return artifactKindFromFrontmatter(artifact)
}

// ArtifactCriticalityOf parses `criticality:` from frontmatter (default NORMAL).
func ArtifactCriticalityOf(artifact string) string {
	return artifactCriticalityFromFrontmatter(artifact)
}

// artifactKindFromFrontmatter parses `kind:` from YAML frontmatter, if any.
func artifactKindFromFrontmatter(artifact string) (ArtifactKind, bool) {
	lines := strings.Split(artifact, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return "", false
	}
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "---" {
			break
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "kind:") {
			switch strings.TrimSpace(strings.TrimPrefix(lower, "kind:")) {
			case "prompt":
				return KindPrompt, true
			case "skill":
				return KindSkill, true
			case "spec":
				return KindSpec, true
			}
		}
	}
	return "", false
}

// artifactCriticalityFromFrontmatter parses `criticality:` (default NORMAL).
func artifactCriticalityFromFrontmatter(artifact string) string {
	lines := strings.Split(artifact, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return "NORMAL"
	}
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "---" {
			break
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "criticality:") {
			switch strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(lower, "criticality:"))) {
			case "LOW":
				return "LOW"
			case "HIGH":
				return "HIGH"
			case "CRITICAL":
				return "CRITICAL"
			}
		}
	}
	return "NORMAL"
}
