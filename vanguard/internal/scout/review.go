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
	"unicode"
)

// ReviewOptions configures one scout run.
type ReviewOptions struct {
	ArtifactPath string
	StoreDir     string // .vanguard directory
}

// Review runs the full pipeline: secret redaction, mechanical findings,
// reference check, the comprehension gate, the remaining council seats,
// chairman clustering, verdicts.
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
	// line numbers and quotes agree across every stage.
	text := strings.ReplaceAll(string(artifact), "\r\n", "\n")

	// Secret redaction is transport hygiene, not a verdict: mask before any
	// provider call and note each redaction in the report. The run is never
	// blocked by what the file contains.
	clean, secretHits := SanitizeSecrets(text)
	lineCount := strings.Count(clean, "\n") + 1

	rep := &RunReport{Artifact: opts.ArtifactPath}
	errs := []string{}
	usage := UsageTotals{}
	proposals := &Proposals{}
	root := workspaceRoot(cfg, opts.StoreDir)

	// Mechanical findings (design: mechanical, not gates): encoding and
	// mojibake become E3 context, never blocking.
	lint := RunLint(clean)
	lint.Hits = append(secretHits, lint.Hits...)
	rep.Lint = lint.Hits

	// Reference check: unresolved paths become mechanical PHANTOM_REF
	// findings without any seat vote.
	refs := ReferenceCheck(clean, root, filepath.Dir(opts.ArtifactPath), scoutToolNames())
	rep.Refs = refs
	mech := []Finding{}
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

	// Seats: every file gets the full council, run concurrently (bounded),
	// each with its own tool registry so propose_fix carries the proposing
	// seat.
	caller := newModelCaller(cfg, nil, &usage, &errs)
	ws := &workspaceTools{root: root, lint: lint, refs: refs, artifact: clean, proposals: proposals}

	roster := CouncilSeats
	// Staffing: each seat role runs one instance per configured model ref
	// (default: the primary as the single instance). SeatsTotal counts
	// staffing instances; the design "Seat staffing" section is normative.
	staffing := make([][]ModelRef, len(roster))
	total := 0
	for i, seat := range roster {
		refs, rerr := cfg.RefsFor(seat)
		if rerr != nil {
			caller.recordError("seat %s: resolve staffing: %v", seat, rerr)
			continue
		}
		staffing[i] = refs
		total += len(refs)
		if len(refs) > 1 {
			rep.Staffing = append(rep.Staffing, SeatStaffing{Seat: string(seat), Instances: len(refs)})
		}
	}
	rep.SeatsTotal = total
	// External rule files (OCR model): a store may override any seat lens
	// and the judge lens via scout/rules/<name>.md. Missing files keep the
	// built-in lens; a broken file fails loud before any model call.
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

	var all []Finding
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	responded := 0
	launch := func(seat SeatName, ref ModelRef) {
		defer wg.Done()
		sem <- struct{}{}
		defer func() { <-sem }()
		reg, terr := buildSeatTools(ws, seat)
		if terr != nil {
			caller.recordError("seat %s: build tools: %v", seat, terr)
			return
		}
		c := caller.withTools(reg)
		found, warns, paraphrase, serr := runSeat(ctx, c, seat, ref, lenses[string(seat)], clean, lint, refs, lineCount)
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
		// The comprehension paraphrase is a report deliverable, not a
		// finding: one entry per responded comprehension instance,
		// printed first in the text report (design §Council).
		if seat == SeatComprehension && paraphrase != "" {
			rep.Paraphrases = append(rep.Paraphrases, paraphrase)
		}
		mu.Unlock()
	}
	runPhase := func(match func(SeatName) bool) {
		for i, seat := range roster {
			if !match(seat) {
				continue
			}
			for _, ref := range staffing[i] {
				wg.Add(1)
				go launch(seat, ref)
			}
		}
		wg.Wait()
	}

	// Phase 1 — the comprehension gate (design §Run pipeline): the seat
	// runs alone first. A judge-confirmed MAJOR blocker stops the run
	// before seven more reviews spend tokens on a draft about to be
	// restructured; anything less hands off to the full council.
	runPhase(func(s SeatName) bool { return s == SeatComprehension })
	compFindings := filterSeat(all, SeatComprehension)
	if len(compFindings) > 0 {
		gate := append(append([]Finding{}, mech...), compFindings...)
		for i := range gate {
			gate[i].ID = fmt.Sprintf("F%03d", i+1)
		}
		verifyQuotes(clean, gate)
		gateClusters := clusterFindings(gate)
		caller.closeVerdicts(ctx, clean, gateClusters, gate)
		blocked := false
		for _, cl := range gateClusters {
			if cl.Verdict == VerdictConfirmed && cl.Severity == SeverityMajor &&
				containsSeat(cl.Seats, string(SeatComprehension)) {
				blocked = true
				break
			}
		}
		if blocked {
			rep.SeatsResponded = responded
			rep.Findings = gate
			rep.Clusters = gateClusters
			rep.OpenMajor = openMajorCount(gateClusters)
			errs = append(errs, "council skipped: the comprehension seat confirmed a "+
				"self-containment failure; fix it and re-run to review the rest")
			rep.Errors = errs
			rep.Usage = usage
			rep.UsageByTag = caller.usageTags()
			return rep, proposals, nil
		}
	}

	// Phase 2 — the remaining council; comprehension findings join the
	// same clustering (merged clusters are re-judged whole).
	runPhase(func(s SeatName) bool { return s != SeatComprehension })
	rep.SeatsResponded = responded

	// Fail-closed: a council with no seat votes is an execution failure,
	// not a clean review.
	if len(roster) > 0 && responded == 0 {
		rep.ExecutionFailed = true
		errs = append(errs, "no seat responded; findings are mechanical-only, cleanliness unproven")
	}

	// Deterministic order: mechanical findings first, then seats in roster
	// order, then by line — goroutine completion order must not leak into
	// finding IDs.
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
	verifyQuotes(clean, final)
	rep.Findings = final

	// Chairman clustering + verdicts.
	clusters := clusterFindings(final)
	caller.closeVerdicts(ctx, clean, clusters, final)
	rep.Clusters = clusters
	rep.OpenMajor = openMajorCount(clusters)

	rep.Errors = errs
	rep.Usage = usage
	rep.UsageByTag = caller.usageTags()
	return rep, proposals, nil
}

