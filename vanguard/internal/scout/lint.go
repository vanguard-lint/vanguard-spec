package scout

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Lint gates, fixed order; a blocking failure names its gate (design §3).
const (
	GateSecrets      = "secrets"
	GateEncoding     = "encoding"
	GateMojibake     = "mojibake"
	GateExternalRefs = "external_refs"
	GateSections     = "required_sections"
	GateAmbiguous    = "ambiguous_words"
	GateShouting     = "emphasis_shouting"
	GateBudget       = "line_budget"
)

// mojibakePatterns detect UTF-8 text that was double-encoded through a
// single-byte codepage (valid UTF-8 whose content is corrupted): the em dash
// "—" reads back as "â€"", Vietnamese/CJK bytes as "Ã…/ä¸" runs, and a BOM
// as visible "ï»¿".
var mojibakePatterns = []struct {
	name string
	re   *regexp.Regexp
}{
	{"utf8_double_encoded_dash_quotes", regexp.MustCompile(`â€`)},
	{"utf8_double_encoded_accent", regexp.MustCompile(`Ã[\x{0080}-\x{00FF}]`)},
	{"utf8_double_encoded_nbsp", regexp.MustCompile(`Â[\x{00A0} ]`)},
	{"utf8_double_encoded_bom", regexp.MustCompile(`ï»¿`)},
	{"utf8_double_encoded_cjk", regexp.MustCompile(`[äåæ][¸¹º»¼½¾¿€]`)},
}

// provenanceLineRe matches provenance/lineage headers in the document BODY:
// "Source design: foo.md", "Dựa trên: bar.md". Group 2 captures the named
// file. Lineage belongs in the metadata layer (frontmatter, git history) —
// never in the payload; a lineage line naming a file that does not resolve
// inside the workspace is a dangling external dependency.
var provenanceLineRe = regexp.MustCompile(
	`(?i)^\s*(source|origin|based\s+on|derived\s+from|adapted\s+from|copied\s+from|ported\s+from|reference[sd]?|nguồn|dựa\s+trên|tài\s+liệu\s+gốc|tham\s+khảo)\b[^\n:]{0,40}[:：]\s*([^\s:]+\.(?:md|txt|markdown|json|ya?ml|pdf|docx?|pptx?)\b)`)

// selfAdmittedExternalRe matches documents that announce their own dangling
// references ("lives outside this repository") — the artifact admitting it
// is not self-contained. Deliberately excludes the bare word "external":
// instructions like "do not fetch external documents" are legitimate.
var selfAdmittedExternalRe = regexp.MustCompile(
	`(?i)(lives?\s+outside|outside\s+this\s+(repo|repository|workspace)|not\s+in\s+this\s+(repo|repository|workspace)|on\s+(my|the)\s+(machine|computer|laptop)|in\s+(my|the)\s+(downloads|desktop)|tài\s+liệu\s+(ngoài|bên\s+ngoài)|nằm\s+ngoài\s+(repo|repository))`)

// absolutePathRe matches machine-specific paths leaking into deliverables:
// C:\Users\..., ~/notes/x.md, /Users/x, /home/x.
var absolutePathRe = regexp.MustCompile(
	`([A-Za-z]:\\[\w\\ .-]{3,}|~/[\w./ -]{2,}|/(Users|home)/[\w./ -]{2,})`)

// urlRe strips URLs before path matching so "https://x.com/home/page" never
// reads as a /home path leak.
var urlRe = regexp.MustCompile(`[a-z][a-z0-9+.-]*://\S+`)

// provenanceTargetResolves reports whether the file named by a lineage line
// exists inside the workspace root — the difference between a dangling
// external pointer (blocks) and a legitimate in-workspace cross-reference
// (allowed).
func provenanceTargetResolves(root, line string) bool {
	m := provenanceLineRe.FindStringSubmatch(line)
	if len(m) < 3 {
		return false
	}
	return verifyPath(root, m[2]) == nil
}

