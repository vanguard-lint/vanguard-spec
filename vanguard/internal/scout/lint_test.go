package scout

import (
	"strings"
	"testing"
)

const lintSample = `# Goal
Translate user requests into shell commands.

# Input
A natural language request.

# Output format
One command per line.

# Hard constraints
Never delete files. Stop after printing the commands.

# Edge cases
Empty input prints nothing.

# Stop condition
Stop after printing the commands.
`

func TestLintMojibakeFinding(t *testing.T) {
	// A double-encoded em dash: "—" read as Windows-1252 then saved as UTF-8.
	corrupted := strings.Replace(lintSample, "Translate user requests", "vanguard scout â€” council", 1)
	res := RunLint(corrupted)
	found := false
	for _, h := range res.Hits {
		if h.Gate == CheckMojibake && h.Rule == "utf8_double_encoded_dash_quotes" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected utf8_double_encoded rule hit, got %+v", res.Hits)
	}
}

func TestLintMojibakeSkipsFences(t *testing.T) {
	// Quoted examples inside code fences are not the artifact's own voice.
	fenced := lintSample + "\n```\nexample: â€” dash\n```\n"
	res := RunLint(fenced)
	for _, h := range res.Hits {
		if h.Gate == CheckMojibake {
			t.Fatalf("fenced mojibake must be skipped, got %+v", res.Hits)
		}
	}
}

func TestLintCleanArtifact(t *testing.T) {
	res := RunLint(lintSample)
	if len(res.Hits) != 0 {
		t.Fatalf("clean artifact produced hits: %+v", res.Hits)
	}
	if res.LineCount != strings.Count(lintSample, "\n")+1 {
		t.Fatalf("line count = %d", res.LineCount)
	}
}

func TestLintEncodingFindings(t *testing.T) {
	bad := "ok \x00\x81 invalid" + "\n" + lintSample
	res := RunLint(bad)
	found := false
	for _, h := range res.Hits {
		if h.Gate == CheckEncoding && h.Rule == "invalid_utf8" {
			found = true
		}
	}
	if !found {
		t.Fatalf("invalid UTF-8 must produce a finding, got %+v", res.Hits)
	}
	bom := "\uFEFF" + lintSample
	res = RunLint(bom)
	found = false
	for _, h := range res.Hits {
		if h.Gate == CheckEncoding && h.Rule == "utf8_bom" {
			found = true
		}
	}
	if !found {
		t.Fatalf("BOM must produce a finding, got %+v", res.Hits)
	}
}

func TestSanitizeSecretsMasksAndReports(t *testing.T) {
	artifact := lintSample + "\napi_key = sk-abcdefghijklmnopqrstuvwx\n"
	clean, hits := SanitizeSecrets(artifact)
	if !strings.Contains(clean, "[REDACTED:openai_style_key]") {
		t.Fatalf("secret not masked: %q", clean)
	}
	if strings.Contains(clean, "sk-abcdefghijklmnopqrstuvwx") {
		t.Fatal("raw secret still present after redaction")
	}
	if len(hits) != 1 || hits[0].Gate != CheckSecrets || hits[0].Rule != "openai_style_key" {
		t.Fatalf("expected one openai_style_key hit, got %+v", hits)
	}
	if hits[0].Line != strings.Count(lintSample, "\n")+2 {
		t.Fatalf("hit line = %d", hits[0].Line)
	}
	// The masked copy passes the mechanical checks with no secret finding.
	res := RunLint(clean)
	for _, h := range res.Hits {
		if h.Gate == CheckSecrets {
			t.Fatalf("masked text must not re-flag secrets: %+v", res.Hits)
		}
	}
}

func TestSanitizeSecretsComposesOnOneLine(t *testing.T) {
	// Two patterns matching one line must both be masked (in-place
	// replacement, not per-pattern copies of the original line).
	line := "password: hunter2 mysql://user:s3cretpw@host/db"
	clean, hits := SanitizeSecrets(line)
	if strings.Contains(clean, "hunter2") || strings.Contains(clean, "s3cretpw") {
		t.Fatalf("secrets survived redaction: %q", clean)
	}
	if len(hits) != 2 {
		t.Fatalf("expected 2 hits, got %+v", hits)
	}
}
