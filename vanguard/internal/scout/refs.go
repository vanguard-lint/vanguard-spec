package scout

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	// backtickPath matches `path/to/thing` inside backticks. Loose shapes
	// like `0.34`, `v1.1`, or `127.0.0.1` are filtered by looksLikePath
	// (dogfood finding: version numbers and IPs became phantom files).
	backtickPath = regexp.MustCompile("`([A-Za-z0-9_./\\-]+\\.[A-Za-z0-9]{1,8})`")
	// toolMention matches `tool_name` or bare tool names in a tools listing.
	toolMention = regexp.MustCompile("`([a-z][a-z0-9_]{2,30})`")
	// pathLikeExtRe whitelists file extensions a path reference may carry.
	pathLikeExtRe = regexp.MustCompile(`(?i)\.(md|txt|markdown|json|ya?ml|go|mod|sum|sh|ps1|bat|py|js|ts|tsx|jsx|csv|html|css|toml|ini|cfg|conf|lock|log|pdf|docx?|pptx?|sql|h|c|cpp|rs)$`)
)

// looksLikePath filters backticked dotted tokens: a path has a slash or a
// known file extension; version numbers and IPs stay prose.
func looksLikePath(val string) bool {
	if strings.Contains(val, "/") || strings.Contains(val, `\`) {
		return true
	}
	return pathLikeExtRe.MatchString(val)
}

// ReferenceCheck extracts path and tool references and verifies them against
// the workspace root (falling back to the artifact's own directory, since
// documents commonly reference siblings relatively) and the scout tool
// registry (design §4). The model-based extraction pass from the design is a
// future extension; this code sweep is the deterministic backstop and always
// runs.
func ReferenceCheck(artifact string, workspaceRoot string, artifactDir string, toolNames []string) *RefReport {
	rep := &RefReport{}
	toolSet := map[string]bool{}
	for _, t := range toolNames {
		toolSet[t] = true
	}
	// artifact is the document CONTENT; the document's own directory is
	// artifactDir. Relative refs are usually written relative to that
	// directory ("../README.md" from docs/x.md), so resolution joins them
	// there — contained against the workspace root.
	docDir := ""
	if artifactDir != "" {
		docDir, _ = filepath.Abs(artifactDir)
	}
	rootAbs, _ := filepath.Abs(workspaceRoot)
	lines := strings.Split(artifact, "\n")
	seen := map[string]bool{}
	// Fenced code blocks are quoted material, not live references: a shell
	// example containing `go.mod` or `config.yaml` must not become a
	// PHANTOM_REF. The lint stage already excludes fences; stay consistent.
	fenced := fencedLines(lines)
	toolsSection := toolsSectionLines(lines, fenced)
	for i, line := range lines {
		if fenced[i] {
			continue
		}
		for _, m := range backtickPath.FindAllStringSubmatch(line, -1) {
			val := m[1]
			if !looksLikePath(val) {
				continue
			}
			key := "path:" + val
			if seen[key] || isModuleOrURL(val) {
				continue
			}
			seen[key] = true
			ref := Ref{Type: "path", Value: val, Line: i + 1}
			if err := verifyPath(workspaceRoot, val); err != nil {
				if filepath.IsAbs(val) {
					// System paths in specs are ordinary prose, not refs
					// into this workspace.
					rep.Refs = append(rep.Refs, ref)
					continue
				}
				if docDir != "" && docResolved(docDir, rootAbs, val) {
					rep.Refs = append(rep.Refs, ref)
					continue
				}
				if artifactDir != "" && verifyPath(artifactDir, val) == nil {
					// A document outside the workspace root referencing a
					// sibling in its own directory: containment against the
					// doc's directory is the only usable root.
					rep.Refs = append(rep.Refs, ref)
					continue
				}
				// Same-line directory qualification: a line like
				// "`design_draft.md` (in `docs/designs/`, next to this
				// file)" names the file and its directory in one breath —
				// try every backticked directory token on the line as the
				// ref's parent, contained against the workspace root.
				qualified := false
				for _, dm := range backtickDir.FindAllStringSubmatch(line, -1) {
					dir := dm[1]
					if verifyPath(rootAbs, dir+val) == nil {
						rep.Refs = append(rep.Refs, ref)
						qualified = true
						break
					}
				}
				if qualified {
					continue
				}
				if !strings.Contains(val, "/") && verifyPath(rootAbs, ".vanguard/"+val) == nil {
					// The store directory is a canonical location for bare
					// store filenames: docs routinely write `vanguard.yaml`
					// for `.vanguard/vanguard.yaml`.
					rep.Refs = append(rep.Refs, ref)
					continue
				}
				if companionDeclared(line) {
					// The line itself disclaims the reference. It stays
					// reported — as a MINOR finding downstream — because a
					// phrase match must never silently bury a real phantom
					// ref, but a disclaimer line can never drive exit 3.
					ref.Reason = "the line itself disclaims this reference"
					ref.Disclaimed = true
					rep.Unresolved = append(rep.Unresolved, ref)
					continue
				}
				ref.Reason = err.Error()
				rep.Unresolved = append(rep.Unresolved, ref)
			} else {
				rep.Refs = append(rep.Refs, ref)
			}
		}
		for _, m := range toolMention.FindAllStringSubmatch(line, -1) {
			val := m[1]
			// Skip values that look like file paths (already handled above).
			if strings.Contains(val, ".") || strings.Contains(val, "/") {
				continue
			}
			key := "tool:" + val
			// A bare backticked word is only a tool mention when it sits in
			// the artifact's own tools section — from a tools heading to the
			// next heading at or above its level. Elsewhere ("set `debug`
			// to `true`") it is prose noise, and a document describing
			// another agent's toolkit outside its tools section stays out
			// of the report. The scope check runs before the seen-mark so
			// an earlier prose occurrence cannot bury the in-section one.
			if !toolsSection[i] {
				continue
			}
			if seen[key] || toolSet[val] {
				continue
			}
			seen[key] = true
			rep.Unresolved = append(rep.Unresolved, Ref{Type: "tool", Value: val, Line: i + 1,
				Reason: "not in the scout tool registry"})
		}
	}
	return rep
}

// moduleOrURLRe matches Go module paths (gopkg.in/yaml.v3) and URLs —
// identifiers that contain dots but are not workspace file paths.
var moduleOrURLRe = regexp.MustCompile(`^[a-z][a-z0-9-]*\.[a-z]{2,}/|://`)

// isModuleOrURL reports whether a backticked token is a module path or URL
// rather than a workspace-relative file path (dogfood finding: the design
// doc's dependency list was flagged as phantom files).
func isModuleOrURL(s string) bool { return moduleOrURLRe.MatchString(s) }

// docResolved reports whether ref exists when read relative to the DOC's
// own directory, while staying inside the workspace root. Both arguments
// must already be absolute.
func docResolved(docDir, root, ref string) bool {
	if docDir == "" || docDir == "." {
		return false
	}
	c := filepath.Clean(filepath.Join(docDir, ref))
	r := filepath.Clean(root)
	if !strings.HasPrefix(c, r+string(filepath.Separator)) && c != r {
		return false
	}
	_, err := os.Stat(c)
	return err == nil
}

// companionDeclared reports whether the line containing the path explicitly
// disclaims the reference. English-only today: a disclaimer in another
// language leaves the finding MAJOR, which is the safe direction.
var companionRe = regexp.MustCompile(`(?i)(nothing in this|does not duplicate|does not require|no changes are required|not required (?:by|here)|out of scope|like |as in |for example|for instance|illustrat(?:es|ive|ion)|hypothetical|fictional|placeholder|sample)`)

// backtickDir matches a backticked directory token ending in a slash —
// the same-line parent a file reference may be qualified with
// ("`draft.md` (in `docs/designs/`)"). backtickPath cannot capture these:
// it requires a dot-and-extension filename shape.
var backtickDir = regexp.MustCompile("`([A-Za-z0-9_./\\-]+/)`")

func companionDeclared(line string) bool { return companionRe.MatchString(line) }

// verifyPath resolves ref against root and requires it to exist.
func verifyPath(root, ref string) error {
	if filepath.IsAbs(ref) {
		return fmt.Errorf("absolute path not allowed")
	}
	clean := filepath.Clean(filepath.Join(root, ref))
	if !strings.HasPrefix(clean, filepath.Clean(root)+string(filepath.Separator)) && clean != filepath.Clean(root) {
		return fmt.Errorf("escapes workspace root")
	}
	if _, err := os.Stat(clean); err != nil {
		return fmt.Errorf("not found in workspace")
	}
	return nil
}

// toolsSectionLines marks the lines of tools sections: from a heading whose
// name contains "tool" to the next heading at or above that heading's level.
// Only tokens inside such a section are candidate tool mentions — a flag
// named `debug` in prose is never one. Two adjacent same-level tools
// headings both open (the second reopens right after closing the first),
// and lines inside fenced code blocks are never headings.
func toolsSectionLines(lines []string, fenced []bool) []bool {
	out := make([]bool, len(lines))
	inTools, level := false, 0
	for i, line := range lines {
		if fenced != nil && fenced[i] {
			out[i] = inTools
			continue
		}
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			l := len(trimmed) - len(strings.TrimLeft(trimmed, "#"))
			name := strings.ToLower(strings.TrimSpace(strings.TrimLeft(trimmed, "#")))
			// Two independent checks: a same-level tools heading must
			// close the open section AND open a new one.
			if inTools && l <= level {
				inTools = false
			}
			if !inTools && strings.Contains(name, "tool") {
				inTools, level = true, l
			}
		}
		out[i] = inTools
	}
	return out
}
