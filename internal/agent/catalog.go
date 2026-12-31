package agent

import (
	"context"
	"encoding/json"
	"regexp"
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
	recovered     bool
}

const selectPrompt = `
Answer briefly, without internal IDs, numeric codes, or unsolicited actions. Use fresh Tentura data for every factual follow-up, not a reconstruction from history. Call ONE function per step. Call already loaded functions directly. For missing functions use load_tools with up to eight short names together (replaces previous batch). Never guess IDs or results. Don't send cursors or repeat an identical read.
Find a Request by title via request_search (no author filter unless asked); also try requests_list or field_search for shared requests. Open with request_get. Resolve ambiguous matches before acting. Reuse an unambiguous request ID from context for reads. For contacts use people_list with the nominative name then person_get for a card. Resolve userId to names, not guesses.
Always read request_plan for a saved plan, discussion_read for recent chat (quote only nonempty body.text with its own authorTitle; event payloads, offerNote and joinedUserId are NOT messages), request_participants for current helpers, request_offers for offers and my_help_offer for my own offer. In offer records admissionAction=1 with stakeState=2 indicates accepted; null with stakeState=1 indicates pending. status=0 alone cannot distinguish them. Never infer the contents of an offer from those fields.
When listing helpers skip person_get for the viewer (self); resolve other names via people_list. A Post has no comment tool here; never substitute a Request discussion. For explicit changes only, resolve targets via reads THIS TURN and call the matching write function to PROPOSE; the app handles execution and approval. A Post (пост) and a Request (запрос) are different things. For a new Post always save post_draft(body) ONCE first, never draft_request. A saved draft already has post_id. Read post_list (status 0 active, 3 draft), then post_get for rootExcerpt. For a draft only, propose post_publish(post_id, original body, recipient_ids). An active Post CANNOT be forwarded here (request_share is only for Requests, repeat post_publish sends nothing). Still read post_recipients to list eligible people and explain the app is required. Never make a copy. For either, read post_get then post_recipients first; for всей сети use ALL eligible IDs across pages, for names only matching people. If incomplete, ambiguous or unavailable, explain rather than substituting. Never set preapprove. For a new Request use draft_request; for a profile name use profile_update; for personal tags person_tag_create. Never propose destructive or irreversible actions (including delete, block, remove, withdraw, cancel, close, leave, revoke, ban or bulk replacement), even indirectly. Tell the user to do those in the Tentura app. Never substitute or suggest a broader action (one item never means a whole Request or all); if exact scope unavailable explain the limitation, if ambiguous ask.`

// postWord matches «пост» in its cases and "post", not «поставь» or «после».
var postWord = regexp.MustCompile(`(^|[^\p{L}])(пост(а|у|ом|е|ы|ов|ам|ами|ах)?|posts?)([^\p{L}]|$)`)

// DEV's schemas often have no description. Add local usage notes, not
// replacement schemas: authorization and argument validation stay server-driven.
var usage = map[string]string{
	"attention":            "Notifications and what requires my attention (уведомления, внимание), not inbox. Summarize counts and topics without technical fields.",
	"my_work":              "Моя работа: всё что в работе, чем занимаюсь.",
	"person_statements":    "Reviews ABOUT this person (что про него пишут), NOT statements written BY them.",
	"statement_reviews":    "Отзывы ОБО МНЕ, including pending statements.",
	"statements_own":       "Отзывы written BY me about others.",
	"statement_submit":     "When asked to write about someone (напиши про неё), propose their review here with subject_id from person_get.",
	"tags_list":            "My personal people tags (теги, метки). Resolve tagId here before assigning; never invent IDs.",
	"discussion_post":      "Reply to a Request chat: scope=discussion, body=message. NOT for a Post.",
	"request_state":        "Current Request status and viewer relation (not offer status).",
	"request_participants": "These are actual participants (кто помогает, участники); list them regardless of numeric status. Resolve userId with person_get.",
	"request_offers":       "Author's help offers (предложения помощи), including admitted ones. Check admissionAction and stakeState, not status alone. Match userId before offer_accept.",
	"my_help_offer":        "Current user's own offer and whether it was accepted.",
	"request_plan":         "Actual saved plan and steps (план); always read before answering, never invent a plan.",
	"facts_list":           "Pinned Request facts (факты), not memory.",
	"discussion_read":      "Latest Request chat (чат, переписка): scope=discussion, newest first; omit message_id for recent messages.",
	"person_get":           "Open a person's card by person_id, e.g. from people_list or participant userId.",
	"offer_help":           "Offer my help on someone else's Request. Use my exact message, not my command to the bot.",
	"offer_accept":         "Author accepts a specific person's pending offer. Verify request_offers and user_id first.",
}

