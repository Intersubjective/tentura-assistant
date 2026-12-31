package app

import (
	"github.com/Intersubjective/tentura-assistant/internal/telegram"
	"strings"
	"testing"
)

func TestTelegramLanguages(t *testing.T) {
	for _, code := range []string{"ru-RU", "uk", "be", "kk_KZ", "en", "", "de"} {
		a, f := setup()
		ru := code != "en" && code != "" && code != "de"
		send := func(text string) {
			f.id++
			a.Handle(t.Context(), telegram.Event{ID: f.id, User: 8, Language: code, Text: text})
		}
		send("/start")
		if len(f.buttons) != 1 || strings.Contains(f.buttons[0].Label, "Подключить") != ru {
			t.Fatal(code, f.buttons)
		}
		f.connect(t, a, 8)
		send("/memory")
		if strings.Contains(f.text, "фактов") != ru {
			t.Fatal(code, f.text)
		}
		send("/help")
		if strings.Contains(f.text, "Помогу") != ru {
			t.Fatal(code, f.text)
		}
	}
}