// secretPatterns is a compact high-precision secret scan; it must never be
// a full secret scanner — its job is to stop obvious leaks before model calls.
var secretPatterns = []struct {
	name string
	re   *regexp.Regexp
}{
	{"aws_access_key", regexp.MustCompile(`AKIA[0-9A-Z]{16}`)},
	{"openai_style_key", regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}\b`)},
	{"github_token", regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}\b`)},
	{"slack_token", regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}\b`)},
	{"private_key_block", regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)},
	// generic_password requires a digit or symbol in the value: prose like
	// "password: must not be logged" must not block; a secret with neither
	// digits nor symbols is missed (accepted: precision over recall for a
	// blocking gate).
	{"generic_password", regexp.MustCompile(`(?i)\b(password|passwd|pwd)\s*[:=]\s*\S*[0-9!@#$%^&*()_+=\[\]{}|\\/<>?~-]\S*`)},
	{"bearer_token", regexp.MustCompile(`(?i)\bauthorization["']?\s*[:=]\s*"?bearer\s+[A-Za-z0-9._-]{15,}`)},
	{"connection_string", regexp.MustCompile(`(?i)\b(mongodb|postgres(ql)?|mysql)://[^\s:]+:[^\s@]{6,}@`)},
}

// ambiguousWords is the advisory list (design §3.4); lowercase matching.
var ambiguousWords = []string{
	"appropriately", "reasonable", "reasonably", "as needed", "handle well",
	"properly", "user-friendly", "intuitive", "significantly", "various",
	"somehow", "if possible", "etc.", "and so on", "adequate", "sufficiently",
}

// requiredSections maps artifact kind -> keyword groups; every group must
// match at least one heading (case-insensitive, left word boundary — "how"
// must not match "Show"). Matching is substring-to-the-right so "constraint"
// still matches "Constraints".
var requiredSections = map[ArtifactKind][][]string{
	KindPrompt: {
		{"goal", "role", "objective", "purpose"},
		{"input", "context"},
		{"output", "response", "format"},
		{"constraint", "must", "never", "rule"},
		{"edge case", "boundary", "when"},
		{"stop", "completion", "done"},
	},
	KindSkill: {
		{"description", "purpose", "use when", "use this", "when not to use", "when-not-to-use"},
		{"step", "procedure", "workflow", "how"},
		{"tool", "command"},
		{"done", "success", "verify"},
	},
	KindSpec: {
		{"goal", "objective", "purpose"},
		{"term", "definition", "glossary"},
		{"behavior", "design", "architecture"},
		{"error", "failure", "invalid"},
		acceptanceCriteriaGroup,
		{"depend", "requires", "assumption"},
	},
}

// acceptanceCriteriaGroup names the spec section that must contain numbered
// criteria (design §3.5).
var acceptanceCriteriaGroup = []string{"acceptance", "criterion", "criteria", "requirement"}

// LintResult reports gate outcomes and whether any blocking gate failed.
type LintResult struct {
	Hits      []LintHit
	Blocked   bool
	Blocker   string // gate name of the first blocking failure
	LineCount int
}

