package scout

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	agentloop "github.com/vanguard-lint/vanguard/internal/agentloop"
)

// Tool names exposed to seats. No tool writes to disk, ever.
const (
	ToolReadFile      = "read_file"
	ToolListDir       = "list_dir"
	ToolGrepRepo      = "grep_repo"
	ToolGetLintReport = "get_lint_report"
	ToolGetRefReport  = "get_ref_report"
	ToolProposeFix    = "propose_fix"
)

// maxReadFileBytes caps one read_file call (seats do not need big files).
const maxReadFileBytes = 64 * 1024

// maxReadFileStatBytes bounds the file size read_file will buffer at all:
// a workspace can hold multi-gigabyte artifacts, and reading a whole file
// just to truncate it is an OOM trap. Behavior is unchanged for files that
// pass the cap.
const maxReadFileStatBytes = 4 * 1024 * 1024

// maxGrepMatches caps grep_repo output.
const maxGrepMatches = 100

// sensitiveNames are credential-bearing files scout never sends to a
// provider, by name.
var sensitiveNames = map[string]bool{
	".env": true, ".git-credentials": true, ".netrc": true, ".htpasswd": true,
	"credentials": true, "credentials.json": true, ".npmrc": true, ".pypirc": true,
}

// sensitiveExts are extensions scout never reads or greps.
var sensitiveExts = map[string]bool{
	".pem": true, ".key": true, ".pfx": true, ".p12": true, ".crt": true,
	".keystore": true, ".jks": true, ".tfstate": true,
}

// sensitivePaths are files whose PATH matters, not just the name: git's
// config can carry credentials in remote URLs, terraform state carries
// everything, and backup state files are state files too. The map keys are
// suffix-matched so a submodule's or nested checkout's git config is caught
// as well as the root one.
var sensitivePaths = map[string]bool{
	".git/config":         true,
	".git/gitcredentials": true,
}

// isSensitivePath reports whether any path segment names credential material
// (env files, private keys, known credential stores).
func isSensitivePath(rel string) bool {
	rel = filepath.ToSlash(strings.ToLower(rel))
	for p := range sensitivePaths {
		if rel == p || strings.HasSuffix(rel, "/"+p) {
			return true
		}
	}
	if strings.HasSuffix(rel, ".tfstate.backup") {
		return true
	}
	for _, p := range strings.Split(rel, "/") {
		if sensitiveNames[p] || strings.HasPrefix(p, ".env.") {
			return true
		}
		if sensitiveExts[filepath.Ext(p)] {
			return true
		}
		for _, prefix := range []string{"id_rsa", "id_ed25519", "id_ecdsa"} {
			if strings.HasPrefix(p, prefix) {
				return true
			}
		}
	}
	return false
}

// redactSecrets masks anything the secret rules would flag before tool
// output leaves for a provider (the artifact is redacted before review, but
// workspace files the tools read are not).
func redactSecrets(s string) string {
	// Whole-block masking first: tool output may carry a PEM block (raw or
	// inline escaped-\n); the header-only pattern below would leak the body.
	// maskKeyBlocks keeps newline counts, so callers that slice by line
	// stay aligned with the file the user sees.
	s, _ = maskKeyBlocks(s)
	for _, sp := range secretPatterns {
		s = sp.re.ReplaceAllStringFunc(s, func(m string) string {
			return "[REDACTED:" + sp.name + "]"
		})
	}
	return s
}

// Proposals collects fix proposals across seats; safe for concurrent use.
type Proposals struct {
	mu   sync.Mutex
	list []FixProposal
}

// Add records one proposal.
func (p *Proposals) Add(fp FixProposal) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.list = append(p.list, fp)
}

// List returns a copy of all proposals.
func (p *Proposals) List() []FixProposal {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]FixProposal, len(p.list))
	copy(out, p.list)
	return out
}

// workspaceTools implements the tool interfaces against a fixed workspace root.
type workspaceTools struct {
	root      string
	lint      *LintResult
	refs      *RefReport
	artifact  string
	proposals *Proposals
	seat      string // proposing seat for propose_fix attribution
}

