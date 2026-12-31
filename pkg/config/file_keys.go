// What forebrain.yaml may carry (plan 207 §3.6, owner ruling 191 §8.25).
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

// FileRoot is the whole of forebrain.yaml: the three startup sections. The
// gateway binds before a state database may exist, so its address and token
// live in the file; the credentials pointer stays a file concern because it
// names where a login file lives. The database section names where the state
// database itself is, which is the one thing that cannot be stored in it
// (plan 209).
//
// Everything else is stored in fb_config and read from there. The file is
// parsed into this type rather than into Root, so a key the file still carries
// is ignored — the way the owner ruling says a non-supported key must be —
// instead of leaking into the runtime configuration, and so a stored section
// written with the wrong type in the file cannot fail the startup.
type FileRoot struct {
	Gateway     Gateway            `yaml:"gateway,omitempty" json:"gateway,omitempty"`
	Credentials CredentialsSection `yaml:"credentials,omitempty" json:"credentials,omitempty"`
	Database    DatabaseSection    `yaml:"database,omitempty" json:"database,omitempty"`
}

// DatabaseSection is where the state database lives (plan 209, design §2.1).
// An empty URL is the default: the SQLite file under the home's state
// directory. Otherwise the URL's scheme picks the engine — mysql:// for MySQL
// 8.0 or later, postgres:// or postgresql:// for PostgreSQL 14 or later.
type DatabaseSection struct {
	URL string `yaml:"url,omitempty" json:"url,omitempty"`
	// SingleProcess opts into the single-process SQLite shape (plan 649 form A):
	// gateway startup refuses to open the database while any other live owner
	// (same host included, terminals included) holds a lease row. Default false
	// keeps baseline multi-process/single-host behavior byte-for-byte.
	SingleProcess *bool `yaml:"single_process,omitempty" json:"single_process,omitempty"`
}

// EffectiveSingleProcess resolves database.single_process (default false).
func (d DatabaseSection) EffectiveSingleProcess() bool {
	return boolValue(d.SingleProcess, false)
}

// FileSupportedKeys names every key forebrain.yaml may carry, as the dotted
// path a reader sees in the file. The configuration-file editor uses it to flag
// a key the file does not support, and this list is its single source: a plan
// that gives the file a new section (the multi-database plan's database
// section) adds it here and in FileRoot, and TestFileSupportedKeysCoverFileRoot
// keeps the two agreeing.
func FileSupportedKeys() []string {
	return []string{
		"gateway.http_addr",
		"gateway.auth.token",
		"gateway.trusted_proxies",
		"gateway.agent_ws_enabled",
		"gateway.agent_ws_path",
		"credentials.chatgpt",
		"database.url",
		"database.single_process",
	}
}

// FileDatabaseURL reads the state database URL the configuration file names,
// or "" when it names none (no file, no database section, no url) — which is
// the SQLite default. It reads only this section, and it reads it before any
// database is open, so it must not depend on Root or the composed
// configuration: the URL is where the database is, not something stored in it
// (plan 209, design §2.1).
//
// An unreadable file is an error rather than an empty URL: answering "SQLite"
// for a file that says "postgres://…" but has a typo would open the wrong
// database and look like data loss.
func FileDatabaseURL(path string) (string, error) {
	db, err := FileDatabaseSection(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(db.URL), nil
}

// FileDatabaseSingleProcess reads database.single_process from forebrain.yaml
// before the database is opened (same startup-only file concern as database.url).
func FileDatabaseSingleProcess(path string) (bool, error) {
	db, err := FileDatabaseSection(path)
	if err != nil {
		return false, err
	}
	return db.EffectiveSingleProcess(), nil
}

// FileDatabaseSection reads the whole supported database section from
// forebrain.yaml without depending on Root or the composed configuration.
func FileDatabaseSection(path string) (DatabaseSection, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return DatabaseSection{}, nil
		}
		return DatabaseSection{}, err
	}
	var file FileRoot
	switch strings.ToLower(filepath.Ext(path)) {
	case ".yaml", ".yml":
		if err := yaml.Unmarshal(b, &file); err != nil {
			return DatabaseSection{}, err
		}
	case ".json":
		if err := json.Unmarshal(b, &file); err != nil {
			return DatabaseSection{}, err
		}
	default:
		if err := json.Unmarshal(b, &file); err != nil {
			if yamlErr := yaml.Unmarshal(b, &file); yamlErr != nil {
				return DatabaseSection{}, err
			}
		}
	}
	return file.Database, nil
}

// LoadLegacyFileSections reads the runtime sections a file-era forebrain.yaml
// still carries, for the one-time import (plan 207 §3.5, §3.6). It is the one
// reader that looks past the supported keys, because moving an old file's
// sections into the state database is what the import is for; every other
// reader — Load, LoadPersisted — sees FileRoot.
//
// It deliberately runs neither the plaintext-secret scan nor the loader's
// validation: such a file is exactly what the import retires, and the file is
// rewritten down to its supported keys before anything reads it as the
// runtime's configuration again. A section whose value its own type cannot hold
// is skipped — the rest of the file still imports, and a mistyped old section
// must not cost the install its startup.
func LoadLegacyFileSections(path string) (Root, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Root{}, err
	}
	// A duplicated mapping key is refused before the tolerant decode below can
	// mistake it for a mistyped field: the YAML package reports it as the same
	// *TypeError a wrong-typed section produces, and this reader skips those.
	// The check is the document's own structure, not the error text.
	if key, line, ok := duplicateMappingKey(b); ok {
		return Root{}, fmt.Errorf("%s: line %d: mapping key %q is defined twice", path, line, key)
	}
	var r Root
	// The YAML package reports a mistyped field as a *TypeError and keeps
	// decoding the others, which is the per-section tolerance this reader
	// wants; a syntax error is the file being unreadable and is reported.
	if err := yaml.Unmarshal(b, &r); err != nil {
		var typeErr *yaml.TypeError
		if !errors.As(err, &typeErr) {
			return Root{}, err
		}
	}
	normalize(&r)
	return r, nil
}

