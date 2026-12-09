package scout

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// maxClusterSpan caps the line width of a merged cluster span: beyond it a
// finding clusters alone instead of absorbing overlapping members (a
// 1..2000 span would otherwise swallow every same-kind finding).
const maxClusterSpan = 64

// clusterFindings is the chairman (code, not a model): findings of the same
// error kind with overlapping spans merge into one cluster (design §6).
// Severity escalates to the strongest member rank; the quote and rationale
// shown for the cluster come from the member that SET the severity, not
// from whoever raised the strongest evidence.
func clusterFindings(rl *RunLog, findings []Finding) []Cluster {
	sorted := make([]Finding, len(findings))
	copy(sorted, findings)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Kind != sorted[j].Kind {
			return sorted[i].Kind < sorted[j].Kind
		}
		return sorted[i].Span.FromLine < sorted[j].Span.FromLine
	})
	var clusters []Cluster
	for _, f := range sorted {
		merged := false
		for ci := range clusters {
			c := &clusters[ci]
			if !c.Span.Overlaps(f.Span) || c.Kind != f.Kind {
				continue
			}
			// Span-width cap: a wide-span finding must not absorb every
			// narrow one of its kind into a single cluster — the union
			// stays a reviewable excerpt, or the finding clusters alone.
			// A finding fully inside the cluster's span still joins, but
			// only while the CLUSTER itself is within the cap: a giant
			// cluster keeps itself alone, or containment would resurrect
			// exactly the swallowing the cap exists to prevent.
			u := c.Span
			if f.Span.FromLine < u.FromLine {
				u.FromLine = f.Span.FromLine
			}
			if f.Span.ToLine > u.ToLine {
				u.ToLine = f.Span.ToLine
			}
			grows := f.Span.FromLine < c.Span.FromLine || f.Span.ToLine > c.Span.ToLine
			clusterWidth := c.Span.ToLine - c.Span.FromLine + 1
			if u.ToLine-u.FromLine+1 > maxClusterSpan && (grows || clusterWidth > maxClusterSpan) {
				// First-class decision: cross-confirmation can be lost
				// here, so the trace must show the rejected merge.
				rl.ClusterSkip(string(f.Kind), f, c.ID, "span cap refuses the union")
				continue
			}
			c.Members = append(c.Members, f.ID)
			if !containsSeat(c.Seats, f.Seat) {
				c.Seats = append(c.Seats, f.Seat)
			}
			mech := f.Evidence.Rank() >= EvidenceMechanical.Rank()
			if severityRank[f.Severity] > severityRank[c.Severity] {
				c.Severity = f.Severity
				// Quote/rationale must come from the member that sets
				// the severity, not from whoever raised evidence.
				c.Quote = f.Quote
				c.Rationale = f.Rationale
				// Track whether mechanical evidence owns the severity:
				// mechanical evidence may self-confirm only then (a
				// disclaimed MINOR riding a seat's MAJOR must not turn
				// the cluster into a mechanical CONFIRMED blocker).
				c.severityMech = mech
			} else if severityRank[f.Severity] == severityRank[c.Severity] && mech {
				// Equal severity: the mechanical member co-owns the
				// severity regardless of sort order.
				c.severityMech = true
			}
			if f.Evidence.Rank() > c.Evidence.Rank() {
				// Evidence rank alone must not steal the quote/rationale:
				// they belong to the member that set the severity, so the
				// report shows the claim the severity verdict rests on.
				c.Evidence = f.Evidence
			}
			if f.Span.FromLine < c.Span.FromLine {
				c.Span.FromLine = f.Span.FromLine
			}
			if f.Span.ToLine > c.Span.ToLine {
				c.Span.ToLine = f.Span.ToLine
			}
			if f.Fix != nil {
				c.Fixes = append(c.Fixes, *f.Fix)
			}
			rl.ClusterMerge(string(f.Kind), f, c.ID, u.FromLine, u.ToLine)
			merged = true
			break
		}
		if !merged {
			nc := Cluster{
				ID:        fmt.Sprintf("C%02d", len(clusters)+1),
				Kind:      f.Kind,
				Severity:  f.Severity,
				Evidence:  f.Evidence,
				Span:      f.Span,
				Members:   []string{f.ID},
				Seats:     []string{f.Seat},
				Quote:     f.Quote,
				Rationale: f.Rationale,
			}
			nc.severityMech = f.Evidence.Rank() >= EvidenceMechanical.Rank()
			if f.Fix != nil {
				nc.Fixes = []FixProposal{*f.Fix}
			}
			clusters = append(clusters, nc)
			rl.ClusterNew(string(f.Kind), f, nc.ID)
		}
	}
	return clusters
}

