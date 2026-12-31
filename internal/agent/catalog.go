package agent

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/Intersubjective/tentura-assistant/internal/catalog"
	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/shared"
)

type listKey struct{}

func WithCatalog(ctx context.Context, list catalog.List) context.Context {
	return context.WithValue(ctx, listKey{}, list)
}

// Only the selector gets the compact name index; it cannot execute a call.
// A new selection replaces the last batch, keeping the schema budget constant.
type selection struct {
	list          catalog.List
	names, loaded []string
}

const selectPrompt = `
Use load_tools to select up to eight relevant Tentura tools by short name from its enum, then call the loaded functions (tentura_ prefix) to get real data. Call exactly ONE function per step. Select all reads you need in one batch, even for multiple questions. You may load a different batch as needed. Never guess results or IDs. Use requests_list for listing requests, request_search for searching one's own, people_list for contacts, field_search for discovery. Do not send cursors. If discussion tools are missing, advise /disconnect (clears chat and saved facts), then /connect with discussion permissions. For actions unavailable here, tell the user to use the Tentura app.`

func (a *Agent) withCatalog(list catalog.List) *Agent {
	scoped := *a
	scoped.tools = nil
	for _, s := range a.tools {
		if !strings.HasPrefix(s.name, "tentura_") {
			scoped.tools = append(scoped.tools, s)
		}
	}
	sel := &selection{list: list}
	scoped.selection = sel
	for name, t := range list {
		if t.Read() {
			sel.names = append(sel.names, strings.TrimPrefix(name, "tentura_"))
		}
	}
	sort.Strings(sel.names)
	for _, name := range []string{"tentura_inbox", "tentura_request_search", "tentura_request_get", "tentura_field_search", "tentura_people_list"} {
		if list[name].Read() {
			sel.loaded = append(sel.loaded, name)
		}
	}
	return &scoped
}
func (s *selection) params(tools []openai.ChatCompletionToolUnionParam) []openai.ChatCompletionToolUnionParam {
	add := func(name, desc string, p shared.FunctionParameters) {
		tools = append(tools, openai.ChatCompletionToolUnionParam{OfFunction: &openai.ChatCompletionFunctionToolParam{Function: shared.FunctionDefinitionParam{Name: name, Description: openai.String(desc), Strict: openai.Bool(false), Parameters: p}}})
	}
	if len(s.names) > 0 {
		add("load_tools", "Select relevant capabilities; replaces the current selection. Does not read data.", shared.FunctionParameters{"type": "object", "properties": map[string]any{"names": map[string]any{"type": "array", "minItems": 1, "maxItems": 8, "items": map[string]any{"type": "string", "enum": s.names}}}, "required": []string{"names"}, "additionalProperties": false})
	}
	for _, name := range s.loaded {
		t := s.list[name]
		add(name, strings.TrimSpace(t.Title+" "+t.Description), t.Input)
	}
	return tools
}
func (s *selection) gate(name string, v map[string]any) (decision, error) {
	if name == "load_tools" {
		names, ok := v["names"].([]any)
		if !ok || len(names) < 1 || len(names) > 8 || len(v) != 1 {
			return decision{}, errTool
		}
		var selected []string
		for _, n := range names {
			k, _ := n.(string)
			full := "tentura_" + strings.TrimPrefix(k, "tentura_")
			if !s.list[full].Read() {
				return decision{}, errTool
			}
			if !contains(selected, full) {
				selected = append(selected, full)
			}
		}
		return decision{selected: selected}, nil
	}
	t := s.list[name]
	if !contains(s.loaded, name) || !t.Read() {
		return decision{}, errTool
	}
	if _, ok := v["cursor"]; ok {
		return decision{}, errTool
	}
	if _, ok := v["limit"]; !ok && t.Has("limit") {
		v["limit"] = readPageLimit
	}
	if name == "tentura_inbox" && v["request_id"] == nil && v["status"] == nil {
		v["status"] = "needsMe"
	}
	if !t.Valid(v) {
		return decision{}, errTool
	}
	return decision{readName: t.Name, args: v, pageable: t.Has("cursor")}, nil
}
func contains(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}
func (s *selection) load(names []string) []byte {
	s.loaded = names
	b, _ := json.Marshal(map[string]any{"loaded": names})
	return b
}
