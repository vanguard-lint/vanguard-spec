package scout

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// RenderText renders the human-readable report. Field vocabulary stays
// English; prose lines honor the configured language for rationale text
// inside clusters (which originates from the seats themselves).
func RenderText(rep *RunReport, proposals []FixProposal) string {
	var b strings.Builder
	fmt.Fprintf(&b, "scout: %s\n", fileBase(rep.Artifact))

	// The comprehension paraphrase leads the report: the author reads how a
	// fresh reader understood the document before anything else — a wrong
	// reading here is a finding no per-sentence check can produce.
	if len(rep.Paraphrases) > 0 {
		b.WriteString("\n== How a fresh reader reads this document ==\n")
		for _, p := range rep.Paraphrases {
			fmt.Fprintf(&b, "  %s\n", strings.ReplaceAll(p, "\n", "\n  "))
		}
	}

	if len(rep.Lint) > 0 {
		b.WriteString("\n== Mechanical checks ==\n")
		for _, h := range rep.Lint {
			fmt.Fprintf(&b, "  [%s] %s", strings.ToUpper(string(h.Severity)), h.Gate)
			if h.Line > 0 {
				fmt.Fprintf(&b, " line %d", h.Line)
			}
			fmt.Fprintf(&b, " rule=%s: %s\n", h.Rule, h.Detail)
		}
	}
	fmt.Fprintf(&b, "\nseats responded: %d/%d", rep.SeatsResponded, rep.SeatsTotal)
	if rep.Degraded {
		b.WriteString("  [DEGRADED: some seats were silenced by provider failures - see errors]")
	}
	b.WriteString("\n")
	if len(rep.Staffing) > 0 {
		parts := make([]string, 0, len(rep.Staffing))
		for _, st := range rep.Staffing {
			parts = append(parts, fmt.Sprintf("%s x%d", st.Seat, st.Instances))
		}
		fmt.Fprintf(&b, "staffing: %s\n", strings.Join(parts, ", "))
	}
	if len(rep.Rules) > 0 {
		names := make([]string, 0, len(rep.Rules))
		for name := range rep.Rules {
			names = append(names, name)
		}
		sort.Strings(names)
		fmt.Fprintf(&b, "rules from files: %s (%s)\n", strings.Join(names, ", "), ScoutRulesDir+"/")
	}
	if len(rep.Clusters) > 0 {
		b.WriteString("\n== Clusters ==\n")
		for _, c := range rep.Clusters {
			fmt.Fprintf(&b, "  %s [%s] %s lines %d-%d evidence=%s seats=%s verdict=%s\n",
				c.ID, c.Severity, c.Kind, c.Span.FromLine, c.Span.ToLine, c.Evidence,
				strings.Join(c.Seats, ","), c.Verdict)
			fmt.Fprintf(&b, "      rule: %s\n", c.ClosingRule)
			if c.Quote != "" {
				fmt.Fprintf(&b, "      quote: %q\n", c.Quote)
			}
			if c.Rationale != "" {
				fmt.Fprintf(&b, "      claim: %s\n", c.Rationale)
			}
		}
	} else if len(rep.Errors) == 0 {
		b.WriteString("\nNo findings.\n")
	}
	if len(proposals) > 0 {
		b.WriteString("\n== Fix proposals (previews, nothing applied) ==\n")
		for i, p := range proposals {
			seat := ""
			if p.Seat != "" {
				seat = " seat=" + p.Seat
			}
			fmt.Fprintf(&b, "  #%d lines %d-%d%s: %s\n", i+1, p.Span.FromLine, p.Span.ToLine, seat, p.Rationale)
		}
	}
	if len(rep.Errors) > 0 {
		b.WriteString("\n== Warnings ==\n")
		for _, e := range rep.Errors {
			fmt.Fprintf(&b, "  - %s\n", e)
		}
	}
	fmt.Fprintf(&b, "\nmodel calls=%d input_tokens=%d output_tokens=%d cache_read=%d\n",
		rep.Usage.Calls, rep.Usage.InputTokens, rep.Usage.OutputTokens, rep.Usage.CacheReadTokens)
	for _, tag := range sortedUsageTags(rep.UsageByTag) {
		e := rep.UsageByTag[tag]
		fmt.Fprintf(&b, "  %-14s calls=%d in=%d out=%d cache_read=%d\n", tag, e.Calls, e.InputTokens, e.OutputTokens, e.CacheReadTokens)
	}
	if rep.ExecutionFailed {
		b.WriteString("execution FAILED: findings above are mechanical-only; exit 4\n")
	}
	fmt.Fprintf(&b, "open MAJOR clusters: %d\n", rep.OpenMajor)
	return b.String()
}

// sortedUsageTags returns usage tags in deterministic order.
func sortedUsageTags(m map[string]UsageEntry) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// RenderJSON renders the machine-readable report.
func RenderJSON(rep *RunReport, proposals []FixProposal) (string, error) {
	payload := struct {
		RunReport
		Proposals []FixProposal `json:"proposals"`
	}{RunReport: *rep, Proposals: proposals}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", fmt.Errorf("marshal report: %w", err)
	}
	return string(data), nil
}

// ExitCode maps the report to the design contract:
// 0 = clean, 3 = open MAJOR clusters, 4 = execution failure (no seat
// responded) — a council that could not run is never reported as "clean".
func ExitCode(rep *RunReport) int {
	if rep.ExecutionFailed {
		return 4
	}
	if rep.OpenMajor > 0 {
		return 3
	}
	return 0
}

func fileBase(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}
