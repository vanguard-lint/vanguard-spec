package scout

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// ReviewOptions configures one scout review run.
type ReviewOptions struct {
	ArtifactPath        string
	KindOverride        string // "" → frontmatter → error
	CriticalityOverride string // "" → frontmatter → NORMAL
	TierOverride        *int   // nil → auto by criticality table; else 0|1|2
	StoreDir            string // .vanguard directory
}

// Review runs the full pipeline: tier 0 gates, reference check, probe,
// seats, chairman clustering, verdicts (design §2–§6).
func Review(ctx context.Context, cfg *Config, opts ReviewOptions) (*RunReport, *Proposals, error) {
	cfg.defaults()
	if err := cfg.Validate(); err != nil {
		return nil, nil, fmt.Errorf("scout config invalid: %w", err)
	}

	artifact, err := os.ReadFile(opts.ArtifactPath)
	if err != nil {
		return nil, nil, fmt.Errorf("read artifact: %w", err)
	}
	// CRLF is a Windows artifact, not document content: normalize once so
	// line numbers, quotes, and fingerprints agree across every stage.
	text := strings.ReplaceAll(string(artifact), "\r\n", "\n")
	lineCount := strings.Count(text, "\n") + 1

	kind, err := resolveKind(text, opts.KindOverride)
	if err != nil {
		return nil, nil, err
	}
	criticality, err := resolveCriticality(text, opts.CriticalityOverride)
	if err != nil {
		return nil, nil, err
	}

	tier := tierForCriticality(criticality)
	if opts.TierOverride != nil {
		tier = *opts.TierOverride
	}
	if tier < 0 || tier > 2 {
		return nil, nil, fmt.Errorf("tier override must be 0, 1, or 2")
	}

	rep := &RunReport{
		Artifact:    opts.ArtifactPath,
		Kind:        kind,
		Criticality: criticality,
		Tier:        tier,
	}
	errs := []string{}
	usage := UsageTotals{}
	proposals := &Proposals{}
	root := workspaceRoot(cfg, opts.StoreDir)

	// Tier 0 — mechanical gates, fixed order (design §3). Invalid UTF-8 is
	// caught here with the gate named (exit 3), not as an execution error.
	lint := RunLint(text, kind, criticality, root, cfg.BudgetLines)
	rep.Lint = lint.Hits
	if lint.Blocked {
		rep.Errors = append(rep.Errors, "tier 0 gate failed: "+lint.Blocker)
		rep.OpenMajor = 1
		return rep, proposals, nil
	}

	// Reference check (design §4) — always on for tiers ≥ 1.
	var refs *RefReport
	mech := []Finding{}
	if tier >= 1 {
		refs = ReferenceCheck(text, root, filepath.Dir(opts.ArtifactPath), scoutToolNames())
		rep.Refs = refs
		for _, r := range refs.Unresolved {
			if r.Type == "path" {
				mech = append(mech, Finding{
					Seat: "refs",
					Kind: KindPhantomRef, Severity: SeverityMajor, Evidence: EvidenceMechanical,
					Span: LineSpan{FromLine: r.Line, ToLine: r.Line}, Quote: r.Value,
					Rationale: "reference does not resolve: " + r.Reason,
				})
			}
		}
	}

	// Probe (design §5) — only for executable kinds. A spec describes
	// behavior; asking models to "plan" against it measures their
	// inventiveness, not the artifact's ambiguity.
	caller := newModelCaller(cfg, nil, &usage, &errs)
	var probe *ProbeReport
	if tier >= 1 {
		if kind == KindPrompt || kind == KindSkill {
			if len(cfg.ProbeModels) == 0 {
				// Provider configured without probe_models: fall back to the
				// primary model instead of failing (mirrors seat defaults).
				ref, err := cfg.PrimaryRef()
				if err != nil {
					return rep, proposals, fmt.Errorf("probe models: %w", err)
				}
				cfg.ProbeModels = []ModelRef{ref}
			}
			inputs, golden, gerr := LoadGoldenInputs(opts.ArtifactPath)
			if gerr != nil {
				return rep, proposals, fmt.Errorf("golden inputs: %w", gerr)
			}
			preport, _, perr := RunProbe(ctx, caller, text, inputs, !golden, cfg.ProbeRuns)
			if perr != nil {
				return rep, proposals, fmt.Errorf("probe: %w", perr)
			}
			probe = preport
			rep.Probe = preport
			// Every run failed: divergence 0 is "unknown", never "clean".
			if preport.Runs > 0 && preport.UnparsedPlans >= preport.Runs {
				rep.ExecutionFailed = true
				errs = append(errs, "probe: every run failed; divergence is unknown, not clean")
			}
		} else {
			rep.ProbeSkipped = true
		}
	}

	// Seats (design §6): tier 1 roster, then tier 2.
	var ws *workspaceTools
	if tier >= 2 {
		ws = &workspaceTools{root: root, lint: lint, refs: refs,
			probe: probe, artifact: text, proposals: proposals}
	}

	roster := []SeatName{}
	if tier >= 1 {
		roster = append(roster, Tier1Seats...)
	}
	if tier >= 2 {
		roster = append(roster, Tier2Seats...)
	}
	rep.SeatsTotal = len(roster)
	// External rule files (design §6, OCR model): a store may override any
	// seat lens and the judge lens via scout/rules/<name>.md. Missing files
	// keep the built-in lens; a broken file fails loud before any model call.
	lenses, fromFiles, lerr := LoadLenses(opts.StoreDir, roster)
	if lerr != nil {
		return rep, proposals, lerr
	}
	caller.judgeLens = lenses[judgeRuleName]
	if len(fromFiles) > 0 {
		sources := make(map[string]string, len(fromFiles))
		for _, name := range fromFiles {
			sources[name] = filepath.ToSlash(filepath.Join(ScoutRulesDir, name+".md"))
		}
		rep.Rules = sources
	}
	// Seats are independent by design: run them concurrently (bounded), each
	// with its own tool registry so propose_fix carries the proposing seat.
	var all []Finding
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	responded := 0
	for _, seat := range roster {
		wg.Add(1)
		go func(seat SeatName) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			c := caller
			if ws != nil {
				reg, terr := buildSeatTools(ws, seat)
				if terr != nil {
					caller.recordError("seat %s: build tools: %v", seat, terr)
					return
				}
				c = caller.withTools(reg)
			}
			found, warns, serr := runSeat(ctx, c, seat, lenses[string(seat)], text, lint, refs, probe, lineCount)
			for _, w := range warns {
				caller.recordError("%s", w)
			}
			if serr != nil {
				caller.recordError("%v", serr)
				return
			}
			mu.Lock()
			responded++
			all = append(all, found...)
			mu.Unlock()
		}(seat)
	}
	wg.Wait()
	rep.SeatsResponded = responded

	// Fail-closed (design §12/§8): a council with no seat votes is an
	// execution failure, not a clean review.
	if tier >= 1 && len(roster) > 0 && responded == 0 {
		rep.ExecutionFailed = true
		errs = append(errs, "no seat responded; findings are mechanical-only, cleanliness unproven")
	}

	// Deterministic order (design §6): mechanical findings first, then seats
	// in roster order, then by line — goroutine completion order must not
	// leak into finding IDs.
	seatRank := map[SeatName]int{}
	for i, s := range roster {
		seatRank[s] = i
	}
	sort.SliceStable(all, func(i, j int) bool {
		ri, rj := seatRank[SeatName(all[i].Seat)], seatRank[SeatName(all[j].Seat)]
		if ri != rj {
			return ri < rj
		}
		if all[i].Span.FromLine != all[j].Span.FromLine {
			return all[i].Span.FromLine < all[j].Span.FromLine
		}
		return all[i].Span.ToLine < all[j].Span.ToLine
	})
	final := make([]Finding, 0, len(mech)+len(all))
	final = append(final, mech...)
	final = append(final, all...)
	for i := range final {
		final[i].ID = fmt.Sprintf("F%03d", i+1)
	}
	verifyQuotes(text, final)
	rep.Findings = final

	// Chairman clustering + verdicts (design §6).
	if tier >= 1 {
		clusters := clusterFindings(final)
		caller.closeVerdicts(ctx, text, clusters, final)
		rep.Clusters = clusters
		rep.OpenMajor = openMajorCount(clusters)
	}

	rep.Errors = errs
	rep.Usage = usage
	rep.UsageByTag = caller.usageTags()
	return rep, proposals, nil
}