func containsSeat(seats []string, s string) bool {
	for _, x := range seats {
		if x == s {
			return true
		}
	}
	return false
}

// absenceKind reports kinds whose claim is about what the artifact does not
// contain. A quote cannot disprove an absence: the judge has no falsifier
// inside the artifact, so its review cannot genuinely confirm the claim — it
// can only launder one seat's speculation into a verdict (the clean-control
// runs confirmed 1-3 such claims per trio across rc.5-rc.7). Absence claims
// therefore reach the judge only when two or more seats independently raised
// the same gap, or through mechanical evidence.
func absenceKind(k ErrorKind) bool {
	return k == KindMissingConstraint || k == KindUnaskedGap
}

// closeVerdicts applies the chairman verdict table (design §6):
//   - mechanical evidence (code gates only, by construction) always confirms;
//   - every MAJOR cluster goes to a parallel judge call, regardless of seat
//     count — a lone seat is no reason to let a MAJOR claim die unverified,
//     and some seats are alone by rule (clarity withdraws from loophole
//     clusters, so a pure LOOPHOLE finding has one vote);
//   - non-MAJOR clusters stay UNVERIFIED_SUSPICION — spending judge calls on
//     severities that cannot drive the exit code would only add latency and
//     model noise.
//
// The debate round from the source design is deferred (design §9).
func (c *modelCaller) closeVerdicts(ctx context.Context, artifact string, clusters []Cluster, findings []Finding) {
	byID := make(map[string]Finding, len(findings))
	for _, f := range findings {
		byID[f.ID] = f
	}
	var targets []*Cluster
	for i := range clusters {
		cl := &clusters[i]
		id, kind, sev := cl.ID, string(cl.Kind), string(cl.Severity)
		seats := cl.Seats
		mech := cl.severityMech
		switch {
		case cl.Evidence.Rank() >= EvidenceMechanical.Rank() && cl.severityMech:
			// Mechanical evidence confirms only when it also set the
			// severity. A mechanical MINOR (a disclaimed ref) inside a
			// seat-raised MAJOR cluster must not turn the seat's claim
			// into a judge-free CONFIRMED blocker.
			cl.Verdict = VerdictConfirmed
			cl.ClosingRule = "mechanical evidence (code gate)"
			c.log.VerdictRule(id, kind, sev, "confirmed_mechanical", cl.ClosingRule, seats, mech)
		case cl.Severity == SeverityMajor && absenceKind(cl.Kind) && len(cl.Seats) < 2:
			cl.Verdict = VerdictUnverifiedSuspicion
			cl.ClosingRule = "single seat, uncorroborated absence claim; judge skipped"
			c.log.VerdictRule(id, kind, sev, "unverified", cl.ClosingRule, seats, mech)
		case cl.Severity == SeverityMajor:
			targets = append(targets, cl)
			c.log.VerdictRule(id, kind, sev, "judge", "MAJOR cluster goes to the judge", seats, mech)
		case len(cl.Seats) >= 2:
			cl.Verdict = VerdictUnverifiedSuspicion
			cl.ClosingRule = "2+ seats agree but severity is non-MAJOR; judge skipped"
			c.log.VerdictRule(id, kind, sev, "unverified", cl.ClosingRule, seats, mech)
		default:
			cl.Verdict = VerdictUnverifiedSuspicion
			cl.ClosingRule = "single seat, non-MAJOR; judge skipped"
			c.log.VerdictRule(id, kind, sev, "unverified", cl.ClosingRule, seats, mech)
		}
	}
	if len(targets) == 0 {
		return
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, cl := range targets {
		wg.Add(1)
		go func(cl *Cluster) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			verdict, rule := c.judgeCluster(ctx, artifact, *cl, byID)
			cl.Verdict = Verdict(verdict)
			cl.ClosingRule = rule
		}(cl)
	}
	wg.Wait()
	c.sweepFailedJudges(ctx, artifact, targets, byID)
}

