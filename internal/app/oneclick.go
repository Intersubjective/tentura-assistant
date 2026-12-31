package app

import (
	"strings"
	"unicode"
)

// plainConfirmation reports a server challenge that only restates the action
// ("Confirm the action “…”."). The user's button already approved exactly that
// action with its full preview, so it is answered without a second button. A
// challenge that starts with a warning about the content is always shown.
func plainConfirmation(summary string) bool {
	return strings.HasPrefix(summary, "Confirm the action “")
}

// hearLanguage follows the language the user writes in, which may differ from
// the Telegram interface language, for buttons and service messages.
func (t *turn) hearLanguage(text string) {
	switch {
	case strings.IndexFunc(text, func(r rune) bool { return unicode.Is(unicode.Cyrillic, r) }) >= 0:
		t.Speaks, t.language = "ru", locale("ru")
	case strings.IndexFunc(text, unicode.IsLetter) >= 0:
		t.Speaks = ""
	}
}