// schemaProp is one property's JSON type + description.
type schemaProp struct{ Type, Desc string }

// toolParams builds an OpenAI function-calling parameters schema. Every tool
// MUST declare one: vLLM/LiteLLM backends reject tool definitions without a
// parameters object (discovered against GLM-5.3-Flash via 9Router).
func toolParams(props map[string]schemaProp, required ...string) json.RawMessage {
	order := make([]string, 0, len(props))
	for k := range props {
		order = append(order, k)
	}
	sort.Strings(order)
	var b strings.Builder
	b.WriteString(`{"type":"object","properties":{`)
	for i, k := range order {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, "%q:{\"type\":%q,\"description\":%q}", k, props[k].Type, props[k].Desc)
	}
	b.WriteString(`},"required":[`)
	for i, r := range required {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, "%q", r)
	}
	b.WriteString("]}")
	return json.RawMessage(b.String())
}

// resolveInside joins p onto root and fails when the result escapes it —
// lexically or through symlinks. It returns the joined path and its
// symlink-resolved location; reads must use the resolved path. The
// containment check runs on both: a symlink inside the workspace that
// points outside it (../secrets, /etc/passwd) used to turn read_file into
// an arbitrary file read (bug sweep: the check was lexical only).
func (w *workspaceTools) resolveInside(p string) (string, string, error) {
	if p == "" {
		return "", "", fmt.Errorf("empty path")
	}
	// Windows treats "/x" as drive-relative, so a leading slash must be
	// rejected explicitly alongside true absolute paths.
	if filepath.IsAbs(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "\\") || filepath.VolumeName(p) != "" {
		return "", "", fmt.Errorf("absolute path not allowed: %s", p)
	}
	clean := filepath.Clean(filepath.Join(w.root, p))
	rootClean := filepath.Clean(w.root)
	if clean != rootClean && !strings.HasPrefix(clean, rootClean+string(filepath.Separator)) {
		return "", "", fmt.Errorf("path escapes workspace root: %s", p)
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		// Unresolvable (typically ENOENT): keep the lexical answer and let
		// the caller's stat/read surface the real error.
		return clean, clean, nil
	}
	rootResolved, rerr := filepath.EvalSymlinks(rootClean)
	if rerr != nil {
		rootResolved = rootClean
	}
	if resolved != rootResolved && !strings.HasPrefix(resolved, rootResolved+string(filepath.Separator)) {
		return "", "", fmt.Errorf("path escapes workspace root through a symlink: %s", p)
	}
	return clean, resolved, nil
}

type readFileTool struct{ w *workspaceTools }

func (t readFileTool) Schema() agentloop.ToolSchema {
	return agentloop.ToolSchema{
		Name: ToolReadFile,
		Description: "Read a text file inside the workspace. Args: " +
			`{"path":"relative/path","from_line":1,"to_line":200} (lines optional, 1-based).`,
		Parameters: toolParams(map[string]schemaProp{
			"path":      {"string", "file path relative to the workspace root"},
			"from_line": {"integer", "first line to read (1-based, optional)"},
			"to_line":   {"integer", "last line to read (inclusive, optional)"},
		}, "path"),
	}
}

