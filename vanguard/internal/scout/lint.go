package scout

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Mechanical checks, code only (design: "Mechanical findings, not gates"):
// their hits are evidence level E3, listed in the report, and shown to seats
// as context. They never block a run — a file is always reviewable.
const (
	CheckSecrets  = "secrets"
	CheckEncoding = "encoding"
	CheckMojibake = "mojibake"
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

// secretPatterns is a compact high-precision secret scan; it must never be
// a full secret scanner — its job is to mask obvious leaks before model
// calls (transport hygiene, not a verdict).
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
	// "password: must not be logged" must not be masked; a secret with
	// neither digits nor symbols is missed (accepted: precision over recall).
	{"generic_password", regexp.MustCompile(`(?i)\b(password|passwd|pwd)\s*[:=]\s*\S*[0-9!@#$%^&*()_+=\[\]{}|\\/<>?~-]\S*`)},
	{"bearer_token", regexp.MustCompile(`(?i)\bauthorization["']?\s*[:=]\s*"?bearer\s+[A-Za-z0-9._-]{15,}`)},
	{"connection_string", regexp.MustCompile(`(?i)\b(mongodb|postgres(ql)?|mysql)://[^\s:]+:[^\s@]{6,}@`)},
}

// SanitizeSecrets masks secret-shaped text before any provider sees it.
// Returns the masked copy and one hit per occurrence so the report can name
// every redaction. Nothing is blocked: the file keeps being reviewed.
func SanitizeSecrets(artifact string) (string, []LintHit) {
	lines := strings.Split(artifact, "\n")
	var hits []LintHit
	for i := range lines {
		for _, sp := range secretPatterns {
			if sp.re.MatchString(lines[i]) {
				// Replace in place so several patterns on one line compose
				// instead of undoing each other.
				lines[i] = sp.re.ReplaceAllLiteralString(lines[i], "[REDACTED:"+sp.name+"]")
				hits = append(hits, LintHit{Gate: CheckSecrets, Line: i + 1, Rule: sp.name,
					Severity: SeverityInfo, Detail: "secret-shaped text redacted before model calls"})
			}
		}
	}
	return strings.Join(lines, "\n"), hits
}

// LintResult carries mechanical findings for the report and seat context.
type LintResult struct {
	Hits      []LintHit
	LineCount int
}

// RunLint executes the mechanical checks: encoding and mojibake. Lines
// inside code fences are quoted examples, not the artifact's own voice
// (found while dogfooding: the design doc quoting gate patterns as examples
// flagged itself).
func RunLint(artifact string) *LintResult {
	res := &LintResult{}
	artifact = strings.ReplaceAll(artifact, "\r\n", "\n") // CRLF is noise, not content
	lines := strings.Split(artifact, "\n")
	res.LineCount = len(lines)
	fenced := fencedLines(lines)

	res.Hits = append(res.Hits, encodingHits(artifact)...)

	for i, line := range lines {
		if fenced[i] {
			continue
		}
		for _, mp := range mojibakePatterns {
			if mp.re.MatchString(line) {
				res.Hits = append(res.Hits, LintHit{Gate: CheckMojibake, Line: i + 1, Rule: mp.name,
					Severity: SeverityMajor,
					Detail:   "text is double-encoded; seats may read garbage; fix the source bytes, do not re-save"})
			}
		}
	}
	return res
}

// fencedLines marks lines inside ``` code fences (the fence markers
// themselves included): quoted examples there are not the artifact's own
// instructions.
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

// encodingHits checks UTF-8 validity, BOM, replacement chars, and zero-width
// characters. NFC normalization is intentionally not checked (would require
// golang.org/x/text; documented as out of scope in the design).
func encodingHits(artifact string) []LintHit {
	var hits []LintHit
	if !utf8.ValidString(artifact) {
		hits = append(hits, LintHit{Gate: CheckEncoding, Rule: "invalid_utf8", Severity: SeverityMajor})
		return hits
	}
	if strings.HasPrefix(artifact, "\uFEFF") {
		hits = append(hits, LintHit{Gate: CheckEncoding, Line: 1, Rule: "utf8_bom", Severity: SeverityMajor})
	}
	for i, line := range strings.Split(artifact, "\n") {
		for _, r := range line {
			switch {
			case r == '\uFFFD':
				hits = append(hits, LintHit{Gate: CheckEncoding, Line: i + 1, Rule: "replacement_char", Severity: SeverityMajor})
			case r >= '\u200B' && r <= '\u200D' || r == '\u2060':
				hits = append(hits, LintHit{Gate: CheckEncoding, Line: i + 1, Rule: "zero_width_char", Severity: SeverityMajor})
			}
		}
	}
	return hits
}
