package agent

import (
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/Intersubjective/tentura-assistant/internal/catalog"
)

// A seen mark may run without a button. A grant to call the tool is not
// permission to widen a local mark. Only direct, unqualified commands allow
// the global variant; ambiguous or qualified requests fail closed.
var allSeen = regexp.MustCompile(`^(?:пожалуйста,? )?(?:(?:отметь|пометь|отметить|пометить) (?:все (?:мои )?уведомления|всё|все) (?:как )?(?:прочитанн|просмотренн)(?:ыми|ым|ое|ые)|(?:mark|set) all(?: my)?(?: notifications)? (?:as )?(?:read|seen))[.!]?$`)
var requestSeen = regexp.MustCompile(`^(?:пожалуйста,? )?(?:(?:отметь|пометь|отметить|пометить) все уведомления (?:по запросу|по заявке|запроса|заявки) .+ (?:как )?(?:прочитанными|просмотренными)|mark all notifications (?:for|on) (?:the |this )?request .+ (?:as )?(?:read|seen))[.!]?$`)

func scopedCatalog(list catalog.List, input string) catalog.List {
	filtered := maps.Clone(list)
	text := strings.Join(strings.Fields(strings.ToLower(input)), " ")
	if !allSeen.MatchString(text) {
		delete(filtered, "tentura_attention_mark_all_seen")
	}
	if !requestSeen.MatchString(text) {
		delete(filtered, "tentura_attention_mark_request_seen")
	}
	return filtered
}

var forwarding = regexp.MustCompile(`(?i)(перешл|пересл|разошл|рассыл|forward|отправь (?:его|этот)|опубликуй (?:его|этот))`)

// withCatalog owns fresh slices and a scoped catalogue. Remove creation from
// both the schema and the gate when operating on an existing object.
func (a *Agent) limitDrafts(input string, refs []Reference, photos bool) {
	text := strings.ToLower(input)
	post := postWord.MatchString(text)
	for _, r := range refs {
		if r.Last && r.Kind == "post" && !strings.Contains(text, "запрос") && forwarding.MatchString(text) {
			post = true
		}
	}
	if post || (photos && !strings.Contains(text, "созда") && !strings.Contains(text, "create")) {
		delete(a.selection.list, "tentura_request_draft")
		a.tools = slices.DeleteFunc(a.tools, func(t toolSpec) bool { return t.name == "draft_request" })
	}
	if forwarding.MatchString(text) && !strings.Contains(text, "напиши") && !strings.Contains(text, "созда") {
		delete(a.selection.list, "tentura_post_draft")
	}
	a.selection.names = slices.DeleteFunc(a.selection.names, func(n string) bool { return a.selection.list["tentura_"+n] == nil })
}