func (t readFileTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	var in struct {
		Path     string `json:"path"`
		FromLine int    `json:"from_line"`
		ToLine   int    `json:"to_line"`
	}
	if err := decodeLenient(string(args), &in); err != nil {
		return "", err
	}
	full, resolved, err := t.w.resolveInside(in.Path)
	if err != nil {
		return "", err
	}
	if rel, rerr := filepath.Rel(t.w.root, full); rerr == nil && isSensitivePath(rel) {
		return "", fmt.Errorf("%s: sensitive file — scout never sends credential material to a provider", in.Path)
	}
	// The sensitive check also runs on the resolved location: a symlink
	// with an innocuous name that targets .aws/credentials must refuse too.
	rootResolved, rerr := filepath.EvalSymlinks(filepath.Clean(t.w.root))
	if rerr != nil {
		rootResolved = filepath.Clean(t.w.root)
	}
	if resRel, rerr := filepath.Rel(rootResolved, resolved); rerr == nil && isSensitivePath(resRel) {
		return "", fmt.Errorf("%s: sensitive file — scout never sends credential material to a provider", in.Path)
	}
	if fi, serr := os.Stat(resolved); serr != nil {
		return "", fmt.Errorf("read %s: %w", in.Path, serr)
	} else if fi.Size() > maxReadFileStatBytes {
		return "", fmt.Errorf("%s is %d bytes — too large for read_file (cap %d bytes)", in.Path, fi.Size(), maxReadFileStatBytes)
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", in.Path, err)
	}
	truncatedAt := 0
	if len(data) > maxReadFileBytes {
		data = data[:maxReadFileBytes]
		// Trim back to a rune boundary so a mid-rune cut does not fail the
		// UTF-8 check below (the file itself may be perfectly valid). Only
		// the tail is trimmed — invalid bytes deeper in the file are the
		// file's own problem and fail below, they must not silently eat
		// the whole read.
		for i := 0; i < 3 && len(data) > 0; i++ {
			r, size := utf8.DecodeLastRune(data)
			if r != utf8.RuneError || size > 1 {
				break
			}
			data = data[:len(data)-1]
		}
		if !utf8.Valid(data) {
			return "", fmt.Errorf("%s is not valid UTF-8 text", in.Path)
		}
		truncatedAt = maxReadFileBytes
	}
	if !utf8Valid(data) {
		return "", fmt.Errorf("%s is not valid UTF-8 text", in.Path)
	}
	// Redact the WHOLE file before any from/to slicing: a window that opens
	// inside a PEM key block (no BEGIN line in view) would otherwise hand
	// the seat the raw key body. Newlines are preserved by the masking, so
	// the requested line range still lines up with the user's file.
	red := redactSecrets(string(data))
	lines := strings.Split(red, "\n")
	from, to := in.FromLine, in.ToLine
	if from < 1 {
		from = 1
	}
	if to < from || to > len(lines) {
		to = len(lines)
	}
	var b strings.Builder
	for i := from; i <= to; i++ {
		fmt.Fprintf(&b, "%4d | %s\n", i, lines[i-1])
	}
	// A silent prefix would read as the whole file: the seat must know the
	// read stopped early.
	if truncatedAt > 0 {
		fmt.Fprintf(&b, "(file truncated at %d bytes — lines beyond that point were not read)\n", truncatedAt)
	}
	return b.String(), nil
}

type listDirTool struct{ w *workspaceTools }

func (t listDirTool) Schema() agentloop.ToolSchema {
	return agentloop.ToolSchema{
		Name:        ToolListDir,
		Description: `List a directory inside the workspace. Args: {"path":"."}`,
		Parameters: toolParams(map[string]schemaProp{
			"path": {"string", "directory path relative to the workspace root (default .)"},
		}),
	}
}

func (t listDirTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	var in struct {
		Path string `json:"path"`
	}
	if in.Path == "" {
		in.Path = "."
	}
	if err := decodeLenient(string(args), &in); err != nil {
		return "", err
	}
	_, resolved, err := t.w.resolveInside(in.Path)
	if err != nil {
		return "", err
	}
	entries, err := os.ReadDir(resolved)
	if err != nil {
		return "", fmt.Errorf("list %s: %w", in.Path, err)
	}
	var b strings.Builder
	for _, e := range entries {
		// Credential material stays invisible to the model even as a name:
		// a listing is a menu of what to read next.
		if !e.IsDir() && isSensitivePath(filepath.Join(in.Path, e.Name())) {
			continue
		}
		suffix := ""
		if e.IsDir() {
			suffix = "/"
		}
		fmt.Fprintln(&b, e.Name()+suffix)
	}
	return b.String(), nil
}

type grepRepoTool struct{ w *workspaceTools }

