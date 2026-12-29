package agent

import (
	"encoding/json"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/shared"
)

type action uint8

const (
	fieldSearch action = iota
	peopleContext
	personGet
	requestSearch
	inbox
	requestGet
	nextPage
	remember
	draftRequest
)

type toolSpec struct {
	name, description string
	action            action
	schema            *jsonschema.Schema
	resolved          *jsonschema.Resolved
}

type decision struct {
	readName string
	args     map[string]any
	proposal *Proposal
	nextPage bool
}

type queryArgs struct {
	Query string `json:"query"`
}
type personArgs struct {
	PersonID string `json:"person_id"`
}
type peopleArgs struct {
	PersonIDs []string `json:"person_ids"`
}
type requestArgs struct {
	RequestID string `json:"request_id"`
}
type rememberArgs struct {
	Content string `json:"content"`
}
type draftArgs struct {
	Title       string `json:"title"`
	Description string `json:"description"`
}

func newTools() ([]toolSpec, error) {
	text := func(n int) *jsonschema.Schema {
		return &jsonschema.Schema{Type: "string", MinLength: intPtr(1), MaxLength: intPtr(n), Pattern: `\S`}
	}
	object := func(props map[string]*jsonschema.Schema) *jsonschema.Schema {
		required := make([]string, 0, len(props))
		// Sort explicitly so the wire schema and tests stay deterministic.
		for _, key := range []string{"query", "person_ids", "person_id", "request_id", "content", "title", "description"} {
			if _, ok := props[key]; ok {
				required = append(required, key)
			}
		}
		return &jsonschema.Schema{Type: "object", Properties: props, Required: required, AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}}}
	}
	title := text(60)
	title.MinLength = intPtr(3)
	specs := []toolSpec{
		{name: "tentura_field_search", description: "Search visible Field people, Requests and posts.", action: fieldSearch, schema: object(map[string]*jsonschema.Schema{"query": text(100)})},
		{name: "tentura_people_context", description: "Read the authenticated user's trust signals and shared work for selected people.", action: peopleContext, schema: object(map[string]*jsonschema.Schema{"person_ids": {Type: "array", Items: text(128), MinItems: intPtr(1), MaxItems: intPtr(100)}})},
		{name: "tentura_person_get", description: "Read a visible person on the authenticated user's map.", action: personGet, schema: object(map[string]*jsonschema.Schema{"person_id": text(128)})},
		{name: "tentura_request_search", description: "Search the authenticated user's Requests and drafts by text.", action: requestSearch, schema: object(map[string]*jsonschema.Schema{"query": text(100)})},
		{name: "tentura_inbox", description: "Read Requests needing the authenticated user's response. No arguments.", action: inbox, schema: object(map[string]*jsonschema.Schema{})},
		{name: "tentura_request_get", description: "Read a Request the authenticated user is authorized to see.", action: requestGet, schema: object(map[string]*jsonschema.Schema{"request_id": text(128)})},
		{name: "next_page", description: "Read the next page of the latest search or inbox read in this turn, only when has_more is true. No arguments.", action: nextPage, schema: object(map[string]*jsonschema.Schema{})},
		{name: "remember", description: "Propose remembering content explicitly requested by the user. Requires application approval; does not store it.", action: remember, schema: object(map[string]*jsonschema.Schema{"content": text(1024)})},
		{name: "draft_request", description: "Propose a Request draft requested by the user. Requires application approval; does not publish it.", action: draftRequest, schema: object(map[string]*jsonschema.Schema{"title": title, "description": text(2048)})},
	}
	for i := range specs {
		resolved, err := specs[i].schema.Resolve(nil)
		if err != nil {
			return nil, err
		}
		specs[i].resolved = resolved
	}
	return specs, nil
}

func intPtr(n int) *int { return &n }

func (a *Agent) toolParams() []openai.ChatCompletionToolUnionParam {
	tools := make([]openai.ChatCompletionToolUnionParam, 0, len(a.tools))
	for _, s := range a.tools {
		raw, _ := json.Marshal(s.schema)
		var params shared.FunctionParameters
		_ = json.Unmarshal(raw, &params)
		// JSON Schema false is canonical for the OpenAI strict subset.
		params["additionalProperties"] = false
		params["required"] = s.schema.Required
		if _, ok := params["properties"]; !ok {
			params["properties"] = map[string]any{}
		}
		tools = append(tools, openai.ChatCompletionToolUnionParam{OfFunction: &openai.ChatCompletionFunctionToolParam{Function: shared.FunctionDefinitionParam{Name: s.name, Description: openai.String(s.description), Strict: openai.Bool(true), Parameters: params}}})
	}
	return tools
}

