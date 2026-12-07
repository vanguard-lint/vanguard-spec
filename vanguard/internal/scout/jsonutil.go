package scout

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
)

// extractJSON pulls the first balanced JSON object out of a model answer,
// tolerating markdown fences and prose around it. Object positions are
// tried before array positions: prose like "Found [3] issues: {...}" must
// yield the object, not the "[3]" citation. It returns an error when no
// balanced top-level {} or [] exists (fail-closed for seats).
func extractJSON(s string) (string, error) {
	s = stripCodeFences(s)
	for _, pair := range [][2]byte{{'{', '}'}, {'[', ']'}} {
		open, close := pair[0], pair[1]
		for start := 0; start < len(s); start++ {
			if s[start] != open {
				continue
			}
			if extracted, ok := balancedFrom(s, start, open, close); ok {
				return extracted, nil
			}
		}
	}
	return "", fmt.Errorf("no balanced JSON found in answer")
}

// balancedFrom scans from a known opening delimiter and returns the slice
// ending at the matching close, honoring string escapes.
func balancedFrom(s string, start int, open, close byte) (string, bool) {
	depth, inStr, esc := 0, false, false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inStr {
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case open:
			depth++
		case close:
			depth--
			if depth == 0 {
				return s[start : i+1], true
			}
		}
	}
	return "", false
}

// stripCodeFences removes markdown ``` fences, keeping inner content only
// when the whole answer is a single fenced block.
func stripCodeFences(s string) string {
	t := strings.TrimSpace(s)
	if !strings.HasPrefix(t, "```") {
		return s
	}
	lines := strings.Split(t, "\n")
	if len(lines) >= 2 && strings.HasSuffix(strings.TrimSpace(lines[len(lines)-1]), "```") {
		inner := lines[1 : len(lines)-1]
		// Drop a leading language tag line if it is not JSON itself.
		if len(inner) > 0 && strings.TrimSpace(inner[0]) == "" {
			inner = inner[1:]
		}
		return strings.Join(inner, "\n")
	}
	return s
}

// decodeLenient decodes JSON into v, tolerating unknown model fields but
// requiring valid JSON (named for what it accepts, not what it rejects).
func decodeLenient(data string, v any) error {
	dec := json.NewDecoder(strings.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("decode JSON: %w", err)
	}
	return nil
}

// normalizeToken collapses whitespace and lowercases for fingerprinting.
func normalizeToken(s string) string {
	var b strings.Builder
	lastSpace := false
	for _, r := range strings.TrimSpace(s) {
		if unicode.IsSpace(r) {
			if !lastSpace {
				b.WriteRune(' ')
				lastSpace = true
			}
			continue
		}
		lastSpace = false
		b.WriteRune(unicode.ToLower(r))
	}
	return strings.TrimSpace(b.String())
}

// jaccard computes |A∩B| / |A∪B| over string sets; empty both → 1.0
// (two empty plans agree), one empty → 0.0.
func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 && len(b) == 0 {
		return 1
	}
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if b[k] {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	return float64(inter) / float64(union)
}