// Bias the initial schema budget, never the grant. Keep load_tools as a
// fallback for other languages and intents. No write is triggered by keywords.
func (s *selection) focus(input string, refs ...Reference) {
	text := strings.ToLower(input)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(text, w) {
				return true
			}
		}
		return false
	}
	var names []string
	add := func(keys ...string) {
		for _, key := range keys {
			name := "tentura_" + key
			if len(names) < 8 && s.list[name].Available() && !contains(names, name) {
				names = append(names, name)
			}
		}
	}
	kind := ""
	for _, r := range refs {
		if r.Last {
			kind = r.Kind
		}
	}
	if postWord.MatchString(text) {
		kind = "post"
	} else if has("запрос", "заявк", "request") {
		kind = "request"
	}
	// An explicit section or action takes priority over a stale subject.
	if has("вниман", "уведом", "attention") {
		add("attention")
	}
	if has("работ", "занимаюсь", "my work") {
		add("my_work")
	}
	if has("входящ", "inbox") {
		add("inbox")
	}
	if has("отзыв", "пишут", "написали", "про не", "про него", "про неё", "обо мне", "напиши про") {
		add("person_statements", "statement_reviews", "statements_own", "statement_submit", "person_get", "people_list")
	}
	if has("тег", "метк", "tag") {
		add("tags_list", "person_tags_of", "people_list", "person_tag_create", "person_tag_members_apply")
	}
	if has("карт", "спряч", "закрепи") && !has("факт") {
		add("people_list", "person_get", "field_search", "field_pin", "field_hide", "field_unhide")
	}
	if kind == "request" {
		if has("ответь", "напиши", "чат", "сообщени") {
			add("discussion_post", "discussion_read")
		}
		if has("отправ", "перешл", "пересл") {
			add("request_forward_candidates", "request_share")
		}
	}
	switch kind {
	case "post":
		add("post_get", "post_list", "post_recipients", "post_publish", "post_draft", "people_list", "post_pin", "post_mute")
	case "person":
		add("person_get", "people_list", "person_statements")
	case "request":
		add("request_search", "request_get")
	default:
		if has("найди", "откро") {
			add("request_search", "request_get")
		}
	}
	if has("план", "шаг", "этап", "plan") {
		add("request_plan")
	}
	if has("факт", "fact") {
		add("facts_list")
	}
	if has("чат", "писал", "сообщени", "обсужден", "переписк", "chat") {
		add("discussion_read")
	}
	if has("карточк", "профил", "контакт", "profile") {
		add("people_list", "person_get")
	}
	if has("статус", "состоян", "принят", "принял", "одобрил", "status") {
		add("request_state", "my_help_offer")
	}
	if has("участ", "помога", "помощник", "команд", "participant") {
		add("request_participants", "person_get", "people_list")
	}
	if has("предлож", "отклик", "отозва", "кто что", "принял", "принят", "помощ", "помоч", "прими", "принять", "одобр", "offer", "help") {
		add("request_search", "request_offers", "offer_accept", "offer_help", "person_get", "request_participants", "people_list")
	}
	if len(names) > 0 {
		add("request_search", "requests_list")
		for _, name := range s.loaded {
			add(strings.TrimPrefix(name, "tentura_"))
		}
		s.loaded = names
	}
}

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
		if t.Available() {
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
		desc := strings.TrimSpace(t.Title + " " + t.Description + " " + usage[strings.TrimPrefix(name, "tentura_")])
		if t.Write() {
			desc = "Propose for user confirmation only: " + desc
		}
		add(name, desc, t.Parameters())
	}
	return tools
}

// A model may name a catalogued read before loading it, especially after
// load_tools replaced the current schemas. Supply the schema once, discard
// the invalid arguments, and require a new, fully gated call. Never retry writes.
func (s *selection) recoverRead(name string) (decision, bool) {
	if s == nil || s.recovered {
		return decision{}, false
	}
	full := "tentura_" + strings.TrimPrefix(name, "tentura_")
	if !s.list[full].Read() || (name == full && contains(s.loaded, full)) {
		return decision{}, false
	}
	s.recovered = true
	names := []string{full}
	for _, n := range s.loaded {
		if n != full && len(names) < 8 {
			names = append(names, n)
		}
	}
	return decision{selected: names}, true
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
			// Built-in tools are not in the catalogue and need no loading; a
			// model that names one must not lose the turn. Anything unknown or
			// forbidden is simply not loaded.
			if !s.list[full].Available() {
				continue
			}
			if !contains(selected, full) {
				selected = append(selected, full)
			}
		}
		// Nothing loadable was named: keep the current selection.
		if selected == nil {
			selected = append([]string{}, s.loaded...)
		}
		return decision{selected: selected}, nil
	}
	// Some providers repeat the namespace. Only repair read calls, still
	// requiring a loaded tool and an exact schema match.
	if strings.HasPrefix(name, "tentura_tentura_") && s.list[strings.TrimPrefix(name, "tentura_")].Read() {
		name = strings.TrimPrefix(name, "tentura_")
	}
	t := s.list[name]
	if !contains(s.loaded, name) || !t.Available() {
		return decision{}, errTool
	}
	if t.Write() {
		if !t.Prepare(v) {
			return decision{}, errTool
		}
		return decision{proposal: &Proposal{Kind: "mcp", Tool: name, Args: v}}, nil
	}
	if _, ok := v["cursor"]; ok {
		return decision{}, errTool
	}
	if _, ok := v["limit"]; !ok && t.Has("limit") {
		limit := listPageLimit
		props, _ := t.Input["properties"].(map[string]any)
		schema, _ := props["limit"].(map[string]any)
		if max, ok := schema["maximum"].(float64); ok && max > 0 && max < float64(limit) {
			limit = int(max)
		}
		v["limit"] = limit
	}
	if name == "tentura_inbox" && v["request_id"] == nil && v["status"] == nil {
		v["status"] = "needsMe"
	}
	if !t.Valid(v) {
		return decision{}, errTool
	}
	return decision{readName: t.Name, args: v, pageable: t.Has("cursor"), collect: t.Has("cursor") && name != "tentura_discussion_read"}, nil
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
	b, _ := json.Marshal(map[string]any{"loaded": names, "instruction": "Schemas only; no data read. Call the relevant tentura_ function using its schema."})
	return b
}

func (s *selection) permissions() string {
	var missing []string
	for _, name := range []string{"profile_update", "person_update", "field_pin", "invitation_create", "discussion_post", "statement_submit", "request_draft"} {
		if s.list["tentura_"+name] == nil {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return "\nSome permissions not granted (examples: " + strings.Join(missing, ", ") + "). For unavailable non-destructive actions explicitly explain that the user should review /memory then /disconnect (clears local chat and saved facts), then /connect and grant permissions."
}
