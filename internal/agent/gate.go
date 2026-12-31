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
	appendPhotos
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
	selected []string
	pageable bool
	// collect reads all pages at once (catalogue lists).
	collect bool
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
		{name: "draft_request", description: "Propose a Request (запрос) draft requested by the user. Never for a Post (пост): use post_draft. Requires application approval; does not publish it.", action: draftRequest, schema: object(map[string]*jsonschema.Schema{"title": title, "description": text(2048)})},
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
	if a.selection != nil {
		return a.selection.params(tools)
	}
	return tools
}

// gate resolves model output into a closed set of typed actions. It never uses a
// model-supplied name as a callback destination and never grants write authority.
func (a *Agent) gate(name, args string) (decision, error) {
	if len(args) > maxArgumentBytes || !utf8.ValidString(args) {
		return decision{}, errTool
	}
	if a.selection != nil && (name == "load_tools" || strings.HasPrefix(name, "tentura_")) {
		v, err := strictObject(args)
		if err != nil {
			return decision{}, errTool
		}
		return a.selection.gate(name, v)
	}
	spec := a.findTool(name)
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
	// Only exact typed fields, never the untrusted map, reach the callback.
	return typedDecision(spec.action, args)
}

func (a *Agent) findTool(name string) *toolSpec {
	for i := range a.tools {
		if a.tools[i].name == name {
			return &a.tools[i]
		}
	}
	return nil
}

func decodeDecision[T any](args string, build func(T) decision) (decision, error) {
	var value T
	if json.Unmarshal([]byte(args), &value) != nil {
		return decision{}, errTool
	}
	return build(value), nil
}

func typedDecision(kind action, args string) (decision, error) {
	switch kind {
	case nextPage:
		return decision{nextPage: true}, nil
	case remember:
		return decodeDecision(args, func(v rememberArgs) decision {
			return decision{proposal: &Proposal{Kind: "remember", Content: v.Content}}
		})
	case appendPhotos:
		return decodeDecision(args, func(v photoArgs) decision {
			return decision{proposal: &Proposal{Kind: "append_photos", RequestID: v.RequestID, Cover: v.Cover}}
		})
	case draftRequest:
		return decodeDecision(args, func(v draftArgs) decision {
			return decision{proposal: &Proposal{Kind: "draft_request", Title: v.Title, Description: v.Description}}
		})
	default:
		return readDecision(kind, args)
	}
}

func readDecision(kind action, args string) (decision, error) {
	switch kind {
	case fieldSearch, requestSearch:
		return decodeDecision(args, func(v queryArgs) decision {
			dest := "tentura_field_search"
			if kind == requestSearch {
				dest = "tentura_request_search"
			}
			return decision{readName: dest, args: map[string]any{"query": v.Query, "limit": listPageLimit}}
		})
	case peopleContext:
		return decodeDecision(args, func(v peopleArgs) decision {
			return decision{readName: "tentura_people_context", args: map[string]any{"person_ids": v.PersonIDs}}
		})
	case personGet:
		return decodeDecision(args, func(v personArgs) decision {
			return decision{readName: "tentura_person_get", args: map[string]any{"person_id": v.PersonID}}
		})
	case requestGet:
		return decodeDecision(args, func(v requestArgs) decision {
			return decision{readName: "tentura_request_get", args: map[string]any{"request_id": v.RequestID}}
		})
	case inbox:
		// The server requires request_id OR status; the model cannot choose a view.
		return decision{readName: "tentura_inbox", args: map[string]any{"status": "needsMe", "limit": listPageLimit}}, nil
	default:
		return decision{}, errTool
	}
}

// strictObject rejects duplicate keys, trailing JSON and non-object input before
// schema validation. Allowed argument values are strings, string arrays, or a
// bounded integer cover index; nested objects cannot pass any tool's schema.
func strictObject(raw string) (map[string]any, error) {
	d := json.NewDecoder(strings.NewReader(raw))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return nil, errTool
	}
	obj := make(map[string]any)
	for d.More() {
		if err := decodeMember(d, obj); err != nil {
			return nil, err
		}
	}
	if _, err := d.Token(); err != nil {
		return nil, errTool
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errTool
	}
	return obj, nil
}

func decodeMember(d *json.Decoder, obj map[string]any) error {
	key, err := d.Token()
	if err != nil {
		return errTool
	}
	k, ok := key.(string)
	if !ok {
		return errTool
	}
	if _, exists := obj[k]; exists {
		return errTool
	}
	var value any
	if d.Decode(&value) != nil {
		return errTool
	}
	obj[k] = value
	return nil
}

// Schema validation has already limited values to strings, string arrays, or
// the bounded numeric cover index.
func nonblank(value any) bool {
	switch v := value.(type) {
	case string:
		return strings.TrimSpace(v) != ""
	case float64:
		return true // Numeric type and bounds were checked by the tool schema.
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
