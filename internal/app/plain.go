package app

import (
	"regexp"
	"strings"
)

var (
	internalID = regexp.MustCompile(`(?i)\b(?:[a-z]{1,4}[0-9a-f]{12}|[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12})\b`)
	mentionsID = regexp.MustCompile(`(?i)(?:^|[^\pL])(?:ids?|айди|идентификатор[а-я]*|ид)(?:$|[^\pL])`)
	emphasis   = regexp.MustCompile(`\*\*([^*\n]+)\*\*|__([^_\n]+)__|` + "`([^`\n]+)`")
)

// Telegram receives plain text. Don't rewrite user-authored write arguments
// or their approval previews as if they were model formatting.
func (t *turn) plainReply(text string) string {
	text = emphasis.ReplaceAllString(text, "$1$2$3")
	if mentionsID.MatchString(text) {
		return t.tr("Please clarify by name, title or first words.", "Уточните, пожалуйста, имя, название или первые слова.")
	}
	for _, r := range t.Recent {
		if len(r.ID) >= 4 {
			text = strings.ReplaceAll(text, r.ID, "")
		}
	}
	return strings.TrimSpace(internalID.ReplaceAllString(text, ""))
}
