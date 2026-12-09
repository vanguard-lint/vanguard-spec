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

// The base64 body of a PEM key block is the actual key material: masking
// only the BEGIN header would still ship the private key to the provider.
// The header is assembled from parts so secret scanners do not flag the
// fixture itself.
func TestSanitizeSecretsMasksPemKeyBody(t *testing.T) {
	begin := "-----BEGIN " + "RSA PRIVATE KEY-----"
	end := "-----END " + "RSA PRIVATE KEY-----"
	artifact := strings.Join([]string{
		"before",
		begin,
		"fake-key-body-line-one",
		"fake-key-body-line-two",
		end,
		"after",
		"",
	}, "\n")
	clean, hits := SanitizeSecrets(artifact)
	for _, secret := range []string{"fake-key-body-line-one", "fake-key-body-line-two", "BEGIN RSA"} {
		if strings.Contains(clean, secret) {
			t.Fatalf("key material %q survived redaction: %q", secret, clean)
		}
	}
	if !strings.Contains(clean, "before\n") || !strings.Contains(clean, "\nafter") {
		t.Fatalf("text outside the key block must survive: %q", clean)
	}
	if len(hits) != 1 || hits[0].Rule != "private_key_block" || hits[0].Line != 2 {
		t.Fatalf("expected one private_key_block hit at line 2, got %+v", hits)
	}
}

func findMarkdownHit(t *testing.T, hits []LintHit, rule string) *LintHit {
	t.Helper()
	for i := range hits {
		if hits[i].Gate == CheckMarkdown && hits[i].Rule == rule {
			return &hits[i]
		}
	}
	return nil
}

// A fence opened and never closed is reported at the opening line.
func TestLintUnclosedFence(t *testing.T) {
	res := RunLint("intro line\n```go\nfn(){}\nnever closed\n")
	hit := findMarkdownHit(t, res.Hits, "markdown_unclosed_fence")
	if hit == nil {
		t.Fatalf("unclosed fence must be reported, got %+v", res.Hits)
	}
	if hit.Line != 2 {
		t.Fatalf("hit line = %d, want the opening fence line 2", hit.Line)
	}
}

// A closed fence and a balanced document produce no markdown hits.
func TestLintClosedFenceClean(t *testing.T) {
	res := RunLint("```go\nfn(){}\n```\nafter the fence\n")
	if hit := findMarkdownHit(t, res.Hits, "markdown_unclosed_fence"); hit != nil {
		t.Fatalf("closed fence must not be reported: %+v", res.Hits)
	}
}

// A row whose cell count differs from its header is reported at the row,
// with the header line named in the detail.
func TestLintBrokenTable(t *testing.T) {
	res := RunLint("| a | b |\n|---|---|\n| one |\n| x | y |\n")
	hit := findMarkdownHit(t, res.Hits, "markdown_broken_table")
	if hit == nil {
		t.Fatalf("broken table row must be reported, got %+v", res.Hits)
	}
	if hit.Line != 3 {
		t.Fatalf("hit line = %d, want the offending row line 3", hit.Line)
	}
	if !strings.Contains(hit.Detail, "line 1") {
		t.Fatalf("detail must name the header line: %q", hit.Detail)
	}
}

// Pipes inside inline code spans and escaped pipes are cell content, not
// separators: these rows are not broken.
func TestLintTablePipesInContentClean(t *testing.T) {
	res := RunLint("| a | b |\n|---|---|\n| `x|y` | z |\n| x\\|y | w |\n")
	if hit := findMarkdownHit(t, res.Hits, "markdown_broken_table"); hit != nil {
		t.Fatalf("content pipes must not count as separators: %+v", hit)
	}
}

// Tables inside code fences are quoted examples, not the artifact's own
// tables, and are skipped.
func TestLintTableInsideFenceSkipped(t *testing.T) {
	res := RunLint("```\n| a | b |\n|---|---|\n| one |\n```\n")
	if hit := findMarkdownHit(t, res.Hits, "markdown_broken_table"); hit != nil {
		t.Fatalf("fenced table must be skipped: %+v", hit)
	}
}

