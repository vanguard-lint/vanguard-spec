package scout

import (
	"strings"
	"testing"
)

const lintSample = `---
kind: prompt
criticality: NORMAL
---
# Goal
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

func TestLintMojibakeBlocks(t *testing.T) {
	// A double-encoded em dash: "—" read as Windows-1252 then saved as UTF-8.
	corrupted := strings.Replace(lintSample, "Translate user requests", "vanguard scout â€” council", 1)
	res := RunLint(corrupted, KindPrompt, "NORMAL", "", nil)
	if !res.Blocked || res.Blocker != GateMojibake {
		t.Fatalf("mojibake must block, got blocked=%v blocker=%s hits=%+v", res.Blocked, res.Blocker, res.Hits)
	}
	found := false
	for _, h := range res.Hits {
		if h.Gate == GateMojibake && h.Rule == "utf8_double_encoded_dash_quotes" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected utf8_double_encoded rule hit, got %+v", res.Hits)
	}
}

func TestLintExternalRefsBlock(t *testing.T) {
	cases := []struct {
		name string
		line string
		rule string
	}{
		{"provenance", "Source design: Prompt-council-design-v1.1.md (Vietnamese).", "provenance_in_body"},
		{"provenance_vn", "Nguồn: tai-lieu-goc.md nằm ở máy.", "provenance_in_body"},
		{"self_admitted", "The reference lives outside this repository.", "self_admitted_external"},
		{"self_admitted_vn", "Tài liệu gốc nằm ngoài repository.", "self_admitted_external"},
		{"absolute_path", "See the notes at C:\\Users\\admin\\notes\\plan.md.", "absolute_path_leak"},
		{"home_path", "Read ~/docs/design/draft.md first.", "absolute_path_leak"},
	}
	for _, tc := range cases {
		artifact := lintSample + "\n" + tc.line + "\n"
		res := RunLint(artifact, KindPrompt, "NORMAL", "", nil)
		if !res.Blocked || res.Blocker != GateExternalRefs {
			t.Fatalf("%s: must block at %s gate, got blocker=%s", tc.name, GateExternalRefs, res.Blocker)
		}
		found := false
		for _, h := range res.Hits {
			if h.Gate == GateExternalRefs && h.Rule == tc.rule {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s: expected rule %s, hits=%+v", tc.name, tc.rule, res.Hits)
		}
	}
}

func TestLintExternalRefsFrontmatterAllowed(t *testing.T) {
	// Lineage in frontmatter is the metadata layer — allowed.
	artifact := "---\nkind: spec\nsource: external-notes.md\n---\n" + strings.TrimPrefix(lintSample, "---\nkind: prompt\ncriticality: NORMAL\n---\n")
	res := RunLint(artifact, KindSpec, "NORMAL", "", nil)
	if res.Blocker == GateExternalRefs {
		t.Fatalf("frontmatter provenance must not trip the gate: %+v", res.Hits)
	}
}

func TestLintCleanArtifact(t *testing.T) {
	res := RunLint(lintSample, KindPrompt, "NORMAL", "", nil)
	if res.Blocked {
		t.Fatalf("clean artifact blocked by %s: %+v", res.Blocker, res.Hits)
	}
	for _, h := range res.Hits {
		if h.Severity == SeverityMajor {
			t.Fatalf("clean artifact produced MAJOR hit: %+v", h)
		}
	}
}

func TestLintSecretsBlock(t *testing.T) {
	artifact := lintSample + "\napi_key = sk-abcdefghijklmnopqrstuvwx\n"
	res := RunLint(artifact, KindPrompt, "NORMAL", "", nil)
	if !res.Blocked || res.Blocker != GateSecrets {
		t.Fatalf("secret must block at %s gate, got blocked=%v blocker=%s", GateSecrets, res.Blocked, res.Blocker)
	}
	if len(res.Hits) == 0 || res.Hits[0].Gate != GateSecrets {
		t.Fatalf("expected secret hits, got %+v", res.Hits)
	}
}

func TestLintEncodingBlock(t *testing.T) {
	bad := "ok \x00\x81 invalid" + "\n" + lintSample
	res := RunLint(bad, KindPrompt, "NORMAL", "", nil)
	if !res.Blocked || res.Blocker != GateEncoding {
		t.Fatalf("invalid UTF-8 must block at encoding gate, got %+v", res.Hits)
	}
	bom := "\uFEFF" + lintSample
	res = RunLint(bom, KindPrompt, "NORMAL", "", nil)
	if !res.Blocked || res.Blocker != GateEncoding {
		t.Fatalf("BOM must block at encoding gate, got %+v", res.Hits)
	}
}

func TestLintRequiredSections(t *testing.T) {
	trimmed := lintSample[:strings.Index(lintSample, "# Output format")] + "\nDone.\n"
	res := RunLint(trimmed, KindPrompt, "NORMAL", "", nil)
	if !res.Blocked || res.Blocker != GateSections {
		t.Fatalf("missing sections must block, got blocked=%v blocker=%s", res.Blocked, res.Blocker)
	}
}

func TestLintBudget(t *testing.T) {
	long := lintSample + strings.Repeat("filler line\n", 50)
	// NORMAL: advisory only.
	res := RunLint(long, KindPrompt, "NORMAL", "", map[string]int{"prompt": 10})
	budgetHit := false
	for _, h := range res.Hits {
		if h.Gate == GateBudget {
			budgetHit = true
			if h.Severity == SeverityMajor {
				t.Fatal("budget at NORMAL criticality must not be MAJOR")
			}
		}
	}
	if !budgetHit {
		t.Fatal("over-budget must produce a hit")
	}
	if res.Blocked {
		t.Fatal("budget at NORMAL must not block")
	}
	// HIGH: blocking.
	res = RunLint(long, KindPrompt, "HIGH", "", map[string]int{"prompt": 10})
	if !res.Blocked || res.Blocker != GateBudget {
		t.Fatalf("over-budget at HIGH must block, got %+v", res.Hits)
	}
}

func TestLintAmbiguousAdvisory(t *testing.T) {
	artifact := strings.Replace(lintSample, "Never delete files.", "Handle inputs appropriately.", 1)
	res := RunLint(artifact, KindPrompt, "NORMAL", "", nil)
	found := false
	for _, h := range res.Hits {
		if h.Gate == GateAmbiguous {
			found = true
			if h.Severity != SeverityInfo {
				t.Fatalf("ambiguous words must be INFO, got %s", h.Severity)
			}
		}
	}
	if !found {
		t.Fatal("expected an ambiguous-word hit")
	}
}

func TestLintShouting(t *testing.T) {
	shout := strings.Replace(lintSample, "Never delete files.", "NEVER DELETE FILES. NEVER MODIFY PERMISSIONS.", 1)
	res := RunLint(shout, KindPrompt, "NORMAL", "", nil)
	found := false
	for _, h := range res.Hits {
		if h.Gate == GateShouting {
			found = true
		}
	}
	if !found {
		t.Fatal("expected shouting hit")
	}
}
