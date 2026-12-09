package scout

import (
	"fmt"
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
	CheckMarkdown = "markdown"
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

// keyBlockRe matches PEM key blocks including the escaped-\n inline form
// ("private_key": "-----BEGIN ... \nMIIE..."): the base64 body between
// BEGIN and END is the actual key material — masking only the header would
// still ship the key to the provider. [\s\S] spans the body so headers with
// dashes (an encrypted key's "DEK-Info: ...") cannot break the match.
var keyBlockRe = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`)

// openKeyBodyRe catches a BEGIN header with a real key body behind it and
// no END — truncated JSON or tool output cut mid-block. Everything from the
// surviving header to the end of the text is treated as key body and masked
// (fail closed); the 40-char base64 run distinguishes an actual key body
// from prose that merely mentions the header form. It only ever fires after
// keyBlockRe, so a complete block never leaves a BEGIN behind.
var openKeyBodyRe = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----\s*[A-Za-z0-9+/=]{40,}[\s\S]*`)

// loneKeyHeaderRe masks a surviving header MENTION (no key body after it):
// only the header line itself is redacted, so a security spec that talks
// about the PEM format keeps its content.
var loneKeyHeaderRe = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)

// maskKeyBlocks replaces every key block (raw multiline or inline) with a
// redaction marker and reports one hit per block. The replacement keeps the
// block's newlines so downstream line numbers (findings, lint hits, fix
// proposals) stay aligned with the file the user sees; FindAllStringIndex
// locates each block, because two identical blocks would both index-match
// the first occurrence.
func maskKeyBlocks(s string) (string, []LintHit) {
	var hits []LintHit
	for _, loc := range keyBlockRe.FindAllStringIndex(s, -1) {
		line := 1 + strings.Count(s[:loc[0]], "\n")
		hits = append(hits, LintHit{Gate: CheckSecrets, Line: line, Rule: "private_key_block",
			Severity: SeverityInfo, Detail: "secret-shaped text redacted before model calls"})
	}
	out := keyBlockRe.ReplaceAllStringFunc(s, func(m string) string {
		return "[REDACTED:private_key_block]" + strings.Repeat("\n", strings.Count(m, "\n"))
	})
	// A BEGIN that survived has no END behind it. With a key body after
	// the header, fail closed — everything from the header is key body.
	// A bare mention in prose loses only its own line: masking to the end
	// of a spec that merely talks about the PEM format would silently
	// truncate the review.
	if loc := openKeyBodyRe.FindStringIndex(out); loc != nil {
		hits = append(hits, LintHit{Gate: CheckSecrets, Line: 1 + strings.Count(out[:loc[0]], "\n"),
			Rule: "private_key_block", Severity: SeverityInfo,
			Detail: "unterminated key block redacted before model calls"})
		out = openKeyBodyRe.ReplaceAllStringFunc(out, func(m string) string {
			return "[REDACTED:private_key_block]" + strings.Repeat("\n", strings.Count(m, "\n"))
		})
	}
	for _, loc := range loneKeyHeaderRe.FindAllStringIndex(out, -1) {
		hits = append(hits, LintHit{Gate: CheckSecrets, Line: 1 + strings.Count(out[:loc[0]], "\n"),
			Rule: "private_key_header", Severity: SeverityInfo,
			Detail: "key header mention redacted before model calls"})
	}
	out = loneKeyHeaderRe.ReplaceAllStringFunc(out, func(m string) string {
		return "[REDACTED:private_key_header]"
	})
	return out, hits
}

// SanitizeSecrets masks secret-shaped text before any provider sees it.
// Returns the masked copy and one hit per occurrence so the report can name
// every redaction. Nothing is blocked: the file keeps being reviewed.
// base64BodyRe recognizes a key-body line: a run of base64 characters long
// enough that prose never produces it by accident.
var base64BodyRe = regexp.MustCompile(`^[A-Za-z0-9+/=]{40,}`)

func SanitizeSecrets(artifact string) (string, []LintHit) {
	var hits []LintHit
	// Whole-block masking first, on the raw text: blocks may be raw
	// multiline OR inline with escaped \n inside one JSON line, which the
	// line-based loop below cannot see.
	artifact, blockHits := maskKeyBlocks(artifact)
	hits = append(hits, blockHits...)
	lines := strings.Split(artifact, "\n")
	// Mask whole PEM key blocks: the base64 body between BEGIN and END is
	// the actual key material - masking only the header line would still
	// ship the private key to the provider. A header followed by a real
	// key body but no END masks the rest of the artifact (fail closed
	// over leaking); a bare mention of the header form in prose loses
	// only its own line, or a security spec talking about PEM would be
	// silently truncated.
	inKey := false
	for i := range lines {
		trimmed := strings.TrimSpace(lines[i])
		if strings.HasPrefix(trimmed, "-----BEGIN") && strings.Contains(trimmed, "PRIVATE KEY-----") {
			inKey = false
			for j := i + 1; j < len(lines); j++ {
				next := strings.TrimSpace(lines[j])
				if next == "" {
					continue
				}
				inKey = base64BodyRe.MatchString(next)
				break
			}
			lines[i] = "[REDACTED:private_key_block]"
			hits = append(hits, LintHit{Gate: CheckSecrets, Line: i + 1, Rule: "private_key_block",
				Severity: SeverityInfo, Detail: "secret-shaped text redacted before model calls"})
			continue
		}
		if inKey {
			lines[i] = "[REDACTED:private_key_block]"
			if strings.HasPrefix(trimmed, "-----END") {
				inKey = false
			}
		}
	}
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

// RunLint executes the mechanical checks: encoding, mojibake, and markdown
// structure. Lines inside code fences are quoted examples, not the
// artifact's own voice (found while dogfooding: the design doc quoting gate
// patterns as examples flagged itself).
func RunLint(artifact string) *LintResult {
	res := &LintResult{}
	artifact = strings.ReplaceAll(artifact, "\r\n", "\n") // CRLF is noise, not content
	lines := strings.Split(artifact, "\n")
	res.LineCount = len(lines)
	fenced := fencedLines(lines)

	res.Hits = append(res.Hits, encodingHits(artifact)...)
	res.Hits = append(res.Hits, markdownHits(lines, fenced)...)

	for i, line := range lines {
		if fenced[i] {
			continue
		}
		for _, mp := range mojibakePatterns {
			if mp.re.MatchString(line) {
				res.Hits = append(res.Hits, LintHit{Gate: CheckMojibake, Line: i + 1, Rule: mp.name,
					Severity: SeverityInfo,
					Detail:   "text is double-encoded; seats may read garbage; fix the source bytes, do not re-save"})
			}
		}
	}
	return res
}

// unclosedFence returns the 0-based line of the last ``` fence that is
// opened and never closed, or -1. It uses the same fence rule as
// fencedLines, so the fence skip and this check cannot disagree.
func unclosedFence(lines []string) int {
	open := -1
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			if open >= 0 {
				open = -1
			} else {
				open = i
			}
		}
	}
	return open
}