// gate resolves model output into a closed set of typed actions. It never uses a
// model-supplied name as a callback destination and never grants write authority.
func (a *Agent) gate(name, args string) (decision, error) {
	if len(args) > maxArgumentBytes || !utf8.ValidString(args) {
		return decision{}, errTool
	}
	var spec *toolSpec
	for i := range a.tools {
		if a.tools[i].name == name {
			spec = &a.tools[i]
			break
		}
	}
	if spec == nil {
		return decision{}, errTool
	}
	value, err := strictObject(args)
	if err != nil || spec.resolved.Validate(value) != nil {
		return decision{}, errTool
	}
	// Match the server's Unicode-aware trim checks as well as schema lengths.
	for _, v := range value {
		if !nonblank(v) {
			return decision{}, errTool
		}
	}
	// Schema validation is mandatory, then decode to the exact action type. Only
	// fields from that type are forwarded, not the original untrusted map.
	switch spec.action {
	case fieldSearch, requestSearch:
		var v queryArgs
		if json.Unmarshal([]byte(args), &v) != nil {
			return decision{}, errTool
		}
		dest := "tentura_field_search"
		if spec.action == requestSearch {
			dest = "tentura_request_search"
		}
		return decision{readName: dest, args: map[string]any{"query": v.Query, "limit": readPageLimit}}, nil
	case peopleContext:
		var v peopleArgs
		if json.Unmarshal([]byte(args), &v) != nil {
			return decision{}, errTool
		}
		return decision{readName: "tentura_people_context", args: map[string]any{"person_ids": v.PersonIDs}}, nil
	case personGet:
		var v personArgs
		if json.Unmarshal([]byte(args), &v) != nil {
			return decision{}, errTool
		}
		return decision{readName: "tentura_person_get", args: map[string]any{"person_id": v.PersonID}}, nil
	case requestGet:
		var v requestArgs
		if json.Unmarshal([]byte(args), &v) != nil {
			return decision{}, errTool
		}
		return decision{readName: "tentura_request_get", args: map[string]any{"request_id": v.RequestID}}, nil
	case inbox:
		// The server's _inboxRead requires request_id OR status, despite no schema
		// requiredFields. Model-facing inbox() has a fixed, non-model-selectable view.
		return decision{readName: "tentura_inbox", args: map[string]any{"status": "needsMe", "limit": readPageLimit}}, nil
	case nextPage:
		return decision{nextPage: true}, nil
	case remember:
		var v rememberArgs
		if json.Unmarshal([]byte(args), &v) != nil {
			return decision{}, errTool
		}
		return decision{proposal: &Proposal{Kind: "remember", Content: v.Content}}, nil
	case draftRequest:
		var v draftArgs
		if json.Unmarshal([]byte(args), &v) != nil {
			return decision{}, errTool
		}
		return decision{proposal: &Proposal{Kind: "draft_request", Title: v.Title, Description: v.Description}}, nil
	default:
		return decision{}, errTool
	}
}

// strictObject rejects duplicate keys, trailing JSON and non-object input before
// schema validation. Allowed argument values are only strings or string arrays,
// so nested objects cannot pass any tool's schema.
func strictObject(raw string) (map[string]any, error) {
	d := json.NewDecoder(strings.NewReader(raw))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return nil, errTool
	}
	obj := make(map[string]any)
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return nil, errTool
		}
		k, ok := key.(string)
		if !ok {
			return nil, errTool
		}
		if _, exists := obj[k]; exists {
			return nil, errTool
		}
		var value any
		if d.Decode(&value) != nil {
			return nil, errTool
		}
		obj[k] = value
	}
	if _, err := d.Token(); err != nil {
		return nil, errTool
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errTool
	}
	return obj, nil
}

// Schema validation has already limited values to strings and string arrays.
func nonblank(value any) bool {
	switch v := value.(type) {
	case string:
		return strings.TrimSpace(v) != ""
	case []any:
		for _, item := range v {
			if !nonblank(item) {
				return false
			}
		}
		return true
	default:
		return false
	}
}