// Whole-block PEM masking must keep the file's newline count (downstream
// line numbers stay aligned), match bodies containing dashes (an encrypted
// key's DEK-Info header), and report one hit per block at its own line.
func TestMaskKeyBlocksPreservesLineNumbers(t *testing.T) {
	pem := "-----BEGIN " + "RSA PRIVATE KEY-----\n" +
		"Proc-Type: 4,ENCRYPTED\n" +
		"DEK-Info: DES-EDE3-CBC,0000AABB\n" +
		"FAKEBODY0000000000000000000000000\n" +
		"-----END " + "RSA PRIVATE KEY-----\n" +
		"after: value\n"
	out, hits := maskKeyBlocks(pem)
	if strings.Contains(out, "FAKEBODY") {
		t.Fatalf("key body must be masked: %q", out)
	}
	if n := strings.Count(out, "\n"); n != strings.Count(pem, "\n") {
		t.Fatalf("line count must survive masking: in %d out %d", strings.Count(pem, "\n"), n)
	}
	if !strings.Contains(out, "after: value") {
		t.Fatalf("trailing content must stay on its own line: %q", out)
	}
	if len(hits) != 1 || hits[0].Line != 1 {
		t.Fatalf("one hit on the block's first line expected, got %+v", hits)
	}

	// The inline escaped-\n form carries the key on one JSON line.
	inline := "{`key`: `-----BEGIN " + "RSA PRIVATE KEY-----\\nFAKEBODY2222222\\n-----END " + "RSA PRIVATE KEY-----`}"
	out2, hits2 := maskKeyBlocks(inline)
	if strings.Contains(out2, "FAKEBODY") || len(hits2) != 1 || hits2[0].Line != 1 {
		t.Fatalf("inline block must mask to one line with one hit: %q %+v", out2, hits2)
	}

	// Two identical blocks: FindAllStringIndex must report distinct lines.
	two := pem + pem
	if _, hits3 := maskKeyBlocks(two); len(hits3) != 2 || hits3[0].Line == hits3[1].Line {
		t.Fatalf("identical blocks need distinct hit lines, got %+v", hits3)
	}
}

// A BEGIN header followed by a real key body but no END (truncated JSON,
// tool output cut mid-block) must fail closed: everything from the
// surviving header is key body, not just the header line. A bare MENTION
// of the header form in prose loses only its own line — masking to the end
// of a spec that talks about PEM would silently truncate the review.
// Newline counts survive so line numbers stay aligned.
func TestMaskKeyBlocksUnterminated(t *testing.T) {
	begin := "-----BEGIN " + "RSA PRIVATE KEY-----"
	truncated := "prefix\n" + begin + "\n" + strings.Repeat("MIIEpAIBAAKCAQEA7v4x", 5) + "\nline3\nline4\n"
	out, hits := maskKeyBlocks(truncated)
	if !strings.Contains(out, "[REDACTED:private_key_block]") {
		t.Fatalf("unterminated block must be masked, got %q", out)
	}
	if strings.Contains(out, "MIIEpAIBAAKCAQEA7v4x") {
		t.Fatalf("body after a lone BEGIN must not survive, got %q", out)
	}
	if strings.Contains(out, "line3") || strings.Contains(out, "line4") {
		t.Fatalf("masking must extend to end of text, got %q", out)
	}
	if strings.Contains(out, "prefix") == false {
		t.Fatal("text before the block must survive")
	}
	if strings.Count(out, "\n") != strings.Count(truncated, "\n") {
		t.Fatalf("newline count must be preserved, got %q", out)
	}
	if len(hits) != 1 {
		t.Fatalf("one hit for the unterminated block, got %+v", hits)
	}

	// A prose mention without a key body: only the header line is gone.
	mention := "To store the key, write a " + begin + " header first.\nThen the body follows this sentence.\n"
	mout, mhits := maskKeyBlocks(mention)
	if !strings.Contains(mout, "Then the body follows this sentence.") {
		t.Fatalf("prose after a bare header mention must survive, got %q", mout)
	}
	if !strings.Contains(mout, "[REDACTED:private_key_header]") {
		t.Fatalf("the header mention itself must be masked, got %q", mout)
	}
	if len(mhits) != 1 {
		t.Fatalf("one hit for the masked mention, got %+v", mhits)
	}
}