// verifyQuotes downgrades findings whose quote does not appear inside the
// claimed span (whitespace-normalized, after stripping "12 | " line-number
// prefixes the model may copy from the prompt) to opinion. A quote the
// chairman cannot place is unverifiable testimony — and opinion can never
// confirm (design §6 applies the judge's "quotes must match exactly" rule
// mechanically).
func verifyQuotes(artifact string, findings []Finding) {
	norm := normalizeToken(artifact)
	lines := strings.Split(artifact, "\n")
	for i := range findings {
		f := &findings[i]
		if f.Evidence.Rank() < EvidenceQuoted.Rank() {
			continue
		}
		q := stripLinePrefixes(f.Quote)
		if q == "" {
			continue // an empty quote is handled by the MAJOR severity rule
		}
		if !strings.Contains(norm, normalizeToken(q)) {
			f.Evidence = EvidenceOpinion
			continue
		}
		f.Quote = q
		if f.Span.FromLine < 1 || f.Span.FromLine > len(lines) {
			continue // unplaced span: the global match above stands
		}
		to := f.Span.ToLine
		if to > len(lines) {
			to = len(lines)
		}
		window := normalizeToken(strings.Join(lines[f.Span.FromLine-1:to], " "))
		if !strings.Contains(window, normalizeToken(q)) {
			f.Evidence = EvidenceOpinion // real text, wrong location
		}
	}
}

