// YAML/JSON marshalling helpers and string-list handling.
package config

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"go.yaml.in/yaml/v3"
)

// yamlLegacyBoolWords names the plain scalar spellings the YAML v2 package
// read as a boolean and the v3 package the code uses now reads as a string:
// the YAML 1.1 words.
// A free-form value (`params`, a language server's settings, a scanned
// configuration) has no type to decode against, so the word is what decides
// the value, and the answer v2 gave is the one users' files were written for.
var yamlLegacyBoolWords = map[string]bool{
	"y": true, "Y": true, "yes": true, "Yes": true, "YES": true,
	"on": true, "On": true, "ON": true,
	"n": false, "N": false, "no": false, "No": false, "NO": false,
	"off": false, "Off": false, "OFF": false,
}

// normalizeYAMLScalars rewrites the plain scalars v2 resolved as YAML 1.1
// booleans into the boolean v3 resolves, in place, so the value a v2 decode
// produced for free-form configuration survives the migration. It walks the
// whole node tree — mapping keys as well as values, and aliases — because the
// key spellings reach the same JSON object and the same secret-scan key path.
//
// Only a plain, untagged `!!str` scalar is a candidate: a quoted scalar, a
// scalar carrying an explicit tag, and one v3 already resolved as an integer,
// float, timestamp or real boolean are left exactly as they are. The rest of
// the tree needs no help: `0o777` and timestamps decode to the same values
// under both, so there is no second compatibility rule here.
func normalizeYAMLScalars(n *yaml.Node) {
	normalizeYAMLScalarsInto(n, make(map[*yaml.Node]bool))
}

func normalizeYAMLScalarsInto(n *yaml.Node, visited map[*yaml.Node]bool) {
	if n == nil || visited[n] {
		return
	}
	visited[n] = true
	if n.Kind == yaml.ScalarNode && n.Style == 0 && n.Tag == "!!str" {
		if word, ok := yamlLegacyBoolWords[n.Value]; ok {
			n.Tag = "!!bool"
			if word {
				n.Value = "true"
			} else {
				n.Value = "false"
			}
		}
	}
	for _, child := range n.Content {
		normalizeYAMLScalarsInto(child, visited)
	}
	normalizeYAMLScalarsInto(n.Alias, visited)
}

// MarshalYAML renders the configuration in struct-declaration order. It walks
// Root's fields via reflection so newly added fields are always emitted. It
// deliberately writes zero-value sections too: their value-type boolean
// members can carry an explicit false, which must survive a Load/Save cycle.
//
// A section marked omitempty that carries nothing at all is skipped rather than
// written as `key: {}`. An empty mapping documents neither the setting nor its
// default, and Save materializes the defaults of every optional setting first,
// so a section that still renders empty genuinely has nothing to say.
func (r Root) MarshalYAML() (any, error) {
	v := reflect.ValueOf(r)
	t := v.Type()
	out := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		name, omitempty := yamlFieldName(field)
		if name == "-" {
			continue
		}
		fv := v.Field(i)
		if omitempty && rendersEmpty(fv.Interface()) {
			continue
		}
		value := &yaml.Node{}
		if err := value.Encode(fv.Interface()); err != nil {
			return nil, err
		}
		out.Content = append(out.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: name},
			value,
		)
	}
	return out, nil
}

// rendersEmpty reports whether value carries no configuration once encoded.
// It asks the encoder instead of inspecting the type so custom marshalers and
// omitempty on nested fields are accounted for.
func rendersEmpty(value any) bool {
	encoded, err := yaml.Marshal(value)
	if err != nil {
		return false
	}
	switch strings.TrimSpace(string(encoded)) {
	case "", "{}", "[]", "null", `""`:
		return true
	default:
		return false
	}
}

// yamlFieldName returns the yaml key for a struct field and whether it carries
// the omitempty option. A missing tag falls back to the lowercased field name,
// matching the YAML v2 package's default.
func yamlFieldName(field reflect.StructField) (string, bool) {
	tag := field.Tag.Get("yaml")
	if tag == "" {
		return strings.ToLower(field.Name), false
	}
	parts := strings.Split(tag, ",")
	name := parts[0]
	if name == "" {
		name = strings.ToLower(field.Name)
	}
	omitempty := false
	for _, opt := range parts[1:] {
		if opt == "omitempty" {
			omitempty = true
		}
	}
	return name, omitempty
}

type StringList []string

func (s *StringList) UnmarshalYAML(unmarshal func(interface{}) error) error {
	var single string
	if err := unmarshal(&single); err == nil {
		*s = normalizeModelStringList([]string{single})
		return nil
	}
	var many []string
	if err := unmarshal(&many); err != nil {
		return err
	}
	*s = normalizeModelStringList(many)
	return nil
}

func (s *StringList) UnmarshalJSON(data []byte) error {
	var single string
	if err := json.Unmarshal(data, &single); err == nil {
		*s = normalizeModelStringList([]string{single})
		return nil
	}
	var many []string
	if err := json.Unmarshal(data, &many); err != nil {
		return err
	}
	*s = normalizeModelStringList(many)
	return nil
}

func (s *StringList) UnmarshalYAMLNode(n *yaml.Node) error {
	if n == nil {
		*s = nil
		return nil
	}
	switch n.Kind {
	case yaml.ScalarNode:
		var single string
		if err := n.Decode(&single); err != nil {
			return err
		}
		*s = normalizeModelStringList([]string{single})
		return nil
	case yaml.SequenceNode:
		many := make([]string, 0, len(n.Content))
		for _, child := range n.Content {
			var item string
			if err := child.Decode(&item); err != nil {
				return err
			}
			many = append(many, item)
		}
		*s = normalizeModelStringList(many)
		return nil
	default:
		return fmt.Errorf("model must be string or string array")
	}
}

func (s StringList) first() string {
	return s.First()
}

func (s StringList) First() string {
	if len(s) == 0 {
		return ""
	}
	return strings.TrimSpace(s[0])
}

func normalizeModelStringList(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			out = append(out, value)
		}
	}
	return out
}