// The inline JSON form escapes newlines as literal backslash-n: two plain
// characters, not whitespace. A body of 40+ base64 chars right behind the
// escaped newline is still an unterminated key block and must mask to the
// end of the text — this exact case is the regression a header-only mask
// shipped once.
func TestMaskKeyBlocksInlineTruncated(t *testing.T) {
	body := strings.Repeat("MIIEpAIBAAKCAQEA7v4xT9", 4)
	inline := `{"private_key": "` + "-----BEGIN " + "RSA PRIVATE KEY-----\\n" + body + `"}`
	out, hits := maskKeyBlocks(inline)
	if strings.Contains(out, body) {
		t.Fatalf("escaped-newline key body must be masked, got %q", out)
	}
	if !strings.Contains(out, "[REDACTED:private_key_block]") {
		t.Fatalf("unterminated inline block must be masked, got %q", out)
	}
	if len(hits) != 1 {
		t.Fatalf("one hit for the unterminated block, got %+v", hits)
	}
}

// An encrypted key carries "Proc-Type:" / "DEK-Info:" lines between the
// header and the body: the body-after-header window must span them.
func TestMaskKeyBlocksEncryptedHeader(t *testing.T) {
	begin := "-----BEGIN " + "RSA PRIVATE KEY-----"
	body := strings.Repeat("AbCdEf123456GhIjKlMnOp", 4)
	text := begin + "\nProc-Type: 4,ENCRYPTED\nDEK-Info: AES-256-CBC,0123456789ABCDEF\n" + body + "\n"
	out, hits := maskKeyBlocks(text)
	if strings.Contains(out, body) {
		t.Fatalf("body behind DEK-Info must be masked, got %q", out)
	}
	if len(hits) != 1 {
		t.Fatalf("one hit for the unterminated encrypted block, got %+v", hits)
	}
}

// PGP private key blocks ("PRIVATE KEY BLOCK") are key material too —
// complete and unterminated alike. Header literals are concatenated so the
// gitleaks private-key rule does not flag the test fixture itself.
func TestMaskKeyBlocksPgp(t *testing.T) {
	pgpBegin := "-----BEGIN " + "PGP PRIVATE KEY " + "BLOCK" + "-----"
	pgpEnd := "-----END " + "PGP PRIVATE KEY " + "BLOCK" + "-----"
	body := strings.Repeat("xCqL1ZaB2WcD3VeF4RgT", 4)
	complete := pgpBegin + "\n" + body + "\n" + pgpEnd + "\nafter\n"
	out, hits := maskKeyBlocks(complete)
	if strings.Contains(out, body) {
		t.Fatalf("complete PGP block body must be masked, got %q", out)
	}
	if !strings.Contains(out, "after") {
		t.Fatal("text after a complete PGP block must survive")
	}
	if len(hits) != 1 {
		t.Fatalf("one hit for the PGP block, got %+v", hits)
	}

	unterminated := pgpBegin + "\n" + body + "\n"
	out2, hits2 := maskKeyBlocks(unterminated)
	if strings.Contains(out2, body) {
		t.Fatalf("unterminated PGP block body must be masked, got %q", out2)
	}
	if len(hits2) != 1 {
		t.Fatalf("one hit for the unterminated PGP block, got %+v", hits2)
	}
}