// survivingJudgeFailures names the clusters whose judge call failed and
// stayed unverified after the sweep — the report errors must distinguish
// "the judge could not run" from "the judge has not reached this cluster
// yet" (design §error-cases 6).
func survivingJudgeFailures(clusters []Cluster) []string {
	var errs []string
	for _, cl := range clusters {
		if cl.Verdict == VerdictUnverifiedSuspicion && strings.HasPrefix(cl.ClosingRule, "judge ") {
			errs = append(errs, fmt.Sprintf("cluster %s %s: %s", cl.ID, cl.Kind, cl.ClosingRule))
		}
	}
	return errs
}

// sweepFailedJudges gives MAJOR clusters one more judge attempt after the
// first wave — the seat traffic has drained by then, so a rate-limited
// judge window has usually passed. Call-level failures (rate limit, empty
// answer, provider error) and unparseable judge answers are retried;
// config errors ("judge unavailable") are permanent. A failure that
// survives the sweep keeps UNVERIFIED_SUSPICION and stays in the report
// errors — a judge failure never fabricates CONFIRMED or REJECTED.
func (c *modelCaller) sweepFailedJudges(ctx context.Context, artifact string, targets []*Cluster, byID map[string]Finding) {
	var sweep []*Cluster
	var ids []string
	for _, cl := range targets {
		if strings.HasPrefix(cl.ClosingRule, "judge call failed:") {
			sweep = append(sweep, cl)
			ids = append(ids, cl.ID)
		}
	}
	if len(sweep) == 0 {
		return
	}
	c.log.JudgeSweep(ids)
	select {
	case <-ctx.Done():
		return
	case <-time.After(c.sweepDelay):
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, cl := range sweep {
		wg.Add(1)
		go func(cl *Cluster) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			verdict, rule := c.judgeCluster(ctx, artifact, *cl, byID)
			cl.Verdict = Verdict(verdict)
			cl.ClosingRule = rule
		}(cl)
	}
	wg.Wait()
}

// judgeCluster runs the anonymous judge; any failure to obtain a verdict
// degrades to UNVERIFIED_SUSPICION rather than fabricating confirmation.
func (c *modelCaller) judgeCluster(ctx context.Context, artifact string, cl Cluster, byID map[string]Finding) (string, string) {
	ref, err := c.cfg.JudgeRef()
	if err != nil {
		out := string(VerdictUnverifiedSuspicion)
		rule := "judge unavailable: " + err.Error()
		c.log.JudgeResult(cl.ID, out, rule)
		return out, rule
	}
	claim := buildClaim(artifact, cl, byID)
	// The verdict JSON is validated inside the ask budget: an unparseable
	// answer is a transient formatting failure, not a permanent one, and
	// only when all three attempts plus the sweep fail does the cluster
	// stay UNVERIFIED_SUSPICION (bug sweep: "judge answer unparseable" was
	// terminal and never swept, leaving MAJOR clusters unverified despite
	// the rc.3 contract that no MAJOR claim dies unverified for want of a
	// retry).
	var verdict struct {
		Verdict   string `json:"verdict"`
		Rationale string `json:"rationale"`
	}
	_, err = c.askValidated(ctx, ref, judgePrompt(c.cfg.Language, c.judgeLens), claim, "judge", func(a string) error {
		raw, err := extractJSON(a)
		if err != nil {
			return fmt.Errorf("judge answer unparseable: %w", err)
		}
		if err := decodeLenient(raw, &verdict); err != nil {
			return fmt.Errorf("judge answer unparseable: %w", err)
		}
		return nil
	})
	if err != nil {
		out := string(VerdictUnverifiedSuspicion)
		rule := "judge call failed: " + err.Error()
		c.log.JudgeResult(cl.ID, out, rule)
		return out, rule
	}
	var out, rule string
	switch strings.ToUpper(strings.TrimSpace(verdict.Verdict)) {
	case "CONFIRMED":
		out = string(VerdictConfirmed)
		rule = "anonymous judge: " + verdict.Rationale
	case "REJECTED":
		out = string(VerdictRejected)
		rule = "anonymous judge: " + verdict.Rationale
	default:
		out = string(VerdictUnverifiedSuspicion)
		rule = "judge gave no clear verdict"
	}
	c.log.JudgeResult(cl.ID, out, rule)
	return out, rule
}