// lineNumPrefixRe strips prompt-style "  12 | " prefixes models copy back.
var lineNumPrefixRe = regexp.MustCompile(`(?m)^\s*\d+\s*\|\s?`)

func stripLinePrefixes(s string) string { return lineNumPrefixRe.ReplaceAllString(s, "") }

// resolveCriticality applies override → frontmatter → NORMAL, failing loud
// on a misspelled override (a silent downgrade to NORMAL would silently
// lower the review tier).
func resolveCriticality(text, override string) (string, error) {
	if override != "" {
		switch strings.ToUpper(strings.TrimSpace(override)) {
		case "LOW", "NORMAL", "HIGH", "CRITICAL":
			return strings.ToUpper(override), nil
		default:
			return "", fmt.Errorf("unknown criticality %q (use LOW, NORMAL, HIGH, or CRITICAL)", override)
		}
	}
	return artifactCriticalityFromFrontmatter(text), nil
}

// resolveKind applies override → frontmatter → error with guidance.
func resolveKind(text, override string) (ArtifactKind, error) {
	if override != "" {
		k := ArtifactKind(strings.ToLower(override))
		if k != KindPrompt && k != KindSkill && k != KindSpec {
			return "", fmt.Errorf("unknown kind %q (use prompt, skill, or spec)", override)
		}
		return k, nil
	}
	if k, ok := artifactKindFromFrontmatter(text); ok {
		return k, nil
	}
	return "", fmt.Errorf("artifact kind unknown: add `kind: prompt|skill|spec` frontmatter or pass --kind")
}

// tierForCriticality implements the design §2 table.
func tierForCriticality(criticality string) int {
	switch strings.ToUpper(strings.TrimSpace(criticality)) {
	case "LOW":
		return 0
	case "HIGH", "CRITICAL":
		return 2
	default:
		return 1
	}
}

// workspaceRoot resolves the workspace boundary for tools and ref checks.
func workspaceRoot(cfg *Config, storeDir string) string {
	if cfg.WorkspaceRoot != "" {
		return cfg.WorkspaceRoot
	}
	return filepath.Dir(filepath.Clean(storeDir))
}

// scoutToolNames is the closed registry names for ref checking.
func scoutToolNames() []string {
	return []string{ToolReadFile, ToolListDir, ToolGrepRepo, ToolGetLintReport,
		ToolGetRefReport, ToolGetProbeReport, ToolProposeFix}
}
