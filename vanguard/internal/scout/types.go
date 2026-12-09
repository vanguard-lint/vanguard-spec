// Package scout implements the `vanguard scout` council reviewer for
// markdown artifacts. Normative design: .vanguard/docs/design/scout.md.
//
// Scout never edits artifacts: it reports findings, clusters them with a
// code chairman, and produces fix proposals with preview diffs only.
package scout

import "fmt"

// Severity is the importance of a finding.
type Severity string

const (
	SeverityMajor Severity = "MAJOR"
	SeverityMinor Severity = "MINOR"
	SeverityInfo  Severity = "INFO"
)

// ErrorKind is the fixed finding taxonomy (design §6).
type ErrorKind string

const (
	KindAmbiguous         ErrorKind = "AMBIGUOUS"
	KindContradiction     ErrorKind = "CONTRADICTION"
	KindMissingConstraint ErrorKind = "MISSING_CONSTRAINT"
	KindBloat             ErrorKind = "BLOAT"
	KindPhantomRef        ErrorKind = "PHANTOM_REF"
	KindUntestable        ErrorKind = "UNTESTABLE"
	KindLoophole          ErrorKind = "LOOPHOLE"
	KindUnaskedGap        ErrorKind = "UNASKED_GAP"
)

// AllKinds is the closed taxonomy; anything else is a schema violation.
var AllKinds = map[ErrorKind]bool{
	KindAmbiguous: true, KindContradiction: true, KindMissingConstraint: true,
	KindBloat: true, KindPhantomRef: true, KindUntestable: true,
	KindLoophole: true, KindUnaskedGap: true,
}

// EvidenceLevel is the evidence ladder: reproduced > mechanical > source >
// quoted > opinion (design §6). Opinion alone confirms nothing.
type EvidenceLevel string

const (
	EvidenceReproduced EvidenceLevel = "reproduced"
	EvidenceMechanical EvidenceLevel = "mechanical"
	EvidenceSource     EvidenceLevel = "source"
	EvidenceQuoted     EvidenceLevel = "quoted"
	EvidenceOpinion    EvidenceLevel = "opinion"
)

var evidenceRank = map[EvidenceLevel]int{
	EvidenceReproduced: 5, EvidenceMechanical: 4, EvidenceSource: 3,
	EvidenceQuoted: 2, EvidenceOpinion: 1,
}

// Rank returns the ladder position; unknown levels rank lowest.
func (e EvidenceLevel) Rank() int { return evidenceRank[e] }

// Verdict is the chairman's closing decision for a cluster.
type Verdict string

const (
	VerdictConfirmed           Verdict = "CONFIRMED"
	VerdictRejected            Verdict = "REJECTED"
	VerdictUnverifiedSuspicion Verdict = "UNVERIFIED_SUSPICION"
)

// LineSpan is a 1-based inclusive line range in the artifact.
type LineSpan struct {
	FromLine int `json:"from_line"`
	ToLine   int `json:"to_line"`
}

// Overlaps reports whether two spans share at least one line.
func (s LineSpan) Overlaps(o LineSpan) bool {
	return s.FromLine <= o.ToLine && o.FromLine <= s.ToLine
}

// FixProposal is a span replacement with a preview; scout never applies it.
type FixProposal struct {
	Span        LineSpan `json:"span"`
	Replacement string   `json:"replacement"`
	Rationale   string   `json:"rationale"`
	PreviewDiff string   `json:"preview_diff,omitempty"`
	Seat        string   `json:"seat,omitempty"`
}

// SeatStaffing records seats staffed with more than one model ref (the
// staffing that widened the council beyond one instance per role).
type SeatStaffing struct {
	Seat      string `json:"seat"`
	Instances int    `json:"instances"`
}

type Finding struct {
	ID              string        `json:"id"`
	Seat            string        `json:"seat"`
	Kind            ErrorKind     `json:"kind"`
	Severity        Severity      `json:"severity"`
	Evidence        EvidenceLevel `json:"evidence"`
	Span            LineSpan      `json:"span"`
	Quote           string        `json:"quote,omitempty"`
	Rationale       string        `json:"rationale,omitempty"`
	FailureScenario string        `json:"failure_scenario,omitempty"`
	Fix             *FixProposal  `json:"fix,omitempty"`
}

// Cluster is the chairman's grouping of related findings with a verdict.
type Cluster struct {
	ID          string        `json:"id"`
	Kind        ErrorKind     `json:"kind"`
	Severity    Severity      `json:"severity"`
	Verdict     Verdict       `json:"verdict"`
	Evidence    EvidenceLevel `json:"evidence"`
	Span        LineSpan      `json:"span"`
	Members     []string      `json:"members"`
	Seats       []string      `json:"seats"`
	ClosingRule string        `json:"closing_rule"`
	Quote       string        `json:"quote,omitempty"`
	Rationale   string        `json:"rationale,omitempty"`
	Fixes       []FixProposal `json:"fixes,omitempty"`

	// severityMech records whether the member that set the cluster's
	// severity was itself mechanically evidenced. Mechanical evidence may
	// self-confirm a cluster only when it also set the severity: a seat's
	// MAJOR must keep its judge round even when a mechanical MINOR rides
	// the same span. Unexported: report-internal, never serialized.
	severityMech bool
}

// LintHit is one mechanical check result (design: mechanical, not gates).
type LintHit struct {
	Gate     string   `json:"gate"`
	Line     int      `json:"line,omitempty"`
	Rule     string   `json:"rule"`
	Severity Severity `json:"severity"`
	Detail   string   `json:"detail,omitempty"`
}