// RunLint executes tier 0 in fixed order (design §3). criticality HIGH+ turns
// budget overflow into a blocking failure; everything else advisory.
// workspaceRoot enables the provenance rule to distinguish dangling lineage
// lines from legitimate in-workspace cross-references; "" fails closed.
func RunLint(artifact string, kind ArtifactKind, criticality string, workspaceRoot string, budgets map[string]int) *LintResult {
	res := &LintResult{}
	artifact = strings.ReplaceAll(artifact, "\r\n", "\n") // CRLF is noise, not content
	lines := strings.Split(artifact, "\n")
	res.LineCount = len(lines)
	fenced := fencedLines(lines)

	// 1. Secrets — blocking, stop before anything else matters.
	for i, line := range lines {
		for _, sp := range secretPatterns {
			if sp.re.MatchString(line) {
				res.Hits = append(res.Hits, LintHit{Gate: GateSecrets, Line: i + 1, Rule: sp.name, Severity: SeverityMajor,
					Detail: "possible secret; redact before review"})
				if !res.Blocked {
					res.Blocked, res.Blocker = true, GateSecrets
				}
			}
		}
	}
	if res.Blocked {
		return res
	}

	// 2. Encoding — blocking.
	for _, hit := range encodingHits(artifact) {
		res.Hits = append(res.Hits, hit)
		res.Blocked, res.Blocker = true, GateEncoding
	}
	if res.Blocked {
		return res
	}

	// 3. Mojibake — blocking, first failure aborts (design §3): valid UTF-8
	// whose content was corrupted by a double encoding pass. Lines inside
	// code fences are quoted examples, not the artifact's own voice.
	for i, line := range lines {
		if fenced[i] {
			continue
		}
		for _, mp := range mojibakePatterns {
			if mp.re.MatchString(line) {
				res.Hits = append(res.Hits, LintHit{Gate: GateMojibake, Line: i + 1, Rule: mp.name,
					Severity: SeverityMajor, Detail: "text is double-encoded; fix the source bytes, do not re-save"})
				res.Blocked, res.Blocker = true, GateMojibake
				return res
			}
		}
	}

	// 4. External refs / self-containment — blocking, first failure aborts
	// (body only; frontmatter is the metadata layer where lineage belongs).
	body := stripFrontmatter(lines)
	for i, line := range body {
		if line == "" || fenced[i] {
			continue
		}
		switch {
		case provenanceLineRe.MatchString(line):
			// A lineage line naming a file that resolves inside the
			// workspace is a legitimate cross-reference: keep scanning.
			if workspaceRoot != "" && provenanceTargetResolves(workspaceRoot, line) {
				continue
			}
			res.Hits = append(res.Hits, LintHit{Gate: GateExternalRefs, Line: i + 1, Rule: "provenance_in_body",
				Severity: SeverityMajor,
				Detail:   "lineage line naming a file that does not resolve in the workspace; inline the content or reference an in-workspace path"})
			res.Blocked, res.Blocker = true, GateExternalRefs
			return res
		case selfAdmittedExternalRe.MatchString(line):
			res.Hits = append(res.Hits, LintHit{Gate: GateExternalRefs, Line: i + 1, Rule: "self_admitted_external",
				Severity: SeverityMajor,
				Detail:   "artifact references context outside the workspace; inline the needed content or drop the pointer"})
		case absolutePathRe.MatchString(urlRe.ReplaceAllString(line, "")):
			res.Hits = append(res.Hits, LintHit{Gate: GateExternalRefs, Line: i + 1, Rule: "absolute_path_leak",
				Severity: SeverityMajor,
				Detail:   "machine-specific path in a deliverable; use workspace-relative references"})
		default:
			continue
		}
		res.Blocked, res.Blocker = true, GateExternalRefs
		return res
	}

	// 5. Required sections — blocking.
	for _, group := range requiredSections[kind] {
		if !sectionMatch(lines, group) {
			res.Hits = append(res.Hits, LintHit{Gate: GateSections, Rule: group[0], Severity: SeverityMajor,
				Detail: fmt.Sprintf("no section matching any of: %s", strings.Join(group, " / "))})
			res.Blocked, res.Blocker = true, GateSections
			return res
		}
	}
	// A spec's acceptance section must contain numbered criteria (design §3.5).
	if kind == KindSpec && sectionMatch(lines, acceptanceCriteriaGroup) && !hasNumberedCriteria(lines) {
		res.Hits = append(res.Hits, LintHit{Gate: GateSections, Rule: "acceptance_criteria_numbered", Severity: SeverityMajor,
			Detail: "acceptance section has no numbered criteria (1. / 1)"})
		res.Blocked, res.Blocker = true, GateSections
		return res
	}

	// 6. Ambiguous words — advisory (frontmatter and fences excluded).
	for i, line := range body {
		if fenced[i] {
			continue
		}
		lower := strings.ToLower(line)
		for _, w := range ambiguousWords {
			if strings.Contains(lower, w) {
				res.Hits = append(res.Hits, LintHit{Gate: GateAmbiguous, Line: i + 1, Rule: w, Severity: SeverityInfo,
					Detail: "ambiguous wording; prefer a testable constraint"})
			}
		}
	}

	// 7. Emphasis shouting — advisory (frontmatter and fences excluded;
	// metadata like `criticality: NORMAL` would otherwise read as all-caps).
	for _, line := range shoutingLines(body, fenced) {
		res.Hits = append(res.Hits, LintHit{Gate: GateShouting, Line: line, Rule: "all_caps_emphasis", Severity: SeverityInfo,
			Detail: "repeated all-caps emphasis; state the constraint instead"})
	}

	// 8. Line budget — blocking at HIGH+ criticality, advisory otherwise.
	if max, ok := budgets[string(kind)]; ok && len(lines) > max {
		sev := SeverityMinor
		if isHighCriticality(criticality) {
			sev = SeverityMajor
			res.Blocked, res.Blocker = true, GateBudget
		}
		res.Hits = append(res.Hits, LintHit{Gate: GateBudget, Rule: string(kind), Severity: sev,
			Detail: fmt.Sprintf("%d lines exceeds budget %d", len(lines), max)})
	}
	return res
}