// wholeArtifactMaxLines is the artifact length under which the judge
// receives the whole artifact instead of a span window. Small specs gain
// nothing from clipping, and a seat-reported span that misses its own quote
// must not hide quoted text from the judge.
const wholeArtifactMaxLines = 200

// buildClaim renders the anonymous judge input: the artifact excerpt around
// the cluster span plus the full member claims (quotes, rationales, failure
// scenarios) so the judge can check every quote against the excerpt. Seats
// self-report spans, and a span that misses its own quote would otherwise
// blind the judge — the quote would fall outside the excerpt and read as
// fabricated. The excerpt therefore always joins the neighborhoods of every
// member quote the chairman could place in the artifact (same normalization
// as verifyQuotes); for small artifacts the whole artifact ships. Seat
// names are withheld.
func buildClaim(artifact string, cl Cluster, byID map[string]Finding) string {
	lines := strings.Split(artifact, "\n")
	include := make([]bool, len(lines)+1)
	mark := func(from, to int) {
		for i := from - 3; i <= to+3; i++ {
			if i < 1 || len(lines) < i {
				continue
			}
			include[i] = true
		}
	}
	if len(lines) <= wholeArtifactMaxLines {
		mark(1, len(lines))
	} else {
		mark(cl.Span.FromLine, cl.Span.ToLine)
		for _, id := range cl.Members {
			f, ok := byID[id]
			if !ok {
				continue
			}
			if from, to, ok := quoteSpan(artifact, f.Quote); ok {
				mark(from, to)
			}
		}
	}
	var b strings.Builder
	b.WriteString("ARTIFACT EXCERPT:\n")
	prev := false
	for i := 1; i <= len(lines); i++ {
		if !include[i] {
			continue
		}
		if prev && !include[i-1] {
			b.WriteString("  ...\n")
		}
		fmt.Fprintf(&b, "%4d | %s\n", i, lines[i-1])
		prev = true
	}
	b.WriteString("\nCLAIM (merged, anonymous):\n")
	fmt.Fprintf(&b, "kind=%s severity=%s evidence=%s lines=%d-%d\n", cl.Kind, cl.Severity, cl.Evidence, cl.Span.FromLine, cl.Span.ToLine)
	for _, id := range cl.Members {
		f, ok := byID[id]
		if !ok {
			continue
		}
		fmt.Fprintf(&b, "- lines %d-%d evidence=%s\n  quote: %q\n", f.Span.FromLine, f.Span.ToLine, f.Evidence, f.Quote)
		if f.Rationale != "" {
			fmt.Fprintf(&b, "  rationale: %s\n", f.Rationale)
		}
		if f.FailureScenario != "" {
			fmt.Fprintf(&b, "  failure_scenario: %s\n", f.FailureScenario)
		}
	}
	return b.String()
}

// openMajorCount counts CONFIRMED MAJOR clusters — the exit-code driver.
func openMajorCount(clusters []Cluster) int {
	n := 0
	for _, c := range clusters {
		if c.Verdict == VerdictConfirmed && c.Severity == SeverityMajor {
			n++
		}
	}
	return n
}