// duplicateMappingKey reports the first mapping key a document writes twice
// under the same mapping, and the line it was written on. It walks the parsed
// document rather than the decoded value so a key the configuration's own type
// does not name is still seen, and follows aliases so a merged document is
// covered too. A document that does not parse has no answer here: the decode
// below reports it.
func duplicateMappingKey(b []byte) (string, int, bool) {
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return "", 0, false
	}
	return duplicateMappingKeyIn(&doc, make(map[*yaml.Node]bool))
}

func duplicateMappingKeyIn(n *yaml.Node, visited map[*yaml.Node]bool) (string, int, bool) {
	if n == nil || visited[n] {
		return "", 0, false
	}
	visited[n] = true
	if n.Kind == yaml.MappingNode {
		seen := make(map[string]bool, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			key := n.Content[i]
			if key.Kind != yaml.ScalarNode {
				continue
			}
			if seen[key.Value] {
				return key.Value, key.Line, true
			}
			seen[key.Value] = true
		}
	}
	for _, child := range n.Content {
		if key, line, ok := duplicateMappingKeyIn(child, visited); ok {
			return key, line, ok
		}
	}
	return duplicateMappingKeyIn(n.Alias, visited)
}

// SetGatewayToken rewrites gateway.auth.token in the configuration file and
// changes nothing else. The gateway's token lives either in the process
// environment (a container supplies it there) or in this file (the home's own
// secret), and the one-time migration of a home that kept it in `.env` writes
// it here as plaintext, in a file only its owner can read (owner 2026-11-07,
// plan 268).
//
// A YAML file is edited as a document, not re-marshalled from Root: rewriting
// from the parsed configuration would drop the comments a hand-edited file
// carries and would rewrite every other key. A JSON file has neither comments
// nor unsupported keys, so it round-trips through FileRoot.
func SetGatewayToken(path, token string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if strings.ToLower(filepath.Ext(path)) == ".json" {
		var file FileRoot
		if err := json.Unmarshal(b, &file); err != nil {
			return err
		}
		file.Gateway.Auth.Token = token
		out, err := json.MarshalIndent(file, "", "  ")
		if err != nil {
			return err
		}
		return writeFileAtomic(path, append(out, '\n'), 0o600)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return err
	}
	// A file with no document in it — empty, or nothing but comments — has no
	// node to edit: the key is written under whatever text it holds, so the
	// comments stay.
	var lead []byte
	if doc.Kind == 0 {
		if lead = bytes.TrimRight(b, "\n"); len(lead) > 0 {
			lead = append(lead, '\n')
		}
		doc = yaml.Node{Kind: yaml.DocumentNode}
	}
	if !setMappingScalar(&doc, []string{"gateway", "auth", "token"}, token) {
		return fmt.Errorf("%s: gateway.auth.token cannot be written: gateway or gateway.auth holds something other than keys", path)
	}
	// Two-space indentation, the shape every file this code writes has: the
	// edit must not reindent the rest of a hand-edited file.
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	return writeFileAtomic(path, append(lead, out.Bytes()...), 0o600)
}

// setMappingScalar sets the scalar at a dotted key path of a YAML document,
// adding the keys the path names when the file does not carry them yet — a
// hand-trimmed file with no gateway section still has to be able to take a
// token. It reports false only when something on the path is in the way: a
// key that holds a list or a scalar where a mapping has to be. The value is
// written double-quoted so a token that happens to read as a number, a bool
// or an empty string stays the string it is.
func setMappingScalar(n *yaml.Node, path []string, value string) bool {
	if n == nil || len(path) == 0 {
		return false
	}
	if n.Kind == yaml.DocumentNode {
		if len(n.Content) == 0 {
			// An empty file, or one holding only comments: the document gets
			// the mapping the path is written into.
			n.Content = []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}
		}
		return setMappingScalar(n.Content[0], path, value)
	}
	if n.Kind != yaml.MappingNode {
		return false
	}
	scalar := func(target *yaml.Node) {
		target.Kind = yaml.ScalarNode
		target.Value = value
		target.Tag = "!!str"
		target.Style = yaml.DoubleQuotedStyle
		target.Content = nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value != path[0] {
			continue
		}
		target := n.Content[i+1]
		// `key:` with nothing after it parses as a null scalar; it is an
		// empty slot, not something in the way.
		empty := target.Kind == yaml.ScalarNode && target.Tag == "!!null"
		if len(path) > 1 {
			if empty {
				*target = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			}
			return setMappingScalar(target, path[1:], value)
		}
		if target.Kind != yaml.ScalarNode {
			return false
		}
		scalar(target)
		return true
	}
	key := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: path[0]}
	child := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	if len(path) == 1 {
		scalar(child)
	} else if !setMappingScalar(child, path[1:], value) {
		return false
	}
	n.Content = append(n.Content, key, child)
	return true
}
