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
	lines := strings.Split(artifact, "\n")
	seen := map[string]bool{}
	// Fenced code blocks are quoted material, not live references: a shell
	// example containing `go.mod` or `config.yaml` must not become a
	// PHANTOM_REF. The lint stage already excludes fences; stay consistent.
	fenced := fencedLines(lines)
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
				resolved := false
				if filepath.IsAbs(val) {
					// System paths in specs are ordinary prose, not refs
					// into this workspace.
					resolved = true
				} else if docResolved(docDirOf(artifact, workspaceRoot), workspaceRoot, val) {
					// Relative refs are usually written relative to the
					// DOC's own directory ("../README.md" from docs/x.md):
					// resolve there, contain against the workspace root.
					resolved = true
				} else if artifactDir != "" && artifactDir != workspaceRoot && verifyPath(artifactDir, val) == nil {
					resolved = true
				} else if companionDeclared(line) {
					// The line itself disclaims the reference: context, not
					// a workspace artifact.
					resolved = true
				}
				if resolved {
					rep.Refs = append(rep.Refs, ref)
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
			if seen[key] || toolSet[val] {
				continue
			}
			seen[key] = true
			// A bare backticked word is only treated as a tool mention when a
			// tools section exists in the artifact; otherwise it is noise.
			if !mentionsToolsSection(lines) {
				continue
			}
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

// docDirOf returns the absolute directory of the artifact under review.
func docDirOf(artifact, workspaceRoot string) string {
	d := filepath.Dir(artifact)
	if !filepath.IsAbs(d) {
		d = filepath.Join(workspaceRoot, d)
	}
	return d
}

// docResolved reports whether ref exists when read relative to the DOC's
// own directory, while staying inside the workspace root.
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
// disclaims the reference — context, not a workspace artifact (rc.9
// red-team: every planted false positive carried its disclaimer on the
// same line).
var companionRe = regexp.MustCompile(`(?i)(nothing in this|does not duplicate|does not require|no changes are required|not required (?:by|here)|out of scope)`)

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

// mentionsToolsSection reports whether any heading mentions tools.
func mentionsToolsSection(lines []string) bool {
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") && strings.Contains(strings.ToLower(trimmed), "tool") {
			return true
		}
	}
	return false
}
