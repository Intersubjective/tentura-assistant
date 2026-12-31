package agent

import (
	"maps"
	"regexp"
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