// RefReport is the reference-check output (design §4).
type RefReport struct {
	Refs       []Ref `json:"refs"`
	Unresolved []Ref `json:"unresolved"`
}

// Ref is one extracted reference from the artifact.
type Ref struct {
	Type       string `json:"type"` // path | tool | model
	Value      string `json:"value"`
	Line       int    `json:"line,omitempty"`
	Reason     string `json:"reason,omitempty"`     // why unresolved
	Disclaimed bool   `json:"disclaimed,omitempty"` // the line itself disclaims the reference; findings downgrade to MINOR
}

// CompClaim carries the comprehension seat's top-level report deliverables:
// the paraphrase (§Council) and the blocked claim (§Run pipeline — the gate
// acts on the claim alone, never on the findings). Other seats return nil.
type CompClaim struct {
	// Paraphrase is how a fresh reader reads the document.
	Paraphrase string
	// Blocked is true only when the seat cannot paraphrase what the
	// artifact asks because the content of a required step lives outside
	// the envelope — a referenced document, checklist, or attachment that
	// was not provided. Defects of the text are findings, never blockers.
	Blocked bool
	// Reason explains the blocked claim; the judge reads it as the
	// claim's rationale alongside the quoted missing-material finding.
	Reason string
}

// RunReport is the full structured output of one scout review.
type RunReport struct {
	Artifact       string                `json:"artifact"`
	Lint           []LintHit             `json:"lint,omitempty"`
	Refs           *RefReport            `json:"refs,omitempty"`
	Findings       []Finding             `json:"findings,omitempty"`
	Clusters       []Cluster             `json:"clusters,omitempty"`
	OpenMajor      int                   `json:"open_major"`
	SeatsTotal     int                   `json:"seats_total"`
	SeatsResponded int                   `json:"seats_responded"`
	Staffing       []SeatStaffing        `json:"staffing,omitempty"`
	Errors         []string              `json:"errors,omitempty"`
	Usage          UsageTotals           `json:"usage"`
	UsageByTag     map[string]UsageEntry `json:"usage_by_tag,omitempty"`
	// Rules maps seat/judge -> the external rule file (store-relative) whose
	// lens replaced the built-in one; absent when every lens is built-in.
	Rules map[string]string `json:"rules,omitempty"`
	// Paraphrases holds the comprehension seat's top-level paraphrase — how
	// a fresh reader reads the document — one entry per responded
	// comprehension instance. Report deliverable, not a finding: printed
	// first in the text report and kept even when findings are empty.
	Paraphrases []string `json:"paraphrases,omitempty"`
	// ExecutionFailed marks provider-level failure (no seat responded):
	// exit 4, never a silent "clean".
	ExecutionFailed bool `json:"execution_failed,omitempty"`
	// Degraded marks a partial council: provider failures (rate limits,
	// dead streams) silenced some seat instances while at least one
	// responded. Findings stand and exit codes are unchanged, but the
	// report names the silence — a review by a fraction of the council
	// must never read as a clean full-council verdict.
	Degraded bool `json:"degraded,omitempty"`
}

// UsageEntry is per-tag (seat / judge) model call accounting.
type UsageEntry struct {
	Calls        int64 `json:"calls"`
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	// CacheReadTokens is provider-side prompt-cache hit volume: the
	// billed-at-discount (or free) portion of input served from a cached
	// prefix. Zero means the provider reported none — either no prefix
	// reuse happened or the endpoint does not report cache accounting.
	CacheReadTokens int64 `json:"cache_read_tokens"`
}

// UsageTotals accumulates model call accounting. Mutation happens only under
// modelCaller's usage lock; the struct itself carries none.
type UsageTotals struct {
	Calls           int64 `json:"calls"`
	InputTokens     int64 `json:"input_tokens"`
	OutputTokens    int64 `json:"output_tokens"`
	CacheReadTokens int64 `json:"cache_read_tokens"`
}

// Add accumulates one call's usage.
func (u *UsageTotals) Add(in, out, cacheRead int64) {
	u.Calls++
	u.InputTokens += in
	u.OutputTokens += out
	u.CacheReadTokens += cacheRead
}

// severityRank orders severities for cluster escalation.
var severityRank = map[Severity]int{SeverityInfo: 1, SeverityMinor: 2, SeverityMajor: 3}

// validateFinding enforces the closed schema; out-of-range lines are clamped
// by the caller against the artifact. Returns an error for unfixable values.
func validateFinding(f *Finding, lineCount int) error {
	if !AllKinds[f.Kind] {
		return fmt.Errorf("unknown kind %q", f.Kind)
	}
	switch f.Severity {
	case SeverityMajor, SeverityMinor, SeverityInfo:
	default:
		return fmt.Errorf("unknown severity %q", f.Severity)
	}
	if evidenceRank[f.Evidence] == 0 {
		return fmt.Errorf("unknown evidence %q", f.Evidence)
	}
	if f.Span.FromLine < 1 {
		f.Span.FromLine = 1
	}
	if f.Span.ToLine < f.Span.FromLine {
		f.Span.ToLine = f.Span.FromLine
	}
	if f.Span.FromLine > lineCount {
		return fmt.Errorf("span start %d beyond artifact (%d lines)", f.Span.FromLine, lineCount)
	}
	if f.Span.ToLine > lineCount {
		f.Span.ToLine = lineCount
	}
	return nil
}