// stripInlineCode removes `...` spans so pipes inside inline code (e.g.
// `a|b`) do not count as cell separators. Runs byte-wise: backtick and pipe
// are ASCII and cannot appear inside multi-byte UTF-8 sequences.
func stripInlineCode(s string) string {
	var b strings.Builder
	inCode := false
	for i := 0; i < len(s); i++ {
		if s[i] == '`' {
			inCode = !inCode
			continue
		}
		if !inCode {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// tableCells counts GFM cells in a table row: one optional leading and
// trailing pipe, escaped `\|` and pipes inside inline code spans are cell
// content, not separators.
func tableCells(line string) int {
	s := stripInlineCode(strings.TrimSpace(line))
	s = strings.ReplaceAll(s, `\|`, ",")
	s = strings.TrimPrefix(s, "|")
	s = strings.TrimSuffix(s, "|")
	if s == "" {
		return 0
	}
	return len(strings.Split(s, "|"))
}

// isTableDelimiter reports whether a line is a GFM table delimiter row:
// every cell is only dashes and optional alignment colons.
func isTableDelimiter(line string) bool {
	s := stripInlineCode(strings.TrimSpace(line))
	s = strings.ReplaceAll(s, `\|`, "-")
	if s == "" || !strings.Contains(s, "-") {
		return false
	}
	s = strings.TrimPrefix(s, "|")
	s = strings.TrimSuffix(s, "|")
	for _, cell := range strings.Split(s, "|") {
		c := strings.TrimSpace(cell)
		if c == "" {
			return false
		}
		for _, r := range c {
			if r != '-' && r != ':' {
				return false
			}
		}
	}
	return true
}

// markdownHits are the structural markdown checks: an unclosed fence
// (everything after it renders as code) and table rows whose cell count
// differs from their header (the table renders mangled).
func markdownHits(lines []string, fenced []bool) []LintHit {
	var hits []LintHit
	if open := unclosedFence(lines); open >= 0 {
		hits = append(hits, LintHit{Gate: CheckMarkdown, Line: open + 1, Rule: "markdown_unclosed_fence",
			Severity: SeverityInfo,
			Detail:   "code fence opened here is never closed; everything after it renders as code"})
	}
	for i := 0; i < len(lines)-1; i++ {
		if fenced[i] || fenced[i+1] {
			continue
		}
		if !strings.Contains(lines[i], "|") || !isTableDelimiter(lines[i+1]) {
			continue
		}
		header, want := i+1, tableCells(lines[i])
		for j := i + 2; j < len(lines); j++ {
			if fenced[j] || strings.TrimSpace(lines[j]) == "" || !strings.Contains(lines[j], "|") {
				break
			}
			if got := tableCells(lines[j]); got != want {
				hits = append(hits, LintHit{Gate: CheckMarkdown, Line: j + 1, Rule: "markdown_broken_table",
					Severity: SeverityInfo,
					Detail:   fmt.Sprintf("table row has %d cells, header (line %d) has %d; the table renders mangled", got, header, want)})
			}
		}
	}
	return hits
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
		hits = append(hits, LintHit{Gate: CheckEncoding, Rule: "invalid_utf8", Severity: SeverityInfo})
		return hits
	}
	if strings.HasPrefix(artifact, "\uFEFF") {
		hits = append(hits, LintHit{Gate: CheckEncoding, Line: 1, Rule: "utf8_bom", Severity: SeverityInfo})
	}
	for i, line := range strings.Split(artifact, "\n") {
		for _, r := range line {
			switch {
			case r == '\uFFFD':
				hits = append(hits, LintHit{Gate: CheckEncoding, Line: i + 1, Rule: "replacement_char", Severity: SeverityInfo})
			case r >= '\u200B' && r <= '\u200D' || r == '\u2060':
				hits = append(hits, LintHit{Gate: CheckEncoding, Line: i + 1, Rule: "zero_width_char", Severity: SeverityInfo})
			}
		}
	}
	return hits
}