func (t grepRepoTool) Schema() agentloop.ToolSchema {
	return agentloop.ToolSchema{
		Name: ToolGrepRepo,
		Description: "Search workspace text files by regex; returns path:line only — " +
			"matched line content is not exposed (max 100 hits). " +
			`Args: {"pattern":"TODO","glob":"*.md"} (glob optional).`,
		Parameters: toolParams(map[string]schemaProp{
			"pattern": {"string", "Go regular expression to search for"},
			"glob":    {"string", "filename glob filter, e.g. *.md (optional)"},
		}, "pattern"),
	}
}

func (t grepRepoTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var in struct {
		Pattern string `json:"pattern"`
		Glob    string `json:"glob"`
	}
	if err := decodeLenient(string(args), &in); err != nil {
		return "", err
	}
	if strings.TrimSpace(in.Pattern) == "" {
		return "", fmt.Errorf("empty pattern")
	}
	re, err := regexp.Compile(in.Pattern)
	if err != nil {
		return "", fmt.Errorf("bad pattern: %w", err)
	}
	var b strings.Builder
	count := 0
	walkErr := filepath.WalkDir(t.w.root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable entries are skipped, not fatal
		}
		// A canceled run stops the walk instead of burning CPU on a
		// result nobody will read.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil // never follow a symlink: it can resolve outside the workspace
		}
		name := d.Name()
		if d.IsDir() {
			switch name {
			case ".git", ".vanguard", "node_modules", ".e2e":
				return filepath.SkipDir
			}
			return nil
		}
		rel, rerr := filepath.Rel(t.w.root, path)
		if rerr != nil {
			return nil
		}
		if isSensitivePath(rel) {
			return nil // credential material never reaches a provider
		}
		if in.Glob != "" {
			if ok, _ := filepath.Match(in.Glob, name); !ok {
				return nil
			}
		} else if isBinaryExt(name) {
			return nil
		}
		// Size check before any read: os.ReadFile buffers the whole file,
		// and a multi-gigabyte artifact in the workspace must never be
		// allocated just to be discarded. Oversized files are skipped.
		if fi, ierr := d.Info(); ierr != nil || fi.Size() > 1<<20 {
			return nil
		}
		data, rerr := os.ReadFile(path)
		if rerr != nil || len(data) > 1<<20 || !utf8Valid(data) {
			return nil
		}
		// Line numbers only (design §7): content stays on the machine.
		for i, line := range strings.Split(string(data), "\n") {
			if re.MatchString(line) {
				fmt.Fprintf(&b, "%s:%d\n", filepath.ToSlash(rel), i+1)
				count++
				if count >= maxGrepMatches {
					fmt.Fprintln(&b, "(truncated at 100 matches)")
					return filepath.SkipAll
				}
			}
		}
		return nil
	})
	if walkErr != nil {
		return "", fmt.Errorf("grep walk: %w", walkErr)
	}
	return redactSecrets(b.String()), nil
}

type reportTool struct {
	name  string
	desc  string
	value func() string
}

func (t reportTool) Schema() agentloop.ToolSchema {
	return agentloop.ToolSchema{Name: t.name, Description: t.desc, Parameters: toolParams(nil)}
}

func (t reportTool) Execute(_ context.Context, _ json.RawMessage) (string, error) {
	return t.value(), nil
}

type proposeFixTool struct{ w *workspaceTools }

func (t proposeFixTool) Schema() agentloop.ToolSchema {
	return agentloop.ToolSchema{
		Name: ToolProposeFix,
		Description: "Propose a span replacement for the artifact under review. Returns a unified " +
			"diff preview; nothing is applied. Args: " +
			`{"from_line":12,"to_line":14,"replacement":"new text","rationale":"why"}`,
		Parameters: toolParams(map[string]schemaProp{
			"from_line":   {"integer", "first line of the span to replace (1-based)"},
			"to_line":     {"integer", "last line of the span to replace (inclusive)"},
			"replacement": {"string", "new text for the span"},
			"rationale":   {"string", "the failure this fix prevents"},
		}, "from_line", "to_line", "replacement", "rationale"),
	}
}

