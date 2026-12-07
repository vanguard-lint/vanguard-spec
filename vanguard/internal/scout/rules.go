package scout

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// External rule files follow the OCR model: the defaults ship INSIDE the
// binary, embedded from this package's rules/*.md at build time, so the
// checklists version with the source. A store may override any lens with
// <storeDir>/scout/rules/<name>.md. The code alone owns the invariant
// output contract (JSON schema, evidence ladder, downgrade rules) because
// parsing — not the prompt — enforces it.

const (
	// ScoutRulesDir is the store-relative rules directory.
	ScoutRulesDir = "scout/rules"
	// judgeRuleName is the chairman's rule file stem.
	judgeRuleName = "judge"
	// maxRuleFileBytes caps one rule file; beyond it the load fails loud —
	// a checklist that big is a design smell, not a prompt.
	maxRuleFileBytes = 256 << 10
)

// LoadLenses reads rule files for the seat roster plus the judge from
// <storeDir>/scout/rules/<name>.md. A missing file means "use the built-in
// lens" (empty text in the map). An existing-but-empty file fails loud:
// an override that says nothing is a mistake, not a default. Returns
// name -> lens text and the names whose lens came from a file.
func LoadLenses(storeDir string, seats []SeatName) (map[string]string, []string, error) {
	names := make([]string, 0, len(seats)+1)
	for _, s := range seats {
		names = append(names, string(s))
	}
	names = append(names, judgeRuleName)
	lenses := map[string]string{}
	var fromFiles []string
	for _, name := range names {
		path := filepath.Join(storeDir, ScoutRulesDir, name+".md")
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, nil, fmt.Errorf("read rule file %s: %w", path, err)
		}
		if len(data) > maxRuleFileBytes {
			return nil, nil, fmt.Errorf("rule file %s is %d bytes; cap is %d — split the checklist",
				path, len(data), maxRuleFileBytes)
		}
		text := strings.TrimSpace(
			strings.ReplaceAll(strings.TrimPrefix(string(data), "\ufeff"), "\r\n", "\n"))
		if text == "" {
			return nil, nil, fmt.Errorf("rule file %s is empty; delete it to use the built-in lens", path)
		}
		lenses[name] = text
		fromFiles = append(fromFiles, name)
	}
	return lenses, fromFiles, nil
}