// filterSeat returns the findings reported by one seat role.
func filterSeat(findings []Finding, seat SeatName) []Finding {
	var out []Finding
	for _, f := range findings {
		if SeatName(f.Seat) == seat {
			out = append(out, f)
		}
	}
	return out
}

// quoteSpan locates the first occurrence of quote in the artifact using the
// same normalization as verifyQuotes (line-number prefixes stripped,
// whitespace collapsed, case-folded) and returns the 1-based line span the
// match covers. The judge excerpt is anchored on this span: a seat-reported
// span that misses its own quote must not hide the quoted text from the
// judge, or every real quote would read as fabricated.
func quoteSpan(artifact string, quote string) (from, to int, ok bool) {
	q := normalizeToken(stripLinePrefixes(quote))
	if q == "" {
		return 0, 0, false
	}
	norm, lineOf := normArtifactWithLines(artifact)
	idx := strings.Index(norm, q)
	if idx < 0 || len(lineOf) < idx+len(q) {
		return 0, 0, false
	}
	return lineOf[idx], lineOf[idx+len(q)-1], true
}

// normArtifactWithLines applies the verifyQuotes normalization to the whole
// artifact while tracking the 1-based source line of every byte of the
// normalized string. Unlike normalizeToken the ends are not trimmed, so byte
// offsets stay stable for the line mapping.
func normArtifactWithLines(artifact string) (string, []int) {
	var b strings.Builder
	lastSpace := false
	lineOf := make([]int, 0, len(artifact))
	line := 1
	for _, r := range artifact {
		if r == '\n' {
			line++
		}
		if unicode.IsSpace(r) {
			if !lastSpace {
				b.WriteRune(' ')
				lineOf = append(lineOf, line)
				lastSpace = true
			}
			continue
		}
		lastSpace = false
		b.WriteRune(unicode.ToLower(r))
		lineOf = append(lineOf, line)
	}
	return b.String(), lineOf
}

// verifyQuotes downgrades findings whose quote does not appear inside the
// claimed span (whitespace-normalized, after stripping "12 | " line-number
// prefixes the model may copy from the prompt) to opinion. A quote the
// chairman cannot place is unverifiable testimony — and opinion can never
// confirm (the judge's "quotes must match exactly" rule, enforced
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
		ToolGetRefReport, ToolProposeFix}
}
