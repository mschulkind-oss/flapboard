package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// yamlKnownKeys returns the top-level mapping keys yaml.Marshal emits for the struct type of v.
// Keys come from yaml tags (field name lowercased when untagged); "-" fields are excluded.
func yamlKnownKeys(v any) map[string]bool {
	keys := map[string]bool{}
	t := reflect.TypeOf(v)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return keys
	}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		tag := f.Tag.Get("yaml")
		if tag == "-" {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		if name == "" {
			name = strings.ToLower(f.Name)
		}
		keys[name] = true
	}
	return keys
}

// unknownTopLevelYAML returns the top-level mapping entries of raw whose keys are not in known,
// detached so they can be re-emitted verbatim. Empty or null documents carry no unknown keys.
// Malformed YAML, a non-mapping root, or a non-scalar key fails closed.
func unknownTopLevelYAML(raw []byte, known map[string]bool) (map[string]yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if doc.Kind == 0 {
		return nil, nil
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil, errors.New("unexpected YAML document structure")
	}
	root, err := derefYAMLNode(doc.Content[0])
	if err != nil {
		return nil, err
	}
	if root.Kind == yaml.ScalarNode && root.Tag == "!!null" {
		return nil, nil
	}
	if root.Kind != yaml.MappingNode {
		return nil, errors.New("top-level YAML value must be a mapping")
	}
	var out map[string]yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		k, v := root.Content[i], root.Content[i+1]
		if k.Kind != yaml.ScalarNode {
			return nil, errors.New("non-scalar top-level key")
		}
		if known[k.Value] {
			continue
		}
		d, err := detachYAMLNode(v, nil)
		if err != nil {
			return nil, fmt.Errorf("unknown key %q: %w", k.Value, err)
		}
		if out == nil {
			out = map[string]yaml.Node{}
		}
		out[k.Value] = *d
	}
	return out, nil
}

// unknownTopLevelYAMLFile reads path and returns its unknown top-level keys. A missing file has none.
func unknownTopLevelYAMLFile(path string, known map[string]bool) (map[string]yaml.Node, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	u, err := unknownTopLevelYAML(raw, known)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return u, nil
}

// marshalYAMLPreserving renders v canonically and appends the preserved unknown top-level keys
// (sorted). Keys that v models always come from the typed value, never from unknown.
func marshalYAMLPreserving(v any, unknown map[string]yaml.Node) ([]byte, error) {
	fm, err := yaml.Marshal(v)
	if err != nil {
		return nil, err
	}
	known := yamlKnownKeys(v)
	keys := make([]string, 0, len(unknown))
	for k := range unknown {
		if !known[k] {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return fm, nil
	}
	sort.Strings(keys)
	var doc yaml.Node
	if err := yaml.Unmarshal(fm, &doc); err != nil {
		return nil, err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("marshaled YAML is not a mapping")
	}
	m := doc.Content[0]
	for _, k := range keys {
		val := unknown[k]
		keyNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k}
		if k == "<<" {
			// A plain << would re-read as a merge key; quote it so it stays a literal key.
			keyNode.Style = yaml.DoubleQuotedStyle
		}
		m.Content = append(m.Content, keyNode, &val)
	}
	return yaml.Marshal(&doc)
}