func (t proposeFixTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	var in struct {
		FromLine    int    `json:"from_line"`
		ToLine      int    `json:"to_line"`
		Replacement string `json:"replacement"`
		Rationale   string `json:"rationale"`
	}
	if err := decodeLenient(string(args), &in); err != nil {
		return "", err
	}
	lines := strings.Split(t.w.artifact, "\n")
	if in.FromLine < 1 || in.FromLine > len(lines) || in.ToLine < in.FromLine {
		return "", fmt.Errorf("invalid span %d-%d (artifact has %d lines)", in.FromLine, in.ToLine, len(lines))
	}
	if in.ToLine > len(lines) {
		in.ToLine = len(lines)
	}
	if strings.TrimSpace(in.Rationale) == "" {
		return "", fmt.Errorf("rationale required: name the failure this fix prevents")
	}
	fp := FixProposal{
		Span:        LineSpan{FromLine: in.FromLine, ToLine: in.ToLine},
		Replacement: in.Replacement,
		Rationale:   in.Rationale,
		Seat:        t.w.seat,
		PreviewDiff: previewDiff(lines, FixProposal{Span: LineSpan{FromLine: in.FromLine, ToLine: in.ToLine}, Replacement: in.Replacement}),
	}
	t.w.proposals.Add(fp)
	return "Proposal recorded. Preview:\n" + fp.PreviewDiff, nil
}

// previewDiff renders a unified diff of replacing span with replacement.
func previewDiff(lines []string, fp FixProposal) string {
	var b strings.Builder
	fmt.Fprintf(&b, "--- a/artifact\n+++ b/artifact\n")
	fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", fp.Span.FromLine, fp.Span.ToLine-fp.Span.FromLine+1,
		fp.Span.FromLine, strings.Count(fp.Replacement, "\n")+1)
	for i := fp.Span.FromLine; i <= fp.Span.ToLine; i++ {
		fmt.Fprintf(&b, "-%s\n", lines[i-1])
	}
	for _, l := range strings.Split(fp.Replacement, "\n") {
		fmt.Fprintf(&b, "+%s\n", l)
	}
	return strings.TrimRight(b.String(), "\n")
}

// utf8Valid reports whether b is valid UTF-8 text.
func utf8Valid(b []byte) bool { return utf8.Valid(b) }

// isBinaryExt reports extensions scout never greps.
func isBinaryExt(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".ico", ".pdf", ".zip",
		".gz", ".tar", ".exe", ".dll", ".so", ".dylib", ".woff", ".woff2", ".ttf":
		return true
	}
	return false
}

// buildSeatTools wires the read-only registry for one seat of one review
// run; the seat name is stamped onto its propose_fix proposals.
func buildSeatTools(w *workspaceTools, seat SeatName) (*agentloop.ToolRegistry, error) {
	ws := *w
	ws.seat = string(seat)
	reg := agentloop.NewToolRegistry()
	for _, t := range []agentloop.Tool{
		readFileTool{&ws}, listDirTool{&ws}, grepRepoTool{&ws},
		reportTool{ToolGetLintReport, "Return the mechanical findings report text.", func() string {
			if ws.lint == nil || len(ws.lint.Hits) == 0 {
				return "no lint hits"
			}
			var b strings.Builder
			for _, h := range ws.lint.Hits {
				fmt.Fprintf(&b, "%s line %d rule=%s severity=%s: %s\n", h.Gate, h.Line, h.Rule, h.Severity, h.Detail)
			}
			return b.String()
		}},
		reportTool{ToolGetRefReport, "Return the reference-check report text.", func() string {
			if ws.refs == nil || len(ws.refs.Unresolved) == 0 {
				return "all references resolve"
			}
			var b strings.Builder
			for _, r := range ws.refs.Unresolved {
				fmt.Fprintf(&b, "unresolved %s %q line %d: %s\n", r.Type, r.Value, r.Line, r.Reason)
			}
			return b.String()
		}},
		proposeFixTool{&ws},
	} {
		if err := reg.Register(t); err != nil {
			return nil, err
		}
	}
	return reg, nil
}