// fencedLines marks lines inside ``` code fences (the fence markers
// themselves included): quoted examples there are not the artifact's own
// instructions. Found while dogfooding: the lint design doc quoting gate
// patterns as examples flagged itself.
func fencedLines(lines []string) []bool {
	out := make([]bool, len(lines))
	in := false
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			out[i] = true
			in = !in
			continue
		}
		out[i] = in
	}
	return out
}

// numberedItemRe matches "1." / "1)" list items.
var numberedItemRe = regexp.MustCompile(`^\d+[.)]\s`)

// hasNumberedCriteria reports whether an acceptance-criteria section lists
// at least one numbered item before the next heading.
func hasNumberedCriteria(lines []string) bool {
	inAcceptance := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			if inAcceptance {
				return false // section ended without a numbered item
			}
			if sectionMatch([]string{line}, acceptanceCriteriaGroup) {
				inAcceptance = true
			}
			continue
		}
		if inAcceptance && numberedItemRe.MatchString(trimmed) {
			return true
		}
	}
	return false
}

// encodingHits checks UTF-8 validity, BOM, replacement chars, and zero-width
// characters. NFC normalization is intentionally not checked (would require
// golang.org/x/text; documented as out of scope in the design).
func encodingHits(artifact string) []LintHit {
	var hits []LintHit
	if !utf8.ValidString(artifact) {
		hits = append(hits, LintHit{Gate: GateEncoding, Rule: "invalid_utf8", Severity: SeverityMajor})
		return hits
	}
	if strings.HasPrefix(artifact, "\uFEFF") {
		hits = append(hits, LintHit{Gate: GateEncoding, Line: 1, Rule: "utf8_bom", Severity: SeverityMajor})
	}
	for i, line := range strings.Split(artifact, "\n") {
		for _, r := range line {
			switch {
			case r == '\uFFFD':
				hits = append(hits, LintHit{Gate: GateEncoding, Line: i + 1, Rule: "replacement_char", Severity: SeverityMajor})
			case r >= '\u200B' && r <= '\u200D' || r == '\u2060':
				hits = append(hits, LintHit{Gate: GateEncoding, Line: i + 1, Rule: "zero_width_char", Severity: SeverityMajor})
			}
		}
	}
	return hits
}

// sectionMatch reports whether any heading contains any group keyword with a
// left word boundary: "term" matches "Terms" but "how" must not match "Show".
func sectionMatch(lines []string, keywords []string) bool {
	for _, line := range lines {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		lower := strings.ToLower(line)
		for _, k := range keywords {
			re, err := regexp.Compile(`\b` + regexp.QuoteMeta(strings.ToLower(k)))
			if err == nil && re.MatchString(lower) {
				return true
			}
		}
	}
	return false
}

// shoutingLines returns line numbers dominated by ALL-CAPS long words
// (≥2 words of ≥3 letters, at least half of them fully uppercase), skipping
// code-fenced lines.
func shoutingLines(lines []string, fenced []bool) []int {
	var out []int
	for i, line := range lines {
		if fenced != nil && fenced[i] {
			continue
		}
		nCaps, nWords := 0, 0
		for _, w := range strings.FieldsFunc(line, func(r rune) bool {
			return !unicode.IsLetter(r) && r != '-'
		}) {
			letters, upper := 0, 0
			for _, r := range w {
				if unicode.IsUpper(r) {
					upper++
				}
				if unicode.IsLetter(r) {
					letters++
				}
			}
			if letters >= 3 {
				nWords++
				if upper == letters {
					nCaps++
				}
			}
		}
		if nWords >= 2 && nCaps*2 >= nWords {
			out = append(out, i+1)
		}
	}
	return out
}

// stripFrontmatter drops a leading YAML frontmatter block (lines 1..n up to
// the closing ---) so metadata values never trip prose gates. Line numbers
// are preserved by replacing stripped lines with blanks.
func stripFrontmatter(lines []string) []string {
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return lines
	}
	out := make([]string, len(lines))
	copy(out, lines)
	for i := 1; i < len(out); i++ {
		if strings.TrimSpace(out[i]) == "---" {
			return out
		}
		out[i] = ""
	}
	return out // unterminated frontmatter: leave content untouched
}

func isHighCriticality(c string) bool {
	switch strings.ToUpper(strings.TrimSpace(c)) {
	case "HIGH", "CRITICAL":
		return true
	}
	return false
}
