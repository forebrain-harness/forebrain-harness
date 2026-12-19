package config

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// TestFileSupportedKeysCoverFileRoot is the whitelist's guard (plan 207 §3.6):
// the keys the file editor accepts and the keys FileRoot decodes must be the
// same set, so a section added to one is a section added to the other.
func TestFileSupportedKeysCoverFileRoot(t *testing.T) {
	var leaves []string
	collectFileKeys("", reflect.TypeOf(FileRoot{}), &leaves)
	sort.Strings(leaves)

	declared := append([]string(nil), FileSupportedKeys()...)
	sort.Strings(declared)

	if !reflect.DeepEqual(leaves, declared) {
		t.Fatalf("FileRoot decodes %v, FileSupportedKeys names %v", leaves, declared)
	}
}

func collectFileKeys(path string, typ reflect.Type, out *[]string) {
	for typ.Kind() == reflect.Ptr {
		typ = typ.Elem()
	}
	switch typ.Kind() {
	case reflect.Struct:
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			if field.PkgPath != "" {
				continue
			}
			name := strings.Split(field.Tag.Get("yaml"), ",")[0]
			if name == "" || name == "-" {
				continue
			}
			next := name
			if path != "" {
				next = path + "." + name
			}
			collectFileKeys(next, field.Type, out)
		}
	default:
		*out = append(*out, path)
	}
}

// TestFileRootIsTheWholeFile pins what forebrain.yaml marshals to: the gateway
// and the credentials pointer, and nothing else. rewriteMinimalConfigFile and
// ensureStartupConfigFile both write this type, so this is the shape every
// entry point that creates the file produces.
func TestFileRootIsTheWholeFile(t *testing.T) {
	body, err := yaml.Marshal(FileRoot{})
	if err != nil {
		t.Fatal(err)
	}
	text := strings.TrimSpace(string(body))
	if text != "{}" {
		t.Fatalf("an empty FileRoot marshals to %q, want an empty mapping", text)
	}

	body, err = yaml.Marshal(FileRoot{
		Gateway: Gateway{
			HTTPAddr:       "127.0.0.1:6060",
			Auth:           GatewayAuth{Token: "${TOKEN}"},
			TrustedProxies: []string{"127.0.0.1", "10.0.0.0/8"},
		},
		Credentials: CredentialsSection{ChatGPT: "auth.json"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"http_addr: 127.0.0.1:6060", "token: ${TOKEN}", "chatgpt: auth.json", "trusted_proxies:", "- 127.0.0.1", "- 10.0.0.0/8"} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("FileRoot lost %q:\n%s", want, body)
		}
	}
}

// gateway.trusted_proxies survives a marshal-and-parse round trip through
// FileRoot: the entries the operator writes are the entries the loader hands
// to the gateway.
func TestFileRootCarriesTrustedProxies(t *testing.T) {
	in := FileRoot{Gateway: Gateway{TrustedProxies: []string{"127.0.0.1", "::1", "10.0.0.0/8", "2001:db8::/32"}}}
	body, err := yaml.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out FileRoot
	if err := yaml.Unmarshal(body, &out); err != nil {
		t.Fatalf("parse %s: %v", body, err)
	}
	if !reflect.DeepEqual(out.Gateway.TrustedProxies, in.Gateway.TrustedProxies) {
		t.Fatalf("trusted_proxies = %v, want %v", out.Gateway.TrustedProxies, in.Gateway.TrustedProxies)
	}
}

// TestFileDatabaseURL pins the one thing the file still decides about the
// state database (plan 209): where it is. The reader is what the three open
// paths call before any database exists, so it must answer from the file's own
// database section — and answer "" only when the file names nothing.
func TestFileDatabaseURL(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		return path
	}

	yamlPath := write("forebrain.yaml", "gateway:\n  http_addr: 127.0.0.1:6060\ndatabase:\n  url: postgres://fb:s3cret@pg.corp:5432/forebrain?sslmode=disable\n")
	if got, err := FileDatabaseURL(yamlPath); err != nil || got != "postgres://fb:s3cret@pg.corp:5432/forebrain?sslmode=disable" {
		t.Fatalf("FileDatabaseURL(yaml) = %q, %v", got, err)
	}
	jsonPath := write("forebrain.json", `{"database":{"url":"mysql://fb:pw@mysql.corp:3306/forebrain"}}`)
	if got, err := FileDatabaseURL(jsonPath); err != nil || got != "mysql://fb:pw@mysql.corp:3306/forebrain" {
		t.Fatalf("FileDatabaseURL(json) = %q, %v", got, err)
	}
	// No database section, or a blank url: SQLite, the default every install
	// that never configured one is in.
	plain := write("plain.yaml", "gateway:\n  http_addr: 127.0.0.1:6060\n")
	if got, err := FileDatabaseURL(plain); err != nil || got != "" {
		t.Fatalf("FileDatabaseURL(no database section) = %q, %v", got, err)
	}
	blank := write("blank.yaml", "database:\n  url: \"   \"\n")
	if got, err := FileDatabaseURL(blank); err != nil || got != "" {
		t.Fatalf("FileDatabaseURL(blank url) = %q, %v", got, err)
	}
	// A home with no file at all is the default too, not an error.
	if got, err := FileDatabaseURL(filepath.Join(dir, "missing.yaml")); err != nil || got != "" {
		t.Fatalf("FileDatabaseURL(missing file) = %q, %v", got, err)
	}
	// A file that exists but cannot be parsed is an error: answering "SQLite"
	// for a file that says postgres would open the wrong database.
	broken := write("broken.yaml", "database:\n\turl: [oops\n")
	if _, err := FileDatabaseURL(broken); err == nil {
		t.Fatal("a malformed configuration file read as no database url")
	}
}

