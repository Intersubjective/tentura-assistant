// Package catalog validates Tentura's per-grant MCP tools. Never share a list
// between users: tools/list itself is filtered by the current OAuth grant.
package catalog

import (
	"encoding/json"
	"errors"
	"regexp"
	"sync"

	schema "github.com/santhosh-tekuri/jsonschema/v6"
)

type Tool struct {
	Name, Title, Description, Kind string
	Scopes                         []string
	Input                          map[string]any `json:"inputSchema"`
	Annotations                    struct {
		ReadOnly    bool `json:"readOnlyHint"`
		Destructive bool `json:"destructiveHint"`
	}
	validator func() (*schema.Schema, error)
}

type List map[string]*Tool

var validName = regexp.MustCompile(`^tentura_[a-z0-9_]{1,56}$`)
var ErrInvalid = errors.New("invalid MCP schema or arguments")

type noExternalRefs struct{}

func (noExternalRefs) Load(string) (any, error) { return nil, ErrInvalid }

func New(tools []*Tool) (List, error) {
	out := List{}
	for _, t := range tools {
		if t == nil || !validName.MatchString(t.Name) || out[t.Name] != nil || t.Input["type"] != "object" {
			return nil, ErrInvalid
		}
		t.validator = sync.OnceValues(func() (*schema.Schema, error) {
			c := schema.NewCompiler()
			c.UseLoader(noExternalRefs{})
			c.AssertFormat()
			const url = "https://schema.invalid/input.json"
			if err := c.AddResource(url, t.Input); err != nil {
				return nil, err
			}
			return c.Compile(url)
		})
		out[t.Name] = t
	}
	return out, nil
}
func (t *Tool) Read() bool {
	return t != nil && t.Annotations.ReadOnly && !t.Annotations.Destructive && t.Kind != "destructive"
}
func (t *Tool) Valid(args map[string]any) bool {
	if t == nil || args == nil {
		return false
	}
	s, err := t.validator()
	if err != nil {
		return false
	}
	// App-owned values (e.g. []string and int) also need JSON types.
	raw, err := json.Marshal(args)
	var v any
	return err == nil && json.Unmarshal(raw, &v) == nil && s.Validate(v) == nil
}
func (t *Tool) Has(key string) bool {
	props, _ := t.Input["properties"].(map[string]any)
	return props[key] != nil
}
