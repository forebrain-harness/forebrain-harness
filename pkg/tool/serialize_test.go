package tool

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// TestEncodeTOONGolden pins the direct encoder entry point: scalars, empty
// values, nested objects, key ordering, uniform-array tabular form, unicode
// and json.Number precision all compared against complete expected strings.
func TestEncodeTOONGolden(t *testing.T) {
	tests := []struct {
		name string
		in   any
		want string
	}{
		{
			name: "nil renders as null",
			in:   nil,
			want: "null",
		},
		{
			name: "bool renders bare",
			in:   true,
			want: "true",
		},
		{
			name: "plain string renders bare",
			in:   "plain",
			want: "plain",
		},
		{
			name: "large json.Number keeps every digit",
			in:   json.Number("9007199254740993"),
			want: "9007199254740993",
		},
		{
			name: "empty object encodes to the empty document",
			in:   map[string]any{},
			want: "",
		},
		{
			name: "empty array",
			in:   []any{},
			want: "[]",
		},
		{
			name: "nested object sorts keys, indents and leaves unicode unescaped",
			in: map[string]any{
				"outer": map[string]any{
					"text":    "你好",
					"enabled": true,
					"missing": nil,
				},
			},
			want: "outer:\n  enabled: true\n  missing: null\n  text: 你好",
		},
		{
			name: "uniform object array becomes tabular",
			in: []any{
				map[string]any{"id": json.Number("1"), "name": "first"},
				map[string]any{"id": json.Number("2"), "name": "第二"},
			},
			want: "[2]{id,name}:\n  1,first\n  2,第二",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := EncodeTOON(tt.in); got != tt.want {
				t.Fatalf("EncodeTOON(%#v) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// TestEncodeTOONFormsGolden pins every array and object form branch: inline,
// keyed-tabular, single/homogeneous-object list fallbacks and nested list
// items whose first line carries the array marker.
func TestEncodeTOONFormsGolden(t *testing.T) {
	tests := []struct {
		name string
		in   any
		want string
	}{
		{
			name: "non-empty primitive inline array",
			in:   []any{"alpha", json.Number("2"), true, nil},
			want: "[4]: alpha,2,true,null",
		},
		{
			name: "keyed tabular object",
			in: map[string]any{
				"alpha": map[string]any{"id": json.Number("1"), "name": "第一"},
				"beta":  map[string]any{"id": json.Number("2"), "name": "第二"},
			},
			want: "[2:]{id,name}:\n  alpha: 1,第一\n  beta: 2,第二",
		},
		{
			name: "single object array falls back to list",
			in:   []any{map[string]any{"id": json.Number("1"), "name": "only"}},
			want: "[1]:\n  - id: 1\n    name: only",
		},
		{
			name: "heterogeneous object array falls back to list",
			in: []any{
				map[string]any{"id": json.Number("1")},
				map[string]any{"id": json.Number("2"), "extra": true},
			},
			want: "[2]:\n  - id: 1\n  - extra: true\n    id: 2",
		},
		{
			name: "nested list items splice markers onto array and empty forms",
			in:   []any{[]any{json.Number("1"), json.Number("2")}, []any{}},
			want: "[2]:\n  - [2]: 1,2\n  - []",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := EncodeTOON(tt.in); got != tt.want {
				t.Fatalf("EncodeTOON(%#v) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// TestEncodeTOONQuotingGolden pins when a string value gets double quotes:
// literal-looking values, structural characters, padding, escapes, list-marker
// prefixes, the empty string and row-context commas.
func TestEncodeTOONQuotingGolden(t *testing.T) {
	tests := []struct {
		name string
		in   any
		want string
	}{
		{
			name: "numeric-looking string",
			in:   "123",
			want: `"123"`,
		},
		{
			name: "true-looking string",
			in:   "true",
			want: `"true"`,
		},
		{
			name: "false-looking string",
			in:   "false",
			want: `"false"`,
		},
		{
			name: "null-looking string",
			in:   "null",
			want: `"null"`,
		},
		{
			name: "empty-array-looking string",
			in:   "[]",
			want: `"[]"`,
		},
		{
			name: "dash string",
			in:   "-",
			want: `"-"`,
		},
		{
			name: "colon string",
			in:   "a:b",
			want: `"a:b"`,
		},
		{
			name: "bracket string",
			in:   "[x]",
			want: `"[x]"`,
		},
		{
			name: "padded string keeps spaces inside quotes",
			in:   " padded ",
			want: `" padded "`,
		},
		{
			name: "newline string is escaped",
			in:   "line\nbreak",
			want: `"line\nbreak"`,
		},
		{
			name: "list-marker prefix string",
			in:   "- list",
			want: `"- list"`,
		},
		{
			name: "empty string",
			in:   "",
			want: `""`,
		},
		{
			name: "root scalar comma stays bare",
			in:   "comma,here",
			want: "comma,here",
		},
		{
			name: "inline row comma is quoted",
			in:   []any{"comma,here"},
			want: `[1]: "comma,here"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := EncodeTOON(tt.in); got != tt.want {
				t.Fatalf("EncodeTOON(%#v) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// toonUniformRowsJSON builds a JSON array of same-shape issue rows, the kind
// of payload MCP servers return. Map keys are marshalled in sorted order, so
// the golden expectation stays deterministic.
func toonUniformRowsJSON(t *testing.T, n int) string {
	t.Helper()
	rows := make([]map[string]any, 0, n)
	for i := 0; i < n; i++ {
		rows = append(rows, map[string]any{
			"number": i + 1,
			"title":  "some issue title that is reasonably long",
			"state":  "open",
			"author": "octocat",
		})
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// TestJSONToTOONGolden pins the success side of the JSON entry point: complete
// output, (output, ok) pair, big-integer precision through UseNumber, unicode,
// row comma quoting and the guarantee that the result is actually smaller.
func TestJSONToTOONGolden(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "uniform array keeps big integer and quotes row comma",
			raw:  `[{"id":9007199254740993,"name":"张三"},{"id":2,"name":"server,west"}]`,
			want: "[2]{id,name}:\n  9007199254740993,张三\n  2,\"server,west\"",
		},
		{
			name: "nested object sorts keys and leaves unicode bare",
			raw:  `{"outer":{"text":"你好","enabled":true,"missing":null}}`,
			want: "outer:\n  enabled: true\n  missing: null\n  text: 你好",
		},
		{
			name: "repeated uniform rows compress",
			raw:  toonUniformRowsJSON(t, 5),
			want: "[5]{author,number,state,title}:\n" +
				"  octocat,1,open,some issue title that is reasonably long\n" +
				"  octocat,2,open,some issue title that is reasonably long\n" +
				"  octocat,3,open,some issue title that is reasonably long\n" +
				"  octocat,4,open,some issue title that is reasonably long\n" +
				"  octocat,5,open,some issue title that is reasonably long",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := JSONToTOON(tt.raw)
			if !ok || got != tt.want {
				t.Fatalf("JSONToTOON(%q) = %q, %v; want %q, true", tt.raw, got, ok, tt.want)
			}
			if len(got) >= len(strings.TrimSpace(tt.raw)) {
				t.Fatalf("JSONToTOON(%q) not smaller: %d >= %d", tt.raw, len(got), len(strings.TrimSpace(tt.raw)))
			}
		})
	}
}

// TestJSONToTOONFailsOpen pins every reason JSONToTOON gives up: the caller
// must get ok=false and the exact original bytes back, including any leading
// or trailing whitespace.
func TestJSONToTOONFailsOpen(t *testing.T) {
	tests := []struct {
		name string
		raw  string
	}{
		{
			name: "empty input",
			raw:  "",
		},
		{
			name: "whitespace only is returned verbatim",
			raw:  " \n\t",
		},
		{
			name: "scalar true is outside the object/array surface",
			raw:  "true",
		},
		{
			name: "padded scalar one is returned verbatim",
			raw:  " 1 ",
		},
		{
			name: "not JSON",
			raw:  "{not json",
		},
		{
			name: "trailing second document",
			raw:  `{"a":1} {"b":2}`,
		},
		{
			name: "empty object encodes to nothing",
			raw:  "{}",
		},
		{
			name: "padded empty object keeps raw whitespace",
			raw:  "  {}  ",
		},
		{
			name: "TOON would be larger",
			raw:  "[1]",
		},
		{
			name: "padded TOON-larger input keeps raw whitespace",
			raw:  " \n[1]\n",
		},
		{
			name: "TOON would be the same size",
			raw:  "[]",
		},
		{
			name: "malformed nested JSON",
			raw:  `{"a":[1,}`,
		},
		{
			name: "lone opening bracket",
			raw:  "[",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := JSONToTOON(tt.raw)
			if ok {
				t.Fatalf("JSONToTOON(%q) ok = true, want false (out=%q)", tt.raw, got)
			}
			if got != tt.raw {
				t.Fatalf("JSONToTOON(%q) = %q, want the original raw bytes", tt.raw, got)
			}
		})
	}
}

// TestParseTOMLDocumentGolden pins the documented TOML subset end to end:
// comments, scalar forms and their Go types, quoted headers, unicode, arrays
// with inline tables, arrays of tables, all four string forms and the empty
// and comment-only inputs.
func TestParseTOMLDocumentGolden(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want map[string]any
	}{
		{
			name: "documented subset",
			src: `title = "演示" # trailing comment
enabled = true
count = 9007199254740993
ratio = 1.25
[projects."/path/含中文"]
servers = ["one", { name = "two", enabled = false }]
[[tests."browser@openai-bundled"]]
name = "first"
[[tests."browser@openai-bundled"]]
name = 'literal'
`,
			want: map[string]any{
				"title":   "演示",
				"enabled": true,
				"count":   int64(9007199254740993),
				"ratio":   float64(1.25),
				"projects": map[string]any{
					"/path/含中文": map[string]any{
						"servers": []any{
							"one",
							map[string]any{"name": "two", "enabled": false},
						},
					},
				},
				"tests": map[string]any{
					"browser@openai-bundled": []any{
						map[string]any{"name": "first"},
						map[string]any{"name": "literal"},
					},
				},
			},
		},
		{
			name: "four string forms and escapes",
			src: `basic = "line1\nline2\tend \u4f60 \"q\""
literal = 'raw\n stays'
multi_basic = """
first
second"""
multi_literal = '''
alpha
beta'''
`,
			want: map[string]any{
				"basic":         "line1\nline2\tend 你 \"q\"",
				"literal":       `raw\n stays`,
				"multi_basic":   "first\nsecond",
				"multi_literal": "alpha\nbeta",
			},
		},
		{
			name: "empty input",
			src:  "",
			want: map[string]any{},
		},
		{
			name: "comment-only input",
			src:  "# just a comment\n  # another line\n",
			want: map[string]any{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc, err := ParseTOMLDocument(tt.src)
			if err != nil {
				t.Fatalf("ParseTOMLDocument() error = %v", err)
			}
			if doc == nil {
				t.Fatal("ParseTOMLDocument() = nil, want non-nil document")
			}
			if !reflect.DeepEqual(doc, tt.want) {
				t.Fatalf("ParseTOMLDocument() =\n%#v\nwant\n%#v", doc, tt.want)
			}
		})
	}
}

// TestParseTOMLDocumentRejectsMalformedInput pins the error side of the TOML
// parser: every malformed input returns an error and a nil document, so no
// caller can mistake partial output for a parsed file.
func TestParseTOMLDocumentRejectsMalformedInput(t *testing.T) {
	tests := []struct {
		name string
		src  string
	}{
		{
			name: "unterminated table header",
			src:  "[unterminated",
		},
		{
			name: "malformed array-of-tables header",
			src:  "[[tests.\"x\"]\nname = \"a\"\n",
		},
		{
			name: "missing equals sign",
			src:  "just_a_key\n",
		},
		{
			name: "unsupported scalar",
			src:  "when = 2026-12-18T00:00:00Z\n",
		},
		{
			name: "unterminated string",
			src:  "name = \"unterminated",
		},
		{
			name: "unterminated array",
			src:  "list = [1, 2",
		},
		{
			name: "unterminated inline table",
			src:  "server = { name = \"x\"",
		},
		{
			name: "table header conflicts with value",
			src:  "a = 1\n[a]\nb = 2\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc, err := ParseTOMLDocument(tt.src)
			if err == nil {
				t.Fatalf("ParseTOMLDocument(%q) error = nil, want non-nil", tt.src)
			}
			if doc != nil {
				t.Fatalf("ParseTOMLDocument(%q) = %#v, want nil document alongside error", tt.src, doc)
			}
		})
	}
}