// SetGatewayToken writes the token wherever the file stands: over the value
// already there, into a key with nothing after it, and into a file that has no
// such key yet — a hand-trimmed file must still be able to take a token. Every
// other line of the file stays as it was written.
func TestSetGatewayTokenWritesIntoAnyFileShape(t *testing.T) {
	cases := map[string]string{
		"a value to replace":  "# kept\ngateway:\n  http_addr: \"127.0.0.1:6060\"\n  auth:\n    token: ${SOME_NAME}\n",
		"a key with no value": "# kept\ngateway:\n  http_addr: \"127.0.0.1:6060\"\n  auth:\n    token:\n",
		"an empty auth":       "# kept\ngateway:\n  http_addr: \"127.0.0.1:6060\"\n  auth:\n",
		"no auth section":     "# kept\ngateway:\n  http_addr: \"127.0.0.1:6060\"\n",
		"no gateway section":  "# kept\ncredentials:\n  chatgpt: auth.json\n",
		"only a comment":      "# kept\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "forebrain.yaml")
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
			// A token that would read as a number has to stay a string.
			if err := SetGatewayToken(path, "0123"); err != nil {
				t.Fatalf("SetGatewayToken: %v", err)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			loaded, err := LoadPersisted(path)
			if err != nil {
				t.Fatalf("load:\n%s\n%v", raw, err)
			}
			if loaded.Gateway.Auth.Token != "0123" {
				t.Fatalf("token = %q, want 0123:\n%s", loaded.Gateway.Auth.Token, raw)
			}
			if !strings.Contains(string(raw), "# kept") {
				t.Fatalf("the rewrite dropped the file's comment:\n%s", raw)
			}
			if strings.Contains(body, "http_addr") && loaded.Gateway.HTTPAddr != "127.0.0.1:6060" {
				t.Fatalf("http_addr = %q:\n%s", loaded.Gateway.HTTPAddr, raw)
			}
		})
	}
}

// A gateway section that is not a mapping cannot take the key, and the file is
// left alone rather than rewritten into something else.
func TestSetGatewayTokenRefusesAGatewayThatIsNotAMapping(t *testing.T) {
	const body = "gateway:\n  - not\n  - a mapping\n"
	path := filepath.Join(t.TempDir(), "forebrain.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := SetGatewayToken(path, "tok"); err == nil {
		t.Fatal("SetGatewayToken = nil, want an error")
	}
	raw, _ := os.ReadFile(path)
	if string(raw) != body {
		t.Fatalf("the file was rewritten:\n%s", raw)
	}
}

// The one-time import reads a file-era forebrain.yaml past its supported keys,
// and tolerates a section whose value its own type cannot hold: a mistyped old
// section must not cost the install its startup. A duplicated mapping key is
// not that — it is a file no reader can answer for, and the YAML package
// reports it as the same error a wrong-typed section produces, so the tolerant
// decode would otherwise swallow it.
func TestLoadLegacyFileSectionsKeepsTypeToleranceAndRefusesDuplicateKeys(t *testing.T) {
	write := func(body string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "forebrain.yaml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		return path
	}

	// A number where a section's own type expects a mapping: skipped, and the
	// rest of the file still imports.
	mistyped := write("compact:\n  prompt: keep me\nagents: 7\ngateway:\n  http_addr: 127.0.0.1:6061\n")
	root, err := LoadLegacyFileSections(mistyped)
	if err != nil {
		t.Fatalf("a mistyped section was not tolerated: %v", err)
	}
	if root.Compact.Prompt != "keep me" || root.Gateway.HTTPAddr != "127.0.0.1:6061" {
		t.Fatalf("the import lost the sections it could read: %#v", root)
	}

	// A key written twice is refused, at the top level and inside a section.
	for name, body := range map[string]string{
		"top level":                 "gateway:\n  http_addr: 127.0.0.1:1\ngateway:\n  http_addr: 127.0.0.1:2\n",
		"inside a section":          "compact:\n  prompt: a\n  prompt: b\n",
		"inside an unknown section": "old_section:\n  keep: 1\n  keep: 2\n",
	} {
		t.Run("duplicate key "+name, func(t *testing.T) {
			if _, err := LoadLegacyFileSections(write(body)); err == nil {
				t.Fatalf("a duplicated key inside the %s was accepted", name)
			}
		})
	}

	// A merge key is not a duplicate, and an explicit key still wins over what
	// the merge brought in.
	merged := write("gateway:\n  <<: {http_addr: 127.0.0.1:1111}\n  http_addr: 127.0.0.1:2222\n")
	root, err = LoadLegacyFileSections(merged)
	if err != nil {
		t.Fatalf("a merged key was refused: %v", err)
	}
	if root.Gateway.HTTPAddr != "127.0.0.1:2222" {
		t.Fatalf("http_addr = %q, want the explicit key to win", root.Gateway.HTTPAddr)
	}

	// A file with no text at all is an empty configuration, not an error.
	root, err = LoadLegacyFileSections(write("# only a comment\n"))
	if err != nil {
		t.Fatalf("an empty file was refused: %v", err)
	}
	if root.Gateway.Auth.Token != "" || root.Credentials.ChatGPT != "" {
		t.Fatalf("an empty file produced a value: %#v", root)
	}
}
