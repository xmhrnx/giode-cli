package gox

import (
	_ "embed"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// Schema describes Giode's styles: each field of giode.Styles, the kind
// of value it takes and, for enums, the values. Giode ships it as
// ui/styles/schema.json, made from its source, so it matches the
// project's Giode version.
type Schema struct {
	Version int            `json:"version"`
	Fields  []SchemaField  `json:"fields"`
	byName  map[string]int // index into Fields
}

// SchemaField is one field of giode.Styles.
type SchemaField struct {
	Name   string        `json:"name"`
	Doc    string        `json:"doc"`
	Type   string        `json:"type"`
	Kind   string        `json:"kind"`
	Values []SchemaValue `json:"values"`
}

// SchemaValue is one value an enum field takes.
type SchemaValue struct {
	Value string `json:"value"`
	Doc   string `json:"doc"`
}

// builtin is a copy of Giode's schema.json, for projects whose Giode
// doesn't ship one (or can't be found).
//
//go:embed schema.json
var builtin []byte

var builtinOnce = sync.OnceValue(func() *Schema {
	s, err := ParseSchema(builtin)
	if err != nil {
		panic("gox: the built-in schema: " + err.Error())
	}
	return s
})

func builtinSchema() *Schema { return builtinOnce() }

// ParseSchema reads a schema.json.
func ParseSchema(b []byte) (*Schema, error) {
	var s Schema
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	s.byName = map[string]int{}
	for i, f := range s.Fields {
		s.byName[f.Name] = i
	}
	return &s, nil
}

// Field returns the named field.
func (s *Schema) Field(name string) (*SchemaField, bool) {
	i, ok := s.byName[name]
	if !ok {
		return nil, false
	}
	return &s.Fields[i], true
}

// LoadSchema returns the schema of the Giode version the module in dir
// uses, or the built-in one when that has none or go can't say.
func LoadSchema(dir string) *Schema {
	cmd := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", giodePath)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err == nil {
		if d := strings.TrimSpace(string(out)); d != "" {
			if b, err := os.ReadFile(filepath.Join(d, "ui", "styles", "schema.json")); err == nil {
				if s, err := ParseSchema(b); err == nil {
					return s
				}
			}
		}
	}
	return builtinSchema()
}
