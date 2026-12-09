package scout

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// ReviewOptions configures one scout run.
type ReviewOptions struct {
	ArtifactPath string
	StoreDir     string // .vanguard directory
	// RunLog optionally receives the raw process trace as JSON lines
	// (design §Output: Run log); nil = off. It never changes a verdict.
	RunLog io.Writer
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

	// The raw process trace opens before any stage runs, so a gate-stopped
	// run still carries a complete timeline. The console tee mirrors every
	// event as a human-readable line on stderr: who called, which model,
	// what the model is thinking right now.
	rl := NewRunLogTee(opts.RunLog, os.Stderr)
	rl.RunStart(opts.ArtifactPath, lineCount, seatNames())
	rl.Hits("sanitize", secretHits)

	// Mechanical findings (design: mechanical, not gates): encoding and
	// mojibake become E3 context, never blocking.
	lint := RunLint(clean)
	lint.Hits = append(secretHits, lint.Hits...)
	rep.Lint = lint.Hits
	rl.Hits("lint", lint.Hits)

	// Reference check: unresolved paths become mechanical PHANTOM_REF
	// findings without any seat vote.
	refs := ReferenceCheck(clean, root, filepath.Dir(opts.ArtifactPath), scoutToolNames())
	rep.Refs = refs
	rl.Refs(len(refs.Refs)-len(refs.Unresolved), len(refs.Unresolved), refs.Unresolved)
	mech := []Finding{}
	for _, r := range refs.Unresolved {
		switch r.Type {
		case "path":
			severity := SeverityMajor
			if r.Disclaimed {
				// A disclaimer phrase on the line keeps the finding visible
				// but can never drive exit 3 — a phrase match must not
				// decide a blocker in either direction.
				severity = SeverityMinor
			}
			mech = append(mech, Finding{
				Seat: "refs",
				Kind: KindPhantomRef, Severity: severity, Evidence: EvidenceMechanical,
				Span: LineSpan{FromLine: r.Line, ToLine: r.Line}, Quote: r.Value,
				Rationale: "reference does not resolve: " + r.Reason,
			})
		case "tool":
			// A tool mention that survived the tools-section scope and the
			// registry is a MINOR mechanical finding: reported here so it
			// is on the record (the seat prompt tells seats not to
			// re-report refs), never a blocker on its own.
			mech = append(mech, Finding{
				Seat: "refs",
				Kind: KindPhantomRef, Severity: SeverityMinor, Evidence: EvidenceMechanical,
				Span: LineSpan{FromLine: r.Line, ToLine: r.Line}, Quote: r.Value,
				Rationale: "tool reference does not resolve: " + r.Reason,
			})
		}
	}

	// Seats: every file gets the full council, run concurrently (bounded),
	// each with its own tool registry so propose_fix carries the proposing
	// seat.
	rl.MechFindings(mech)
	caller := newModelCaller(cfg, nil, &usage, &errs)
	caller.log = rl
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
	// Per-instance slots indexed in roster order: paraphrases and the gate
	// claim must not depend on which goroutine finishes first. Instance
	// index = position in the roster × staffing expansion, assigned at
	// launch time (mu-guarded writes, deterministic reads after Wait).
	paras := make([]string, total)
	claims := make([]*CompClaim, total)
	// Per-instance comprehension findings: the gate's claim cluster must
	// pair the claim with THAT instance's evidence, not another
	// instance's — otherwise quote and reason can come from two seats.
	compFindByIdx := make([][]Finding, total)
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	responded := 0
	launch := func(idx int, seat SeatName, ref ModelRef) {
		defer wg.Done()
		sem <- struct{}{}
		defer func() { <-sem }()
		reg, terr := buildSeatTools(ws, seat)
		if terr != nil {
			caller.recordError("seat %s: build tools: %v", seat, terr)
			return
		}
		c := caller.withTools(reg)
		found, warns, claim, serr := runSeat(ctx, c, seat, ref, lenses[string(seat)], clean, lint, refs, lineCount)
		for _, w := range warns {
			caller.recordError("%s", w)
		}
		if serr != nil {
			caller.recordError("%v", serr)
			rl.SeatError(idx, string(seat), ref.Model, serr)
			return
		}
		rl.SeatDone(idx, string(seat), ref.Model, found)
		mu.Lock()
		responded++
		all = append(all, found...)
		if seat == SeatComprehension {
			compFindByIdx[idx] = found
		}
		// The comprehension paraphrase is a report deliverable, not a
		// finding: one entry per responded comprehension instance,
		// printed first in the text report (design §Council). The
		// blocked claim rides along; roster order decides which claim
		// gates the run, never goroutine scheduling.
		if seat == SeatComprehension && claim != nil {
			paras[idx] = claim.Paraphrase
			claims[idx] = claim
		}
		mu.Unlock()
	}
	runPhase := func(match func(SeatName) bool) {
		idx := 0
		for i, seat := range roster {
			for _, ref := range staffing[i] {
				if match(seat) {
					wg.Add(1)
					go launch(idx, seat, ref)
				}
				idx++
			}
		}
		wg.Wait()
	}
	// firstClaim picks the gating claim in roster order among responded
	// comprehension instances: the first BLOCKED claim wins — a later
	// instance's blocked claim must not be buried by an earlier instance
	// that responded without one — and with no blocked claim the earliest
	// instance's claim rides along. Either way the judge still verifies
	// the claim, so an over-eager block costs a judge call, never a wrong
	// stop. Deterministic; scheduling never decides. The second return is
	// the instance index, so the gate pairs the claim with that
	// instance's own findings.
	firstClaim := func() (*CompClaim, int) {
		firstIdx := -1
		for i, c := range claims {
			if c == nil {
				continue
			}
			if c.Blocked {
				return c, i
			}
			if firstIdx < 0 {
				firstIdx = i
			}
		}
		if firstIdx < 0 {
			return nil, -1
		}
		return claims[firstIdx], firstIdx
	}

	// Phase 1 — the comprehension gate (design §Run pipeline): the seat
	// runs alone first. The gate acts on the seat's blocked claim, never
	// on its findings: findings — MAJOR included — are exactly what the
	// council is hired to report, so they never stop the run. A blocked
	// claim says a required step's content lives outside the envelope;
	// the claim needs quotable evidence (the lens mandates one
	// missing-material finding), the judge verifies it, and one
	// CONFIRMED claim stops the run before seven more reviews spend
	// tokens on a draft about to be restructured. Anything else — no
	// claim, a claim without evidence, a rejected claim — hands off to
	// the full council (fail-closed: an unverified claim never stops
	// seven seats).
	runPhase(func(s SeatName) bool { return s == SeatComprehension })
	compClaim, claimIdx := firstClaim()
	// Trace the gate's routing decision: every instance's claim state, then
	// which branch the run takes and why.
	var gateClaims []map[string]any
	for i, c := range claims {
		if c == nil {
			continue
		}
		gateClaims = append(gateClaims, map[string]any{
			"idx": i, "blocked": c.Blocked, "reason": c.Reason,
			"paraphrase": c.Paraphrase,
		})
	}
	rl.GateClaim(gateClaims)
	// Paraphrases in roster order — one entry per responded comprehension
	// instance, independent of goroutine completion order. Materialized
	// right after the gate phase: a gate-stopped run returns early and
	// must still carry them.
	for _, p := range paras {
		if p != "" {
			rep.Paraphrases = append(rep.Paraphrases, p)
		}
	}
	compFindings := filterSeat(all, SeatComprehension)
	if compClaim == nil {
		rl.GateDecision("council", -1, false, "no comprehension claim responded")
	} else if !compClaim.Blocked {
		rl.GateDecision("council", claimIdx, false, "claim did not block; full council proceeds")
	}
	if compClaim != nil && compClaim.Blocked {
		// The gate pairs the claim with the findings of the instance
		// that MADE it: quote and reason in the claim cluster must not
		// drift to another instance's evidence.
		gateFindings := compFindings
		if claimIdx >= 0 && len(compFindByIdx[claimIdx]) > 0 {
			gateFindings = compFindByIdx[claimIdx]
		}
		gate := append(append([]Finding{}, mech...), gateFindings...)
		for i := range gate {
			gate[i].ID = fmt.Sprintf("F%03d", i+1)
		}
		verifyQuotes(clean, gate)
		claimCluster, stop := gateBlocked(ctx, caller, clean, gate, compClaim)
		if stop {
			gateClusters := clusterFindings(rl, gate)
			gateClusters = append(gateClusters, claimCluster)
			// The run is stopping: no judge spend on the remaining
			// clusters — mechanical evidence confirms by construction,
			// everything else stays an unverified suspicion with the
			// stop reason on the record. The claim cluster already
			// carries the judge's verdict.
			for i := range gateClusters {
				cl := &gateClusters[i]
				if cl.Verdict != "" {
					continue
				}
				if cl.Evidence.Rank() >= EvidenceMechanical.Rank() && cl.severityMech {
					cl.Verdict = VerdictConfirmed
					cl.ClosingRule = "mechanical evidence (code gate)"
				} else {
					cl.Verdict = VerdictUnverifiedSuspicion
					cl.ClosingRule = "council skipped at the gate; not judged"
				}
				caller.log.VerdictRule(cl.ID, string(cl.Kind), string(cl.Severity),
					"gate_stop_"+string(cl.Verdict), cl.ClosingRule, cl.Seats, cl.severityMech)
			}
			rep.SeatsResponded = responded
			rep.Findings = gate
			rep.Clusters = gateClusters
			rep.OpenMajor = openMajorCount(gateClusters)
			rl.RunEnd(ExitCode(rep), responded, rep.SeatsTotal, len(gateClusters),
				rep.OpenMajor, rep.Degraded, rep.ExecutionFailed, "gate judge confirmed the blocked claim")
			errs = append(errs, "council skipped: the judge confirmed the comprehension "+
				"seat's blocked claim; fix it and re-run to review the rest")
			errs = append(errs, "council skipped: the judge confirmed the comprehension "+
				"seat's blocked claim; fix it and re-run to review the rest")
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
	// A partial council must never read as a clean full-council review:
	// rate limits silence seats, and a run with 2 of 9 instances responding
	// would otherwise exit with no marker at all.
	if responded > 0 && responded < rep.SeatsTotal {
		rep.Degraded = true
		errs = append(errs, fmt.Sprintf("council degraded: %d of %d seat instances responded; the rest were silenced by provider failures",
			responded, rep.SeatsTotal))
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
	clusters := clusterFindings(rl, final)
	caller.closeVerdicts(ctx, clean, clusters, final)
	rep.Clusters = clusters
	rep.OpenMajor = openMajorCount(clusters)
	// A judge failure that survived the sweep must surface: without the
	// record, an unverified cluster is indistinguishable from one the
	// judge simply has not reached yet (design §error-cases 6).
	errs = append(errs, survivingJudgeFailures(clusters)...)

	rep.Errors = errs
	rep.Usage = usage
	rep.UsageByTag = caller.usageTags()
	rl.RunEnd(ExitCode(rep), responded, rep.SeatsTotal, len(clusters),
		rep.OpenMajor, rep.Degraded, rep.ExecutionFailed, "")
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

// gateBlocked judges the comprehension seat's blocked claim (design §Run
// pipeline). The claim needs quotable evidence among the gate findings —
// the lens mandates one MAJOR missing-material finding whose quote names
// the referenced-but-absent document; a claim without evidence fails
// closed and hands off to the council. Returns the judged claim cluster
// (attach it to the report) and whether the judge confirmed the stop.
func gateBlocked(ctx context.Context, caller *modelCaller, artifact string, gate []Finding, claim *CompClaim) (Cluster, bool) {
	byID := make(map[string]Finding, len(gate))
	for _, f := range gate {
		byID[f.ID] = f
	}
	var evidence *Finding
	for i := range gate {
		f := &gate[i]
		if f.Seat != string(SeatComprehension) || f.Severity != SeverityMajor || f.Quote == "" {
			continue
		}
		if f.Kind != KindMissingConstraint && f.Kind != KindPhantomRef {
			continue
		}
		if f.Evidence.Rank() < EvidenceQuoted.Rank() {
			continue
		}
		evidence = f
		break
	}
	if evidence == nil {
		caller.log.GateDecision("council", -1, true,
			"blocked claim carries no quotable evidence; fails closed to the council")
		return Cluster{}, false
	}
	cl := Cluster{
		ID:        "GATE",
		Kind:      evidence.Kind,
		Severity:  SeverityMajor,
		Evidence:  evidence.Evidence,
		Span:      evidence.Span,
		Members:   []string{evidence.ID},
		Seats:     []string{string(SeatComprehension)},
		Quote:     evidence.Quote,
		Rationale: "blocked claim: " + claim.Reason,
	}
	verdict, rule := caller.judgeCluster(ctx, artifact, cl, byID)
	cl.Verdict = Verdict(verdict)
	cl.ClosingRule = rule
	caller.log.GateJudged(verdict, rule, verdict == string(VerdictConfirmed))
	return cl, verdict == string(VerdictConfirmed)
}

// quoteSpan locates the first occurrence of quote in the artifact using the
// same normalization as verifyQuotes (line-number prefixes stripped as a
// fallback, whitespace collapsed, case-folded) and returns the 1-based line
// span the match covers. The judge excerpt is anchored on this span: a
// seat-reported span that misses its own quote must not hide the quoted
// text from the judge, or every real quote would read as fabricated.
func quoteSpan(artifact string, quote string) (from, to int, ok bool) {
	q := normalizeToken(quote)
	if q == "" {
		return 0, 0, false
	}
	norm, lineOf := normArtifactWithLines(artifact)
	idx := strings.Index(norm, q)
	if idx < 0 {
		// Fallback: prompt-style "  12 | " prefixes the model copied back.
		// Stripping can also mangle a genuine "12 | x" text line, so strip
		// only when the raw quote fails the match.
		stripped := normalizeToken(stripLinePrefixes(quote))
		if stripped == "" {
			return 0, 0, false
		}
		q = stripped
		idx = strings.Index(norm, q)
		if idx < 0 {
			return 0, 0, false
		}
	}
	// strings.Index yields a byte offset; lineOf carries one entry per
	// rune. Convert before the lookup — on multi-byte artifacts (accented
	// latin, CJK) a byte index maps to the wrong lines or misses entirely.
	start := utf8.RuneCountInString(norm[:idx])
	end := start + utf8.RuneCountInString(q)
	if len(lineOf) < end {
		return 0, 0, false
	}
	return lineOf[start], lineOf[end-1], true
}

// normArtifactWithLines applies the verifyQuotes normalization to the whole
// artifact while tracking the 1-based source line of every rune of the
// normalized string. Unlike normalizeToken the ends are not trimmed, so
// rune positions stay stable for the line mapping.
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
		verifyOneQuote(norm, lines, f)
		// Opinion-grade evidence cannot carry MAJOR: cap before clustering.
		// Applied to EVERY finding — the helper returns early on several
		// paths (self-declared low evidence, ghost quotes) and those are
		// exactly the ones a MAJOR/opinion could ride into a cluster with an
		// INFO/quoted member (rc.9 red-team scenario).
		if f.Severity == SeverityMajor && f.Evidence.Rank() < EvidenceQuoted.Rank() {
			f.Severity = SeverityMinor
		}
	}
}

// verifyOneQuote checks one finding's quote against the artifact and
// downgrades or re-places as needed. Early returns are deliberate: the
// severity cap lives in the caller, outside every early-return path.
func verifyOneQuote(norm string, lines []string, f *Finding) {
	if f.Evidence.Rank() < EvidenceQuoted.Rank() {
		return
	}
	if normalizeToken(f.Quote) == "" {
		return // an empty quote is handled by the MAJOR severity rule
	}
	q := f.Quote
	if !strings.Contains(norm, normalizeToken(q)) {
		// Fallback: the model may copy the quote with the prompt's
		// "  12 | " line-number prefixes. Stripping can also mangle a
		// genuine "12 | x" text line, so strip only when the raw quote
		// fails the global match.
		stripped := stripLinePrefixes(f.Quote)
		if stripped == "" || !strings.Contains(norm, normalizeToken(stripped)) {
			f.Evidence = EvidenceOpinion
			return
		}
		q = stripped
	}
	f.Quote = q
	if f.Span.FromLine < 1 || f.Span.FromLine > len(lines) {
		return // unplaced span: the global match above stands
	}
	to := f.Span.ToLine
	if to > len(lines) {
		to = len(lines)
	}
	window := normalizeToken(strings.Join(lines[f.Span.FromLine-1:to], " "))
	if !strings.Contains(window, normalizeToken(q)) {
		// Real text, wrong location: re-place the span by sliding a
		// same-size window around the claimed one (LLM off-by-one is
		// common); only downgrade to opinion when nothing nearby holds
		// the quote.
		if !relocateSpan(lines, f, q) && !relocateUnique(lines, f, q) {
			f.Evidence = EvidenceOpinion // real text, wrong location
		}
	}
}

// relocateSpan searches a +/-3-line neighborhood around the claimed span
// for the quote and, when found, rewrites the span in place. Windows are
// tried nearest the claimed span first — a quote appearing twice in the
// artifact must re-place onto the occurrence the seat meant, not the first
// one in the file.
func relocateSpan(lines []string, f *Finding, q string) bool {
	norm := normalizeToken(q)
	if norm == "" {
		return false
	}
	size := f.Span.ToLine - f.Span.FromLine
	if size < 0 {
		size = 0
	}
	claimed := f.Span.FromLine - 1
	if claimed < 0 {
		claimed = 0
	}
	last := len(lines) - 1 - size
	if last < 0 {
		return false
	}
	tryStart := func(start int) bool {
		if start < 0 || start > last {
			return false
		}
		window := normalizeToken(strings.Join(lines[start:start+size+1], " "))
		if strings.Contains(window, norm) {
			f.Span.FromLine = start + 1
			f.Span.ToLine = start + 1 + size
			return true
		}
		return false
	}
	for d := 0; d <= 3; d++ {
		if tryStart(claimed-d) || tryStart(claimed+d) {
			return true
		}
	}
	return false
}

// relocateUnique is the whole-artifact fallback of the two-tier re-place
// rule: seats routinely emit degenerate spans (line 1) whose quotes sit
// mid-document, and the ±3-line neighborhood cannot reach them. The quote
// itself is the anti-fabrication evidence, so a real quote keeps `quoted`
// only when it matches exactly one same-size window in the artifact — a
// quote found at several locations is ambiguous placement and must not
// silently pick one. The span is rewritten to the unique hit.
func relocateUnique(lines []string, f *Finding, q string) bool {
	norm := normalizeToken(q)
	if norm == "" {
		return false
	}
	size := f.Span.ToLine - f.Span.FromLine
	if size < 0 {
		size = 0
	}
	last := len(lines) - 1 - size
	if last < 0 {
		return false
	}
	found := -1
	for start := 0; start <= last; start++ {
		window := normalizeToken(strings.Join(lines[start:start+size+1], " "))
		if strings.Contains(window, norm) {
			if found >= 0 {
				return false // matches more than one location: ambiguous
			}
			found = start
		}
	}
	if found < 0 {
		return false
	}
	f.Span.FromLine = found + 1
	f.Span.ToLine = found + 1 + size
	return true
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
