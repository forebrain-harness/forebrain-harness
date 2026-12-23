package testkit

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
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

// FileURL is the file:// URL of a native path. A Windows path needs a slash
// before its drive letter ("file:///C:/x"); "file://C:\x" parses the drive as
// a host with a port and is not a URL at all. Pass the result through JSONPath
// before embedding it in a JSON string.
func FileURL(path string) string {
	slashed := filepath.ToSlash(path)
	if runtime.GOOS == "windows" && !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}
