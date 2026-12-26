// Package contracts exposes v1 wire types and side-effect-free manifest validation.
package contracts

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"sync"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"
)

//go:embed service.schema.json
var serviceSchema []byte

const maxBytes = 64 << 10

var compileSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	const uri = "https://hos.dev/v1/service.schema.json"
	var doc any
	if err := json.Unmarshal(serviceSchema, &doc); err != nil {
		return nil, err
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource(uri, doc); err != nil {
		return nil, err
	}
	return compiler.Compile(uri)
})

var decimal = regexp.MustCompile(`^[+-]?(0|[1-9][0-9]*)$`)

// Reject ambiguous YAML before decoding into a Go value. Never follow an alias.
func safe(node *yaml.Node, depth int) bool {
	if depth > 16 || node.Kind == yaml.AliasNode || node.Anchor != "" ||
		node.Style&yaml.TaggedStyle != 0 || node.Tag == "!!merge" || node.Tag == "!!float" {
		return false
	}
	if node.Tag == "!!int" && !decimal.MatchString(node.Value) {
		return false
	}
	// In YAML 1.2 core schema plain timestamps are strings.
	if node.Tag == "!!timestamp" {
		node.Tag = "!!str"
	}
	if node.Kind == yaml.MappingNode {
		seen := make(map[string]bool)
		for i := 0; i < len(node.Content); i += 2 {
			key := node.Content[i]
			if key.Tag != "!!str" || seen[key.Value] {
				return false
			}
			seen[key.Value] = true
		}
	}
	for _, child := range node.Content {
		if !safe(child, depth+1) {
			return false
		}
	}
	return true
}

// Manifest is a validated worker, job, or managed adapter declaration.
type Manifest interface{ manifest() }

func (*Worker) manifest()  {}
func (*Job) manifest()     {}
func (*Managed) manifest() {}

// ParseManifest validates one local document. It never resolves paths, reads
// credentials, contacts adapters, executes commands, or echoes input on failure.
func ParseManifest(r io.Reader) (Manifest, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil || len(raw) > maxBytes || !utf8.Valid(raw) {
		return nil, errors.New("INVALID_INPUT")
	}
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	var tree yaml.Node
	if decoder.Decode(&tree) != nil || !safe(&tree, 0) || decoder.Decode(new(yaml.Node)) != io.EOF {
		return nil, errors.New("INVALID_YAML")
	}
	var fields map[string]any
	if tree.Decode(&fields) != nil {
		return nil, errors.New("INVALID_MAPPING")
	}
	schema, err := compileSchema()
	if err != nil {
		return nil, errors.New("SCHEMA_UNAVAILABLE")
	}
	if schema.Validate(fields) != nil {
		return nil, errors.New("INVALID_MANIFEST")
	}
	deps, _ := fields["dependsOn"].([]any)
	for _, dep := range deps {
		if dep == fields["id"] {
			return nil, errors.New("SELF_DEPENDENCY")
		}
	}
	var out Manifest
	switch fields["kind"] {
	case "worker":
		out = new(Worker)
	case "job":
		out = new(Job)
	case "managed":
		out = new(Managed)
	default:
		return nil, errors.New("INVALID_KIND")
	}
	encoded, err := json.Marshal(fields)
	if err != nil || json.Unmarshal(encoded, out) != nil {
		return nil, errors.New("INVALID_FIELDS")
	}
	return out, nil
}
