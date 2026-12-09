package testkit

import (
	"encoding/json"
	"testing"
)

// JSONPath is path as it appears inside a JSON document's string value: a
// Windows path spells every backslash escaped there, so a bare strings.Contains
// against the document never matches it.
func JSONPath(t *testing.T, path string) string {
	t.Helper()
	quoted, err := json.Marshal(path)
	if err != nil {
		t.Fatalf("marshal %q: %v", path, err)
	}
	return string(quoted[1 : len(quoted)-1])
}
